package llm

import (
	"encoding/json"
	"errors"
	"io"
	"net"
	"regexp"
	"strconv"
	"strings"
	"syscall"
)

// ErrorKind is the provider-neutral class of a model-call failure. Hosts route
// on it (retry, fail over, compact, stop) instead of re-parsing error text.
type ErrorKind string

const (
	KindUnknown         ErrorKind = "unknown"
	KindTransient       ErrorKind = "transient"        // network reset, 408, 5xx, overloaded_error, api_error
	KindRateLimit       ErrorKind = "rate_limit"       // 429, rate_limit_error
	KindQuotaExhausted  ErrorKind = "quota_exhausted"  // 402, insufficient_quota, billing_*, explicit balance/usage-limit text
	KindContextOverflow ErrorKind = "context_overflow" // 413, context_length_exceeded, request_too_large, prompt-too-long text
	KindContentPolicy   ErrorKind = "content_policy"   // cyber_policy, content_policy_violation, invalid_prompt, content_filter
	KindAuth            ErrorKind = "auth"             // 401, 403, authentication_error, permission_error
	KindNotFound        ErrorKind = "not_found"        // 404
	KindInvalidRequest  ErrorKind = "invalid_request"  // any other 4xx
)

// APIError is the typed failure produced at every built-in provider boundary:
// non-200 HTTP responses (StatusCode > 0) and in-band error payloads delivered
// inside a 200 response or an SSE stream (StatusCode == 0).
type APIError struct {
	// Provider is the error prefix of the provider ("anthropic", "openai",
	// "openai-responses").
	Provider string
	// StatusCode is the HTTP status, or 0 for an in-band error.
	StatusCode int
	// Code and Type are the provider's structured error code/type, when present.
	Code string
	Type string
	// Message is the provider's human-readable error message.
	Message string
	// Body is the raw response body (HTTP errors) or raw error frame (in-band).
	Body string
	// Kind is the classification of the structured fields above.
	Kind ErrorKind
	// Err is an optional underlying cause.
	Err error
}

// Error keeps the exact legacy text so existing logs and string matchers are
// unchanged: "<provider>: status <N>: <body>" for HTTP failures and
// "<provider>: <message>" for in-band failures.
func (e *APIError) Error() string {
	if e.StatusCode > 0 {
		return e.Provider + ": status " + strconv.Itoa(e.StatusCode) + ": " + strings.TrimSpace(e.Body)
	}
	return e.Provider + ": " + e.Message
}

// Unwrap returns the underlying cause, if any.
func (e *APIError) Unwrap() error { return e.Err }

// AsAPIError finds an *APIError anywhere in err's chain.
func AsAPIError(err error) (*APIError, bool) {
	var ae *APIError
	if errors.As(err, &ae) && ae != nil {
		return ae, true
	}
	return nil, false
}

// Structured error codes/types, matched case-insensitively and exactly.
var (
	contentPolicyCodes = map[string]bool{
		"cyber_policy": true, "content_policy_violation": true, "invalid_prompt": true, "content_filter": true,
	}
	overflowCodes = map[string]bool{
		"context_length_exceeded": true, "request_too_large": true,
	}
	quotaCodes = map[string]bool{
		"insufficient_quota": true, "quota_exceeded": true, "usage_limit_reached": true, "gousagelimiterror": true,
	}
	rateLimitCodes = map[string]bool{
		"rate_limit_error": true, "rate_limit_exceeded": true, "rate_limited": true,
	}
	authCodes = map[string]bool{
		"authentication_error": true, "permission_error": true, "invalid_api_key": true,
	}
	notFoundCodes = map[string]bool{
		"not_found_error": true, "model_not_found": true,
	}
	transientCodes = map[string]bool{
		"overloaded_error": true, "api_error": true, "server_error": true,
	}
)

