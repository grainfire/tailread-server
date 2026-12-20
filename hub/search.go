package hub

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"html/template"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

func (s *Store) initLibrary() error {
	_, err := s.db.Exec(`
 CREATE INDEX IF NOT EXISTS by_status ON items(status);
 CREATE TABLE IF NOT EXISTS positions(id TEXT PRIMARY KEY, progress INTEGER NOT NULL);
 CREATE VIRTUAL TABLE IF NOT EXISTS library_fts USING fts5(item_id UNINDEXED, metadata, body);
 CREATE TABLE IF NOT EXISTS figures(hash TEXT PRIMARY KEY, media TEXT, data BLOB);
 CREATE TABLE IF NOT EXISTS illustrations(id TEXT, hash TEXT, PRIMARY KEY(hash,id));
 CREATE TRIGGER IF NOT EXISTS remove_search AFTER UPDATE OF status ON items WHEN new.status='deleted' BEGIN
 DELETE FROM library_fts WHERE item_id=new.id;
 DELETE FROM positions WHERE id=new.id;
 DELETE FROM illustrations WHERE id=new.id;
 END;`)
	if err != nil {
		return err
	}
	var version int
	if err = s.db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version >= 1 {
		return err
	}
	items, err := s.List()
	if err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, i := range items {
		if i.Status == "deleted" {
			continue
		}
		var data []byte
		if i.BodySHA256 != "" {
			if _, err := hex.DecodeString(i.BodySHA256); err != nil || len(i.BodySHA256) != 64 {
				return errors.New("invalid blob digest")
			}
			data, err = os.ReadFile(filepath.Join(s.blobs, i.BodySHA256))
			if err != nil {
				return err
			}
		}
		if err := indexItem(tx, i, searchable(i, data)); err != nil {
			return err
		}
	}
	if _, err = tx.Exec("PRAGMA user_version=1"); err != nil {
		return err
	}
	return tx.Commit()
}

func pdfText(data []byte) string {
	program, err := exec.LookPath("pdftotext")
	if err != nil {
		program = "/opt/homebrew/bin/pdftotext"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, program, "-enc", "UTF-8", "-", "-")
	cmd.Stdin = bytes.NewReader(data)
	pipe, err := cmd.StdoutPipe()
	if err != nil || cmd.Start() != nil {
		return ""
	}
	text, err := io.ReadAll(io.LimitReader(pipe, 4<<20))
	pipe.Close()
	if cmd.Wait() != nil || err != nil {
		return ""
	}
	return string(text)
}

func searchable(i Item, data []byte) string {
	var body string
	if i.Kind == "pdf" {
		body = pdfText(data)
	} else {
		body = string(data)
	}
	return body
}

func (s *Store) indexItemStmt(tx *sql.Tx, i Item, body string) error {
	date, _ := time.Parse(time.RFC3339, i.CreatedAt)
	meta := strings.Join([]string{i.Title, i.Note, i.SourceURL, i.SourceAgent, i.CreatedAt, date.Format("Jan 2, 2006"), i.Kind}, " ")
	_, err := tx.Stmt(s.stmts.insertFTS).Exec(i.ID, meta, body)
	return err
}

func indexItem(tx *sql.Tx, i Item, body string) error {
	date, _ := time.Parse(time.RFC3339, i.CreatedAt)
	meta := strings.Join([]string{i.Title, i.Note, i.SourceURL, i.SourceAgent, i.CreatedAt, date.Format("Jan 2, 2006"), i.Kind}, " ")
	_, err := tx.Exec("INSERT INTO library_fts(item_id,metadata,body) VALUES(?,?,?)", i.ID, meta, body)
	return err
}

var words = regexp.MustCompile(`[\pL\pN\pM]+`)

type result struct {
	Item
	Excerpt  string
	Progress int
}

