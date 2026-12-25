//go:build !windows

package evidence

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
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
