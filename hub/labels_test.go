package hub

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// v2Schema is the library as the hub left it before tags and favorites.
const v2Schema = `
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
 OR (kind!='link' AND body_sha256 IS NOT NULL AND body_bytes>0)));
 CREATE INDEX by_status ON items(status);
 CREATE TABLE positions(id TEXT PRIMARY KEY, progress INTEGER NOT NULL);
 CREATE VIRTUAL TABLE library_fts USING fts5(item_id UNINDEXED, metadata, body);
 CREATE TABLE figures(hash TEXT PRIMARY KEY, media TEXT, data BLOB);
 CREATE TABLE illustrations(id TEXT, hash TEXT, PRIMARY KEY(hash,id));
 CREATE TRIGGER remove_search AFTER UPDATE OF status ON items WHEN new.status='deleted' BEGIN
 DELETE FROM library_fts WHERE rowid=old.rowid;
 DELETE FROM positions WHERE id=new.id;
 DELETE FROM illustrations WHERE id=new.id;
 END;
 INSERT INTO items VALUES('a','article','COPD deal memo','https://news.example.org/copd','codex','Pipeline','inbox','0000000000000000000000000000000000000000000000000000000000000001',20,'key-a','2026-01-02T00:00:00Z','2026-01-02T00:00:00Z');
 INSERT INTO items VALUES('b','link','Old link','https://example.org/old',NULL,NULL,'archived',NULL,0,NULL,'2026-01-03T00:00:00Z','2026-01-04T00:00:00Z');
 INSERT INTO items VALUES('c','link','Gone','https://example.org/gone',NULL,NULL,'deleted',NULL,0,NULL,'2026-01-04T00:00:00Z','2026-01-05T00:00:00Z');
 INSERT INTO positions VALUES('a',2500);
 INSERT INTO library_fts(rowid,item_id,metadata,body) VALUES(1,'a','COPD deal memo Pipeline','Licensing terms for an inhaled therapy.');
 INSERT INTO library_fts(rowid,item_id,metadata,body) VALUES(2,'b','Old link','');
 PRAGMA user_version=2;`

func v2Library(t *testing.T, extra string) string {
	t.Helper()
	dir := t.TempDir()
	path := url.URL{Scheme: "file", Path: filepath.Join(dir, "tailread.db")}
	db, err := sql.Open("sqlite", path.String())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(v2Schema + extra); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestUpgradeV2ToV3KeepsLibrary(t *testing.T) {
	dir := v2Library(t, "")
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	var version int
	if err := s.db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != 3 {
		t.Fatal(version, err)
	}
	items, err := s.List()
	if err != nil || len(items) != 3 {
		t.Fatal(items, err)
	}
	want := Item{ID: "a", Kind: "article", Title: "COPD deal memo", SourceURL: "https://news.example.org/copd", SourceAgent: "codex",
		Note: "Pipeline", Status: "inbox", Tags: []string{}, BodySHA256: "0000000000000000000000000000000000000000000000000000000000000001",
		BodyBytes: 20, RequestID: "key-a", CreatedAt: "2026-01-02T00:00:00Z", UpdatedAt: "2026-01-02T00:00:00Z"}
	if !reflect.DeepEqual(items[2], want) || items[1].Status != "archived" || items[0].Status != "deleted" {
		t.Fatalf("%+v", items)
	}
	ctx := t.Context()
	if found, total, err := s.Find(ctx, []string{"inbox", "archived"}, "inhaled", Filter{}, 10); err != nil || total != 1 || found[0].ID != "a" || found[0].Progress != 2500 {
		t.Fatal(found, err)
	}
	if _, _, err := s.Apply(ctx, []string{"a"}, actTag, []string{"Respiratory", "deals"}); err != nil {
		t.Fatal(err)
	}
	s.Close()

	// Reopening a version 3 library changes nothing.
	s, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	got, err := s.Get("a")
	if err != nil || !reflect.DeepEqual(got.Tags, []string{"deals", "respiratory"}) {
		t.Fatal(got, err)
	}
	if found, _, err := s.Find(ctx, []string{"inbox"}, "respiratory", Filter{}, 10); err != nil || len(found) != 1 {
		t.Fatal("tags are not searchable", found, err)
	}
	// Deleting clears labels with the rest of the item.
	if _, err := s.SetStatus("a", "deleted"); err != nil {
		t.Fatal(err)
	}
	if counts, err := s.TagCounts(ctx); err != nil || len(counts) != 0 {
		t.Fatal(counts, err)
	}
}

func TestFailedUpgradeLeavesV2(t *testing.T) {
	// A conflicting table makes the migration fail part way through.
	dir := v2Library(t, "CREATE TABLE item_tags(x);")
	if s, err := Open(dir); err == nil {
		s.Close()
		t.Fatal("expected the migration to fail")
	}
	db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: filepath.Join(dir, "tailread.db")}).String())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var version, columns, items int
	db.QueryRow("PRAGMA user_version").Scan(&version)
	db.QueryRow("SELECT count(*) FROM pragma_table_info('items') WHERE name='favorite'").Scan(&columns)
	db.QueryRow("SELECT count(*) FROM items").Scan(&items)
	if version != 2 || columns != 0 || items != 3 {
		t.Fatal(version, columns, items)
	}
}

