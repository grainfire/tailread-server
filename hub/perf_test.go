package hub

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"html/template"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
)

func TestUpgradeV1ToV2Library(t *testing.T) {
	dir := t.TempDir()
	dbPath := url.URL{Scheme: "file", Path: filepath.Join(dir, "tailread.db")}
	db, err := sql.Open("sqlite", dbPath.String())
	if err != nil {
		t.Fatal(err)
	}
	// Construct a legacy v1 schema with misaligned library_fts rowids (e.g., deleted item rowid 1,
	// inbox item rowid 2 with FTS rowid 1, archived item rowid 3 with FTS rowid 2).
	_, err = db.Exec(`
		CREATE TABLE items (
			id TEXT PRIMARY KEY,
			kind TEXT NOT NULL CHECK(kind IN ('article','pdf','link')),
			title TEXT NOT NULL,
			source_url TEXT, source_agent TEXT, note TEXT,
			status TEXT NOT NULL CHECK(status IN ('inbox','archived','deleted')),
			body_sha256 TEXT, body_bytes INTEGER NOT NULL,
			request_id TEXT UNIQUE,
			created_at TEXT NOT NULL, updated_at TEXT NOT NULL,
			CHECK((kind='link' AND body_sha256 IS NULL AND body_bytes=0)
			OR (kind!='link' AND body_sha256 IS NOT NULL AND body_bytes>0))
		);
		CREATE INDEX by_status ON items(status);
		CREATE TABLE positions(id TEXT PRIMARY KEY, progress INTEGER NOT NULL);
		CREATE VIRTUAL TABLE library_fts USING fts5(item_id UNINDEXED, metadata, body);
		CREATE TABLE figures(hash TEXT PRIMARY KEY, media TEXT, data BLOB);
		CREATE TABLE illustrations(id TEXT, hash TEXT, PRIMARY KEY(hash,id));
		CREATE TRIGGER remove_search AFTER UPDATE OF status ON items WHEN new.status='deleted' BEGIN
			DELETE FROM library_fts WHERE item_id=new.id;
			DELETE FROM positions WHERE id=new.id;
			DELETE FROM illustrations WHERE id=new.id;
		END;
		INSERT INTO items VALUES('id-del','link','Gone',NULL,NULL,NULL,'deleted',NULL,0,NULL,'2026-01-01T00:00:00Z','2026-01-01T00:00:00Z');
		INSERT INTO items VALUES('id-inbox','article','Optics Note','https://optics.example.org/a','cli','Review','inbox','0000000000000000000000000000000000000000000000000000000000000001',10,NULL,'2026-01-02T00:00:00Z','2026-01-02T00:00:00Z');
		INSERT INTO items VALUES('id-arch','article','Botany Note','https://botany.example.org/b','cli',NULL,'archived','0000000000000000000000000000000000000000000000000000000000000002',10,NULL,'2026-01-03T00:00:00Z','2026-01-03T00:00:00Z');
		INSERT INTO library_fts(item_id,metadata,body) VALUES('id-inbox','Optics Note Review','Measuring café refraction with CO<sub>2</sub> and [link](<https://optics.example.org/ref>).');
		INSERT INTO library_fts(item_id,metadata,body) VALUES('id-arch','Botany Note','Archived xylem observation.');
		PRAGMA user_version=1;
	`)
	if err != nil {
		db.Close()
		t.Fatal(err)
	}
	db.Close()

	// Opening with current Store must upgrade safely through version 2 to the current version 3.
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	var ver int
	if err := s.db.QueryRow("PRAGMA user_version").Scan(&ver); err != nil || ver != 3 {
		t.Fatalf("expected user_version=3, got %d (%v)", ver, err)
	}

	h := Handler(s, "")
	get := func(path string) string {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "http://localhost"+path, nil))
		if w.Code != 200 {
			t.Fatalf("%s: status %d: %s", path, w.Code, w.Body.String())
		}
		return w.Body.String()
	}

	// Body match + Unicode + preview cleanup.
	out := get("/library?q=refract")
	if !strings.Contains(out, "/read/id-inbox") || !strings.Contains(out, "<mark>refraction</mark>") {
		t.Fatalf("missing upgraded inbox match: %s", out)
	}
	if strings.Contains(out, "<sub>") || strings.Contains(out, "(<https://") {
		t.Fatalf("markup not cleaned in excerpt: %s", out)
	}
	// Non-ASCII term match.
	outCafe := get("/library?q=café")
	if !strings.Contains(outCafe, "<mark>café</mark>") {
		t.Fatalf("missing non-ASCII match: %s", outCafe)
	}
	// Metadata-only match has item but no false excerpt.
	outMeta := get("/library?q=Review")
	if !strings.Contains(outMeta, "/read/id-inbox") || strings.Contains(outMeta, `class="excerpt"`) {
		t.Fatalf("unexpected metadata-only excerpt: %s", outMeta)
	}
	// Archived match.
	outArch := get("/library?view=archived&q=xylem")
	if !strings.Contains(outArch, "/read/id-arch") || !strings.Contains(outArch, "<mark>xylem</mark>") {
		t.Fatalf("missing upgraded archived match: %s", outArch)
	}
	// Deletion removes upgraded item from FTS via rowid trigger.
	if _, err := s.SetStatus("id-inbox", "deleted"); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(get("/library?q=refract"), "/read/id-inbox") {
		t.Fatal("deleted upgraded item still matched search")
	}
}

