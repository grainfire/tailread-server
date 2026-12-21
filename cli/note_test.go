package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNotes(t *testing.T) {
	testHub(t)
	memo := saved(t, "# Clement terms\n\nThe royalty is tiered.", "-m", "For the Clement deal memo", "-")
	if memo.Note != "For the Clement deal memo" {
		t.Fatalf("%+v", memo)
	}
	pdfPath := filepath.Join(t.TempDir(), "deck.pdf")
	if err := os.WriteFile(pdfPath, []byte("%PDF-1.4\n%%EOF\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if pdf := saved(t, "", "-note", "Slide 4 has the comps", pdfPath); pdf.Kind != "pdf" || pdf.Note != "Slide 4 has the comps" {
		t.Fatalf("%+v", pdf)
	}
	plain := saved(t, "# Unrelated\n\nNothing here.", "-note", "  ", "-")
	if plain.Note != "" {
		t.Fatalf("%+v", plain)
	}
	if err := add([]string{"-note", strings.Repeat("n", 2001), "-"}, strings.NewReader("x"), new(bytes.Buffer)); err == nil || !strings.Contains(err.Error(), "limit is 2000") {
		t.Fatal(err)
	}

	// Notes show in list and search output, and searching the note finds the item.
	if out := run(t, func(b *bytes.Buffer) error { return find(nil, false, b) }); !strings.Contains(out, "note: For the Clement deal memo") {
		t.Fatal(out)
	}
	var page struct {
		Items []item `json:"items"`
	}
	out := run(t, func(b *bytes.Buffer) error { return find([]string{"-json", "clement", "memo"}, true, b) })
	if json.Unmarshal([]byte(out), &page) != nil || len(page.Items) != 1 || page.Items[0].Note != "For the Clement deal memo" {
		t.Fatal(out)
	}

	// Set, replace from standard input, and clear.
	out = run(t, func(b *bytes.Buffer) error { return setNote([]string{memo.ID, "Board", "meeting", "prep"}, nil, b) })
	if !strings.Contains(out, "note: Board meeting prep") {
		t.Fatal(out)
	}
	out = run(t, func(b *bytes.Buffer) error {
		return setNote([]string{"-json", memo.ID, "-"}, strings.NewReader("Line one\nLine two\n"), b)
	})
	var got item
	if json.Unmarshal([]byte(out), &got) != nil || got.Note != "Line one\nLine two" || !strings.HasSuffix(got.Link, "/read/"+memo.ID) {
		t.Fatal(out)
	}
	out = run(t, func(b *bytes.Buffer) error { return read([]string{memo.ID}, b) })
	if !strings.Contains(out, "- Note: Line one\n  Line two\n") {
		t.Fatal(out)
	}
	out = run(t, func(b *bytes.Buffer) error { return read([]string{"-json", memo.ID}, b) })
	if !strings.Contains(out, `"note": "Line one\nLine two"`) {
		t.Fatal(out)
	}
	if out := run(t, func(b *bytes.Buffer) error { return find([]string{"board"}, true, b) }); !strings.Contains(out, "No items match") {
		t.Fatal("search still matches the replaced note:", out)
	}
	out = run(t, func(b *bytes.Buffer) error { return setNote([]string{"-clear", memo.ID}, nil, b) })
	if !strings.Contains(out, "note cleared") {
		t.Fatal(out)
	}

	for _, args := range [][]string{{memo.ID}, {}, {memo.ID, " "}, {"-clear", memo.ID, "text"}, {memo.ID, "-clear"}, {memo.ID, strings.Repeat("n", 2001)}} {
		if err := setNote(args, strings.NewReader(""), new(bytes.Buffer)); err == nil {
			t.Errorf("setNote(%q) should fail", args)
		}
	}
	if err := setNote([]string{"missing-id", "x"}, nil, new(bytes.Buffer)); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatal(err)
	}
	if err := change("delete", []string{plain.ID}, nil, new(bytes.Buffer)); err != nil {
		t.Fatal(err)
	}
	if err := setNote([]string{plain.ID, "late"}, nil, new(bytes.Buffer)); err == nil || !strings.Contains(err.Error(), "deleted") {
		t.Fatal(err)
	}
}
