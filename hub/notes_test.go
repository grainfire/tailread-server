package hub

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestNormalizeNote(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"  For the Clement deal memo \n", "For the Clement deal memo"},
		{"line one\r\nline two\rline three", "line one\nline two\nline three"},
		{"bell\x07 and\x00 nul\u2028sep\ufeff", "bell and nul\nsep"},
		{"tab\tkept", "tab\tkept"},
		{" \n\t ", ""},
		{strings.Repeat("é", maxNoteChars), strings.Repeat("é", maxNoteChars)},
	} {
		got, err := normalizeNote(tc.in)
		if err != nil || got != tc.want {
			t.Errorf("normalizeNote(%q) = %q, %v; want %q", tc.in, got, err, tc.want)
		}
	}
	if _, err := normalizeNote(strings.Repeat("a", maxNoteChars+1)); err != errNoteTooLong {
		t.Fatal("expected a length error, got", err)
	}
	if _, err := normalizeNote("bad \xff"); err == nil {
		t.Fatal("expected a UTF-8 error")
	}
}

func multipartPDF(t *testing.T, fields map[string]string) (string, string) {
	t.Helper()
	var form bytes.Buffer
	mw := multipart.NewWriter(&form)
	for k, v := range fields {
		mw.WriteField(k, v)
	}
	part, _ := mw.CreateFormFile("file", "deck.pdf")
	part.Write([]byte("%PDF-1.4\n%%EOF\n"))
	mw.Close()
	return mw.FormDataContentType(), form.String()
}

func TestNotesOnEverySave(t *testing.T) {
	noNetwork(t)
	s := testStore(t)
	h := Handler(s, "")
	c := client{t, h}

	var text Item
	c.json("POST", "/v1/items", `{"text":"# Memo\n\nBody.","note":"  For the Clement deal memo\r\n"}`, 200, &text)
	if text.Note != "For the Clement deal memo" {
		t.Fatalf("%q", text.Note)
	}
	page, _ := saved(t, s, post(t, h, map[string]string{"url": pageURL, "html": article(""), "note": "From the extension"}, nil))
	if page.Note != "From the extension" {
		t.Fatalf("%+v", page)
	}
	ct, body := multipartPDF(t, map[string]string{"note": "Board deck, slide 4"})
	var pdf Item
	if err := json.Unmarshal(c.do("POST", "/v1/items", ct, body, 200), &pdf); err != nil || pdf.Note != "Board deck, slide 4" {
		t.Fatal(pdf, err)
	}
	var blank Item
	c.json("POST", "/v1/items", `{"text":"No note","note":"   "}`, 200, &blank)
	if blank.Note != "" {
		t.Fatalf("%q", blank.Note)
	}
	long, _ := json.Marshal(map[string]string{"text": "x", "note": strings.Repeat("n", maxNoteChars+1)})
	if got := c.do("POST", "/v1/items", "application/json", string(long), 400); !strings.Contains(string(got), "2000 characters") {
		t.Fatal(string(got))
	}
	ct, body = multipartPDF(t, map[string]string{"note": strings.Repeat("n", maxNoteChars+1)})
	c.do("POST", "/v1/items", ct, body, 400)

	// The note travels in the manifest and in item JSON.
	var manifest []Item
	c.json("GET", "/v1/items", "", 200, &manifest)
	if len(manifest) != 4 || manifest[1].Note != "Board deck, slide 4" {
		t.Fatalf("%+v", manifest)
	}
}

