package evidence

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"

	"github.com/Autumn-27/artex/db"
)

func TestWave2ACopySnapshotsSinglePass(t *testing.T) {
	srcDir := t.TempDir()
	dstDir := t.TempDir()
	payload := bytes.Repeat([]byte("evidence-payload-"), 4096)
	sum := sha256.Sum256(payload)
	hash := hex.EncodeToString(sum[:])

	srcPath, err := hashPath(srcDir, hash)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(srcPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(srcPath, payload, 0o600); err != nil {
		t.Fatal(err)
	}
	s := &Store{Dir: srcDir}
	snap := db.TrafficEvidenceSnapshot{
		ReqHash: hash, ReqLen: int64(len(payload)),
		RespHash: hash, RespLen: int64(len(payload)),
	}
	if err := s.copySnapshots([]db.TrafficEvidenceSnapshot{snap}, dstDir); err != nil {
		t.Fatal(err)
	}
	dstPath, err := hashPath(dstDir, hash)
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(dstPath)
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("copied blob mismatch: err=%v len=%d", err, len(got))
	}
	// Repeat copy with valid existing target succeeds.
	if err := s.copySnapshots([]db.TrafficEvidenceSnapshot{snap}, dstDir); err != nil {
		t.Fatalf("existing valid target failed: %v", err)
	}
	// Corrupt source fails both when target exists and when target is missing.
	corrupt := append([]byte(nil), payload...)
	corrupt[0] ^= 0xff
	if err := os.WriteFile(srcPath, corrupt, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.copySnapshots([]db.TrafficEvidenceSnapshot{snap}, dstDir); err == nil {
		t.Fatal("expected error for corrupt source with existing target")
	}
	freshDst := t.TempDir()
	if err := s.copySnapshots([]db.TrafficEvidenceSnapshot{snap}, freshDst); err == nil {
		t.Fatal("expected error for corrupt source into fresh target")
	}
	freshTarget, _ := hashPath(freshDst, hash)
	if _, err := os.Stat(freshTarget); !os.IsNotExist(err) {
		t.Fatalf("corrupt copy left target behind: %v", err)
	}
}
