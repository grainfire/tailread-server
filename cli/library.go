package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
)

// Commands lists the library commands shared by both binaries.
var Commands = map[string]func([]string) error{
	"add":      Add,
	"search":   func(args []string) error { return find(args, true, os.Stdout) },
	"list":     func(args []string) error { return find(args, false, os.Stdout) },
	"read":     func(args []string) error { return read(args, os.Stdout) },
	"tags":     func(args []string) error { return tags(args, os.Stdout) },
	"note":     func(args []string) error { return setNote(args, os.Stdin, os.Stdout) },
	"tag":      func(args []string) error { return change("tag", args, os.Stdin, os.Stdout) },
	"favorite": func(args []string) error { return change("favorite", args, os.Stdin, os.Stdout) },
	"archive":  func(args []string) error { return change("archive", args, os.Stdin, os.Stdout) },
	"delete":   func(args []string) error { return change("delete", args, os.Stdin, os.Stdout) },
}

const Usage = `usage: tailread <command> [flags] [arguments]

  setup [-yes|-show] [URL]          find and save your hub
  status                            check that the hub is reachable
  add [flags] URL|FILE|-            save a URL, Markdown, text or PDF (-tag adds tags, -note or -m a note)
  search [flags] QUERY              full-text search, newest first
  list [flags]                      recent items
  read [flags] ID                   an item's text as Markdown, in bounded chunks
  tags                              tags in use, with counts
  note [-clear] ID [TEXT|-]         set, replace or clear an item's note
  tag [-remove|-set] TAGS ID...     add, remove or replace comma-separated tags
  favorite [-remove] ID...          mark or unmark favorites
  archive [-restore] ID...          archive items or restore them to the inbox
  delete ID...                      delete items

Use - as the only ID to read IDs from standard input. Run a command with -h for its flags.`

// item is an item as the CLI prints it. Link opens the item: the reader page,
// the PDF, or the original URL for a link-only item.
type item struct {
	ID          string   `json:"id"`
	Kind        string   `json:"kind"`
	Title       string   `json:"title"`
	SourceURL   string   `json:"source_url,omitempty"`
	SourceAgent string   `json:"source_agent,omitempty"`
	Note        string   `json:"note,omitempty"`
	Status      string   `json:"status"`
	Favorite    bool     `json:"favorite"`
	Tags        []string `json:"tags"`
	CreatedAt   string   `json:"created_at"`
	UpdatedAt   string   `json:"updated_at"`
	Link        string   `json:"link"`
	Excerpt     string   `json:"excerpt,omitempty"`
	Progress    int      `json:"progress,omitempty"`
}

type hubAPI struct{ base string }

func connectHub() (hubAPI, error) {
	base, _, err := resolveHub()
	return hubAPI{base}, err
}

func (h hubAPI) link(i *item) {
	if i.Tags == nil {
		i.Tags = []string{}
	}
	switch i.Kind {
	case "article":
		i.Link = h.base + "/read/" + i.ID
	case "pdf":
		i.Link = h.base + "/v1/items/" + i.ID + "/body"
	default:
		i.Link = i.SourceURL
	}
}

// do sends a request and decodes a JSON answer into out, or returns the raw body when out is nil.
func (h hubAPI) do(method, path string, body, out any) ([]byte, error) {
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequest(method, h.base+path, reader)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == 403 {
		return nil, fmt.Errorf("access denied at %s. Check your Tailscale account and device identity", h.base)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var problem struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(data, &problem) == nil && problem.Error != "" {
			return nil, fmt.Errorf("hub returned %s: %s", resp.Status, problem.Error)
		}
		if resp.StatusCode == 404 || resp.StatusCode == 405 {
			return nil, fmt.Errorf("hub returned %s. The hub may need an upgrade for this command", resp.Status)
		}
		return nil, fmt.Errorf("hub returned %s", resp.Status)
	}
	if out != nil {
		if err := json.Unmarshal(data, out); err != nil {
			return nil, errors.New("hub returned an invalid response")
		}
	}
	return data, nil
}

