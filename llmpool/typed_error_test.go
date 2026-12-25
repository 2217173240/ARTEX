package llmpool

import (
	"context"
	"fmt"
	"testing"

	"github.com/Autumn-27/norma/llm"
)

// Typed provider errors are classified from their structured fields, so a
// failover decision does not depend on how a wrapper renders the text.
func TestTypedAPIErrorFailover(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name     string
		err      error
		failover bool
		hard     bool
		policy   bool
	}{
		{"400 content policy code", llm.NewHTTPError("openai", 400, []byte(`{"error":{"code":"content_policy_violation","message":"no"}}`)), true, false, true},
		{"400 malformed request", llm.NewHTTPError("openai", 400, []byte(`{"error":{"code":"invalid_request_error","message":"bad field"}}`)), false, false, false},
		{"400 overflow", llm.NewHTTPError("openai", 400, []byte(`{"error":{"code":"context_length_exceeded","message":"too long"}}`)), false, false, false},
		{"402 quota", llm.NewHTTPError("openai", 402, []byte(`{}`)), true, true, false},
		{"401 auth", llm.NewHTTPError("anthropic", 401, []byte(`{"type":"error","error":{"type":"authentication_error","message":"bad key"}}`)), true, true, false},
		{"503 overloaded", llm.NewHTTPError("anthropic", 503, []byte(`{"type":"error","error":{"type":"overloaded_error","message":"busy"}}`)), true, false, false},
		{"in-band stream error", &llm.APIError{Provider: "anthropic", Type: "overloaded_error", Message: "Overloaded", Kind: llm.KindTransient}, true, false, false},
		{"in-band context overflow", &llm.APIError{Provider: "anthropic", Type: "invalid_request_error", Message: "prompt is too long", Kind: llm.KindContextOverflow}, false, false, false},
		{"in-band quota exhausted", &llm.APIError{Provider: "openai", Code: "insufficient_quota", Message: "quota exceeded", Kind: llm.KindQuotaExhausted}, true, true, false},
		{"429 quota exhausted", &llm.APIError{Provider: "openai", StatusCode: 429, Code: "insufficient_quota", Message: "quota exceeded", Kind: llm.KindQuotaExhausted}, true, true, false},
		{"wrapped typed policy", fmt.Errorf("profile a: %w", llm.NewHTTPError("openai", 400, []byte(`{"error":{"code":"cyber_policy"}}`))), true, false, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ShouldFailover(ctx, tc.err); got != tc.failover {
				t.Fatalf("ShouldFailover=%v, want %v", got, tc.failover)
			}
			if got := IsHardFailure(tc.err); got != tc.hard {
				t.Fatalf("IsHardFailure=%v, want %v", got, tc.hard)
			}
			if got := IsContentPolicyRefusal(tc.err); got != tc.policy {
				t.Fatalf("IsContentPolicyRefusal=%v, want %v", got, tc.policy)
			}
		})
	}
}
