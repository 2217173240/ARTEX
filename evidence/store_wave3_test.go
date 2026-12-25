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

func TestCopySnapshotsDeduplicatesSharedBlobs(t *testing.T) {
	srcDir := t.TempDir()
	dstDir := t.TempDir()
	payload := bytes.Repeat([]byte("shared-blob-"), 4096)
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
	snaps := make([]db.TrafficEvidenceSnapshot, 100)
	for i := range snaps {
		snaps[i] = db.TrafficEvidenceSnapshot{
			ReqHash: hash, ReqLen: int64(len(payload)),
			RespHash: hash, RespLen: int64(len(payload)),
		}
	}
	if err := s.copySnapshots(snaps, dstDir); err != nil {
		t.Fatal(err)
	}
	// Mismatched length for the same hash must NOT be silently skipped by dedup.
	bad := append(snaps, db.TrafficEvidenceSnapshot{ReqHash: hash, ReqLen: int64(len(payload)) + 1, RespHash: hash, RespLen: int64(len(payload))})
	if err := s.copySnapshots(bad, t.TempDir()); err == nil {
		t.Fatal("copySnapshots skipped mismatched length on duplicate hash")
	}
}