func TestEditNoteAPI(t *testing.T) {
	s := testStore(t)
	c := client{t, Handler(s, "")}
	var item, got Item
	c.json("POST", "/v1/items", `{"text":"# Quarterly numbers\n\nRevenue grew.","note":"first thought"}`, 200, &item)
	search := func(q string) int {
		var page struct{ Total int }
		c.json("GET", "/v1/search?q="+url.QueryEscape(q), "", 200, &page)
		return page.Total
	}
	if search("first thought") != 1 {
		t.Fatal("note at save time is not searchable")
	}
	manifest := c.do("GET", "/v1/items", "", "", 200)
	library := c.do("GET", "/library", "", "", 200)

	c.json("PATCH", "/v1/items/"+item.ID, `{"note":"Clement deal memo, section 2"}`, 200, &got)
	if got.Note != "Clement deal memo, section 2" || got.UpdatedAt == item.UpdatedAt || got.ID != item.ID {
		t.Fatalf("%+v", got)
	}
	if search("clement memo") != 1 || search("first thought") != 0 || search("revenue clement") != 1 {
		t.Fatal("search index kept the old note")
	}
	if bytes.Equal(manifest, c.do("GET", "/v1/items", "", "", 200)) {
		t.Fatal("manifest cache kept the old note")
	}
	if page := c.do("GET", "/library", "", "", 200); bytes.Equal(library, page) || !strings.Contains(string(page), "Clement deal memo, section 2") {
		t.Fatal("library cache kept the old note")
	}

	// The same note again changes nothing.
	var same Item
	c.json("PATCH", "/v1/items/"+item.ID, `{"note":" Clement deal memo, section 2 "}`, 200, &same)
	if same.UpdatedAt != got.UpdatedAt {
		t.Fatal("unchanged note moved updated_at")
	}

	// Clearing with null or an empty string removes the field.
	for _, clear := range []string{`{"note":null}`, `{"note":""}`} {
		data := c.do("PATCH", "/v1/items/"+item.ID, "application/json", clear, 200)
		if strings.Contains(string(data), `"note"`) {
			t.Fatal(string(data))
		}
	}
	if search("clement") != 0 {
		t.Fatal("cleared note still matches")
	}

	for _, bad := range []string{`{}`, `{"note":3}`, `{"note":"x","title":"y"}`, `not json`} {
		c.do("PATCH", "/v1/items/"+item.ID, "application/json", bad, 400)
	}
	long, _ := json.Marshal(map[string]string{"note": strings.Repeat("n", maxNoteChars+1)})
	c.do("PATCH", "/v1/items/"+item.ID, "application/json", string(long), 400)
	c.do("PATCH", "/v1/items/missing", "application/json", `{"note":"x"}`, 404)

	// Deletion wins over a late note.
	c.do("DELETE", "/v1/items/"+item.ID, "", "", 200)
	var late Item
	c.json("PATCH", "/v1/items/"+item.ID, `{"note":"too late"}`, 200, &late)
	if late.Status != "deleted" || late.Note != "" {
		t.Fatalf("%+v", late)
	}

	// Writes from other sites are refused like every other write.
	r := httptest.NewRequest("PATCH", "http://localhost/v1/items/"+item.ID, strings.NewReader(`{"note":"x"}`))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Sec-Fetch-Site", "cross-site")
	w := httptest.NewRecorder()
	Handler(s, "").ServeHTTP(w, r)
	if w.Code != 403 {
		t.Fatal(w.Code)
	}
}

func TestNoteIsEscapedText(t *testing.T) {
	s := testStore(t)
	c := client{t, Handler(s, "")}
	hostile := `<script>alert(1)</script> <img src=x onerror=alert(2)> "quoted" & 'single'`
	body, _ := json.Marshal(map[string]string{"text": "# Safe\n\nBody text.", "note": hostile})
	var item Item
	c.json("POST", "/v1/items", string(body), 200, &item)
	if item.Note != hostile {
		t.Fatalf("note was altered: %q", item.Note)
	}
	escaped := `&lt;script&gt;alert(1)&lt;/script&gt; &lt;img src=x onerror=alert(2)&gt; &#34;quoted&#34; &amp; &#39;single&#39;`
	for _, path := range []string{"/library", "/library?q=safe", "/library?partial=1", "/read/" + item.ID} {
		page := string(c.do("GET", path, "", "", 200))
		if strings.Contains(page, "<script>alert") || strings.Contains(page, "<img src=x") {
			t.Fatalf("%s rendered the note as HTML", path)
		}
		// Once in the note block, once in the editor.
		if strings.Count(page, escaped) != 2 {
			t.Fatalf("%s: escaped note missing:\n%s", path, page)
		}
	}
}

