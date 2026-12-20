package hub

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math/rand/v2"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
)

var (
	benchDomains = []string{
		"optics.example.org", "botany.example.net", "geology.example.com",
		"signals.example.org", "materials.example.net", "acoustics.example.com",
		"structures.example.org", "navigation.example.net", "cartography.example.com",
		"thermodynamics.example.org", "hydrology.example.net", "metallurgy.example.com",
	}
	benchCommonWords = []string{
		"system", "method", "measurement", "analysis", "structure", "surface",
		"process", "model", "section", "material", "sample", "result",
		"observer", "experiment", "network", "protocol", "storage", "signal",
	}
	benchTopicWords = []string{
		"astrolabe", "basalt", "caliper", "diaphragm", "estuary", "feldspar",
		"gantry", "heliostat", "isobar", "junction", "kiln", "laminate",
		"meridian", "nozzle", "oscillator", "pendulum", "quartzite", "refraction",
		"sextant", "turbine", "umbel", "vernier", "waveguide", "xylem",
		"yardarm", "zeolite", "alembic", "baffle", "cantilever", "derrick",
	}
	benchRareWords = []string{
		"zephyrite", "quasiprism", "chromolith", "thalassometer", "pyroclastix",
		"barocline", "stratosonde", "magnetolith", "heliographon", "cryoflux",
	}
)

// syntheticFixture holds a prebuilt synthetic library directory and sample IDs/hashes.
type syntheticFixture struct {
	dir        string
	articleIDs []string
	pdfIDs     []string
	figureHash string
}

var (
	fixtureMu sync.Mutex
	fixtures  = map[int]*syntheticFixture{}
)

func TestMain(m *testing.M) {
	code := m.Run()
	fixtureMu.Lock()
	for _, f := range fixtures {
		os.RemoveAll(f.dir)
	}
	fixtureMu.Unlock()
	os.Exit(code)
}

func getFixture(b *testing.B, count int) *syntheticFixture {
	b.Helper()
	fixtureMu.Lock()
	defer fixtureMu.Unlock()
	if f, ok := fixtures[count]; ok {
		return f
	}
	dir, err := os.MkdirTemp("", fmt.Sprintf("tailread-bench-%d-", count))
	if err != nil {
		b.Fatal(err)
	}
	f := populateSyntheticLibrary(b, dir, count)
	fixtures[count] = f
	return f
}

func syntheticMarkdown(rng *rand.Rand, idx int, figHash string) []byte {
	var sb strings.Builder
	sb.Grow(8192)
	topicA := benchTopicWords[idx%len(benchTopicWords)]
	topicB := benchTopicWords[(idx*7+3)%len(benchTopicWords)]
	sb.WriteString("# Survey of ")
	sb.WriteString(topicA)
	sb.WriteString(" and ")
	sb.WriteString(topicB)
	sb.WriteString(" #")
	sb.WriteString(strconv.Itoa(idx))
	sb.WriteString("\n\n")

	if idx%200 == 0 {
		rare := benchRareWords[(idx/200)%len(benchRareWords)]
		sb.WriteString("Special finding involving ")
		sb.WriteString(rare)
		sb.WriteString(" under laboratory conditions.\n\n")
	}

	for s := range 5 {
		sb.WriteString("## Section ")
		sb.WriteString(strconv.Itoa(s + 1))
		sb.WriteString(": ")
		sb.WriteString(benchTopicWords[(idx+s*5)%len(benchTopicWords)])
		sb.WriteString("\n\n")
		for p := range 3 {
			sb.WriteString("In this study of ")
			sb.WriteString(topicA)
			sb.WriteString(", the ")
			sb.WriteString(benchCommonWords[(idx+p+s)%len(benchCommonWords)])
			sb.WriteString(" exhibits measurable H<sub>2</sub>O and 10<sup>3</sup> scaling across ")
			sb.WriteString("[reference ")
			sb.WriteString(strconv.Itoa(p + 1))
			sb.WriteString("](<https://")
			sb.WriteString(benchDomains[(idx+s)%len(benchDomains)])
			sb.WriteString("/doc/")
			sb.WriteString(strconv.Itoa(idx))
			sb.WriteString(">). ")
			for w := range 22 {
				sb.WriteString(benchCommonWords[(idx+w+p*3+s*5)%len(benchCommonWords)])
				sb.WriteByte(' ')
				if w%7 == 0 {
					sb.WriteString(benchTopicWords[rng.IntN(len(benchTopicWords))])
					sb.WriteByte(' ')
				}
			}
			sb.WriteString("Observed values stayed within nominal bounds.\n\n")
		}
		if s == 1 {
			sb.WriteString("| Parameter | Baseline | Trial |\n| --- | --- | --- |\n")
			sb.WriteString("| Density | 1.42 | 1.58 |\n| Flux | 240 | 310 |\n| Ratio | 0.84 | 0.91 |\n\n")
		}
		if s == 2 && figHash != "" {
			sb.WriteString("![Measured curve](/figures/")
			sb.WriteString(figHash)
			sb.WriteString(")\n\n")
		}
		if s == 3 {
			sb.WriteString("```go\nfunc calibrate(v float64) float64 {\n\treturn v*1.04 + 0.12\n}\n```\n\n")
		}
	}
	return []byte(sb.String())
}

