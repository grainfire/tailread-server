package cli

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/grainfire/tailread-server/hub"
)

// testHub starts a real hub on loopback with an empty library.
func testHub(t *testing.T) string {
	t.Helper()
	store, err := hub.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(hub.Handler(store, ""))
	t.Cleanup(func() { server.Close(); store.Close() })
	t.Setenv("TAILREAD_URL", server.URL)
	return server.URL
}

func saved(t *testing.T, stdin string, args ...string) item {
	t.Helper()
	var out bytes.Buffer
	if err := add(args, strings.NewReader(stdin), &out); err != nil {
		t.Fatal(err)
	}
	var i item
	if err := json.Unmarshal(out.Bytes(), &i); err != nil {
		t.Fatal(err)
	}
	return i
}

func run(t *testing.T, f func(*bytes.Buffer) error) string {
	t.Helper()
	var out bytes.Buffer
	if err := f(&out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	return out.String()
}

func TestAgentReading(t *testing.T) {
	base := testHub(t)
	long := "# COPD deal roundup\n\n" + strings.Repeat("Licensing terms for inhaled COPD therapies were announced. ", 40) +
		"\n\n## Second deal\n\n" + strings.Repeat("A royalty agreement followed. ", 40)
	copd := saved(t, long, "-title", "COPD deal roundup", "-tag", "COPD", "-tag", "deals,pharma", "-note", "For the Q3 review", "-")
	if !reflect.DeepEqual(copd.Tags, []string{"copd", "deals", "pharma"}) {
		t.Fatalf("%+v", copd)
	}
	other := saved(t, "Asthma inhaler notes", "-")
	dir := t.TempDir()
	pdf := filepath.Join(dir, "deck.pdf")
	os.WriteFile(pdf, []byte("%PDF-1.4\n%%EOF\n"), 0600)
	deck := saved(t, "", "-tag", "deals", pdf)
	if deck.Kind != "pdf" || !reflect.DeepEqual(deck.Tags, []string{"deals"}) {
		t.Fatalf("%+v", deck)
	}

	text := run(t, func(w *bytes.Buffer) error { return find([]string{"copd", "licensing"}, true, w) })
	for _, want := range []string{`1 of 1 items matching "copd licensing"`, "[1] COPD deal roundup", "#copd · #deals", "link: " + base + "/read/" + copd.ID, "note: For the Q3 review", "> "} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q in\n%s", want, text)
		}
	}
	var page struct {
		Query string `json:"query"`
		Total int    `json:"total"`
		Items []item `json:"items"`
	}
	data := run(t, func(w *bytes.Buffer) error { return find([]string{"-json", "-tag", "deals", "-limit", "1"}, false, w) })
	if err := json.Unmarshal([]byte(data), &page); err != nil || page.Total != 2 || len(page.Items) != 1 || page.Items[0].ID != deck.ID ||
		page.Items[0].Link != base+"/v1/items/"+deck.ID+"/body" {
		t.Fatal(err, data)
	}
	if text := run(t, func(w *bytes.Buffer) error { return find([]string{"-tag", "deals", "-limit", "1"}, false, w) }); !strings.Contains(text, "1 more.") {
		t.Fatal(text)
	}
	if text := run(t, func(w *bytes.Buffer) error { return find([]string{"nothing-like-this"}, true, w) }); !strings.Contains(text, "No items match") {
		t.Fatal(text)
	}
	if err := find(nil, true, new(bytes.Buffer)); err == nil {
		t.Fatal("search without a query")
	}
	if err := find([]string{"-status", "gone"}, false, new(bytes.Buffer)); err == nil || !strings.Contains(err.Error(), "status must be") {
		t.Fatal(err)
	}

	// Reading in bounded chunks: every character appears once across the chunks.
	first := run(t, func(w *bytes.Buffer) error { return read([]string{"-max-chars", "1500", copd.ID}, w) })
	for _, want := range []string{"# COPD deal roundup", "- Link: " + base + "/read/" + copd.ID, "- Tags: copd, deals, pharma", "- Note: For the Q3 review", "Continue with: tailread read -offset "} {
		if !strings.Contains(first, want) {
			t.Fatalf("missing %q in\n%s", want, first)
		}
	}
	var chunk struct {
		Text       string `json:"text"`
		NextOffset int    `json:"next_offset"`
		TotalChars int    `json:"total_chars"`
		Tags       []string
	}
	var joined strings.Builder
	offset := 0
	for range 20 {
		data := run(t, func(w *bytes.Buffer) error {
			return read([]string{"-json", "-max-chars", "700", "-offset", itoa(offset), copd.ID}, w)
		})
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			t.Fatal(err)
		}
		if len([]rune(chunk.Text)) > 700 {
			t.Fatal("chunk too long")
		}
		joined.WriteString(chunk.Text)
		if chunk.NextOffset == 0 {
			break
		}
		offset = chunk.NextOffset
	}
	if joined.String() != strings.TrimSpace(long) || chunk.TotalChars != len([]rune(strings.TrimSpace(long))) {
		t.Fatal("chunks do not add up to the text")
	}
	outline := run(t, func(w *bytes.Buffer) error { return read([]string{"-outline", copd.ID}, w) })
	if !strings.Contains(outline, "       0  # COPD deal roundup") || !strings.Contains(outline, "## Second deal") {
		t.Fatal(outline)
	}
	if text := run(t, func(w *bytes.Buffer) error { return read([]string{deck.ID}, w) }); !strings.Contains(text, "- Link: "+base+"/v1/items/"+deck.ID+"/body") {
		t.Fatal(text)
	}
	if err := read([]string{"missing"}, new(bytes.Buffer)); err == nil || !strings.Contains(err.Error(), "item not found") {
		t.Fatal(err)
	}

	// Tags, favorites, archive and delete, with IDs from arguments or standard input.
	ids := copd.ID + "\n" + other.ID + "\n"
	if text := run(t, func(w *bytes.Buffer) error {
		return change("tag", []string{"Lung health", "-"}, strings.NewReader(ids), w)
	}); !strings.Contains(text, "#lung-health") {
		t.Fatal(text)
	}
	run(t, func(w *bytes.Buffer) error { return change("tag", []string{"-remove", "pharma", copd.ID}, nil, w) })
	run(t, func(w *bytes.Buffer) error { return change("favorite", []string{copd.ID}, nil, w) })
	counts := run(t, func(w *bytes.Buffer) error { return tags(nil, w) })
	if counts != "    2  deals\n    2  lung-health\n    1  copd\n" {
		t.Fatalf("%q", counts)
	}
	data = run(t, func(w *bytes.Buffer) error { return find([]string{"-json", "-favorite"}, false, w) })
	json.Unmarshal([]byte(data), &page)
	if page.Total != 1 || !page.Items[0].Favorite || !reflect.DeepEqual(page.Items[0].Tags, []string{"copd", "deals", "lung-health"}) {
		t.Fatal(data)
	}
	run(t, func(w *bytes.Buffer) error { return change("tag", []string{"-set", "", other.ID}, nil, w) })
	run(t, func(w *bytes.Buffer) error { return change("archive", []string{copd.ID, other.ID}, nil, w) })
	data = run(t, func(w *bytes.Buffer) error { return find([]string{"-json", "-status", "archived"}, false, w) })
	json.Unmarshal([]byte(data), &page)
	if page.Total != 2 || len(page.Items[0].Tags) != 0 {
		t.Fatal(data)
	}
	run(t, func(w *bytes.Buffer) error { return change("archive", []string{"-restore", copd.ID}, nil, w) })
	run(t, func(w *bytes.Buffer) error { return change("favorite", []string{"-remove", copd.ID}, nil, w) })
	var out bytes.Buffer
	err := change("delete", []string{"-json", other.ID, "no-such-id"}, nil, &out)
	if err == nil || !strings.Contains(err.Error(), "not found: no-such-id") || !strings.Contains(out.String(), `"status": "deleted"`) {
		t.Fatal(err, out.String())
	}
	if text := run(t, func(w *bytes.Buffer) error { return read([]string{other.ID}, w) }); !strings.Contains(text, "This item was deleted.") {
		t.Fatal(text)
	}
	for _, bad := range [][]string{{"tag", copd.ID}, {"tag", "-remove", "-set", "x", copd.ID}, {"favorite"}, {"tag", "bad tag?", copd.ID}} {
		if err := change(bad[0], bad[1:], nil, new(bytes.Buffer)); err == nil {
			t.Fatal("accepted", bad)
		}
	}
}

func itoa(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}
