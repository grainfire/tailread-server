package hub

import (
	"bufio"
	"bytes"
	stdhtml "html"
	"regexp"
	"strconv"
	"strings"

	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/text"
)

// The reader lists its sections when an article has at least contentsMinSections headings and
// contentsMinBytes of text (about 500 English words). More than contentsMaxSections would make
// the page many times larger than the article, so such a list is left out.
const (
	contentsMinSections = 3
	contentsMinBytes    = 3000
	contentsMaxSections = 1000
	contentsMaxMarks    = 40
	contentsMaxTitle    = 160
)

// section is one heading of an article. Its ID is sectionID plus its position in the list,
// counting from 1. Article text never becomes part of an ID.
type section struct {
	level int
	title string
}

const sectionID = "section-"

var htmlTag = regexp.MustCompile(`<[^>]*>`)

// markSections gives the article's own headings IDs and returns them. It skips quotes, tables
// and headings without words.
func markSections(doc ast.Node, source []byte) []section {
	var sections []section
	var buf bytes.Buffer
	w := bufio.NewWriter(&buf)
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch n.Kind() {
		case ast.KindDocument, ast.KindList, ast.KindListItem:
			return ast.WalkContinue, nil
		case ast.KindHeading:
		default: // quotes, tables, code and text
			return ast.WalkSkipChildren, nil
		}
		if len(sections) > contentsMaxSections {
			return ast.WalkStop, nil
		}
		// Goldmark has escaped the text here, so every "<" that is left starts a tag.
		buf.Reset()
		if err := markdown.Renderer().Render(w, source, n); err != nil {
			return ast.WalkStop, err
		}
		w.Flush()
		title := plainTitle(stdhtml.UnescapeString(htmlTag.ReplaceAllString(buf.String(), "")))
		if title == "" {
			return ast.WalkSkipChildren, nil
		}
		h := n.(*ast.Heading)
		sections = append(sections, section{h.Level, title})
		h.SetAttributeString("id", []byte(sectionID+strconv.Itoa(len(sections))))
		h.SetAttributeString("tabindex", []byte("-1")) // so that a jump moves the focus too
		return ast.WalkSkipChildren, nil
	})
	return sections
}

// plainTitle returns one line of text, or nothing when it has no letter or digit.
func plainTitle(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	s = strings.TrimSpace(strings.TrimRight(s, "¶\u200b ")) // permalink signs
	if !strings.ContainsFunc(s, isWordRune) {
		return ""
	}
	if runes := []rune(s); len(runes) > contentsMaxTitle {
		s = strings.TrimSpace(string(runes[:contentsMaxTitle])) + "…"
	}
	return s
}

// repeatsTitle reports whether a heading says the same as the article title, with or without
// the site name that many page titles end with.
func repeatsTitle(heading string, i Item) bool {
	words := func(s string) string {
		return strings.Join(strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !isWordRune(r) }), " ")
	}
	_, shown := displaySourceAndTitle(i)
	h := words(heading)
	if h == words(plainTitle(i.Title)) || h == words(plainTitle(shown)) {
		return true
	}
	for _, sep := range titleSeparators {
		if pos := strings.LastIndex(i.Title, sep); pos > 0 && h == words(i.Title[:pos]) {
			return true
		}
	}
	return false
}

