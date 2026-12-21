package hub

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

type staticAsset struct {
	raw         []byte
	gzip        []byte
	etag        string
	contentType string
}

var (
	staticAssetsOnce sync.Once
	staticAssets     map[string]*staticAsset
)

func loadStaticAssets() map[string]*staticAsset {
	staticAssetsOnce.Do(func() {
		specs := []struct {
			name        string
			contentType string
			compressible bool
		}{
			{"style.css", "text/css; charset=utf-8", true},
			{"ui.js", "text/javascript; charset=utf-8", true},
			{"hills.svg", "image/svg+xml", true},
			{"favicon.svg", "image/svg+xml", true},
			{"favicon.ico", "image/x-icon", false},
			{"apple-touch-icon.png", "image/png", false},
		}
		staticAssets = make(map[string]*staticAsset, len(specs))
		for _, sp := range specs {
			raw, err := web.ReadFile(sp.name)
			if err != nil {
				panic(err)
			}
			sum := sha256.Sum256(raw)
			a := &staticAsset{
				raw:         raw,
				etag:        `"` + hex.EncodeToString(sum[:16]) + `"`,
				contentType: sp.contentType,
			}
			if sp.compressible && len(raw) >= 256 {
				a.gzip = compressGzip(raw)
			}
			staticAssets[sp.name] = a
		}
	})
	return staticAssets
}

func serveStaticAsset(a *staticAsset) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", a.contentType)
		w.Header().Set("ETag", a.etag)
		if matchETag(r.Header.Get("If-None-Match"), a.etag) {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		if a.gzip != nil && acceptsGzip(r) {
			w.Header().Add("Vary", "Accept-Encoding")
			w.Header().Set("Content-Encoding", "gzip")
			w.Header().Set("Content-Length", strconv.Itoa(len(a.gzip)))
			if r.Method != http.MethodHead {
				w.Write(a.gzip)
			}
			return
		}
		if a.gzip != nil {
			w.Header().Add("Vary", "Accept-Encoding")
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(a.raw)))
		if r.Method != http.MethodHead {
			w.Write(a.raw)
		}
	}
}

type manifestEntry struct {
	ver  uint64
	raw  []byte
	gzip []byte
	etag string
}

type manifestCache struct {
	mu  sync.RWMutex
	ent *manifestEntry
}

func newManifestCache() *manifestCache {
	return &manifestCache{}
}

