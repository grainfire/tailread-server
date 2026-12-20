package hub

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const pageURL = "https://news.example.com/story"

func post(t *testing.T, h http.Handler, fields map[string]string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	body, err := json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("POST", "http://localhost/v1/items", strings.NewReader(string(body)))
	r.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		r.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func testStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

// noNetwork fails the test if the hub tries to send any request.
func noNetwork(t *testing.T) {
	old := fetchClient.Transport
	fetchClient.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
		t.Errorf("unexpected request to %s", r.URL)
		return nil, errDestination
	})
	t.Cleanup(func() { fetchClient.Transport = old })
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func article(extra string) string {
	p := "<p>" + strings.Repeat("A subscriber reads the whole story, with naïve café details. ", 6) + "</p>"
	return "<html><head><meta charset=gbk><title>Full story</title></head><body><article>" + p + extra + p + "</article></body></html>"
}

func saved(t *testing.T, s *Store, w *httptest.ResponseRecorder) (Item, string) {
	t.Helper()
	if w.Code != 200 {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
	var item Item
	if err := json.Unmarshal(w.Body.Bytes(), &item); err != nil {
		t.Fatal(err)
	}
	if item.Kind == "link" {
		return item, ""
	}
	f, err := s.Body(item)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	data, err := io.ReadAll(f)
	if err != nil {
		t.Fatal(err)
	}
	return item, string(data)
}

func TestSubmitPage(t *testing.T) {
	noNetwork(t)
	s := testStore(t)
	h := Handler(s, "")

	item, body := saved(t, s, post(t, h, map[string]string{"url": pageURL, "html": article(""), "note": "Why it matters"}, nil))
	if item.Kind != "article" || item.Title != "Full story" || item.SourceURL != pageURL || item.Note != "Why it matters" {
		t.Fatalf("%+v", item)
	}
	if strings.Count(body, "naïve café") != 12 {
		t.Fatal("article text lost or misdecoded:", body)
	}
	item, _ = saved(t, s, post(t, h, map[string]string{"url": pageURL, "html": article(""), "title": "Chosen"}, nil))
	if item.Title != "Chosen" || item.Note != "" {
		t.Fatalf("%+v", item)
	}
	item, body = saved(t, s, post(t, h, map[string]string{"text": "# Plain text\n\nStill works."}, nil))
	if item.Kind != "article" || item.SourceURL != "" || body != "# Plain text\n\nStill works." {
		t.Fatalf("%+v %q", item, body)
	}
	accent := "<meta charset=gbk><title>Accent</title><article><p>" + strings.Repeat("Mostly plain words in a long enough paragraph. ", 8) + "One café, it’s there.</p></article>"
	if _, body = saved(t, s, post(t, h, map[string]string{"url": pageURL, "html": accent}, nil)); !strings.Contains(body, "One café, it’s there.") {
		t.Fatal("misdecoded:", body)
	}
	wall := "<title>Story</title><article><p>" + strings.Repeat("Teaser text for the story. ", 8) + "Subscribe to continue reading.</p></article>"
	for _, page := range []string{wall, "<p>Short</p>"} {
		if item, _ = saved(t, s, post(t, h, map[string]string{"url": pageURL, "html": page}, nil)); item.Kind != "link" || item.SourceURL != pageURL {
			t.Fatalf("%+v", item)
		}
	}
}

func TestSubmitURLOnlyStillFetches(t *testing.T) {
	old := fetchClient.Transport
	t.Cleanup(func() { fetchClient.Transport = old })
	fetchClient.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Request: r, Header: http.Header{"Content-Type": {"text/html; charset=utf-8"}}, Body: io.NopCloser(strings.NewReader(article("")))}, nil
	})
	s := testStore(t)
	item, body := saved(t, s, post(t, Handler(s, ""), map[string]string{"url": pageURL}, nil))
	if item.Kind != "article" || item.Title != "Full story" || !strings.Contains(body, "whole story") {
		t.Fatalf("%+v %q", item, body)
	}
}

func TestSubmitRejects(t *testing.T) {
	noNetwork(t)
	s := testStore(t)
	h := Handler(s, "")
	for _, tc := range []struct {
		name   string
		fields map[string]string
		status int
	}{
		{"html without url", map[string]string{"html": article("")}, 400},
		{"html with text", map[string]string{"html": article(""), "url": pageURL, "text": "x"}, 400},
		{"url with text", map[string]string{"url": pageURL, "text": "x"}, 400},
		{"unknown field", map[string]string{"url": pageURL, "markup": "x"}, 400},
		{"large html", map[string]string{"url": pageURL, "html": strings.Repeat("a", maxHTML+1)}, 413},
		{"large request", map[string]string{"url": pageURL, "html": strings.Repeat("a", MaxBody+(1<<20))}, 413},
		{"long note", map[string]string{"url": pageURL, "html": article(""), "note": strings.Repeat("n", 8193)}, 400},
		{"script url", map[string]string{"url": "javascript:alert(1)", "html": article("")}, 422},
		{"file url", map[string]string{"url": "file:///etc/hosts", "html": article("")}, 422},
		{"private url", map[string]string{"url": "http://192.168.1.1/", "html": article("")}, 422},
		{"credentials", map[string]string{"url": "https://a:b@example.com/", "html": article("")}, 422},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if w := post(t, h, tc.fields, nil); w.Code != tc.status {
				t.Fatalf("got %d: %s", w.Code, w.Body)
			}
		})
	}
	if items, err := s.List(); err != nil || len(items) != 0 {
		t.Fatal(items, err)
	}
}

