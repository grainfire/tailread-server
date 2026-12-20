package hub

import (
	"context"
	"crypto/sha256"
	"fmt"
	"golang.org/x/net/html"
	"io"
	"net/http"
	"net/url"
	"strings"
)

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
		var exists int
		if failed(w, s.stmts.figureExists.QueryRow(hash).Scan(&exists)) {
			return
		}
		w.Header().Set("ETag", etag)
		w.Header().Set("Cache-Control", "private, max-age=86400, immutable")
		w.WriteHeader(http.StatusNotModified)
		return
	}
	var data []byte
	var media string
	err := s.stmts.figure.QueryRow(hash).Scan(&media, &data)
	if failed(w, err) {
		return
	}
	w.Header().Set("ETag", etag)
	w.Header().Set("Content-Type", media)
	w.Header().Set("Cache-Control", "private, max-age=86400, immutable")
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
