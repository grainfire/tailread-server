package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const tailnet = ".example-tailnet.ts.net"

// isolate keeps tests away from the real settings and the real Tailscale command.
func isolate(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, "config"))
	t.Setenv("TAILREAD_URL", "")
	t.Setenv("PATH", filepath.Join(dir, "bin"))
	old := tailscaleCommands
	tailscaleCommands = []string{"tailscale"}
	t.Cleanup(func() { tailscaleCommands = old })
	return dir
}

func fakeTailscale(t *testing.T, script string) {
	t.Helper()
	path := filepath.Join(os.Getenv("PATH"), "tailscale")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+script+"\n"), 0700); err != nil {
		t.Fatal(err)
	}
}

func fakeStatus(t *testing.T, change func(map[string]any)) {
	t.Helper()
	node := func(name string, user int, online bool) map[string]any {
		return map[string]any{"DNSName": name + tailnet + ".", "UserID": user, "Online": online}
	}
	tagged := node("tagged", 1, true)
	tagged["Tags"] = []string{"tag:server"}
	state := map[string]any{
		"BackendState":   "Running",
		"CertDomains":    []string{"laptop" + tailnet},
		"CurrentTailnet": map[string]any{"MagicDNSSuffix": tailnet[1:], "MagicDNSEnabled": true},
		"Self":           node("laptop", 1, true),
		"Peer": map[string]any{
			"a": node("hub", 1, true), "b": node("other-hub", 1, true),
			"c": node("offline", 1, false), "d": node("stranger", 2, true), "e": tagged,
		},
	}
	if change != nil {
		change(state)
	}
	data, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	fakeTailscale(t, "[ \"$*\" = 'status --json' ] || exit 1\nwhile read -r line; do echo \"$line\"; done <<'JSON'\n"+string(data)+"\nJSON")
}

// fakeNetwork serves each named device over TLS and fails the test if setup contacts any other host.
func fakeNetwork(t *testing.T, devices map[string]http.HandlerFunc) {
	t.Helper()
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		devices[strings.TrimSuffix(r.Host, tailnet)](w, r)
	}))
	transport := server.Client().Transport.(*http.Transport).Clone()
	transport.TLSClientConfig.ServerName = "example.com"
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		host, _, _ := net.SplitHostPort(address)
		name := strings.TrimSuffix(host, tailnet)
		if devices[name] == nil {
			switch name {
			case "offline", "stranger", "tagged":
				t.Errorf("contacted %s", name)
			}
			return nil, io.ErrUnexpectedEOF
		}
		return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
	}
	old := client.Transport
	client.Transport = transport
	t.Cleanup(func() { client.Transport = old; server.Close() })
}

func fakeHub(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/v1/hub" {
		http.NotFound(w, r)
		return
	}
	io.WriteString(w, `{"service":"tailread"}`)
}

func otherService(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, `{"status":"ok"}`) }

func TestDiscovery(t *testing.T) {
	hub, other := "https://hub"+tailnet, "https://other-hub"+tailnet
	one := map[string]http.HandlerFunc{"hub": fakeHub, "other-hub": otherService}
	two := map[string]http.HandlerFunc{"hub": fakeHub, "other-hub": fakeHub}
	for _, tc := range []struct {
		name, args, input string
		devices           map[string]http.HandlerFunc
		saved, message    string
	}{
		{"confirm", "", "\n", one, hub, ""},
		{"decline", "", "n\n", one, "", "cancelled"},
		{"no terminal", "", "", one, "", "tailread setup " + hub},
		{"accept", "-yes", "", one, hub, ""},
		{"choose", "", "2\n", two, other, ""},
		{"bad choice", "", "3\n", two, "", "no hub selected"},
		{"several", "-yes", "", two, "", "tailread setup " + other},
		{"none", "-yes", "", map[string]http.HandlerFunc{"hub": otherService}, "", "no Tailread hub found"},
		{"denied", "-yes", "", map[string]http.HandlerFunc{"hub": func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(403)
			io.WriteString(w, `{"service":"tailread"}`)
		}}, "", "no Tailread hub found"},
		{"redirect", "-yes", "", map[string]http.HandlerFunc{"hub": func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "https://stranger"+tailnet+"/v1/hub", 302)
		}}, "", "no Tailread hub found"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			isolate(t)
			fakeStatus(t, nil)
			fakeNetwork(t, tc.devices)
			var out bytes.Buffer
			err := setup(strings.Fields(tc.args), strings.NewReader(tc.input), &out)
			if tc.message == "" && err != nil || tc.message != "" && (err == nil || !strings.Contains(err.Error(), tc.message)) {
				t.Fatalf("err %v, output %s", err, out.String())
			}
			base, _, err := resolveHub()
			if base != tc.saved || (tc.saved == "") != (err != nil) {
				t.Fatalf("saved %q, err %v", base, err)
			}
		})
	}
}

