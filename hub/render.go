package hub

import (
	"bytes"
	"container/list"
	"crypto/sha256"
	"encoding/hex"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	htmlCSP = "default-src 'none'; style-src 'self'; img-src 'self'; script-src 'self'; connect-src 'self'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'"

	htmlHeadPrefix = `<!doctype html>
<html lang="en"><head>
<meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<meta name="color-scheme" content="light dark">
<title>`
	htmlHeadSuffix = ` · Tailread</title>
<link rel="icon" href="/favicon.ico" sizes="16x16 32x32 48x48">
<link rel="icon" href="/favicon.svg" type="image/svg+xml" sizes="any">
<link rel="apple-touch-icon" href="/apple-touch-icon.png" sizes="180x180">
<link rel="stylesheet" href="/style.css"><script src="/ui.js"></script></head>
<body>
<svg class="defs" aria-hidden="true" xmlns="http://www.w3.org/2000/svg">
<symbol id="archive" viewBox="0 0 24 24"><path d="M4 9v11h16V9M3 4h18v5H3zM10 13h4"/></symbol>
<symbol id="restore" viewBox="0 0 24 24"><path d="M4 10a8 8 0 1 1 1 7M4 4v6h6"/></symbol>
<symbol id="out" viewBox="0 0 24 24"><path d="M5 19 19 5M6 5h13v13"/></symbol>
<symbol id="note" viewBox="0 0 24 24"><path d="M5 4h14v10l-6 6H5zM13 20v-6h6M8.5 9h7M8.5 12.5h3.5"/></symbol>
<symbol id="star" viewBox="0 0 24 24"><path d="m12 3.5 2.6 5.3 5.9.9-4.3 4.1 1 5.8-5.2-2.7-5.2 2.7 1-5.8-4.3-4.1 5.9-.9z"/></symbol>
<symbol id="x" viewBox="0 0 24 24"><path d="M6 6l12 12M18 6 6 18"/></symbol>
<symbol id="agent" viewBox="0 0 24 24"><rect x="3.5" y="4.5" width="17" height="15" rx="2.5"/><path d="m8 9.5 3 2.5-3 2.5M13 14.5h3.5"/></symbol>
</svg>`
	htmlTheme = `<button type="button" class="theme" aria-label="Switch theme" title="Switch theme"><svg class="sepia" viewBox="0 0 24 24" aria-hidden="true"><path d="M5 4.5h10l4 4V19.5H5zM15 4.5v4h4M8.5 11.5h7M8.5 15h5"/></svg><svg class="moon" viewBox="0 0 24 24" aria-hidden="true"><path d="M20 15A9 9 0 0 1 9 4a9 9 0 1 0 11 11Z"/></svg><svg class="sun" viewBox="0 0 24 24" aria-hidden="true"><circle cx="12" cy="12" r="4"/><path d="M12 2.5v2M12 19.5v2M2.5 12h2M19.5 12h2M5.3 5.3l1.4 1.4M17.3 17.3l1.4 1.4M18.7 5.3l-1.4 1.4M6.7 17.3l-1.4 1.4"/></svg></button>`
	htmlLogo  = `<a class="logo" href="/library"><svg viewBox="0 0 36 36" aria-hidden="true"><path fill="currentColor" stroke="none" d="M2 6q9 0 14 5v21Q11 27 2 27zm32 0q-9 0-15 5v21q6-5 15-5z"/><path class="lines" d="M6 12l6 2m-6 4 6 2m12-6 6-2"/></svg>Tailread</a>`
	// Text appearance in the reader. The values are the ones that ui.js saves and style.css matches.
	htmlLook = `<div class="look"><button type="button" id="look" aria-label="Text appearance" title="Text appearance" aria-expanded="false" aria-controls="look-panel">Aa</button>
<div id="look-panel" role="group" aria-label="Text appearance" hidden>
<div class="sizes" role="group" aria-label="Size"><button type="button" data-step="-1" aria-label="Smaller text">A</button><output></output><button type="button" data-step="1" aria-label="Larger text">A</button></div>
<fieldset class="themes"><legend>Paper</legend>` +
		`<label class="light"><input type="radio" name="theme" value="light"><i></i>Light</label>` +
		`<label class="sepia"><input type="radio" name="theme" value="sepia"><i></i>Sepia</label>` +
		`<label class="dark"><input type="radio" name="theme" value="dark"><i></i>Dark</label></fieldset>
<fieldset class="fonts"><legend>Font</legend>` +
		`<label class="serif"><input type="radio" name="font" value="serif">Serif</label>` +
		`<label class="sans"><input type="radio" name="font" value="sans">Sans</label>` +
		`<label class="mono"><input type="radio" name="font" value="mono">Monospace</label>` +
		`<label class="readable"><input type="radio" name="font" value="readable">Easy to read</label></fieldset>
<fieldset class="colors"><legend>Text color</legend>` +
		`<label><input type="radio" name="color" value="default"><i></i>Default</label>` +
		`<label class="strong"><input type="radio" name="color" value="strong"><i></i>Strong</label>` +
		`<label class="soft"><input type="radio" name="color" value="soft"><i></i>Soft</label>` +
		`<label class="brown"><input type="radio" name="color" value="brown"><i></i>Brown</label>` +
		`<label class="green"><input type="radio" name="color" value="green"><i></i>Green</label>` +
		`<label class="plum"><input type="radio" name="color" value="plum"><i></i>Plum</label>` +
		`<label class="custom"><input type="radio" name="color" value="custom"><i></i>Custom</label>` +
		`<input type="color" aria-label="Custom text color" aria-describedby="look-status" hidden></fieldset>
<div class="row"><p id="look-status" role="status"></p><button type="button" class="reset">Reset</button></div>
</div></div>`
	htmlDock = `<div class="dock">` // notices go in here
	htmlBar  = `<header><div class="bar">` + htmlLogo + htmlTheme + `</div></header>`
)

