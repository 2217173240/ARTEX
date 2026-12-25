package traffic

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestTrafficIDSeedsFromIndexAndSurvivesClockRollback(t *testing.T) {
	dir := t.TempDir()
	tr, err := Open(dir, "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	futureSec := time.Now().Unix() + 3600
	futureID := fmt.Sprintf("%d-%09d", futureSec, 42)
	if _, err := tr.DB().Exec(`INSERT INTO exchanges(id,ts,host,method,url_template,url,status,content_type,req_len,resp_len,path)
VALUES(?,?,?,?,?,?,?,?,?,?,'')`, futureID, futureSec, "seed.example", "GET", "/", "https://seed.example/", 200, "text/plain", 0, 2); err != nil {
		t.Fatal(err)
	}
	if _, err := tr.DB().Exec(`INSERT INTO exchange_bodies(id,req_head,resp_head,resp_body) VALUES(?,'GET /','HTTP 200','ok')`, futureID); err != nil {
		t.Fatal(err)
	}
	if err := tr.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := Open(dir, "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()

	reopened.record(newFlow("seed.example", "GET", "/after-restart", nil, []byte("new")))
	var count int
	if err := reopened.DB().QueryRow(`SELECT COUNT(*) FROM exchanges`).Scan(&count); err != nil || count != 2 {
		t.Fatalf("expected 2 exchanges after restart, got count=%d err=%v", count, err)
	}
	var newID string
	if err := reopened.DB().QueryRow(`SELECT id FROM exchanges WHERE url LIKE '%/after-restart'`).Scan(&newID); err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintf("%d-%09d", futureSec, 43)
	if newID != want {
		t.Fatalf("newID=%q, want %q (clamped and seeded above existing row)", newID, want)
	}
}

func TestTrafficIDAdvancesOnImportAndPreventsOverflowInversion(t *testing.T) {
	tr, _ := openTraffic(t)
	futureSec := time.Now().Unix() + 7200
	importedID := fmt.Sprintf("%d-%09d", futureSec, 999_999_999)
	archDir := t.TempDir()
	writeArchiveFixture(t, archDir, []ArchiveExchange{
		{ID: importedID, TS: futureSec, Host: "imp.example", Method: "GET", URLTemplate: "/", URL: "https://imp.example/", Status: 200, ReqHead: "GET /", RespHead: "HTTP 200"},
	}, nil)
	if n, err := tr.ImportArchive(archDir); err != nil || n != 1 {
		t.Fatalf("ImportArchive=(%d,%v)", n, err)
	}
	tr.record(newFlow("imp.example", "GET", "/next", nil, []byte("ok")))
	var newID string
	if err := tr.DB().QueryRow(`SELECT id FROM exchanges WHERE url LIKE '%/next'`).Scan(&newID); err != nil {
		t.Fatal(err)
	}
	if newID <= importedID {
		t.Fatalf("newID=%q did not sort strictly after imported max %q", newID, importedID)
	}
	want := fmt.Sprintf("%d-%09d", futureSec+1, 1)
	if newID != want {
		t.Fatalf("newID=%q, want %q", newID, want)
	}
}

func TestTrafficIDRejectsSameSecondRestartOverwrite(t *testing.T) {
	dir := t.TempDir()
	tr, err := Open(dir, "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	tr.record(newFlow("same.example", "GET", "/first", nil, []byte("first")))
	var firstID string
	if err := tr.DB().QueryRow(`SELECT id FROM exchanges`).Scan(&firstID); err != nil {
		t.Fatal(err)
	}
	if err := tr.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(dir, "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	reopened.record(newFlow("same.example", "GET", "/second", nil, []byte("second")))
	var count int
	if err := reopened.DB().QueryRow(`SELECT COUNT(*) FROM exchanges`).Scan(&count); err != nil || count != 2 {
		t.Fatalf("same-second restart overwrote previous row: count=%d err=%v firstID=%q", count, err, firstID)
	}
}

func TestGetWithMetaRejectsTraversalAndReturnsReadErrors(t *testing.T) {
	tr, dir := openTraffic(t)
	outside := t.TempDir()
	secret := filepath.Join(outside, "request.http")
	if err := os.WriteFile(secret, []byte("SECRET-OUTSIDE"), 0o600); err != nil {
		t.Fatal(err)
	}
	rel, err := filepath.Rel(dir, outside)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tr.DB().Exec(`INSERT INTO exchanges(id,ts,host,method,url_template,url,status,content_type,req_len,resp_len,path)
VALUES('escape',1,'old.example','GET','/','http://old.example/',200,'text/plain',14,0,?)`, rel); err != nil {
		t.Fatal(err)
	}
	if req, _, _, err := tr.GetWithMeta("escape"); err == nil || strings.Contains(req, "SECRET-OUTSIDE") {
		t.Fatalf("GetWithMeta allowed legacy path traversal: req=%q err=%v", req, err)
	}
	if _, err := tr.DB().Exec(`INSERT INTO exchanges(id,ts,host,method,url_template,url,status,content_type,req_len,resp_len,path)
VALUES('missing',1,'old.example','GET','/','http://old.example/',200,'text/plain',5,0,'old.example/missing')`); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := tr.GetWithMeta("missing"); err == nil {
		t.Fatal("GetWithMeta swallowed missing legacy request.http error")
	}
}

func TestImportArchiveInvalidatesVerifiedBlobCacheOnRepair(t *testing.T) {
	tr, _ := openTraffic(t)
	body := []byte("valid-body-content")
	sum := sha256.Sum256(body)
	hash := hex.EncodeToString(sum[:])

	// Seed a valid blob and warm verifiedBlobs.
	dst := filepath.Join(tr.dir, "_blobs", "sha256", hash[:2], hash+".bin")
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, body, 0o600); err != nil {
		t.Fatal(err)
	}
	f, _, err := tr.Blob(hash)
	if err != nil {
		t.Fatal(err)
	}
	f.Close()

	// Overwrite with corrupt same-length bytes keeping exact mtime so stamp matches.
	origInfo, err := os.Stat(dst)
	if err != nil {
		t.Fatal(err)
	}
	corrupt := bytes.Repeat([]byte("X"), len(body))
	if err := os.WriteFile(dst, corrupt, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(dst, origInfo.ModTime(), origInfo.ModTime()); err != nil {
		t.Fatal(err)
	}

	// Archive repair replaces dst with valid content; verifiedBlobs entry must be cleared.
	archDir := t.TempDir()
	writeArchiveFixture(t, archDir, []ArchiveExchange{
		{ID: "repair-cache", Host: "cache.example", ReqLen: len(body), ReqBlob: hash},
	}, map[string][]byte{hash: body})
	if _, err := tr.ImportArchive(archDir); err != nil {
		t.Fatal(err)
	}
	tr.verifiedMu.RLock()
	_, stillCached := tr.verifiedBlobs[hash]
	tr.verifiedMu.RUnlock()
	if stillCached {
		t.Fatal("ImportArchive replaced corrupt blob without invalidating verifiedBlobs cache")
	}
	if _, _, err := tr.BlobRange(hash, 0, 10); err != nil {
		t.Fatal(err)
	}
}

func TestArchiveIndexBoundsCompressedBlobRead(t *testing.T) {
	tr, _ := openTraffic(t)
	var gz bytes.Buffer
	zw := gzip.NewWriter(&gz)
	if _, err := zw.Write([]byte("needle-inside-huge-gzip")); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	// Pad trailing gzip stream past maxIndexCompressed so an unbounded ReadAll would swallow it all.
	huge := append(gz.Bytes(), make([]byte, maxIndexBody*4+1024)...)
	sum := sha256.Sum256(huge)
	hash := hex.EncodeToString(sum[:])
	p := filepath.Join(tr.dir, "_blobs", "sha256", hash[:2], hash+".bin")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, huge, 0o600); err != nil {
		t.Fatal(err)
	}
	hdr := http.Header{
		"Content-Type":     {"text/plain"},
		"Content-Encoding": {"gzip"},
	}
	got, err := tr.archiveIndex(storedBody{inline: []byte("preview"), hash: hash}, hdr)
	if err != nil {
		t.Fatal(err)
	}
	if got != "preview" {
		t.Fatalf("expected oversized compressed blob to skip full read and keep preview, got len=%d", len(got))
	}
}

func TestSpillIsAtomicAndLeavesNoTempFiles(t *testing.T) {
	tr, dir := openTraffic(t)
	body := bytes.Repeat([]byte("S"), maxInlineBody+1024)
	sb := tr.spill(body, "text/plain")
	if sb.hash == "" {
		t.Fatal("expected spilled hash")
	}
	bucket := filepath.Join(dir, "_blobs", "sha256", sb.hash[:2])
	entries, err := os.ReadDir(bucket)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != sb.hash+".bin" {
		t.Fatalf("unexpected bucket entries: %v", entries)
	}
	f, n, err := tr.Blob(sb.hash)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if n != int64(len(body)) {
		t.Fatalf("blob len=%d, want %d", n, len(body))
	}
	got, err := io.ReadAll(f)
	if err != nil || !bytes.Equal(got, body) {
		t.Fatalf("blob content mismatch: err=%v len=%d", err, len(got))
	}
	// Verify ReadEvidence works cleanly with the spilled body.
	tr.record(newFlow("spill.example", "POST", "/big", nil, body, withRespType("text/plain")))
	id := onlyExchangeID(t, tr)
	if err := tr.ReadEvidence(context.Background(), []string{id}, func(e EvidenceExchange) error {
		b, err := io.ReadAll(e.Response)
		if err != nil || !bytes.Equal(b, body) {
			return fmt.Errorf("evidence mismatch: err=%v len=%d", err, len(b))
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
