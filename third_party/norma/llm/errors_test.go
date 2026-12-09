package llm

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestClassifyFieldsTable(t *testing.T) {
	cases := []struct {
		name               string
		status             int
		code, typ, message string
		want               ErrorKind
	}{
		{"openai insufficient_quota on 429", 429, "insufficient_quota", "insufficient_quota", "You exceeded your current quota", KindQuotaExhausted},
		{"billing prefix", 400, "billing_not_active", "", "", KindQuotaExhausted},
		{"payment required", 402, "", "", "", KindQuotaExhausted},
		{"quota code under 403 stays auth", 403, "billing_hard_limit_reached", "", "", KindAuth},
		{"quota code under 503 stays transient", 503, "insufficient_quota", "", "", KindTransient},
		{"429 quota text", 429, "", "", "credit balance is too low", KindQuotaExhausted},
		{"429 plain", 429, "", "", "slow down", KindRateLimit},
		{"rate limit type beats usage-limit text", 0, "", "rate_limit_error", "usage limit reached", KindRateLimit},
		{"openai context_length_exceeded", 400, "context_length_exceeded", "invalid_request_error", "This model's maximum context length is 128000 tokens", KindContextOverflow},
		{"anthropic request_too_large", 413, "", "request_too_large", "Request exceeds the maximum size", KindContextOverflow},
		{"413 only", 413, "", "", "", KindContextOverflow},
		{"anthropic prompt too long on 400", 400, "", "invalid_request_error", "prompt is too long: 215000 tokens > 200000 maximum", KindContextOverflow},
		{"cyber policy", 400, "cyber_policy", "", "flagged", KindContentPolicy},
		{"invalid_prompt", 400, "invalid_prompt", "invalid_request_error", "", KindContentPolicy},
		{"content_filter", 0, "content_filter", "", "", KindContentPolicy},
		{"content_policy_violation", 400, "", "content_policy_violation", "", KindContentPolicy},
		{"anthropic auth", 401, "", "authentication_error", "invalid x-api-key", KindAuth},
		{"anthropic permission", 0, "", "permission_error", "", KindAuth},
		{"403 only", 403, "", "", "", KindAuth},
		{"404", 404, "", "", "model not found", KindNotFound},
		{"anthropic overloaded", 529, "", "overloaded_error", "Overloaded", KindTransient},
		{"anthropic api_error in band", 0, "", "api_error", "Internal server error", KindTransient},
		{"408", 408, "", "", "", KindTransient},
		{"502", 502, "", "", "bad gateway", KindTransient},
		{"other 4xx", 422, "", "invalid_request_error", "bad field", KindInvalidRequest},
		{"in-band unknown", 0, "", "", "something odd", KindUnknown},
	}
	for _, tc := range cases {
		if got := ClassifyFields(tc.status, tc.code, tc.typ, tc.message); got != tc.want {
			t.Errorf("%s: ClassifyFields(%d,%q,%q,%q) = %q, want %q", tc.name, tc.status, tc.code, tc.typ, tc.message, got, tc.want)
		}
	}
}

func TestClassifyTypedErrorWins(t *testing.T) {
	// A typed error's structured fields are authoritative even when its text
	// would read differently to a phrase matcher.
	ae := &APIError{Provider: "openai", StatusCode: 400, Code: "cyber_policy", Message: "maximum context length is 1000", Body: "{}", Kind: KindContentPolicy}
	wrapped := fmt.Errorf("host: %w", ae)
	status, kind := Classify(wrapped)
	if status != 400 || kind != KindContentPolicy {
		t.Fatalf("Classify(typed) = (%d, %q), want (400, content_policy)", status, kind)
	}
	got, ok := AsAPIError(wrapped)
	if !ok || got != ae {
		t.Fatal("AsAPIError did not find the wrapped *APIError")
	}
	// A typed error without a precomputed Kind is classified from its fields.
	status, kind = Classify(&APIError{Provider: "anthropic", StatusCode: 429, Type: "rate_limit_error", Body: "x"})
	if status != 429 || kind != KindRateLimit {
		t.Fatalf("Classify(unkinded typed) = (%d, %q), want (429, rate_limit)", status, kind)
	}
}