var monthNames = [13]string{
	"", "Jan", "Feb", "Mar", "Apr", "May", "Jun",
	"Jul", "Aug", "Sep", "Oct", "Nov", "Dec",
}

var renderBufPool = sync.Pool{
	New: func() any { return new(bytes.Buffer) },
}

func getRenderBuf(est int) *bytes.Buffer {
	buf := renderBufPool.Get().(*bytes.Buffer)
	buf.Reset()
	if buf.Cap() < est {
		buf.Grow(est)
	}
	return buf
}

func putRenderBuf(buf *bytes.Buffer) {
	// Don't retain huge buffers in the pool to keep idle/loaded memory low.
	if buf.Cap() <= 1<<20 {
		buf.Reset()
		renderBufPool.Put(buf)
	}
}

// writeEscapedHTML escapes HTML special characters directly into buf without intermediate allocations.
func writeEscapedHTML(buf *bytes.Buffer, s string) {
	last := 0
	for i := range len(s) {
		var esc string
		switch s[i] {
		case '&':
			esc = "&amp;"
		case '<':
			esc = "&lt;"
		case '>':
			esc = "&gt;"
		case '"':
			esc = "&#34;"
		case '\'':
			esc = "&#39;"
		default:
			continue
		}
		buf.WriteString(s[last:i])
		buf.WriteString(esc)
		last = i + 1
	}
	buf.WriteString(s[last:])
}

// writeSafeHref writes an href attribute value safely, matching html/template URL sanitization.
func writeSafeHref(buf *bytes.Buffer, raw string) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return
	}
	// Reject dangerous schemes like javascript:, data:, vbscript:.
	if colon := strings.IndexByte(trimmed, ':'); colon >= 0 {
		slash := strings.IndexByte(trimmed, '/')
		if slash < 0 || colon < slash {
			scheme := trimmed[:colon]
			if !strings.EqualFold(scheme, "http") && !strings.EqualFold(scheme, "https") && !strings.EqualFold(scheme, "mailto") {
				buf.WriteString("#ZgotmplZ")
				return
			}
		}
	}
	writeEscapedHTML(buf, raw)
}

func writeHighlightedHTML(buf *bytes.Buffer, s string) {
	last := 0
	for i := range len(s) {
		var rep string
		switch s[i] {
		case 1:
			rep = "<mark>"
		case 2:
			rep = "</mark>"
		case '&':
			rep = "&amp;"
		case '<':
			rep = "&lt;"
		case '>':
			rep = "&gt;"
		case '"':
			rep = "&#34;"
		case '\'':
			rep = "&#39;"
		default:
			continue
		}
		buf.WriteString(s[last:i])
		buf.WriteString(rep)
		last = i + 1
	}
	buf.WriteString(s[last:])
}

// extractHost returns the hostname from an HTTP/HTTPS URL without allocating a *url.URL in the common case.
func extractHost(raw string) string {
	if raw == "" {
		return ""
	}
	var rest string
	if strings.HasPrefix(raw, "https://") {
		rest = raw[8:]
	} else if strings.HasPrefix(raw, "http://") {
		rest = raw[7:]
	} else {
		u, err := url.Parse(raw)
		if err != nil {
			return ""
		}
		return u.Hostname()
	}
	end := len(rest)
	for i := range len(rest) {
		switch rest[i] {
		case '/', '?', '#':
			end = i
			goto done
		case '@', '[':
			u, err := url.Parse(raw)
			if err != nil {
				return ""
			}
			return u.Hostname()
		}
	}
done:
	hostPort := rest[:end]
	if colon := strings.IndexByte(hostPort, ':'); colon >= 0 {
		hostPort = hostPort[:colon]
	}
	return hostPort
}

// Page titles often end with one of these and the name of the site.
var titleSeparators = []string{" - ", " | ", " – ", " — "}

func displaySourceAndTitle(i Item) (source, title string) {
	host := extractHost(i.SourceURL)
	if host != "" {
		source = strings.TrimPrefix(host, "www.")
		site, _, _ := strings.Cut(source, ".")
		title = i.Title
		for _, sep := range titleSeparators {
			if pos := strings.LastIndex(i.Title, sep); pos > 0 {
				tail := i.Title[pos+len(sep):]
				if hasWordFold(tail, site) {
					title = i.Title[:pos]
					break
				}
			}
		}
		return source, title
	}
	if i.SourceAgent != "" {
		source = i.SourceAgent
	} else {
		source = "Tailread"
	}
	return source, i.Title
}