func TestDirectRenderMatchesTemplateAndEscapesXSS(t *testing.T) {
	items := []result{
		{
			Item: Item{
				ID:          "art-1",
				Kind:        "article",
				Title:       `Study <script>"x"</script> - Optics`,
				SourceURL:   "https://www.optics.example.org/story?a=1&b=2",
				SourceAgent: "cli",
				Note:        `Note with <b>html</b> & "quotes"`,
				Status:      "inbox",
				CreatedAt:   "2026-03-05T14:20:00Z",
			},
			Excerpt:  "Found \x01laser\x02 <script>bad</script> result.",
			Progress: 4260,
		},
		{
			Item: Item{
				ID:        "pdf-1",
				Kind:      "pdf",
				Title:     "Spec PDF",
				Status:    "inbox",
				CreatedAt: "2026-11-19T00:00:00Z",
			},
		},
		{
			Item: Item{
				ID:        "lnk-1",
				Kind:      "link",
				Title:     "Unsafe Link",
				SourceURL: "javascript:alert(1)",
				Status:    "inbox",
				CreatedAt: "2026-12-01T00:00:00Z",
			},
		},
	}

	for _, tc := range []struct {
		status  string
		q       string
		partial bool
	}{
		{"inbox", "", false},
		{"inbox", "laser & optics", false},
		{"inbox", "laser", true},
		{"archived", "", false},
	} {
		var gotBuf bytes.Buffer
		renderLibraryPage(&gotBuf, tc.status, tc.q, items, 3, 1, tc.partial)
		got := gotBuf.String()

		if strings.Contains(got, "<script>") || strings.Contains(got, "javascript:alert") {
			t.Fatalf("unsafe HTML leaked: %s", got)
		}
		if !strings.Contains(got, "<mark>laser</mark>") {
			t.Fatalf("missing highlight mark: %s", got)
		}
		if !strings.Contains(got, "Mar 5, 2026") || !strings.Contains(got, "Nov 19, 2026") {
			t.Fatalf("date format mismatch: %s", got)
		}
		if !strings.Contains(got, "43% read") {
			t.Fatalf("missing reading progress: %s", got)
		}
		// Compare key rendered structure against template output for safe items.
		var tmplBuf bytes.Buffer
		name := "library.html"
		if tc.partial {
			name = "results"
		}
		if err := pages.ExecuteTemplate(&tmplBuf, name, struct {
			Status, Query string
			Items         []result
			Counts        map[string]int
		}{tc.status, tc.q, items, map[string]int{"inbox": 3, "archived": 1}}); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(tmplBuf.String(), "javascript:alert") {
			t.Fatal("template leaked javascript")
		}
		if !strings.Contains(got, `href="#ZgotmplZ"`) {
			t.Fatalf("expected sanitized javascript link, got: %s", got)
		}
	}

	// Reader rendering check.
	var rBuf bytes.Buffer
	renderReaderPage(&rBuf, items[0].Item, 4200, "<p>Safe body</p>", 5)
	if !strings.Contains(rBuf.String(), `data-position="4200"`) || !strings.Contains(rBuf.String(), "5 min read") || strings.Contains(rBuf.String(), "<script>") {
		t.Fatalf("unexpected reader HTML: %s", rBuf.String())
	}
	var tmplReader bytes.Buffer
	if err := pages.ExecuteTemplate(&tmplReader, "reader.html", struct {
		Position int
		Item
		Body    template.HTML
		Minutes int
	}{4200, items[0].Item, template.HTML("<p>Safe body</p>"), 5}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(rBuf.String(), "optics.example.org") || !strings.Contains(tmplReader.String(), "optics.example.org") {
		t.Fatal("reader source host mismatch")
	}
}

func TestLibraryAndReaderCacheAndGzip(t *testing.T) {
	s := testStore(t)
	h := Handler(s, "")

	item, err := s.Put(Item{Kind: "article", Title: "Cache Test", SourceURL: "https://optics.example.org/p"}, []byte("# Heading\n\nBody text for cache test."))
	if err != nil {
		t.Fatal(err)
	}

	do := func(method, path string, headers map[string]string, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://localhost"+path, strings.NewReader(body))
		for k, v := range headers {
			r.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}

	// 1. Library returns ETag + gzip when requested, and 304 when unchanged.
	w1 := do("GET", "/library", map[string]string{"Accept-Encoding": "gzip"}, "")
	if w1.Code != 200 || w1.Header().Get("Content-Encoding") != "gzip" || w1.Header().Get("ETag") == "" {
		t.Fatalf("code=%d enc=%q etag=%q", w1.Code, w1.Header().Get("Content-Encoding"), w1.Header().Get("ETag"))
	}
	gzr, err := gzip.NewReader(bytes.NewReader(w1.Body.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	plain, err := io.ReadAll(gzr)
	gzr.Close()
	if err != nil || !strings.Contains(string(plain), "Cache Test") {
		t.Fatalf("gzip body invalid: %v %s", err, plain)
	}
	etag1 := w1.Header().Get("ETag")
	if w304 := do("GET", "/library", map[string]string{"If-None-Match": etag1}, ""); w304.Code != 304 {
		t.Fatalf("expected 304, got %d", w304.Code)
	}

	// Respect gzip;q=0.
	if wNoGz := do("GET", "/library", map[string]string{"Accept-Encoding": "gzip;q=0"}, ""); wNoGz.Header().Get("Content-Encoding") != "" {
		t.Fatalf("unexpected gzip for q=0: %q", wNoGz.Header().Get("Content-Encoding"))
	}

	// Updating position invalidates library cache & ETag.
	if w := do("POST", "/read/"+item.ID+"/position", nil, "5000"); w.Code != 204 {
		t.Fatalf("position status %d", w.Code)
	}
	w2 := do("GET", "/library", map[string]string{"If-None-Match": etag1}, "")
	if w2.Code != 200 || w2.Header().Get("ETag") == etag1 || !strings.Contains(w2.Body.String(), "50% read") {
		t.Fatalf("library cache not invalidated on position update: code=%d etag=%q", w2.Code, w2.Header().Get("ETag"))
	}

	// Reader ETag + 304 + invalidation on position change.
	wr1 := do("GET", "/read/"+item.ID, nil, "")
	if wr1.Code != 200 || wr1.Header().Get("ETag") == "" {
		t.Fatalf("reader code=%d etag=%q", wr1.Code, wr1.Header().Get("ETag"))
	}
	rTag := wr1.Header().Get("ETag")
	if wr304 := do("GET", "/read/"+item.ID, map[string]string{"If-None-Match": rTag}, ""); wr304.Code != 304 {
		t.Fatalf("expected reader 304, got %d", wr304.Code)
	}
	do("POST", "/read/"+item.ID+"/position", nil, "7500")
	wr2 := do("GET", "/read/"+item.ID, map[string]string{"If-None-Match": rTag}, "")
	if wr2.Code != 200 || !strings.Contains(wr2.Body.String(), `data-position="7500"`) {
		t.Fatalf("reader ETag not invalidated on position update: code=%d", wr2.Code)
	}

	// Archiving invalidates library cache.
	do("POST", "/v1/items/"+item.ID+"/archive", nil, "")
	w3 := do("GET", "/library", map[string]string{"If-None-Match": w2.Header().Get("ETag")}, "")
	if w3.Code != 200 || strings.Contains(w3.Body.String(), "Cache Test") {
		t.Fatalf("library cache not invalidated on archive: code=%d", w3.Code)
	}
}

func TestCountWords(t *testing.T) {
	for _, s := range []string{
		"",
		"   \t\n  ",
		"hello",
		"one two  three\nfour\tfive",
		"café naïve\u00a0world 日本語 test",
	} {
		want := len(strings.Fields(s))
		if got := countWords([]byte(s)); got != want {
			t.Errorf("countWords(%q) = %d, want %d", s, got, want)
		}
	}
}

// Keep unused http import check satisfied if needed.
var _ = http.StatusOK

func TestManifestFigureAndStaticCaches(t *testing.T) {
	s := testStore(t)
	h := Handler(s, "")

	do := func(method, path string, headers map[string]string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://localhost"+path, nil)
		for k, v := range headers {
			r.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}

	// Put an item with a figure.
	pngData := append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte{1, 2, 3, 4}, 64)...)
	sum := sha256.Sum256(pngData)
	figHash := hex.EncodeToString(sum[:])
	item, err := s.put(Item{Kind: "article", Title: "With Fig"}, []byte(strings.Repeat("article body ", 60)), figures{figHash: pngData})
	if err != nil {
		t.Fatal(err)
	}

	// Manifest GET (gzip + ETag) -> 304 -> HEAD.
	w1 := do("GET", "/v1/items", map[string]string{"Accept-Encoding": "gzip"})
	if w1.Code != 200 || w1.Header().Get("ETag") == "" {
		t.Fatalf("manifest: %d %q", w1.Code, w1.Header().Get("ETag"))
	}
	etag1 := w1.Header().Get("ETag")
	if w := do("GET", "/v1/items", map[string]string{"If-None-Match": etag1}); w.Code != 304 {
		t.Fatalf("manifest 304: got %d", w.Code)
	}
	if w := do("HEAD", "/v1/items", nil); w.Code != 200 || w.Header().Get("ETag") != etag1 || w.Body.Len() != 0 {
		t.Fatalf("manifest HEAD: %d %q len=%d", w.Code, w.Header().Get("ETag"), w.Body.Len())
	}

	// Figure GET -> cached GET -> 304 -> delete item -> figure returns 404 (even with If-None-Match!).
	wf1 := do("GET", "/figures/"+figHash, nil)
	if wf1.Code != 200 || wf1.Header().Get("ETag") != `"`+figHash+`"` || !bytes.Equal(wf1.Body.Bytes(), pngData) {
		t.Fatalf("figure 1: %d %q", wf1.Code, wf1.Header().Get("ETag"))
	}
	wf304 := do("GET", "/figures/"+figHash, map[string]string{"If-None-Match": `"` + figHash + `"`})
	if wf304.Code != 304 {
		t.Fatalf("figure 304: %d", wf304.Code)
	}

	// Delete item: must invalidate both manifest cache and figure cache!
	if _, err := s.SetStatus(item.ID, "deleted"); err != nil {
		t.Fatal(err)
	}
	w2 := do("GET", "/v1/items", map[string]string{"If-None-Match": etag1})
	if w2.Code != 200 || w2.Header().Get("ETag") == etag1 {
		t.Fatalf("manifest not invalidated after delete: %d", w2.Code)
	}
	var listed []Item
	if err := json.Unmarshal(w2.Body.Bytes(), &listed); err != nil || len(listed) != 1 || listed[0].Status != "deleted" {
		t.Fatalf("unexpected manifest after delete: %v %+v", err, listed)
	}
	if wfDel := do("GET", "/figures/"+figHash, nil); wfDel.Code != 404 {
		t.Fatalf("deleted figure still served: %d", wfDel.Code)
	}
	if wfDel304 := do("GET", "/figures/"+figHash, map[string]string{"If-None-Match": `"` + figHash + `"`}); wfDel304.Code != 404 {
		t.Fatalf("deleted figure returned %d on If-None-Match", wfDel304.Code)
	}

	// Static asset ETag + 304 + gzip.
	ws := do("GET", "/style.css", map[string]string{"Accept-Encoding": "gzip"})
	if ws.Code != 200 || ws.Header().Get("Content-Encoding") != "gzip" || ws.Header().Get("ETag") == "" {
		t.Fatalf("static css: %d %q %q", ws.Code, ws.Header().Get("Content-Encoding"), ws.Header().Get("ETag"))
	}
	if ws304 := do("GET", "/style.css", map[string]string{"If-None-Match": ws.Header().Get("ETag")}); ws304.Code != 304 {
		t.Fatalf("static css 304: %d", ws304.Code)
	}
}

func TestStreamingMultipartPDF(t *testing.T) {
	s := testStore(t)
	h := Handler(s, "")

	send := func(build func(*multipart.Writer)) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		build(mw)
		mw.Close()
		r := httptest.NewRequest("POST", "http://localhost/v1/items", &buf)
		r.Header.Set("Content-Type", mw.FormDataContentType())
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}

	// Valid >1 MiB PDF (previously spilled to disk via ParseMultipartForm).
	bigPDF := append([]byte("%PDF-1.4\n"), bytes.Repeat([]byte("a"), 1500*1024)...)
	bigPDF = append(bigPDF, []byte("\n%%EOF\n")...)
	w := send(func(mw *multipart.Writer) {
		mw.WriteField("note", "Big doc")
		p, _ := mw.CreateFormFile("file", "big.pdf")
		p.Write(bigPDF)
	})
	if w.Code != 200 {
		t.Fatalf("big pdf status %d: %s", w.Code, w.Body.String())
	}
	var item Item
	if err := json.Unmarshal(w.Body.Bytes(), &item); err != nil || item.Title != "big.pdf" || item.BodyBytes != int64(len(bigPDF)) {
		t.Fatalf("unexpected big pdf item: %v %+v", err, item)
	}

	// Duplicate file part rejected.
	wDup := send(func(mw *multipart.Writer) {
		p1, _ := mw.CreateFormFile("file", "a.pdf")
		p1.Write([]byte("%PDF-1.4\n%%EOF\n"))
		p2, _ := mw.CreateFormFile("file", "b.pdf")
		p2.Write([]byte("%PDF-1.4\n%%EOF\n"))
	})
	if wDup.Code != 400 {
		t.Fatalf("expected 400 on duplicate file, got %d", wDup.Code)
	}

	// Unexpected second file field rejected.
	wOther := send(func(mw *multipart.Writer) {
		p1, _ := mw.CreateFormFile("file", "a.pdf")
		p1.Write([]byte("%PDF-1.4\n%%EOF\n"))
		p2, _ := mw.CreateFormFile("other", "b.pdf")
		p2.Write([]byte("%PDF-1.4\n%%EOF\n"))
	})
	if wOther.Code != 400 {
		t.Fatalf("expected 400 on extra file field, got %d", wOther.Code)
	}

	// Overlong metadata rejected.
	wLong := send(func(mw *multipart.Writer) {
		mw.WriteField("note", strings.Repeat("x", 8193))
		p, _ := mw.CreateFormFile("file", "a.pdf")
		p.Write([]byte("%PDF-1.4\n%%EOF\n"))
	})
	if wLong.Code != 400 {
		t.Fatalf("expected 400 on long note, got %d", wLong.Code)
	}
}