func syntheticPNG(size int) []byte {
	// Minimal PNG header + deterministic padding bytes so http.DetectContentType returns image/png.
	buf := make([]byte, size)
	copy(buf, []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR"))
	for i := 24; i < len(buf); i++ {
		buf[i] = byte((i*31 + 17) & 0xff)
	}
	return buf
}

func syntheticHTMLPage(figURLs []string) string {
	var sb strings.Builder
	sb.Grow(48 * 1024)
	sb.WriteString("<!doctype html><html><head><meta charset='utf-8'><title>Field Notes on Optical Instruments - Optics Journal</title></head><body><header><nav><a href='/'>Home</a><a href='/archive'>Archive</a></nav></header><main><article><h1>Field Notes on Optical Instruments</h1>")
	for s := range 10 {
		fmt.Fprintf(&sb, "<h2>Chapter %d: Calibration and Drift</h2>", s+1)
		for p := range 4 {
			sb.WriteString("<p>Careful measurement of refractive index across glass prisms requires thermal stability and repeatable alignment. ")
			sb.WriteString("Using CO<sub>2</sub> purging at 10<sup>3</sup> Pa with <code>align_stage()</code> keeps systematic drift low. ")
			fmt.Fprintf(&sb, "See <a href='/papers/%d-%d'>section %d.%d</a> for full derivations and error bars across all trials.</p>", s, p, s+1, p+1)
		}
		if s == 2 {
			sb.WriteString("<table><caption>Calibration Runs</caption><tr><th>Run</th><th>Angle</th><th>Residual</th></tr><tr><td>1</td><td>42.1</td><td>0.003</td></tr><tr><td>2</td><td>42.2</td><td>0.002</td></tr></table>")
		}
		if s < len(figURLs) {
			fmt.Fprintf(&sb, "<figure><img src='%s' alt='Instrument plot %d'><figcaption>Figure %d: drift over time.</figcaption></figure>", figURLs[s], s+1, s+1)
		}
	}
	sb.WriteString("</article></main><footer><p>Copyright Example Press</p></footer></body></html>")
	return sb.String()
}

func syntheticPDF() []byte {
	// Valid minimal single-page PDF with real searchable text stream.
	var buf bytes.Buffer
	var offsets []int
	writeObj := func(id int, body string) {
		offsets = append(offsets, buf.Len())
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", id, body)
	}
	buf.WriteString("%PDF-1.4\n")
	writeObj(1, "<< /Type /Catalog /Pages 2 0 R >>")
	writeObj(2, "<< /Type /Pages /Kids [3 0 R] /Count 1 >>")
	writeObj(3, "<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents 4 0 R /Resources << /Font << /F1 5 0 R >> >> >>")
	stream := "BT /F1 12 Tf 72 720 Td (Synthetic PDF report on quartz waveguides and thermal calibration.) Tj ET"
	writeObj(4, fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(stream), stream))
	writeObj(5, "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>")
	xref := buf.Len()
	fmt.Fprintf(&buf, "xref\n0 %d\n0000000000 65535 f \n", len(offsets)+1)
	for _, off := range offsets {
		fmt.Fprintf(&buf, "%010d 00000 n \n", off)
	}
	fmt.Fprintf(&buf, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(offsets)+1, xref)
	return buf.Bytes()
}

