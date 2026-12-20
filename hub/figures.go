package hub

import (
	"container/list"
	"context"
	"crypto/sha256"
	"fmt"
	"golang.org/x/net/html"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
)

type cachedFigure struct {
	hash  string
	media string
	data  []byte
}

type figureCache struct {
	mu       sync.Mutex
	maxItems int
	maxBytes int
	bytes    int
	ll       *list.List
	entries  map[string]*list.Element
}

func newFigureCache(maxItems, maxBytes int) *figureCache {
	return &figureCache{
		maxItems: maxItems,
		maxBytes: maxBytes,
		ll:       list.New(),
		entries:  make(map[string]*list.Element),
	}
}

func (c *figureCache) get(hash string) (string, []byte, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.entries[hash]; ok {
		c.ll.MoveToFront(el)
		ent := el.Value.(*cachedFigure)
		return ent.media, ent.data, true
	}
	return "", nil, false
}

func (c *figureCache) put(hash, media string, data []byte) {
	size := len(data) + len(hash) + len(media) + 64
	if size > c.maxBytes/2 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.entries[hash]; ok {
		c.ll.MoveToFront(el)
		return
	}
	for (c.bytes+size > c.maxBytes || c.ll.Len() >= c.maxItems) && c.ll.Len() > 0 {
		back := c.ll.Back()
		c.ll.Remove(back)
		old := back.Value.(*cachedFigure)
		delete(c.entries, old.hash)
		c.bytes -= len(old.data) + len(old.hash) + len(old.media) + 64
	}
	ent := &cachedFigure{hash: hash, media: media, data: data}
	c.entries[hash] = c.ll.PushFront(ent)
	c.bytes += size
}

func (c *figureCache) clear() {
	c.mu.Lock()
	c.ll.Init()
	clear(c.entries)
	c.bytes = 0
	c.mu.Unlock()
}

type figures map[string][]byte

func attr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

func raster(ctx context.Context, u *url.URL, limit int64) []byte {
	if checkURL(u) != nil {
		return nil
	}
	req, err := http.NewRequestWithContext(ctx, "GET", u.String(), nil)
	if err != nil {
		return nil
	}
	res, err := fetchClient.Do(req)
	if err != nil {
		return nil
	}
	defer res.Body.Close()
	if res.StatusCode != 200 || res.ContentLength > limit {
		return nil
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil || int64(len(data)) > limit {
		return nil
	}
	switch http.DetectContentType(data) {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
		return data
	}
	return nil
}

func (images figures) capture(ctx context.Context, root *html.Node, base *url.URL) {
	budget := int64(12 << 20)
	attempts := 0
	for n := range root.Descendants() {
		if n.Type != html.ElementNode || n.Data != "img" {
			continue
		}
		if attempts >= 12 || budget <= 0 || ctx.Err() != nil {
			return
		}
		src := attr(n, "data-src")
		if src == "" {
			src = attr(n, "src")
		}
		if src == "" || attr(n, "width") == "1" || attr(n, "height") == "1" {
			continue
		}
		u, err := base.Parse(src)
		if err != nil {
			continue
		}
		attempts++
		data := raster(ctx, u, min(budget, 4<<20))
		if len(data) == 0 {
			continue
		}
		budget -= int64(len(data))
		hash := fmt.Sprintf("%x", sha256.Sum256(data))
		images[hash] = data
		n.Attr = append(n.Attr, html.Attribute{Key: "cached", Val: hash})
	}
}

func (s *Store) figure(w http.ResponseWriter, r *http.Request) {
	hash := r.PathValue("hash")
	etag := `"` + hash + `"`
	if matchETag(r.Header.Get("If-None-Match"), etag) {
		if _, _, ok := s.figCache.get(hash); !ok {
			var exists int
			if failed(w, s.stmts.figureExists.QueryRow(hash).Scan(&exists)) {
				return
			}
		}
		w.Header().Set("ETag", etag)
		w.Header().Set("Cache-Control", "private, max-age=86400, immutable")
		w.WriteHeader(http.StatusNotModified)
		return
	}
	media, data, ok := s.figCache.get(hash)
	if !ok {
		if failed(w, s.stmts.figure.QueryRow(hash).Scan(&media, &data)) {
			return
		}
		s.figCache.put(hash, media, data)
	}
	w.Header().Set("ETag", etag)
	w.Header().Set("Content-Type", media)
	w.Header().Set("Cache-Control", "private, max-age=86400, immutable")
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.Write(data)
}

func cellText(node *html.Node) string {
	var text strings.Builder
	for n := range node.Descendants() {
		if n.Type == html.TextNode {
			text.WriteString(n.Data)
			text.WriteByte(' ')
		}
	}
	return strings.Join(strings.Fields(text.String()), " ")
}

func tableText(node *html.Node, base *url.URL) string {
	var rows [][]string
	width := 0
	var out strings.Builder
	for row := range node.Descendants() {
		if row.Type == html.ElementNode && row.Data == "table" {
			return cellText(node)
		}
		if row.Data == "caption" && row.Type == html.ElementNode {
			out.WriteString(cellText(row) + "\n\n")
		}
		if row.Type != html.ElementNode || row.Data != "tr" {
			continue
		}
		var cells []string
		for c := range row.ChildNodes() {
			if c.Type == html.ElementNode && (c.Data == "th" || c.Data == "td") {
				value := strings.Join(strings.Fields(articleMarkdown(c, base)), " ")
				cells = append(cells, strings.ReplaceAll(value, "|", `\|`))
			}
		}
		if len(cells) > 0 {
			rows = append(rows, cells)
			width = max(width, len(cells))
		}
	}
	if width*len(rows) > 100000 {
		return cellText(node)
	}
	for k, cells := range rows {
		for _, v := range cells {
			out.WriteString("| " + v + " ")
		}
		out.WriteString(strings.Repeat("| ", width-len(cells)) + "|\n")
		if k == 0 {
			out.WriteString(strings.Repeat("| --- ", width) + "|\n")
		}
	}
	return out.String()
}