func TestReaderShowsAndEditsNote(t *testing.T) {
	s := testStore(t)
	h := Handler(s, "")
	c := client{t, h}
	var item Item
	c.json("POST", "/v1/items", `{"text":"# Reader\n\nBody.","note":"Line one\nLine two"}`, 200, &item)
	get := func(path, etag string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "http://localhost"+path, nil)
		if etag != "" {
			r.Header.Set("If-None-Match", etag)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	first := get("/read/"+item.ID, "")
	page := first.Body.String()
	if !strings.Contains(page, `<div class="note">`) || !strings.Contains(page, "Line one\nLine two") || !strings.Contains(page, "Edit note") {
		t.Fatal(page)
	}
	if strings.Index(page, `class="note"`) > strings.Index(page, `class="prose"`) {
		t.Fatal("note should come before the article")
	}
	etag := first.Header().Get("ETag")
	if get("/read/"+item.ID, etag).Code != 304 {
		t.Fatal("expected 304 for an unchanged page")
	}

	// The form in the reader saves and returns to the reader.
	form := func(values url.Values, status int) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "http://localhost/library/"+item.ID+"/note", strings.NewReader(values.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		return w
	}
	w := form(url.Values{"note": {"Edited in the reader"}, "back": {"/read/" + item.ID}}, 303)
	if w.Header().Get("Location") != "/read/"+item.ID {
		t.Fatal(w.Header())
	}
	after := get("/read/"+item.ID, etag)
	if after.Code != 200 || !strings.Contains(after.Body.String(), "Edited in the reader") {
		t.Fatal("reader served the old note", after.Code)
	}
	form(url.Values{"note": {"ignored"}, "clear": {"1"}, "back": {"https://evil.example/"}}, 303)
	if got, _ := s.Get(item.ID); got.Note != "" {
		t.Fatalf("%+v", got)
	}
	if page := get("/read/"+item.ID, "").Body.String(); strings.Contains(page, `<div class="note">`) || !strings.Contains(page, "Add note") {
		t.Fatal(page)
	}
	form(url.Values{"note": {strings.Repeat("n", maxNoteChars+1)}}, 400)
	// An oversized form is refused and does not clear an existing note.
	form(url.Values{"note": {"keep me"}}, 303)
	form(url.Values{"note": {strings.Repeat("n", 70<<10)}}, 413)
	if got, _ := s.Get(item.ID); got.Note != "keep me" {
		t.Fatalf("%+v", got)
	}
	// Library cards for PDFs and links can be edited too.
	ct, body := multipartPDF(t, nil)
	var pdf Item
	json.Unmarshal(c.do("POST", "/v1/items", ct, body, 200), &pdf)
	r := httptest.NewRequest("POST", "http://localhost/library/"+pdf.ID+"/note", strings.NewReader("note=PDF+note&back=%2Flibrary"))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	if rec.Code != http.StatusSeeOther || !strings.Contains(string(c.do("GET", "/library", "", "", 200)), "PDF note") {
		t.Fatal(rec.Code, rec.Body)
	}
}

// Libraries from before notes could be edited keep their notes, which stay searchable and editable.
func TestNotesOnUpgradedLibrary(t *testing.T) {
	s, err := Open(v2Library(t, ""))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := t.Context()
	if found, _, err := s.Find(ctx, []string{"inbox"}, "pipeline", Filter{}, 10); err != nil || len(found) != 1 || found[0].Note != "Pipeline" {
		t.Fatal(found, err)
	}
	got, err := s.SetNote(ctx, "a", "Licensing comps for the memo")
	if err != nil || got.Note != "Licensing comps for the memo" {
		t.Fatal(got, err)
	}
	if found, _, err := s.Find(ctx, []string{"inbox"}, "comps", Filter{}, 10); err != nil || len(found) != 1 {
		t.Fatal("edited note is not searchable", found, err)
	}
	if found, _, _ := s.Find(ctx, []string{"inbox"}, "pipeline", Filter{}, 10); len(found) != 0 {
		t.Fatal("old note still matches")
	}
	// The body stays searchable after the metadata update.
	if found, _, _ := s.Find(ctx, []string{"inbox"}, "inhaled", Filter{}, 10); len(found) != 1 {
		t.Fatal("body lost from the index")
	}
	// An archived link-only item can carry a note too.
	if got, err := s.SetNote(ctx, "b", "Check later"); err != nil || got.Note != "Check later" || got.Status != "archived" {
		t.Fatal(got, err)
	}
	var version int
	s.db.QueryRow("PRAGMA user_version").Scan(&version)
	if version != 4 {
		t.Fatal("unexpected library version", version)
	}
}

func TestReaderFoldsLongNotes(t *testing.T) {
	s := testStore(t)
	c := client{t, Handler(s, "")}
	i, _ := s.Put(Item{Kind: "article", Title: "Folded"}, []byte("body"))
	for _, tc := range []struct {
		note string
		fold bool
	}{
		{"Short reminder", false},
		{strings.Repeat("é", shortNoteChars), false},
		{strings.Repeat("é", shortNoteChars) + "<b>", true},
		{strings.Repeat("line\n", shortNoteLines) + "end", true},
	} {
		if _, err := s.SetNote(t.Context(), i.ID, tc.note); err != nil {
			t.Fatal(err)
		}
		page := string(c.do("GET", "/read/"+i.ID, "", "", 200))
		if strings.Contains(page, `<details class="note">`) != tc.fold || !strings.Contains(page, strings.ReplaceAll(tc.note, "<b>", "&lt;b&gt;")+"</p>") || !utf8.ValidString(page) || strings.Contains(page, "<b>") {
			t.Fatalf("%q folded wrongly: %s", tc.note, page)
		}
	}
}

func TestAccessibilityProvenanceAndSepiaMarkup(t *testing.T) {
	s := testStore(t)
	c := client{t, Handler(s, "")}
	art, err := s.Put(Item{
		Kind:        "article",
		Title:       "Agent memo",
		SourceURL:   "https://example.org/memo",
		SourceAgent: "codex",
		Note:        "Check figures",
		Tags:        []string{"research"},
	}, []byte("## Section\n\nBody text."))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Put(Item{Kind: "pdf", Title: "Deck", SourceAgent: "claude-code"}, []byte("%PDF-1.4\n%%EOF\n")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Put(Item{Kind: "link", Title: "Paywalled", SourceURL: "https://example.org/paywall"}, nil); err != nil {
		t.Fatal(err)
	}

	library := string(c.do("GET", "/library", "", "", 200))
	for _, want := range []string{
		`<meta name="color-scheme" content="light dark">`,
		`<nav aria-label="Library">`,
		`class="badge badge-agent"`,
		`class="badge badge-pdf"`,
		`class="badge badge-link"`,
		`data-act="cancel">Cancel</button>`,
		`class="danger" name="clear" value="1">Remove note</button>`,
	} {
		if !strings.Contains(library, want) {
			t.Errorf("/library missing %q", want)
		}
	}

	reader := string(c.do("GET", "/read/"+art.ID, "", "", 200))
	for _, want := range []string{
		`<input type="radio" name="theme" value="sepia">`,
		`role="region" aria-label="Figure viewport"`,
		`class="reader-meta"`,
		`class="badge badge-agent"`,
		`data-act="cancel">Cancel</button>`,
		`class="danger" name="clear" value="1">Remove note</button>`,
	} {
		if !strings.Contains(reader, want) {
			t.Errorf("/read missing %q", want)
		}
	}
}
