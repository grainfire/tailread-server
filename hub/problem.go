package hub

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
)

// Handlers report errors as JSON, or plain text from the router. That is right for the CLI,
// agents and scripts. withErrorPages turns the same errors into a page, with the same status,
// when a person is looking at them in a browser.
func withErrorPages(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !wantsPage(r) {
			next.ServeHTTP(w, r)
			return
		}
		e := &errorPageWriter{ResponseWriter: w}
		next.ServeHTTP(e, r)
		if e.status != 0 {
			e.render(r)
		}
	})
}

// wantsPage reports whether a browser is opening the address as a page. The API always answers
// with JSON, except where a library card links to a saved PDF.
func wantsPage(r *http.Request) bool {
	if strings.HasPrefix(r.URL.Path, "/v1/") {
		return strings.HasSuffix(r.URL.Path, "/body") && r.Header.Get("Sec-Fetch-Dest") == "document"
	}
	return strings.Contains(r.Header.Get("Accept"), "text/html")
}

// errorPageWriter passes successful responses through and holds back error bodies.
type errorPageWriter struct {
	http.ResponseWriter
	status int // set for an error
	wrote  bool
	body   bytes.Buffer
}

func (e *errorPageWriter) WriteHeader(status int) {
	if e.wrote || e.status != 0 {
		return
	}
	if status >= 400 {
		e.status = status
		return
	}
	e.wrote = true
	e.ResponseWriter.WriteHeader(status)
}

func (e *errorPageWriter) Write(data []byte) (int, error) {
	if e.status != 0 {
		if room := 1024 - e.body.Len(); room > 0 {
			e.body.Write(data[:min(room, len(data))])
		}
		return len(data), nil
	}
	e.wrote = true
	return e.ResponseWriter.Write(data)
}

func (e *errorPageWriter) render(r *http.Request) {
	var reply struct{ Error string }
	json.Unmarshal(e.body.Bytes(), &reply)
	title, detail := "That did not work", reply.Error
	switch {
	case e.status == 404 && reply.Error != "":
		title, detail = "Item unavailable", "It may have been deleted, or the link may be wrong."
	case e.status == 404:
		title, detail = "Page not found", "There is no page at this address."
	case e.status == 403:
		title, detail = "Request blocked", "This request came from another site, so Tailread did not carry it out."
	case e.status >= 500:
		title, detail = "Something went wrong", "Your library is still there. Try again in a moment."
	case detail == "":
		detail = "Tailread could not use this request."
	default:
		detail = sentence(detail)
	}
	if r.Method == http.MethodPost && e.status < 500 && e.status != 404 {
		detail += " Nothing was changed. Use your browser’s Back button to return to what you entered."
	}
	h := e.ResponseWriter.Header()
	h.Del("Content-Length")
	h.Del("ETag")
	h.Add("Vary", "Accept")
	back, label := safeBack(r.PostForm.Get("back"), "/library"), "Back to library"
	if strings.HasPrefix(back, "/read/") {
		label = "Back to article"
	} else if strings.HasPrefix(back, "/highlights") {
		label = "Back to highlights"
	}
	page(e.ResponseWriter, e.status, "error.html", struct{ Title, Detail, Back, Label string }{title, detail, back, label})
}

func sentence(s string) string { return strings.ToUpper(s[:1]) + s[1:] + "." }
