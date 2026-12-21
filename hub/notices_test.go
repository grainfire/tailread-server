package hub

import (
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

// browser posts forms and follows the redirect, like a browser without JavaScript.
type browser struct {
	client
	page, at string
}

func (b *browser) open(path string) string {
	b.t.Helper()
	b.at = path
	b.page = string(b.do("GET", path, "", "", 200))
	return b.page
}

func (b *browser) post(path string, form url.Values) string {
	b.t.Helper()
	r := httptest.NewRequest("POST", "http://localhost"+path, strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	b.h.ServeHTTP(w, r)
	if w.Code != 303 {
		b.t.Fatalf("%s: %d %s", path, w.Code, w.Body)
	}
	to := w.Header().Get("Location")
	page, _, _ := strings.Cut(to, "#")
	b.open(page)
	b.at = to
	return b.page
}

var noticeKey = regexp.MustCompile(`name="notice" value="([^"]+)"`)

func (b *browser) undo() string {
	b.t.Helper()
	m := noticeKey.FindStringSubmatch(b.page)
	if m == nil {
		b.t.Fatal("no Undo on ", b.at)
	}
	return b.post("/library/undo", url.Values{"notice": {m[1]}, "back": {strings.Split(b.at, "#")[0]}})
}

func (b *browser) want(parts ...string) {
	b.t.Helper()
	for _, p := range parts {
		if !strings.Contains(b.page, p) {
			b.t.Fatalf("%q missing from %s:\n%s", p, b.at, b.page)
		}
	}
}

func TestUndoReversesOnlyWhatChanged(t *testing.T) {
	s := testStore(t)
	b := &browser{client: client{t, Handler(s, "")}}
	ids := map[string]string{}
	for _, title := range []string{"One", "Two", "Three", "Four"} {
		i, err := s.Put(Item{Kind: "article", Title: title}, []byte(title))
		if err != nil {
			t.Fatal(err)
		}
		ids[title] = i.ID
	}
	status := func(want string) {
		t.Helper()
		got := ""
		for _, title := range []string{"One", "Two", "Three", "Four"} {
			i, err := s.Get(ids[title])
			if err != nil {
				t.Fatal(err)
			}
			got += i.Status[:1]
		}
		if got != want {
			t.Fatalf("statuses %s, want %s", got, want)
		}
	}
	s.SetStatus(ids["One"], "archived")

	// One was archived before, so only Two and Three change, and only they come back.
	b.open("/library")
	b.post("/library/bulk", url.Values{"id": {ids["One"], ids["Two"], ids["Three"]}, "action": {"archive"}, "back": {"/library#item-" + ids["Four"]}})
	b.want("2 items archived.", ">Undo<")
	if !strings.HasSuffix(b.at, "#item-"+ids["Four"]) {
		t.Fatal(b.at)
	}
	status("aaai")
	key := noticeKey.FindStringSubmatch(b.page)[1]
	b.undo()
	b.want("Undone. 2 items back in Inbox.")
	status("aiii")
	// A second Undo from an old tab does nothing.
	b.post("/library/undo", url.Values{"notice": {key}})
	b.want("That can no longer be undone.")
	status("aiii")

	// A deleted item stays deleted.
	b.post("/library/bulk", url.Values{"id": {ids["Two"], ids["Three"]}, "action": {"archive"}})
	s.SetStatus(ids["Two"], "deleted")
	b.undo()
	b.want("1 item back in Inbox.")
	status("adii")

	// Restoring from Archive, one item at a time.
	b.open("/library?view=archived")
	b.want(`action="/library/` + ids["One"] + `/restore"`)
	b.post("/library/"+ids["One"]+"/restore", url.Values{"back": {"/library?view=archived"}})
	b.want("1 item moved to Inbox.")
	status("idii")
	b.undo()
	status("adii")
	if !strings.Contains(b.at, "view=archived") {
		t.Fatal(b.at)
	}

	// Nothing changed, nothing to confirm.
	b.post("/library/"+ids["One"]+"/archive", url.Values{"back": {"/library"}})
	if strings.Contains(b.page, `class="notice"`) {
		t.Fatal("notice for an archive that changed nothing")
	}

	// A removed note comes back, but never over a newer one.
	s.SetNote(t.Context(), ids["Four"], "Keep <this>")
	b.post("/library/"+ids["Four"]+"/note", url.Values{"clear": {"1"}, "note": {"x"}, "back": {"/read/" + ids["Four"]}})
	b.want("Note removed.")
	b.undo()
	b.want("Undone. The note is back.", "Keep &lt;this&gt;")
	b.post("/library/"+ids["Four"]+"/note", url.Values{"clear": {"1"}, "back": {"/library"}})
	s.SetNote(t.Context(), ids["Four"], "Newer")
	b.undo()
	b.want("That can no longer be undone.")
	if i, _ := s.Get(ids["Four"]); i.Note != "Newer" {
		t.Fatal(i.Note)
	}

	// Unstarring inside the favorites list removes the card, so it gets a notice too.
	s.Apply(t.Context(), []string{ids["Four"]}, actFavorite, nil)
	b.post("/library/"+ids["Four"]+"/unfavorite", url.Values{"back": {"/library?favorite=1"}})
	b.want("1 item removed from Favorites.")
	b.undo()
	b.want("Undone. 1 item back in Favorites.", `/read/`+ids["Four"])
}

func TestNoticesAreBoundedAndPrivate(t *testing.T) {
	s := testStore(t)
	b := &browser{client: client{t, Handler(s, "")}}
	first := s.notices.add(notice{text: "first"})
	for range maxNotices {
		s.notices.add(notice{text: "later"})
	}
	if _, ok := s.notices.get(first); ok || len(s.notices.list) != maxNotices {
		t.Fatal("old notices are kept")
	}
	// The address cannot put words on the page, and the shared page cache stays clean.
	if page := b.open("/library?notice=Pwned"); strings.Contains(page, "Pwned") || strings.Contains(page, `class="notice"`) {
		t.Fatal(page)
	}
	key := s.notices.add(notice{text: "Shown once"})
	b.open("/library?notice=" + key)
	b.want("Shown once")
	if strings.Contains(b.open("/library"), "Shown once") {
		t.Fatal("notice reached the cached page")
	}
}

func TestReturnAddresses(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"/library?q=a b&tag=x&notice=k&partial=1#item-1-a", "/library?q=a+b&tag=x#item-1-a"},
		{"/library#top", "/library"},
		{"/library#item-\"><script>", "/library"},
		{"/read/x?back=%2Flibrary%3Fq%3Da%26tag%3Db%23item-9", "/read/x?back=%2Flibrary%3Fq%3Da%26tag%3Db"},
		{"/read/x?back=https%3A%2F%2Fevil.example%2Flibrary", "/read/x"},
		{"/read/x?back=%2F%2Fevil.example%2Flibrary", "/read/x"},
		{"/read/x?back=%2Fread%2Fy", "/read/x"},
		{"/read/x?back=%2Flibrary.evil", "/read/x"},
		{"//evil.example/library", "-"},
		{"/\\evil.example/library", "-"},
		{"javascript:alert(1)", "-"},
		{"/library/../v1/items", "-"},
		{"\t//evil.example", "-"},
		{"", "-"},
	} {
		if got := safeBack(tc.in, "-"); got != tc.want {
			t.Errorf("safeBack(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestReaderReturnsToTheSameList(t *testing.T) {
	s := testStore(t)
	b := &browser{client: client{t, Handler(s, "")}}
	var ids []string
	for _, title := range []string{"Copd one", "Copd two", "Copd three"} {
		i, _ := s.Put(Item{Kind: "article", Title: title, Tags: []string{"copd"}}, []byte(title))
		ids = append(ids, i.ID)
	}
	list := "/library?q=copd&tag=copd"
	b.open(list)
	reader := readerLink(ids[1], list)
	b.want(`href="` + reader + `"`)
	b.open(reader)
	b.want(`href="`+list[:len(list)-9]+`&amp;tag=copd#item-`+ids[1]+`"`, `name="back" value="`+reader+`"`)
	// Archiving returns to the list, at the next item.
	form := regexp.MustCompile(`/archive">\s*<input type="hidden" name="back" value="([^"]+)"`).FindStringSubmatch(b.page)
	b.post("/library/"+ids[1]+"/archive", url.Values{"back": {strings.ReplaceAll(form[1], "&amp;", "&")}})
	if !strings.HasSuffix(b.at, "&q=copd&tag=copd#item-"+ids[0]) {
		t.Fatal(b.at)
	}
	b.want("1 item archived.", "2 matches in Inbox")
	// An address from elsewhere is ignored.
	b.open("/read/" + ids[0] + "?back=https%3A%2F%2Fevil.example%2Flibrary")
	if strings.Contains(b.page, "evil.example") {
		t.Fatal(b.page)
	}
}

func TestLibrarySearchShowsTitleMatchesFirst(t *testing.T) {
	s := testStore(t)
	c := client{t, Handler(s, "")}
	for _, x := range [][2]string{
		{"Field journal 20", "short"}, {"Atlas", "field journal passage 20"}, {"Field journal 201", "x"}, {"Coast", "Field journal, page 20."},
	} {
		s.Put(Item{Kind: "article", Title: x[0]}, []byte(x[1]))
	}
	order := func(page string) string {
		var out []string
		for _, m := range regexp.MustCompile(`aria-label="Select ([^"]+)"`).FindAllStringSubmatch(page, -1) {
			out = append(out, m[1])
		}
		return strings.Join(out, ", ")
	}
	if got := order(string(c.do("GET", "/library?q=field+journal+20", "", "", 200))); got != "Field journal 201, Field journal 20, Coast, Atlas" {
		t.Fatal(got)
	}
	// The API and the CLI stay newest first.
	var found struct{ Items []Match }
	c.json("GET", "/v1/search?q=field+journal+20", "", 200, &found)
	if len(found.Items) != 4 || found.Items[0].Title != "Coast" || found.Items[3].Title != "Field journal 20" {
		t.Fatalf("%+v", found)
	}
}
