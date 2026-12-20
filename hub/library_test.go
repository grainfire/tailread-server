package hub

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestReader(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	h := Handler(s, "")
	request := func(method, path string, status int) string {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(method, "http://localhost"+path, nil))
		if w.Code != status {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	for _, tc := range []struct{ raw, html string }{
		{"## Hello\n\n**World**\n\n<script>attack()</script>", "<strong>World</strong>"},
		{"<html><body><h2>Hello</h2><p>World</p><script>attack()</script></body></html>", "<h2>Hello</h2>"},
		{"Introduction\n\n\nThis is a test.\n\n\nvar a [4]int\na[0] = 1", "<pre><code>var a [4]int"},
	} {
		i, err := s.Put(Item{Title: "Test <x>", Kind: "article", SourceURL: "https://example.org"}, []byte(tc.raw))
		if err != nil {
			t.Fatal(err)
		}
		path := "/read/" + i.ID
		if !strings.Contains(request("GET", "/library", 200), path) {
			t.Fatal("missing reader link")
		}
		body := request("GET", path, 200)
		if !strings.Contains(body, tc.html) || strings.Contains(body, "attack()") || strings.Contains(body, "<x>") {
			t.Fatal(body)
		}
		if request("GET", "/v1/items/"+i.ID+"/body", 200) != tc.raw {
			t.Fatal("sync body changed")
		}
		request("POST", "/library/"+i.ID+"/archive", 303)
		if !strings.Contains(request("GET", "/library?view=archived", 200), path) {
			t.Fatal("archive failed")
		}
		request("POST", "/library/"+i.ID+"/restore", 303)
		if !strings.Contains(request("GET", "/library", 200), path) {
			t.Fatal("restore failed")
		}
		request("DELETE", "/v1/items/"+i.ID, 200)
		request("GET", path, 404)
	}
}

func TestSiteIcons(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	item, err := s.Put(Item{Title: "Icon test", Kind: "article"}, []byte("Hello"))
	if err != nil {
		t.Fatal(err)
	}
	h := Handler(s, "owner")
	get := func(path, login string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", path, nil)
		r.Header.Set("Tailscale-User-Login", login)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	library, reader := get("/library", "owner"), get("/read/"+item.ID, "owner")
	for _, path := range []string{"/favicon.ico", "/favicon.svg", "/apple-touch-icon.png"} {
		for _, page := range []*httptest.ResponseRecorder{library, reader} {
			if !strings.Contains(page.Body.String(), "href=\""+path+"\"") {
				t.Errorf("missing icon link %s", path)
			}
		}
		w := get(path, "owner")
		if w.Code != 200 || w.Body.Len() == 0 || !strings.HasPrefix(w.Header().Get("Content-Type"), "image/") {
			t.Errorf("%s: %d %s", path, w.Code, w.Header().Get("Content-Type"))
		}
		if get(path, "").Code != 403 {
			t.Errorf("unprotected icon %s", path)
		}
	}
}