func populateSyntheticLibrary(b *testing.B, dir string, count int) *syntheticFixture {
	b.Helper()
	s, err := Open(dir)
	if err != nil {
		b.Fatal(err)
	}
	defer s.Close()

	rng := rand.New(rand.NewPCG(42, uint64(count)))
	figData := syntheticPNG(96 * 1024)
	figHashSum := sha256.Sum256(figData)
	figHash := hex.EncodeToString(figHashSum[:])

	pdfBytes := syntheticPDF()
	pdfHashSum := sha256.Sum256(pdfBytes)
	pdfHash := hex.EncodeToString(pdfHashSum[:])
	if err := os.WriteFile(filepath.Join(s.blobs, pdfHash), pdfBytes, 0600); err != nil {
		b.Fatal(err)
	}

	tx, err := s.db.Begin()
	if err != nil {
		b.Fatal(err)
	}
	defer tx.Rollback()

	if _, err := tx.Exec("INSERT OR IGNORE INTO figures(hash,media,data) VALUES(?,?,?)", figHash, "image/png", figData); err != nil {
		b.Fatal(err)
	}

	insertItem, err := tx.Prepare(`INSERT INTO items
		(id,kind,title,source_url,source_agent,note,status,body_sha256,body_bytes,request_id,created_at,updated_at)
		VALUES(?,?,?,NULLIF(?,''),NULLIF(?,''),NULLIF(?,''),?,NULLIF(?,''),?,NULLIF(?,''),?,?)`)
	if err != nil {
		b.Fatal(err)
	}
	defer insertItem.Close()

	insertFTS, err := tx.Prepare("INSERT INTO library_fts(rowid,item_id,metadata,body) VALUES(?,?,?,?)")
	if err != nil {
		b.Fatal(err)
	}
	defer insertFTS.Close()

	insertPos, err := tx.Prepare("INSERT INTO positions(id,progress) VALUES(?,?)")
	if err != nil {
		b.Fatal(err)
	}
	defer insertPos.Close()

	insertIllus, err := tx.Prepare("INSERT OR IGNORE INTO illustrations(id,hash) VALUES(?,?)")
	if err != nil {
		b.Fatal(err)
	}
	defer insertIllus.Close()

	fx := &syntheticFixture{dir: dir, figureHash: figHash}
	baseTime := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)

	// Reuse a pool of 250 distinct article blob files on disk while keeping unique FTS text per item
	// so disk usage stays modest while every article body is realistic (~8 KB).
	var cachedBodies [][]byte
	var cachedHashes []string
	const blobPool = 250
	for i := range blobPool {
		body := syntheticMarkdown(rng, i, figHash)
		sum := sha256.Sum256(body)
		h := hex.EncodeToString(sum[:])
		if err := os.WriteFile(filepath.Join(s.blobs, h), body, 0600); err != nil {
			b.Fatal(err)
		}
		cachedBodies = append(cachedBodies, body)
		cachedHashes = append(cachedHashes, h)
	}

	for i := range count {
		id := uuid.NewString()
		ts := baseTime.Add(time.Duration(i) * time.Minute).Format(time.RFC3339Nano)
		status := "inbox"
		if r := i % 20; r >= 12 && r < 19 {
			status = "archived"
		} else if r == 19 {
			status = "deleted"
		}
		kind := "article"
		if i%10 == 8 {
			kind = "pdf"
		} else if i%10 == 9 {
			kind = "link"
		}
		domain := benchDomains[i%len(benchDomains)]
		topic := benchTopicWords[i%len(benchTopicWords)]
		title := fmt.Sprintf("Field report %d on %s behavior - %s", i, topic, strings.Split(domain, ".")[0])
		sourceURL := fmt.Sprintf("https://%s/articles/%d", domain, i)
		agent := ""
		if i%2 == 0 {
			agent = "agent-cli"
		}
		note := ""
		if i%3 == 0 {
			note = fmt.Sprintf("Key notes on %s measurements for review %d.", topic, i)
		}

		var digest string
		var bodyBytes int
		var ftsBody string

		switch kind {
		case "article":
			idx := i % blobPool
			digest = cachedHashes[idx]
			bodyBytes = len(cachedBodies[idx])
			// Vary FTS body slightly so rare terms appear at realistic frequency.
			ftsBody = string(cachedBodies[idx])
			if i%500 == 0 {
				ftsBody += " " + benchRareWords[(i/500)%len(benchRareWords)]
			}
			if status == "inbox" && len(fx.articleIDs) < 64 {
				fx.articleIDs = append(fx.articleIDs, id)
			}
		case "pdf":
			digest = pdfHash
			bodyBytes = len(pdfBytes)
			ftsBody = "Synthetic PDF report on quartz waveguides and thermal calibration."
			if status == "inbox" && len(fx.pdfIDs) < 16 {
				fx.pdfIDs = append(fx.pdfIDs, id)
			}
		case "link":
			digest = ""
			bodyBytes = 0
		}

		if _, err := insertItem.Exec(id, kind, title, sourceURL, agent, note, status, digest, bodyBytes, "", ts, ts); err != nil {
			b.Fatal(err)
		}
		if status != "deleted" {
			date, _ := time.Parse(time.RFC3339, ts)
			meta := strings.Join([]string{title, note, sourceURL, agent, ts, date.Format("Jan 2, 2006"), kind}, " ")
			if _, err := insertFTS.Exec(i+1, id, meta, ftsBody); err != nil {
				b.Fatal(err)
			}
			if kind == "article" && i%3 == 0 {
				if _, err := insertPos.Exec(id, (i*373)%9500+100); err != nil {
					b.Fatal(err)
				}
			}
			if kind == "article" && i < 20 {
				if _, err := insertIllus.Exec(id, figHash); err != nil {
					b.Fatal(err)
				}
			}
		}
	}

	if err := tx.Commit(); err != nil {
		b.Fatal(err)
	}
	return fx
}