func (s *Store) results(ctx context.Context, status, q string) ([]result, error) {
	if q == "" {
		rows, err := s.stmts.listStatus.QueryContext(ctx, status)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		var out []result
		for rows.Next() {
			var x result
			x.Status = status
			if err = rows.Scan(&x.ID, &x.Kind, &x.Title, &x.SourceURL, &x.SourceAgent, &x.Note, &x.CreatedAt, &x.Progress); err != nil {
				return nil, err
			}
			out = append(out, x)
		}
		return out, rows.Err()
	}
	terms := words.FindAllString(q, 24)
	if len(terms) == 0 {
		return nil, nil
	}
	for k, t := range terms {
		terms[k] = `"` + t + `"*`
	}
	const searchQuery = `SELECT items.id,kind,title,coalesce(source_url,''),coalesce(source_agent,''),coalesce(note,''),created_at,coalesce(progress,0),snippet(library_fts,2,char(1),char(2),'…',32) FROM library_fts CROSS JOIN items ON items.id=item_id LEFT JOIN positions USING(id) WHERE status=? AND library_fts MATCH ? ORDER BY items.rowid DESC`
	rows, err := s.rdb.QueryContext(ctx, searchQuery, status, strings.Join(terms, " AND "))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []result
	for rows.Next() {
		var x result
		x.Status = status
		if err = rows.Scan(&x.ID, &x.Kind, &x.Title, &x.SourceURL, &x.SourceAgent, &x.Note, &x.CreatedAt, &x.Progress, &x.Excerpt); err != nil {
			return nil, err
		}
		if !strings.ContainsRune(x.Excerpt, 1) {
			x.Excerpt = ""
		}
		x.Excerpt = passage(x.Excerpt)
		out = append(out, x)
	}
	return out, rows.Err()
}

func (s *Store) position(w http.ResponseWriter, r *http.Request) {
	var value *int
	if decode(http.MaxBytesReader(w, r.Body, 64), &value) != nil || value == nil || *value < 0 || *value > 10000 {
		fail(w, 400, "invalid position")
		return
	}
	res, err := s.stmts.setPosition.Exec(*value, r.PathValue("id"))
	if !failed(w, err) {
		if n, _ := res.RowsAffected(); n > 0 {
			s.posVer.Add(1)
		}
		w.WriteHeader(204)
	}
}

func highlight(text string) template.HTML {
	escaped := template.HTMLEscapeString(text)
	return template.HTML(strings.NewReplacer("\x01", "<mark>", "\x02", "</mark>").Replace(escaped))
}

var paragraphBreak = regexp.MustCompile(`\r?\n[ \t]*\r?\n+`)
var sentenceBreak = regexp.MustCompile(`[.!?。！？][ \t\n]+`)
var previewLink = regexp.MustCompile(`\[([^\[\]]+)\]\(<https?://[^>]*>\)`)
var previewMarkup = regexp.MustCompile(`</?(?:sup|sub)>|\]\(<https?://[^>]*>\)|\]\(/figures/[a-f0-9]{64}\)|\x60+|\*\*`)

func passage(snippet string) string {
	if snippet == "" {
		return ""
	}
	best := ""
	score := 0
	for _, p := range paragraphBreak.Split(snippet, -1) {
		if count := strings.Count(p, "\x01"); count > score {
			best, score = p, count
		}
	}
	first, last := strings.IndexByte(best, 1), strings.LastIndexByte(best, 2)
	if first < 0 || last < first {
		return ""
	}
	start, end := 0, len(best)
	for _, stop := range sentenceBreak.FindAllStringIndex(best, -1) {
		if stop[1] <= first {
			start = stop[1]
		}
		if stop[0] > last {
			end = stop[1]
			break
		}
	}
	text := previewLink.ReplaceAllString(best[start:end], "$1")
	text = previewMarkup.ReplaceAllString(text, "")
	text = strings.NewReplacer(`\[`, "[", `\]`, "]", `\_`, "_", `\*`, "*").Replace(text)
	return strings.Join(strings.Fields(strings.TrimLeft(text, "# \n")), " ")
}
