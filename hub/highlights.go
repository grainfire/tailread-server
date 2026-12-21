package hub

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/google/uuid"
	"golang.org/x/net/html"
)

// A highlight is a passage the owner marked in an article, with an optional note. It is kept as
// its exact text, some text around it and a position hint, never as a place in the HTML. So the
// rendered article does not change with it: ui.js paints highlights over the cached page.
//
// Schema version 4 adds the highlights table. Titles and links come from items, which keeps them
// after an article is deleted.

const (
	maxHighlightChars = 10000
	maxContextChars   = 256
	highlightsPage    = 50
	maxHighlightsPage = 200
)

const (
	errHighlightText    = inputError("highlighted text must have words or signs and at most 10000 characters")
	errHighlightContext = inputError("text around a highlight must be UTF-8 and at most 256 characters on each side")
	errHighlightKind    = inputError("only articles can have highlights")
)

// errHighlightID reports an ID that another highlight has, or had before it was deleted.
var errHighlightID = errors.New("this highlight ID was already used")

type Highlight struct {
	ID       string `json:"id"`
	ItemID   string `json:"item_id"`
	Text     string `json:"text"`
	Prefix   string `json:"prefix"`
	Suffix   string `json:"suffix"`
	Position int    `json:"position"`
	Note     string `json:"note,omitempty"`
	// Start is where the passage is in the article now, counted like Position. It is missing
	// when the passage cannot be found.
	Start     *int   `json:"start,omitempty"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
	seq       int64
}

// migrateHighlights upgrades a version 3 library to version 4 in one transaction. It only adds
// objects, so version 3 programs can still open the library and leave highlights alone.
func (s *Store) migrateHighlights() error {
	var version int
	if err := s.db.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version >= 4 {
		return nil
	}
	if version != 3 {
		return errors.New("unexpected library version")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// One statement per Exec, so an error in any step stops the migration and rolls it back.
	for _, stmt := range []string{
		`CREATE TABLE IF NOT EXISTS highlights(
 seq INTEGER PRIMARY KEY,
 id TEXT NOT NULL UNIQUE,
 item_id TEXT NOT NULL REFERENCES items(id),
 text TEXT NOT NULL, prefix TEXT NOT NULL, suffix TEXT NOT NULL,
 position INTEGER NOT NULL,
 note TEXT NOT NULL DEFAULT '',
 created_at TEXT NOT NULL, updated_at TEXT NOT NULL, deleted_at TEXT)`,
		`CREATE INDEX IF NOT EXISTS highlights_by_item ON highlights(item_id,seq) WHERE deleted_at IS NULL`,
		`CREATE VIRTUAL TABLE IF NOT EXISTS highlights_fts USING fts5(text, note)`,
		`CREATE TRIGGER IF NOT EXISTS highlight_added AFTER INSERT ON highlights BEGIN
 INSERT INTO highlights_fts(rowid,text,note) VALUES(new.seq,new.text,new.note);
 END`,
		`CREATE TRIGGER IF NOT EXISTS highlight_changed AFTER UPDATE OF note ON highlights BEGIN
 UPDATE highlights_fts SET note=new.note WHERE rowid=new.seq;
 END`,
		`PRAGMA user_version=4`,
	} {
		if _, err := tx.Exec(stmt); err != nil {
			return err
		}
	}
	return tx.Commit()
}

const highlightColumns = `h.seq,h.id,h.item_id,h.text,h.prefix,h.suffix,h.position,h.note,h.created_at,h.updated_at`

func (h *Highlight) fields() []any {
	return []any{&h.seq, &h.ID, &h.ItemID, &h.Text, &h.Prefix, &h.Suffix, &h.Position, &h.Note, &h.CreatedAt, &h.UpdatedAt}
}

func now() string { return time.Now().UTC().Format(time.RFC3339Nano) }

// AddHighlight saves a highlight once: the same ID again returns the one that is stored, so a
// client can retry when it does not know whether the first attempt arrived.
func (s *Store) AddHighlight(ctx context.Context, h Highlight) (Highlight, error) {
	h.Text = strings.Trim(cleanText(h.Text), "\n")
	if solid(h.Text) == "" || utf8.RuneCountInString(h.Text) > maxHighlightChars {
		return h, errHighlightText
	}
	h.Prefix, h.Suffix = cleanText(h.Prefix), cleanText(h.Suffix)
	if utf8.RuneCountInString(h.Prefix) > maxContextChars || utf8.RuneCountInString(h.Suffix) > maxContextChars {
		return h, errHighlightContext
	}
	h.Position = max(0, h.Position)
	var err error
	if h.Note, err = normalizeNote(h.Note); err != nil {
		return h, err
	}
	item, err := s.Get(h.ItemID)
	if err != nil {
		return h, err
	}
	if item.Kind != "article" {
		return h, errHighlightKind
	}
	h.CreatedAt = now()
	// A replay must succeed even if the article was deleted since, so the insert checks that.
	if _, err = s.db.ExecContext(ctx, `INSERT INTO highlights(id,item_id,text,prefix,suffix,position,note,created_at,updated_at)
 SELECT ?,id,?,?,?,?,?,?,? FROM items WHERE id=? AND status!='deleted' ON CONFLICT(id) DO NOTHING`,
		h.ID, h.Text, h.Prefix, h.Suffix, h.Position, h.Note, h.CreatedAt, h.CreatedAt, h.ItemID); err != nil {
		return h, err
	}
	var old Highlight
	var deleted bool
	err = s.db.QueryRowContext(ctx, "SELECT "+highlightColumns+",h.deleted_at IS NOT NULL FROM highlights h WHERE id=?", h.ID).
		Scan(append(old.fields(), &deleted)...)
	if err != nil {
		return h, err
	}
	if deleted || old.ItemID != h.ItemID || old.Text != h.Text {
		return h, errHighlightID
	}
	return old, nil
}

func (s *Store) highlight(ctx context.Context, id string) (Highlight, error) {
	var h Highlight
	err := s.rdb.QueryRowContext(ctx, "SELECT "+highlightColumns+" FROM highlights h WHERE id=? AND deleted_at IS NULL", id).Scan(h.fields()...)
	return h, err
}

// SetHighlightNote replaces or clears the note of a highlight.
func (s *Store) SetHighlightNote(ctx context.Context, id, raw string) (Highlight, error) {
	note, err := normalizeNote(raw)
	if err != nil {
		return Highlight{}, err
	}
	if _, err := s.db.ExecContext(ctx, "UPDATE highlights SET note=?1,updated_at=?2 WHERE id=?3 AND deleted_at IS NULL AND note!=?1", note, now(), id); err != nil {
		return Highlight{}, err
	}
	return s.highlight(ctx, id)
}

// DeleteHighlight hides a highlight. Like a deleted article it stays in the database, so that
// Undo brings back the same one.
func (s *Store) DeleteHighlight(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, "UPDATE highlights SET deleted_at=coalesce(deleted_at,?) WHERE id=?", now(), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

func (s *Store) RestoreHighlight(ctx context.Context, id string) (Highlight, error) {
	if _, err := s.db.ExecContext(ctx, "UPDATE highlights SET deleted_at=NULL WHERE id=?", id); err != nil {
		return Highlight{}, err
	}
	return s.highlight(ctx, id)
}

// ItemHighlights returns the highlights of one article, oldest first.
func (s *Store) ItemHighlights(ctx context.Context, itemID string) ([]Highlight, error) {
	rows, err := s.rdb.QueryContext(ctx, "SELECT "+highlightColumns+" FROM highlights h WHERE item_id=? AND deleted_at IS NULL ORDER BY seq", itemID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Highlight{}
	for rows.Next() {
		var h Highlight
		if err := rows.Scan(h.fields()...); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// highlightQuery selects highlights for the Highlights page and GET /v1/highlights.
type highlightQuery struct {
	Text   string
	Notes  bool   // only highlights with a note
	ItemID string // only this article
	After  string // the cursor of the page before
	Limit  int
}

// highlightMatch is a highlight with its article.
type highlightMatch struct {
	Highlight
	Title       string `json:"title"`
	SourceURL   string `json:"source_url,omitempty"`
	ItemDeleted bool   `json:"item_deleted"`

	item    Item
	inGroup int // matching highlights in the same article, on any page
}

// FindHighlights returns one page of highlights, the total for the query and the cursor of the
// next page. Articles are ordered by their newest matching highlight, and so are the highlights
// in each. The cursor is a place in that order, so changes between two pages skip nothing.
func (s *Store) FindHighlights(ctx context.Context, q highlightQuery) (found []highlightMatch, total int, next string, err error) {
	where, args := []string{"h.deleted_at IS NULL"}, []any{}
	if q.Text != "" {
		terms := words.FindAllString(q.Text, 24)
		if len(terms) == 0 {
			return nil, 0, "", nil
		}
		for k, t := range terms {
			terms[k] = `"` + t + `"*`
		}
		where = append(where, "h.seq IN (SELECT rowid FROM highlights_fts WHERE highlights_fts MATCH ?)")
		args = append(args, strings.Join(terms, " AND "))
	}
	if q.Notes {
		where = append(where, "h.note!=''")
	}
	if q.ItemID != "" {
		where = append(where, "h.item_id=?")
		args = append(args, q.ItemID)
	}
	after := ""
	if q.After != "" {
		latest, seq, ok := parseCursor(q.After)
		if !ok {
			return nil, 0, "", inputError("after must be a cursor from an earlier page")
		}
		after = "WHERE (g.latest,m.seq)<(?,?)"
		args = append(args, latest, seq)
	}
	args = append(args, q.Limit+1)
	rows, err := s.rdb.QueryContext(ctx, `WITH m AS MATERIALIZED (SELECT h.seq,h.item_id FROM highlights h WHERE `+strings.Join(where, " AND ")+`),
 g AS MATERIALIZED (SELECT item_id,max(seq) latest,count(*) n FROM m GROUP BY item_id)
 SELECT `+highlightColumns+`,g.latest,g.n,(SELECT count(*) FROM m),
 i.id,i.kind,i.title,coalesce(i.source_url,''),coalesce(i.source_agent,''),i.status,coalesce(i.body_sha256,'')
 FROM (SELECT m.seq,g.latest,g.n FROM m JOIN g USING(item_id) `+after+` ORDER BY g.latest DESC,m.seq DESC LIMIT ?) g
 JOIN highlights h USING(seq) JOIN items i ON i.id=h.item_id ORDER BY g.latest DESC,h.seq DESC`, args...)
	if err != nil {
		return nil, 0, "", err
	}
	defer rows.Close()
	var latest int64
	for rows.Next() {
		if len(found) == q.Limit {
			next = strconv.FormatInt(latest, 10) + "." + strconv.FormatInt(found[len(found)-1].seq, 10)
			break
		}
		var m highlightMatch
		i := &m.item
		if err := rows.Scan(append(m.fields(), &latest, &m.inGroup, &total, &i.ID, &i.Kind, &i.Title, &i.SourceURL, &i.SourceAgent, &i.Status, &i.BodySHA256)...); err != nil {
			return nil, 0, "", err
		}
		m.Title, m.SourceURL, m.ItemDeleted = i.Title, i.SourceURL, i.Status == "deleted"
		found = append(found, m)
	}
	return found, total, next, rows.Err()
}

func parseCursor(raw string) (latest, seq int64, ok bool) {
	a, b, _ := strings.Cut(raw, ".")
	latest, err1 := strconv.ParseInt(a, 10, 64)
	seq, err2 := strconv.ParseInt(b, 10, 64)
	return latest, seq, err1 == nil && err2 == nil
}

// Positions count UTF-16 units of the article's text without spaces, line breaks and control
// characters, because those differ between browsers and between versions of the renderer. ui.js
// counts the same way.
func isSolid(r rune) bool {
	return !unicode.IsSpace(r) && !unicode.IsControl(r) && r != '\ufeff'
}

func solid(s string) string {
	return strings.Map(func(r rune) rune {
		if isSolid(r) {
			return r
		}
		return -1
	}, s)
}

func utf16Len(s string) int {
	n := 0
	for _, r := range s {
		n += max(1, utf16.RuneLen(r))
	}
	return n
}

// solidText returns the solid text of rendered HTML.
func solidText(rendered string) string {
	var out strings.Builder
	out.Grow(len(rendered))
	z := html.NewTokenizer(strings.NewReader(rendered))
	for {
		switch z.Next() {
		case html.ErrorToken:
			return out.String()
		case html.TextToken:
			out.WriteString(solid(string(z.Text())))
		}
	}
}

// locate finds a highlight in the solid text of its article. Of several places with the same
// words it takes the one whose surroundings match best. It reports nothing rather than guess:
// most of the surroundings must match, and equal places are told apart only by the exact position.
func locate(article string, h Highlight) (start int, ok bool) {
	text, prefix, suffix := solid(h.Text), solid(h.Prefix), solid(h.Suffix)
	if text == "" {
		return 0, false
	}
	best, ties, exact := -1, 0, false
	units, counted := 0, 0
	for from := 0; ; {
		k := strings.Index(article[from:], text)
		if k < 0 {
			break
		}
		at := from + k
		units += utf16Len(article[counted:at])
		counted = at
		score := commonSuffix(article[:at], prefix) + commonPrefix(article[at+len(text):], suffix)
		switch {
		case score > best:
			best, ties, start, exact = score, 1, units, units == h.Position
		case score == best:
			ties++
			if units == h.Position {
				start, exact = units, true
			}
		}
		_, size := utf8.DecodeRuneInString(article[at:])
		from = at + size
	}
	around := len(prefix) + len(suffix)
	if best < 0 || around > 0 && best*2 <= around || ties > 1 && !exact {
		return 0, false
	}
	return start, true
}

func commonPrefix(a, b string) int {
	n := 0
	for n < len(a) && n < len(b) && a[n] == b[n] {
		n++
	}
	return n
}

func commonSuffix(a, b string) int {
	n := 0
	for n < len(a) && n < len(b) && a[len(a)-1-n] == b[len(b)-1-n] {
		n++
	}
	return n
}

// placeCache remembers where highlights are. Neither an article nor the words of a highlight ever
// change, so an answer holds until the hub restarts, perhaps with a new renderer.
type placeCache struct {
	mu     sync.Mutex
	places map[string]*int // nil when the passage cannot be found
}

const maxPlaces = 20000

// place fills in Start for highlights of one article.
func (s *Store) place(i Item, highlights []*Highlight) error {
	if i.Kind != "article" || i.Status == "deleted" || i.BodySHA256 == "" {
		return nil
	}
	c := &s.places
	c.mu.Lock()
	missing := highlights[:0:0]
	for _, h := range highlights {
		if start, ok := c.places[h.ID]; ok {
			h.Start = start
		} else {
			missing = append(missing, h)
		}
	}
	c.mu.Unlock()
	if len(missing) == 0 {
		return nil
	}
	article, err := s.rendering(i, false)
	if err != nil {
		return err
	}
	text := solidText(article.html)
	for _, h := range missing {
		if start, ok := locate(text, *h); ok {
			h.Start = &start
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.places == nil || len(c.places) > maxPlaces {
		c.places = map[string]*int{}
	}
	for _, h := range missing {
		c.places[h.ID] = h.Start
	}
	return nil
}

func (s *Store) placeMatches(found []highlightMatch) error {
	for from := 0; from < len(found); {
		group := []*Highlight{}
		to := from
		for ; to < len(found) && found[to].ItemID == found[from].ItemID; to++ {
			group = append(group, &found[to].Highlight)
		}
		if err := s.place(found[from].item, group); err != nil {
			return err
		}
		from = to
	}
	return nil
}

func highlightError(w http.ResponseWriter, err error) {
	var input inputError
	switch {
	case errors.As(err, &input):
		fail(w, 400, err.Error())
	case errors.Is(err, errHighlightID):
		fail(w, 409, err.Error())
	case errors.Is(err, sql.ErrNoRows):
		fail(w, 404, "highlight not found")
	default:
		failed(w, err)
	}
}

// respondHighlight answers with one highlight and its place in the article.
func (s *Store) respondHighlight(w http.ResponseWriter, h Highlight, err error) {
	if err != nil {
		highlightError(w, err)
		return
	}
	i, err := s.Get(h.ItemID)
	if err == nil {
		err = s.place(i, []*Highlight{&h})
	}
	if !failed(w, err) {
		writeJSON(w, h)
	}
}

func (s *Store) itemHighlights(w http.ResponseWriter, r *http.Request) {
	i, err := s.Get(r.PathValue("id"))
	if failed(w, err) {
		return
	}
	list, err := s.ItemHighlights(r.Context(), i.ID)
	if failed(w, err) {
		return
	}
	all := make([]*Highlight, len(list))
	for k := range list {
		all[k] = &list[k]
	}
	if !failed(w, s.place(i, all)) {
		writeJSON(w, map[string]any{"highlights": list})
	}
}

func (s *Store) addHighlight(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID       string `json:"id"`
		Text     string `json:"text"`
		Prefix   string `json:"prefix"`
		Suffix   string `json:"suffix"`
		Position int    `json:"position"`
		Note     string `json:"note"`
	}
	if err := decode(http.MaxBytesReader(w, r.Body, 256<<10), &in); err != nil {
		badInput(w, err)
		return
	}
	id, err := uuid.Parse(in.ID)
	if in.ID == "" {
		id, err = uuid.NewRandom()
	}
	if err != nil {
		fail(w, 400, "id must be a UUID")
		return
	}
	h, err := s.AddHighlight(r.Context(), Highlight{ID: id.String(), ItemID: r.PathValue("id"), Text: in.Text,
		Prefix: in.Prefix, Suffix: in.Suffix, Position: in.Position, Note: in.Note})
	if errors.Is(err, sql.ErrNoRows) {
		fail(w, 404, "this article is not in the library")
		return
	}
	s.respondHighlight(w, h, err)
}

func (s *Store) patchHighlight(w http.ResponseWriter, r *http.Request) {
	note, ok := decodeNote(w, r)
	if !ok {
		return
	}
	h, err := s.SetHighlightNote(r.Context(), r.PathValue("id"), note)
	s.respondHighlight(w, h, err)
}

func (s *Store) deleteHighlight(w http.ResponseWriter, r *http.Request) {
	if err := s.DeleteHighlight(r.Context(), r.PathValue("id")); err != nil {
		highlightError(w, err)
		return
	}
	writeJSON(w, map[string]string{"deleted": r.PathValue("id")})
}

func (s *Store) restoreHighlight(w http.ResponseWriter, r *http.Request) {
	h, err := s.RestoreHighlight(r.Context(), r.PathValue("id"))
	s.respondHighlight(w, h, err)
}

func parseHighlightQuery(v url.Values) (highlightQuery, error) {
	q := highlightQuery{Text: strings.TrimSpace(v.Get("q")), ItemID: v.Get("item"), After: v.Get("after"), Limit: highlightsPage}
	if len(q.Text) > 1024 {
		return q, inputError("search too long")
	}
	switch v.Get("notes") {
	case "", "0", "false":
	case "1", "true":
		q.Notes = true
	default:
		return q, inputError("notes must be true or false")
	}
	if raw := v.Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > maxHighlightsPage {
			return q, inputError("limit must be between 1 and 200")
		}
		q.Limit = n
	}
	return q, nil
}

func (s *Store) findHighlights(w http.ResponseWriter, r *http.Request) {
	q, err := parseHighlightQuery(r.URL.Query())
	if err != nil {
		highlightError(w, err)
		return
	}
	found, total, next, err := s.FindHighlights(r.Context(), q)
	if err == nil {
		err = s.placeMatches(found)
	}
	if err != nil {
		highlightError(w, err)
		return
	}
	if found == nil {
		found = []highlightMatch{} // [] in JSON, not null
	}
	writeJSON(w, struct {
		Highlights []highlightMatch `json:"highlights"`
		Total      int              `json:"total"`
		Next       string           `json:"next,omitempty"`
	}{found, total, next})
}
