package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/Autumn-27/artex/db"
)

func TestProfileRouteChangeNeedsKeyForEveryFormat(t *testing.T) {
	m, err := NewManager(t.TempDir(), "")
	if err != nil {
		if os.Getenv("ARTEX_PG_DSN") != "" {
			t.Fatalf("configured PostgreSQL unavailable: %v", err)
		}
		t.Skipf("PostgreSQL not configured: %v", err)
	}
	t.Cleanup(func() { m.Close() })
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	s := New(ctx, m, t.TempDir(), t.TempDir(), t.TempDir())

	const oldKey = "synthetic-old-key"
	for _, format := range []string{"openai", "openai-responses", "anthropic"} {
		t.Run(format, func(t *testing.T) {
			name := fmt.Sprintf("t-rekey-%s-%d", format, time.Now().UnixNano())
			oldBase, newBase := "http://127.0.0.1:40121/old", "http://127.0.0.1:40122/new"
			oldProxy, newProxy := "http://127.0.0.1:40131", "http://127.0.0.1:40132"
			id, err := m.pg.SaveProfile(&db.LLMProfile{
				Name: name, Format: format, Model: "test.model", BaseURL: oldBase, Proxy: oldProxy, APIKey: oldKey,
			})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _, _ = m.pg.Exec(`DELETE FROM llm_profiles WHERE id=$1`, id) })
			post := func(fmtName, base, proxy, key string) int {
				t.Helper()
				body, _ := json.Marshal(map[string]any{
					"id": id, "name": name, "format": fmtName, "model": "test.model",
					"base_url": base, "proxy": proxy, "api_key": key, "streaming": false,
				})
				rec := httptest.NewRecorder()
				s.pgSaveProfile(rec, httptest.NewRequest(http.MethodPost, "/api/llm/profiles", bytes.NewReader(body)))
				return rec.Code
			}
			unchanged := func(what string) {
				t.Helper()
				p, err := m.pg.ProfileByID(id)
				if err != nil || p == nil || p.Format != format || p.BaseURL != oldBase || p.Proxy != oldProxy || p.APIKey != oldKey {
					t.Fatalf("%s: refused save changed stored profile (err=%v, got=%+v)", what, err, p)
				}
			}

			if code := post(format, newBase, oldProxy, ""); code != http.StatusBadRequest {
				t.Fatalf("base URL change without key: HTTP %d, want 400", code)
			}
			unchanged("base URL change")
			if code := post(format, oldBase, newProxy, ""); code != http.StatusBadRequest {
				t.Fatalf("proxy change without key: HTTP %d, want 400", code)
			}
			unchanged("proxy change")
			if code := post(format, oldBase, "", ""); code != http.StatusBadRequest {
				t.Fatalf("proxy removal without key: HTTP %d, want 400", code)
			}
			unchanged("proxy removal")
			// Same route (default port normalization) allows blank api_key reuse.
			if code := post(format, oldBase, oldProxy, ""); code != http.StatusOK {
				t.Fatalf("same route with blank key: HTTP %d, want 200", code)
			}
			unchanged("same route")

			if code := post(format, newBase, newProxy, "synthetic-new-key"); code != http.StatusOK {
				t.Fatalf("route change with new key: HTTP %d, want 200", code)
			}
			p, err := m.pg.ProfileByID(id)
			if err != nil || p == nil || p.BaseURL != newBase || p.Proxy != newProxy || p.APIKey != "synthetic-new-key" {
				t.Fatalf("route change with new key not saved: %v %+v", err, p)
			}
		})
	}
}

func TestLegacySetLLMRouteChangeNeedsKey(t *testing.T) {
	m, err := NewManager(t.TempDir(), "")
	if err != nil {
		if os.Getenv("ARTEX_PG_DSN") != "" {
			t.Fatalf("configured PostgreSQL unavailable: %v", err)
		}
		t.Skipf("PostgreSQL not configured: %v", err)
	}
	t.Cleanup(func() { m.Close() })
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	s := New(ctx, m, t.TempDir(), t.TempDir(), t.TempDir())
	oldBase := "http://127.0.0.1:40141/old"
	oldProxy := "http://127.0.0.1:40151"
	id, err := m.pg.SaveProfile(&db.LLMProfile{
		Name: "default", Format: "openai", Model: "test.model",
		BaseURL: oldBase, Proxy: oldProxy, APIKey: "synthetic-old-token",
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = m.pg.Exec(`DELETE FROM llm_profiles WHERE id=$1`, id) })
	if err := m.pg.SetActiveProfile(id); err != nil {
		t.Fatal(err)
	}
	cfg, ok := s.loadLLMConfig()
	if !ok {
		t.Fatal("failed to load default profile")
	}
	if err := s.applyLLM(cfg); err != nil {
		t.Fatal(err)
	}
	post := func(base, proxy, key string) int {
		t.Helper()
		body, _ := json.Marshal(map[string]string{
			"provider": "openai", "model": "test.model", "base_url": base, "proxy": proxy, "api_key": key,
		})
		rec := httptest.NewRecorder()
		s.setLLM(rec, httptest.NewRequest(http.MethodPost, "/api/llm", bytes.NewReader(body)))
		return rec.Code
	}
	if code := post(oldBase, "http://127.0.0.1:40152", ""); code != http.StatusBadRequest {
		t.Fatalf("proxy change without key: HTTP %d, want 400", code)
	}
	if code := post("http://127.0.0.1:40142/new", oldProxy, ""); code != http.StatusBadRequest {
		t.Fatalf("base URL change without key: HTTP %d, want 400", code)
	}
	if code := post(oldBase, oldProxy, ""); code != http.StatusOK {
		t.Fatalf("same route without key: HTTP %d, want 200", code)
	}
}
