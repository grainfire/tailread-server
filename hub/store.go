package hub

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	_ "modernc.org/sqlite"
)

type Store struct {
	db    *sql.DB
	rdb   *sql.DB
	blobs string

	stmts storeStmts

	itemsVer  atomic.Uint64
	posVer    atomic.Uint64
	lastCount atomic.Int64

	rendered  *renderCache
	libCache  *libraryCache
	manCache  *manifestCache
	figCache  *figureCache

	notices noticeList
	places  placeCache
}

type storeStmts struct {
	get          *sql.Stmt
	getWithPos   *sql.Stmt
	byRequest    *sql.Stmt
	list         *sql.Stmt
	listStatus   *sql.Stmt
	statusCounts *sql.Stmt
	figure       *sql.Stmt
	figureExists *sql.Stmt
	bodyDigest   *sql.Stmt
	search       *sql.Stmt

	setStatus   *sql.Stmt
	setPosition *sql.Stmt
	insertItem  *sql.Stmt
	insertFig   *sql.Stmt
	insertIllus *sql.Stmt
	insertFTS   *sql.Stmt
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
	base := url.URL{Scheme: "file", Path: filepath.Join(dir, "tailread.db")}
	writerDSN := base
	writerDSN.RawQuery = "_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=temp_store(MEMORY)&_pragma=cache_size(-2000)"
	db, err := sql.Open("sqlite", writerDSN.String())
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
	s := &Store{
		db:       db,
		blobs:    blobs,
		rendered: newRenderCache(64, 2<<20),
		libCache: newLibraryCache(),
		manCache: newManifestCache(),
		figCache: newFigureCache(16, 4<<20),
	}
	err = s.initLibrary()
	if err == nil {
		err = s.migrateLabels()
	}
	if err == nil {
		err = s.migrateHighlights()
	}
	if err != nil {
		db.Close()
		return nil, err
	}
	readerDSN := base
	readerDSN.RawQuery = "_pragma=busy_timeout(5000)&_pragma=query_only(ON)&_pragma=temp_store(MEMORY)&_pragma=cache_size(-2000)"
	rdb, err := sql.Open("sqlite", readerDSN.String())
	if err != nil {
		db.Close()
		return nil, err
	}
	readers := min(4, max(2, runtime.GOMAXPROCS(0)))
	rdb.SetMaxOpenConns(readers)
	rdb.SetMaxIdleConns(2)
	s.rdb = rdb
	if err := s.prepareStatements(); err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) prepareStatements() error {
	prep := func(db *sql.DB, dst **sql.Stmt, query string) error {
		st, err := db.Prepare(query)
		if err != nil {
			return err
		}
		*dst = st
		return nil
	}
	for _, spec := range []struct {
		db    *sql.DB
		dst   **sql.Stmt
		query string
	}{
		{s.rdb, &s.stmts.get, "SELECT " + columns + " FROM items WHERE id=?"},
		{s.rdb, &s.stmts.getWithPos, "SELECT " + columns + ", COALESCE(positions.progress, 0) FROM items LEFT JOIN positions USING(id) WHERE items.id=?"},
		{s.rdb, &s.stmts.byRequest, "SELECT " + columns + " FROM items WHERE request_id=?"},
		{s.rdb, &s.stmts.list, "SELECT " + columns + " FROM items ORDER BY rowid DESC"},
		{s.rdb, &s.stmts.listStatus, "SELECT items.id,kind,title,coalesce(source_url,''),coalesce(source_agent,''),coalesce(note,''),created_at,coalesce(progress,0) FROM items LEFT JOIN positions USING(id) WHERE status=? ORDER BY items.rowid DESC"},
		{s.rdb, &s.stmts.statusCounts, "SELECT status, count(*) FROM items WHERE status IN ('inbox','archived') GROUP BY status"},
		{s.rdb, &s.stmts.figure, "SELECT media,data FROM figures JOIN illustrations USING(hash) WHERE hash=? LIMIT 1"},
		{s.rdb, &s.stmts.figureExists, "SELECT 1 FROM illustrations WHERE hash=? LIMIT 1"},
		{s.rdb, &s.stmts.bodyDigest, "SELECT body_sha256 FROM items WHERE id=? AND status!='deleted' AND body_sha256 IS NOT NULL"},
		{s.db, &s.stmts.setStatus, "UPDATE items SET status=?, updated_at=? WHERE id=? AND status!='deleted' AND status!=? RETURNING " + columns},
		{s.db, &s.stmts.setPosition, "INSERT INTO positions(id,progress) SELECT id,? FROM items WHERE id=? AND status!='deleted' AND kind='article' ON CONFLICT(id) DO UPDATE SET progress=excluded.progress WHERE progress!=excluded.progress"},
		{s.db, &s.stmts.insertItem, `INSERT INTO items
 (id,kind,title,source_url,source_agent,note,status,body_sha256,body_bytes,request_id,created_at,updated_at)
 VALUES(?,?,?,NULLIF(?,''),NULLIF(?,''),NULLIF(?,''),'inbox',NULLIF(?,''),?,NULLIF(?,''),?,?)
 ON CONFLICT(request_id) DO NOTHING RETURNING rowid,` + columns},
		{s.db, &s.stmts.insertFig, "INSERT OR IGNORE INTO figures VALUES(?,?,?)"},
		{s.db, &s.stmts.insertIllus, "INSERT INTO illustrations VALUES(?,?)"},
		{s.db, &s.stmts.insertFTS, "INSERT INTO library_fts(rowid,item_id,metadata,body) VALUES(?,?,?,?)"},
		{s.rdb, &s.stmts.search, "SELECT items.id,kind,title,coalesce(source_url,''),coalesce(source_agent,''),coalesce(note,''),created_at,coalesce(progress,0),library_fts.body FROM library_fts JOIN items ON items.rowid=library_fts.rowid LEFT JOIN positions USING(id) WHERE items.status=? AND library_fts MATCH ? ORDER BY library_fts.rowid DESC"},
	} {
		if err := prep(spec.db, spec.dst, spec.query); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) Close() error {
	var firstErr error
	closeStmt := func(st *sql.Stmt) {
		if st != nil {
			if err := st.Close(); err != nil && firstErr == nil {
				firstErr = err
			}
		}
	}
	closeStmt(s.stmts.get)
	closeStmt(s.stmts.getWithPos)
	closeStmt(s.stmts.byRequest)
	closeStmt(s.stmts.list)
	closeStmt(s.stmts.listStatus)
	closeStmt(s.stmts.statusCounts)
	closeStmt(s.stmts.figure)
	closeStmt(s.stmts.figureExists)
	closeStmt(s.stmts.bodyDigest)
	closeStmt(s.stmts.search)
	closeStmt(s.stmts.setStatus)
	closeStmt(s.stmts.setPosition)
	closeStmt(s.stmts.insertItem)
	closeStmt(s.stmts.insertFig)
	closeStmt(s.stmts.insertIllus)
	closeStmt(s.stmts.insertFTS)
	if s.rdb != nil {
		if err := s.rdb.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if s.db != nil {
		if err := s.db.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

const columns = `id,kind,title,COALESCE(source_url,''),COALESCE(source_agent,''),COALESCE(note,''),
 status,COALESCE(body_sha256,''),body_bytes,COALESCE(request_id,''),created_at,updated_at`

func scanItem(row interface{ Scan(...any) error }) (Item, error) {
	var i Item
	err := row.Scan(&i.ID, &i.Kind, &i.Title, &i.SourceURL, &i.SourceAgent, &i.Note,
		&i.Status, &i.BodySHA256, &i.BodyBytes, &i.RequestID, &i.CreatedAt, &i.UpdatedAt)
	return i, err
}

func (s *Store) Get(id string) (Item, error) {
	return s.labeled1(scanItem(s.stmts.get.QueryRow(id)))
}

// labeled1 adds tags and the favorite flag to an item read without them.
func (s *Store) labeled1(i Item, err error) (Item, error) {
	if err != nil {
		return i, err
	}
	return i, s.label(context.Background(), s.rdb, &i)
}

func (s *Store) getWithPosition(id string) (Item, int, error) {
	var i Item
	var pos int
	err := s.stmts.getWithPos.QueryRow(id).Scan(&i.ID, &i.Kind, &i.Title, &i.SourceURL, &i.SourceAgent, &i.Note,
		&i.Status, &i.BodySHA256, &i.BodyBytes, &i.RequestID, &i.CreatedAt, &i.UpdatedAt, &pos)
	i, err = s.labeled1(i, err)
	return i, pos, err
}

func (s *Store) ByRequest(key string) (Item, error) {
	return s.labeled1(scanItem(s.stmts.byRequest.QueryRow(key)))
}

func (s *Store) List() ([]Item, error) {
	var rows *sql.Rows
	var err error
	if s.stmts.list != nil {
		rows, err = s.stmts.list.Query()
	} else {
		rows, err = s.db.Query("SELECT " + columns + " FROM items ORDER BY rowid DESC")
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]Item, 0, max(0, int(s.lastCount.Load())))
	for rows.Next() {
		i, err := scanItem(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, i)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	l, err := s.allLabels(context.Background())
	if err != nil {
		return nil, err
	}
	for k := range items {
		l.apply(&items[k])
	}
	s.lastCount.Store(int64(len(items)))
	return items, nil
}

func (s *Store) Put(i Item, body []byte) (Item, error) {
	return s.put(i, body, nil)
}
func (s *Store) put(i Item, body []byte, images figures) (Item, error) {
	tags, err := normalizeTags(i.Tags)
	if err != nil {
		return Item{}, err
	}
	if i.RequestID != "" {
		if old, err := s.ByRequest(i.RequestID); err == nil {
			return old, nil
		} else if !errors.Is(err, sql.ErrNoRows) {
			return Item{}, err
		}
	}
	var digest string
	if len(body) > 0 {
		hash := sha256.Sum256(body)
		digest = hex.EncodeToString(hash[:])
		// Publish content-addressed blob before taking the SQLite write lock.
		if err := s.publish(digest, body); err != nil {
			return Item{}, err
		}
	}
	indexed := searchable(i, body)
	tx, err := s.db.Begin()
	if err != nil {
		return Item{}, err
	}
	defer tx.Rollback()
	now := time.Now().UTC().Format(time.RFC3339Nano)
	var rowID int64
	var stored Item
	err = tx.Stmt(s.stmts.insertItem).QueryRow(
		uuid.NewString(), i.Kind, i.Title, i.SourceURL, i.SourceAgent, i.Note, digest, len(body), i.RequestID, now, now).Scan(
		&rowID, &stored.ID, &stored.Kind, &stored.Title, &stored.SourceURL, &stored.SourceAgent, &stored.Note,
		&stored.Status, &stored.BodySHA256, &stored.BodyBytes, &stored.RequestID, &stored.CreatedAt, &stored.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		tx.Rollback()
		return s.ByRequest(i.RequestID)
	}
	if err != nil {
		return Item{}, err
	}
	for _, t := range tags {
		if _, err := tx.Exec("INSERT INTO item_tags(id,tag) VALUES(?,?)", stored.ID, t); err != nil {
			return Item{}, err
		}
	}
	stored.Tags = tags
	if len(images) > 0 {
		insertFig := tx.Stmt(s.stmts.insertFig)
		insertIllus := tx.Stmt(s.stmts.insertIllus)
		for hash, data := range images {
			if _, err := insertFig.Exec(hash, http.DetectContentType(data), data); err != nil {
				return Item{}, err
			}
			if _, err := insertIllus.Exec(stored.ID, hash); err != nil {
				return Item{}, err
			}
		}
	}
	if err := s.indexItemStmt(tx, rowID, stored, indexed); err != nil {
		return Item{}, err
	}
	if err := tx.Commit(); err != nil {
		return Item{}, err
	}
	s.itemsVer.Add(1)
	return stored, nil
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
	i, err := scanItem(s.stmts.setStatus.QueryRow(
		status, time.Now().UTC().Format(time.RFC3339Nano), id, status))
	if errors.Is(err, sql.ErrNoRows) {
		return s.Get(id)
	}
	if err == nil {
		s.itemsVer.Add(1)
		if status == "deleted" && s.figCache != nil {
			s.figCache.clear()
		}
	}
	return s.labeled1(i, err)
}

func validHexDigest(digest string) bool {
	if len(digest) != 64 {
		return false
	}
	for i := range len(digest) {
		c := digest[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

func (s *Store) blobPath(digest string) (string, error) {
	if !validHexDigest(digest) {
		return "", errors.New("invalid blob digest")
	}
	return filepath.Join(s.blobs, digest), nil
}

func (s *Store) openBlob(digest string) (*os.File, error) {
	path, err := s.blobPath(digest)
	if err != nil {
		return nil, err
	}
	return os.Open(path)
}

func (s *Store) Body(i Item) (*os.File, error) {
	var digest string
	err := s.stmts.bodyDigest.QueryRow(i.ID).Scan(&digest)
	if err != nil {
		return nil, err
	}
	return s.openBlob(digest)
}
