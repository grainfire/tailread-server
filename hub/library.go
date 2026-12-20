package hub

import (
	"bytes"
	"embed"
	"golang.org/x/net/html"
	"html/template"
	"io"
	"net/http"
	"net/url"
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

//go:embed library.html reader.html connect.html style.css ui.js hills.svg favicon.svg favicon.ico apple-touch-icon.png
var web embed.FS
var pages = template.Must(template.New("").Funcs(template.FuncMap{
	"highlight": highlight,
	"percent":   func(n int) int { return (n + 50) / 100 },
	"title": func(i Item) string {
		u, err := url.Parse(i.SourceURL)
		if err != nil || u.Hostname() == "" {
			return i.Title
		}
		site, _, _ := strings.Cut(strings.TrimPrefix(u.Hostname(), "www."), ".")
		for _, sep := range []string{" - ", " | ", " – ", " — "} {
			if pos := strings.LastIndex(i.Title, sep); pos > 0 {
				for _, word := range strings.Fields(i.Title[pos+len(sep):]) {
					if strings.EqualFold(word, site) {
						return i.Title[:pos]
					}
				}
			}
		}
		return i.Title
	},
	"source": func(i Item) string {
		if u, err := url.Parse(i.SourceURL); err == nil && u.Hostname() != "" {
			return strings.TrimPrefix(u.Hostname(), "www.")
		}
		if i.SourceAgent != "" {
			return i.SourceAgent
		}
		return "Tailread"
	},
	"date": func(s string) string { d, _ := time.Parse(time.RFC3339, s); return d.Format("Jan 2, 2006") },
}).ParseFS(web, "*.html"))

func page(w http.ResponseWriter, name string, data any) {
	var buf bytes.Buffer
	if failed(w, pages.ExecuteTemplate(&buf, name, data)) {
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'self'; img-src 'self'; script-src 'self'; connect-src 'self'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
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
	items, err := s.results(r.Context(), status, q)
	if failed(w, err) {
		return
	}
	counts := map[string]int{}
	if q == "" {
		for _, key := range []string{"inbox", "archived"} {
			var n int
			if failed(w, s.db.QueryRow("SELECT count(*) FROM items WHERE status=?", key).Scan(&n)) {
				return
			}
			counts[key] = n
		}
	}
	name := "library.html"
	if r.URL.Query().Get("partial") == "1" {
		name = "results"
	}
	page(w, name, struct {
		Status, Query string
		Items         []result
		Counts        map[string]int
	}{status, q, items, counts})
}

var markdown = goldmark.New(goldmark.WithExtensions(extension.Table, extension.Strikethrough), goldmark.WithRendererOptions(renderer.WithNodeRenderers(util.Prioritized(scientificTags{}, 100))))

var htmlStart = regexp.MustCompile(`(?i)^\s*<(?:!doctype|html|body|main|article|div|p|h[1-6])(?:\s|>)`)

func renderText(data []byte, webArticle bool) (template.HTML, error) {
	if htmlStart.Match(data) {
		root, err := html.Parse(bytes.NewReader(data))
		if err != nil {
			return "", err
		}
		data = []byte(articleText(root))
		webArticle = true
	}
	if webArticle && bytes.Contains(data, []byte("\n\n\n")) && !bytes.Contains(data, []byte("## ")) && !bytes.Contains(data, []byte("```")) {
		data = structureText(string(data))
	}

	var buf bytes.Buffer
	if err := markdown.Convert(data, &buf); err != nil {
		return "", err
	}
	return template.HTML(buf.String()), nil
}

func (s *Store) reader(w http.ResponseWriter, r *http.Request) {
	i, err := s.Get(r.PathValue("id"))
	if failed(w, err) {
		return
	}
	if i.Kind != "article" || i.Status == "deleted" {
		fail(w, 404, "article unavailable")
		return
	}
	f, err := s.Body(i)
	if failed(w, err) {
		return
	}
	defer f.Close()
	data, err := io.ReadAll(f)
	if failed(w, err) {
		return
	}
	body, err := renderText(data, i.SourceURL != "")
	if failed(w, err) {
		return
	}
	var position int
	if failed(w, s.db.QueryRow("SELECT coalesce((SELECT progress FROM positions WHERE id=?),0)", i.ID).Scan(&position)) {
		return
	}
	page(w, "reader.html", struct {
		Position int
		Item
		Body    template.HTML
		Minutes int
	}{position, i, body, max(1, (len(strings.Fields(string(data)))+219)/220)})
}

func (s *Store) move(w http.ResponseWriter, r *http.Request) {
	status := "archived"
	back := "/library"
	if r.PathValue("action") == "restore" {
		status = "inbox"
		back += "?view=archived"
	} else if r.PathValue("action") != "archive" {
		http.NotFound(w, r)
		return
	}
	_, err := s.SetStatus(r.PathValue("id"), status)
	if !failed(w, err) {
		http.Redirect(w, r, back, http.StatusSeeOther)
	}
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
