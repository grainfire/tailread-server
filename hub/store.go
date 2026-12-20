package hub

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"github.com/google/uuid"
	_ "modernc.org/sqlite"
)

type Store struct {
	db    *sql.DB
	blobs string
}

func Open(dir string) (*Store, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	blobs := filepath.Join(dir, "blobs")
	if err := os.MkdirAll(blobs, 0700); err != nil {
		return nil, err
	}
	path := url.URL{Scheme: "file", Path: filepath.Join(dir, "tailread.db")}
	db, err := sql.Open("sqlite", path.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`CREATE TABLE IF NOT EXISTS items (
 id TEXT PRIMARY KEY,
 kind TEXT NOT NULL CHECK(kind IN ('article','pdf','link')),
 title TEXT NOT NULL,
 source_url TEXT, source_agent TEXT, note TEXT,
 status TEXT NOT NULL CHECK(status IN ('inbox','archived','deleted')),
 body_sha256 TEXT, body_bytes INTEGER NOT NULL,
 request_id TEXT UNIQUE,
 created_at TEXT NOT NULL, updated_at TEXT NOT NULL,
 CHECK((kind='link' AND body_sha256 IS NULL AND body_bytes=0)
 OR (kind!='link' AND body_sha256 IS NOT NULL AND body_bytes>0))
 )`)
	if err != nil {
		db.Close()
		return nil, err
	}
	s := &Store{db, blobs}
	if err := s.initLibrary(); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error { return s.db.Close() }

const columns = `id,kind,title,COALESCE(source_url,''),COALESCE(source_agent,''),COALESCE(note,''),
 status,COALESCE(body_sha256,''),body_bytes,COALESCE(request_id,''),created_at,updated_at`

func scanItem(row interface{ Scan(...any) error }) (Item, error) {
	var i Item
	err := row.Scan(&i.ID, &i.Kind, &i.Title, &i.SourceURL, &i.SourceAgent, &i.Note,
		&i.Status, &i.BodySHA256, &i.BodyBytes, &i.RequestID, &i.CreatedAt, &i.UpdatedAt)
	return i, err
}

func (s *Store) Get(id string) (Item, error) {
	return scanItem(s.db.QueryRow("SELECT "+columns+" FROM items WHERE id=?", id))
}

func (s *Store) ByRequest(key string) (Item, error) {
	return scanItem(s.db.QueryRow("SELECT "+columns+" FROM items WHERE request_id=?", key))
}

func (s *Store) List() ([]Item, error) {
	rows, err := s.db.Query("SELECT " + columns + " FROM items ORDER BY rowid DESC")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []Item{}
	for rows.Next() {
		i, err := scanItem(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, i)
	}
	return items, rows.Err()
}

func (s *Store) Put(i Item, body []byte) (Item, error) {
	return s.put(i, body, nil)
}
func (s *Store) put(i Item, body []byte, images figures) (Item, error) {
	var digest string
	if len(body) > 0 {
		hash := sha256.Sum256(body)
		digest = hex.EncodeToString(hash[:])
	}
	indexed := searchable(i, body)
	tx, err := s.db.Begin()
	if err != nil {
		return Item{}, err
	}
	defer tx.Rollback()
	now := time.Now().UTC().Format(time.RFC3339Nano)
	stored, err := scanItem(tx.QueryRow(`INSERT INTO items
 (id,kind,title,source_url,source_agent,note,status,body_sha256,body_bytes,request_id,created_at,updated_at)
 VALUES(?,?,?,NULLIF(?,''),NULLIF(?,''),NULLIF(?,''),'inbox',NULLIF(?,''),?,NULLIF(?,''),?,?)
 ON CONFLICT(request_id) DO NOTHING RETURNING `+columns,
		uuid.NewString(), i.Kind, i.Title, i.SourceURL, i.SourceAgent, i.Note, digest, len(body), i.RequestID, now, now))
	if errors.Is(err, sql.ErrNoRows) {
		return scanItem(tx.QueryRow("SELECT "+columns+" FROM items WHERE request_id=?", i.RequestID))
	}
	if err != nil {
		return Item{}, err
	}
	if digest != "" {
		if err := s.publish(digest, body); err != nil {
			return Item{}, err
		}
	}
	for hash, data := range images {
		if _, err := tx.Exec("INSERT OR IGNORE INTO figures VALUES(?,?,?)", hash, http.DetectContentType(data), data); err != nil {
			return Item{}, err
		}
		if _, err := tx.Exec("INSERT INTO illustrations VALUES(?,?)", stored.ID, hash); err != nil {
			return Item{}, err
		}
	}
	if err := indexItem(tx, stored, indexed); err != nil {
		return Item{}, err
	}
	return stored, tx.Commit()
}

func (s *Store) publish(digest string, body []byte) error {
	path := filepath.Join(s.blobs, digest)
	if _, err := os.Stat(path); err == nil {
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	file, err := os.CreateTemp(s.blobs, ".pending-")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if _, err = file.Write(body); err == nil {
		err = file.Sync()
	}
	closeErr := file.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if err := os.Rename(file.Name(), path); err != nil {
		return err
	}
	dir, err := os.Open(s.blobs)
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

func (s *Store) SetStatus(id, status string) (Item, error) {
	i, err := scanItem(s.db.QueryRow(`UPDATE items SET status=?, updated_at=?
 WHERE id=? AND status!='deleted' AND status!=? RETURNING `+columns,
		status, time.Now().UTC().Format(time.RFC3339Nano), id, status))
	if errors.Is(err, sql.ErrNoRows) {
		return s.Get(id)
	}
	return i, err
}

func (s *Store) Body(i Item) (*os.File, error) {
	var digest string
	err := s.db.QueryRow(`SELECT body_sha256 FROM items
	 WHERE id=? AND status!='deleted' AND body_sha256 IS NOT NULL`, i.ID).Scan(&digest)
	if err != nil {
		return nil, err
	}
	if len(digest) != 64 {
		return nil, errors.New("invalid blob digest")
	}
	if _, err := hex.DecodeString(digest); err != nil {
		return nil, err
	}
	return os.Open(filepath.Join(s.blobs, digest))
}
