package hub

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Tags and favorites ("labels") live beside the frozen item columns.
// Schema version 3 adds items.favorite and the item_tags table.

const (
	maxTagBytes    = 64
	maxTagsPerItem = 32
	maxBulkItems   = 500
)

// inputError marks a label request the client must fix.
type inputError string

func (e inputError) Error() string { return string(e) }

const errTooManyTags = inputError("an item can have at most 32 tags")

// migrateLabels upgrades a version 2 library to version 3 in one transaction.
// Existing items keep every column and start with no tags and favorite=0.
func (s *Store) migrateLabels() error {
	var version int
	if err := s.db.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version >= 3 {
		return nil
	}
	if version != 2 {
		return errors.New("unexpected library version")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// A library rebuilt from version 0 may already have these objects.
	var hasFavorite bool
	if err := tx.QueryRow("SELECT count(*) FROM pragma_table_info('items') WHERE name='favorite'").Scan(&hasFavorite); err != nil {
		return err
	}
	if !hasFavorite {
		if _, err := tx.Exec(`ALTER TABLE items ADD COLUMN favorite INTEGER NOT NULL DEFAULT 0 CHECK(favorite IN (0,1))`); err != nil {
			return err
		}
	}
	// One statement per Exec, so an error in any step stops the migration and rolls it back.
	for _, stmt := range []string{
		`CREATE TABLE IF NOT EXISTS item_tags(id TEXT NOT NULL REFERENCES items(id), tag TEXT NOT NULL, PRIMARY KEY(id,tag)) WITHOUT ROWID`,
		`CREATE INDEX IF NOT EXISTS by_tag ON item_tags(tag)`,
		`CREATE INDEX IF NOT EXISTS by_favorite ON items(favorite) WHERE favorite=1`,
		`CREATE TRIGGER IF NOT EXISTS remove_labels AFTER UPDATE OF status ON items WHEN new.status='deleted' BEGIN
 DELETE FROM item_tags WHERE id=new.id;
 UPDATE items SET favorite=0 WHERE id=new.id AND favorite!=0;
 END`,
		`PRAGMA user_version=3`,
	} {
		if _, err := tx.Exec(stmt); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// normalizeTag lowercases a tag and joins words with dashes.
// Letters, digits, marks and - _ . / + are allowed.
func normalizeTag(raw string) (string, error) {
	tag := strings.Join(strings.Fields(strings.ToLower(raw)), "-")
	tag = strings.TrimLeft(tag, "#")
	if tag == "" {
		return "", inputError("tags must not be empty")
	}
	if len(tag) > maxTagBytes || !utf8.ValidString(tag) {
		return "", inputError("tags must be UTF-8 and at most 64 bytes")
	}
	for _, r := range tag {
		if !unicode.IsLetter(r) && !unicode.IsNumber(r) && !unicode.IsMark(r) && !strings.ContainsRune("-_./+", r) {
			return "", inputError("tags may contain only letters, digits and - _ . / +")
		}
	}
	return tag, nil
}

// normalizeTags returns sorted unique tags.
func normalizeTags(raw []string) ([]string, error) {
	if len(raw) > maxTagsPerItem {
		return nil, errTooManyTags
	}
	out := make([]string, 0, len(raw))
	for _, r := range raw {
		t, err := normalizeTag(r)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}

func splitTags(joined sql.NullString) []string {
	if !joined.Valid || joined.String == "" {
		return []string{}
	}
	tags := strings.Split(joined.String, "\x1f")
	slices.Sort(tags)
	return tags
}

// label fills Tags and Favorite on one item.
func (s *Store) label(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, i *Item) error {
	var joined sql.NullString
	err := q.QueryRowContext(ctx, `SELECT favorite,(SELECT group_concat(tag,char(31)) FROM item_tags WHERE id=?1) FROM items WHERE id=?1`, i.ID).
		Scan(&i.Favorite, &joined)
	i.Tags = splitTags(joined)
	return err
}

type labels struct {
	tags     map[string][]string
	favorite map[string]bool
}

func (l labels) apply(i *Item) {
	i.Favorite = l.favorite[i.ID]
	if t := l.tags[i.ID]; t != nil {
		i.Tags = t
	} else {
		i.Tags = []string{}
	}
}

// allLabels reads every tagged or favorite item. A personal library is small enough for one pass.
func (s *Store) allLabels(ctx context.Context) (labels, error) {
	l := labels{map[string][]string{}, map[string]bool{}}
	rows, err := s.rdb.QueryContext(ctx, `SELECT id,favorite,group_concat(tag,char(31)) FROM items LEFT JOIN item_tags USING(id)
 WHERE favorite=1 OR tag IS NOT NULL GROUP BY id`)
	if err != nil {
		return l, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var fav bool
		var joined sql.NullString
		if err := rows.Scan(&id, &fav, &joined); err != nil {
			return l, err
		}
		if fav {
			l.favorite[id] = true
		}
		if joined.Valid {
			l.tags[id] = splitTags(joined)
		}
	}
	return l, rows.Err()
}

type tagCount struct {
	Tag   string `json:"tag"`
	Count int    `json:"count"`
}

// TagCounts lists tags on inbox and archived items, most used first.
func (s *Store) TagCounts(ctx context.Context) ([]tagCount, error) {
	rows, err := s.rdb.QueryContext(ctx, `SELECT tag,count(*) FROM item_tags JOIN items USING(id)
 WHERE status!='deleted' GROUP BY tag ORDER BY count(*) DESC, tag`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []tagCount{}
	for rows.Next() {
		var t tagCount
		if err := rows.Scan(&t.Tag, &t.Count); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// Bulk actions. "tag" and "untag" need tags; "set" replaces all tags on each item.
const (
	actTag        = "tag"
	actUntag      = "untag"
	actSet        = "set"
	actFavorite   = "favorite"
	actUnfavorite = "unfavorite"
	actArchive    = "archive"
	actRestore    = "restore"
	actDelete     = "delete"
)

const errBadAction = inputError("unknown action")

// Apply runs one action over many items in a single transaction. Missing IDs are
// reported, deleted items are returned unchanged, and unchanged items keep updated_at.
func (s *Store) Apply(ctx context.Context, ids []string, action string, rawTags []string) (items []Item, missing []string, err error) {
	_, missing, err = s.apply(ctx, ids, action, rawTags)
	if err != nil {
		return nil, nil, err
	}
	items = make([]Item, 0, len(ids))
	seen := map[string]bool{}
	for _, id := range ids {
		if seen[id] || slices.Contains(missing, id) {
			continue
		}
		seen[id] = true
		i, err := s.Get(id)
		if err != nil {
			return nil, nil, err
		}
		items = append(items, i)
	}
	return items, missing, nil
}

// apply is Apply for callers that need the IDs it changed instead of the items.
func (s *Store) apply(ctx context.Context, ids []string, action string, rawTags []string) (changed, missing []string, err error) {
	var tags []string
	switch action {
	case actTag, actUntag, actSet:
		if tags, err = normalizeTags(rawTags); err != nil {
			return nil, nil, err
		}
		if len(tags) == 0 && action != actSet {
			return nil, nil, inputError("provide at least one tag")
		}
	case actFavorite, actUnfavorite, actArchive, actRestore, actDelete:
		if len(rawTags) > 0 {
			return nil, nil, inputError("tags apply only to tag, untag and set")
		}
	default:
		return nil, nil, errBadAction
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, nil, err
	}
	defer tx.Rollback()
	now := time.Now().UTC().Format(time.RFC3339Nano)
	deleted := false
	seen := map[string]bool{}
	for _, id := range ids {
		if seen[id] {
			continue
		}
		seen[id] = true
		var rowID int64
		var i Item
		err := tx.QueryRowContext(ctx, "SELECT rowid,"+columns+" FROM items WHERE id=?", id).Scan(&rowID, &i.ID, &i.Kind, &i.Title,
			&i.SourceURL, &i.SourceAgent, &i.Note, &i.Status, &i.BodySHA256, &i.BodyBytes, &i.RequestID, &i.CreatedAt, &i.UpdatedAt)
		if errors.Is(err, sql.ErrNoRows) {
			missing = append(missing, id)
			continue
		}
		if err != nil {
			return nil, nil, err
		}
		if i.Status == "deleted" {
			continue
		}
		if err := s.label(ctx, tx, &i); err != nil {
			return nil, nil, err
		}
		switch action {
		case actArchive, actRestore, actDelete:
			status := map[string]string{actArchive: "archived", actRestore: "inbox", actDelete: "deleted"}[action]
			res, err := tx.StmtContext(ctx, s.stmts.setStatus).QueryContext(ctx, status, now, id, status)
			if err != nil {
				return nil, nil, err
			}
			hit := res.Next()
			if err := errors.Join(res.Err(), res.Close()); err != nil {
				return nil, nil, err
			}
			if hit {
				changed = append(changed, id)
				deleted = deleted || status == "deleted"
			}
		case actFavorite, actUnfavorite:
			res, err := tx.ExecContext(ctx, "UPDATE items SET favorite=?,updated_at=? WHERE id=? AND favorite!=?",
				action == actFavorite, now, id, action == actFavorite)
			if err != nil {
				return nil, nil, err
			}
			if n, _ := res.RowsAffected(); n > 0 {
				changed = append(changed, id)
			}
		default:
			next := tags
			switch action {
			case actTag:
				next = append(slices.Clone(i.Tags), tags...)
				slices.Sort(next)
				next = slices.Compact(next)
			case actUntag:
				next = slices.DeleteFunc(slices.Clone(i.Tags), func(t string) bool { return slices.Contains(tags, t) })
			}
			if slices.Equal(next, i.Tags) {
				continue
			}
			if len(next) > maxTagsPerItem {
				return nil, nil, errTooManyTags
			}
			if _, err := tx.ExecContext(ctx, "DELETE FROM item_tags WHERE id=?", id); err != nil {
				return nil, nil, err
			}
			for _, t := range next {
				if _, err := tx.ExecContext(ctx, "INSERT INTO item_tags(id,tag) VALUES(?,?)", id, t); err != nil {
					return nil, nil, err
				}
			}
			i.Tags = next
			if _, err := tx.ExecContext(ctx, "UPDATE library_fts SET metadata=? WHERE rowid=?", itemMeta(i), rowID); err != nil {
				return nil, nil, err
			}
			if _, err := tx.ExecContext(ctx, "UPDATE items SET updated_at=? WHERE id=?", now, id); err != nil {
				return nil, nil, err
			}
			changed = append(changed, id)
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, nil, err
	}
	if len(changed) > 0 {
		s.itemsVer.Add(1)
	}
	if deleted && s.figCache != nil {
		s.figCache.clear()
	}
	if missing == nil {
		missing = []string{}
	}
	return changed, missing, nil
}

// Filter narrows library and search results.
type Filter struct {
	Tags         []string
	Favorite     bool
	Since, Until time.Time // Until is exclusive
}

func (f Filter) active() bool {
	return len(f.Tags) > 0 || f.Favorite || !f.Since.IsZero() || !f.Until.IsZero()
}

func (f Filter) keep(i Item) bool {
	if f.Favorite && !i.Favorite {
		return false
	}
	for _, t := range f.Tags {
		if !slices.Contains(i.Tags, t) {
			return false
		}
	}
	if !f.Since.IsZero() || !f.Until.IsZero() {
		created, err := time.Parse(time.RFC3339Nano, i.CreatedAt)
		if err != nil || !f.Since.IsZero() && created.Before(f.Since) || !f.Until.IsZero() && !created.Before(f.Until) {
			return false
		}
	}
	return true
}

// labeled runs the library query for one status, adds labels and applies the filter.
func (s *Store) labeled(ctx context.Context, status, q string, f Filter) ([]result, error) {
	items, err := s.results(ctx, status, q)
	if err != nil {
		return nil, err
	}
	l, err := s.allLabels(ctx)
	if err != nil {
		return nil, err
	}
	out := items[:0]
	for _, x := range items {
		l.apply(&x.Item)
		if f.keep(x.Item) {
			out = append(out, x)
		}
	}
	return out, nil
}

// Match is one search or list result for agents.
type Match struct {
	Item
	Excerpt  string `json:"excerpt,omitempty"`
	Progress int    `json:"progress"`
}

// Find searches inbox and/or archived items, newest first. It returns at most limit
// matches and the total number found.
func (s *Store) Find(ctx context.Context, statuses []string, q string, f Filter, limit int) ([]Match, int, error) {
	var all []result
	for _, status := range statuses {
		found, err := s.labeled(ctx, status, q, f)
		if err != nil {
			return nil, 0, err
		}
		all = append(all, found...)
	}
	slices.SortStableFunc(all, func(a, b result) int {
		ta, _ := time.Parse(time.RFC3339Nano, a.CreatedAt)
		tb, _ := time.Parse(time.RFC3339Nano, b.CreatedAt)
		return tb.Compare(ta)
	})
	total := len(all)
	all = all[:min(limit, len(all))]
	out := make([]Match, 0, len(all))
	for _, x := range all {
		i, err := s.Get(x.ID)
		if err != nil {
			return nil, 0, err
		}
		excerpt := strings.NewReplacer("\x01", "", "\x02", "").Replace(x.Excerpt)
		out = append(out, Match{i, excerpt, x.Progress})
	}
	return out, total, nil
}
