package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"strings"
	"time"
)

type tailscaleNode struct {
	DNSName string
	UserID  int64
	Online  bool
	Tags    []string
}

type tailscaleStatus struct {
	BackendState   string
	CertDomains    []string
	CurrentTailnet *struct {
		MagicDNSSuffix  string
		MagicDNSEnabled bool
	}
	Self *tailscaleNode
	Peer map[string]*tailscaleNode
}

// The macOS app does not always put its command on PATH.
var tailscaleCommands = []string{"tailscale", "/Applications/Tailscale.app/Contents/MacOS/Tailscale"}

func readTailscale() (*tailscaleStatus, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for _, name := range tailscaleCommands {
		path, err := exec.LookPath(name)
		if err != nil {
			continue
		}
		raw, err := exec.CommandContext(ctx, path, "status", "--json").Output()
		if err != nil {
			return nil, errors.New("could not read the Tailscale status. Start Tailscale, then try again")
		}
		var state tailscaleStatus
		if err = json.Unmarshal(raw, &state); err != nil {
			return nil, fmt.Errorf("could not read the Tailscale status: %w", err)
		}
		return &state, nil
	}
	return nil, errors.New("the tailscale command was not found. Install Tailscale and sign in, then try again")
}

// candidates lists HTTPS origins of online devices owned by the signed-in user.
func (s *tailscaleStatus) candidates() ([]string, error) {
	switch s.BackendState {
	case "Running":
	case "NeedsLogin":
		return nil, errors.New("Tailscale is signed out. Run: tailscale up")
	case "Stopped":
		return nil, errors.New("Tailscale is disconnected. Run: tailscale up")
	default:
		return nil, fmt.Errorf("Tailscale is not ready (state %q). Connect it, then try again", s.BackendState)
	}
	if s.Self == nil || s.CurrentTailnet == nil {
		return nil, errors.New("Tailscale did not report this device. Update Tailscale, then try again")
	}
	if len(s.Self.Tags) > 0 {
		return nil, errors.New("this device is tagged, so it has no user identity for the hub to check. Use a device signed in as the hub owner")
	}
	if !s.CurrentTailnet.MagicDNSEnabled {
		return nil, errors.New("MagicDNS is off for this tailnet. Turn it on at https://login.tailscale.com/admin/dns")
	}
	if len(s.CertDomains) == 0 {
		return nil, errors.New("HTTPS certificates are off for this tailnet. Turn them on at https://login.tailscale.com/admin/dns")
	}
	nodes := []*tailscaleNode{s.Self}
	for _, peer := range s.Peer {
		if peer != nil && peer.Online && peer.UserID == s.Self.UserID && len(peer.Tags) == 0 {
			nodes = append(nodes, peer)
		}
	}
	var origins []string
	for _, node := range nodes {
		if name := strings.TrimSuffix(node.DNSName, "."); name != "" {
			origins = append(origins, "https://"+name)
		}
	}
	slices.Sort(origins)
	return slices.Compact(origins), nil
}
