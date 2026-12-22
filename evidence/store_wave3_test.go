package evidence

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
	"time"

	"github.com/Autumn-27/artex/db"
)

func TestOpenBodyRejectsSymlinkAndFIFO(t *testing.T) {
	dir := t.TempDir()
	payload := []byte("evidence-body")
	sum := sha256.Sum256(payload)
	hash := hex.EncodeToString(sum[:])
	blobPath, err := hashPath(dir, hash)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(blobPath), 0o700); err != nil {
		t.Fatal(err)
	}
	s := &Store{Dir: dir}
	snap := db.TrafficEvidenceSnapshot{ReqHash: hash, ReqLen: int64(len(payload))}

	// Symlink must be rejected.
	target := filepath.Join(t.TempDir(), "real.bin")
	if err := os.WriteFile(target, payload, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, blobPath); err != nil {
		t.Fatal(err)
	}
	if f, _, err := s.OpenBody(snap, "request"); err == nil {
		f.Close()
		t.Fatal("OpenBody accepted symlink blob")
	}

	if runtime.GOOS == "windows" {
		return
	}
	// FIFO must fail fast instead of blocking forever.
	if err := os.Remove(blobPath); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(blobPath, 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		f, _, err := s.OpenBody(snap, "request")
		if f != nil {
			f.Close()
		}
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("OpenBody accepted FIFO blob")
		}
	case <-time.After(time.Second):
		t.Fatal("OpenBody blocked on FIFO")
	}
}

func TestWriteBodyRejectsSymlinkAndFIFO(t *testing.T) {
	dir := t.TempDir()
	payload := []byte("write-body-guard")
	sum := sha256.Sum256(payload)
	hash := hex.EncodeToString(sum[:])
	blobPath, err := hashPath(dir, hash)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(blobPath), 0o700); err != nil {
		t.Fatal(err)
	}
	s := &Store{Dir: dir}

	target := filepath.Join(t.TempDir(), "real.bin")
	if err := os.WriteFile(target, payload, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, blobPath); err != nil {
		t.Fatal(err)
	}
	if _, err := s.writeBody(bytes.NewReader(payload), int64(len(payload)), hash); err == nil {
		t.Fatal("writeBody followed symlink at destination")
	}

	if runtime.GOOS == "windows" {
		return
	}
	if err := os.Remove(blobPath); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(blobPath, 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := s.writeBody(bytes.NewReader(payload), int64(len(payload)), hash)
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("writeBody accepted FIFO at destination")
		}
	case <-time.After(time.Second):
		t.Fatal("writeBody blocked on FIFO")
	}
}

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