func hasWordFold(s, target string) bool {
	i := 0
	for i < len(s) {
		for i < len(s) && (s[i] == ' ' || s[i] == '\t' || s[i] == '\n' || s[i] == '\r') {
			i++
		}
		start := i
		for i < len(s) && s[i] != ' ' && s[i] != '\t' && s[i] != '\n' && s[i] != '\r' {
			i++
		}
		if i > start && strings.EqualFold(s[start:i], target) {
			return true
		}
	}
	return false
}

// writeFormattedDate writes "Jan 2, 2006" for an RFC3339 timestamp with zero allocations on the common UTC format.
func writeFormattedDate(buf *bytes.Buffer, s string) {
	if len(s) >= 10 && s[4] == '-' && s[7] == '-' && (len(s) == 10 || s[10] == 'T') {
		y, okY := parseDigits4(s[0:4])
		m, okM := parseDigits2(s[5:7])
		d, okD := parseDigits2(s[8:10])
		if okY && okM && okD && m >= 1 && m <= 12 && d >= 1 && d <= 31 {
			buf.WriteString(monthNames[m])
			buf.WriteByte(' ')
			if d >= 10 {
				buf.WriteByte(byte('0' + d/10))
			}
			buf.WriteByte(byte('0' + d%10))
			buf.WriteString(", ")
			var tmp [4]byte
			tmp[0] = byte('0' + (y/1000)%10)
			tmp[1] = byte('0' + (y/100)%10)
			tmp[2] = byte('0' + (y/10)%10)
			tmp[3] = byte('0' + y%10)
			buf.Write(tmp[:])
			return
		}
	}
	t, _ := time.Parse(time.RFC3339, s)
	buf.WriteString(t.Format("Jan 2, 2006"))
}

func parseDigits2(s string) (int, bool) {
	a, b := s[0]-'0', s[1]-'0'
	if a > 9 || b > 9 {
		return 0, false
	}
	return int(a)*10 + int(b), true
}

func parseDigits4(s string) (int, bool) {
	hi, ok1 := parseDigits2(s[0:2])
	lo, ok2 := parseDigits2(s[2:4])
	if !ok1 || !ok2 {
		return 0, false
	}
	return hi*100 + lo, true
}

func writeBack(buf *bytes.Buffer, back string) {
	if back != "" {
		buf.WriteString(`<input type="hidden" name="back" value="`)
		writeEscapedHTML(buf, back)
		buf.WriteString(`">`)
	}
}

func writeMoveForm(buf *bytes.Buffer, i Item, back string) {
	buf.WriteString(`<form class="move" method="post" action="/library/`)
	writeEscapedHTML(buf, i.ID)
	if i.Status == "inbox" {
		buf.WriteString(`/archive">` + "\n")
		writeBack(buf, back)
		buf.WriteString(`<button title="Archive" aria-label="Archive `)
		writeEscapedHTML(buf, i.Title)
		buf.WriteString(`"><svg aria-hidden="true"><use href="#archive"/></svg><span>Archive</span></button>` + "\n</form>")
	} else {
		buf.WriteString(`/restore">` + "\n")
		writeBack(buf, back)
		buf.WriteString(`<button title="Restore to inbox" aria-label="Restore `)
		writeEscapedHTML(buf, i.Title)
		buf.WriteString(`"><svg aria-hidden="true"><use href="#restore"/></svg><span>Restore</span></button></form>`)
	}
}

// writeNote shows the owner's note as escaped plain text. The library clamps it
// to a few lines.
func writeNote(buf *bytes.Buffer, note string) {
	if note == "" {
		return
	}
	buf.WriteString(`<div class="note"><svg aria-hidden="true"><use href="#note"/></svg><p><span class="sr">Your note: </span>`)
	writeEscapedHTML(buf, note)
	buf.WriteString("</p></div>")
}

// A note longer than this would push the article down the page, so the reader folds it.
const (
	shortNoteChars = 320
	shortNoteLines = 6
)

// writeReaderNote shows a short note in full and folds a long one behind its first lines.
func writeReaderNote(buf *bytes.Buffer, note string) {
	runes := []rune(note)
	if len(runes) <= shortNoteChars && strings.Count(note, "\n") < shortNoteLines {
		writeNote(buf, note)
		return
	}
	buf.WriteString(`<details class="note"><summary><svg aria-hidden="true"><use href="#note"/></svg><span><span class="sr">Your note: </span><span class="preview">`)
	writeEscapedHTML(buf, strings.TrimSpace(string(runes[:min(len(runes), shortNoteChars)])))
	buf.WriteString(`…</span> <span class="more-note">Show full note</span><span class="less-note">Show less</span></span></summary><p>`)
	writeEscapedHTML(buf, note)
	buf.WriteString("</p></details>")
}

