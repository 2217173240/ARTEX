package llm

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
)

func TestWave2ASSEScannerEdgeCases(t *testing.T) {
	big := strings.Repeat("x", 100*1024)
	stream := strings.Join([]string{
		": keepalive comment",
		"event:  alpha  ",
		"data: line1",
		"data:line2",
		"",
		"data: " + big,
		"\r",
		"data: trailing-no-blank",
		"",
		"event: only-event",
		"data: final-no-newline",
	}, "\n")
	// Replace one delimiter with CRLF to cover mixed line endings.
	stream = strings.Replace(stream, "data: line1\n", "data: line1\r\n", 1)
	stream = strings.Replace(stream, "data:line2\n\n", "data:line2\r\n\r\n", 1)

	sc := newSSEScanner(strings.NewReader(stream))
	type ev struct{ event, data string }
	var got []ev
	for {
		e, d, err := sc.next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, ev{e, d})
	}
	want := []ev{
		{"alpha", "line1\nline2"},
		{"", big},
		{"", "trailing-no-blank"},
		{"only-event", ""},
	}
	if len(got) != len(want) {
		t.Fatalf("events=%d want=%d: %+v", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("event %d = (%q, len=%d), want (%q, len=%d)", i, got[i].event, len(got[i].data), want[i].event, len(want[i].data))
		}
	}
}

func TestWave2AOAMessageMarshalParity(t *testing.T) {
	cases := []oaMessage{
		{Role: "tool", Content: "", ToolCallID: "call-1"},
		{Role: "assistant", Content: "hi", ReasoningContent: "think"},
		{Role: "user", Content: "describe", Parts: []oaContentPart{{Type: "image_url", ImageURL: &oaImageURL{URL: "data:image/png;base64,AA=="}}}},
		{Role: "user", Parts: []oaContentPart{{Type: "image_url", ImageURL: &oaImageURL{URL: "https://example.invalid/i.png"}}}},
	}
	for i, m := range cases {
		raw, err := json.Marshal(m)
		if err != nil {
			t.Fatalf("case %d: %v", i, err)
		}
		var obj map[string]any
		if err := json.Unmarshal(raw, &obj); err != nil {
			t.Fatalf("case %d unmarshal: %v", i, err)
		}
		if _, hasContent := obj["content"]; !hasContent {
			t.Fatalf("case %d missing content field: %s", i, raw)
		}
		if len(m.Parts) > 0 {
			if _, ok := obj["content"].([]any); !ok {
				t.Fatalf("case %d expected content array: %s", i, raw)
			}
		} else {
			if s, ok := obj["content"].(string); !ok || s != m.Content {
				t.Fatalf("case %d expected content string %q: %s", i, m.Content, raw)
			}
		}
	}
	_ = bytes.Equal
}

func TestWave2AErrorClassificationEdgeCases(t *testing.T) {
	if _, _, ok := extractLegacyStatus("xstatus 429: nope"); ok {
		t.Fatal("matched non-word-boundary prefix")
	}
	if _, _, ok := extractLegacyStatus("status 4290: nope"); ok {
		t.Fatal("matched 4-digit status")
	}
	if st, _, ok := extractLegacyStatus("wrap status 4290 then status 502: bad gateway"); !ok || st != 502 {
		t.Fatalf("got (%d, %v), want (502, true)", st, ok)
	}
	if st, kind := Classify(errors.New("openai: status 429: quota exceeded for quota metric GenerateRequestsPerMinute")); st != 429 || kind != KindRateLimit {
		t.Fatalf("got (%d, %q), want (429, rate_limit)", st, kind)
	}
	if st, kind := Classify(errors.New("STATUS 401: insufficient_quota")); st != 0 || kind != KindUnknown {
		t.Fatalf("got (%d, %q), want (0, unknown)", st, kind)
	}
	if IsQuotaExhaustedText("HTTP 503: billing_not_active") {
		t.Fatal("503 must not classify as quota exhausted")
	}
	if IsQuotaExhaustedText("RESOURCE_EXHAUSTED: tokens per minute exceeded") {
		t.Fatal("TPM limit must not classify as quota exhausted")
	}
	if !IsQuotaExhaustedText("RESOURCE_EXHAUSTED") {
		t.Fatal("bare RESOURCE_EXHAUSTED should classify as quota exhausted")
	}
	if !IsQuotaExhaustedText("欠费") {
		t.Fatal("Chinese quota marker should classify as quota exhausted")
	}
}
