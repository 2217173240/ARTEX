//go:build unix

package traffic

import (
	"bytes"
	"crypto/x509"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/lqqyt2423/go-mitmproxy/cert"
)

func TestOpenCreatesCAFilesItself(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "traffic")
	tr, err := Open(dir, "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	tr.Close()

	caDir := filepath.Join(dir, caDirName)
	want := map[string]os.FileMode{caKeyName: 0o600, caCertName: 0o644, caCerName: 0o644}
	files := map[string][]byte{}
	for name, mode := range want {
		p := filepath.Join(caDir, name)
		fi, err := os.Lstat(p)
		if err != nil {
			t.Fatal(err)
		}
		if !fi.Mode().IsRegular() || fi.Mode().Perm() != mode {
			t.Errorf("%s is %v, want a regular file at %o", name, fi.Mode(), mode)
		}
		if n := fi.Sys().(*syscall.Stat_t).Nlink; n != 1 {
			t.Errorf("%s has %d links", name, n)
		}
		if files[name], err = os.ReadFile(p); err != nil {
			t.Fatal(err)
		}
	}
	if !bytes.Equal(files[caCertName], files[caCerName]) {
		t.Error("the .pem and .cer certificates differ")
	}

	loaded, err := cert.NewSelfSignCA(caDir)
	if err != nil {
		t.Fatalf("go-mitmproxy does not load the CA: %v", err)
	}
	ours, err := loadCA(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !loaded.GetRootCA().Equal(ours.GetRootCA()) {
		t.Error("go-mitmproxy loads a different root")
	}

	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(files[caCertName]) {
		t.Fatal("no certificate in mitmproxy-ca-cert.pem")
	}
	leaf, err := ours.GetCert("example.test")
	if err != nil {
		t.Fatal(err)
	}
	lc, err := x509.ParseCertificate(leaf.Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	if _, err := lc.Verify(x509.VerifyOptions{Roots: pool, DNSName: "example.test"}); err != nil {
		t.Errorf("leaf cert verification failed: %v", err)
	}

	tr, err = Open(dir, "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	tr.Close()
	for name := range want {
		b, err := os.ReadFile(filepath.Join(caDir, name))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(b, files[name]) {
			t.Errorf("second Open modified %s", name)
		}
	}
}

func TestOpenRestoresMissingCertificates(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "traffic")
	tr, err := Open(dir, "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	tr.Close()

	caDir := filepath.Join(dir, caDirName)
	want, err := os.ReadFile(filepath.Join(caDir, caCertName))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{caCertName, caCerName} {
		if err := os.Remove(filepath.Join(caDir, name)); err != nil {
			t.Fatal(err)
		}
	}

	tr, err = Open(dir, "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	tr.Close()
	for _, name := range []string{caCertName, caCerName} {
		if b, err := os.ReadFile(filepath.Join(caDir, name)); err != nil || !bytes.Equal(b, want) {
			t.Errorf("%s not restored from key: %v", name, err)
		}
	}
}

func TestOpenRefusesCertificateWithoutKey(t *testing.T) {
	dir := t.TempDir()
	caDir := filepath.Join(dir, caDirName)
	if err := os.MkdirAll(caDir, 0o755); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(caDir, caCertName)
	if err := os.WriteFile(p, []byte("stale"), 0o644); err != nil {
		t.Fatal(err)
	}
	if tr, err := Open(dir, "127.0.0.1:0"); err == nil {
		tr.Close()
		t.Fatal("Open accepted certificate without key")
	}
	if b, _ := os.ReadFile(p); string(b) != "stale" {
		t.Error("Open modified stale certificate")
	}
	if _, err := os.Lstat(filepath.Join(caDir, caKeyName)); !os.IsNotExist(err) {
		t.Errorf("key created next to stale certificate: %v", err)
	}
}