// ablation-staged: legacy providers may still return untyped errors.
func TestClassifyLegacyTextFallback(t *testing.T) {
	cases := []struct {
		text       string
		wantStatus int
		want       ErrorKind
	}{
		{"openai: status 429: rate limit exceeded", 429, KindRateLimit},
		{`openai: status 429: {"error":{"code":"insufficient_quota"}}`, 429, KindQuotaExhausted},
		{"anthropic: status 413", 413, KindContextOverflow},
		{"anthropic: status 401: invalid x-api-key", 401, KindAuth},
		{"openai: status 503: upstream unavailable", 503, KindTransient},
		{"openai: status 400: cyber_policy violation", 400, KindContentPolicy},
		{"openai: status 418: teapot", 418, KindInvalidRequest},
		{"This model's maximum context length is 200000 tokens, however you requested 214000", 0, KindContextOverflow},
		{"prompt is too long: 215000 tokens > 200000 maximum", 0, KindContextOverflow},
		{"error: context_length_exceeded", 0, KindContextOverflow},
		{"You exceeded your current quota, please check your plan and billing details.", 0, KindQuotaExhausted},
		{"rate limit exceeded", 0, KindRateLimit},
		{"connection reset by peer", 0, KindTransient},
		{"invalid api key", 0, KindUnknown},
		{"the request took too long", 0, KindUnknown},
	}
	for _, tc := range cases {
		status, kind := Classify(errors.New(tc.text))
		if status != tc.wantStatus || kind != tc.want {
			t.Errorf("Classify(%q) = (%d, %q), want (%d, %q)", tc.text, status, kind, tc.wantStatus, tc.want)
		}
	}
	if status, kind := Classify(nil); status != 0 || kind != "" {
		t.Fatalf("Classify(nil) = (%d, %q), want (0, \"\")", status, kind)
	}
	if _, kind := Classify(fmt.Errorf("dial: %w", syscall.ECONNRESET)); kind != KindTransient {
		t.Fatalf("Classify(ECONNRESET) = %q, want transient", kind)
	}
}

// ablation-staged: legacy quota errors can lack structured fields.
func TestIsQuotaExhaustedText(t *testing.T) {
	positive := []string{
		`{"error":{"code":"insufficient_quota"}}`,
		`RESOURCE_EXHAUSTED`,
		`billing_not_active`,
		`账户余额不足，请充值`,
		`You have reached your usage limit`,
	}
	for _, s := range positive {
		if !IsQuotaExhaustedText(s) {
			t.Errorf("IsQuotaExhaustedText(%q) = false", s)
		}
	}
	negative := []string{
		`status 429: rate limit exceeded`,
		`RESOURCE_EXHAUSTED: rate limit exceeded`,
		`quota exceeded for quota metric GenerateRequestsPerMinutePerProjectPerBaseModel`,
		`rate_limit_error: usage limit reached`,
		`status 401: insufficient_quota`,
		`HTTP 403: billing_hard_limit_reached`,
		`status=503: insufficient_quota`,
		`context length exceeded`,
	}
	for _, s := range negative {
		if IsQuotaExhaustedText(s) {
			t.Errorf("IsQuotaExhaustedText(%q) = true", s)
		}
	}
}

func TestNewHTTPErrorDecodesBodies(t *testing.T) {
	cases := []struct {
		name           string
		status         int
		body           string
		code, typ, msg string
		want           ErrorKind
	}{
		{"openai", 429, ` {"error":{"message":"You exceeded your current quota","type":"insufficient_quota","code":"insufficient_quota"}} `, "insufficient_quota", "insufficient_quota", "You exceeded your current quota", KindQuotaExhausted},
		{"anthropic", 400, `{"type":"error","error":{"type":"invalid_request_error","message":"prompt is too long: 215000 tokens > 200000 maximum"}}`, "", "invalid_request_error", "prompt is too long: 215000 tokens > 200000 maximum", KindContextOverflow},
		{"numeric code", 400, `{"error":{"message":"flagged","code":1301}}`, "1301", "", "flagged", KindInvalidRequest},
		{"string error", 403, `{"error":"forbidden"}`, "", "", "forbidden", KindAuth},
		{"plain text", 502, "bad gateway\n", "", "", "bad gateway", KindTransient},
	}
	for _, tc := range cases {
		e := NewHTTPError("openai", tc.status, []byte(tc.body))
		if e.Code != tc.code || e.Type != tc.typ || e.Message != tc.msg || e.Kind != tc.want {
			t.Errorf("%s: got code=%q type=%q msg=%q kind=%q, want %q %q %q %q", tc.name, e.Code, e.Type, e.Message, e.Kind, tc.code, tc.typ, tc.msg, tc.want)
		}
		if want := fmt.Sprintf("openai: status %d: %s", tc.status, strings.TrimSpace(tc.body)); e.Error() != want {
			t.Errorf("%s: Error() = %q, want legacy %q", tc.name, e.Error(), want)
		}
	}
	inBand := &APIError{Provider: "anthropic", Message: "Overloaded", Type: "overloaded_error"}
	if inBand.Error() != "anthropic: Overloaded" {
		t.Fatalf("in-band Error() = %q", inBand.Error())
	}
}

