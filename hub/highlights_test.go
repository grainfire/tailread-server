package hub

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func addArticle(t testing.TB, s *Store, title, body string) Item {
	t.Helper()
	i, err := s.Put(Item{Kind: "article", Title: title, SourceURL: "https://example.org/" + url.PathEscape(title)}, []byte(body))
	if err != nil {
		t.Fatal(err)
	}
	return i
}

func addMark(t testing.TB, s *Store, item, text, note string) Highlight {
	t.Helper()
	h, err := s.AddHighlight(context.Background(), Highlight{ID: uuid.NewString(), ItemID: item, Text: text, Note: note})
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func TestLocate(t *testing.T) {
	const article = "First, the same words here. Second, the same words there. Last."
	text := solid(article)
	at := func(part string) int { return strings.Index(text, solid(part)) }
	for name, tc := range map[string]struct {
		article string
		h       Highlight
		start   int // -1 when it must not be found
	}{
		"only place":             {article, Highlight{Text: "First, the"}, 0},
		"surroundings decide":    {article, Highlight{Text: "the same words", Prefix: "here. Second, ", Suffix: " there. Last."}, at("the same words there")},
		"other surroundings":     {article, Highlight{Text: "the same words", Prefix: "First, ", Suffix: " here. Second"}, at("the same words here")},
		"stale position":         {article, Highlight{Text: "the same words", Prefix: "Second, ", Suffix: " there", Position: 3}, at("the same words there")},
		"other spaces":           {article, Highlight{Text: "Second,\n\n the\tsame", Prefix: "words\u00a0here.", Suffix: "words"}, at("Second")},
		"ambiguous":              {article, Highlight{Text: "the same words"}, -1},
		"position breaks a tie":  {"ha ha ha ha", Highlight{Text: "ha", Position: 4}, 4},
		"near is not enough":     {"ha ha ha ha", Highlight{Text: "ha", Position: 3}, -1},
		"words gone":             {article, Highlight{Text: "the same sentence", Prefix: "First, ", Suffix: " here."}, -1},
		"another place entirely": {article, Highlight{Text: "Last", Prefix: "never written around ", Suffix: " this passage before"}, -1},
		"counts UTF-16 units":    {"😀 é one", Highlight{Text: "one"}, 3},
	} {
		start, ok := locate(solid(tc.article), tc.h)
		if ok != (tc.start >= 0) || ok && start != tc.start {
			t.Errorf("%s: got %d %v, want %d", name, start, ok, tc.start)
		}
	}
	rendered, _, err := renderText([]byte("# A &amp; B\n\nOne *two* [three](https://example.org/)\n\n```\na < b\n```\n"), false)
	if got := solidText(string(rendered)); err != nil || got != "A&BOnetwothreea<b" {
		t.Fatal(got, err)
	}
}

func TestHighlightAPI(t *testing.T) {
	s := testStore(t)
	c := client{t, Handler(s, "")}
	i := addArticle(t, s, "Slices", "Copying a slice does not copy the data.\n\nA small slice keeps a large array.")
	path := "/v1/items/" + i.ID + "/highlights"
	id := uuid.NewString()
	body := fmt.Sprintf(`{"id":%q,"text":"does not copy","prefix":"Copying a slice ","suffix":" the data.","position":13,"note":" Remember \r\n this "}`, id)
	var one, again Highlight
	c.json("POST", path, body, 200, &one)
	if one.ID != id || one.ItemID != i.ID || one.Note != "Remember \n this" || one.Start == nil || *one.Start != 13 {
		t.Fatalf("%+v", one)
	}
	// A retry returns the same highlight, also when its note differs by now.
	c.json("POST", path, strings.Replace(body, "Remember", "Other", 1), 200, &again)
	if !reflect.DeepEqual(one, again) {
		t.Fatalf("%+v\n%+v", one, again)
	}
	c.json("POST", path, strings.Replace(body, "does not copy", "copy", 1), 409, nil)

	var list struct{ Highlights []Highlight }
	c.json("GET", path, "", 200, &list)
	if len(list.Highlights) != 1 {
		t.Fatal(list)
	}
	at := "/v1/highlights/" + id
	var edited Highlight
	c.json("PATCH", at, `{"note":"New"}`, 200, &edited)
	if edited.Note != "New" || edited.CreatedAt != one.CreatedAt || edited.Start == nil {
		t.Fatalf("%+v", edited)
	}
	edited = Highlight{}
	c.json("PATCH", at, `{"note":null}`, 200, &edited)
	if edited.Note != "" {
		t.Fatal(edited)
	}
	c.json("PATCH", at, `{"text":"x"}`, 400, nil)
	c.json("PATCH", at, `{"note":"`+strings.Repeat("é", 2001)+`"}`, 400, nil)
	c.json("PATCH", at, `{"note":"`+strings.Repeat("é", 2000)+`"}`, 200, nil)

	// Deleting twice is fine, a late retry does not bring it back, and Undo does.
	c.json("DELETE", at, "", 200, nil)
	c.json("DELETE", at, "", 200, nil)
	c.json("POST", path, body, 409, nil)
	c.json("PATCH", at, `{"note":"x"}`, 404, nil)
	c.json("GET", path, "", 200, &list)
	if len(list.Highlights) != 0 {
		t.Fatal(list)
	}
	c.json("POST", at+"/restore", "", 200, &again)
	if again.CreatedAt != one.CreatedAt || again.Note != strings.Repeat("é", 2000) {
		t.Fatalf("%+v", again)
	}

	for _, bad := range []string{`{"text":" \n "}`, `{"id":"nope","text":"a"}`, `{"text":"a","color":"red"}`, `{"text":"a"} {}`,
		`{"text":"` + strings.Repeat("a", 10001) + `"}`, `{"text":"a","prefix":"` + strings.Repeat("a", 257) + `"}`, `{"text":"a","note":"` + strings.Repeat("a", 2001) + `"}`} {
		c.json("POST", path, bad, 400, nil)
	}
	c.json("POST", path, `{"text":"`+strings.Repeat("a", 300<<10)+`"}`, 413, nil)
	link, _ := s.Put(Item{Kind: "link", Title: "L"}, nil)
	c.json("POST", "/v1/items/"+link.ID+"/highlights", `{"text":"a"}`, 400, nil)
	for _, r := range [][3]string{{"POST", "/v1/items/none/highlights", `{"text":"a"}`}, {"GET", "/v1/items/none/highlights", ""},
		{"DELETE", "/v1/highlights/none", ""}, {"POST", "/v1/highlights/none/restore", ""}, {"PATCH", "/v1/highlights/none", `{"note":"a"}`}} {
		c.json(r[0], r[1], r[2], 404, nil)
	}
	for _, q := range []string{"limit=0", "limit=201", "after=x", "notes=maybe", "q=" + strings.Repeat("a", 1025)} {
		c.json("GET", "/v1/highlights?"+q, "", 400, nil)
	}
}

// Highlights use the same access rules as every other route.
func TestHighlightAccess(t *testing.T) {
	s := testStore(t)
	i := addArticle(t, s, "A", "Some words.")
	h := addMark(t, s, i.ID, "words", "")
	owned := Handler(s, "owner@example.org")
	for _, r := range [][2]string{{"GET", "/highlights"}, {"GET", "/v1/highlights"}, {"GET", "/v1/items/" + i.ID + "/highlights"}, {"POST", "/v1/items/" + i.ID + "/highlights"},
		{"PATCH", "/v1/highlights/" + h.ID}, {"DELETE", "/v1/highlights/" + h.ID}, {"POST", "/v1/highlights/" + h.ID + "/restore"}} {
		send := func(login, origin string) int {
			req := httptest.NewRequest(r[0], "https://hub.example"+r[1], strings.NewReader(`{"note":"stolen"}`))
			if login != "" {
				req.Header.Set("Tailscale-User-Login", login)
			}
			if origin != "" {
				req.Header.Set("Origin", origin)
			}
			w := httptest.NewRecorder()
			owned.ServeHTTP(w, req)
			return w.Code
		}
		if a, b := send("", ""), send("other@example.org", ""); a != 403 || b != 403 {
			t.Error(r, a, b)
		}
		if code := send("owner@example.org", "https://evil.example"); r[0] != "GET" && code != 403 {
			t.Error("cross-origin", r, code)
		}
	}
	if got, err := s.highlight(t.Context(), h.ID); err != nil || got.Note != "" {
		t.Fatal(got, err)
	}
}

func TestHighlightsPage(t *testing.T) {
	s := testStore(t)
	b := &browser{client: client{t, Handler(s, "")}}
	b.open("/highlights")
	b.want("No highlights yet.", `aria-current="page">Highlights</a>`)
	b.open("/library")
	b.want(`<a href="/highlights">Highlights</a>`)

	old := addArticle(t, s, "Older <b>", "Alpha one. Beta two & <i>three</i>.")
	recent := addArticle(t, s, "Newer", "Gamma four.")
	first := addMark(t, s, old.ID, "Alpha one", "Harbor <script>alert(1)</script>")
	addMark(t, s, recent.ID, "Gamma", "")
	addMark(t, s, old.ID, "two & <i>", "")
	lost := addMark(t, s, recent.ID, "never there", "")

	page := b.open("/highlights")
	b.want("two &amp; &lt;i&gt;", "&lt;script&gt;alert(1)", "Older &lt;b&gt;", "/read/"+old.ID+"?back=%2Fhighlights#highlight-"+first.ID, "2 highlights")
	if strings.Contains(page, "<script>alert") || strings.Contains(page, "style=") {
		t.Fatal(page)
	}
	// The article with the newest highlight comes first, with its newest highlight on top.
	order := []int{strings.Index(page, `id="item-`+recent.ID), strings.Index(page, "never there"), strings.Index(page, ">Gamma<"), strings.Index(page, `id="item-`+old.ID), strings.Index(page, "two &amp;"), strings.Index(page, "Alpha one")}
	for k := 1; k < len(order); k++ {
		if order[k-1] < 0 || order[k] < order[k-1] {
			t.Fatal(order)
		}
	}
	// A passage that is not in the article is kept, says so and has no link to it.
	b.want("This passage can no longer be found in the article")
	if strings.Contains(page, "#highlight-"+lost.ID) {
		t.Fatal("link to a missing passage")
	}

	b.open("/highlights?q=harb")
	b.want("1 highlight</h1>", "<mark>Harbor</mark>", "Alpha one")
	if strings.Contains(b.page, "Gamma") {
		t.Fatal(b.page)
	}
	b.open("/highlights?q=gam")
	b.want("<mark>Gamma</mark>")
	b.open("/highlights?notes=1")
	b.want("1 highlight</h1>", "Remove With notes filter")
	b.open("/highlights?q=nothing")
	b.want("No highlights match.")
	if part := b.open("/highlights?partial=1"); strings.Contains(part, "<html") || !strings.Contains(part, "Gamma") {
		t.Fatal(part)
	}
	// Search follows edits, and forgets deleted highlights.
	if _, err := s.SetHighlightNote(t.Context(), first.ID, "Lighthouse"); err != nil {
		t.Fatal(err)
	}
	b.open("/highlights?q=harbor")
	b.want("No highlights match.")
	b.open("/highlights?q=lighth")
	b.want("Alpha one")
	if err := s.DeleteHighlight(t.Context(), first.ID); err != nil {
		t.Fatal(err)
	}
	b.open("/highlights?q=lighth")
	b.want("No highlights match.")

	// The reader leads back to the same list, also after archiving.
	b.open("/read/" + recent.ID + "?back=%2Fhighlights%3Fq%3Dgam")
	b.want("Highlights</a>", `href="/highlights?q=gam#item-`+recent.ID)
	b.post("/library/"+recent.ID+"/archive", url.Values{"back": {"/highlights?q=gam#item-" + recent.ID}})
	b.want("1 item archived.", "Undo", "<mark>Gamma</mark>")
	if !strings.HasSuffix(b.at, "#item-"+recent.ID) {
		t.Fatal(b.at)
	}
}

func TestHighlightsOutliveTheirArticle(t *testing.T) {
	s := testStore(t)
	b := &browser{client: client{t, Handler(s, "")}}
	i := addArticle(t, s, "Lost pier", "The pier is long.")
	h := addMark(t, s, i.ID, "pier is", "Why")
	if _, err := s.SetStatus(i.ID, "archived"); err != nil {
		t.Fatal(err)
	}
	b.open("/highlights")
	b.want("Open in article", "pier is")
	b.do("DELETE", "/v1/items/"+i.ID, "", "", 200)
	b.open("/highlights")
	b.want("pier is", "Lost pier", `href="https://example.org/Lost%20pier"`, "No longer in the library")
	if strings.Contains(b.page, "Open in article") || strings.Contains(b.page, "/read/") {
		t.Fatal(b.page)
	}
	// The note can still change, but the article takes no new highlights.
	b.json("PATCH", "/v1/highlights/"+h.ID, `{"note":"Still"}`, 200, nil)
	b.json("POST", "/v1/items/"+i.ID+"/highlights", `{"text":"long"}`, 404, nil)
	var found struct{ Highlights []highlightMatch }
	b.json("GET", "/v1/highlights?item="+i.ID, "", 200, &found)
	if len(found.Highlights) != 1 || !found.Highlights[0].ItemDeleted || found.Highlights[0].Title != "Lost pier" || found.Highlights[0].Note != "Still" {
		t.Fatalf("%+v", found)
	}
	b.do("DELETE", "/v1/highlights/"+h.ID, "", "", 200)
	b.open("/highlights")
	b.want("No highlights yet.")
}

// Pages hold a limited number of highlights and together show each one once.
func TestThousandsOfHighlights(t *testing.T) {
	s := testStore(t)
	const articles, each = 60, 50
	tx, err := s.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	ids := make([]string, articles)
	for a := range articles {
		ids[a] = addArticleTx(t, s, tx, a)
	}
	for n := range articles * each {
		if _, err := tx.Exec(`INSERT INTO highlights(id,item_id,text,prefix,suffix,position,note,created_at,updated_at) VALUES(?,?,?,'','',0,?,'2026-01-01T00:00:00Z','')`,
			uuid.NewString(), ids[n*7%articles], fmt.Sprintf("passage number%d", n), strings.Repeat("odd", n%2)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	pages, after := 0, ""
	began := time.Now()
	for {
		found, total, next, err := s.FindHighlights(t.Context(), highlightQuery{After: after, Limit: highlightsPage})
		if err != nil || total != articles*each || len(found) > highlightsPage {
			t.Fatal(len(found), total, err)
		}
		for _, h := range found {
			if seen[h.ID] || h.inGroup != each {
				t.Fatal("repeated or miscounted", h)
			}
			seen[h.ID] = true
		}
		pages++
		if next == "" {
			break
		}
		// Deleting on one page skips nothing on the next.
		if pages == 1 {
			if err := s.DeleteHighlight(t.Context(), found[0].ID); err != nil {
				t.Fatal(err)
			}
			if _, err := s.RestoreHighlight(t.Context(), found[0].ID); err != nil {
				t.Fatal(err)
			}
		}
		after = next
	}
	if len(seen) != articles*each {
		t.Fatal(len(seen))
	}
	t.Logf("%d pages of %d highlights in %v", pages, len(seen), time.Since(began))
	w := httptest.NewRecorder()
	Handler(s, "").ServeHTTP(w, httptest.NewRequest("GET", "http://localhost/highlights?q=passage&notes=1", nil))
	if w.Code != 200 || strings.Count(w.Body.String(), `class="quote"`) != highlightsPage || !strings.Contains(w.Body.String(), "1500 highlights") {
		t.Fatal(w.Code, w.Body.Len())
	}
}

func addArticleTx(t *testing.T, s *Store, tx *sql.Tx, n int) string {
	t.Helper()
	id := uuid.NewString()
	digest := fmt.Sprintf("%064x", n+1)
	if err := os.WriteFile(filepath.Join(s.blobs, digest), []byte("passage"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(`INSERT INTO items(id,kind,title,status,body_sha256,body_bytes,created_at,updated_at) VALUES(?,'article',?,'inbox',?,7,'','')`, id, fmt.Sprint("Article ", n), digest); err != nil {
		t.Fatal(err)
	}
	return id
}

// The article on the page, its ETag and the cached copy do not change with highlights.
func TestHighlightsLeaveTheArticleAlone(t *testing.T) {
	s := testStore(t)
	h := Handler(s, "")
	i := addArticle(t, s, "Same", "Same words.")
	get := func() (string, string) {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "http://localhost/read/"+i.ID, nil))
		return w.Body.String(), w.Header().Get("ETag")
	}
	page, tag := get()
	key := renderKey{digest: i.BodySHA256, webArticle: true}
	cached := s.rendered.get(key)
	version := s.itemsVer.Load()
	addMark(t, s, i.ID, "words", "A note")
	client{t, h}.do("GET", "/v1/items/"+i.ID+"/highlights", "", "", 200)
	again, tag2 := get()
	if page != again || tag != tag2 || cached == nil || s.rendered.get(key) != cached || s.itemsVer.Load() != version {
		t.Fatal("the article was rendered again or changed")
	}
}

func openRaw(t *testing.T, dir string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: filepath.Join(dir, "tailread.db")}).String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func TestFailedHighlightUpgradeLeavesV3(t *testing.T) {
	dir := v2Library(t, "CREATE TABLE highlights(x);")
	if s, err := Open(dir); err == nil {
		s.Close()
		t.Fatal("expected the migration to fail")
	}
	db := openRaw(t, dir)
	var version, items, added int
	db.QueryRow("PRAGMA user_version").Scan(&version)
	db.QueryRow("SELECT count(*) FROM items").Scan(&items)
	db.QueryRow("SELECT count(*) FROM sqlite_master WHERE name LIKE 'highlight%' AND name!='highlights'").Scan(&added)
	if version != 3 || items != 3 || added != 0 {
		t.Fatal(version, items, added)
	}
}

// Builds the released v0.6.5 and lets it create a library, then open it again after this
// version upgraded it and saved highlights.
func TestReleasedVersionOpensUpgradedLibrary(t *testing.T) {
	const release = "v0.6.5"
	if testing.Short() {
		t.Skip("builds " + release)
	}
	source := t.TempDir()
	archive, err := exec.Command("git", "-C", "..", "archive", "--format=tar", release).Output()
	if err != nil {
		t.Skipf("%s is not in this clone: %v", release, err)
	}
	unpack := exec.Command("tar", "-x", "-C", source)
	unpack.Stdin = bytes.NewReader(archive)
	if out, err := unpack.CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	program := filepath.Join(t.TempDir(), "tailread")
	build := exec.Command("go", "build", "-o", program, ".")
	build.Dir = source
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	dir := t.TempDir()
	serve := func(use func(base string)) {
		t.Helper()
		cmd := exec.Command(program, "serve", "-port", "0", "-data", dir)
		stderr, err := cmd.StderrPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		defer func() { cmd.Process.Kill(); cmd.Wait() }()
		line, _ := bufio.NewReader(stderr).ReadString('\n')
		_, address, ok := strings.Cut(strings.TrimSpace(line), "Library ")
		if !ok {
			t.Fatalf("%s did not start: %q", release, line)
		}
		use(strings.TrimSuffix(address, "/library"))
	}
	call := func(method, address, body string) []byte {
		t.Helper()
		req, _ := http.NewRequest(method, address, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		data, _ := io.ReadAll(res.Body)
		if res.StatusCode != 200 {
			t.Fatal(method, address, res.StatusCode, string(data))
		}
		return data
	}
	var manifest []byte
	var items [2]Item
	serve(func(base string) {
		for k := range items {
			data := call("POST", base+"/v1/items", fmt.Sprintf(`{"title":"Pier %d","text":"The old pier %d.","note":"Why","tags":["sea"]}`, k, k))
			if err := json.Unmarshal(data, &items[k]); err != nil {
				t.Fatal(err)
			}
		}
		call("POST", base+"/v1/items/"+items[0].ID+"/favorite", "")
		manifest = call("GET", base+"/v1/items", "")
	})

	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if ent, err := s.getManifest(); err != nil || !bytes.Equal(bytes.TrimSpace(manifest), bytes.TrimSpace(ent.raw)) {
		t.Fatalf("%s\n%s\n%v", manifest, ent.raw, err)
	}
	for k := range items {
		addMark(t, s, items[k].ID, "old pier", fmt.Sprint("Note ", k))
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	// The old program reads, saves, searches, archives and deletes in the upgraded library.
	serve(func(base string) {
		if again := call("GET", base+"/v1/items", ""); !bytes.Equal(again, manifest) {
			t.Fatalf("%s\n%s", manifest, again)
		}
		if page := call("GET", base+"/read/"+items[0].ID, ""); !bytes.Contains(page, []byte("The old pier 0.")) {
			t.Fatal(string(page))
		}
		call("POST", base+"/v1/items", `{"title":"Later","text":"Saved by the old program."}`)
		if found := call("GET", base+"/v1/search?q=program", ""); !bytes.Contains(found, []byte("Later")) {
			t.Fatal(string(found))
		}
		call("POST", base+"/v1/items/"+items[0].ID+"/archive", "")
		call("DELETE", base+"/v1/items/"+items[1].ID, "")
	})

	// Back in this version every highlight is still there.
	s, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	found, total, _, err := s.FindHighlights(t.Context(), highlightQuery{Text: "note", Limit: 10})
	if err != nil || total != 2 || !found[0].ItemDeleted || found[0].Title != "Pier 1" || found[1].ItemDeleted {
		t.Fatalf("%+v %v", found, err)
	}
}

func BenchmarkHighlights(b *testing.B) {
	s, err := Open(b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	defer s.Close()
	var items []Item
	for n := range 200 {
		items = append(items, addArticle(b, s, fmt.Sprint("Article ", n), fmt.Sprintf("Only%d. ", n)+strings.Repeat("Some words of an article. ", 400)))
	}
	for n := range 10000 {
		addMark(b, s, items[n%200].ID, fmt.Sprintf("Only%d", n%200), fmt.Sprint("thought ", n))
	}
	h := Handler(s, "")
	for name, path := range map[string]string{"page": "/highlights", "search": "/highlights?q=thought", "article": "/v1/items/" + items[0].ID + "/highlights"} {
		b.Run(name, func(b *testing.B) {
			for b.Loop() {
				w := httptest.NewRecorder()
				h.ServeHTTP(w, httptest.NewRequest("GET", "http://localhost"+path, nil))
				if w.Code != 200 {
					b.Fatal(w.Code)
				}
			}
		})
	}
	b.Run("page_cold", func(b *testing.B) {
		for b.Loop() {
			s.places.places, s.rendered = nil, newRenderCache(64, 2<<20)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest("GET", "http://localhost/highlights", nil))
		}
	})
}

// Empty lists are [] in the JSON, never null.
func TestEmptyHighlightListsAreArrays(t *testing.T) {
	s := testStore(t)
	c := client{t, Handler(s, "")}
	const none = `{"highlights":[],"total":0}`
	want := func(path, want string) {
		t.Helper()
		if got := strings.TrimSpace(string(c.do("GET", path, "", "", 200))); got != want {
			t.Errorf("%s: %s, want %s", path, got, want)
		}
	}
	want("/v1/highlights", none)
	i := addArticle(t, s, "Pier", "The old pier.")
	want("/v1/items/"+i.ID+"/highlights", `{"highlights":[]}`)
	addMark(t, s, i.ID, "old pier", "")
	for _, query := range []string{"q=nothing", "q=%21%21", "notes=1", "item=none"} {
		want("/v1/highlights?"+query, none)
	}
}
