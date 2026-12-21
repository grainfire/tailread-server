package hub

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/html"
)

// Read-only routes for agents, and label writes for tags, favorites and bulk actions.

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

func (s *Store) item(w http.ResponseWriter, r *http.Request) {
	i, err := s.Get(r.PathValue("id"))
	respond(w, i, err)
}

// text returns the readable text of an article (Markdown) or a PDF (its extracted text layer).
func (s *Store) text(w http.ResponseWriter, r *http.Request) {
	i, err := s.Get(r.PathValue("id"))
	if failed(w, err) {
		return
	}
	if i.Status == "deleted" || i.BodySHA256 == "" {
		fail(w, 404, "no saved text")
		return
	}
	var text string
	if i.Kind == "pdf" {
		err = s.rdb.QueryRowContext(r.Context(), `SELECT library_fts.body FROM library_fts
 JOIN items ON items.rowid=library_fts.rowid WHERE items.id=?`, i.ID).Scan(&text)
		if errors.Is(err, sql.ErrNoRows) {
			err = nil
		}
	} else {
		var path string
		var data []byte
		if path, err = s.blobPath(i.BodySHA256); err == nil {
			data, err = os.ReadFile(path)
		}
		if err == nil && htmlStart.Match(data) {
			var root *html.Node
			if root, err = html.Parse(bytes.NewReader(data)); err == nil {
				data = []byte(articleText(root))
			}
		}
		text = string(data)
	}
	if failed(w, err) {
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Write([]byte(text))
}

func (s *Store) tags(w http.ResponseWriter, r *http.Request) {
	counts, err := s.TagCounts(r.Context())
	if !failed(w, err) {
		writeJSON(w, counts)
	}
}

// applyOne runs an action on a single item and answers with the item or 404.
func (s *Store) applyOne(w http.ResponseWriter, r *http.Request, action string, tags []string) bool {
	items, missing, err := s.Apply(r.Context(), []string{r.PathValue("id")}, action, tags)
	if err != nil {
		labelError(w, err)
		return false
	}
	if len(missing) > 0 {
		fail(w, 404, "item not found")
		return false
	}
	respond(w, items[0], nil)
	return true
}

func labelError(w http.ResponseWriter, err error) {
	var input inputError
	if errors.As(err, &input) {
		fail(w, 400, err.Error())
		return
	}
	failed(w, err)
}

func (s *Store) retag(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Tags   *[]string `json:"tags"`
		Add    []string  `json:"add"`
		Remove []string  `json:"remove"`
	}
	if decode(http.MaxBytesReader(w, r.Body, 16<<10), &body) != nil ||
		(body.Tags != nil) == (len(body.Add)+len(body.Remove) > 0) {
		fail(w, 400, `expected {"tags":[...]} or {"add":[...],"remove":[...]}`)
		return
	}
	if body.Tags != nil {
		s.applyOne(w, r, actSet, *body.Tags)
		return
	}
	if len(body.Add) > 0 && len(body.Remove) == 0 {
		s.applyOne(w, r, actTag, body.Add)
		return
	}
	if len(body.Add) > 0 {
		if _, err := normalizeTags(body.Remove); err != nil {
			fail(w, 400, err.Error())
			return
		}
		items, missing, err := s.Apply(r.Context(), []string{r.PathValue("id")}, actTag, body.Add)
		if err != nil {
			labelError(w, err)
			return
		}
		if len(missing) > 0 || len(items) == 0 {
			fail(w, 404, "item not found")
			return
		}
	}
	s.applyOne(w, r, actUntag, body.Remove)
}

func (s *Store) favorite(w http.ResponseWriter, r *http.Request) {
	action := actFavorite
	if r.ContentLength != 0 {
		var body struct {
			Favorite *bool `json:"favorite"`
		}
		if decode(http.MaxBytesReader(w, r.Body, 1024), &body) != nil || body.Favorite == nil {
			fail(w, 400, "expected a favorite boolean")
			return
		}
		if !*body.Favorite {
			action = actUnfavorite
		}
	}
	s.applyOne(w, r, action, nil)
}

func (s *Store) bulk(w http.ResponseWriter, r *http.Request) {
	var body struct {
		IDs    []string `json:"ids"`
		Action string   `json:"action"`
		Tags   []string `json:"tags"`
	}
	if err := decode(http.MaxBytesReader(w, r.Body, 256<<10), &body); err != nil {
		badInput(w, err)
		return
	}
	if len(body.IDs) == 0 || len(body.IDs) > maxBulkItems {
		fail(w, 400, "provide between 1 and 500 ids")
		return
	}
	items, missing, err := s.Apply(r.Context(), body.IDs, body.Action, body.Tags)
	if err != nil {
		labelError(w, err)
		return
	}
	writeJSON(w, struct {
		Items   []Item   `json:"items"`
		Missing []string `json:"missing"`
	}{items, missing})
}

