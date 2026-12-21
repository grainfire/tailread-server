package hub

import (
	"errors"
	"io"
	"net/http"
	"net/netip"
	"strings"
	"testing"
)

func TestFetchRejectsPrivateDestinations(t *testing.T) {
	for _, raw := range []string{"file:///etc/hosts", "https://user:password@example.com", "http://localhost", "http://127.0.0.1", "http://[::ffff:127.0.0.1]", "http://[64:ff9b::a00:1]", "http://100.100.100.100", "http://169.254.169.254", "https://[fd7a:115c:a1e0::1]"} {
		if _, _, err := (figures{}).fetch(t.Context(), raw); !errors.Is(err, errDestination) {
			t.Errorf("%s returned %v", raw, err)
		}
	}
	for _, ip := range []string{"1.1.1.1", "2606:4700:4700::1111"} {
		if !publicIP(netip.MustParseAddr(ip)) {
			t.Errorf("%s should be public", ip)
		}
	}
	redir, _ := http.NewRequest("GET", "http://192.168.1.1/", nil)
	if !errors.Is(fetchClient.CheckRedirect(redir, nil), errDestination) {
		t.Error("accepted a private redirect")
	}
}

func TestCapture(t *testing.T) {
	paragraph := strings.Repeat("A long article about the joys of offline reading, with some supporting details. ", 6)
	page := "<title>Reading offline</title><article><p>" + paragraph + "</p><p>" + paragraph + "</p></article>"
	for _, tc := range []struct {
		name                   string
		status                 int
		media, raw, kind, body string
	}{
		{"article", 200, "text/html", page, "article", strings.TrimSpace(paragraph + "\n\n" + paragraph)},
		{"pdf", 200, "application/octet-stream", "%PDF-1.5\n", "pdf", "%PDF-1.5\n"},
		{"plain", 200, "text/markdown; charset=utf-8", "# hello", "article", "# hello"},
		{"forbidden", 403, "text/html", page, "link", ""},
		{"paywall", 200, "text/html", strings.Replace(page, "A long article", "Subscribe to continue reading", 1), "link", ""},
		{"unsupported", 200, "image/png", "PNG", "link", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req, _ := http.NewRequest("GET", "https://example.com/", nil)
			res := &http.Response{StatusCode: tc.status, Request: req, Header: http.Header{"Content-Type": {tc.media}}, Body: io.NopCloser(strings.NewReader(tc.raw))}
			item, data, err := (figures{}).parse(Item{Kind: "link", SourceURL: req.URL.String()}, res)
			if err != nil || item.Kind != tc.kind || item.SourceURL != req.URL.String() || string(data) != tc.body {
				t.Fatalf("%+v %q %v", item, data, err)
			}
		})
	}
}

func TestRejectsOversizedResponse(t *testing.T) {
	_, _, err := (figures{}).parse(Item{}, &http.Response{StatusCode: http.StatusOK, ContentLength: MaxBody + 1})
	if err == nil {
		t.Fatal("oversized response accepted")
	}
}

func TestScientificCapture(t *testing.T) {
	raw := `<article><h2>Methods</h2><h3>Assay</h3><p>Compare CO<sub>2</sub> at 10<sup>3</sup> with <code>n_total</code> in the assay and read the original study.<sup><a href="/paper#ref">[1]</a></sup> <a href="javascript:alert(1)">ignore</a></p><p>These findings include the full analysis and all participants in the study.</p></article>`
	req, _ := http.NewRequest("GET", "https://example.org/start", nil)
	res := &http.Response{StatusCode: 200, Request: req, Header: http.Header{"Content-Type": {"text/html"}}, Body: io.NopCloser(strings.NewReader(raw))}
	_, data, err := (figures{}).parse(Item{}, res)
	if err != nil {
		t.Fatal(err)
	}
	body, _, err := renderText(data, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, part := range []string{">Methods</h2>", ">Assay</h3>", "CO<sub>2</sub>", "10<sup>3</sup>", "<code>n_total</code>", `href="https://example.org/paper#ref">[1]</a>`} {
		if !strings.Contains(string(body), part) {
			t.Errorf("missing %q in %s", part, body)
		}
	}
	if strings.Contains(string(body), "javascript:") {
		t.Fatal(body)
	}
	unsafe, _, err := renderText([]byte("Text <sup onclick='alert(1)'>X</sup> and <script>alert(1)</script>"), false)
	if err != nil || strings.Contains(string(unsafe), "onclick") || strings.Contains(string(unsafe), "<script") {
		t.Fatal(unsafe, err)
	}
}