func openFixtureStore(b *testing.B, count int) (*Store, http.Handler, *syntheticFixture) {
	b.Helper()
	fx := getFixture(b, count)
	s, err := Open(fx.dir)
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { s.Close() })
	return s, Handler(s, ""), fx
}

func BenchmarkOpen(b *testing.B) {
	for _, n := range []int{1000, 10000} {
		fx := getFixture(b, n)
		b.Run(fmt.Sprintf("items=%d", n), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				s, err := Open(fx.dir)
				if err != nil {
					b.Fatal(err)
				}
				s.Close()
			}
		})
	}
}

func BenchmarkLibraryList(b *testing.B) {
	for _, n := range []int{1000, 10000} {
		b.Run(fmt.Sprintf("items=%d", n), func(b *testing.B) {
			_, h, _ := openFixtureStore(b, n)
			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				w := httptest.NewRecorder()
				r := httptest.NewRequest("GET", "http://localhost/library", nil)
				h.ServeHTTP(w, r)
				if w.Code != 200 {
					b.Fatalf("status %d", w.Code)
				}
			}
		})
	}
}

func BenchmarkManifest(b *testing.B) {
	for _, n := range []int{1000, 10000} {
		_, h, _ := openFixtureStore(b, n)
		// Fetch once to obtain ETag.
		w0 := httptest.NewRecorder()
		h.ServeHTTP(w0, httptest.NewRequest("GET", "http://localhost/v1/items", nil))
		if w0.Code != 200 {
			b.Fatalf("status %d", w0.Code)
		}
		etag := w0.Header().Get("ETag")

		b.Run(fmt.Sprintf("full/items=%d", n), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				w := httptest.NewRecorder()
				h.ServeHTTP(w, httptest.NewRequest("GET", "http://localhost/v1/items", nil))
				if w.Code != 200 {
					b.Fatalf("status %d", w.Code)
				}
			}
		})
		b.Run(fmt.Sprintf("304/items=%d", n), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				w := httptest.NewRecorder()
				r := httptest.NewRequest("GET", "http://localhost/v1/items", nil)
				r.Header.Set("If-None-Match", etag)
				h.ServeHTTP(w, r)
				if w.Code != 304 {
					b.Fatalf("status %d", w.Code)
				}
			}
		})
		b.Run(fmt.Sprintf("head/items=%d", n), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				w := httptest.NewRecorder()
				h.ServeHTTP(w, httptest.NewRequest("HEAD", "http://localhost/v1/items", nil))
				if w.Code != 200 {
					b.Fatalf("status %d", w.Code)
				}
			}
		})
	}
}

