package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestLLMTestAndListModelsSSRFGuard(t *testing.T) {
	// Valid explicit loopback provider server must remain usable for local gateways and test fixtures.
	localSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/models"):
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":[{"id":"local-test-model"}]}`))
		case strings.HasSuffix(r.URL.Path, "/chat/completions"):
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"c1","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"OK"},"finish_reason":"stop"}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer localSrv.Close()

	s, _, _ := trafficEvidenceServer(t)

	t.Run("testLLM blocks cloud metadata and link-local URLs", func(t *testing.T) {
		for _, target := range []string{
			"http://169.254.169.254/latest/meta-data",
			"http://100.100.100.200/latest/meta-data",
			"http://168.63.129.16/machine",
			"http://[fe80::1]/v1",
			"http://0.0.0.0/v1",
			"http://[64:ff9b::169.254.169.254]/v1",
		} {
			body, _ := json.Marshal(map[string]any{
				"provider": "openai",
				"model":    "gpt-test",
				"base_url": target,
				"api_key":  "sk-test",
			})
			req := httptest.NewRequest(http.MethodPost, "/api/llm/test", strings.NewReader(string(body)))
			rec := httptest.NewRecorder()
			s.testLLM(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("target=%s unexpected status=%d body=%s", target, rec.Code, rec.Body.String())
			}
			var resp map[string]any
			if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
				t.Fatalf("decode failed: %v", err)
			}
			if resp["ok"] != false {
				t.Fatalf("target=%s expected ok=false, got %v", target, resp)
			}
		}
	})

	t.Run("testLLM blocks metadata proxy URL and allows explicit loopback server", func(t *testing.T) {
		badProxyBody, _ := json.Marshal(map[string]any{
			"provider": "openai",
			"model":    "gpt-test",
			"base_url": localSrv.URL,
			"proxy":    "http://169.254.169.254:8080",
			"api_key":  "sk-test",
		})
		req := httptest.NewRequest(http.MethodPost, "/api/llm/test", strings.NewReader(string(badProxyBody)))
		rec := httptest.NewRecorder()
		s.testLLM(rec, req)
		var resp map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &resp)
		if resp["ok"] != false {
			t.Fatalf("metadata proxy must fail closed: %v", resp)
		}

		okBody, _ := json.Marshal(map[string]any{
			"provider":  "openai",
			"model":     "gpt-test",
			"base_url":  localSrv.URL,
			"api_key":   "sk-test",
			"streaming": false,
		})
		okReq := httptest.NewRequest(http.MethodPost, "/api/llm/test", strings.NewReader(string(okBody)))
		okRec := httptest.NewRecorder()
		s.testLLM(okRec, okReq)
		var okResp map[string]any
		_ = json.Unmarshal(okRec.Body.Bytes(), &okResp)
		if okResp["ok"] != true {
			t.Fatalf("explicit loopback server must remain allowed: status=%d body=%s", okRec.Code, okRec.Body.String())
		}
	})

	t.Run("pgListModels blocks metadata URL and allows explicit loopback server", func(t *testing.T) {
		badBody, _ := json.Marshal(map[string]any{
			"provider": "openai",
			"base_url": "http://169.254.169.254/latest",
			"api_key":  "sk-test",
		})
		req := httptest.NewRequest(http.MethodPost, "/api/llm/models", strings.NewReader(string(badBody)))
		rec := httptest.NewRecorder()
		s.pgListModels(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for metadata base_url, got %d body=%s", rec.Code, rec.Body.String())
		}

		okBody, _ := json.Marshal(map[string]any{
			"provider": "openai",
			"base_url": localSrv.URL,
			"api_key":  "sk-test",
		})
		okReq := httptest.NewRequest(http.MethodPost, "/api/llm/models", strings.NewReader(string(okBody)))
		okRec := httptest.NewRecorder()
		s.pgListModels(okRec, okReq)
		if okRec.Code != http.StatusOK || !strings.Contains(okRec.Body.String(), "local-test-model") {
			t.Fatalf("expected explicit loopback list models success, got %d body=%s", okRec.Code, okRec.Body.String())
		}
	})

	t.Run("safeLLMTestTransport rejects DNS-rebinding loopback when URL is non-loopback", func(t *testing.T) {
		tr, err := safeLLMTestTransport("https://rebind.invalid/v1", "")
		if err != nil {
			t.Fatalf("unexpected validation error for hostname: %v", err)
		}
		defer tr.CloseIdleConnections()
		addr := strings.TrimPrefix(localSrv.URL, "http://")
		if _, err := tr.DialContext(t.Context(), "tcp", addr); err == nil {
			t.Fatalf("expected non-loopback URL dialing %s to be rejected", addr)
		}
	})
}
