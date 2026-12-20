package hub

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"mime"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"
)

func Handler(s *Store, login string) http.Handler {
	mux := http.NewServeMux()
	scheme := "http"
	if login != "" {
		scheme = "https"
	}
	mux.HandleFunc("GET /connect", connect(scheme))
	mux.HandleFunc("GET /v1/hub", identify)
	mux.HandleFunc("POST /read/{id}/position", s.position)
	mux.HandleFunc("GET /figures/{hash}", s.figure)
	mux.HandleFunc("GET /library", s.library)
	mux.HandleFunc("GET /read/{id}", s.reader)
	mux.HandleFunc("POST /library/{id}/{action}", s.move)
	for _, asset := range []string{"style.css", "ui.js", "hills.svg", "favicon.svg", "favicon.ico", "apple-touch-icon.png"} {
		mux.HandleFunc("GET /"+asset, func(w http.ResponseWriter, r *http.Request) { http.ServeFileFS(w, r, web, asset) })
	}
	mux.HandleFunc("GET /v1/items", s.manifest)
	mux.HandleFunc("GET /v1/items/{id}/body", s.body)
	mux.HandleFunc("POST /v1/items", s.ingest)
	mux.HandleFunc("POST /v1/items/{id}/archive", s.mutate)
	mux.HandleFunc("DELETE /v1/items/{id}", s.mutate)
	protected := http.NewCrossOriginProtection().Handler(mux)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "private, no-cache")
		w.Header().Set("Referrer-Policy", "no-referrer")
		if login != "" {
			if r.Header.Get("Tailscale-User-Login") != login {
				fail(w, 403, "Tailread requires the owner’s Tailscale identity")
				return
			}
		} else if host := strings.Split(r.Host, ":")[0]; host != "127.0.0.1" && host != "localhost" {
			fail(w, 403, "local development only")
			return
		}
		protected.ServeHTTP(w, r)
	})
}

func fail(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]string{"error": message})
}

func failed(w http.ResponseWriter, err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, sql.ErrNoRows) {
		fail(w, 404, "item not found")
	} else {
		log.Print(err)
		fail(w, 500, "storage error")
	}
	return true
}

func respond(w http.ResponseWriter, item Item, err error) {
	if failed(w, err) {
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(item)
}

func (s *Store) manifest(w http.ResponseWriter, r *http.Request) {
	items, err := s.List()
	if failed(w, err) {
		return
	}
	if items == nil {
		items = []Item{}
	}
	data, err := json.Marshal(items)
	if failed(w, err) {
		return
	}
	w.Header().Set("ETag", fmt.Sprintf(`"%x"`, sha256.Sum256(data)))
	w.Header().Set("Content-Type", "application/json")
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(data))
}

func (s *Store) body(w http.ResponseWriter, r *http.Request) {
	item, err := s.Get(r.PathValue("id"))
	if failed(w, err) {
		return
	}
	if item.Status == "deleted" || item.BodySHA256 == "" {
		fail(w, 404, "no saved body")
		return
	}
	w.Header().Add("Vary", "Sec-Fetch-Dest")
	if item.Kind == "article" && r.Header.Get("Sec-Fetch-Dest") == "document" {
		http.Redirect(w, r, "/read/"+item.ID, http.StatusFound)
		return
	}
	etag := `"` + item.BodySHA256 + `"`
	w.Header().Set("ETag", etag)
	if item.Kind == "pdf" {
		w.Header().Set("Content-Type", "application/pdf")
	} else {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	}
	if matchETag(r.Header.Get("If-None-Match"), etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	f, err := s.openBlob(item.BodySHA256)
	if failed(w, err) {
		return
	}
	defer f.Close()
	http.ServeContent(w, r, "", time.Time{}, f)
}

func decode(reader io.Reader, dest any) error {
	dec := json.NewDecoder(reader)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dest); err != nil {
		return err
	}
	if dec.Decode(new(any)) != io.EOF {
		return errors.New("expected one JSON value")
	}
	return nil
}

func (s *Store) mutate(w http.ResponseWriter, r *http.Request) {
	status := "deleted"
	if r.Method == http.MethodPost {
		status = "archived"
		if r.ContentLength != 0 {
			var body struct {
				Archived *bool `json:"archived"`
			}
			if decode(http.MaxBytesReader(w, r.Body, 1024), &body) != nil || body.Archived == nil {
				fail(w, 400, "expected an archived boolean")
				return
			}
			if !*body.Archived {
				status = "inbox"
			}
		}
	}
	item, err := s.SetStatus(r.PathValue("id"), status)
	respond(w, item, err)
}