// The non-200 boundary returns the typed error with the legacy text intact,
// and a Config built without NewProvider (nil HTTPClient) no longer panics.
func TestDoStreamReturnsTypedHTTPError(t *testing.T) {
	srv := fixedWireServer(t, "/", wireError(http.StatusBadRequest, `{"error":{"message":"This model's maximum context length is 128000 tokens","type":"invalid_request_error","code":"context_length_exceeded"}}`))
	cfg := Config{Format: FormatOpenAI, BaseURL: srv.URL, APIKey: "k", Model: "m", MaxRetries: -1, RetryInterval: time.Millisecond}
	_, err := doStream(context.Background(), cfg, srv.URL, []byte(`{}`), func(*http.Request) {}, "openai")
	ae, ok := AsAPIError(err)
	if !ok {
		t.Fatalf("doStream error %T is not *APIError: %v", err, err)
	}
	if ae.StatusCode != 400 || ae.Code != "context_length_exceeded" || ae.Kind != KindContextOverflow {
		t.Fatalf("typed fields = %+v", ae)
	}
	if !strings.HasPrefix(err.Error(), `openai: status 400: {"error":`) {
		t.Fatalf("legacy text changed: %q", err.Error())
	}
}

func TestProviderInBandErrorsAreTyped(t *testing.T) {
	cases := []struct {
		name   string
		format Format
		stream bool
		body   string
		text   string
		want   ErrorKind
	}{
		{"anthropic stream", FormatAnthropic, true, "event: error\ndata: {\"type\":\"error\",\"error\":{\"type\":\"overloaded_error\",\"message\":\"Overloaded\"}}\n\n", "anthropic: Overloaded", KindTransient},
		{"anthropic complete", FormatAnthropic, false, `{"type":"error","error":{"type":"rate_limit_error","message":"slow down"}}`, "anthropic: slow down", KindRateLimit},
		{"openai complete", FormatOpenAI, false, `{"error":{"message":"flagged","type":"invalid_request_error","code":"cyber_policy"}}`, "openai: flagged", KindContentPolicy},
		{"responses stream failed", FormatOpenAIResponses, true, "event: response.failed\ndata: {\"type\":\"response.failed\",\"response\":{\"error\":{\"code\":\"insufficient_quota\",\"message\":\"no credit\"}}}\n\n", "openai-responses: no credit", KindQuotaExhausted},
		{"responses stream error event", FormatOpenAIResponses, true, "event: error\ndata: {\"type\":\"error\",\"code\":\"context_length_exceeded\",\"message\":\"too big\"}\n\n", "openai-responses: too big", KindContextOverflow},
		{"responses complete", FormatOpenAIResponses, false, `{"error":{"message":"bad key","type":"authentication_error"}}`, "openai-responses: bad key", KindAuth},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reply := wireJSON(tc.body)
			if tc.stream {
				reply = wireSSE(tc.body)
			}
			srv := fixedWireServer(t, wirePath(t, tc.format), reply)
			p, err := NewProvider(Config{Format: tc.format, BaseURL: srv.URL, APIKey: "k", Model: "m", EmptyResponseRetries: -1})
			if err != nil {
				t.Fatal(err)
			}
			req := CompletionRequest{Messages: []Message{UserText("go")}}
			var got error
			if tc.stream {
				for _, e := range p.Stream(context.Background(), req) {
					if e != nil {
						got = e
						break
					}
				}
			} else {
				_, _, _, got = p.Complete(context.Background(), req)
			}
			ae, ok := AsAPIError(got)
			if !ok {
				t.Fatalf("error %T is not *APIError: %v", got, got)
			}
			if ae.Kind != tc.want || got.Error() != tc.text {
				t.Fatalf("kind=%q text=%q, want %q %q", ae.Kind, got.Error(), tc.want, tc.text)
			}
		})
	}
}
