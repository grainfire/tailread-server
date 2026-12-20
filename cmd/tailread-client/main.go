package main

import (
	"errors"
	"flag"
	"fmt"
	"github.com/grainfire/tailread-server/cli"
	"os"
)

func main() {
	args := os.Args[1:]
	var err error
	switch {
	case len(args) == 1 && args[0] == "status":
		err = cli.Status()
	case len(args) > 0 && args[0] == "setup":
		err = cli.Setup(args[1:])
	case len(args) > 0 && args[0] == "add":
		err = cli.Add(args[1:])
	default:
		fmt.Println("usage: tailread setup [-yes|-show] [URL] | tailread status | tailread add [flags] URL|FILE|-")
		if len(args) != 1 || (args[0] != "--help" && args[0] != "-h") {
			os.Exit(2)
		}
	}
	if err != nil && !errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
