package traffic

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func seedBenchTraffic(t testing.TB, n, hosts int) *Traffic {
	t.Helper()
	tr, err := Open(t.TempDir(), "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tr.Close() })
	tx, err := tr.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	stmt, err := tx.Prepare(`INSERT INTO exchanges(id,ts,host,method,url_template,url,status,content_type,req_len,resp_len,path)
VALUES(?,?,?,?,?,?,?,?,?,?,'')`)
	if err != nil {
		t.Fatal(err)
	}
	defer stmt.Close()
	for i := 0; i < n; i++ {
		h := fmt.Sprintf("h%d.example", i%hosts)
		id := fmt.Sprintf("%d-%06d", 1700000000+i/10, i)
		if _, err := stmt.Exec(id, 1700000000+i, h, "GET", "/item/{id}", "https://"+h+"/item/1", 200, "text/plain", 0, 100+i%1000); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	return tr
}

func putBenchBlob(t testing.TB, tr *Traffic, payload []byte) string {
	t.Helper()
	sum := sha256.Sum256(payload)
	hash := hex.EncodeToString(sum[:])
	dir := filepath.Join(tr.dir, "_blobs", "sha256", hash[:2])
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, hash+".bin"), payload, 0o644); err != nil {
		t.Fatal(err)
	}
	return hash
}

func BenchmarkSearchHostExact(b *testing.B) {
	tr := seedBenchTraffic(b, 20000, 40)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rows, err := tr.Search("h5.example", 0, 50)
		if err != nil || len(rows) == 0 {
			b.Fatalf("Search host exact: rows=%d err=%v", len(rows), err)
		}
	}
}

func BenchmarkPageDefault(b *testing.B) {
	tr := seedBenchTraffic(b, 20000, 40)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rows, total, err := tr.Page(PageQuery{RespMin: -1, RespMax: -1}, 0, 50)
		if err != nil || total == 0 || len(rows) == 0 {
			b.Fatalf("Page default: rows=%d total=%d err=%v", len(rows), total, err)
		}
	}
}

func BenchmarkPageRespLen(b *testing.B) {
	tr := seedBenchTraffic(b, 20000, 40)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rows, total, err := tr.Page(PageQuery{Sort: "resp_len", Order: "desc", RespMin: -1, RespMax: -1}, 0, 50)
		if err != nil || total == 0 || len(rows) == 0 {
			b.Fatalf("Page resp_len: rows=%d total=%d err=%v", len(rows), total, err)
		}
	}
}

func BenchmarkHosts(b *testing.B) {
	tr := seedBenchTraffic(b, 20000, 40)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		hs, err := tr.Hosts()
		if err != nil || len(hs) != 40 {
			b.Fatalf("Hosts: len=%d err=%v", len(hs), err)
		}
	}
}

func BenchmarkBlobRepeated(b *testing.B) {
	tr, err := Open(b.TempDir(), "127.0.0.1:0")
	if err != nil {
		b.Fatal(err)
	}
	defer tr.Close()
	data := bytes.Repeat([]byte("A"), 4*1024*1024)
	hash := putBenchBlob(b, tr, data)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		f, size, err := tr.Blob(hash)
		if err != nil || size != int64(len(data)) {
			b.Fatalf("Blob: size=%d err=%v", size, err)
		}
		_ = f.Close()
	}
}

func BenchmarkDeleteHostsExact20(b *testing.B) {
	hosts := make([]string, 20)
	for i := range hosts {
		hosts[i] = fmt.Sprintf("h%d.example", i)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		tr := seedBenchTraffic(b, 5000, 40)
		b.StartTimer()
		stage, err := tr.StageDeleteHostsExact(hosts)
		if err != nil {
			b.Fatal(err)
		}
		if err := stage.Commit(); err != nil {
			b.Fatal(err)
		}
		b.StopTimer()
		_ = tr.Close()
	}
}

