package hub

import (
	"net/url"
	"strings"

	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/renderer"
	"github.com/yuin/goldmark/util"
	"golang.org/x/net/html"
)

// Permit only literal formatting tags. Never enable Goldmark's unrestricted HTML mode.
type scientificTags struct{}

func (scientificTags) RegisterFuncs(reg renderer.NodeRendererFuncRegisterer) {
	reg.Register(ast.KindRawHTML, func(w util.BufWriter, source []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
		if entering {
			raw := node.(*ast.RawHTML).Segments.Value(source)
			switch string(raw) {
			case "<sup>", "</sup>", "<sub>", "</sub>":
				_, err := w.Write(raw)
				return ast.WalkContinue, err
			}
		}
		return ast.WalkSkipChildren, nil
	})
}

func linkTarget(n *html.Node, base *url.URL) string {
	href := strings.TrimSpace(attr(n, "href"))
	if href == "" {
		return ""
	}
	u, err := url.Parse(href)
	if err != nil {
		return ""
	}
	if base != nil {
		u = base.ResolveReference(u)
	}
	if checkURL(u) != nil {
		return ""
	}
	return u.String()
}

func codeFence(value string, minimum int) string {
	run := 0
	for _, r := range value {
		if r == '`' {
			run++
			minimum = max(minimum, run+1)
		} else {
			run = 0
		}
	}
	return strings.Repeat("`", minimum)
}

func rawText(n *html.Node) string {
	var text strings.Builder
	for child := range n.Descendants() {
		if child.Type == html.TextNode {
			text.WriteString(child.Data)
		}
	}
	return text.String()
}