type client struct {
	t *testing.T
	h http.Handler
}

func (c client) do(method, path, contentType, body string, status int) []byte {
	c.t.Helper()
	r := httptest.NewRequest(method, "http://localhost"+path, strings.NewReader(body))
	if contentType != "" {
		r.Header.Set("Content-Type", contentType)
	}
	w := httptest.NewRecorder()
	c.h.ServeHTTP(w, r)
	if w.Code != status {
		c.t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body.String())
	}
	return w.Body.Bytes()
}

func (c client) json(method, path, body string, status int, out any) {
	c.t.Helper()
	data := c.do(method, path, "application/json", body, status)
	if out != nil {
		if err := json.Unmarshal(data, out); err != nil {
			c.t.Fatal(err, string(data))
		}
	}
}

func TestLabelAPI(t *testing.T) {
	s := testStore(t)
	c := client{t, Handler(s, "")}
	var copd, other Item
	c.json("POST", "/v1/items", `{"text":"# COPD deals\n\nTwo licensing deals for inhaled COPD drugs.","tags":["COPD"," Deals ","copd"]}`, 200, &copd)
	if !reflect.DeepEqual(copd.Tags, []string{"copd", "deals"}) || copd.Favorite {
		t.Fatalf("%+v", copd)
	}
	c.json("POST", "/v1/items", `{"text":"Unrelated asthma notes"}`, 200, &other)
	if other.Tags == nil || len(other.Tags) != 0 {
		t.Fatalf("tags should be an empty list: %+v", other)
	}
	c.do("POST", "/v1/items", "application/json", `{"text":"x","tags":["no spaces? <b>"]}`, 400)

	// Multipart PDF uploads accept repeated tags fields.
	var form bytes.Buffer
	mw := multipart.NewWriter(&form)
	mw.WriteField("tags", "pdf-only")
	mw.WriteField("tags", "Deals")
	part, _ := mw.CreateFormFile("file", "deck.pdf")
	part.Write([]byte("%PDF-1.4\n%%EOF\n"))
	mw.Close()
	var pdf Item
	if err := json.Unmarshal(c.do("POST", "/v1/items", mw.FormDataContentType(), form.String(), 200), &pdf); err != nil || !reflect.DeepEqual(pdf.Tags, []string{"deals", "pdf-only"}) {
		t.Fatal(pdf, err)
	}

	manifest := c.do("GET", "/v1/items", "", "", 200)
	var got Item
	c.json("POST", "/v1/items/"+other.ID+"/tags", `{"add":["asthma","copd"],"remove":["missing"]}`, 200, &got)
	if !reflect.DeepEqual(got.Tags, []string{"asthma", "copd"}) || got.UpdatedAt == other.UpdatedAt {
		t.Fatalf("%+v", got)
	}
	if bytes.Equal(manifest, c.do("GET", "/v1/items", "", "", 200)) {
		t.Fatal("manifest cache kept old tags")
	}
	c.json("POST", "/v1/items/"+other.ID+"/tags", `{"remove":["copd"]}`, 200, &got)
	c.json("POST", "/v1/items/"+other.ID+"/tags", `{"tags":["Asthma","reading list"]}`, 200, &got)
	if !reflect.DeepEqual(got.Tags, []string{"asthma", "reading-list"}) {
		t.Fatalf("%+v", got)
	}
	c.do("POST", "/v1/items/"+other.ID+"/tags", "application/json", `{}`, 400)
	c.do("POST", "/v1/items/nope/tags", "application/json", `{"add":["x"]}`, 404)
	c.json("POST", "/v1/items/"+copd.ID+"/favorite", ``, 200, &got)
	if !got.Favorite {
		t.Fatal("favorite not set")
	}
	unchanged := got
	c.json("POST", "/v1/items/"+copd.ID+"/favorite", `{"favorite":true}`, 200, &got)
	if !reflect.DeepEqual(got, unchanged) {
		t.Fatal("repeating a favorite changed the item")
	}
	c.do("POST", "/v1/items/"+copd.ID+"/favorite", "application/json", `{"favorite":"yes"}`, 400)

	var counts []tagCount
	c.json("GET", "/v1/tags", "", 200, &counts)
	if !reflect.DeepEqual(counts, []tagCount{{"deals", 2}, {"asthma", 1}, {"copd", 1}, {"pdf-only", 1}, {"reading-list", 1}}) {
		t.Fatalf("%+v", counts)
	}

	type page struct {
		Items []Match `json:"items"`
		Total int     `json:"total"`
	}
	var found page
	c.json("GET", "/v1/search?q=licensing+copd", "", 200, &found)
	if found.Total != 1 || found.Items[0].ID != copd.ID || !strings.Contains(found.Items[0].Excerpt, "licensing") || strings.ContainsAny(found.Items[0].Excerpt, "\x01\x02") {
		t.Fatalf("%+v", found)
	}
	c.json("GET", "/v1/search?tag=deals&limit=1", "", 200, &found)
	if found.Total != 2 || len(found.Items) != 1 || found.Items[0].ID != pdf.ID {
		t.Fatalf("%+v", found)
	}
	c.json("GET", "/v1/search?tag=deals,copd", "", 200, &found)
	if found.Total != 1 || found.Items[0].ID != copd.ID {
		t.Fatalf("%+v", found)
	}
	c.json("GET", "/v1/search?favorite=true", "", 200, &found)
	if found.Total != 1 || found.Items[0].ID != copd.ID {
		t.Fatalf("%+v", found)
	}
	c.json("GET", "/v1/search?since=2000-01-01&until=2000-12-31", "", 200, &found)
	if found.Total != 0 || found.Items == nil {
		t.Fatalf("%+v", found)
	}
	for _, bad := range []string{"status=deleted", "limit=0", "limit=101", "since=yesterday", "favorite=maybe", "tag=a%20b%3F"} {
		c.do("GET", "/v1/search?"+bad, "", "", 400)
	}

	c.json("GET", "/v1/items/"+copd.ID, "", 200, &got)
	if got.ID != copd.ID || !got.Favorite {
		t.Fatalf("%+v", got)
	}
	if text := string(c.do("GET", "/v1/items/"+copd.ID+"/text", "", "", 200)); !strings.HasPrefix(text, "# COPD deals") {
		t.Fatal(text)
	}
	c.do("GET", "/v1/items/"+pdf.ID+"/text", "", "", 200)
	c.do("GET", "/v1/items/missing", "", "", 404)
}

