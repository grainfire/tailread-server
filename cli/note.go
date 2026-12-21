package cli

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"strings"
	"unicode/utf8"
)

const maxNoteChars = 2000

func checkNote(note string) error {
	if !utf8.ValidString(note) {
		return errors.New("the note must be UTF-8 text")
	}
	if utf8.RuneCountInString(strings.TrimSpace(note)) > maxNoteChars {
		return fmt.Errorf("the note has %d characters; the limit is %d", utf8.RuneCountInString(strings.TrimSpace(note)), maxNoteChars)
	}
	return nil
}

// setNote sets or clears the note on one item.
func setNote(args []string, stdin io.Reader, stdout io.Writer) error {
	const usage = "usage: tailread note [-json] ID TEXT | tailread note ID - | tailread note -clear ID"
	flags := flag.NewFlagSet("tailread note", flag.ContinueOnError)
	clear := flags.Bool("clear", false, "remove the note")
	asJSON := flags.Bool("json", false, "print JSON")
	flags.Usage = func() {
		fmt.Fprintln(flags.Output(), "U"+usage[1:])
		fmt.Fprintln(flags.Output(), "Use - as TEXT to read the note from standard input. Put flags before the ID.")
		flags.PrintDefaults()
	}
	if err := flags.Parse(args); err != nil {
		return err
	}
	rest := flags.Args()
	if len(rest) == 0 || *clear && len(rest) != 1 || !*clear && len(rest) < 2 {
		return errors.New(usage)
	}
	id, note := rest[0], strings.Join(rest[1:], " ")
	if note == "-clear" || note == "--clear" || note == "-json" || note == "--json" {
		return errors.New("put flags before the ID: " + usage)
	}
	if note == "-" && len(rest) == 2 {
		data, err := io.ReadAll(io.LimitReader(stdin, 64<<10))
		if err != nil {
			return err
		}
		note = string(data)
	}
	if !*clear && strings.TrimSpace(note) == "" {
		return errors.New("give the note text, or use -clear to remove the note")
	}
	if err := checkNote(note); err != nil {
		return err
	}
	h, err := connectHub()
	if err != nil {
		return err
	}
	var i item
	if _, err := h.do("PATCH", "/v1/items/"+url.PathEscape(id), map[string]string{"note": note}, &i); err != nil {
		return err
	}
	h.link(&i)
	if i.Status == "deleted" {
		return fmt.Errorf("item %s was deleted; its note was not changed", i.ID)
	}
	if *asJSON {
		return writeJSONTo(stdout, i)
	}
	var out strings.Builder
	fmt.Fprintf(&out, "%s  %s\n    %s\n", i.ID, oneLine(i.Title), summary(i))
	if i.Note == "" {
		out.WriteString("    note cleared\n")
	} else {
		fmt.Fprintf(&out, "    note: %s\n", oneLine(i.Note))
	}
	_, err = io.WriteString(stdout, out.String())
	return err
}
