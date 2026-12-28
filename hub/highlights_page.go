package hub

import (
	"bytes"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"
)

type highlightsView struct {
	highlightQuery
	Found []highlightMatch
	Total int
	Next  string
}

func highlightsLink(q string, notes bool, after string) string {
	v := url.Values{}
	if q != "" {
		v.Set("q", q)
	}
	if notes {
		v.Set("notes", "1")
	}
	if after != "" {
		v.Set("after", after)
	}
	if len(v) == 0 {
		return "/highlights"
	}
	return "/highlights?" + v.Encode()
}

func (s *Store) highlightsPage(w http.ResponseWriter, r *http.Request) {
	q, err := parseHighlightQuery(r.URL.Query())
	if err != nil {
		highlightError(w, err)
		return
	}
	q.ItemID, q.Limit = "", highlightsPage
	v := highlightsView{highlightQuery: q}
	if v.Found, v.Total, v.Next, err = s.FindHighlights(r.Context(), q); err == nil {
		err = s.placeMatches(v.Found)
	}
	if err != nil {
		highlightError(w, err)
		return
	}
	buf := getRenderBuf(8192 + 2048*len(v.Found))
	defer putRenderBuf(buf)
	if r.URL.Query().Get("partial") == "1" {
		renderHighlights(buf, v)
	} else {
		renderHighlightsPage(buf, v)
	}
	if note, ok := s.notices.get(r.URL.Query().Get("notice")); ok {
		serveNoticed(w, r, buf.Bytes(), note, highlightsLink(q.Text, q.Notes, q.After))
		return
	}
	serveHTMLBytes(w, r, buf.Bytes(), nil, "")
}

func renderHighlightsPage(buf *bytes.Buffer, v highlightsView) {
	buf.WriteString(htmlHeadPrefix + "Highlights" + htmlHeadSuffix + "\n<header><div class=\"bar\">" + htmlLogo + "\n<form role=\"search\" action=\"/highlights\">")
	if v.Notes {
		buf.WriteString(`<input type="hidden" name="notes" value="1">`)
	}
	writeSearchField(buf, "Search highlights and notes", v.Text)
	buf.WriteString(htmlTheme + "</div></header>\n<main class=\"list\">\n<p id=\"status\" class=\"status\" role=\"status\"></p>\n<div id=\"results\" class=\"highlights\">")
	renderHighlights(buf, v)
	buf.WriteString("</div>\n" + htmlDock + "</div>\n<footer><a class=\"connect-link\" href=\"/connect\">Connect a device</a></footer></main></body></html>")
}

func countHighlights(n int) string {
	if n == 1 {
		return "1 highlight"
	}
	return strconv.Itoa(n) + " highlights"
}

func renderHighlights(buf *bytes.Buffer, v highlightsView) {
	if v.Text != "" || v.Notes {
		buf.WriteString(`<div class="found"><h1 class="matches" role="status">` + countHighlights(v.Total) + `</h1></div>`)
	} else {
		buf.WriteString(`<section class="banner"><h1>Highlights</h1></section>`)
	}
	buf.WriteString(`<nav aria-label="Library">`)
	for _, status := range []string{"inbox", "archived"} {
		buf.WriteString(`<a href="`)
		writeEscapedHTML(buf, libraryView{Query: v.Text}.link(status, nil, false))
		if status == "inbox" {
			buf.WriteString("\">Inbox</a>\n")
		} else {
			buf.WriteString("\">Archive</a>\n")
		}
	}
	buf.WriteString(`<a href="`)
	writeEscapedHTML(buf, highlightsLink(v.Text, v.Notes, ""))
	buf.WriteString("\" aria-current=\"page\">Highlights</a></nav>\n")

	if len(v.Found) > 0 || v.Text != "" || v.Notes {
		buf.WriteString(`<div class="filters"><div class="chips"><a class="chip" href="`)
		writeEscapedHTML(buf, highlightsLink(v.Text, !v.Notes, ""))
		if v.Notes {
			buf.WriteString(`" aria-current="true" aria-label="Remove With notes filter"><svg aria-hidden="true"><use href="#note"/></svg>With notes<svg class="x" aria-hidden="true"><use href="#x"/></svg></a></div></div>`)
		} else {
			buf.WriteString(`"><svg aria-hidden="true"><use href="#note"/></svg>With notes</a></div></div>`)
		}
	}
	if len(v.Found) == 0 {
		buf.WriteString(`<p class="empty" role="status">`)
		switch {
		case v.After != "":
			buf.WriteString(`No older highlights.`)
		case v.Text != "" && v.Notes:
			buf.WriteString(`No highlights with notes match. <a href="`)
			writeEscapedHTML(buf, highlightsLink(v.Text, false, ""))
			buf.WriteString(`">Search all highlights</a>`)
		case v.Text != "":
			buf.WriteString(`No highlights match. Search looks at the highlighted text and your notes on it.`)
		case v.Notes:
			buf.WriteString(`No highlights have notes yet. Select a highlight in an article to add one.`)
		default:
			buf.WriteString(`No highlights yet. Open an article, select some text, then choose Highlight or Add note.`)
		}
		buf.WriteString("</p>\n")
	}
	here := highlightsLink(v.Text, v.Notes, v.After)
	terms := words.FindAllString(strings.ToLower(v.Text), 24)
	for from := 0; from < len(v.Found); {
		to := from
		for to < len(v.Found) && v.Found[to].ItemID == v.Found[from].ItemID {
			to++
		}
		writeHighlightGroup(buf, v.Found[from:to], terms, here)
		from = to
	}
	if v.Next != "" || v.After != "" {
		buf.WriteString(`<div class="pages">`)
		if v.After != "" {
			buf.WriteString(`<a href="`)
			writeEscapedHTML(buf, highlightsLink(v.Text, v.Notes, ""))
			buf.WriteString(`">Back to newest</a>`)
		}
		if v.Next != "" {
			buf.WriteString(`<a class="button" href="`)
			writeEscapedHTML(buf, highlightsLink(v.Text, v.Notes, v.Next))
			buf.WriteString(`">Older highlights</a>`)
		}
		buf.WriteString("</div>\n")
	}
}