func writeJSONTo(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

// multiFlag collects a repeated flag. Each use may also hold comma-separated values.
type multiFlag []string

func (m *multiFlag) String() string { return strings.Join(*m, ",") }
func (m *multiFlag) Set(v string) error {
	for _, part := range strings.Split(v, ",") {
		if part = strings.TrimSpace(part); part != "" {
			*m = append(*m, part)
		}
	}
	return nil
}

func find(args []string, search bool, stdout io.Writer) error {
	name, usage := "tailread list", "Usage: tailread list [flags]"
	if search {
		name, usage = "tailread search", "Usage: tailread search [flags] <query>"
	}
	flags := flag.NewFlagSet(name, flag.ContinueOnError)
	var tagFilter multiFlag
	flags.Var(&tagFilter, "tag", "only items with this tag (repeat to require several)")
	favorite := flags.Bool("favorite", false, "only favorites")
	status := flags.String("status", "all", "inbox, archived or all")
	since := flags.String("since", "", "saved on or after this date (YYYY-MM-DD)")
	until := flags.String("until", "", "saved on or before this date (YYYY-MM-DD)")
	limit := flags.Int("limit", 10, "most items to show (1 to 100)")
	asJSON := flags.Bool("json", false, "print JSON")
	flags.Usage = func() {
		fmt.Fprintln(flags.Output(), usage)
		flags.PrintDefaults()
	}
	if err := flags.Parse(args); err != nil {
		return err
	}
	query := strings.TrimSpace(strings.Join(flags.Args(), " "))
	if search && query == "" || !search && flags.NArg() > 0 {
		return errors.New(strings.ToLower(usage[:1]) + usage[1:])
	}
	if *limit < 1 || *limit > 100 {
		return errors.New("-limit must be between 1 and 100")
	}
	params := url.Values{"status": {*status}, "limit": {strconv.Itoa(*limit)}}
	if query != "" {
		params.Set("q", query)
	}
	for _, t := range tagFilter {
		params.Add("tag", t)
	}
	if *favorite {
		params.Set("favorite", "true")
	}
	if *since != "" {
		params.Set("since", *since)
	}
	if *until != "" {
		params.Set("until", *until)
	}
	h, err := connectHub()
	if err != nil {
		return err
	}
	var page struct {
		Items []item `json:"items"`
		Total int    `json:"total"`
	}
	if _, err := h.do("GET", "/v1/search?"+params.Encode(), nil, &page); err != nil {
		return err
	}
	for k := range page.Items {
		h.link(&page.Items[k])
	}
	if page.Items == nil {
		page.Items = []item{}
	}
	if *asJSON {
		return writeJSONTo(stdout, struct {
			Query string `json:"query,omitempty"`
			Total int    `json:"total"`
			Items []item `json:"items"`
		}{query, page.Total, page.Items})
	}
	var out strings.Builder
	switch {
	case page.Total == 0 && query != "":
		fmt.Fprintf(&out, "No items match %q.\n", query)
	case page.Total == 0:
		out.WriteString("No items.\n")
	case query != "":
		fmt.Fprintf(&out, "%d of %d items matching %q, newest first\n", len(page.Items), page.Total, query)
	default:
		fmt.Fprintf(&out, "%d of %d items, newest first\n", len(page.Items), page.Total)
	}
	for k, i := range page.Items {
		fmt.Fprintf(&out, "\n[%d] %s\n    %s\n    id: %s\n", k+1, oneLine(i.Title), summary(i), i.ID)
		if i.Link != "" {
			fmt.Fprintf(&out, "    link: %s\n", i.Link)
		}
		if i.Note != "" {
			fmt.Fprintf(&out, "    note: %s\n", oneLine(i.Note))
		}
		if i.Excerpt != "" {
			fmt.Fprintf(&out, "    > %s\n", oneLine(i.Excerpt))
		}
	}
	if len(page.Items) < page.Total {
		fmt.Fprintf(&out, "\n%d more. Narrow the search or raise -limit.\n", page.Total-len(page.Items))
	}
	_, err = io.WriteString(stdout, out.String())
	return err
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// summary is the one-line description under a title.
func summary(i item) string {
	parts := []string{day(i.CreatedAt), i.Kind, i.Status}
	if i.Favorite {
		parts = append(parts, "favorite")
	}
	for _, t := range i.Tags {
		parts = append(parts, "#"+t)
	}
	return strings.Join(parts, " · ")
}

func day(timestamp string) string {
	if len(timestamp) >= 10 {
		return timestamp[:10]
	}
	return timestamp
}

func read(args []string, stdout io.Writer) error {
	flags := flag.NewFlagSet("tailread read", flag.ContinueOnError)
	maxChars := flags.Int("max-chars", 12000, "most characters of text to print (0 prints everything)")
	offset := flags.Int("offset", 0, "first character to print, from a previous read's next offset")
	outline := flags.Bool("outline", false, "print the headings with their offsets instead of the text")
	asJSON := flags.Bool("json", false, "print JSON")
	flags.Usage = func() {
		fmt.Fprintln(flags.Output(), "Usage: tailread read [flags] <id>")
		flags.PrintDefaults()
	}
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 1 {
		return errors.New("usage: tailread read [flags] <id>")
	}
	if *maxChars < 0 || *offset < 0 {
		return errors.New("-max-chars and -offset must not be negative")
	}
	h, err := connectHub()
	if err != nil {
		return err
	}
	id := url.PathEscape(flags.Arg(0))
	var i item
	if _, err := h.do("GET", "/v1/items/"+id, nil, &i); err != nil {
		return err
	}
	h.link(&i)
	var text []rune
	available := i.Status != "deleted" && i.Kind != "link"
	if available {
		data, err := h.do("GET", "/v1/items/"+id+"/text", nil, nil)
		if err != nil {
			return err
		}
		text = []rune(strings.TrimSpace(string(data)))
	}
	total := len(text)
	start := min(*offset, total)
	end := total
	if *maxChars > 0 && total-start > *maxChars {
		end = cut(text, start, start+*maxChars)
	}
	next := 0
	if end < total {
		next = end
	}
	headings := []heading{}
	if *outline {
		headings = outlineOf(text)
	}

	if *asJSON {
		out := struct {
			item
			Text       *string   `json:"text,omitempty"`
			Outline    []heading `json:"outline,omitempty"`
			Offset     int       `json:"offset"`
			NextOffset int       `json:"next_offset"`
			TotalChars int       `json:"total_chars"`
		}{item: i, Offset: start, NextOffset: next, TotalChars: total}
		if *outline {
			out.Outline = headings
		} else {
			chunk := string(text[start:end])
			out.Text = &chunk
		}
		return writeJSONTo(stdout, out)
	}

	var out strings.Builder
	fmt.Fprintf(&out, "# %s\n\n", oneLine(i.Title))
	fmt.Fprintf(&out, "- ID: %s\n", i.ID)
	if i.Link != "" {
		fmt.Fprintf(&out, "- Link: %s\n", i.Link)
	}
	if i.SourceURL != "" && i.SourceURL != i.Link {
		fmt.Fprintf(&out, "- Source: %s\n", i.SourceURL)
	}
	fmt.Fprintf(&out, "- Saved: %s · %s · %s", day(i.CreatedAt), i.Kind, i.Status)
	if i.Favorite {
		out.WriteString(" · favorite")
	}
	out.WriteString("\n")
	if len(i.Tags) > 0 {
		fmt.Fprintf(&out, "- Tags: %s\n", strings.Join(i.Tags, ", "))
	}
	if i.Note != "" {
		fmt.Fprintf(&out, "- Note: %s\n", strings.ReplaceAll(strings.TrimSpace(i.Note), "\n", "\n  "))
	}
	out.WriteString("\n")
	switch {
	case i.Status == "deleted":
		out.WriteString("This item was deleted. Its text is no longer available.\n")
	case i.Kind == "link":
		out.WriteString("Only the link was saved. Open the source for the text.\n")
	case total == 0:
		out.WriteString("No text was extracted from this item.\n")
	case *outline:
		fmt.Fprintf(&out, "Outline (%d characters; read a section with -offset):\n\n", total)
		for _, x := range headings {
			fmt.Fprintf(&out, "%8d  %s\n", x.Offset, x.Text)
		}
		if len(headings) == 0 {
			out.WriteString("No headings.\n")
		}
	default:
		out.WriteString("---\n\n")
		out.WriteString(string(text[start:end]))
		out.WriteString("\n\n---\n")
		if start > 0 || end < total {
			fmt.Fprintf(&out, "Characters %d to %d of %d.", start, end, total)
			if end < total {
				fmt.Fprintf(&out, " Continue with: tailread read -offset %d %s", end, i.ID)
			}
			out.WriteString("\n")
		}
	}
	_, err = io.WriteString(stdout, out.String())
	return err
}

// cut picks an end before limit, preferring a paragraph, line or word break in the last fifth.
func cut(text []rune, start, limit int) int {
	floor := limit - (limit-start)/5
	for _, sep := range []string{"\n\n", "\n", " "} {
		s := []rune(sep)
		for k := limit - len(s); k > floor; k-- {
			if string(text[k:k+len(s)]) == sep {
				return k + len(s)
			}
		}
	}
	return limit
}

type heading struct {
	Offset int    `json:"offset"`
	Text   string `json:"text"`
}

// outlineOf finds Markdown headings outside code fences.
func outlineOf(text []rune) []heading {
	out := []heading{}
	fenced := false
	offset := 0
	for _, line := range strings.SplitAfter(string(text), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") {
			fenced = !fenced
		} else if !fenced && strings.HasPrefix(trimmed, "#") {
			level := len(trimmed) - len(strings.TrimLeft(trimmed, "#"))
			if level <= 6 && strings.HasPrefix(trimmed[level:], " ") {
				out = append(out, heading{offset, trimmed})
			}
		}
		offset += len([]rune(line))
	}
	return out
}

func tags(args []string, stdout io.Writer) error {
	flags := flag.NewFlagSet("tailread tags", flag.ContinueOnError)
	asJSON := flags.Bool("json", false, "print JSON")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("usage: tailread tags [-json]")
	}
	h, err := connectHub()
	if err != nil {
		return err
	}
	var counts []struct {
		Tag   string `json:"tag"`
		Count int    `json:"count"`
	}
	if _, err := h.do("GET", "/v1/tags", nil, &counts); err != nil {
		return err
	}
	if *asJSON {
		if counts == nil {
			return writeJSONTo(stdout, []any{})
		}
		return writeJSONTo(stdout, counts)
	}
	if len(counts) == 0 {
		_, err := fmt.Fprintln(stdout, "No tags yet.")
		return err
	}
	var out strings.Builder
	for _, c := range counts {
		fmt.Fprintf(&out, "%5d  %s\n", c.Count, c.Tag)
	}
	_, err = io.WriteString(stdout, out.String())
	return err
}

