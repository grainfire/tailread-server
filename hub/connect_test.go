package hub

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestConnect(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, tc := range []struct {
		login, sent, base string
		status            int
	}{
		{"", "", "http://localhost:8787", 200},
		{"", "", "http://hub.example-tailnet.ts.net", 403},
		{"owner@example.org", "owner@example.org", "https://hub.example-tailnet.ts.net", 200},
		{"owner@example.org", "other@example.org", "https://hub.example-tailnet.ts.net", 403},
		{"owner@example.org", "", "https://hub.example-tailnet.ts.net", 403},
	} {
		for path, want := range map[string]string{"/v1/hub": `{"service":"tailread"}`, "/connect": "tailread setup " + tc.base + "<"} {
			r := httptest.NewRequest("GET", tc.base+path, nil)
			if tc.sent != "" {
				r.Header.Set("Tailscale-User-Login", tc.sent)
			}
			w := httptest.NewRecorder()
			Handler(s, tc.login).ServeHTTP(w, r)
			if w.Code != tc.status || (tc.status == 200) != strings.Contains(w.Body.String(), want) {
				t.Errorf("%+v %s: %d %s", tc, path, w.Code, w.Body.String())
			}
		}
	}
}