func writeHighlightGroup(buf *bytes.Buffer, group []highlightMatch, terms []string, here string) {
	first := &group[0]
	source, title := displaySourceAndTitle(first.item)
	buf.WriteString(`<section class="source" id="item-`)
	writeEscapedHTML(buf, first.ItemID)
	buf.WriteString(`"><h2>`)
	if first.ItemDeleted {
		writeEscapedHTML(buf, title)
	} else {
		buf.WriteString(`<a href="`)
		writeEscapedHTML(buf, readerLink(first.ItemID, here))
		buf.WriteString(`">`)
		writeEscapedHTML(buf, title)
		buf.WriteString(`</a>`)
	}
	buf.WriteString(`</h2><div class="byline">`)
	if first.ItemDeleted && first.SourceURL != "" {
		buf.WriteString(`<a href="`)
		writeSafeHref(buf, first.SourceURL)
		buf.WriteString(`" target="_blank" rel="noopener">`)
		writeEscapedHTML(buf, source)
		buf.WriteString(` <svg aria-hidden="true"><use href="#out"/></svg></a>`)
	} else {
		buf.WriteString("<strong>")
		writeEscapedHTML(buf, source)
		buf.WriteString("</strong>")
	}
	buf.WriteString(`<span class="total" data-count="` + strconv.Itoa(first.inGroup) + `">` + countHighlights(first.inGroup) + `</span>`)
	if first.ItemDeleted {
		buf.WriteString(`<span class="gone">No longer in the library</span>`)
	}
	buf.WriteString("</div>\n<ul>")
	for k := range group {
		writeHighlight(buf, &group[k], terms, here)
	}
	buf.WriteString("</ul></section>\n")
}

// A longer passage is folded, so that one highlight does not fill the page.
const shortQuoteChars = 700

func writeHighlight(buf *bytes.Buffer, m *highlightMatch, terms []string, here string) {
	buf.WriteString(`<li class="quote" id="highlight-` + m.ID + `" data-highlight="` + m.ID + `">`)
	if utf8.RuneCountInString(m.Text) > shortQuoteChars {
		preview := strings.TrimSpace(string([]rune(m.Text)[:shortQuoteChars]))
		buf.WriteString(`<details class="long"><summary><q class="preview">`)
		writeMarked(buf, preview, terms)
		buf.WriteString(`…</q><span class="more-note">Show full passage</span><span class="less-note">Show less</span></summary><q class="passage">`)
		writeMarked(buf, m.Text, terms)
		buf.WriteString(`</q></details>`)
	} else {
		buf.WriteString(`<q class="passage">`)
		writeMarked(buf, m.Text, terms)
		buf.WriteString(`</q>`)
	}
	buf.WriteString(`<p class="remark"`)
	if m.Note == "" {
		buf.WriteString(" hidden")
	}
	buf.WriteString(`><b>Note:</b> <span>`)
	writeMarked(buf, m.Note, terms)
	buf.WriteString(`</span></p>`)
	if !m.ItemDeleted && m.Start == nil {
		buf.WriteString(`<p class="lost">This passage can no longer be found in the article, so it is not marked there.</p>`)
	}
	buf.WriteString(`<div class="foot"><time datetime="`)
	writeEscapedHTML(buf, m.CreatedAt)
	buf.WriteString(`">`)
	writeFormattedDate(buf, m.CreatedAt)
	buf.WriteString(`</time>`)
	if !m.ItemDeleted && m.Start != nil {
		buf.WriteString(`<a class="open" href="`)
		writeEscapedHTML(buf, readerLink(m.ItemID, here)+"#highlight-"+m.ID)
		buf.WriteString(`">Open in article</a>`)
	}
	buf.WriteString(`<button type="button" data-act="copy" aria-label="Copy highlighted text">Copy</button><button type="button" class="danger-action" data-act="delete" aria-label="Delete highlight">Delete</button>` +
		`<details class="annotate"><summary><svg aria-hidden="true"><use href="#note"/></svg><span>`)
	if m.Note == "" {
		buf.WriteString("Add note")
	} else {
		buf.WriteString("Edit note")
	}
	buf.WriteString(`</span></summary><form data-highlight="` + m.ID + `"><textarea name="note" rows="3" maxlength="2000" aria-label="Note on this highlight">`)
	writeEscapedHTML(buf, m.Note)
	buf.WriteString(`</textarea><p class="trouble" role="alert"></p><div class="row"><button>Save note</button><button type="button" data-act="cancel">Cancel</button></div></form></details></div></li>`)
}

// writeMarked writes text with the words that a search found in <mark>. Stored text has no
// control characters, so the signs for the marks cannot come from it.
func writeMarked(buf *bytes.Buffer, text string, terms []string) {
	if len(terms) == 0 {
		writeEscapedHTML(buf, text)
		return
	}
	writeHighlightedHTML(buf, words.ReplaceAllStringFunc(text, func(word string) string {
		lower := strings.ToLower(word)
		for _, t := range terms {
			if strings.HasPrefix(lower, t) {
				return "\x01" + word + "\x02"
			}
		}
		return word
	}))
}