// Message phrases, consulted only after structured code/type and status.
var (
	overflowPhrases = []string{
		"prompt is too long", "input is too long", "maximum context", "context length",
		"context_length", "context window", "request_too_large", "request too large",
	}
	// Exact refusal codes only: loose words like "safety"/"content policy" also
	// appear in request-shape errors (safety_identifier, safety_settings).
	contentPolicyPhrases = []string{
		"cyber_policy", "content_policy_violation", "invalid_prompt", "content_filter",
	}
	rateLimitPhrases = []string{
		"rate limit", "rate_limit", "too many requests",
	}
	transientPhrases = []string{
		"overloaded", "connection reset", "broken pipe", "unexpected eof", "server_error",
	}
)

// quotaGuardStatus reports statuses that never mean account exhaustion, even
// when a gateway echoes a quota-looking code: auth failures and server faults.
func quotaGuardStatus(status int) bool {
	return status == 401 || status == 403 || status >= 500
}

// ClassifyFields classifies a provider failure from its structured fields:
// structured code/type first, then HTTP status, and free-text message phrases
// last. status 0 means unknown/in-band.
func ClassifyFields(status int, code, typ, message string) ErrorKind {
	keys := []string{strings.ToLower(strings.TrimSpace(code)), strings.ToLower(strings.TrimSpace(typ))}
	has := func(set map[string]bool) bool {
		for _, k := range keys {
			if k != "" && set[k] {
				return true
			}
		}
		return false
	}
	billing := false
	for _, k := range keys {
		if strings.HasPrefix(k, "billing_") {
			billing = true
		}
	}
	switch {
	case has(contentPolicyCodes):
		return KindContentPolicy
	case has(overflowCodes):
		return KindContextOverflow
	case (has(quotaCodes) || billing) && !quotaGuardStatus(status):
		return KindQuotaExhausted
	case has(rateLimitCodes):
		return KindRateLimit
	case has(authCodes):
		return KindAuth
	case has(notFoundCodes):
		return KindNotFound
	case has(transientCodes):
		return KindTransient
	}

	switch {
	case status == 402:
		return KindQuotaExhausted
	case status == 413:
		return KindContextOverflow
	case status == 401 || status == 403:
		return KindAuth
	case status == 404:
		return KindNotFound
	case status == 408 || status >= 500:
		return KindTransient
	case status == 429:
		if isQuotaExhaustedLower(strings.ToLower(message)) {
			return KindQuotaExhausted
		}
		return KindRateLimit
	}

	lower := strings.ToLower(message)
	containsAny := func(phrases []string) bool {
		for _, p := range phrases {
			if strings.Contains(lower, p) {
				return true
			}
		}
		return false
	}
	switch {
	case containsAny(overflowPhrases):
		return KindContextOverflow
	case containsAny(contentPolicyPhrases):
		return KindContentPolicy
	case isQuotaExhaustedLower(lower):
		return KindQuotaExhausted
	case containsAny(rateLimitPhrases):
		return KindRateLimit
	case status == 0 && containsAny(transientPhrases):
		return KindTransient
	}
	if status >= 400 && status < 500 {
		return KindInvalidRequest
	}
	return KindUnknown
}

func isWordByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_'
}

// extractLegacyStatus extracts the first HTTP status matching `\bstatus (\d{3})\b`
// from the legacy "<provider>: status NNN: <body>" text without regex overhead.
func extractLegacyStatus(msg string) (status int, afterEnd int, ok bool) {
	const prefix = "status "
	offset := 0
	for {
		idx := strings.Index(msg[offset:], prefix)
		if idx < 0 {
			return 0, 0, false
		}
		start := offset + idx
		end := start + len(prefix) + 3
		if (start == 0 || !isWordByte(msg[start-1])) &&
			end <= len(msg) &&
			msg[start+len(prefix)] >= '0' && msg[start+len(prefix)] <= '9' &&
			msg[start+len(prefix)+1] >= '0' && msg[start+len(prefix)+1] <= '9' &&
			msg[start+len(prefix)+2] >= '0' && msg[start+len(prefix)+2] <= '9' &&
			(end == len(msg) || !isWordByte(msg[end])) {
			n := int(msg[start+len(prefix)]-'0')*100 +
				int(msg[start+len(prefix)+1]-'0')*10 +
				int(msg[start+len(prefix)+2]-'0')
			return n, end, true
		}
		offset = start + 1
	}
}

