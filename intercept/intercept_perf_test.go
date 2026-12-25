package intercept

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/db"
)

func TestInterceptMatchMultiRuleAndDigest(t *testing.T) {
	rules := []db.InterceptRule{
		{ID: 1, Name: "r1", Enabled: true, Priority: 500, MatchTarget: "tool_input", MatchType: "regex", Pattern: `secret_alpha`, Action: "deny"},
		{ID: 2, Name: "r2", Enabled: true, Priority: 400, MatchTarget: "tool_input", MatchType: "regex", Pattern: `secret_beta`, Action: "ask"},
		{ID: 3, Name: "r3", Enabled: true, Priority: 300, MatchTarget: "tool_input", MatchType: "contains", Pattern: `literal_gamma`, Action: "deny"},
		{ID: 4, Name: "r4", Enabled: true, Priority: 200, MatchTarget: "tool_input", MatchType: "regex", Pattern: `rm\s+-rf`, Action: "deny"},
		{ID: 5, Name: "r5", Enabled: true, Priority: 100, MatchTarget: "tool_name", MatchType: "regex", Pattern: `^DangerousTool$`, Action: "ask"},
	}
	ic := New(nil)
	ic.SetTestConfig(rules, []string{"Bash", "DangerousTool"})

	// Escaped Unicode inside deeply nested JSON (depth > 16) hits rule 4 after rules 1..3 miss.
	deepOpen := strings.Repeat(`{"n":`, 20)
	deepClose := strings.Repeat(`}`, 20)
	payload := []byte(deepOpen + `{"cmd":"\u0072m -rf /tmp/x","num":1e9999,"ok":true,"empty":null}` + deepClose)
	orig := append([]byte(nil), payload...)

	dec, matched, err := ic.Match("Bash", payload)
	if err != nil || !matched || dec.RuleID != 4 || dec.Action != "deny" {
		t.Fatalf("unexpected match: dec=%+v matched=%v err=%v", dec, matched, err)
	}
	wantJSON, _ := json.Marshal(rules[3])
	wantDigest := digestInput(wantJSON)
	if dec.ConfigDigest != wantDigest {
		t.Fatalf("configDigest=%s want=%s", dec.ConfigDigest, wantDigest)
	}
	if !bytes.Equal(payload, orig) {
		t.Fatal("input payload was mutated")
	}

	// Repeated match returns identical deterministic digest.
	dec2, matched2, err2 := ic.Match("Bash", payload)
	if err2 != nil || !matched2 || dec2.ConfigDigest != wantDigest {
		t.Fatalf("digest not deterministic: dec2=%+v matched=%v err=%v", dec2, matched2, err2)
	}

	// Invalid / trailing JSON must not trigger decoded matching.
	for _, bad := range [][]byte{
		[]byte(`{"cmd":"\u0072m -rf /tmp/x"`),
		[]byte(`{"cmd":"\u0072m -rf /tmp/x"} {}`),
		[]byte(`{"\u0072m -rf /tmp/x":"safe"}`),
	} {
		if d, ok, err := ic.Match("Bash", bad); err != nil || ok {
			t.Fatalf("expected non-match for %q, got dec=%+v ok=%v err=%v", bad, d, ok, err)
		}
	}

	// Raw non-ASCII UTF-8 and surrogate pairs.
	surrogate := []byte(`{"note":"中文😀","cmd":"\u0072m -rf"}`)
	if d, ok, err := ic.Match("Bash", surrogate); err != nil || !ok || d.RuleID != 4 {
		t.Fatalf("expected match for surrogate/utf8 input, got dec=%+v ok=%v err=%v", d, ok, err)
	}

	// Contains rule on tool_input works cleanly with lazy rawStr.
	if d, ok, err := ic.Match("Bash", []byte(`{"x":"literal_gamma"}`)); err != nil || !ok || d.RuleID != 3 {
		t.Fatalf("expected contains rule 3 match, got dec=%+v ok=%v err=%v", d, ok, err)
	}

	// Tool-name regex still matches.
	if d, ok, err := ic.Match("DangerousTool", []byte(`{}`)); err != nil || !ok || d.RuleID != 5 {
		t.Fatalf("expected tool_name rule 5 match, got dec=%+v ok=%v err=%v", d, ok, err)
	}

	// Raw JSON with invalid UTF-8 byte preserves Decoder replacement behavior.
	invalidUTF8 := []byte("{\"cmd\":\"\xff\"}")
	if d, ok, err := ic.Match("Bash", invalidUTF8); err != nil || ok {
		t.Fatalf("expected non-match for invalid utf8 input, got dec=%+v ok=%v err=%v", d, ok, err)
	}
}