// writeNoteEditor adds a disclosure with a form that sets or clears the note.
func writeNoteEditor(buf *bytes.Buffer, i Item, back string) {
	buf.WriteString(`<details class="annotate"><summary><svg aria-hidden="true"><use href="#note"/></svg>`)
	if i.Note == "" {
		buf.WriteString("Add note")
	} else {
		buf.WriteString("Edit note")
	}
	buf.WriteString(`<span class="sr"> for `)
	writeEscapedHTML(buf, i.Title)
	buf.WriteString(`</span></summary><form method="post" action="/library/`)
	writeEscapedHTML(buf, i.ID)
	buf.WriteString(`/note">`)
	writeBack(buf, back)
	buf.WriteString(`<textarea name="note" rows="4" maxlength="2000" placeholder="Why you saved it, or what to remember" aria-label="Note for `)
	writeEscapedHTML(buf, i.Title)
	buf.WriteString(`">`)
	writeEscapedHTML(buf, i.Note)
	buf.WriteString(`</textarea><p class="trouble" role="alert"></p><div class="row"><button>Save note</button><button type="button" data-act="cancel">Cancel</button>`)
	if i.Note != "" {
		buf.WriteString(`<button class="danger" name="clear" value="1">Remove note</button>`)
	}
	buf.WriteString(`</div></form></details>`)
}

func writeFavoriteForm(buf *bytes.Buffer, i Item, back string) {
	buf.WriteString(`<form method="post" action="/library/`)
	writeEscapedHTML(buf, i.ID)
	if i.Favorite {
		buf.WriteString(`/unfavorite">`)
	} else {
		buf.WriteString(`/favorite">`)
	}
	writeBack(buf, back)
	buf.WriteString(`<button class="fav" title="Favorite" aria-pressed="`)
	buf.WriteString(strconv.FormatBool(i.Favorite))
	buf.WriteString(`" aria-label="Favorite `)
	writeEscapedHTML(buf, i.Title)
	buf.WriteString(`"><svg aria-hidden="true"><use href="#star"/></svg></button></form>`)
}

// libraryView is everything the library page shows.
type libraryView struct {
	Status, Query   string
	Items           []result
	Inbox, Archived int
	Partial         bool
	Filter          Filter
	Tags            []tagCount
}

// link builds a library URL for this view with another status, tag set or favorite filter.
func (v libraryView) link(status string, tags []string, favorite bool) string {
	params := []string{}
	if status == "archived" {
		params = append(params, "view=archived")
	}
	if v.Query != "" {
		params = append(params, "q="+url.QueryEscape(v.Query))
	}
	for _, t := range tags {
		params = append(params, "tag="+url.QueryEscape(t))
	}
	if favorite {
		params = append(params, "favorite=1")
	}
	if len(params) == 0 {
		return "/library"
	}
	return "/library?" + strings.Join(params, "&")
}

func (v libraryView) here() string { return v.link(v.Status, v.Filter.Tags, v.Filter.Favorite) }

// toggled returns the active tags with tag added or removed.
func (v libraryView) toggled(tag string) []string {
	out := []string{}
	found := false
	for _, t := range v.Filter.Tags {
		if t == tag {
			found = true
		} else {
			out = append(out, t)
		}
	}
	if !found {
		out = append(out, tag)
	}
	return out
}

// topTags is how many tags stay beside the "All tags" menu.
const topTags = 8

// writeFilters shows one row: favorites, the active tags, then the most used tags.
// The menu after it lists every tag.
func writeFilters(buf *bytes.Buffer, v libraryView) {
	if len(v.Tags) == 0 && len(v.Items) == 0 && !v.Filter.active() {
		return
	}
	chip := func(href, name string, active bool, count int) {
		buf.WriteString(`<a class="chip" href="`)
		writeEscapedHTML(buf, href)
		if active {
			buf.WriteString(`" aria-current="true" aria-label="Remove `)
			writeEscapedHTML(buf, name)
			buf.WriteString(` filter`)
		}
		buf.WriteString(`">`)
		if name == "Favorites" {
			buf.WriteString(`<svg aria-hidden="true"><use href="#star"/></svg>`)
		}
		writeEscapedHTML(buf, name)
		if active {
			buf.WriteString(`<svg class="x" aria-hidden="true"><use href="#x"/></svg>`)
		} else if count > 0 {
			var num [20]byte
			buf.WriteString(` <small>`)
			buf.Write(strconv.AppendInt(num[:0], int64(count), 10))
			buf.WriteString(`</small>`)
		}
		buf.WriteString(`</a>`)
	}
	tag := func(name string, active bool, count int) {
		chip(v.link(v.Status, v.toggled(name), v.Filter.Favorite), "#"+name, active, count)
	}

	buf.WriteString(`<div class="filters"><div class="chips">`)
	chip(v.link(v.Status, v.Filter.Tags, !v.Filter.Favorite), "Favorites", v.Filter.Favorite, 0)
	for _, t := range v.Filter.Tags {
		tag(t, true, 0)
	}
	for _, t := range v.Tags[:min(topTags, len(v.Tags))] {
		if !slices.Contains(v.Filter.Tags, t.Tag) {
			tag(t.Tag, false, t.Count)
		}
	}
	buf.WriteString(`</div>`)
	if len(v.Tags) > 3 {
		buf.WriteString(`<details class="all-tags"><summary class="chip">All tags <small>`)
		buf.WriteString(strconv.Itoa(len(v.Tags)))
		buf.WriteString(`</small></summary><div class="panel">`)
		all := slices.Clone(v.Tags)
		slices.SortFunc(all, func(a, b tagCount) int { return strings.Compare(a.Tag, b.Tag) })
		for _, t := range all {
			tag(t.Tag, slices.Contains(v.Filter.Tags, t.Tag), t.Count)
		}
		buf.WriteString(`</div></details>`)
	}
	buf.WriteString("</div>\n")
}