// writeContents lists the article's sections. Without JavaScript it is a disclosure below the
// title. ui.js moves it to the toolbar, and wide windows show it as marks in the margin.
func writeContents(buf *bytes.Buffer, i Item, sections []section) {
	first := 0
	if len(sections) > 0 && repeatsTitle(sections[0].title, i) {
		first = 1
	}
	count := len(sections) - first
	if count < contentsMinSections || len(sections) > contentsMaxSections || i.BodyBytes < contentsMinBytes {
		return
	}
	// A section goes one step below the nearest heading above it with a higher rank, so
	// skipped levels and articles that start at h3 leave no gaps.
	depths := make([]int, count)
	var open []int
	for k, s := range sections[first:] {
		for len(open) > 0 && open[len(open)-1] >= s.level {
			open = open[:len(open)-1]
		}
		depths[k] = len(open)
		open = append(open, s.level)
	}

	buf.WriteString(`<details class="contents"><summary title="Contents"><svg viewBox="0 0 24 24" aria-hidden="true"><path d="M4 6h16M8 12h12M8 18h12"/></svg><span>Contents</span><span class="marks" aria-hidden="true">`)
	marks := min(count, contentsMaxMarks)
	for m := range marks {
		switch depths[m*count/marks] {
		case 0:
			buf.WriteString(`<i></i>`)
		case 1:
			buf.WriteString(`<i class="sub"></i>`)
		default:
			buf.WriteString(`<i class="deep"></i>`)
		}
	}
	buf.WriteString(`</span></summary><div class="panel" role="navigation" aria-label="Contents">`)
	depth := -1
	var num [20]byte
	for k, s := range sections[first:] {
		if depths[k] > depth {
			buf.WriteString(`<ol>`)
		} else {
			buf.WriteString(`</li>`)
			for range depth - depths[k] {
				buf.WriteString(`</ol></li>`)
			}
		}
		depth = depths[k]
		buf.WriteString(`<li><a href="#` + sectionID)
		buf.Write(strconv.AppendInt(num[:0], int64(first+k+1), 10))
		buf.WriteString(`"><span>`)
		writeEscapedHTML(buf, s.title)
		buf.WriteString(`</span></a>`)
	}
	for range depth + 1 {
		buf.WriteString(`</li></ol>`)
	}
	buf.WriteString("</div></details>\n")
}

// normalizeHeadings ensures rendered article HTML never emits a duplicate <h1>
// and never skips heading levels (e.g. h2 -> h4 becomes h2 -> h3).
func normalizeHeadings(doc ast.Node) {
	var open []int
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch n.Kind() {
		case ast.KindDocument, ast.KindList, ast.KindListItem:
			return ast.WalkContinue, nil
		case ast.KindHeading:
			h := n.(*ast.Heading)
			for len(open) > 0 && open[len(open)-1] >= h.Level {
				open = open[:len(open)-1]
			}
			depth := len(open)
			open = append(open, h.Level)
			h.Level = min(2+depth, 6)
			return ast.WalkSkipChildren, nil
		default:
			_ = ast.Walk(n, func(inner ast.Node, inEnter bool) (ast.WalkStatus, error) {
				if inEnter && inner.Kind() == ast.KindHeading {
					if ih := inner.(*ast.Heading); ih.Level < 2 {
						ih.Level = 2
					}
				}
				return ast.WalkContinue, nil
			})
			return ast.WalkSkipChildren, nil
		}
	})
}

// decorateFigures adds lazy-loading, async decoding, and intrinsic dimensions (when known)
// to cached /figures/* images without changing the article schema.
func decorateFigures(doc ast.Node, figureSize func(string) (int, int)) {
	const prefix = "/figures/"
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering || n.Kind() != ast.KindImage {
			return ast.WalkContinue, nil
		}
		img := n.(*ast.Image)
		if !bytes.HasPrefix(img.Destination, []byte(prefix)) {
			return ast.WalkContinue, nil
		}
		img.SetAttributeString("loading", []byte("lazy"))
		img.SetAttributeString("decoding", []byte("async"))
		if figureSize != nil {
			hash := string(img.Destination[len(prefix):])
			if w, h := figureSize(hash); w > 0 && h > 0 {
				img.SetAttributeString("width", []byte(strconv.Itoa(w)))
				img.SetAttributeString("height", []byte(strconv.Itoa(h)))
			}
		}
		return ast.WalkContinue, nil
	})
}

// parseMarkdown is markdown.Convert with heading and figure normalization in between.
func parseMarkdown(data []byte, buf *bytes.Buffer) ([]section, error) {
	return parseMarkdownWith(data, buf, nil)
}

func parseMarkdownWith(data []byte, buf *bytes.Buffer, figureSize func(string) (int, int)) ([]section, error) {
	doc := markdown.Parser().Parse(text.NewReader(data))
	sections := markSections(doc, data)
	normalizeHeadings(doc)
	decorateFigures(doc, figureSize)
	return sections, markdown.Renderer().Render(buf, data, doc)
}
