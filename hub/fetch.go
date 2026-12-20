package hub

import (
	"bytes"
	"context"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	readability "github.com/go-shiori/go-readability"
	"golang.org/x/net/html"
)

var errDestination = errors.New("URL must point to a public HTTP or HTTPS destination")

var errTooLarge = errors.New("remote body exceeds size limit")

// maxHTML bounds the markup handed to Readability.
const maxHTML = 4 << 20

var globalIPv6 = netip.MustParsePrefix("2000::/3")

var specialNetworks = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("2001::/23"),
	netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("2002::/16"),
	netip.MustParsePrefix("3fff::/20"),
}

func publicIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.Zone() != "" {
		return false
	}
	if ip.Is6() && !globalIPv6.Contains(ip) {
		return false
	}
	for _, prefix := range specialNetworks {
		if prefix.Contains(ip) {
			return false
		}
	}
	return true
}

func checkURL(u *url.URL) error {
	if (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.Hostname() == "" {
		return errDestination
	}
	if ip, err := netip.ParseAddr(u.Hostname()); err == nil && !publicIP(ip) {
		return errDestination
	}
	return nil
}

// Control checks the resolved address of each actual socket, including redirects.
var fetchClient = http.Client{
	Timeout: 15 * time.Second,
	Transport: &http.Transport{
		DialContext: (&net.Dialer{Control: func(_, address string, _ syscall.RawConn) error {
			target, err := netip.ParseAddrPort(address)
			if err != nil || !publicIP(target.Addr()) {
				return errDestination
			}
			return nil
		}}).DialContext,
		MaxResponseHeaderBytes: 1 << 20,
		IdleConnTimeout:        30 * time.Second,
	},
	CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if len(via) > 5 {
			return http.ErrUseLastResponse
		}
		return checkURL(r.URL)
	},
}

func (images figures) fetch(ctx context.Context, rawURL string) (Item, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil || checkURL(req.URL) != nil {
		return Item{}, nil, errDestination
	}
	link := Item{Kind: "link", Title: rawURL, SourceURL: rawURL}
	res, err := fetchClient.Do(req)
	if errors.Is(err, errDestination) {
		return Item{}, nil, errDestination
	}
	if err != nil {
		return link, nil, nil
	}
	defer res.Body.Close()
	return images.parse(link, res)
}

func (images figures) parse(link Item, res *http.Response) (Item, []byte, error) {
	if res.StatusCode != http.StatusOK {
		return link, nil, nil
	}
	if res.ContentLength > MaxBody {
		return Item{}, nil, errTooLarge
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, MaxBody+1))
	if len(data) > MaxBody {
		return Item{}, nil, errTooLarge
	}
	if err != nil || len(data) == 0 {
		return link, nil, nil
	}
	item := link
	if bytes.HasPrefix(data, []byte("%PDF-")) {
		item.Kind = "pdf"
		return item, data, nil
	}
	media, params, _ := mime.ParseMediaType(res.Header.Get("Content-Type"))
	if media == "" {
		media, _, _ = mime.ParseMediaType(http.DetectContentType(data))
	}
	switch media {
	case "text/plain", "text/markdown":
		if !utf8.Valid(data) || len(bytes.TrimSpace(data)) == 0 {
			return link, nil, nil
		}
	case "text/html", "application/xhtml+xml":
		if len(data) > maxHTML {
			return link, nil, nil
		}
		var page readability.Article
		if strings.EqualFold(params["charset"], "utf-8") && utf8.Valid(data) {
			doc, err := html.Parse(bytes.NewReader(data))
			if err != nil {
				return link, nil, nil
			}
			page, err = newParser().ParseDocument(doc, res.Request.URL)
			if err != nil {
				return link, nil, nil
			}
		} else {
			var err error
			page, err = newParser().Parse(bytes.NewReader(data), res.Request.URL)
			if err != nil {
				return link, nil, nil
			}
		}
		return images.article(res.Request.Context(), link, res.Request.URL, page)
	default:
		return link, nil, nil
	}
	item.Kind = "article"
	return item, data, nil
}

// submitted cleans HTML captured by a client. The hub never requests rawURL.
// Figures named by the HTML go through the same public-address checks as fetched pages.
func (images figures) submitted(ctx context.Context, rawURL, markup string) (Item, []byte, error) {
	source, err := url.Parse(rawURL)
	if err != nil || checkURL(source) != nil {
		return Item{}, nil, errDestination
	}
	link := Item{Kind: "link", Title: rawURL, SourceURL: rawURL}
	// JSON is already UTF-8, so skip the charset detection that Parse applies to raw bytes.
	doc, err := html.Parse(strings.NewReader(markup))
	if err != nil {
		return link, nil, nil
	}
	page, err := newParser().ParseDocument(doc, source)
	if err != nil {
		return link, nil, nil
	}
	return images.article(ctx, link, source, page)
}

func newParser() *readability.Parser {
	parser := readability.NewParser()
	parser.MaxElemsToParse = 50000
	return &parser
}

// article saves the extracted text and figures, or returns link if there is no readable article.
func (images figures) article(ctx context.Context, link Item, base *url.URL, page readability.Article) (Item, []byte, error) {
	if page.Node == nil {
		return link, nil, nil
	}
	if page.Title != "" {
		link.Title = page.Title
	}
	if hasImgElement(page.Node) {
		if !hasMinText(page.Node, 80) || containsPaywall(page.TextContent) {
			return link, nil, nil
		}
		ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
		defer cancel()
		images.capture(ctx, page.Node, base)
		md := articleMarkdown(page.Node, base)
		if len(md) < 80 || containsPaywall(md) {
			return link, nil, nil
		}
		if len(md) > MaxBody {
			return Item{}, nil, errTooLarge
		}
		link.Kind = "article"
		return link, []byte(md), nil
	}
	if !hasMinText(page.Node, 80) || containsPaywall(page.TextContent) {
		return link, nil, nil
	}
	md := articleMarkdown(page.Node, base)
	if len(md) < 80 || containsPaywall(md) {
		return link, nil, nil
	}
	if len(md) > MaxBody {
		return Item{}, nil, errTooLarge
	}
	link.Kind = "article"
	return link, []byte(md), nil
}