func writeTagList(buf *bytes.Buffer, v libraryView, tags []string) {
	if len(tags) == 0 {
		return
	}
	buf.WriteString(`<ul class="tags">`)
	for _, t := range tags {
		buf.WriteString(`<li><a href="`)
		writeEscapedHTML(buf, v.link(v.Status, []string{t}, false))
		buf.WriteString(`">#`)
		writeEscapedHTML(buf, t)
		buf.WriteString(`</a></li>`)
	}
	buf.WriteString(`</ul>`)
}

func renderLibraryResults(buf *bytes.Buffer, v libraryView) {
	status, q, items := v.Status, v.Query, v.Items
	filtered := v.Filter.active()
	var numBuf [20]byte
	if q != "" || filtered {
		buf.WriteString(`<div class="found"><h1 class="matches" role="status">`)
		buf.Write(strconv.AppendInt(numBuf[:0], int64(len(items)), 10))
		switch {
		case q == "" && len(items) == 1:
			buf.WriteString(" item in ")
		case q == "":
			buf.WriteString(" items in ")
		case len(items) == 1:
			buf.WriteString(" match in ")
		default:
			buf.WriteString(" matches in ")
		}
		if status == "inbox" {
			buf.WriteString("Inbox</h1>")
		} else {
			buf.WriteString("Archive</h1>")
		}
		if filtered {
			buf.WriteString(`<a class="clear" href="`)
			writeEscapedHTML(buf, v.link(status, nil, false))
			buf.WriteString(`">Clear filters</a>`)
		}
		buf.WriteString("</div>")
	} else if status == "archived" {
		buf.WriteString(`<section class="banner"><h1>Archive</h1></section>`)
	} else {
		buf.WriteString(`<section class="banner"><h1>Reading list</h1></section>`)
	}

	buf.WriteString(`<nav aria-label="Library"><a href="`)
	writeEscapedHTML(buf, v.link("inbox", v.Filter.Tags, v.Filter.Favorite))
	buf.WriteByte('"')
	if status == "inbox" {
		buf.WriteString(` aria-current="page"`)
	}
	buf.WriteString(">Inbox ")
	if q == "" && !filtered {
		buf.WriteString("<small>")
		buf.Write(strconv.AppendInt(numBuf[:0], int64(v.Inbox), 10))
		buf.WriteString("</small>")
	}
	buf.WriteString("</a>\n<a href=\"")
	writeEscapedHTML(buf, v.link("archived", v.Filter.Tags, v.Filter.Favorite))
	buf.WriteByte('"')
	if status == "archived" {
		buf.WriteString(` aria-current="page"`)
	}
	buf.WriteString(">Archive ")
	if q == "" && !filtered {
		buf.WriteString("<small>")
		buf.Write(strconv.AppendInt(numBuf[:0], int64(v.Archived), 10))
		buf.WriteString("</small>")
	}
	buf.WriteString("</a>\n<a href=\"")
	writeEscapedHTML(buf, highlightsLink(q, false, ""))
	buf.WriteString("\">Highlights</a></nav>\n")
	writeFilters(buf, v)

	if len(items) == 0 {
		buf.WriteString(`<p class="empty" role="status">`)
		if q != "" {
			other := "inbox"
			if status == "inbox" {
				buf.WriteString(`No matches in Inbox. <a href="`)
				other = "archived"
			} else {
				buf.WriteString(`No matches in Archive. <a href="`)
			}
			writeEscapedHTML(buf, v.link(other, v.Filter.Tags, v.Filter.Favorite))
			if other == "archived" {
				buf.WriteString(`">Search Archive</a>`)
			} else {
				buf.WriteString(`">Search Inbox</a>`)
			}
		} else if filtered {
			buf.WriteString(`No items match these filters.`)
		} else if status == "inbox" {
			buf.WriteString(`Your inbox is empty. Save a page with the Chrome extension, or a URL, text or PDF with <code>tailread add</code>.`)
		} else {
			buf.WriteString(`No archived items yet.`)
		}
		buf.WriteString("</p>\n")
		return
	}

	// Each form returns to its card, or to the next one when the item leaves this list.
	here := v.here()
	for idx := range items {
		it := &items[idx]
		back := here + "#item-" + it.ID
		next := here
		if idx+1 < len(items) {
			next += "#item-" + items[idx+1].ID
		} else if idx > 0 {
			next += "#item-" + items[idx-1].ID
		}
		source, title := displaySourceAndTitle(it.Item)
		buf.WriteString("<article id=\"item-")
		writeEscapedHTML(buf, it.ID)
		buf.WriteString("\">\n<label class=\"check\"><input class=\"pick\" type=\"checkbox\" form=\"bulk\" name=\"id\" value=\"")
		writeEscapedHTML(buf, it.ID)
		buf.WriteString(`" aria-label="Select `)
		writeEscapedHTML(buf, title)
		buf.WriteString("\"></label><a class=\"jump\" href=\"#bulk\">Go to actions</a>\n<div class=\"entry\">\n<div class=\"byline\">")
		if it.SourceURL != "" || it.SourceAgent == "" {
			buf.WriteString("<strong>")
			writeEscapedHTML(buf, source)
			buf.WriteString("</strong>")
		}
		if it.SourceAgent != "" {
			buf.WriteString(`<span class="badge badge-agent" title="Saved by `)
			writeEscapedHTML(buf, it.SourceAgent)
			buf.WriteString(`"><svg aria-hidden="true"><use href="#agent"/></svg>`)
			writeEscapedHTML(buf, it.SourceAgent)
			buf.WriteString("</span>")
		}
		buf.WriteString("<time>")
		writeFormattedDate(buf, it.CreatedAt)
		buf.WriteString("</time>")
		if it.Progress != 0 {
			buf.WriteString("<span>")
			buf.Write(strconv.AppendInt(numBuf[:0], int64((it.Progress+50)/100), 10))
			buf.WriteString("% read</span>")
		}
		switch it.Kind {
		case "pdf":
			buf.WriteString(`<span class="badge badge-pdf">PDF</span>`)
		case "link":
			buf.WriteString(`<span class="badge badge-link">Link only</span>`)
		}
		buf.WriteString("</div>\n<h2><a href=\"")
		switch it.Kind {
		case "article":
			writeEscapedHTML(buf, readerLink(it.ID, here))
		case "pdf":
			buf.WriteString("/v1/items/")
			writeEscapedHTML(buf, it.ID)
			buf.WriteString("/body")
		default:
			writeSafeHref(buf, it.SourceURL)
		}
		buf.WriteString(`">`)
		writeEscapedHTML(buf, title)
		if it.Kind == "link" {
			buf.WriteString(` <svg aria-hidden="true"><use href="#out"/></svg>`)
		}
		buf.WriteString("</a></h2>\n")
		writeNote(buf, it.Note)
		if it.Excerpt != "" {
			buf.WriteString(`<p class="excerpt">`)
			writeHighlightedHTML(buf, it.Excerpt)
			buf.WriteString("</p>")
		}
		buf.WriteString(`<div class="foot">`)
		writeTagList(buf, v, it.Tags)
		writeNoteEditor(buf, it.Item, back)
		buf.WriteString(`</div>`)
		buf.WriteString("\n</div><div class=\"actions\">")
		if it.Favorite && v.Filter.Favorite {
			back = next
		}
		writeFavoriteForm(buf, it.Item, back)
		writeMoveForm(buf, it.Item, next)
		buf.WriteString("</div>\n</article>\n")
	}
}

