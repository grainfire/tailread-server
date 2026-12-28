package hub

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"
)

const browserAccept = "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8"

func TestErrorPagesOnlyForBrowsers(t *testing.T) {
	s := testStore(t)
	h := Handler(s, "")
	send := func(method, path, form string, headers map[string]string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://localhost"+path, strings.NewReader(form))
		if form != "" {
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		for k, v := range headers {
			r.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	long := url.Values{"note": {strings.Repeat("n", maxNoteChars+1)}, "back": {"/library?tag=copd"}}.Encode()
	item, _ := s.Put(Item{Kind: "article", Title: "A"}, []byte("alpha"))
	for _, tc := range []struct {
		method, path, form string
		status             int
		want, back         string
	}{
		{"GET", "/read/missing", "", 404, "Item unavailable", "/library"},
		{"GET", "/library?favorite=maybe", "", 400, "Favorite must be true or false.", "/library"},
		{"GET", "/library?q=" + strings.Repeat("x", 1025), "", 400, "Search too long.", "/library"},
		{"GET", "/nowhere?x=<script>", "", 404, "Page not found", "/library"},
		{"GET", "/library/bulk", "", 405, "That did not work", "/library"},
		{"POST", "/library/bulk", "id=x&action=tag&tag=+&back=%2Flibrary%3Fview%3Darchived", 400, "Provide at least one tag.", "/library?view=archived"},
		{"POST", "/library/bulk", "id=x&action=tag&back=https%3A%2F%2Fevil.example", 400, "Provide at least one tag.", "/library"},
		{"POST", "/library/" + item.ID + "/note", long, 400, "at most 2000 characters", "/library?tag=copd"},
		{"POST", "/library/missing/archive", "x=1", 404, "Item unavailable", "/library"},
	} {
		plain := send(tc.method, tc.path, tc.form, map[string]string{"Accept": "*/*"})
		page := send(tc.method, tc.path, tc.form, map[string]string{"Accept": browserAccept})
		if plain.Code != tc.status || page.Code != tc.status || strings.Contains(plain.Body.String(), "<html") {
			t.Fatalf("%s %s: plain %d, page %d, %s", tc.method, tc.path, plain.Code, page.Code, plain.Body)
		}
		body := page.Body.String()
		if page.Header().Get("Content-Security-Policy") != htmlCSP || !strings.HasPrefix(page.Header().Get("Content-Type"), "text/html") ||
			!strings.Contains(body, tc.want) || !strings.Contains(body, `href="`+tc.back+`"`) || strings.Contains(body, "<script>") {
			t.Fatalf("%s %s: %v %s", tc.method, tc.path, page.Header(), body)
		}
		if page.Header().Get("Allow") != plain.Header().Get("Allow") {
			t.Fatal("Allow header lost")
		}
	}
	// The API never answers with a page, except for a PDF card opened as a document.
	api := map[string]string{"Accept": browserAccept}
	if w := send("GET", "/v1/items/missing", "", api); w.Body.String() != "{\"error\":\"item not found\"}\n" || w.Code != 404 {
		t.Fatal(w.Code, w.Body)
	}
	if w := send("GET", "/v1/items/missing/body", "", api); strings.Contains(w.Body.String(), "<html") {
		t.Fatal(w.Body)
	}
	api["Sec-Fetch-Dest"] = "document"
	if w := send("GET", "/v1/items/missing/body", "", api); w.Code != 404 || !strings.Contains(w.Body.String(), "Item unavailable") {
		t.Fatal(w.Code, w.Body)
	}

	// The identity check answers everyone the same way, without a page.
	owned := Handler(s, "owner@example.com")
	for _, path := range []string{"/library", "/read/missing", "/nowhere", "/style.css"} {
		r := httptest.NewRequest("GET", "http://hub.example"+path, nil)
		r.Header.Set("Accept", browserAccept)
		w := httptest.NewRecorder()
		owned.ServeHTTP(w, r)
		if w.Code != http.StatusForbidden || w.Body.String() != "{\"error\":\"Tailread requires the owner’s Tailscale identity\"}\n" || w.Header().Get("Content-Security-Policy") != "" {
			t.Fatal(path, w.Code, w.Header(), w.Body)
		}
	}
}

// Dark non-color tokens appear twice, for ui.js and for browsers without it, and must stay
// identical. Light/dark color tokens are unified via light-dark() in :root, and Sepia defines
// the complete matching token set.
func TestDarkColorsMatch(t *testing.T) {
	css, err := os.ReadFile("style.css")
	if err != nil {
		t.Fatal(err)
	}
	blocks := map[string]string{}
	for _, m := range regexp.MustCompile(`(:root[^{]*)\{([^}]*)\}`).FindAllStringSubmatch(string(css), -1) {
		blocks[strings.TrimSpace(m[1])] = strings.Join(strings.Fields(m[2]), " ")
	}
	chosen, system := blocks[`:root[data-theme="dark"]`], blocks[`:root:not([data-theme])`]
	if chosen == "" || chosen != system {
		t.Fatalf("dark overrides differ:\n%s\n%s", chosen, system)
	}
	name := regexp.MustCompile(`(--[\w-]+):`)
	rootNames := name.FindAllString(blocks[":root"], -1)
	sepiaNames := name.FindAllString(blocks[`:root[data-theme="sepia"]`], -1)
	if strings.Join(rootNames, "") != strings.Join(sepiaNames, "") {
		t.Fatalf("root and sepia define different tokens:\n%v\n%v", rootNames, sepiaNames)
	}
	if !strings.Contains(blocks[":root"], "light-dark(") {
		t.Fatal("expected :root to define light/dark color pairs via light-dark()")
	}
}

func TestTablesKeepAlignmentWithoutInlineStyle(t *testing.T) {
	body, _, err := renderText([]byte("| a | b |\n| --- | ---: |\n| 1 | 2 |\n"), false)
	if err != nil || strings.Contains(string(body), "style=") || !strings.Contains(string(body), `<td align="right">2</td>`) {
		t.Fatal(body, err)
	}
}
