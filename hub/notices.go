package hub

import (
	"bytes"
	"context"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/google/uuid"
)

// A notice confirms what a form in the web library just did, and can undo it. Notices live in
// memory: the page address carries only a random key, and a restart forgets them.
type notice struct {
	key  string
	text string
	undo string   // the action that reverses this one, or "" when there is nothing to undo
	ids  []string // only the items that changed
	note string   // the removed text, for a note
}

const maxNotices = 32

type noticeList struct {
	mu   sync.Mutex
	list []notice
}

func (l *noticeList) add(n notice) string {
	n.key = uuid.NewString()
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.list) >= maxNotices {
		l.list = slices.Delete(l.list, 0, 1)
	}
	l.list = append(l.list, n)
	return n.key
}

func (l *noticeList) get(key string) (notice, bool) {
	if key == "" {
		return notice{}, false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, n := range l.list {
		if n.key == key {
			return n, true
		}
	}
	return notice{}, false
}

// take returns a notice once, so an Undo runs at most once.
func (l *noticeList) take(key string) (notice, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for k, n := range l.list {
		if n.key == key {
			l.list = slices.Delete(l.list, k, k+1)
			return n, true
		}
	}
	return notice{}, false
}

func countItems(n int) string {
	if n == 1 {
		return "1 item"
	}
	return strconv.Itoa(n) + " items"
}

// changeNotice describes a finished action. Stars and tags show their result on the card, so
// they need no notice unless the item left the view.
func changeNotice(action string, changed []string, back string) (notice, bool) {
	n := notice{ids: changed}
	switch action {
	case actArchive:
		n.text, n.undo = countItems(len(changed))+" archived.", actRestore
	case actRestore:
		n.text, n.undo = countItems(len(changed))+" moved to Inbox.", actArchive
	case actUnfavorite:
		if u, err := url.Parse(back); err != nil || u.Path != "/library" || u.Query().Get("favorite") == "" {
			return n, false
		}
		n.text, n.undo = countItems(len(changed))+" removed from Favorites.", actFavorite
	default:
		return n, false
	}
	return n, len(changed) > 0
}

// withNotice adds a notice key to a return address that safeBack already checked.
func withNotice(back, key string) string {
	u, err := url.Parse(back)
	if err != nil {
		return back
	}
	q := u.Query()
	q.Set("notice", key)
	u.RawQuery = q.Encode()
	return u.String()
}

// undo reverses one notice. It touches only the items that action changed, and only while they
// are still as it left them: deleted items stay deleted, and a new note is not replaced.
func (s *Store) undo(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if err := r.ParseForm(); err != nil {
		badInput(w, err)
		return
	}
	back := safeBack(r.PostForm.Get("back"), "/library")
	n, ok := s.notices.take(r.PostForm.Get("notice"))
	result := notice{text: "That can no longer be undone."}
	if ok && n.undo != "" {
		changed, err := s.reverse(r.Context(), n)
		if failed(w, err) {
			return
		}
		if len(changed) > 0 {
			switch n.undo {
			case actRestore:
				result.text = "Undone. " + countItems(len(changed)) + " back in Inbox."
			case actArchive:
				result.text = "Undone. " + countItems(len(changed)) + " back in Archive."
			case actFavorite:
				result.text = "Undone. " + countItems(len(changed)) + " back in Favorites."
			default:
				result.text = "Undone. The note is back."
			}
			if strings.HasPrefix(back, "/library") {
				back, _, _ = strings.Cut(back, "#")
				back += "#item-" + changed[0]
			}
		}
	}
	http.Redirect(w, r, withNotice(back, s.notices.add(result)), http.StatusSeeOther)
}

func (s *Store) reverse(ctx context.Context, n notice) ([]string, error) {
	if n.undo != "note" {
		changed, _, err := s.apply(ctx, n.ids, n.undo, nil)
		return changed, err
	}
	i, err := s.Get(n.ids[0])
	if err != nil || i.Status == "deleted" || i.Note != "" {
		return nil, err
	}
	_, err = s.SetNote(ctx, i.ID, n.note)
	return n.ids, err
}

// writeNotice shows the message, with Undo when the action has one.
func writeNotice(buf *bytes.Buffer, n notice, back string) {
	buf.WriteString(`<div class="notice" tabindex="-1"><p role="status">`)
	writeEscapedHTML(buf, n.text)
	buf.WriteString(`</p>`)
	if n.undo != "" {
		buf.WriteString(`<form method="post" action="/library/undo">`)
		writeBack(buf, back)
		buf.WriteString(`<input type="hidden" name="notice" value="`)
		writeEscapedHTML(buf, n.key)
		buf.WriteString(`"><button>Undo</button></form>`)
	}
	buf.WriteString(`<a class="dismiss" href="`)
	writeEscapedHTML(buf, back)
	buf.WriteString(`" aria-label="Dismiss message"><svg aria-hidden="true"><use href="#x"/></svg></a></div>`)
}