// Classify returns the HTTP status (0 when unknown) and kind of err. Typed
// *APIError values are authoritative. Only errors without one (third-party
// wrappers that flattened the chain to text, network errors) fall back to
// parsing the legacy "status NNN" text and message phrases — once, here.
// A nil error returns (0, "").
func Classify(err error) (status int, kind ErrorKind) {
	if err == nil {
		return 0, ""
	}
	if ae, ok := AsAPIError(err); ok {
		if ae.Kind != "" {
			return ae.StatusCode, ae.Kind
		}
		text := ae.Message
		if ae.Body != "" && ae.Body != ae.Message {
			text = strings.TrimSpace(text + " " + ae.Body)
		}
		return ae.StatusCode, ClassifyFields(ae.StatusCode, ae.Code, ae.Type, text)
	}
	if isTransientNetErr(err) {
		return 0, KindTransient
	}
	msg := err.Error()
	if st, afterEnd, ok := extractLegacyStatus(msg); ok {
		status = st
		// The legacy text is "<prefix>: status NNN: <body>": decode the body's
		// structured code/type the same way the typed boundary does.
		body := strings.TrimPrefix(strings.TrimSpace(msg[afterEnd:]), ":")
		if kind := NewHTTPError("", status, []byte(strings.TrimSpace(body))).Kind; kind != KindInvalidRequest && kind != KindUnknown {
			return status, kind
		}
	}
	return status, ClassifyFields(status, "", "", msg)
}

// isTransientNetErr recognises connection-level failures that are safe to
// retry: resets, broken pipes, refused connections, truncated reads and
// network timeouts.
func isTransientNetErr(err error) bool {
	if errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.ECONNREFUSED) ||
		errors.Is(err, syscall.EPIPE) || errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}

// Quota-text matchers. Semantics are owned here; the host's
// IsQuotaExhaustedMessage delegates to IsQuotaExhaustedText.
// Patterns match pre-lowercased input inside isQuotaExhaustedLower.
var nonFailoverHTTPStatus = regexp.MustCompile(`(?:status(?:\s+code)?|http(?:\s+status)?)\s*[=:]?\s*(?:401|403|5\d\d)\b`)
var transientQuotaLimit = regexp.MustCompile(`(?:\b(?:rpm|tpm|rpd|qps)\b|quota[_\s-]*metric|rate[_\s-]*limit|too many requests|(?:requests?|tokens?)\s+(?:per|/)\s*(?:second|minute)|(?:per|/)\s*(?:second|minute)\s+(?:requests?|tokens?)|generate[_\s-]*requests[_\s-]*per[_\s-]*(?:minute|second)|tokens?[_\s-]*per[_\s-]*(?:minute|second))`)

var quotaExhaustedMarkers = []string{
	"insufficient_quota", "quota_exceeded", "quota exceeded", "quota exhausted", "quota has been exhausted",
	"exceeded your current quota", "billing_hard_limit_reached",
	"billing hard limit", "billing_not_active", "credit balance", "insufficient credit",
	"insufficient balance", "balance is too low", "payment required", "status 402",
	"gousagelimiterror", "usage limit reached", "usage_limit_reached",
	"usage limit exceeded", "exceeded your usage limit", "reached your usage limit",
	"余额不足", "额度不足", "额度已用尽", "欠费",
}

func mayMatchTransientQuotaLimit(lower string) bool {
	return strings.Contains(lower, "rpm") ||
		strings.Contains(lower, "tpm") ||
		strings.Contains(lower, "rpd") ||
		strings.Contains(lower, "qps") ||
		strings.Contains(lower, "metric") ||
		strings.Contains(lower, "rate") ||
		strings.Contains(lower, "too many") ||
		strings.Contains(lower, "per") ||
		strings.Contains(lower, "/")
}

// IsQuotaExhaustedText deliberately recognizes only explicit balance, billing,
// credit, quota, or account/plan usage-limit exhaustion signals. Generic
// 429/rate-limit text, authentication failures, network errors, and server
// failures are excluded.
func IsQuotaExhaustedText(message string) bool {
	return isQuotaExhaustedLower(strings.ToLower(message))
}

