package hub

import (
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"reflect"
	"testing"
)

func TestStoreReplayAndRestart(t *testing.T) {
	dir := t.TempDir() + "/test ?#"
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	body := []byte("# Article")
	i, err := s.Put(Item{Kind: "article", Title: "First", RequestID: "once"}, body)
	if err != nil {
		t.Fatal(err)
	}
	if i.Status != "inbox" || i.BodySHA256 != fmt.Sprintf("%x", sha256.Sum256(body)) || i.BodyBytes != int64(len(body)) {
		t.Fatal(i)
	}
	duplicate, err := s.Put(Item{Kind: "article", Title: "Second"}, body)
	if err != nil {
		t.Fatal(err)
	}
	link, err := s.Put(Item{Kind: "link", Title: "Third"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Body(link); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	archived, err := s.SetStatus(i.ID, "archived")
	if err != nil || archived.Status != "archived" {
		t.Fatal(archived, err)
	}
	if replay, err := s.SetStatus(i.ID, "archived"); err != nil || !reflect.DeepEqual(replay, archived) {
		t.Fatal(replay, err)
	}
	if restored, err := s.SetStatus(i.ID, "inbox"); err != nil || restored.Status != "inbox" {
		t.Fatal(restored, err)
	}
	deleted, err := s.SetStatus(i.ID, "deleted")
	if err != nil || deleted.Status != "deleted" {
		t.Fatal(deleted, err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if replay, err := s.Put(Item{Kind: "link", RequestID: "once"}, nil); err != nil || !reflect.DeepEqual(replay, deleted) {
		t.Fatal(replay, err)
	}
	for _, state := range []string{"archived", "inbox", "deleted"} {
		if replay, err := s.SetStatus(i.ID, state); err != nil || !reflect.DeepEqual(replay, deleted) {
			t.Fatal(replay, err)
		}
	}
	if _, err := s.Body(i); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	f, err := s.Body(duplicate)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if data, err := io.ReadAll(f); err != nil || string(data) != string(body) {
		t.Fatal(data, err)
	}
	rows, err := s.List()
	if err != nil || len(rows) != 3 || !reflect.DeepEqual(rows[0], link) || !reflect.DeepEqual(rows[1], duplicate) || !reflect.DeepEqual(rows[2], deleted) {
		t.Fatal(rows, err)
	}
}

func TestConcurrentRetries(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	const n = 12
	results := make(chan Item, n)
	for j := range n {
		go func() {
			i, err := s.Put(Item{Kind: "article", RequestID: "same"}, []byte(fmt.Sprint(j)))
			if err != nil {
				t.Error(err)
			}
			results <- i
		}()
	}
	first := <-results
	for range n - 1 {
		if other := <-results; !reflect.DeepEqual(other, first) {
			t.Errorf("%+v != %+v", other, first)
		}
	}
	if got, err := s.ByRequest("same"); err != nil || !reflect.DeepEqual(got, first) {
		t.Fatal(got, err)
	}
}
