package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

type config struct {
	Hub string `json:"hub"`
}

func configPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "tailread", "client.json"), nil
}

// resolveHub returns the hub's base URL and where that setting came from.
func resolveHub() (base, source string, err error) {
	if base = strings.TrimRight(os.Getenv("TAILREAD_URL"), "/"); base != "" {
		return base, "TAILREAD_URL", nil
	}
	path, err := configPath()
	if err != nil {
		return "", "", err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", "", errors.New("no Tailread hub configured. Run: tailread setup")
	}
	if err != nil {
		return "", "", err
	}
	var saved config
	if err = json.Unmarshal(data, &saved); err == nil {
		base, err = hubOrigin(saved.Hub)
	}
	if err != nil {
		return "", "", fmt.Errorf("invalid settings in %s (%w). Run: tailread setup", path, err)
	}
	return base, path, nil
}

func saveHub(base string) (string, error) {
	path, err := configPath()
	if err != nil {
		return "", err
	}
	data, err := json.MarshalIndent(config{Hub: base}, "", "  ")
	if err != nil {
		return "", err
	}
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return "", err
	}
	temp, err := os.CreateTemp(filepath.Dir(path), "client-*.tmp")
	if err != nil {
		return "", err
	}
	defer os.Remove(temp.Name())
	_, err = temp.Write(append(data, '\n'))
	if err = errors.Join(err, temp.Close()); err != nil {
		return "", err
	}
	return path, os.Rename(temp.Name(), path)
}

// hubOrigin accepts a bare host name or any URL on the hub, such as its library page.
func hubOrigin(raw string) (string, error) {
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil {
		return "", errors.New("expected a hub address such as https://your-hub.your-tailnet.ts.net")
	}
	if u.Scheme != "https" && !(u.Scheme == "http" && loopback(u.Hostname())) {
		return "", errors.New("the hub address must use https, or http on this computer")
	}
	return u.Scheme + "://" + strings.ToLower(u.Host), nil
}

func loopback(host string) bool {
	ip, err := netip.ParseAddr(host)
	return host == "localhost" || err == nil && ip.IsLoopback()
}
