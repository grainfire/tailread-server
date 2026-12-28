package hub

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"embed"
	"encoding/hex"
	"golang.org/x/net/html"
	"html/template"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/renderer"
	"github.com/yuin/goldmark/util"
)

//go:embed connect.html error.html style.css ui.js hills.svg favicon.svg favicon.ico apple-touch-icon.png
var web embed.FS
var pages = template.Must(template.New("").Funcs(template.FuncMap{
	"head": func(title string) template.HTML {
		return template.HTML(htmlHeadPrefix + template.HTMLEscapeString(title) + htmlHeadSuffix)
	},
	"bar": func() template.HTML { return htmlBar },
}).ParseFS(web, "*.html"))

func page(w http.ResponseWriter, status int, name string, data any) {
	var buf bytes.Buffer
	if failed(w, pages.ExecuteTemplate(&buf, name, data)) {
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", htmlCSP)
	w.WriteHeader(status)
	buf.WriteTo(w)
}

func (s *Store) library(w http.ResponseWriter, r *http.Request) {
	status := "inbox"
	if r.URL.Query().Get("view") == "archived" {
		status = "archived"
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if len(q) > 1024 {
		fail(w, 400, "search too long")
		return
	}
	partial := r.URL.Query().Get("partial") == "1"
	f, err := parseFilter(r.URL.Query())
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	f.Since, f.Until = time.Time{}, time.Time{}
	view := libraryView{Status: status, Query: q, Partial: partial, Filter: f}
	note, noted := s.notices.get(r.URL.Query().Get("notice"))

	if q == "" && !f.active() {
		itemsVer := s.itemsVer.Load()
		posVer := s.posVer.Load()
		key := libCacheKey{status: status, partial: partial}
		if ent := s.libCache.get(key, itemsVer, posVer); ent != nil {
			if noted {
				serveNoticed(w, r, ent.raw, note, view.here())
				return
			}
			var gz []byte
			if len(ent.raw) >= 512 && acceptsGzip(r) {
				s.libCache.mu.Lock()
				if ent.gzip == nil {
					ent.gzip = compressGzip(ent.raw)
				}
				gz = ent.gzip
				s.libCache.mu.Unlock()
			}
			serveHTMLBytes(w, r, ent.raw, gz, ent.etag)
			return
		}
		items, err := s.labeled(r.Context(), status, "", Filter{})
		if failed(w, err) {
			return
		}
		if view.Tags, err = s.TagCounts(r.Context()); failed(w, err) {
			return
		}
		inboxCount, archivedCount := 0, 0
		rows, err := s.stmts.statusCounts.QueryContext(r.Context())
		if failed(w, err) {
			return
		}
		for rows.Next() {
			var k string
			var n int
			if err := rows.Scan(&k, &n); err != nil {
				rows.Close()
				failed(w, err)
				return
			}
			switch k {
			case "inbox":
				inboxCount = n
			case "archived":
				archivedCount = n
			}
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			failed(w, err)
			return
		}
		rows.Close()

		est := 4096 + len(items)*2200
		buf := bytes.NewBuffer(make([]byte, 0, est))
		view.Items, view.Inbox, view.Archived = items, inboxCount, archivedCount
		renderLibraryView(buf, view)
		raw := buf.Bytes()
		sum := sha256.Sum256(raw)
		etag := `"` + hex.EncodeToString(sum[:16]) + `"`
		ent := &libCacheEntry{
			itemsVer: itemsVer,
			posVer:   posVer,
			raw:      raw,
			etag:     etag,
		}
		if len(raw) >= 512 && acceptsGzip(r) {
			ent.gzip = compressGzip(raw)
		}
		// Only cache if no concurrent write happened during build.
		if s.itemsVer.Load() == itemsVer && s.posVer.Load() == posVer {
			s.libCache.set(key, ent)
		}
		if noted {
			serveNoticed(w, r, raw, note, view.here())
			return
		}
		serveHTMLBytes(w, r, ent.raw, ent.gzip, ent.etag)
		return
	}

	items, err := s.labeled(r.Context(), status, q, f)
	if failed(w, err) {
		return
	}
	if q != "" {
		titlesFirst(items, q)
	}
	if view.Tags, err = s.TagCounts(r.Context()); failed(w, err) {
		return
	}
	est := 4096 + len(items)*3000
	buf := getRenderBuf(est)
	defer putRenderBuf(buf)
	view.Items = items
	renderLibraryView(buf, view)
	if noted {
		serveNoticed(w, r, buf.Bytes(), note, view.here())
		return
	}
	serveHTMLBytes(w, r, buf.Bytes(), nil, "")
}

// serveNoticed adds a notice to a rendered page, which may be the shared cached copy.
func serveNoticed(w http.ResponseWriter, r *http.Request, raw []byte, n notice, back string) {
	at := bytes.Index(raw, []byte(htmlDock))
	if at < 0 {
		serveHTMLBytes(w, r, raw, nil, "")
		return
	}
	at += len(htmlDock)
	buf := getRenderBuf(len(raw) + 1024)
	defer putRenderBuf(buf)
	buf.Write(raw[:at])
	writeNotice(buf, n, back)
	buf.Write(raw[at:])
	serveHTMLBytes(w, r, buf.Bytes(), nil, "")
}

var markdown = goldmark.New(goldmark.WithExtensions(extension.NewTable(extension.WithTableCellAlignMethod(extension.TableCellAlignAttribute)), extension.Strikethrough), goldmark.WithRendererOptions(renderer.WithNodeRenderers(util.Prioritized(scientificTags{}, 100))))

var htmlStart = regexp.MustCompile(`(?i)^\s*<(?:!doctype|html|body|main|article|div|p|h[1-6])(?:\s|>)`)

// renderText returns the article as HTML and its sections.
func renderText(data []byte, webArticle bool) (template.HTML, []section, error) {
	return renderTextWith(data, webArticle, nil)
}

func renderTextWith(data []byte, webArticle bool, figureSize func(string) (int, int)) (template.HTML, []section, error) {
	if htmlStart.Match(data) {
		root, err := html.Parse(bytes.NewReader(data))
		if err != nil {
			return "", nil, err
		}
		data = []byte(articleText(root))
		webArticle = true
	}
	if webArticle && bytes.Contains(data, []byte("\n\n\n")) && !bytes.Contains(data, []byte("## ")) && !bytes.Contains(data, []byte("```")) {
		data = structureText(string(data))
	}

	var buf bytes.Buffer
	buf.Grow(len(data)*5/4 + 256)
	sections, err := parseMarkdownWith(data, &buf, figureSize)
	if err != nil {
		return "", nil, err
	}
	return template.HTML(buf.String()), sections, nil
}

func (s *Store) figureDimensions(hash string) (int, int) {
	_, data, ok := s.figCache.get(hash)
	if !ok {
		var media string
		if err := s.stmts.figure.QueryRow(hash).Scan(&media, &data); err != nil {
			return 0, 0
		}
		s.figCache.put(hash, media, data)
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return 0, 0
	}
	return cfg.Width, cfg.Height
}

// rendering returns the article's HTML from the cache, or renders it. keep caches the result.
func (s *Store) rendering(i Item, keep bool) (*renderedArticle, error) {
	webArticle := i.SourceURL != ""
	rk := renderKey{digest: i.BodySHA256, webArticle: webArticle}
	if body := s.rendered.get(rk); body != nil {
		return body, nil
	}
	path, err := s.blobPath(i.BodySHA256)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	rendered, sections, err := renderTextWith(data, webArticle, s.figureDimensions)
	if err != nil {
		return nil, err
	}
	body := &renderedArticle{key: rk, html: string(rendered), sections: sections, minutes: max(1, (countWords(data)+219)/220)}
	if keep {
		s.rendered.put(body)
	}
	return body, nil
}

func (s *Store) reader(w http.ResponseWriter, r *http.Request) {
	i, position, err := s.getWithPosition(r.PathValue("id"))
	if failed(w, err) {
		return
	}
	if i.Kind != "article" || i.Status == "deleted" || i.BodySHA256 == "" {
		fail(w, 404, "article unavailable")
		return
	}
	list := safeList(r.URL.Query().Get("back"))
	note, noted := s.notices.get(r.URL.Query().Get("notice"))
	etag := readerETag(i, position, list)
	if noted {
		etag = ""
	}
	if matchETag(r.Header.Get("If-None-Match"), etag) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", htmlCSP)
		w.Header().Set("ETag", etag)
		w.WriteHeader(http.StatusNotModified)
		return
	}
	body, err := s.rendering(i, true)
	if failed(w, err) {
		return
	}
	buf := getRenderBuf(len(body.html) + 2048 + 160*len(body.sections))
	defer putRenderBuf(buf)
	renderReaderPage(buf, i, position, body, list)
	if noted {
		serveNoticed(w, r, buf.Bytes(), note, readerLink(i.ID, list))
		return
	}
	serveHTMLBytes(w, r, buf.Bytes(), nil, etag)
}

func (s *Store) move(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	id, action := r.PathValue("id"), r.PathValue("action")
	// A form that failed to parse must not clear the note.
	if err := r.ParseForm(); err != nil {
		badInput(w, err)
		return
	}
	fallback := "/library"
	if action == actRestore {
		fallback = "/library?view=archived"
	}
	back := safeBack(r.PostForm.Get("back"), fallback)
	var done notice
	var show bool
	switch action {
	case "note":
		note := r.PostForm.Get("note")
		if r.PostForm.Has("clear") {
			note = ""
		}
		before, err := s.Get(id)
		if failed(w, err) {
			return
		}
		after, err := s.SetNote(r.Context(), id, note)
		if err != nil {
			labelError(w, err)
			return
		}
		if before.Note != "" && after.Note == "" && after.Status != "deleted" {
			done, show = notice{text: "Note removed."}, true
			// Notes from old versions can be too long to save again.
			if _, err := normalizeNote(before.Note); err == nil {
				done.undo, done.ids, done.note = "note", []string{id}, before.Note
			}
		}
	case actArchive, actRestore, actFavorite, actUnfavorite:
		// The item leaves this list, so return to its neighbor.
		if page, own := strings.CutSuffix(back, "#item-"+id); own && strings.HasPrefix(back, "/library") && action != actFavorite && action != actUnfavorite {
			next, err := s.neighbor(r.Context(), id)
			if failed(w, err) {
				return
			}
			back = page
			if next != "" {
				back += "#item-" + next
			}
		}
		changed, missing, err := s.apply(r.Context(), []string{id}, action, nil)
		if err == nil && len(missing) > 0 {
			err = sql.ErrNoRows
		}
		if failed(w, err) {
			return
		}
		done, show = changeNotice(action, changed, back)
	default:
		http.NotFound(w, r)
		return
	}
	if show {
		back = withNotice(back, s.notices.add(done))
	}
	http.Redirect(w, r, back, http.StatusSeeOther)
}

// neighbor returns the item after id in its list, or the one before it at the end.
func (s *Store) neighbor(ctx context.Context, id string) (string, error) {
	var next sql.NullString
	err := s.rdb.QueryRowContext(ctx, `SELECT coalesce(
 (SELECT id FROM items WHERE status=x.status AND rowid<x.rowid ORDER BY rowid DESC LIMIT 1),
 (SELECT id FROM items WHERE status=x.status AND rowid>x.rowid ORDER BY rowid LIMIT 1))
 FROM (SELECT rowid,status FROM items WHERE id=?) x`, id).Scan(&next)
	return next.String, err
}

// Earlier captures separated paragraphs with blank lines but omitted heading and code markup.
func structureText(text string) []byte {
	parts := strings.Split(text, "\n\n\n")
	for k, v := range parts {
		line := strings.TrimSpace(v)
		if line == "" {
			continue
		}
		first, _ := utf8.DecodeRuneInString(line)
		if strings.Contains(line, ":=") || strings.HasPrefix(line, "// ") || strings.HasPrefix(line, "var ") {
			parts[k] = "\n    " + strings.ReplaceAll(line, "\n", "\n    ")
		} else if unicode.IsUpper(first) && len(line) < 60 && !strings.ContainsAny(line, "\n.:;!?=") {
			parts[k] = "## " + line
		}
	}
	return []byte(strings.Join(parts, "\n\n"))
}