func BenchmarkExportHosts(b *testing.B) {
	tr, err := Open(b.TempDir(), "127.0.0.1:0")
	if err != nil {
		b.Fatal(err)
	}
	defer tr.Close()
	tx, err := tr.db.Begin()
	if err != nil {
		b.Fatal(err)
	}
	blobs := make([]string, 10)
	for i := range blobs {
		payload := bytes.Repeat([]byte{byte('a' + i)}, 512*1024)
		blobs[i] = putBenchBlob(b, tr, payload)
	}
	for i := 0; i < 1000; i++ {
		id := fmt.Sprintf("exp-%06d", i)
		h := blobs[i%len(blobs)]
		if _, err := tx.Exec(`INSERT INTO exchanges(id,ts,host,method,url_template,url,status,content_type,req_len,resp_len,path)
VALUES(?,?,?,?,?,?,?,?,?,?,'')`, id, 1700000000+i, "export.example", "GET", "/", "https://export.example/", 200, "text/plain", 0, 512*1024); err != nil {
			b.Fatal(err)
		}
		if _, err := tx.Exec(`INSERT INTO exchange_bodies(id,req_head,req_body,req_blob,resp_head,resp_body,resp_blob)
VALUES(?,?,?,?,?,?,?)`, id, "GET / HTTP/1.1\n", nil, nil, "HTTP 200\n", nil, h); err != nil {
			b.Fatal(err)
		}
		if _, err := tx.Exec(`INSERT OR IGNORE INTO blob_refs(hash,exchange_id) VALUES(?,?)`, h, id); err != nil {
			b.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		dir := filepath.Join(b.TempDir(), "out")
		n, err := tr.ExportHosts([]string{"export.example"}, dir)
		if err != nil || n != 1000 {
			b.Fatalf("ExportHosts: n=%d err=%v", n, err)
		}
	}
}

func BenchmarkImportArchive(b *testing.B) {
	src, err := Open(b.TempDir(), "127.0.0.1:0")
	if err != nil {
		b.Fatal(err)
	}
	defer src.Close()
	tx, err := src.db.Begin()
	if err != nil {
		b.Fatal(err)
	}
	blobs := make([]string, 10)
	for i := range blobs {
		payload := bytes.Repeat([]byte{byte('A' + i)}, 256*1024)
		blobs[i] = putBenchBlob(b, src, payload)
	}
	for i := 0; i < 500; i++ {
		id := fmt.Sprintf("imp-%06d", i)
		h := blobs[i%len(blobs)]
		if _, err := tx.Exec(`INSERT INTO exchanges(id,ts,host,method,url_template,url,status,content_type,req_len,resp_len,path)
VALUES(?,?,?,?,?,?,?,?,?,?,'')`, id, 1700000000+i, "import.example", "GET", "/", "https://import.example/", 200, "text/plain", 0, 256*1024); err != nil {
			b.Fatal(err)
		}
		if _, err := tx.Exec(`INSERT INTO exchange_bodies(id,req_head,req_body,req_blob,resp_head,resp_body,resp_blob)
VALUES(?,?,?,?,?,?,?)`, id, "GET / HTTP/1.1\n", nil, nil, "HTTP 200\n", nil, h); err != nil {
			b.Fatal(err)
		}
		if _, err := tx.Exec(`INSERT OR IGNORE INTO blob_refs(hash,exchange_id) VALUES(?,?)`, h, id); err != nil {
			b.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		b.Fatal(err)
	}
	archiveDir := filepath.Join(b.TempDir(), "arc")
	if _, err := src.ExportHosts([]string{"import.example"}, archiveDir); err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		dst, err := Open(b.TempDir(), "127.0.0.1:0")
		if err != nil {
			b.Fatal(err)
		}
		b.StartTimer()
		n, err := dst.ImportArchive(archiveDir)
		if err != nil || n != 500 {
			b.Fatalf("ImportArchive: n=%d err=%v", n, err)
		}
		b.StopTimer()
		_ = dst.Close()
	}
}