func TestBulkActions(t *testing.T) {
	s := testStore(t)
	c := client{t, Handler(s, "")}
	png := append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte{7}, 64)...)
	sum := sha256.Sum256(png)
	hash := hex.EncodeToString(sum[:])
	a, err := s.put(Item{Kind: "article", Title: "A"}, []byte("alpha body"), figures{hash: png})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := s.Put(Item{Kind: "article", Title: "B", Tags: []string{"keep"}}, []byte("beta body"))
	ids := `"` + a.ID + `","` + b.ID + `"`
	type reply struct {
		Items   []Item   `json:"items"`
		Missing []string `json:"missing"`
	}
	var r reply
	c.json("POST", "/v1/bulk", `{"ids":[`+ids+`,"nope",`+ids+`],"action":"tag","tags":["batch","Keep"]}`, 200, &r)
	if len(r.Items) != 2 || !reflect.DeepEqual(r.Missing, []string{"nope"}) || !reflect.DeepEqual(r.Items[0].Tags, []string{"batch", "keep"}) {
		t.Fatalf("%+v", r)
	}
	c.json("POST", "/v1/bulk", `{"ids":[`+ids+`],"action":"untag","tags":["keep"]}`, 200, &r)
	c.json("POST", "/v1/bulk", `{"ids":[`+ids+`],"action":"favorite"}`, 200, &r)
	library := string(c.do("GET", "/library?tag=batch&favorite=1", "", "", 200))
	if !strings.Contains(library, "2 items in Inbox") || !strings.Contains(library, `aria-pressed="true"`) || !strings.Contains(library, "#batch") {
		t.Fatal(library)
	}
	c.json("POST", "/v1/bulk", `{"ids":[`+ids+`],"action":"archive"}`, 200, &r)
	if r.Items[0].Status != "archived" || !r.Items[1].Favorite || !reflect.DeepEqual(r.Items[1].Tags, []string{"batch"}) {
		t.Fatalf("%+v", r)
	}
	if strings.Contains(string(c.do("GET", "/library", "", "", 200)), "/read/"+a.ID) {
		t.Fatal("library cache kept archived item")
	}
	c.do("GET", "/figures/"+hash, "", "", 200)
	c.json("POST", "/v1/bulk", `{"ids":["`+a.ID+`"],"action":"delete"}`, 200, &r)
	if r.Items[0].Status != "deleted" || len(r.Items[0].Tags) != 0 || r.Items[0].Favorite {
		t.Fatalf("%+v", r)
	}
	c.do("GET", "/figures/"+hash, "", "", 404)
	c.json("POST", "/v1/bulk", `{"ids":["`+a.ID+`"],"action":"restore"}`, 200, &r)
	if r.Items[0].Status != "deleted" {
		t.Fatal("restore revived a deleted item")
	}
	c.do("POST", "/v1/bulk", "application/json", `{"ids":["x"],"action":"explode"}`, 400)
	c.do("POST", "/v1/bulk", "application/json", `{"ids":[],"action":"favorite"}`, 400)
	c.do("POST", "/v1/bulk", "application/json", `{"ids":["x"],"action":"tag"}`, 400)
	c.do("POST", "/v1/bulk", "application/json", `{"ids":["x"],"action":"favorite","tags":["x"]}`, 400)
	many := strings.Repeat(`"x",`, maxBulkItems) + `"y"`
	c.do("POST", "/v1/bulk", "application/json", `{"ids":[`+many+`],"action":"favorite"}`, 400)
	tooMany := make([]string, maxTagsPerItem)
	for k := range tooMany {
		tooMany[k] = `"t` + string(rune('a'+k%26)) + string(rune('a'+k/26)) + `"`
	}
	c.do("POST", "/v1/bulk", "application/json", `{"ids":["`+b.ID+`"],"action":"tag","tags":[`+strings.Join(tooMany, ",")+`]}`, 400)

	// Write routes keep the hub's cross-origin and identity checks.
	req := httptest.NewRequest("POST", "http://localhost/v1/bulk", strings.NewReader(`{"ids":["`+b.ID+`"],"action":"favorite"}`))
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	w := httptest.NewRecorder()
	c.h.ServeHTTP(w, req)
	if w.Code != 403 {
		t.Fatal(w.Code)
	}
	owned := Handler(s, "owner@example.com")
	for _, path := range []string{"/v1/search", "/v1/tags", "/v1/items/" + b.ID, "/v1/items/" + b.ID + "/text"} {
		w := httptest.NewRecorder()
		owned.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code != 403 {
			t.Fatal(path, w.Code)
		}
	}
}

