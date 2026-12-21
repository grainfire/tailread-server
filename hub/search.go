package hub

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"html/template"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

const removeSearchTriggerV2 = `
 DROP TRIGGER IF EXISTS remove_search;
 CREATE TRIGGER remove_search AFTER UPDATE OF status ON items WHEN new.status='deleted' BEGIN
 DELETE FROM library_fts WHERE rowid=old.rowid;
 DELETE FROM positions WHERE id=new.id;
 DELETE FROM illustrations WHERE id=new.id;
 END;`

func (s *Store) initLibrary() error {
	_, err := s.db.Exec(`
 CREATE INDEX IF NOT EXISTS by_status ON items(status);
 CREATE TABLE IF NOT EXISTS positions(id TEXT PRIMARY KEY, progress INTEGER NOT NULL);
 CREATE VIRTUAL TABLE IF NOT EXISTS library_fts USING fts5(item_id UNINDEXED, metadata, body);
 CREATE TABLE IF NOT EXISTS figures(hash TEXT PRIMARY KEY, media TEXT, data BLOB);
 CREATE TABLE IF NOT EXISTS illustrations(id TEXT, hash TEXT, PRIMARY KEY(hash,id));`)
	if err != nil {
		return err
	}
	var version int
	if err = s.db.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version >= 2 {
		_, err = s.db.Exec(`CREATE TRIGGER IF NOT EXISTS remove_search AFTER UPDATE OF status ON items WHEN new.status='deleted' BEGIN
 DELETE FROM library_fts WHERE rowid=old.rowid;
 DELETE FROM positions WHERE id=new.id;
 DELETE FROM illustrations WHERE id=new.id;
 END;`)
		return err
	}
	if version == 1 {
		tx, err := s.db.Begin()
		if err != nil {
			return err
		}
		defer tx.Rollback()
		if _, err = tx.Exec(`
 DROP TRIGGER IF EXISTS remove_search;
 CREATE VIRTUAL TABLE library_fts_v2 USING fts5(item_id UNINDEXED, metadata, body);
 INSERT INTO library_fts_v2(rowid, item_id, metadata, body)
 SELECT items.rowid, f.item_id, f.metadata, f.body
 FROM library_fts f
 JOIN items ON items.id = f.item_id
 WHERE items.status != 'deleted'
 GROUP BY items.rowid;
 DROP TABLE library_fts;
 ALTER TABLE library_fts_v2 RENAME TO library_fts;` + removeSearchTriggerV2 + `
 PRAGMA user_version=2;`); err != nil {
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		_, _ = s.db.Exec("PRAGMA shrink_memory")
		return nil
	}

	// version == 0: fresh library or upgrade from pre-FTS schema.
	type indexedRow struct {
		rowID int64
		item  Item
	}
	rows, err := s.db.Query("SELECT rowid," + columns + " FROM items WHERE status!='deleted' ORDER BY rowid ASC")
	if err != nil {
		return err
	}
	var pending []indexedRow
	for rows.Next() {
		var r indexedRow
		if err := rows.Scan(&r.rowID, &r.item.ID, &r.item.Kind, &r.item.Title, &r.item.SourceURL, &r.item.SourceAgent, &r.item.Note,
			&r.item.Status, &r.item.BodySHA256, &r.item.BodyBytes, &r.item.RequestID, &r.item.CreatedAt, &r.item.UpdatedAt); err != nil {
			rows.Close()
			return err
		}
		pending = append(pending, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()

	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec("DELETE FROM library_fts"); err != nil {
		return err
	}
	for _, r := range pending {
		var data []byte
		if r.item.BodySHA256 != "" {
			if !validHexDigest(r.item.BodySHA256) {
				return errors.New("invalid blob digest")
			}
			data, err = os.ReadFile(filepath.Join(s.blobs, r.item.BodySHA256))
			if err != nil {
				return err
			}
		}
		if err := indexItem(tx, r.rowID, r.item, searchable(r.item, data)); err != nil {
			return err
		}
	}
	if _, err = tx.Exec(removeSearchTriggerV2 + " PRAGMA user_version=2;"); err != nil {
		return err
	}
	return tx.Commit()
}

var (
	pdfToTextOnce sync.Once
	pdfToTextPath string
)

func pdfText(data []byte) string {
	pdfToTextOnce.Do(func() {
		if program, err := exec.LookPath("pdftotext"); err == nil {
			pdfToTextPath = program
		} else {
			pdfToTextPath = "/opt/homebrew/bin/pdftotext"
		}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, pdfToTextPath, "-enc", "UTF-8", "-", "-")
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
	if i.Kind == "pdf" {
		return pdfText(data)
	}
	return string(data)
}

func itemMeta(i Item) string {
	date, _ := time.Parse(time.RFC3339, i.CreatedAt)
	meta := strings.Join([]string{i.Title, i.Note, i.SourceURL, i.SourceAgent, i.CreatedAt, date.Format("Jan 2, 2006"), i.Kind}, " ")
	if len(i.Tags) > 0 {
		meta += " " + strings.Join(i.Tags, " ")
	}
	return meta
}

func (s *Store) indexItemStmt(tx *sql.Tx, rowID int64, i Item, body string) error {
	_, err := tx.Stmt(s.stmts.insertFTS).Exec(rowID, i.ID, itemMeta(i), body)
	return err
}

func indexItem(tx *sql.Tx, rowID int64, i Item, body string) error {
	_, err := tx.Exec("INSERT INTO library_fts(rowid,item_id,metadata,body) VALUES(?,?,?,?)", rowID, i.ID, itemMeta(i), body)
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
	rawTerms := words.FindAllString(q, 24)
	if len(rawTerms) == 0 {
		return nil, nil
	}
	ftsTerms := make([]string, len(rawTerms))
	lowerTerms := make([]string, len(rawTerms))
	allASCII := true
	for k, t := range rawTerms {
		ftsTerms[k] = `"` + t + `"*`
		lt := strings.ToLower(t)
		lowerTerms[k] = lt
		if allASCII && !isASCII(lt) {
			allASCII = false
		}
	}
	// Put the longest term first as the primary anchor (most selective).
	anchorIdx := 0
	for i := 1; i < len(lowerTerms); i++ {
		if len(lowerTerms[i]) > len(lowerTerms[anchorIdx]) {
			anchorIdx = i
		}
	}
	if anchorIdx != 0 {
		lowerTerms[0], lowerTerms[anchorIdx] = lowerTerms[anchorIdx], lowerTerms[0]
	}

	rows, err := s.stmts.search.QueryContext(ctx, status, strings.Join(ftsTerms, " AND "))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []result
	var cleanBuf, hlBuf strings.Builder
	for rows.Next() {
		var x result
		var body string
		x.Status = status
		if err = rows.Scan(&x.ID, &x.Kind, &x.Title, &x.SourceURL, &x.SourceAgent, &x.Note, &x.CreatedAt, &x.Progress, &body); err != nil {
			return nil, err
		}
		if body != "" {
			x.Excerpt = extractExcerptBuf(body, lowerTerms, allASCII, &cleanBuf, &hlBuf)
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// titlesFirst moves items whose title has every search word to the front. Order within each part
// stays the same.
func titlesFirst(items []result, q string) {
	terms := words.FindAllString(strings.ToLower(q), 24)
	inTitle := make([]result, 0, len(items))
	rest := make([]result, 0, len(items))
	for _, x := range items {
		_, title := displaySourceAndTitle(x.Item)
		if slices.ContainsFunc(terms, func(t string) bool { return findTermPrefix(title, t, isASCII(t)) < 0 }) {
			rest = append(rest, x)
		} else {
			inTitle = append(inTitle, x)
		}
	}
	copy(items[copy(items, inTitle):], rest)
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

var highlightReplacer = strings.NewReplacer("\x01", "<mark>", "\x02", "</mark>")

func highlight(text string) template.HTML {
	escaped := template.HTMLEscapeString(text)
	return template.HTML(highlightReplacer.Replace(escaped))
}

func isASCII(s string) bool {
	for i := range len(s) {
		if s[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

func isASCIIWordByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
}

func isWordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsNumber(r) || unicode.IsMark(r)
}

func asciiLower(b byte) byte {
	if b >= 'A' && b <= 'Z' {
		return b + ('a' - 'A')
	}
	return b
}

// findTermPrefix finds the first word-boundary prefix match of lowerTerm in s.
func findTermPrefix(s, lowerTerm string, asciiTerm bool) int {
	if len(lowerTerm) == 0 || len(s) < len(lowerTerm) {
		return -1
	}
	if asciiTerm {
		c0 := lowerTerm[0]
		c0u := c0
		if c0 >= 'a' && c0 <= 'z' {
			c0u = c0 - ('a' - 'A')
		}
		n := len(s)
		m := len(lowerTerm)
		limit := n - m
		for i := 0; i <= limit; i++ {
			b := s[i]
			if b != c0 && b != c0u {
				continue
			}
			// Check word boundary before i.
			if i > 0 {
				prev := s[i-1]
				if prev < utf8.RuneSelf {
					if isASCIIWordByte(prev) {
						continue
					}
				} else {
					r, _ := utf8.DecodeLastRuneInString(s[:i])
					if isWordRune(r) {
						continue
					}
				}
			}
			// Check remaining bytes of lowerTerm.
			match := true
			for j := 1; j < m; j++ {
				if asciiLower(s[i+j]) != lowerTerm[j] {
					match = false
					break
				}
			}
			if match {
				return i
			}
		}
		return -1
	}
	// Non-ASCII fallback: walk runes word by word.
	i := 0
	for i < len(s) {
		r, sz := utf8.DecodeRuneInString(s[i:])
		if !isWordRune(r) {
			i += sz
			continue
		}
		start := i
		i += sz
		for i < len(s) {
			r2, sz2 := utf8.DecodeRuneInString(s[i:])
			if !isWordRune(r2) {
				break
			}
			i += sz2
		}
		if strings.HasPrefix(strings.ToLower(s[start:i]), lowerTerm) {
			return start
		}
	}
	return -1
}

// extractExcerpt locates the matching passage in body and highlights matching prefixes.
func extractExcerpt(body string, lowerTerms []string, allASCII bool) string {
	var cleanBuf, hlBuf strings.Builder
	return extractExcerptBuf(body, lowerTerms, allASCII, &cleanBuf, &hlBuf)
}

func extractExcerptBuf(body string, lowerTerms []string, allASCII bool, cleanBuf, hlBuf *strings.Builder) string {
	pos := -1
	for _, t := range lowerTerms {
		if p := findTermPrefix(body, t, allASCII); p >= 0 {
			pos = p
			break
		}
	}
	if pos < 0 {
		return ""
	}

	// Narrow to the containing paragraph around pos (bounded to ~360 bytes each way).
	winStart := max(0, pos-360)
	for winStart > 0 && winStart < len(body) && !utf8.RuneStart(body[winStart]) {
		winStart++
	}
	winEnd := min(len(body), pos+420)
	for winEnd < len(body) && !utf8.RuneStart(body[winEnd]) {
		winEnd++
	}

	paraStart := winStart
	if idx := lastParagraphBreak(body[winStart:pos]); idx >= 0 {
		paraStart = winStart + idx
	}
	paraEnd := winEnd
	if idx := firstParagraphBreak(body[pos:winEnd]); idx >= 0 {
		paraEnd = pos + idx
	}
	para := body[paraStart:paraEnd]
	relPos := pos - paraStart

	sentStart, sentEnd := sentenceBounds(para, relPos, relPos+len(lowerTerms[0]))
	slice := para[sentStart:sentEnd]

	cleanPreviewMarkupBuf(cleanBuf, slice)
	return highlightTermsInSnippetBuf(hlBuf, cleanBuf.String(), lowerTerms, allASCII)
}

func lastParagraphBreak(s string) int {
	for end := len(s); end > 1; {
		i := strings.LastIndexByte(s[:end], '\n')
		if i <= 0 {
			return -1
		}
		j := i - 1
		if j >= 0 && s[j] == '\r' {
			j--
		}
		for j >= 0 && (s[j] == ' ' || s[j] == '\t') {
			j--
		}
		if j >= 0 && s[j] == '\n' {
			return i + 1
		}
		end = i
	}
	return -1
}

func firstParagraphBreak(s string) int {
	off := 0
	for off < len(s)-1 {
		idx := strings.IndexByte(s[off:], '\n')
		if idx < 0 {
			return -1
		}
		i := off + idx
		j := i + 1
		for j < len(s) && (s[j] == ' ' || s[j] == '\t') {
			j++
		}
		if j < len(s) && s[j] == '\r' {
			j++
		}
		if j < len(s) && s[j] == '\n' {
			return i
		}
		off = i + 1
	}
	return -1
}

func isSentenceStop(r rune) bool {
	return r == '.' || r == '!' || r == '?' || r == '。' || r == '！' || r == '？'
}

func sentenceBounds(s string, first, last int) (int, int) {
	start, end := 0, len(s)
	for i := 0; i < len(s); {
		b := s[i]
		if b < utf8.RuneSelf {
			if b == '.' || b == '!' || b == '?' {
				j := i + 1
				for j < len(s) && (s[j] == ' ' || s[j] == '\t' || s[j] == '\n') {
					j++
				}
				if j > i+1 {
					if j <= first {
						start = j
					}
					if i > last {
						end = j
						break
					}
					i = j
					continue
				}
			}
			i++
			continue
		}
		r, sz := utf8.DecodeRuneInString(s[i:])
		if isSentenceStop(r) {
			j := i + sz
			wsStart := j
			for j < len(s) && (s[j] == ' ' || s[j] == '\t' || s[j] == '\n') {
				j++
			}
			if j > wsStart {
				if j <= first {
					start = j
				}
				if i > last {
					end = j
					break
				}
				i = j
				continue
			}
		}
		i += sz
	}
	return start, end
}

// cleanPreviewMarkup strips markdown links, figure refs, <sup>/<sub>, backticks, **, and escapes,
// and collapses runs of whitespace into single spaces.
func cleanPreviewMarkup(s string) string {
	var out strings.Builder
	cleanPreviewMarkupBuf(&out, s)
	return out.String()
}

func cleanPreviewMarkupBuf(out *strings.Builder, s string) {
	out.Reset()
	s = strings.TrimLeft(s, "# \n\r\t")
	if out.Cap() < len(s) {
		out.Grow(len(s))
	}
	inSpace := false
	writeByte := func(b byte) {
		if b == ' ' || b == '\t' || b == '\n' || b == '\r' {
			if out.Len() > 0 {
				inSpace = true
			}
			return
		}
		if inSpace {
			out.WriteByte(' ')
			inSpace = false
		}
		out.WriteByte(b)
	}
	i := 0
	for i < len(s) {
		b := s[i]
		switch b {
		case '\\':
			if i+1 < len(s) {
				next := s[i+1]
				if next == '[' || next == ']' || next == '_' || next == '*' {
					writeByte(next)
					i += 2
					continue
				}
			}
			writeByte(b)
			i++
		case '`':
			for i < len(s) && s[i] == '`' {
				i++
			}
		case '*':
			if i+1 < len(s) && s[i+1] == '*' {
				i += 2
				continue
			}
			writeByte(b)
			i++
		case '<':
			if skip := skipSupSub(s[i:]); skip > 0 {
				i += skip
				continue
			}
			writeByte(b)
			i++
		case '[':
			if closeBracket := strings.IndexByte(s[i+1:], ']'); closeBracket >= 0 {
				label := s[i+1 : i+1+closeBracket]
				if !strings.ContainsAny(label, "[]") {
					after := i + 1 + closeBracket + 1
					if urlLen := matchPreviewURLTarget(s[after:]); urlLen > 0 {
						for k := range len(label) {
							writeByte(label[k])
						}
						i = after + urlLen
						continue
					}
				}
			}
			writeByte(b)
			i++
		case ']':
			if urlLen := matchPreviewURLTarget(s[i+1:]); urlLen > 0 {
				i += 1 + urlLen
				continue
			}
			if figLen := matchPreviewFigureTarget(s[i+1:]); figLen > 0 {
				i += 1 + figLen
				continue
			}
			writeByte(b)
			i++
		default:
			writeByte(b)
			i++
		}
	}
}

func skipSupSub(s string) int {
	for _, tag := range []string{"<sup>", "</sup>", "<sub>", "</sub>"} {
		if strings.HasPrefix(s, tag) {
			return len(tag)
		}
	}
	return 0
}

func matchPreviewURLTarget(s string) int {
	if !strings.HasPrefix(s, "(<http://") && !strings.HasPrefix(s, "(<https://") {
		return 0
	}
	gt := strings.IndexByte(s[2:], '>')
	if gt < 0 {
		return 0
	}
	end := 2 + gt + 1
	if end < len(s) && s[end] == ')' {
		return end + 1
	}
	return 0
}

func matchPreviewFigureTarget(s string) int {
	// Matches (/figures/<64 hex chars>)
	const prefix = "(/figures/"
	const total = len(prefix) + 64 + 1
	if len(s) < total || !strings.HasPrefix(s, prefix) || s[total-1] != ')' {
		return 0
	}
	for i := len(prefix); i < len(prefix)+64; i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return 0
		}
	}
	return total
}

func highlightTermsInSnippetBuf(out *strings.Builder, s string, lowerTerms []string, allASCII bool) string {
	out.Reset()
	if out.Cap() < len(s)+16 {
		out.Grow(len(s) + 16)
	}
	matched := false
	wordCount := 0
	i := 0
	for i < len(s) {
		b := s[i]
		if b < utf8.RuneSelf {
			if !isASCIIWordByte(b) {
				out.WriteByte(b)
				i++
				continue
			}
		} else {
			r, sz := utf8.DecodeRuneInString(s[i:])
			if !isWordRune(r) {
				out.WriteString(s[i : i+sz])
				i += sz
				continue
			}
		}
		wordCount++
		if wordCount > 40 {
			out.WriteString("…")
			break
		}
		start := i
		for i < len(s) {
			b2 := s[i]
			if b2 < utf8.RuneSelf {
				if !isASCIIWordByte(b2) {
					break
				}
				i++
			} else {
				r2, sz2 := utf8.DecodeRuneInString(s[i:])
				if !isWordRune(r2) {
					break
				}
				i += sz2
			}
		}
		word := s[start:i]
		hit := false
		if allASCII {
			for _, t := range lowerTerms {
				if len(word) >= len(t) && asciiHasPrefixFold(word, t) {
					hit = true
					break
				}
			}
		} else {
			lw := strings.ToLower(word)
			for _, t := range lowerTerms {
				if strings.HasPrefix(lw, t) {
					hit = true
					break
				}
			}
		}
		if hit {
			matched = true
			out.WriteByte(1)
			out.WriteString(word)
			out.WriteByte(2)
		} else {
			out.WriteString(word)
		}
	}
	if !matched {
		return ""
	}
	return strings.TrimSpace(out.String())
}

func asciiHasPrefixFold(word, lowerPrefix string) bool {
	for i := range len(lowerPrefix) {
		if asciiLower(word[i]) != lowerPrefix[i] {
			return false
		}
	}
	return true
}

func passage(snippet string) string {
	if snippet == "" {
		return ""
	}
	best := ""
	score := 0
	rest := snippet
	for {
		cut := firstParagraphBreak(rest)
		var p string
		if cut < 0 {
			p = rest
		} else {
			p = rest[:cut]
		}
		if count := strings.Count(p, "\x01"); count > score {
			best, score = p, count
		}
		if cut < 0 {
			break
		}
		// Advance past paragraph break.
		j := cut + 1
		for j < len(rest) && (rest[j] == ' ' || rest[j] == '\t' || rest[j] == '\r' || rest[j] == '\n') {
			j++
		}
		rest = rest[j:]
	}
	first, last := strings.IndexByte(best, 1), strings.LastIndexByte(best, 2)
	if first < 0 || last < first {
		return ""
	}
	start, end := sentenceBounds(best, first, last)
	return cleanPreviewMarkup(best[start:end])
}
