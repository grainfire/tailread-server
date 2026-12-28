package hub

import (
	"bytes"
	"fmt"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"testing"
)

func sectionsOf(t *testing.T, source string) (string, []section) {
	t.Helper()
	body, sections, err := renderText([]byte(source), false)
	if err != nil {
		t.Fatal(err)
	}
	return string(body), sections
}

func TestSections(t *testing.T) {
	_, got := sectionsOf(t, strings.Join([]string{
		"# Plain",
		"## With *emphasis*, `a<b>()`, [a link](https://example.org) and CO<sub>2</sub>",
		"## Tom &amp; Ann \\_x\\_ \\&lt; <script>alert(1)</script>",
		"## ",
		"## ***",
		"## \u200b¶",
		"## ![only a picture](/figures/x)",
		"> ## In a quote\n>\n> - ## In a list in a quote",
		"```\n## In code\n```",
		"    ## In indented code",
		"| ## In a table |\n| --- |\n| ## Cell |",
		"- ## In a list",
		"Underlined\n---",
		"###### Permalink ¶",
		"## Plain",
		"## 章节一",
	}, "\n\n"))
	want := []section{
		{1, "Plain"},
		{2, "With emphasis, a<b>(), a link and CO2"},
		{2, "Tom & Ann _x_ &lt; alert(1)"},
		{2, "In a list"},
		{2, "Underlined"},
		{6, "Permalink"},
		{2, "Plain"},
		{2, "章节一"},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("got  %+v\nwant %+v", got, want)
	}
	if long := plainTitle(strings.Repeat("é", 5000)); len([]rune(long)) != contentsMaxTitle+1 {
		t.Fatalf("title of %d characters", len([]rune(long)))
	}
}

func TestSectionIDs(t *testing.T) {
	source := "## size\n\n## size\n\n## \" onclick=\"x\n\n> ## quoted\n\n##\n\n## viewer {#viewer}\n\n[there](#size)\n"
	body, _ := sectionsOf(t, source)
	if again, _ := sectionsOf(t, source); again != body {
		t.Fatal("IDs are not stable")
	}
	var ids []string
	for _, m := range regexp.MustCompile(` id="([^"]*)"`).FindAllStringSubmatch(body, -1) {
		ids = append(ids, m[1])
	}
	if !slices.Equal(ids, []string{"section-1", "section-2", "section-3", "section-4"}) || !strings.Contains(body, `href="#size"`) || strings.Contains(body, `" onclick="`) {
		t.Fatal(ids, body)
	}
	// No ID on the page, whether in the template or in the article, is used twice.
	var page bytes.Buffer
	renderReaderPage(&page, Item{ID: "x", Kind: "article", Title: "T", Status: "inbox", BodyBytes: 9000}, 0, &renderedArticle{html: body, sections: []section{{2, "size"}, {2, "size"}, {2, "c"}, {2, "d"}}}, "")
	seen := map[string]bool{}
	for _, m := range regexp.MustCompile(` id="([^"]*)"`).FindAllStringSubmatch(page.String(), -1) {
		if seen[m[1]] {
			t.Errorf("ID %q is used twice", m[1])
		}
		seen[m[1]] = true
	}
	for _, m := range regexp.MustCompile(`href="#(section-[^"]*)"`).FindAllStringSubmatch(page.String(), -1) {
		if !seen[m[1]] {
			t.Errorf("link to missing %q", m[1])
		}
	}
}

func contentsOf(i Item, sections ...section) string {
	var buf bytes.Buffer
	writeContents(&buf, i, sections)
	return buf.String()
}

func TestContentsList(t *testing.T) {
	long := Item{Title: "Tides", BodyBytes: contentsMinBytes}
	outline := func(html string) string {
		_, html, _ = strings.Cut(html, `aria-label="Contents">`)
		html, _, _ = strings.Cut(html, `</div>`)
		return regexp.MustCompile(`</?span>`).ReplaceAllString(html, "")
	}
	// Starts at h3, goes up, skips h3 on the way to h4, and escapes titles.
	got := outline(contentsOf(long, section{3, "a"}, section{2, "b"}, section{4, "<img src=x onerror='1'>"}, section{3, "d"}, section{2, "e"}))
	want := `<ol><li><a href="#section-1">a</a></li><li><a href="#section-2">b</a><ol><li><a href="#section-3">&lt;img src=x onerror=&#39;1&#39;&gt;</a></li><li><a href="#section-4">d</a></li></ol></li><li><a href="#section-5">e</a></li></ol>`
	if got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
	if html := contentsOf(long, slices.Repeat([]section{{2, "s"}}, 300)...); strings.Count(html, "<i></i>") != contentsMaxMarks || strings.Count(html, "<li>") != 300 {
		t.Fatal("marks are not limited")
	}
}