func TestLibraryLabels(t *testing.T) {
	s := testStore(t)
	c := client{t, Handler(s, "")}
	a, _ := s.Put(Item{Kind: "article", Title: "Alpha", Tags: []string{"copd"}}, []byte("alpha"))
	b, _ := s.Put(Item{Kind: "article", Title: "Beta"}, []byte("beta"))
	page := string(c.do("GET", "/library", "", "", 200))
	for _, want := range []string{`form="bulk" name="id" value="` + a.ID + `"`, `href="/library?tag=copd">#copd`, `id="bulk"`, `action="/library/` + a.ID + `/favorite"`} {
		if !strings.Contains(page, want) {
			t.Fatal(want, page)
		}
	}
	form := url.Values{"id": {a.ID, b.ID}, "action": {"tag"}, "tag": {"Lung health, reviews"}, "back": {"/library?tag=copd"}}
	w := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "http://localhost/library/bulk", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	c.h.ServeHTTP(w, req)
	if w.Code != 303 || w.Header().Get("Location") != "/library?tag=copd" {
		t.Fatal(w.Code, w.Header())
	}
	if got, _ := s.Get(b.ID); !reflect.DeepEqual(got.Tags, []string{"lung-health", "reviews"}) {
		t.Fatal(got)
	}
	filtered := string(c.do("GET", "/library?tag=copd&tag=reviews", "", "", 200))
	if !strings.Contains(filtered, "/read/"+a.ID) || strings.Contains(filtered, "/read/"+b.ID) || !strings.Contains(filtered, "Clear filters") ||
		!strings.Contains(filtered, `<input type="hidden" name="tag" value="copd">`) {
		t.Fatal(filtered)
	}
	for _, tc := range []struct{ back, want string }{
		{"/library?view=archived&favorite=1", "/library?favorite=1&view=archived"},
		{"//evil.example/library", "/library"},
		{"https://evil.example/library", "/library"},
		{"/read/" + a.ID, "/read/" + a.ID},
		{"/read/x/../../evil", "/library"},
	} {
		w := httptest.NewRecorder()
		req := httptest.NewRequest("POST", "http://localhost/library/"+a.ID+"/favorite", strings.NewReader(url.Values{"back": {tc.back}}.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		c.h.ServeHTTP(w, req)
		if w.Code != 303 || w.Header().Get("Location") != tc.want {
			t.Fatal(tc, w.Code, w.Header())
		}
	}
	reader := string(c.do("GET", "/read/"+a.ID, "", "", 200))
	if !strings.Contains(reader, `/unfavorite"><input type="hidden" name="back" value="/read/`+a.ID) || !strings.Contains(reader, "#reviews") {
		t.Fatal(reader)
	}
	c.do("POST", "/library/"+b.ID+"/unfavorite", "", "", 303)
	c.do("POST", "/library/nope/favorite", "", "", 404)
	if favs := string(c.do("GET", "/library?favorite=1&partial=1", "", "", 200)); !strings.Contains(favs, "1 item in Inbox") {
		t.Fatal(favs)
	}
}

func TestEveryTagAndActiveFilterIsReachable(t *testing.T) {
	s := testStore(t)
	c := client{t, Handler(s, "")}
	if page := string(c.do("GET", "/library", "", "", 200)); strings.Contains(page, `class="filters"`) {
		t.Fatal("an empty library has nothing to filter")
	}
	for k := range 30 {
		s.Put(Item{Kind: "article", Title: "T", Tags: []string{"tag-" + string(rune('a'+k%26)) + string(rune('a'+k/26))}}, []byte{byte('a' + k%26), byte(k)})
	}
	page := string(c.do("GET", "/library", "", "", 200))
	row, menu, _ := strings.Cut(page, `<details class="all-tags">`)
	menu, _, _ = strings.Cut(menu, "</details>")
	if strings.Count(row, `class="chip"`) != 1+topTags || strings.Count(menu, `<a class="chip"`) != 30 || !strings.Contains(menu, "All tags <small>30</small>") {
		t.Fatal(row, menu)
	}
	if strings.Index(menu, "#tag-aa") > strings.Index(menu, "#tag-ab") || strings.Index(menu, "#tag-ab") > strings.Index(menu, "#tag-ba") {
		t.Fatal("the menu is not alphabetical")
	}
	// A rarely used active tag comes first in the row, with a link that removes only it.
	page = string(c.do("GET", "/library?view=archived&tag=tag-zz&favorite=1&q=x", "", "", 200))
	for _, want := range []string{
		`href="/library?view=archived&amp;q=x&amp;favorite=1" aria-current="true" aria-label="Remove #tag-zz filter"`,
		`href="/library?view=archived&amp;q=x&amp;tag=tag-zz" aria-current="true" aria-label="Remove Favorites filter"`,
		`<a class="clear" href="/library?view=archived&amp;q=x">Clear filters</a>`,
	} {
		if !strings.Contains(page, want) {
			t.Fatal(want, page)
		}
	}
	if page := string(c.do("GET", "/library?view=archived", "", "", 200)); strings.Contains(page, "Reading list") || !strings.Contains(page, `<section class="banner"><h1>Archive</h1>`) {
		t.Fatal("Archive needs its own title")
	}
}
