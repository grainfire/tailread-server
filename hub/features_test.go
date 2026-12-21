package hub

import (
	"golang.org/x/net/html"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSearchAndPosition(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	i, err := s.Put(Item{Kind: "article", Title: "Study"}, []byte("Hidden cellular result <script>alert(1)</script>"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.db.Exec("DROP TABLE library_fts; PRAGMA user_version=0"); err != nil {
		t.Fatal(err)
	}
	s.Close()
	s, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	h := Handler(s, "")
	request := func(method, path, data string, status int) string {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(method, "http://localhost"+path, strings.NewReader(data)))
		if w.Code != status {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	path := "/read/" + i.ID
	search := "/library?q=cellul+result"
	body := request("GET", search, "", 200)
	if !strings.Contains(body, "<mark>cellular</mark>") || strings.Contains(body, "<script>alert") {
		t.Fatal(body)
	}
	request("POST", path+"/position", "10001", 400)
	request("POST", path+"/position", "4200", 204)
	if !strings.Contains(request("GET", path, "", 200), `data-position="4200"`) {
		t.Fatal("missing position")
	}
	request("POST", "/library/"+i.ID+"/archive", "", 303)
	if strings.Contains(request("GET", search, "", 200), path) || !strings.Contains(request("GET", search+"&view=archived", "", 200), path) {
		t.Fatal("search scope")
	}
	request("DELETE", "/v1/items/"+i.ID, "", 200)
	if strings.Contains(request("GET", search+"&view=archived", "", 200), path) {
		t.Fatal("deleted result")
	}
}

func TestScientificTable(t *testing.T) {
	n, err := html.Parse(strings.NewReader(`<table><caption>Efficacy</caption><tr><th>Dose</th><th>Response</th></tr><tr><td>2 mg</td><td>45%</td></tr></table>`))
	if err != nil {
		t.Fatal(err)
	}
	body, _, err := renderText([]byte(articleText(n)), true)
	if err != nil || !strings.Contains(string(body), "<td>45%</td>") || !strings.Contains(string(body), "Efficacy") {
		t.Fatal(body, err)
	}
}

func TestPassage(t *testing.T) {
	got := passage("## Introduction\n\n\nFirst sentence. The \x01key\x02 finding. More text.")
	if got != "The \x01key\x02 finding." {
		t.Fatal(got)
	}
}