func BenchmarkSearch(b *testing.B) {
	for _, n := range []int{1000, 10000} {
		_, h, _ := openFixtureStore(b, n)
		for _, tc := range []struct {
			name  string
			query string
		}{
			{"rare", "q=zephyrite"},
			{"topic", "q=astrolabe+measurement"},
			{"common", "q=system+analysis"},
			{"partial", "q=astrolabe&partial=1"},
		} {
			b.Run(fmt.Sprintf("%s/items=%d", tc.name, n), func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					w := httptest.NewRecorder()
					h.ServeHTTP(w, httptest.NewRequest("GET", "http://localhost/library?"+tc.query, nil))
					if w.Code != 200 {
						b.Fatalf("status %d", w.Code)
					}
				}
			})
		}
	}
}

func BenchmarkReader(b *testing.B) {
	_, h, fx := openFixtureStore(b, 1000)

	b.Run("warm_single", func(b *testing.B) {
		path := "http://localhost/read/" + fx.articleIDs[0]
		b.ReportAllocs()
		for b.Loop() {
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
			if w.Code != 200 {
				b.Fatalf("status %d", w.Code)
			}
		}
	})

	b.Run("varied_64", func(b *testing.B) {
		b.ReportAllocs()
		var idx int
		for b.Loop() {
			path := "http://localhost/read/" + fx.articleIDs[idx%len(fx.articleIDs)]
			idx++
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
			if w.Code != 200 {
				b.Fatalf("status %d", w.Code)
			}
		}
	})

	b.Run("parallel", func(b *testing.B) {
		b.ReportAllocs()
		b.RunParallel(func(pb *testing.PB) {
			i := 0
			for pb.Next() {
				path := "http://localhost/read/" + fx.articleIDs[i%len(fx.articleIDs)]
				i++
				w := httptest.NewRecorder()
				h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
				if w.Code != 200 {
					b.Errorf("status %d", w.Code)
				}
			}
		})
	})
}

func BenchmarkServeBlobs(b *testing.B) {
	_, h, fx := openFixtureStore(b, 1000)

	// Get article body ETag.
	bodyURL := "http://localhost/v1/items/" + fx.articleIDs[0] + "/body"
	w0 := httptest.NewRecorder()
	h.ServeHTTP(w0, httptest.NewRequest("GET", bodyURL, nil))
	if w0.Code != 200 {
		b.Fatalf("status %d", w0.Code)
	}
	bodyETag := w0.Header().Get("ETag")

	b.Run("article_body_200", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest("GET", bodyURL, nil))
			if w.Code != 200 {
				b.Fatalf("status %d", w.Code)
			}
		}
	})

	b.Run("article_body_304", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			w := httptest.NewRecorder()
			r := httptest.NewRequest("GET", bodyURL, nil)
			r.Header.Set("If-None-Match", bodyETag)
			h.ServeHTTP(w, r)
			if w.Code != 304 {
				b.Fatalf("status %d", w.Code)
			}
		}
	})

	figURL := "http://localhost/figures/" + fx.figureHash
	b.Run("figure_200", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest("GET", figURL, nil))
			if w.Code != 200 {
				b.Fatalf("status %d", w.Code)
			}
		}
	})

	b.Run("figure_304", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			w := httptest.NewRecorder()
			r := httptest.NewRequest("GET", figURL, nil)
			r.Header.Set("If-None-Match", `"`+fx.figureHash+`"`)
			h.ServeHTTP(w, r)
			if w.Code != 200 && w.Code != 304 {
				b.Fatalf("status %d", w.Code)
			}
		}
	})

	b.Run("static_css", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest("GET", "http://localhost/style.css", nil))
			if w.Code != 200 {
				b.Fatalf("status %d", w.Code)
			}
		}
	})
}

