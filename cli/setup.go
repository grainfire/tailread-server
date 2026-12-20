package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

const probeTimeout = 5 * time.Second

func Setup(args []string) error {
	var stdin io.Reader = os.Stdin
	// Only a terminal can answer a question. An agent's open pipe would hang.
	if info, err := os.Stdin.Stat(); err != nil || info.Mode()&os.ModeCharDevice == 0 {
		stdin = strings.NewReader("")
	}
	return setup(args, stdin, os.Stdout)
}

func setup(args []string, stdin io.Reader, stdout io.Writer) error {
	flags := flag.NewFlagSet("tailread setup", flag.ContinueOnError)
	yes := flags.Bool("yes", false, "save the hub without asking when exactly one is found")
	show := flags.Bool("show", false, "print the current hub and where it is set")
	flags.Usage = func() {
		fmt.Fprintln(flags.Output(), "Usage: tailread setup [-yes] [hub address] | tailread setup -show")
		flags.PrintDefaults()
	}
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() > 1 || *show && (*yes || flags.NArg() > 0) {
		return errors.New("usage: tailread setup [-yes] [hub address] | tailread setup -show")
	}
	if *show {
		base, source, err := resolveHub()
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(stdout, "%s (from %s)\n", base, source)
		return err
	}

	var hub string
	var err error
	if flags.NArg() == 1 {
		if hub, err = hubOrigin(flags.Arg(0)); err != nil {
			return err
		}
		if err = probe(hub); err != nil {
			return fmt.Errorf("%s: %w. Nothing was saved", hub, err)
		}
	} else if hub, err = discover(*yes, stdin, stdout); err != nil {
		return err
	}
	path, err := saveHub(hub)
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "Saved %s to %s\nLibrary: %s/library\n", hub, path, hub)
	if env := os.Getenv("TAILREAD_URL"); env != "" {
		fmt.Fprintf(stdout, "TAILREAD_URL is set to %s and still takes priority. Unset it to use the saved hub.\n", env)
	}
	return nil
}

func discover(yes bool, stdin io.Reader, stdout io.Writer) (string, error) {
	state, err := readTailscale()
	if err != nil {
		return "", err
	}
	origins, err := state.candidates()
	if err != nil {
		return "", err
	}
	fmt.Fprintf(stdout, "Looking for a Tailread hub on your online devices in %s (%d to check)\n", state.CurrentTailnet.MagicDNSSuffix, len(origins))
	hubs := findHubs(origins)
	if len(hubs) == 0 {
		return "", errors.New("no Tailread hub found. Check that the hub is running the current Tailread version and that both devices use the same Tailscale account. You can also open /connect on the hub and run the command shown there")
	}
	if len(hubs) == 1 && yes {
		return hubs[0], nil
	}
	if len(hubs) > 1 && yes {
		return "", choiceError(hubs)
	}
	in := bufio.NewReader(stdin)
	if len(hubs) == 1 {
		fmt.Fprintf(stdout, "Use %s? [Y/n] ", hubs[0])
		answer, err := in.ReadString('\n')
		if err != nil && answer == "" {
			fmt.Fprintln(stdout)
			return "", choiceError(hubs)
		}
		switch strings.ToLower(strings.TrimSpace(answer)) {
		case "", "y", "yes":
			return hubs[0], nil
		}
		return "", errors.New("cancelled. Nothing was saved")
	}
	for n, hub := range hubs {
		fmt.Fprintf(stdout, "  %d. %s\n", n+1, hub)
	}
	fmt.Fprintf(stdout, "Which hub? [1-%d] ", len(hubs))
	answer, err := in.ReadString('\n')
	if err != nil && answer == "" {
		fmt.Fprintln(stdout)
		return "", choiceError(hubs)
	}
	n, err := strconv.Atoi(strings.TrimSpace(answer))
	if err != nil || n < 1 || n > len(hubs) {
		return "", errors.New("no hub selected. Nothing was saved")
	}
	return hubs[n-1], nil
}

func choiceError(hubs []string) error {
	var text strings.Builder
	text.WriteString("nothing was saved. To choose a hub without a prompt, run:")
	for _, hub := range hubs {
		text.WriteString("\n  tailread setup " + hub)
	}
	return errors.New(text.String())
}

func findHubs(origins []string) []string {
	found := make([]bool, len(origins))
	var wait sync.WaitGroup
	for n, origin := range origins {
		wait.Go(func() { found[n] = probe(origin) == nil })
	}
	wait.Wait()
	var hubs []string
	for n, origin := range origins {
		if found[n] {
			hubs = append(hubs, origin)
		}
	}
	return hubs
}

// probe succeeds only for a Tailread hub that accepts this user.
func probe(origin string) error {
	ctx, cancel := context.WithTimeout(context.Background(), probeTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, origin+"/v1/hub", nil)
	if err != nil {
		return err
	}
	res, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("could not reach the hub: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusForbidden {
		return errors.New("access denied. Sign in to Tailscale as the hub owner")
	}
	var hub struct {
		Service string `json:"service"`
	}
	if res.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(&hub) != nil || hub.Service != "tailread" {
		return errors.New("this address did not identify itself as a Tailread hub. An older hub must be upgraded first")
	}
	return nil
}
