package server

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRecoverHostDeleteStagesRejectsUnknownArchiveID(t *testing.T) {
	useServerTestDSN(t)

	dir := t.TempDir()
	m, err := NewManager(dir, "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	if m.traffic == nil {
		_ = m.Close()
		t.Fatal("expected manager traffic store to be initialized")
	}

	if _, err := m.traffic.DB().Exec(`INSERT INTO exchanges(id,ts,host,method,url_template,url,status,content_type,req_len,resp_len,path)
VALUES(?,?,?,?,?,?,?,?,?,?,?)`, "victim-1", 1, "victim.example", "GET", "/keep", "https://victim.example/keep", 200, "text/plain", 0, 10, ""); err != nil {
		_ = m.Close()
		t.Fatal(err)
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}

	// Plant a recovery journal referencing a non-existent archive_id and task_id.
	// Startup recovery must not treat unknown IDs as a committed archive.
	stageDir := filepath.Join(dir, "traffic", "_delete_staging", "hosts-forged")
	if err := os.MkdirAll(stageDir, 0o700); err != nil {
		t.Fatal(err)
	}
	journal := `{"version":1,"archive_id":999999,"task_id":999999,"hosts":["victim.example"],"moves":[]}`
	if err := os.WriteFile(filepath.Join(stageDir, "journal.json"), []byte(journal), 0o600); err != nil {
		t.Fatal(err)
	}

	m2, err := NewManager(dir, "127.0.0.1:0")
	if err != nil {
		t.Fatalf("NewManager after unknown archive staging journal: %v", err)
	}
	defer func() { _ = m2.Close() }()

	items, err := m2.traffic.Search("victim.example", 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 {
		t.Fatalf("expected victim.example exchange to remain intact, got %d items", len(items))
	}
}
