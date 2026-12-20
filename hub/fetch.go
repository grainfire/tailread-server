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
	tooLarge := errors.New("remote body exceeds size limit")
	if res.ContentLength > MaxBody {
		return Item{}, nil, tooLarge
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, MaxBody+1))
	if len(data) > MaxBody {
		return Item{}, nil, tooLarge
	}
	if err != nil || len(data) == 0 {
		return link, nil, nil
	}
	item := link
	if bytes.HasPrefix(data, []byte("%PDF-")) {
		item.Kind = "pdf"
		return item, data, nil
	}
	media, _, _ := mime.ParseMediaType(res.Header.Get("Content-Type"))
	if media == "" {
		media, _, _ = mime.ParseMediaType(http.DetectContentType(data))
	}
	switch media {
	case "text/plain", "text/markdown":
		if !utf8.Valid(data) || len(bytes.TrimSpace(data)) == 0 {
			return link, nil, nil
		}
	case "text/html", "application/xhtml+xml":
		if len(data) > 4<<20 {
			return link, nil, nil
		}
		parser := readability.NewParser()
		parser.MaxElemsToParse = 50000
		article, err := parser.Parse(bytes.NewReader(data), res.Request.URL)
		if err != nil || article.Node == nil {
			return link, nil, nil
		}
		if article.Title != "" {
			link.Title = article.Title
			item.Title = article.Title
		}
		text := articleText(article.Node)
		lower := strings.ToLower(text)
		if len(text) < 80 ||
			strings.Contains(lower, "subscribe to continue reading") ||
			strings.Contains(lower, "sign in to continue reading") ||
			strings.Contains(lower, "verify you are human") {
			return link, nil, nil
		}
		ctx, cancel := context.WithTimeout(res.Request.Context(), 12*time.Second)
		defer cancel()
		images.capture(ctx, article.Node, res.Request.URL)
		data = []byte(articleMarkdown(article.Node, res.Request.URL))
		if len(data) > MaxBody {
			return Item{}, nil, tooLarge
		}
	default:
		return link, nil, nil
	}
	item.Kind = "article"
	return item, data, nil
}

func articleText(node *html.Node) string { return articleMarkdown(node, nil) }
func articleMarkdown(node *html.Node, base *url.URL) string {
	var text strings.Builder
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
			case "sup", "sub":
				text.WriteString("<" + n.Data + ">")
				suffix = "</" + n.Data + ">"
			case "em", "i":
				text.WriteString("*")
				suffix = "*"
			case "strong", "b":
				text.WriteString("**")
				suffix = "**"
			case "code":
				v := rawText(n)
				fence := codeFence(v, 1)
				text.WriteString(fence + " " + v + " " + fence)
				return
			case "table":
				text.WriteString("\n\n" + tableText(n, base) + "\n\n")
				return
			case "img":
				alt := strings.NewReplacer("[", "(", "]", ")", "\n", " ").Replace(attr(n, "alt"))
				if hash := attr(n, "cached"); len(hash) == 64 {
					text.WriteString("\n\n![" + alt + "](/figures/" + hash + ")\n\n")
				} else {
					text.WriteString(alt)
				}
				return
			case "figcaption":
				text.WriteString("\n\n")
			case "head", "script", "style", "noscript", "template":
				return
			case "h1", "h2", "h3", "h4", "h5", "h6":
				text.WriteString("\n\n" + strings.Repeat("#", int(n.Data[1]-'0')) + " ")
			case "pre":
				v := rawText(n)
				fence := codeFence(v, 3)
				text.WriteString("\n\n" + fence + "\n" + v + "\n" + fence + "\n\n")
				return
			case "li":
				text.WriteString("- ")
			}
		}
		if n.Type == html.TextNode {
			text.WriteString(escapeProse.Replace(n.Data))
			return
		}
		for child := n.FirstChild; child != nil; child = child.NextSibling {
			visit(child)
		}
		text.WriteString(suffix)
		switch n.Data {
		case "figcaption", "figure", "p", "div", "br", "li", "h1", "h2", "h3", "h4", "h5", "h6", "pre", "blockquote":
			text.WriteString("\n\n")
		}
	}
	visit(node)
	return strings.TrimSpace(text.String())
}

var escapeProse = strings.NewReplacer(`\`, `\\`, `[`, `\[`, `]`, `\]`, `*`, `\*`, `_`, `\_`, "`", "\\`", "<", "&lt;", ">", "&gt;")
