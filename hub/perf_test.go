package hub

import (
	"database/sql"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
)

func TestUpgradeV1ToV2Library(t *testing.T) {
	dir := t.TempDir()
	dbPath := url.URL{Scheme: "file", Path: filepath.Join(dir, "tailread.db")}
	db, err := sql.Open("sqlite", dbPath.String())
	if err != nil {
		t.Fatal(err)
	}
	// Construct a legacy v1 schema with misaligned library_fts rowids (e.g., deleted item rowid 1,
	// inbox item rowid 2 with FTS rowid 1, archived item rowid 3 with FTS rowid 2).
	_, err = db.Exec(`
		CREATE TABLE items (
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
		);
		CREATE INDEX by_status ON items(status);
		CREATE TABLE positions(id TEXT PRIMARY KEY, progress INTEGER NOT NULL);
		CREATE VIRTUAL TABLE library_fts USING fts5(item_id UNINDEXED, metadata, body);
		CREATE TABLE figures(hash TEXT PRIMARY KEY, media TEXT, data BLOB);
		CREATE TABLE illustrations(id TEXT, hash TEXT, PRIMARY KEY(hash,id));
		CREATE TRIGGER remove_search AFTER UPDATE OF status ON items WHEN new.status='deleted' BEGIN
			DELETE FROM library_fts WHERE item_id=new.id;
			DELETE FROM positions WHERE id=new.id;
			DELETE FROM illustrations WHERE id=new.id;
		END;
		INSERT INTO items VALUES('id-del','link','Gone',NULL,NULL,NULL,'deleted',NULL,0,NULL,'2026-01-01T00:00:00Z','2026-01-01T00:00:00Z');
		INSERT INTO items VALUES('id-inbox','article','Optics Note','https://optics.example.org/a','cli','Review','inbox','0000000000000000000000000000000000000000000000000000000000000001',10,NULL,'2026-01-02T00:00:00Z','2026-01-02T00:00:00Z');
		INSERT INTO items VALUES('id-arch','article','Botany Note','https://botany.example.org/b','cli',NULL,'archived','0000000000000000000000000000000000000000000000000000000000000002',10,NULL,'2026-01-03T00:00:00Z','2026-01-03T00:00:00Z');
		INSERT INTO library_fts(item_id,metadata,body) VALUES('id-inbox','Optics Note Review','Measuring café refraction with CO<sub>2</sub> and [link](<https://optics.example.org/ref>).');
		INSERT INTO library_fts(item_id,metadata,body) VALUES('id-arch','Botany Note','Archived xylem observation.');
		PRAGMA user_version=1;
	`)
	if err != nil {
		db.Close()
		t.Fatal(err)
	}
	db.Close()

	// Opening with current Store must upgrade safely to user_version=2.
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	var ver int
	if err := s.db.QueryRow("PRAGMA user_version").Scan(&ver); err != nil || ver != 2 {
		t.Fatalf("expected user_version=2, got %d (%v)", ver, err)
	}

	h := Handler(s, "")
	get := func(path string) string {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "http://localhost"+path, nil))
		if w.Code != 200 {
			t.Fatalf("%s: status %d: %s", path, w.Code, w.Body.String())
		}
		return w.Body.String()
	}

	// Body match + Unicode + preview cleanup.
	out := get("/library?q=refract")
	if !strings.Contains(out, "/read/id-inbox") || !strings.Contains(out, "<mark>refraction</mark>") {
		t.Fatalf("missing upgraded inbox match: %s", out)
	}
	if strings.Contains(out, "<sub>") || strings.Contains(out, "(<https://") {
		t.Fatalf("markup not cleaned in excerpt: %s", out)
	}
	// Non-ASCII term match.
	outCafe := get("/library?q=café")
	if !strings.Contains(outCafe, "<mark>café</mark>") {
		t.Fatalf("missing non-ASCII match: %s", outCafe)
	}
	// Metadata-only match has item but no false excerpt.
	outMeta := get("/library?q=Review")
	if !strings.Contains(outMeta, "/read/id-inbox") || strings.Contains(outMeta, `class="excerpt"`) {
		t.Fatalf("unexpected metadata-only excerpt: %s", outMeta)
	}
	// Archived match.
	outArch := get("/library?view=archived&q=xylem")
	if !strings.Contains(outArch, "/read/id-arch") || !strings.Contains(outArch, "<mark>xylem</mark>") {
		t.Fatalf("missing upgraded archived match: %s", outArch)
	}
	// Deletion removes upgraded item from FTS via rowid trigger.
	if _, err := s.SetStatus("id-inbox", "deleted"); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(get("/library?q=refract"), "/read/id-inbox") {
		t.Fatal("deleted upgraded item still matched search")
	}
}
