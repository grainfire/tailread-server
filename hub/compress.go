package hub

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"strings"
	"sync"
)

var gzipWriterPool = sync.Pool{
	New: func() any {
		w, _ := gzip.NewWriterLevel(io.Discard, gzip.BestSpeed)
		return w
	},
}

func acceptsGzip(r *http.Request) bool {
	ae := r.Header.Get("Accept-Encoding")
	if ae == "" {
		return false
	}
	for ae != "" {
		var part string
		part, ae, _ = strings.Cut(ae, ",")
		enc, params, hasParams := strings.Cut(strings.TrimSpace(part), ";")
		if !strings.EqualFold(strings.TrimSpace(enc), "gzip") {
			continue
		}
		if hasParams {
			// Check for q=0 (explicitly disallowed).
			q := strings.TrimSpace(params)
			if strings.HasPrefix(q, "q=") || strings.HasPrefix(q, "Q=") {
				val := strings.TrimSpace(q[2:])
				if val == "0" || val == "0.0" || val == "0.00" || val == "0.000" {
					return false
				}
			}
		}
		return true
	}
	return false
}

func compressGzip(data []byte) []byte {
	var buf bytes.Buffer
	buf.Grow(len(data) / 4)
	gz := gzipWriterPool.Get().(*gzip.Writer)
	gz.Reset(&buf)
	_, _ = gz.Write(data)
	_ = gz.Close()
	gz.Reset(io.Discard)
	gzipWriterPool.Put(gz)
	return buf.Bytes()
}

func writeGzipped(w http.ResponseWriter, data []byte) {
	w.Header().Add("Vary", "Accept-Encoding")
	w.Header().Set("Content-Encoding", "gzip")
	gz := gzipWriterPool.Get().(*gzip.Writer)
	gz.Reset(w)
	_, _ = gz.Write(data)
	_ = gz.Close()
	gz.Reset(io.Discard)
	gzipWriterPool.Put(gz)
}

func serveHTMLBytes(w http.ResponseWriter, r *http.Request, raw, gz []byte, etag string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", htmlCSP)
	if etag != "" {
		w.Header().Set("ETag", etag)
		if matchETag(r.Header.Get("If-None-Match"), etag) {
			w.WriteHeader(http.StatusNotModified)
			return
		}
	}
	if len(raw) >= 512 && acceptsGzip(r) {
		if gz != nil {
			w.Header().Add("Vary", "Accept-Encoding")
			w.Header().Set("Content-Encoding", "gzip")
			w.Write(gz)
			return
		}
		writeGzipped(w, raw)
		return
	}
	if len(raw) >= 512 {
		w.Header().Add("Vary", "Accept-Encoding")
	}
	w.Write(raw)
}