// The browser checks tags with this before it submits, so a typing slip keeps the selection.
// normalizeTag has the final word.
const (
	tagPattern = `[\p{L}\p{N}\p{M}\-_.\/+#,\s]*[\p{L}\p{N}\p{M}\-_.\/+][\p{L}\p{N}\p{M}\-_.\/+#,\s]*`
	tagHelp    = `Enter at least one tag. Use letters, digits and - _ . / + and separate tags with commas.`
)

func writeBulkForm(buf *bytes.Buffer, v libraryView) {
	// Tags come first so that Enter in the tag field adds a tag. The menu is open without
	// JavaScript. ui.js closes it on narrow screens, and wide screens show its content in the bar.
	buf.WriteString(htmlDock + `<form id="bulk" class="bulk" method="post" action="/library/bulk" aria-label="Selected items" autocomplete="off" tabindex="-1">`)
	writeBack(buf, v.here())
	buf.WriteString(`<output id="picked">Selected</output>` +
		`<details class="more" open><summary>More</summary><div class="extra">` +
		`<span class="field"><input id="tag" name="tag" maxlength="200" required pattern="` + tagPattern + `" title="` + tagHelp + `" placeholder="Tags" aria-label="Tags, separated by commas"></span>` +
		`<button name="action" value="tag">Add tag</button><button name="action" value="untag">Remove tag</button>` +
		`<button name="action" value="favorite" formnovalidate>Favorite</button><button name="action" value="unfavorite" formnovalidate>Unfavorite</button>` +
		`<span id="tag-problem" class="problem" role="alert"></span></div></details>`)
	if v.Status == "inbox" {
		buf.WriteString(`<button name="action" value="archive" formnovalidate>Archive</button>`)
	} else {
		buf.WriteString(`<button name="action" value="restore" formnovalidate>Restore</button>`)
	}
	buf.WriteString(`<button type="reset">Clear</button><a class="jump" href="#results">Back to list</a></form></div>`)
}

func renderLibraryPage(buf *bytes.Buffer, status, q string, items []result, inboxCount, archivedCount int, partial bool) {
	renderLibraryView(buf, libraryView{Status: status, Query: q, Items: items, Inbox: inboxCount, Archived: archivedCount, Partial: partial})
}

func writeSearchField(buf *bytes.Buffer, label, query string) {
	buf.WriteString(`<label><svg viewBox="0 0 24 24" aria-hidden="true"><circle cx="10" cy="10" r="7"/><path d="m15 15 6 6"/></svg><input aria-label="` + label + `" type="search" name="q" maxlength="240" value="`)
	writeEscapedHTML(buf, query)
	buf.WriteString(`" placeholder="Search"></label></form>`)
}