func TestTailscaleProblems(t *testing.T) {
	for _, tc := range []struct {
		name, message string
		change        func(map[string]any)
	}{
		{"signed out", "signed out", func(s map[string]any) { s["BackendState"] = "NeedsLogin"; s["Self"] = nil }},
		{"stopped", "disconnected", func(s map[string]any) { s["BackendState"] = "Stopped" }},
		{"starting", "not ready", func(s map[string]any) { s["BackendState"] = "Starting" }},
		{"MagicDNS", "MagicDNS is off", func(s map[string]any) { s["CurrentTailnet"].(map[string]any)["MagicDNSEnabled"] = false }},
		{"HTTPS", "HTTPS certificates are off", func(s map[string]any) { s["CertDomains"] = nil }},
		{"tagged", "this device is tagged", func(s map[string]any) { s["Self"].(map[string]any)["Tags"] = []string{"tag:a"} }},
		{"no device", "did not report this device", func(s map[string]any) { s["Self"] = nil }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			isolate(t)
			fakeStatus(t, tc.change)
			fakeNetwork(t, map[string]http.HandlerFunc{})
			if err := setup([]string{"-yes"}, strings.NewReader(""), io.Discard); err == nil || !strings.Contains(err.Error(), tc.message) {
				t.Fatal(err)
			}
		})
	}
	for script, message := range map[string]string{"": "not found", "exit 1": "Start Tailscale", "echo nonsense": "could not read"} {
		isolate(t)
		if script != "" {
			fakeTailscale(t, script)
		}
		if err := setup(nil, strings.NewReader(""), io.Discard); err == nil || !strings.Contains(err.Error(), message) {
			t.Fatalf("%q: %v", script, err)
		}
	}
}

func TestExplicitHub(t *testing.T) {
	isolate(t)
	fakeNetwork(t, map[string]http.HandlerFunc{"hub": fakeHub, "other": otherService, "denied": func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(403) }})
	run := func(args ...string) (string, error) {
		var out bytes.Buffer
		err := setup(args, strings.NewReader(""), &out)
		return out.String(), err
	}
	if _, err := run("-show"); err == nil || !strings.Contains(err.Error(), "tailread setup") {
		t.Fatal(err)
	}
	if err := Add([]string{"https://example.org"}); err == nil || !strings.Contains(err.Error(), "tailread setup") {
		t.Fatal(err)
	}
	// Discovery needs Tailscale. An explicit address does not.
	if _, err := run("HUB" + tailnet + "/library"); err != nil {
		t.Fatal(err)
	}
	hub := "https://hub" + tailnet
	path, err := configPath()
	if err != nil {
		t.Fatal(err)
	}
	if out, err := run("-show"); err != nil || out != hub+" (from "+path+")\n" {
		t.Fatal(out, err)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0600 {
		t.Fatal(info, err)
	}
	for address, message := range map[string]string{
		"other" + tailnet: "did not identify itself", "denied" + tailnet: "access denied", "missing" + tailnet: "could not reach",
		"http://hub" + tailnet: "must use https", "https://user@hub" + tailnet: "expected a hub address", "https://": "expected a hub address",
	} {
		if _, err := run(address); err == nil || !strings.Contains(err.Error(), message) {
			t.Errorf("%s: %v", address, err)
		}
	}
	if base, _, err := resolveHub(); base != hub || err != nil {
		t.Fatal("a failed setup changed the saved hub", base, err)
	}
	t.Setenv("TAILREAD_URL", "http://127.0.0.1:8787/")
	if base, source, err := resolveHub(); base != "http://127.0.0.1:8787" || source != "TAILREAD_URL" || err != nil {
		t.Fatal(base, source, err)
	}
	if out, err := run(hub); err != nil || !strings.Contains(out, "still takes priority") {
		t.Fatal(out, err)
	}
	t.Setenv("TAILREAD_URL", "")
	if err := os.WriteFile(path, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := resolveHub(); err == nil || !strings.Contains(err.Error(), "invalid settings") {
		t.Fatal(err)
	}
}