func hasImgElement(root *html.Node) bool {
	for n := range root.Descendants() {
		if n.Type == html.ElementNode && n.Data == "img" {
			return true
		}
	}
	return false
}

func hasMinText(root *html.Node, minBytes int) bool {
	total := 0
	var walk func(*html.Node) bool
	walk = func(n *html.Node) bool {
		if n.Type == html.ElementNode {
			switch n.Data {
			case "head", "script", "style", "noscript", "template":
				return false
			case "img":
				total += len(strings.TrimSpace(attr(n, "alt")))
				return total >= minBytes
			}
		} else if n.Type == html.TextNode {
			total += len(strings.TrimSpace(n.Data))
			if total >= minBytes {
				return true
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			if walk(c) {
				return true
			}
		}
		return false
	}
	return walk(root)
}

var paywallPhrases = []string{
	"subscribe to continue reading",
	"sign in to continue reading",
	"verify you are human",
}

func containsPaywall(s string) bool {
	for _, phrase := range paywallPhrases {
		if containsFoldASCII(s, phrase) {
			return true
		}
	}
	return false
}

func containsFoldASCII(s, lowerNeedle string) bool {
	m := len(lowerNeedle)
	if m == 0 || len(s) < m {
		return false
	}
	c0 := lowerNeedle[0]
	c0u := c0
	if c0 >= 'a' && c0 <= 'z' {
		c0u = c0 - ('a' - 'A')
	}
	limit := len(s) - m
	for i := 0; i <= limit; i++ {
		b := s[i]
		if b != c0 && b != c0u {
			continue
		}
		match := true
		for j := 1; j < m; j++ {
			if asciiLower(s[i+j]) != lowerNeedle[j] {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}

var imgAltReplacer = strings.NewReplacer("[", "(", "]", ")", "\n", " ")

func articleText(node *html.Node) string { return articleMarkdown(node, nil) }
func articleMarkdown(node *html.Node, base *url.URL) string {
	var text strings.Builder
	text.Grow(4096)
	var visit func(*html.Node)
	visit = func(n *html.Node) {
		suffix := ""
		if n.Type == html.ElementNode {
			switch n.Data {
			case "a":
				if target := linkTarget(n, base); target != "" && n.FirstChild != nil && n.FirstChild.Data != "img" {
					text.WriteByte('[')
					suffix = "](<" + target + ">)"
				}
			case "sup":
				text.WriteString("<sup>")
				suffix = "</sup>"
			case "sub":
				text.WriteString("<sub>")
				suffix = "</sub>"
			case "em", "i":
				text.WriteByte('*')
				suffix = "*"
			case "strong", "b":
				text.WriteString("**")
				suffix = "**"
			case "code":
				v := rawText(n)
				fence := codeFence(v, 1)
				text.WriteString(fence)
				text.WriteByte(' ')
				text.WriteString(v)
				text.WriteByte(' ')
				text.WriteString(fence)
				return
			case "table":
				text.WriteString("\n\n")
				text.WriteString(tableText(n, base))
				text.WriteString("\n\n")
				return
			case "img":
				alt := imgAltReplacer.Replace(attr(n, "alt"))
				if hash := attr(n, "cached"); len(hash) == 64 {
					text.WriteString("\n\n![")
					text.WriteString(alt)
					text.WriteString("](/figures/")
					text.WriteString(hash)
					text.WriteString(")\n\n")
				} else {
					text.WriteString(alt)
				}
				return
			case "figcaption":
				text.WriteString("\n\n")
			case "head", "script", "style", "noscript", "template":
				return
			case "h1", "h2", "h3", "h4", "h5", "h6":
				text.WriteString("\n\n")
				text.WriteString("######"[:int(n.Data[1]-'0')])
				text.WriteByte(' ')
			case "pre":
				v := rawText(n)
				fence := codeFence(v, 3)
				text.WriteString("\n\n")
				text.WriteString(fence)
				text.WriteByte('\n')
				text.WriteString(v)
				text.WriteByte('\n')
				text.WriteString(fence)
				text.WriteString("\n\n")
				return
			case "li":
				text.WriteString("- ")
			}
		}
		if n.Type == html.TextNode {
			writeEscapedProse(&text, n.Data)
			return
		}
		for child := n.FirstChild; child != nil; child = child.NextSibling {
			visit(child)
		}
		if suffix != "" {
			text.WriteString(suffix)
		}
		switch n.Data {
		case "figcaption", "figure", "p", "div", "br", "li", "h1", "h2", "h3", "h4", "h5", "h6", "pre", "blockquote":
			text.WriteString("\n\n")
		}
	}
	visit(node)
	return strings.TrimSpace(text.String())
}

func writeEscapedProse(dst *strings.Builder, s string) {
	last := 0
	for i := range len(s) {
		var rep string
		switch s[i] {
		case '\\':
			rep = `\\`
		case '[':
			rep = `\[`
		case ']':
			rep = `\]`
		case '*':
			rep = `\*`
		case '_':
			rep = `\_`
		case '`':
			rep = "\\`"
		case '<':
			rep = "&lt;"
		case '>':
			rep = "&gt;"
		default:
			continue
		}
		dst.WriteString(s[last:i])
		dst.WriteString(rep)
		last = i + 1
	}
	dst.WriteString(s[last:])
}
