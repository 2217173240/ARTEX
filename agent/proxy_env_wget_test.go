package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func envValue(env []string, key string) string {
	for _, kv := range env {
		if strings.HasPrefix(kv, key+"=") {
			return strings.TrimPrefix(kv, key+"=")
		}
	}
	return ""
}

func TestProxyEnvMakesWgetTrustTheMITMCA(t *testing.T) {
	dir := t.TempDir()
	ca := filepath.Join(dir, "mitmproxy-ca-cert.pem")
	if err := os.WriteFile(ca, []byte("-----BEGIN CERTIFICATE-----\nxx\n-----END CERTIFICATE-----\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	env := proxyEnv("http://127.0.0.1:8080", ca)
	if got := envValue(env, "SSL_CERT_FILE"); got != ca {
		t.Fatalf("SSL_CERT_FILE = %q, want %q", got, ca)
	}
	rc := envValue(env, "WGETRC")
	if rc == "" {
		t.Fatal("wget gets no WGETRC: it will fail TLS through the proxy")
	}
	body, err := os.ReadFile(rc)
	if err != nil {
		t.Fatalf("read wgetrc: %v", err)
	}
	if !strings.Contains(string(body), "ca_certificate = "+ca) {
		t.Fatalf("wgetrc does not name the CA: %q", string(body))
	}
}

func TestProxyEnvRejectsInvalidOrMissingWgetCA(t *testing.T) {
	for _, bad := range []string{"", filepath.Join(t.TempDir(), "missing.pem"), filepath.Join(t.TempDir(), "bad\ninjection.pem")} {
		env := proxyEnv("http://127.0.0.1:8080", bad)
		if got := envValue(env, "WGETRC"); got != "" {
			t.Fatalf("WGETRC(%q) = %q, want empty", bad, got)
		}
	}
}