// parseFilter reads tag, favorite, since and until query parameters.
func parseFilter(v url.Values) (Filter, error) {
	var f Filter
	var err error
	for _, raw := range v["tag"] {
		for _, part := range strings.Split(raw, ",") {
			if strings.TrimSpace(part) == "" {
				continue
			}
			t, err := normalizeTag(part)
			if err != nil {
				return f, err
			}
			f.Tags = append(f.Tags, t)
		}
	}
	switch v.Get("favorite") {
	case "", "0", "false":
	case "1", "true":
		f.Favorite = true
	default:
		return f, errors.New("favorite must be true or false")
	}
	if f.Since, err = parseDay(v.Get("since"), false); err != nil {
		return f, err
	}
	f.Until, err = parseDay(v.Get("until"), true)
	return f, err
}

// parseDay accepts YYYY-MM-DD (UTC) or RFC 3339. A date used as an end includes that whole day.
func parseDay(raw string, end bool) (time.Time, error) {
	if raw == "" {
		return time.Time{}, nil
	}
	if t, err := time.Parse(time.DateOnly, raw); err == nil {
		if end {
			t = t.AddDate(0, 0, 1)
		}
		return t, nil
	}
	t, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return t, errors.New("dates must be YYYY-MM-DD or RFC 3339")
	}
	return t, nil
}

func (s *Store) search(w http.ResponseWriter, r *http.Request) {
	v := r.URL.Query()
	q := strings.TrimSpace(v.Get("q"))
	if len(q) > 1024 {
		fail(w, 400, "search too long")
		return
	}
	statuses := []string{"inbox", "archived"}
	switch v.Get("status") {
	case "", "all":
	case "inbox", "archived":
		statuses = []string{v.Get("status")}
	default:
		fail(w, 400, "status must be inbox, archived or all")
		return
	}
	f, err := parseFilter(v)
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	limit := 20
	if raw := v.Get("limit"); raw != "" {
		if limit, err = strconv.Atoi(raw); err != nil || limit < 1 || limit > 100 {
			fail(w, 400, "limit must be between 1 and 100")
			return
		}
	}
	items, total, err := s.Find(r.Context(), statuses, q, f, limit)
	if failed(w, err) {
		return
	}
	writeJSON(w, struct {
		Items []Match `json:"items"`
		Total int     `json:"total"`
	}{items, total})
}

// safeBack keeps redirects and links on the library, the highlights or a reader page. It rebuilds the address
// from its parts, so nothing else in raw survives.
func safeBack(raw, fallback string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "" || u.Host != "" || u.User != nil {
		return fallback
	}
	q := u.Query()
	id, reader := strings.CutPrefix(u.Path, "/read/")
	if reader && id != "" && !strings.ContainsAny(id, "/\\") {
		return readerLink(id, safeList(q.Get("back")))
	}
	if u.Path != "/library" && u.Path != "/highlights" {
		return fallback
	}
	q.Del("notice")
	q.Del("partial")
	back := u.Path
	if len(q) > 0 {
		back += "?" + q.Encode()
	}
	if id, ok := strings.CutPrefix(u.Fragment, "item-"); ok && id != "" && !strings.ContainsFunc(id, notItemID) {
		back += "#item-" + id
	}
	return back
}

func notItemID(r rune) bool {
	return r != '-' && (r < '0' || r > '9') && (r < 'a' || r > 'z') && (r < 'A' || r > 'Z')
}

// safeList returns a library or highlights address without its position, or "" when raw is anything else.
func safeList(raw string) string {
	if !strings.HasPrefix(raw, "/library") && !strings.HasPrefix(raw, "/highlights") {
		return ""
	}
	back, _, _ := strings.Cut(safeBack(raw, ""), "#")
	return back
}

// readerLink opens an article and remembers the list it came from.
func readerLink(id, list string) string {
	link := "/read/" + url.PathEscape(id)
	if list != "" && list != "/library" {
		link += "?back=" + url.QueryEscape(list)
	}
	return link
}

func (s *Store) libraryBulk(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if err := r.ParseForm(); err != nil {
		badInput(w, err)
		return
	}
	ids := r.PostForm["id"]
	action := r.PostForm.Get("action")
	back := safeBack(r.PostForm.Get("back"), "/library")
	if len(ids) == 0 {
		http.Redirect(w, r, back, http.StatusSeeOther)
		return
	}
	if len(ids) > maxBulkItems || action == actDelete || action == actSet {
		fail(w, 400, "unsupported bulk request")
		return
	}
	var tags []string
	if action == actTag || action == actUntag {
		for _, t := range strings.Split(r.PostForm.Get("tag"), ",") {
			if strings.TrimSpace(t) != "" {
				tags = append(tags, t)
			}
		}
	}
	changed, _, err := s.apply(r.Context(), ids, action, tags)
	if err != nil {
		labelError(w, err)
		return
	}
	if n, ok := changeNotice(action, changed, back); ok {
		back = withNotice(back, s.notices.add(n))
	}
	http.Redirect(w, r, back, http.StatusSeeOther)
}
