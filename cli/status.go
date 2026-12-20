package cli

import (
	"context"
	"fmt"
	"net/http"
	"time"
)

func Status() error {
	base, _, err := resolveHub()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "HEAD", base+"/v1/items", nil)
	if err != nil {
		return err
	}
	res, err := client.Do(req)
	if err != nil {
		if req.URL.Scheme == "https" {
			if state, stateErr := readTailscale(); stateErr == nil {
				return fmt.Errorf("Tailscale state %s, hub unreachable: %w", state.BackendState, err)
			}
		}
		return err
	}
	defer res.Body.Close()
	if res.StatusCode == 403 {
		return fmt.Errorf("access denied at %s. Check your Tailscale account and device identity", base)
	}
	if res.StatusCode != 200 || res.Header.Get("ETag") == "" {
		return fmt.Errorf("unexpected manifest response at %s (%s)", base, res.Status)
	}
	fmt.Println("Library reachable:", base+"/library")
	return nil
}