func isQuotaExhaustedLower(message string) bool {
	matched := false
	for _, marker := range quotaExhaustedMarkers {
		if strings.Contains(message, marker) {
			matched = true
			break
		}
	}
	isResourceExhausted := false
	if !matched {
		// gRPC RESOURCE_EXHAUSTED is overloaded for both account quota and ordinary
		// request-rate limiting. Preserve it as an explicit exhaustion signal only
		// when the same error does not identify a transient rate limit.
		if !strings.Contains(message, "resource_exhausted") ||
			strings.Contains(message, "rate limit") ||
			strings.Contains(message, "too many requests") {
			return false
		}
		isResourceExhausted = true
	}
	// Authentication/authorization and provider-side 5xx failures never rotate,
	// even when a gateway happens to echo a quota-looking phrase in the body.
	if (strings.Contains(message, "status") || strings.Contains(message, "http")) &&
		nonFailoverHTTPStatus.MatchString(message) {
		return false
	}
	// Provider APIs frequently describe an ordinary rate limit as "quota
	// exceeded", especially Google-style responses containing a quota metric.
	// These limits recover with time and must stay on the current provider.
	if mayMatchTransientQuotaLimit(message) && transientQuotaLimit.MatchString(message) {
		return false
	}
	return matched || isResourceExhausted
}

// NewHTTPError builds the typed error for a non-200 provider response. It
// decodes the OpenAI shape {"error":{"message","type","code"}} and the
// Anthropic shape {"type":"error","error":{"type","message"}} (plus gateways
// that send a bare string error or top-level message/code); undecodable bodies
// keep the raw text as Message.
func NewHTTPError(provider string, status int, body []byte) *APIError {
	raw := strings.TrimSpace(string(body))
	code, typ, message := decodeErrorBody(body)
	parsed := message != "" || code != "" || typ != ""
	if message == "" {
		message = raw
	}
	text := message
	if parsed && raw != message {
		text = message + " " + raw
	}
	return &APIError{
		Provider:   provider,
		StatusCode: status,
		Code:       code,
		Type:       typ,
		Message:    message,
		Body:       raw,
		Kind:       ClassifyFields(status, code, typ, text),
	}
}

// newInBandError builds the typed error for an error payload delivered inside
// a 200 response body or an SSE frame.
func newInBandError(provider, code, typ, message, raw string) *APIError {
	text := message
	if raw != "" && raw != message {
		text = message + " " + raw
	}
	return &APIError{
		Provider: provider,
		Code:     code,
		Type:     typ,
		Message:  message,
		Body:     raw,
		Kind:     ClassifyFields(0, code, typ, text),
	}
}

// errorCode accepts a JSON string or number code (gateways disagree).
type errorCode string

func (c *errorCode) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err == nil {
		*c = errorCode(s)
		return nil
	}
	var n json.Number
	if err := json.Unmarshal(b, &n); err == nil {
		*c = errorCode(n.String())
		return nil
	}
	*c = ""
	return nil
}

// inBandError is the decode target for an error object in a response or
// stream frame. Code tolerates string or numeric values.
type inBandError struct {
	Message string    `json:"message"`
	Type    string    `json:"type"`
	Code    errorCode `json:"code"`
}

func decodeErrorBody(body []byte) (code, typ, message string) {
	var env struct {
		Type    string          `json:"type"`
		Message string          `json:"message"`
		Code    errorCode       `json:"code"`
		Error   json.RawMessage `json:"error"`
	}
	if json.Unmarshal(body, &env) != nil {
		return "", "", ""
	}
	if len(env.Error) > 0 {
		var obj inBandError
		if json.Unmarshal(env.Error, &obj) == nil && (obj.Message != "" || obj.Type != "" || obj.Code != "") {
			return string(obj.Code), obj.Type, obj.Message
		}
		var s string
		if json.Unmarshal(env.Error, &s) == nil && s != "" {
			return string(env.Code), "", s
		}
	}
	typ = env.Type
	if typ == "error" {
		typ = ""
	}
	return string(env.Code), typ, env.Message
}
