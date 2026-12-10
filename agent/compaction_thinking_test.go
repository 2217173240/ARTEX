package agent

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/norma/llm"
)

func sampleCompactionInputs() (*coldGraph, block, map[int64]*db.Node) {
	n1 := &db.Node{ID: 10, Kind: db.KindIntent, State: "done", Payload: json.RawMessage(`{"summary":"Scan /api/login"}`)}
	n2 := &db.Node{ID: 11, Kind: db.KindFact, State: "confirmed", Payload: json.RawMessage(`{"summary":"Login returns 401"}`)}
	g := newColdGraph(
		[]cgNode{
			{ID: 10, Kind: db.KindIntent, State: "done"},
			{ID: 11, Kind: db.KindFact, State: "confirmed"},
		},
		[]cgEdge{
			{From: 10, Rel: db.RelYields, To: 11},
		},
	)
	b := block{Members: []int64{10, 11}}
	return g, b, map[int64]*db.Node{10: n1, 11: n2}
}

// Regression: 压缩不再硬编码 thinking={"type":"disabled"}，避免 Claude Sonnet 5.5
// 等模型返回 HTTP 400 invalid_request_error。
func TestCompactorCompressDoesNotSendThinkingDisabled(t *testing.T) {
	var (
		mu     sync.Mutex
		bodies []map[string]any
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var m map[string]any
		_ = json.Unmarshal(raw, &m)
		mu.Lock()
		bodies = append(bodies, m)
		mu.Unlock()
		if th, ok := m["thinking"].(map[string]any); ok && th["type"] == "disabled" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"type":"error","error":{"type":"invalid_request_error","message":"To turn thinking off on this model, send \"thinking\": {\"type\": \"between_tools\"} instead of {\"type\": \"disabled\"}. The model does not think before responding."}}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"msg_1","type":"message","role":"assistant","content":[{"type":"text","text":"Consolidated summary (#10,#11)."}],"stop_reason":"end_turn","usage":{"input_tokens":10,"output_tokens":6}}`))
	}))
	defer srv.Close()

	prov, err := llm.NewProvider(llm.Config{
		Format:  llm.FormatAnthropic,
		BaseURL: srv.URL,
		APIKey:  "test-key",
		Model:   "claude-sonnet-5-5",
	})
	if err != nil {
		t.Fatal(err)
	}

	c := NewCompactor(prov, "claude-sonnet-5-5")
	g, b, nodes := sampleCompactionInputs()
	got, err := c.compress(context.Background(), g, b, nodes)
	if err != nil {
		t.Fatalf("compress failed: %v", err)
	}
	if got != "Consolidated summary (#10,#11)." {
		t.Fatalf("unexpected compressed body: %q", got)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(bodies) != 1 {
		t.Fatalf("expected 1 request, got %d", len(bodies))
	}
	if _, hasThinking := bodies[0]["thinking"]; hasThinking {
		t.Fatalf("compaction request must not send rejected thinking parameter when profile has none: %+v", bodies[0]["thinking"])
	}
}

// Regression: 若 profile 自身配置了 ThinkingType="disabled" 并触发 Anthropic 400
// 要求 thinking.type="between_tools"，压缩应改用 "between_tools" 重试一次并成功。
func TestCompactorCompressRetriesWithBetweenToolsOnAnthropic400(t *testing.T) {
	var (
		mu            sync.Mutex
		thinkingTypes []string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var m map[string]any
		_ = json.Unmarshal(raw, &m)
		tt := ""
		if th, ok := m["thinking"].(map[string]any); ok {
			tt, _ = th["type"].(string)
		}
		mu.Lock()
		thinkingTypes = append(thinkingTypes, tt)
		mu.Unlock()
		if tt == "disabled" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"type":"error","error":{"type":"invalid_request_error","message":"To turn thinking off on this model, send \"thinking\": {\"type\": \"between_tools\"} instead of {\"type\": \"disabled\"}."}}`))
			return
		}
		if tt != "between_tools" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"type":"error","error":{"type":"invalid_request_error","message":"unexpected thinking mode"}}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"msg_2","type":"message","role":"assistant","content":[{"type":"text","text":"Summary via between_tools (#10,#11)."}],"stop_reason":"end_turn","usage":{"input_tokens":10,"output_tokens":6}}`))
	}))
	defer srv.Close()

	prov, err := llm.NewProvider(llm.Config{
		Format:       llm.FormatAnthropic,
		BaseURL:      srv.URL,
		APIKey:       "test-key",
		Model:        "claude-sonnet-5-5",
		ThinkingType: "disabled",
	})
	if err != nil {
		t.Fatal(err)
	}

	c := NewCompactor(prov, "claude-sonnet-5-5")
	g, b, nodes := sampleCompactionInputs()
	got, err := c.compress(context.Background(), g, b, nodes)
	if err != nil {
		t.Fatalf("compress failed on between_tools fallback: %v", err)
	}
	if got != "Summary via between_tools (#10,#11)." {
		t.Fatalf("unexpected compressed body: %q", got)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(thinkingTypes) != 2 || thinkingTypes[0] != "disabled" || thinkingTypes[1] != "between_tools" {
		t.Fatalf("expected thinking sequence [disabled between_tools], got %v", thinkingTypes)
	}
}

func TestCompactionRetryRaisesBudgetOnEmptyLengthBody(t *testing.T) {
	var (
		mu        sync.Mutex
		maxTokens []float64
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var m map[string]any
		_ = json.Unmarshal(raw, &m)
		mt, _ := m["max_tokens"].(float64)
		mu.Lock()
		maxTokens = append(maxTokens, mt)
		n := len(maxTokens)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if n == 1 {
			_, _ = w.Write([]byte(`{"id":"c1","object":"chat.completion","choices":[{"index":0,"finish_reason":"length","message":{"role":"assistant","content":"","reasoning_content":"...long chain of thought..."}}],"usage":{"prompt_tokens":10,"completion_tokens":200}}`))
			return
		}
		_, _ = w.Write([]byte(`{"id":"c2","object":"chat.completion","choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":"Digest after budget bump (#10,#11)."}}],"usage":{"prompt_tokens":12,"completion_tokens":8}}`))
	}))
	defer srv.Close()

	prov, err := llm.NewProvider(llm.Config{
		Format:  llm.FormatOpenAI,
		BaseURL: srv.URL,
		APIKey:  "test-key",
		Model:   "nvidia/nemotron-test",
	})
	if err != nil {
		t.Fatal(err)
	}
	c := NewCompactor(prov, "nvidia/nemotron-test")
	g, b, nodes := sampleCompactionInputs()
	got, err := c.compress(context.Background(), g, b, nodes)
	if err != nil {
		t.Fatalf("compress failed on empty-length retry: %v", err)
	}
	if got != "Digest after budget bump (#10,#11)." {
		t.Fatalf("unexpected compressed body: %q", got)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(maxTokens) != 2 {
		t.Fatalf("expected 2 requests, got %d: %v", len(maxTokens), maxTokens)
	}
	if maxTokens[0] != compactionMaxTokens || !(maxTokens[1] > maxTokens[0]) {
		t.Fatalf("retry must raise output budget on length truncation: first=%v second=%v", maxTokens[0], maxTokens[1])
	}
}

func TestCompactorCompressRejectsTruncatedStopReason(t *testing.T) {
	for _, stopReason := range []string{"max_tokens", "length"} {
		t.Run(stopReason, func(t *testing.T) {
			msg := llm.Message{Role: llm.RoleAssistant, Content: []llm.ContentBlock{llm.TextBlock("partial digest")}}
			if _, err := compressionResultBody(msg, stopReason); err == nil {
				t.Fatalf("expected error for truncated stopReason %q", stopReason)
			}
		})
	}
}