func TestContentsAppear(t *testing.T) {
	three := []section{{2, "a"}, {2, "b"}, {2, "c"}}
	title := func(s string) []section { return append([]section{{1, s}}, three...) }
	long := Item{Title: "Slow tides - Harbor News", BodyBytes: contentsMinBytes}
	for _, tc := range []struct {
		name     string
		item     Item
		sections []section
		links    int
	}{
		{"three sections", long, three, 3},
		{"two sections", long, three[:2], 0},
		{"short text", Item{BodyBytes: contentsMinBytes - 1}, three, 0},
		{"no sections", long, nil, 0},
		{"too many", long, slices.Repeat(three, contentsMaxSections), 0},
		{"title repeated", long, title("Slow tides — Harbor news"), 3},
		{"title without the site", long, title("SLOW  TIDES"), 3},
		{"title does not count", long, title("Slow tides")[:3], 0},
		{"another first heading", long, title("Slow"), 4},
		{"later repeat stays", long, append(slices.Clone(three), section{2, "Slow tides"}), 4},
	} {
		if got := strings.Count(contentsOf(tc.item, tc.sections...), `href="#section-`); got != tc.links {
			t.Errorf("%s: %d links, want %d", tc.name, got, tc.links)
		}
	}
	if html := contentsOf(long, title("Slow tides")...); strings.Contains(html, "#section-1\"") || !strings.Contains(html, "#section-4\"") {
		t.Errorf("links do not match the headings: %s", html)
	}
}

func TestReaderContentsPage(t *testing.T) {
	s := testStore(t)
	h := Handler(s, "")
	var text strings.Builder
	for k := range 4 {
		fmt.Fprintf(&text, "## Part %d\n\n%s\n\n", k, strings.Repeat("Made-up words. ", 80))
	}
	// Two items share one stored text, but their titles differ.
	first, err := s.Put(Item{Kind: "article", Title: "Tides"}, []byte(text.String()))
	if err != nil {
		t.Fatal(err)
	}
	second, err := s.Put(Item{Kind: "article", Title: "Part 0"}, []byte(text.String()))
	if err != nil {
		t.Fatal(err)
	}
	for id, links := range map[string]int{first.ID: 4, second.ID: 3} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "http://localhost/read/"+id, nil))
		if got := strings.Count(w.Body.String(), `href="#section-`); w.Code != 200 || got != links {
			t.Errorf("%d links, want %d", got, links)
		}
	}
}

// Pages from version 0.6.2 had this ETag. They must be loaded again.
func TestReaderETagChangedWithFormat(t *testing.T) {
	const old = `"f00aaa88ce814ed42a700363247b19f1"`
	if readerETag(Item{BodySHA256: "abc", Status: "inbox", Title: "T"}, 0, "") == old {
		t.Fatal("old reader pages would be reused")
	}
}

func TestHeadingNormalizationAndLazyFigures(t *testing.T) {
	body, _ := sectionsOf(t, "# Main\n\n## Sub\n\n#### Skipped\n\n> # In quote\n\n![Chart](/figures/0123456789abcdef)\n")
	if strings.Contains(body, "<h1") {
		t.Fatalf("rendered article emitted duplicate <h1>: %s", body)
	}
	if !strings.Contains(body, `id="section-1"`) || !strings.Contains(body, `>Main</h2>`) || !strings.Contains(body, `>Sub</h3>`) || !strings.Contains(body, `>Skipped</h4>`) {
		t.Fatalf("unexpected heading normalization: %s", body)
	}
	if !strings.Contains(body, `loading="lazy"`) || !strings.Contains(body, `decoding="async"`) {
		t.Fatalf("figure missing lazy/async attributes: %s", body)
	}
	skipped, _ := sectionsOf(t, "## Alpha\n\n#### Beta\n")
	if !strings.Contains(skipped, `>Alpha</h2>`) || !strings.Contains(skipped, `>Beta</h3>`) {
		t.Fatalf("skipped heading level was not normalized: %s", skipped)
	}
}
