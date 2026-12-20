package main

import (
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"time"

	"github.com/grainfire/tailread-server/cli"
	"github.com/grainfire/tailread-server/hub"
)

func main() {
	if err := run(os.Args[1:]); err != nil && !errors.Is(err, flag.ErrHelp) {
		log.Fatal(err)
	}
}

func run(args []string) error {
	const usage = "usage: tailread setup [-yes|-show] [URL] | tailread status | tailread serve [-data data] [-port 8787] | tailread add [flags] URL|FILE|-"
	if len(args) == 0 {
		return errors.New(usage)
	}
	switch args[0] {
	case "status":
		if len(args) != 1 {
			return errors.New(usage)
		}
		return cli.Status()
	case "setup":
		return cli.Setup(args[1:])
	case "add":
		return cli.Add(args[1:])
	case "help", "-h", "--help":
		fmt.Println(usage)
		return nil
	case "serve":
		flags := flag.NewFlagSet("serve", flag.ContinueOnError)
		dir := flags.String("data", "data", "database and blob directory")
		login := flags.String("tailscale-login", "", "require this Tailscale Serve identity")
		port := flags.Int("port", 8787, "loopback TCP port (0 chooses a free port)")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		if flags.NArg() != 0 || *dir == "" {
			return errors.New(usage)
		}
		ln, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", *port))
		if err != nil {
			return err
		}
		defer ln.Close()
		store, err := hub.Open(*dir)
		if err != nil {
			return err
		}
		defer store.Close()
		server := http.Server{Handler: hub.Handler(store, *login), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 90 * time.Second, WriteTimeout: 2 * time.Minute, IdleTimeout: 60 * time.Second}
		log.Printf("Library http://%s/library", ln.Addr())
		return server.Serve(ln)
	default:
		return errors.New(usage)
	}
}
