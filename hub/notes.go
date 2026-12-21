package hub

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// A note is the owner's short plain-text reminder about an item. It lives in the
// items.note column that every library version has, so notes need no migration.

const maxNoteChars = 2000

const errNoteTooLong = inputError("a note can have at most 2000 characters")

// normalizeNote returns the note as stored: line breaks become \n, other control
// characters are dropped, and surrounding space is trimmed. An empty result clears it.
func normalizeNote(raw string) (string, error) {
	if !utf8.ValidString(raw) {
		return "", inputError("a note must be UTF-8 text")
	}
	note := strings.TrimSpace(cleanText(raw))
	if utf8.RuneCountInString(note) > maxNoteChars {
		return "", errNoteTooLong
	}
	return note, nil
}

// cleanText turns every line break into \n and drops other control characters.
func cleanText(raw string) string {
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\r', r == '\u2028', r == '\u2029':
			return '\n'
		case r == '\n' || r == '\t':
			return r
		case unicode.IsControl(r), r == '\ufeff':
			return -1
		}
		return r
	}, raw)
}

// SetNote replaces an item's note. An empty note clears it. A deleted item is
// returned unchanged, and an unchanged note keeps updated_at.
func (s *Store) SetNote(ctx context.Context, id, raw string) (Item, error) {
	note, err := normalizeNote(raw)
	if err != nil {
		return Item{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Item{}, err
	}
	defer tx.Rollback()
	var rowID int64
	var i Item
	err = tx.QueryRowContext(ctx, "SELECT rowid,"+columns+" FROM items WHERE id=?", id).Scan(&rowID, &i.ID, &i.Kind, &i.Title,
		&i.SourceURL, &i.SourceAgent, &i.Note, &i.Status, &i.BodySHA256, &i.BodyBytes, &i.RequestID, &i.CreatedAt, &i.UpdatedAt)
	if err != nil {
		return Item{}, err
	}
	if i.Status == "deleted" || i.Note == note {
		tx.Rollback()
		return s.Get(id)
	}
	if err := s.label(ctx, tx, &i); err != nil {
		return Item{}, err
	}
	i.Note = note
	i.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	if _, err := tx.ExecContext(ctx, "UPDATE items SET note=NULLIF(?,''),updated_at=? WHERE id=?", note, i.UpdatedAt, id); err != nil {
		return Item{}, err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE library_fts SET metadata=? WHERE rowid=?", itemMeta(i), rowID); err != nil {
		return Item{}, err
	}
	if err := tx.Commit(); err != nil {
		return Item{}, err
	}
	// The manifest and library caches follow itemsVer. Reader pages carry the note
	// in their ETag, and the render cache holds only article bodies.
	s.itemsVer.Add(1)
	return i, nil
}

// patch handles PATCH /v1/items/{id}: {"note":"..."} sets the note, and
// {"note":""} or {"note":null} clears it.
func (s *Store) patch(w http.ResponseWriter, r *http.Request) {
	note, ok := decodeNote(w, r)
	if !ok {
		return
	}
	item, err := s.SetNote(r.Context(), r.PathValue("id"), note)
	if err != nil {
		labelError(w, err)
		return
	}
	respond(w, item, nil)
}

func decodeNote(w http.ResponseWriter, r *http.Request) (string, bool) {
	var body map[string]json.RawMessage
	if err := decode(http.MaxBytesReader(w, r.Body, 64<<10), &body); err != nil {
		badInput(w, err)
		return "", false
	}
	raw, ok := body["note"]
	if !ok || len(body) != 1 {
		fail(w, 400, "expected a note field")
		return "", false
	}
	var note *string
	if err := json.Unmarshal(raw, &note); err != nil {
		fail(w, 400, "note must be a string or null")
		return "", false
	}
	if note == nil {
		return "", true
	}
	return *note, true
}