func BenchmarkSave(b *testing.B) {
	b.Run("markdown", func(b *testing.B) {
		s, err := Open(b.TempDir())
		if err != nil {
			b.Fatal(err)
		}
		defer s.Close()
		h := Handler(s, "")
		rng := rand.New(rand.NewPCG(99, 1))
		md := string(syntheticMarkdown(rng, 1, ""))
		b.ReportAllocs()
		b.ResetTimer()
		i := 0
		for b.Loop() {
			payload, _ := json.Marshal(map[string]string{
				"title": fmt.Sprintf("Note %d", i),
				"text":  fmt.Sprintf("%s\n\nRun %d", md, i),
			})
			i++
			w := httptest.NewRecorder()
			r := httptest.NewRequest("POST", "http://localhost/v1/items", bytes.NewReader(payload))
			r.Header.Set("Content-Type", "application/json")
			h.ServeHTTP(w, r)
			if w.Code != 200 {
				b.Fatalf("status %d: %s", w.Code, w.Body.String())
			}
		}
	})

	b.Run("html_submit", func(b *testing.B) {
		s, err := Open(b.TempDir())
		if err != nil {
			b.Fatal(err)
		}
		defer s.Close()
		h := Handler(s, "")
		old := fetchClient.Transport
		defer func() { fetchClient.Transport = old }()
		fetchClient.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
			return nil, errDestination
		})
		htmlDoc := syntheticHTMLPage(nil)
		b.ReportAllocs()
		b.ResetTimer()
		i := 0
		for b.Loop() {
			payload, _ := json.Marshal(map[string]string{
				"url":  fmt.Sprintf("https://optics.example.org/story/%d", i),
				"html": htmlDoc,
			})
			i++
			w := httptest.NewRecorder()
			r := httptest.NewRequest("POST", "http://localhost/v1/items", bytes.NewReader(payload))
			r.Header.Set("Content-Type", "application/json")
			h.ServeHTTP(w, r)
			if w.Code != 200 {
				b.Fatalf("status %d: %s", w.Code, w.Body.String())
			}
		}
	})

	b.Run("url_fetch_with_figures", func(b *testing.B) {
		figPNG := syntheticPNG(32 * 1024)
		pageHTML := syntheticHTMLPage([]string{"/fig1.png", "/fig2.png"})
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, ".png") {
				w.Header().Set("Content-Type", "image/png")
				w.Write(figPNG)
				return
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			io.WriteString(w, pageHTML)
		}))
		defer srv.Close()

		old := fetchClient.Transport
		defer func() { fetchClient.Transport = old }()
		srvClient := srv.Client()
		fetchClient.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
			req := r.Clone(r.Context())
			req.URL.Scheme = "http"
			req.URL.Host = strings.TrimPrefix(srv.URL, "http://")
			req.RequestURI = ""
			return srvClient.Transport.RoundTrip(req)
		})

		s, err := Open(b.TempDir())
		if err != nil {
			b.Fatal(err)
		}
		defer s.Close()
		h := Handler(s, "")
		b.ReportAllocs()
		b.ResetTimer()
		i := 0
		for b.Loop() {
			payload, _ := json.Marshal(map[string]string{
				"url": fmt.Sprintf("https://optics.example.org/fetch/%d", i),
			})
			i++
			w := httptest.NewRecorder()
			r := httptest.NewRequest("POST", "http://localhost/v1/items", bytes.NewReader(payload))
			r.Header.Set("Content-Type", "application/json")
			h.ServeHTTP(w, r)
			if w.Code != 200 {
				b.Fatalf("status %d: %s", w.Code, w.Body.String())
			}
		}
	})

	b.Run("pdf_upload", func(b *testing.B) {
		s, err := Open(b.TempDir())
		if err != nil {
			b.Fatal(err)
		}
		defer s.Close()
		h := Handler(s, "")
		pdf := syntheticPDF()

		var bodyBuf bytes.Buffer
		mw := multipart.NewWriter(&bodyBuf)
		mw.WriteField("title", "Quarterly Report")
		part, _ := mw.CreateFormFile("file", "report.pdf")
		part.Write(pdf)
		mw.Close()
		raw := bodyBuf.Bytes()
		ct := mw.FormDataContentType()

		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			w := httptest.NewRecorder()
			r := httptest.NewRequest("POST", "http://localhost/v1/items", bytes.NewReader(raw))
			r.Header.Set("Content-Type", ct)
			h.ServeHTTP(w, r)
			if w.Code != 200 {
				b.Fatalf("status %d: %s", w.Code, w.Body.String())
			}
		}
	})
}

