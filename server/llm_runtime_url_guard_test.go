package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/norma/llm"
)

func fakeModelServer(t *testing.T) (*httptest.Server, *atomic.Int64) {
	t.Helper()
	var hits atomic.Int64
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"1","object":"chat.completion","model":"probe-model","choices":[{"index":0,"message":{"role":"assistant","content":"OK"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`))
	}))
	t.Cleanup(fake.Close)
	return fake, &hits
}

func completeOnce(p llm.Provider) error {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	_, _, _, err := p.Complete(ctx, llm.CompletionRequest{
		System:   []string{"probe"},
		Messages: []llm.Message{llm.UserText("ping")},
	})
	return err
}

func TestGuardModelConfigBlocksUnsafeAndAllowsExplicitLoopback(t *testing.T) {
	s := &Server{}
	fake, hits := fakeModelServer(t)

	// Non-loopback hostname dialing a loopback address (DNS rebinding) must fail.
	cfg, err := s.guardModelConfig(agent.ConfigFrom("openai", "probe-model", "https://model.example/v1", "synthetic-key", ""))
	if err != nil {
		t.Fatalf("guardModelConfig(public host): %v", err)
	}
	if cfg.HTTPTransport == nil {
		t.Fatal("expected HTTPTransport on guarded config")
	}
	t.Cleanup(cfg.HTTPTransport.CloseIdleConnections)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if c, dialErr := cfg.HTTPTransport.DialContext(ctx, "tcp", fake.Listener.Addr().String()); dialErr == nil {
		c.Close()
		t.Fatal("non-loopback model host dialed loopback address")
	}
	if hits.Load() != 0 {
		t.Fatalf("loopback server reached %d times", hits.Load())
	}

	// Cloud metadata / link-local / NAT64 / non-HTTP schemes are refused upfront.
	for _, badBase := range []string{
		"http://169.254.169.254/latest",
		"http://100.100.100.200/v1",
		"http://[64:ff9b::1]/v1",
		"ftp://api.example.com/v1",
	} {
		if _, err := s.guardModelConfig(agent.ConfigFrom("openai", "probe-model", badBase, "synthetic-key", "")); err == nil {
			t.Errorf("guardModelConfig accepted unsafe base_url %q", badBase)
		}
	}
	for _, badProxy := range []string{
		"http://169.254.169.254:8080",
		"ftp://proxy.example:21",
	} {
		if _, err := s.guardModelConfig(agent.ConfigFrom("openai", "probe-model", "https://api.openai.com/v1", "synthetic-key", badProxy)); err == nil {
			t.Errorf("guardModelConfig accepted unsafe proxy %q", badProxy)
		}
	}

	// Explicit loopback local model servers continue working as documented.
	loopCfg, err := s.guardModelConfig(agent.ConfigFrom("openai", "probe-model", fake.URL+"/v1", "synthetic-key", ""))
	if err != nil {
		t.Fatalf("guardModelConfig(explicit loopback): %v", err)
	}
	t.Cleanup(loopCfg.HTTPTransport.CloseIdleConnections)
	prov, err := loopCfg.NewProvider()
	if err != nil {
		t.Fatalf("NewProvider(explicit loopback): %v", err)
	}
	if err := completeOnce(prov); err != nil {
		t.Fatalf("explicit loopback completion failed: %v", err)
	}
	if hits.Load() != 1 {
		t.Fatalf("loopback server hits = %d, want 1", hits.Load())
	}
}

func TestLLMProfileSaveAndRuntimeRefuseMetadataEndpoints(t *testing.T) {
	m, err := NewManager(t.TempDir(), "")
	if err != nil {
		if os.Getenv("ARTEX_PG_DSN") != "" {
			t.Fatalf("configured PostgreSQL unavailable: %v", err)
		}
		t.Skipf("PostgreSQL not configured: %v", err)
	}
	t.Cleanup(func() { m.Close() })
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	s := New(ctx, m, t.TempDir(), t.TempDir(), t.TempDir())
	t.Cleanup(func() {
		s.archiveWG.Wait()
		<-s.side.done
	})

	name := fmt.Sprintf("t-runtime-guard-%d", time.Now().UnixNano())
	t.Cleanup(func() { _, _ = m.pg.Exec(`DELETE FROM llm_profiles WHERE name LIKE $1`, name+"%") })

	saveProfile := func(payload map[string]any) *httptest.ResponseRecorder {
		body, _ := json.Marshal(payload)
		rec := httptest.NewRecorder()
		s.pgSaveProfile(rec, httptest.NewRequest(http.MethodPost, "/api/llm/profiles", bytes.NewReader(body)))
		return rec
	}

	if rec := saveProfile(map[string]any{
		"name": name + "-meta-base", "format": "openai", "model": "probe-model",
		"base_url": "http://169.254.169.254/v1", "api_key": "synthetic-key", "streaming": false,
	}); rec.Code != http.StatusBadRequest {
		t.Errorf("saving metadata base_url: HTTP %d %s, want 400", rec.Code, rec.Body.String())
	}
	if rec := saveProfile(map[string]any{
		"name": name + "-meta-proxy", "format": "openai", "model": "probe-model",
		"proxy": "http://169.254.169.254:8080", "api_key": "synthetic-key", "streaming": false,
	}); rec.Code != http.StatusBadRequest {
		t.Errorf("saving metadata proxy: HTTP %d %s, want 400", rec.Code, rec.Body.String())
	}

	legacyBody, _ := json.Marshal(map[string]any{
		"provider": "openai", "model": "probe-model",
		"base_url": "http://169.254.169.254/v1", "api_key": "synthetic-key",
	})
	legacyRec := httptest.NewRecorder()
	s.setLLM(legacyRec, httptest.NewRequest(http.MethodPost, "/api/llm", bytes.NewReader(legacyBody)))
	if legacyRec.Code != http.StatusBadRequest {
		t.Errorf("setLLM metadata base_url: HTTP %d %s, want 400", legacyRec.Code, legacyRec.Body.String())
	}

	// Pre-existing unsafe row in DB must fail closed at runtime (applyLLM / providerForProfile).
	id, err := m.pg.SaveProfile(&db.LLMProfile{
		Name: name + "-stored-meta", Format: "openai", Model: "probe-model",
		BaseURL: "http://169.254.169.254/v1", APIKey: "synthetic-key",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, ok := s.providerForProfile(id); ok {
		t.Fatal("providerForProfile built provider for metadata base_url")
	}
	cfg, ok := s.loadProfileConfig(id)
	if !ok {
		t.Fatal("loadProfileConfig failed for stored profile")
	}
	if err := s.applyLLM(cfg); err == nil || !strings.Contains(err.Error(), "metadata") {
		t.Fatalf("applyLLM(metadata base_url) = %v, want metadata refusal", err)
	}
}
