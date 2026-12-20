package cli

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAdd(t *testing.T) {
	dir := t.TempDir()
	pdf := filepath.Join(dir, "report.pdf")
	md := filepath.Join(dir, "notes.md")
	for path, data := range map[string]string{pdf: "%PDF-1.7\n\xFF", md: "# Notes\n"} {
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct{ input, field, value string }{
		{"https://example.org/?a=1&b=2", "url", "https://example.org/?a=1&b=2"},
		{md, "text", "# Notes\n"},
		{"-", "text", "piped text"},
		{pdf, "file", "%PDF-1.7\n\xFF"},
	} {
		t.Run(tc.field, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "POST" || r.URL.Path != "/v1/items" || r.Header.Get("Idempotency-Key") != "abc" {
					t.Errorf("unexpected request %s %s %v", r.Method, r.URL, r.Header)
				}
				fields := map[string]string{}
				if tc.field == "file" {
					file, _, err := r.FormFile("file")
					if err != nil {
						t.Error(err)
						return
					}
					defer file.Close()
					data, err := io.ReadAll(file)
					if err != nil {
						t.Error(err)
					}
					fields["file"] = string(data)
					for k := range r.PostForm {
						fields[k] = r.PostForm.Get(k)
					}
				} else if err := json.NewDecoder(r.Body).Decode(&fields); err != nil {
					t.Error(err)
				}
				if fields[tc.field] != tc.value || fields["title"] != "Title" || fields["source_agent"] != "agent" || fields["note"] != "why" {
					t.Errorf("unexpected fields %#v", fields)
				}
				w.WriteHeader(http.StatusCreated)
				io.WriteString(w, `{"id":"item"}`)
			}))
			defer server.Close()
			t.Setenv("TAILREAD_URL", server.URL+"/")
			var out bytes.Buffer
			err := add([]string{"-title", "Title", "-agent", "agent", "-note", "why", "-key", "abc", tc.input}, strings.NewReader("piped text"), &out)
			if err != nil || out.String() != "{\"id\":\"item\"}\n" {
				t.Fatalf("output %q, err %v", out.String(), err)
			}
		})
	}
}

func TestHubError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnprocessableEntity)
		io.WriteString(w, `{"error":"invalid URL"}`)
	}))
	defer server.Close()
	t.Setenv("TAILREAD_URL", server.URL)
	err := Add([]string{"http://localhost/"})
	if err == nil || !strings.Contains(err.Error(), "invalid URL") {
		t.Fatalf("got %v", err)
	}
}