// change runs tag, favorite, archive and delete over one or more items.
func change(command string, args []string, stdin io.Reader, stdout io.Writer) error {
	flags := flag.NewFlagSet("tailread "+command, flag.ContinueOnError)
	asJSON := flags.Bool("json", false, "print JSON")
	var undo, set *bool
	usage := "usage: tailread " + command + " [flags] <id>..."
	action := command
	switch command {
	case "tag":
		undo = flags.Bool("remove", false, "remove these tags instead of adding them")
		set = flags.Bool("set", false, "replace all tags with these (an empty list clears them)")
		usage = "usage: tailread tag [-remove|-set] <tags> <id>..."
	case "favorite":
		undo = flags.Bool("remove", false, "remove from favorites")
	case "archive":
		undo = flags.Bool("restore", false, "restore to the inbox")
	}
	flags.Usage = func() {
		fmt.Fprintln(flags.Output(), "U"+usage[1:])
		flags.PrintDefaults()
	}
	if err := flags.Parse(args); err != nil {
		return err
	}
	rest := flags.Args()
	var tagList multiFlag
	if command == "tag" {
		if len(rest) < 2 || *undo && *set {
			return errors.New(usage)
		}
		tagList.Set(rest[0])
		rest = rest[1:]
		switch {
		case *set:
			action = "set"
		case *undo:
			action = "untag"
		}
		if len(tagList) == 0 && action != "set" {
			return errors.New("give at least one tag, separated by commas")
		}
	} else if undo != nil && *undo {
		action = map[string]string{"favorite": "unfavorite", "archive": "restore"}[command]
	}
	ids, err := readIDs(rest, stdin)
	if err != nil {
		return err
	}
	if len(ids) == 0 {
		return errors.New(usage)
	}
	h, err := connectHub()
	if err != nil {
		return err
	}
	var all []item
	var missing []string
	for start := 0; start < len(ids); start += 500 {
		var reply struct {
			Items   []item   `json:"items"`
			Missing []string `json:"missing"`
		}
		batch := ids[start:min(start+500, len(ids))]
		body := map[string]any{"ids": batch, "action": action}
		if command == "tag" {
			body["tags"] = []string(tagList)
			if tagList == nil {
				body["tags"] = []string{}
			}
		}
		if _, err := h.do("POST", "/v1/bulk", body, &reply); err != nil {
			return err
		}
		all = append(all, reply.Items...)
		missing = append(missing, reply.Missing...)
	}
	for k := range all {
		h.link(&all[k])
	}
	if all == nil {
		all = []item{}
	}
	if missing == nil {
		missing = []string{}
	}
	if *asJSON {
		if err := writeJSONTo(stdout, struct {
			Items   []item   `json:"items"`
			Missing []string `json:"missing"`
		}{all, missing}); err != nil {
			return err
		}
	} else {
		var out strings.Builder
		for _, i := range all {
			fmt.Fprintf(&out, "%s  %s\n    %s\n", i.ID, oneLine(i.Title), summary(i))
		}
		_, err = io.WriteString(stdout, out.String())
		if err != nil {
			return err
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("not found: %s", strings.Join(missing, ", "))
	}
	return nil
}

// readIDs takes IDs from arguments, or from standard input when the only argument is "-".
func readIDs(args []string, stdin io.Reader) ([]string, error) {
	if len(args) == 1 && args[0] == "-" {
		data, err := io.ReadAll(io.LimitReader(stdin, 1<<20))
		if err != nil {
			return nil, err
		}
		args = strings.Fields(string(data))
	}
	return args, nil
}