func BenchmarkPositionUpdate(b *testing.B) {
	_, h, fx := openFixtureStore(b, 1000)
	path := "http://localhost/read/" + fx.articleIDs[0] + "/position"
	b.ReportAllocs()
	b.ResetTimer()
	i := 0
	for b.Loop() {
		pos := strconv.Itoa((i*137)%9900 + 1)
		i++
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("POST", path, strings.NewReader(pos)))
		if w.Code != 204 {
			b.Fatalf("status %d", w.Code)
		}
	}
}

func BenchmarkArchiveDelete(b *testing.B) {
	// Pre-populate 1000 items so DELETE trigger runs against a realistic FTS table.
	fx := populateSyntheticLibrary(b, b.TempDir(), 1000)
	s, err := Open(fx.dir)
	if err != nil {
		b.Fatal(err)
	}
	defer s.Close()
	h := Handler(s, "")
	b.Run("archive_toggle", func(b *testing.B) {
		id := fx.articleIDs[0]
		b.ReportAllocs()
		i := 0
		for b.Loop() {
			payload := `{"archived":true}`
			if i%2 == 1 {
				payload = `{"archived":false}`
			}
			i++
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest("POST", "http://localhost/v1/items/"+id+"/archive", strings.NewReader(payload)))
			if w.Code != 200 {
				b.Fatalf("status %d", w.Code)
			}
		}
	})
	b.Run("delete", func(b *testing.B) {
		// Create fresh items to delete in each iteration? Use StopTimer/StartTimer or pre-create.
		var ids []string
		b.StopTimer()
		for range 200 {
			it, err := s.Put(Item{Kind: "article", Title: "Delete me"}, []byte("Some article body for deletion benchmark."))
			if err != nil {
				b.Fatal(err)
			}
			ids = append(ids, it.ID)
		}
		b.ReportAllocs()
		b.StartTimer()
		idx := 0
		for b.Loop() {
			if idx >= len(ids) {
				b.StopTimer()
				it, err := s.Put(Item{Kind: "article", Title: "Delete me"}, []byte("Some article body for deletion benchmark."))
				if err != nil {
					b.Fatal(err)
				}
				ids = append(ids, it.ID)
				b.StartTimer()
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest("DELETE", "http://localhost/v1/items/"+ids[idx], nil))
			idx++
			if w.Code != 200 {
				b.Fatalf("status %d", w.Code)
			}
		}
	})
}

// Keep unused sql import check satisfied if needed.
var _ = sql.ErrNoRows