func (s *Store) getManifest() (*manifestEntry, error) {
	ver := s.itemsVer.Load()
	s.manCache.mu.RLock()
	ent := s.manCache.ent
	s.manCache.mu.RUnlock()
	if ent != nil && ent.ver == ver {
		return ent, nil
	}
	items, err := s.List()
	if err != nil {
		return nil, err
	}
	if items == nil {
		items = []Item{}
	}
	data, err := json.Marshal(items)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(data)
	ent = &manifestEntry{
		ver:  ver,
		raw:  data,
		etag: `"` + hex.EncodeToString(sum[:]) + `"`,
	}
	if s.itemsVer.Load() == ver {
		s.manCache.mu.Lock()
		if s.manCache.ent == nil || s.manCache.ent.ver != ver {
			s.manCache.ent = ent
		} else {
			ent = s.manCache.ent
		}
		s.manCache.mu.Unlock()
	}
	return ent, nil
}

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
	for name, asset := range loadStaticAssets() {
		mux.HandleFunc("GET /"+name, serveStaticAsset(asset))
	}
	mux.HandleFunc("GET /v1/items", s.manifest)
	mux.HandleFunc("GET /v1/items/{id}/body", s.body)
	mux.HandleFunc("POST /v1/items", s.ingest)
	mux.HandleFunc("POST /v1/items/{id}/archive", s.mutate)
	mux.HandleFunc("DELETE /v1/items/{id}", s.mutate)
	mux.HandleFunc("GET /v1/items/{id}", s.item)
	mux.HandleFunc("PATCH /v1/items/{id}", s.patch)
	mux.HandleFunc("GET /v1/items/{id}/text", s.text)
	mux.HandleFunc("POST /v1/items/{id}/tags", s.retag)
	mux.HandleFunc("POST /v1/items/{id}/favorite", s.favorite)
	mux.HandleFunc("POST /v1/bulk", s.bulk)
	mux.HandleFunc("GET /v1/search", s.search)
	mux.HandleFunc("GET /v1/tags", s.tags)
	mux.HandleFunc("POST /library/bulk", s.libraryBulk)
	mux.HandleFunc("POST /library/undo", s.undo)
	mux.HandleFunc("GET /highlights", s.highlightsPage)
	mux.HandleFunc("GET /v1/highlights", s.findHighlights)
	mux.HandleFunc("GET /v1/items/{id}/highlights", s.itemHighlights)
	mux.HandleFunc("POST /v1/items/{id}/highlights", s.addHighlight)
	mux.HandleFunc("PATCH /v1/highlights/{id}", s.patchHighlight)
	mux.HandleFunc("DELETE /v1/highlights/{id}", s.deleteHighlight)
	mux.HandleFunc("POST /v1/highlights/{id}/restore", s.restoreHighlight)
	protected := withErrorPages(http.NewCrossOriginProtection().Handler(mux))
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
	ent, err := s.getManifest()
	if failed(w, err) {
		return
	}
	w.Header().Set("ETag", ent.etag)
	w.Header().Set("Content-Type", "application/json")
	if matchETag(r.Header.Get("If-None-Match"), ent.etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	if r.Method == http.MethodHead {
		w.Header().Set("Content-Length", strconv.Itoa(len(ent.raw)))
		w.WriteHeader(http.StatusOK)
		return
	}
	if len(ent.raw) >= 512 && acceptsGzip(r) {
		s.manCache.mu.Lock()
		if ent.gzip == nil {
			ent.gzip = compressGzip(ent.raw)
		}
		gz := ent.gzip
		s.manCache.mu.Unlock()
		w.Header().Add("Vary", "Accept-Encoding")
		w.Header().Set("Content-Encoding", "gzip")
		w.Header().Set("Content-Length", strconv.Itoa(len(gz)))
		w.Write(gz)
		return
	}
	if len(ent.raw) >= 512 {
		w.Header().Add("Vary", "Accept-Encoding")
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(ent.raw)))
	w.Write(ent.raw)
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
	RequestID   string   `json:"request_id"`
	Tags        []string `json:"tags"`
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
		mr, err := r.MultipartReader()
		if err != nil {
			badInput(w, err)
			return
		}
		var sawFile bool
		var fileName string
		var sawTitle, sawAgent, sawNote, sawReqID bool
		for {
			part, err := mr.NextPart()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				badInput(w, err)
				return
			}
			formName := part.FormName()
			if formName == "file" {
				if sawFile {
					part.Close()
					fail(w, 400, "expected one PDF file")
					return
				}
				sawFile = true
				fileName = part.FileName()
				data, err = io.ReadAll(io.LimitReader(part, MaxBody+1))
				part.Close()
				if err != nil {
					badInput(w, err)
					return
				}
				if len(data) > MaxBody {
					fail(w, 413, "body exceeds 32 MiB")
					return
				}
				continue
			}
			if part.FileName() != "" {
				part.Close()
				fail(w, 400, "expected one PDF file")
				return
			}
			val, err := io.ReadAll(io.LimitReader(part, 8193))
			part.Close()
			if err != nil {
				badInput(w, err)
				return
			}
			switch formName {
			case "title":
				if !sawTitle {
					in.Title, sawTitle = string(val), true
				}
			case "source_agent":
				if !sawAgent {
					in.SourceAgent, sawAgent = string(val), true
				}
			case "note":
				if !sawNote {
					in.Note, sawNote = string(val), true
				}
			case "request_id":
				if !sawReqID {
					in.RequestID, sawReqID = string(val), true
				}
			case "tags":
				if len(in.Tags) > maxTagsPerItem {
					fail(w, 400, errTooManyTags.Error())
					return
				}
				in.Tags = append(in.Tags, string(val))
			}
		}
		if !sawFile {
			fail(w, 400, "expected one PDF file")
			return
		}
		if !bytes.HasPrefix(data, []byte("%PDF-")) {
			fail(w, 400, "expected PDF content")
			return
		}
		if in.Title == "" {
			in.Title = fileName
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
	tags, err := normalizeTags(in.Tags)
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	if in.Note, err = normalizeNote(in.Note); err != nil {
		fail(w, 400, err.Error())
		return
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
	item.RequestID, item.SourceAgent, item.Note, item.Tags = in.RequestID, in.SourceAgent, in.Note, tags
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