func renderLibraryView(buf *bytes.Buffer, v libraryView) {
	if v.Partial {
		renderLibraryResults(buf, v)
		return
	}
	buf.WriteString(htmlHeadPrefix)
	buf.WriteString("Library")
	buf.WriteString(htmlHeadSuffix)
	buf.WriteString("\n<header><div class=\"bar\">")
	buf.WriteString(htmlLogo)
	buf.WriteString("\n<form role=\"search\" action=\"/library\">")
	if v.Status == "archived" {
		buf.WriteString(`<input type="hidden" name="view" value="archived">`)
	}
	for _, t := range v.Filter.Tags {
		buf.WriteString(`<input type="hidden" name="tag" value="`)
		writeEscapedHTML(buf, t)
		buf.WriteString(`">`)
	}
	if v.Filter.Favorite {
		buf.WriteString(`<input type="hidden" name="favorite" value="1">`)
	}
	writeSearchField(buf, "Search this list", v.Query)
	buf.WriteString(htmlTheme)
	buf.WriteString("</div></header>\n<main class=\"list\">\n<p id=\"status\" class=\"status\" role=\"status\"></p>\n<div id=\"results\">")
	renderLibraryResults(buf, v)
	buf.WriteString("</div>\n")
	writeBulkForm(buf, v)
	buf.WriteString("\n<footer><a class=\"connect-link\" href=\"/connect\">Connect a device</a></footer></main></body></html>")
}

func renderReaderPage(buf *bytes.Buffer, i Item, position int, body *renderedArticle, list string) {
	var numBuf [20]byte
	source, title := displaySourceAndTitle(i)
	buf.WriteString(htmlHeadPrefix)
	writeEscapedHTML(buf, i.Title)
	buf.WriteString(htmlHeadSuffix)
	buf.WriteString("\n<header class=\"tools\"><div class=\"bar\">\n<a href=\"")
	here := readerLink(i.ID, list)
	if list == "" {
		list = "/library"
		if i.Status == "archived" {
			list += "?view=archived"
		}
	}
	back := list + "#item-" + i.ID
	writeEscapedHTML(buf, back)
	buf.WriteString(`"><svg viewBox="0 0 24 24" aria-hidden="true"><path d="M21 12H3m8-8-8 8 8 8"/></svg>`)
	if u, _ := url.Parse(list); u.Path == "/highlights" {
		buf.WriteString("Highlights")
	} else if u.Query().Get("view") == "archived" {
		buf.WriteString("Archive")
	} else {
		buf.WriteString("Inbox")
	}
	buf.WriteString("</a>\n" + htmlLook + "\n")
	buf.WriteString(htmlTheme)
	writeFavoriteForm(buf, i, here)
	writeMoveForm(buf, i, back)
	buf.WriteString("</div><progress max=\"100\" value=\"0\" aria-label=\"Reading progress\"></progress></header>\n<main class=\"reader\" data-position=\"")
	buf.Write(strconv.AppendInt(numBuf[:0], int64(position), 10))
	buf.WriteString("\">\n<div class=\"byline\">")
	if i.SourceURL != "" {
		buf.WriteString(`<a href="`)
		writeSafeHref(buf, i.SourceURL)
		buf.WriteString(`" target="_blank" rel="noopener">`)
		writeEscapedHTML(buf, source)
		buf.WriteString(` <svg aria-hidden="true"><use href="#out"/></svg></a>`)
	} else if i.SourceAgent == "" {
		buf.WriteString("<strong>")
		writeEscapedHTML(buf, source)
		buf.WriteString("</strong>")
	}
	if i.SourceAgent != "" {
		buf.WriteString(`<span class="badge badge-agent" title="Saved by `)
		writeEscapedHTML(buf, i.SourceAgent)
		buf.WriteString(`"><svg aria-hidden="true"><use href="#agent"/></svg>`)
		writeEscapedHTML(buf, i.SourceAgent)
		buf.WriteString("</span>")
	}
	buf.WriteString("<span>")
	buf.Write(strconv.AppendInt(numBuf[:0], int64(body.minutes), 10))
	buf.WriteString(" min read</span></div>\n<h1>")
	writeEscapedHTML(buf, title)
	buf.WriteString("</h1>\n")
	writeReaderNote(buf, i.Note)
	buf.WriteString(`<div class="reader-meta">`)
	writeTagList(buf, libraryView{Status: i.Status}, i.Tags)
	writeNoteEditor(buf, i, here)
	buf.WriteString("</div>\n")
	writeContents(buf, i, body.sections)
	buf.WriteString("\n<div class=\"prose\">")
	buf.WriteString(body.html)
	buf.WriteString("</div>\n<footer>")
	writeMoveForm(buf, i, back)
	buf.WriteString("</footer>\n" + htmlDock + "</div></main>\n<dialog id=\"viewer\" aria-label=\"Enlarged figure\">\n<div class=\"controls\"><button id=\"zoom\" type=\"button\">Zoom in</button><button id=\"dismiss\" type=\"button\" autofocus>Close</button></div>\n<div class=\"canvas\" tabindex=\"0\" role=\"region\" aria-label=\"Figure viewport\"><img alt=\"\"></div>\n<p id=\"caption\"></p>\n</dialog></body></html>")
}