type submission struct {
	URL         string `json:"url"`
	Text        string `json:"text"`
	HTML        string `json:"html"`
	Title       string `json:"title"`
	SourceAgent string `json:"source_agent"`
	Note        string `json:"note"`
	RequestID   string `json:"request_id"`
}

func (s *Store) ingest(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, MaxBody+(1<<20))
	var in submission
	var data []byte
	images := figures{}
	media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	switch media {
	case "application/json":
		if err := decode(r.Body, &in); err != nil {
			badInput(w, err)
			return
		}
		if in.HTML != "" {
			if in.URL == "" || in.Text != "" {
				fail(w, 400, "provide html with its url and without text")
				return
			}
			if len(in.HTML) > maxHTML {
				fail(w, 413, "page HTML exceeds 4 MiB")
				return
			}
		} else if (in.URL == "") == (strings.TrimSpace(in.Text) == "") {
			fail(w, 400, "provide either url or text")
			return
		}
		if in.URL == "" {
			data = []byte(in.Text)
		}
	case "multipart/form-data":
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			badInput(w, err)
			return
		}
		form := r.MultipartForm
		if len(form.File) != 1 || len(form.File["file"]) != 1 {
			fail(w, 400, "expected one PDF file")
			return
		}
		part := form.File["file"][0]
		f, err := part.Open()
		if failed(w, err) {
			return
		}
		defer f.Close()
		data, err = io.ReadAll(f)
		if failed(w, err) {
			return
		}
		if !bytes.HasPrefix(data, []byte("%PDF-")) {
			fail(w, 400, "expected PDF content")
			return
		}
		in = submission{Title: r.PostForm.Get("title"), SourceAgent: r.PostForm.Get("source_agent"), Note: r.PostForm.Get("note"), RequestID: r.PostForm.Get("request_id")}
		if in.Title == "" {
			in.Title = part.Filename
		}
	default:
		fail(w, 415, "use application/json or multipart/form-data")
		return
	}
	if len(data) > MaxBody {
		fail(w, 413, "body exceeds 32 MiB")
		return
	}
	if key := r.Header.Get("Idempotency-Key"); key != "" {
		if in.RequestID != "" && key != in.RequestID {
			fail(w, 400, "conflicting request keys")
			return
		}
		in.RequestID = key
	}
	for _, v := range []string{in.Title, in.Note, in.SourceAgent, in.URL, in.RequestID} {
		if len(v) > 8192 || !utf8.ValidString(v) {
			fail(w, 400, "metadata must be UTF-8 and at most 8192 bytes per field")
			return
		}
	}
	if in.RequestID != "" {
		old, err := s.ByRequest(in.RequestID)
		if !errors.Is(err, sql.ErrNoRows) {
			respond(w, old, err)
			return
		}
	}
	item := Item{Kind: "article"}
	if in.URL != "" {
		var err error
		if in.HTML != "" {
			item, data, err = images.submitted(r.Context(), in.URL, in.HTML)
		} else {
			item, data, err = images.fetch(r.Context(), in.URL)
		}
		if err != nil {
			fail(w, 422, err.Error())
			return
		}
	} else if media == "multipart/form-data" {
		item.Kind = "pdf"
	}
	item.RequestID, item.SourceAgent, item.Note = in.RequestID, in.SourceAgent, in.Note
	if title := strings.TrimSpace(in.Title); title != "" {
		item.Title = title
	}
	if item.Title == "" {
		line, _, _ := strings.Cut(strings.TrimSpace(in.Text), "\n")
		item.Title = fmt.Sprintf("%.120s", line)
	}
	saved, err := s.put(item, data, images)
	respond(w, saved, err)
}

func badInput(w http.ResponseWriter, err error) {
	var limit *http.MaxBytesError
	if errors.As(err, &limit) {
		fail(w, 413, "request too large")
		return
	}
	fail(w, 400, "invalid request body")
}

// matchETag checks an HTTP If-None-Match header against a quoted strong ETag.
func matchETag(header, etag string) bool {
	if header == "" || etag == "" {
		return false
	}
	for header != "" {
		var part string
		part, header, _ = strings.Cut(header, ",")
		part = strings.TrimSpace(part)
		if part == "*" {
			return true
		}
		part = strings.TrimPrefix(part, "W/")
		if part == etag {
			return true
		}
	}
	return false
}