func TestSubmittedHTMLIsUntrusted(t *testing.T) {
	var requested []string
	old := fetchClient.Transport
	t.Cleanup(func() { fetchClient.Transport = old })
	fetchClient.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
		requested = append(requested, r.URL.String())
		data := "\x89PNG\r\n\x1a\n"
		if strings.HasSuffix(r.URL.Path, ".svg") {
			data = "<svg onload='alert(1)'/>"
		}
		return &http.Response{StatusCode: 200, Request: r, Header: http.Header{"Content-Type": {"image/png"}}, Body: io.NopCloser(strings.NewReader(data))}, nil
	})
	s := testStore(t)
	h := Handler(s, "")
	hostile := `<script>alert("script")</script><p onclick="alert(1)">Read <a href="javascript:alert(2)">this</a> &lt;script&gt;alert("escaped")&lt;/script&gt;.</p>
		<iframe src="https://example.com/frame"></iframe>
		<img src="/ok.png" onerror="alert(3)" alt="fine"><img src="/bad.svg" alt="vector">
		<img src="http://127.0.0.1:8787/a.png"><img src="http://169.254.169.254/b.png"><img src="file:///etc/hosts">`
	item, _ := saved(t, s, post(t, h, map[string]string{"url": pageURL, "html": article(hostile)}, nil))
	if item.Kind != "article" {
		t.Fatalf("%+v", item)
	}
	if got := strings.Join(requested, " "); got != "https://news.example.com/ok.png https://news.example.com/bad.svg" {
		t.Fatal("figure requests:", got)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "http://localhost/read/"+item.ID, nil))
	page := w.Body.String()
	if w.Code != 200 || strings.Count(page, "/figures/") != 1 {
		t.Fatal(w.Code, page)
	}
	for _, bad := range []string{"<script>alert", "onclick", "onerror", "javascript:", "<iframe"} {
		if strings.Contains(page, bad) {
			t.Errorf("reader contains %q", bad)
		}
	}
}

// The real dialer must refuse a public name that resolves to a private address.
func TestSubmittedFigureDialIsGuarded(t *testing.T) {
	hit := false
	private := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hit = true
		io.WriteString(w, "\x89PNG\r\n\x1a\n")
	}))
	defer private.Close()
	local := strings.Replace(private.URL, "127.0.0.1", "localhost", 1)
	s := testStore(t)
	_, body := saved(t, s, post(t, Handler(s, ""), map[string]string{"url": pageURL, "html": article(`<img src="` + local + `/a.png">`)}, nil))
	if hit || strings.Contains(body, "/figures/") {
		t.Fatal("hub reached a private address for a figure")
	}
}

// Chrome sends Sec-Fetch-Site: none when the user has granted the extension access to the hub.
// CrossOriginProtection allows that already, so no origin is exempt. Web pages cannot forge the header.
func TestCrossOriginSubmit(t *testing.T) {
	noNetwork(t)
	s := testStore(t)
	const owner = "owner@example.com"
	const extension = "chrome-extension://abcdefghijklmnopabcdefghijklmnop"
	h := Handler(s, owner)
	for _, tc := range []struct {
		name, origin, site, login string
		status                    int
	}{
		{"extension with access", extension, "none", owner, 200},
		{"extension without access", extension, "cross-site", owner, 403},
		{"extension origin alone", extension, "", owner, 403},
		{"other website", "https://evil.example", "cross-site", owner, 403},
		{"sibling host", "https://evil.example", "same-site", owner, 403},
		{"opaque origin", "null", "cross-site", owner, 403},
		{"old browser", "https://evil.example", "", owner, 403},
		{"missing identity", extension, "none", "", 403},
		{"wrong identity", extension, "none", "someone@example.com", 403},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before, err := s.List()
			if err != nil {
				t.Fatal(err)
			}
			headers := map[string]string{"Origin": tc.origin}
			if tc.site != "" {
				headers["Sec-Fetch-Site"] = tc.site
			}
			if tc.login != "" {
				headers["Tailscale-User-Login"] = tc.login
			}
			w := post(t, h, map[string]string{"url": pageURL, "html": article("")}, headers)
			after, err := s.List()
			if err != nil {
				t.Fatal(err)
			}
			if w.Code != tc.status || (len(after) > len(before)) != (tc.status == 200) {
				t.Fatalf("got %d, %d new items: %s", w.Code, len(after)-len(before), w.Body)
			}
		})
	}
}