// countWords counts whitespace-delimited words in data without allocating.
func countWords(data []byte) int {
	n := 0
	inWord := false
	for i := 0; i < len(data); {
		b := data[i]
		if b < utf8.RuneSelf {
			isSpace := b == ' ' || b == '\t' || b == '\n' || b == '\r' || b == '\v' || b == '\f'
			if isSpace {
				inWord = false
			} else if !inWord {
				inWord = true
				n++
			}
			i++
			continue
		}
		r, sz := utf8.DecodeRune(data[i:])
		if unicode.IsSpace(r) {
			inWord = false
		} else if !inWord {
			inWord = true
			n++
		}
		i += sz
	}
	return n
}

// readerFormat is part of every reader ETag. Raise it when the reader's HTML changes, so that
// browsers do not keep a page from the previous version.
const readerFormat = "4"

// readerETag builds a strong ETag for a rendered reader page without touching disk.
func readerETag(i Item, position int, list string) string {
	h := sha256.New()
	h.Write([]byte(readerFormat))
	h.Write([]byte{0})
	h.Write([]byte(i.BodySHA256))
	h.Write([]byte{0})
	h.Write([]byte(i.Status))
	h.Write([]byte{0})
	var numBuf [20]byte
	h.Write(strconv.AppendInt(numBuf[:0], int64(position), 10))
	h.Write([]byte{0})
	h.Write([]byte(i.Title))
	h.Write([]byte{0})
	h.Write([]byte(i.SourceURL))
	h.Write([]byte{0})
	h.Write([]byte(i.SourceAgent))
	h.Write([]byte{0})
	h.Write([]byte(strconv.FormatBool(i.Favorite)))
	h.Write([]byte{0})
	h.Write([]byte(i.Note))
	h.Write([]byte{0})
	h.Write([]byte(list))
	for _, t := range i.Tags {
		h.Write([]byte{0})
		h.Write([]byte(t))
	}
	sum := h.Sum(nil)
	var out [2 + 32]byte
	out[0] = '"'
	hex.Encode(out[1:33], sum[:16])
	out[33] = '"'
	return string(out[:])
}

// Bounded LRU cache for rendered article HTML (immutable per body_sha256 + webArticle).
type renderKey struct {
	digest     string
	webArticle bool
}

type renderedArticle struct {
	key      renderKey
	html     string
	sections []section
	minutes  int
	size     int
}

type renderCache struct {
	mu       sync.Mutex
	maxBytes int
	maxItems int
	bytes    int
	ll       *list.List
	entries  map[renderKey]*list.Element
}

func newRenderCache(maxItems, maxBytes int) *renderCache {
	return &renderCache{
		maxBytes: maxBytes,
		maxItems: maxItems,
		ll:       list.New(),
		entries:  make(map[renderKey]*list.Element),
	}
}

func (c *renderCache) get(k renderKey) *renderedArticle {
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.entries[k]; ok {
		c.ll.MoveToFront(el)
		return el.Value.(*renderedArticle)
	}
	return nil
}

func (c *renderCache) put(ent *renderedArticle) {
	k := ent.key
	size := len(ent.html) + len(k.digest) + 64
	for _, s := range ent.sections {
		size += len(s.title) + 24
	}
	if size > c.maxBytes/2 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.entries[k]; ok {
		c.ll.MoveToFront(el)
		return
	}
	for (c.bytes+size > c.maxBytes || c.ll.Len() >= c.maxItems) && c.ll.Len() > 0 {
		back := c.ll.Back()
		c.ll.Remove(back)
		old := back.Value.(*renderedArticle)
		delete(c.entries, old.key)
		c.bytes -= old.size
	}
	ent.size = size
	c.entries[k] = c.ll.PushFront(ent)
	c.bytes += size
}

// Library page cache keyed by (status, partial), invalidated by (itemsVer, posVer).
type libCacheKey struct {
	status  string
	partial bool
}

type libCacheEntry struct {
	itemsVer uint64
	posVer   uint64
	raw      []byte
	gzip     []byte
	etag     string
}

type libraryCache struct {
	mu      sync.RWMutex
	entries map[libCacheKey]*libCacheEntry
}

func newLibraryCache() *libraryCache {
	return &libraryCache{entries: make(map[libCacheKey]*libCacheEntry, 4)}
}

func (c *libraryCache) get(k libCacheKey, itemsVer, posVer uint64) *libCacheEntry {
	c.mu.RLock()
	ent := c.entries[k]
	c.mu.RUnlock()
	if ent != nil && ent.itemsVer == itemsVer && ent.posVer == posVer {
		return ent
	}
	return nil
}

func (c *libraryCache) set(k libCacheKey, ent *libCacheEntry) {
	c.mu.Lock()
	// Clear stale entries from older versions to avoid retaining multiple multi-MB pages.
	for ek, ev := range c.entries {
		if ev.itemsVer != ent.itemsVer || ev.posVer != ent.posVer {
			delete(c.entries, ek)
		}
	}
	// Cap total cached raw bytes to ~4 MiB by evicting other slots if large.
	if len(ent.raw) > 512*1024 {
		for ek := range c.entries {
			if ek != k {
				delete(c.entries, ek)
			}
		}
	}
	c.entries[k] = ent
	c.mu.Unlock()
}
