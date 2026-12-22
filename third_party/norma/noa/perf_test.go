package noa

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

var (
	refRefPattern        = regexp.MustCompile(`^m0*(\d{1,5})$`)
	refBlockIDPattern    = regexp.MustCompile(`^b0*(\d{1,9})$`)
	refTierSuffixPattern = regexp.MustCompile(`\(t\d+\)$`)
)

func refRefToIndex(ref string) (int, bool) {
	m := refRefPattern.FindStringSubmatch(strings.ToLower(strings.TrimSpace(ref)))
	if m == nil {
		return 0, false
	}
	n, err := strconv.Atoi(m[1])
	if err != nil || n < MinRefIndex || n > MaxRefIndex {
		return 0, false
	}
	return n, true
}

func refParseBlockID(s string) (string, bool) {
	s = refTierSuffixPattern.ReplaceAllString(strings.ToLower(strings.TrimSpace(s)), "")
	if m := refBlockIDPattern.FindStringSubmatch(s); m != nil {
		n, err := strconv.Atoi(m[1])
		if err != nil || n < 1 {
			return "", false
		}
		return "b" + strconv.Itoa(n), true
	}
	if n, err := strconv.Atoi(s); err == nil && n >= 1 {
		return "b" + strconv.Itoa(n), true
	}
	return "", false
}

func TestRefToIndexEquivalence(t *testing.T) {
	cases := []string{
		"", " ", "m", "M", "m0", "m00000", "m000000",
		"m1", "M1", " m00001 ", "\tm5\n", "m0000000001",
		"m99999", "m0000099999", "m100000", "m999999999999",
		"m-1", "m+1", "m1a", "a1", "b1", "m 1", "m1.0", "M0042",
	}
	for _, c := range cases {
		got, gotOK := RefToIndex(c)
		want, wantOK := refRefToIndex(c)
		if got != want || gotOK != wantOK {
			t.Fatalf("RefToIndex(%q) = (%d, %v), want (%d, %v)", c, got, gotOK, want, wantOK)
		}
	}
}

func TestParseBlockIDEquivalence(t *testing.T) {
	cases := []string{
		"", " ", "b", "b0", "b0000", "b1", "B005", " b42(T2) ",
		"b12(t123)", "b5(t)", "b5(t1)(t2)", "b0000000001",
		"b999999999", "b1000000000", "b1234567890",
		"5", "005", "+5", "-5", "0", "5(T3)", "abc", "b-1", "b+1",
		"b1 ", "t1", "(t1)", "b5(x1)", "B00007(T0)",
	}
	for _, c := range cases {
		got, gotOK := ParseBlockID(c)
		want, wantOK := refParseBlockID(c)
		if got != want || gotOK != wantOK {
			t.Fatalf("ParseBlockID(%q) = (%q, %v), want (%q, %v)", c, got, gotOK, want, wantOK)
		}
	}
}

type testMemArchiver struct{}

func (testMemArchiver) Write(Tier, string, string, string, []byte) (string, string, error) {
	return "/mem/blk", "blk", nil
}
func (testMemArchiver) Remove(string) error { return nil }

func TestApplyCompressionDuplicateIDFirstMatchAndOrder(t *testing.T) {
	msgs := []CoreMessage{
		{ID: "dup", Role: RoleUser, ContentType: CTText, Text: strings.Repeat("first ", 40)},
		{ID: "dup", Role: RoleUser, ContentType: CTText, Text: strings.Repeat("second_much_longer_payload ", 200)},
		{ID: "m2", Role: RoleAssistant, ContentType: CTText, Text: strings.Repeat("mid ", 40)},
		{ID: "m3", Role: RoleAssistant, ContentType: CTText, Text: strings.Repeat("end ", 40)},
		{ID: "tail", Role: RoleUser, ContentType: CTText, Text: "latest user message"},
	}
	idx := buildMessageIndex(msgs)
	if idx["dup"] != findMessage(msgs, "dup") {
		t.Fatal("buildMessageIndex did not preserve first-match pointer for duplicate ID")
	}
	refs := MessageRefMap{
		ByRaw: map[string]string{"dup": "m00001", "m2": "m00002", "m3": "m00003", "tail": "m00004"},
		ByRef: map[string]string{"m00001": "dup", "m00002": "m2", "m00003": "m3", "m00004": "tail"},
	}
	sorted := sortedByRef(map[string]bool{"m3": true, "dup": true, "unmapped": true, "m2": true}, refs)
	want := []string{"dup", "m2", "m3", "unmapped"}
	if fmt.Sprint(sorted) != fmt.Sprint(want) {
		t.Fatalf("sortedByRef = %v, want %v", sorted, want)
	}

	cfg := DefaultConfig(100000)
	cfg.PreserveRecentMessages = 0
	cfg.PreserveRecentTokens = 0
	cfg.Compress.MinCompressRange = 10
	cfg.Compress.MinSummaryLength = 5
	cfg.Compress.MaxSummaryLength = 500
	res := ApplyCompression(ApplyInput{
		Ranges:   []CompressRange{{StartRef: "m00001", EndRef: "m00003", Topic: "t", Summary: "Summary of test range."}},
		Messages: msgs,
		State:    CompressionState{MessageRefs: refs},
		Config:   cfg,
		CallID:   "c1",
		Archiver: testMemArchiver{},
		Now:      1700000000,
	})
	if len(res.Errors) != 0 || len(res.BlocksCreated) != 1 {
		t.Fatalf("ApplyCompression failed: errors=%v blocks=%d", res.Errors, len(res.BlocksCreated))
	}
	wantTokens := CountMessageTokens(msgs[0], DefaultCountTokens) +
		CountMessageTokens(msgs[2], DefaultCountTokens) +
		CountMessageTokens(msgs[3], DefaultCountTokens)
	if res.BlocksCreated[0].CompressedTokens != wantTokens {
		t.Fatalf("CompressedTokens=%d, want=%d (first-match dup)", res.BlocksCreated[0].CompressedTokens, wantTokens)
	}
}
