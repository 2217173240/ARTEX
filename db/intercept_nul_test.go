package db

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

// nulPayload carries a raw NUL byte, a literal backslash-u-0000 sequence, and a
// Windows path whose backslashes must survive storage.
const nulPayload = "curl 'http://app.example.com/get?file=../../etc/passwd\x00.png&raw=\\u0000&url=/x/..\\backups'"

// nulPayloadStored is nulPayload as the approval row shows it in jsonb.
const nulPayloadStored = "curl 'http://app.example.com/get?file=../../etc/passwd.png&raw=\\u0000&url=/x/..\\backups'"

func TestInterceptCleanHelpers(t *testing.T) {
	if got := interceptText("wor\x00ker \xff /x/..\\backups"); got != "wor\ufffdker \ufffd /x/..\\backups" {
		t.Fatalf("interceptText = %q", got)
	}
	if got := string(interceptInput(nil)); got != "{}" {
		t.Fatalf("interceptInput(nil) = %q, want {}", got)
	}
	for name, tc := range map[string]struct{ in, want string }{
		"nul escape":     {string(mustMarshalNulInput(t)), nulPayloadStored},
		"lone surrogate": {`{"command":"a\ud800b \\ud800"}`, "a\ufffdb \\ud800"},
		"invalid UTF-8":  {"{\"command\":\"a\xffb\"}", "a\ufffdb"},
		"surrogate pair": {`{"command":"a\ud83d\ude00b"}`, "a\U0001F600b"},
	} {
		t.Run(name, func(t *testing.T) {
			cleaned := interceptInput([]byte(tc.in))
			if strings.Contains(string(cleaned), `\u0000`) && name == "nul escape" {
				// Only literal \\u0000 may remain.
				if strings.Contains(string(cleaned), `passwd\u0000`) {
					t.Fatalf("raw NUL escape survived: %s", cleaned)
				}
			}
			var decoded struct {
				Command string      `json:"command"`
				N       json.Number `json:"n"`
			}
			if err := json.Unmarshal(cleaned, &decoded); err != nil {
				t.Fatalf("unmarshal %s: %v", cleaned, err)
			}
			if decoded.Command != tc.want {
				t.Fatalf("decoded command = %q, want %q", decoded.Command, tc.want)
			}
			if name == "nul escape" && decoded.N != "12345678901234567890" {
				t.Fatalf("json.Number precision lost: %q", decoded.N)
			}
		})
	}
}

func mustMarshalNulInput(t *testing.T) []byte {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"command": nulPayload, "n": json.Number("12345678901234567890")})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `passwd\u0000.png`) {
		t.Fatalf("precondition: input must carry NUL escape, got %s", raw)
	}
	return raw
}

func nulAudit() *InterceptAudit {
	return &InterceptAudit{
		RunID:           "run",
		ToolUseID:       "call",
		Correlation:     "exact",
		InitialAction:   "ask",
		ExecutionStatus: "not_started",
		UserMessage:     nulPayload,
	}
}

func checkNULRow(t *testing.T, d *DB, id int64) *InterceptDetail {
	t.Helper()
	got, err := d.GetInterceptDetail(id)
	if err != nil || got == nil || got.Audit == nil {
		t.Fatalf("row %d: %+v, %v", id, got, err)
	}
	var in struct {
		Command string      `json:"command"`
		N       json.Number `json:"n"`
	}
	if err := json.Unmarshal(got.ToolInput, &in); err != nil {
		t.Fatal(err)
	}
	if in.Command != nulPayloadStored || in.N != "12345678901234567890" {
		t.Fatalf("stored input = %q, %s", in.Command, in.N)
	}
	if got.Audit.UserMessage != nulPayloadStored {
		t.Fatalf("stored audit message = %q", got.Audit.UserMessage)
	}
	if got.AgentName != "wor\ufffdker" || got.ToolName != "Ba\ufffdsh" || got.Reason != "why\ufffd /x/..\\backups" {
		t.Fatalf("stored text = %q, %q, %q", got.AgentName, got.ToolName, got.Reason)
	}
	return got
}

// PostgreSQL refuses a NUL in jsonb (22P05) and in text (22021). Every write of
// an approval row must accept a payload carrying one.
func TestInterceptRowsTakeNULBytes(t *testing.T) {
	const agent, tool, reason = "wor\x00ker", "Ba\x00sh", "why\x00 /x/..\\backups"
	d := openTestDB(t)
	task, err := d.CreateTask("nul intercept", "goal", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.DeleteTask(task.ID) })
	taskID := fmt.Sprint(task.ID)
	input := mustMarshalNulInput(t)

	t.Run("pending, decided and completed", func(t *testing.T) {
		id, err := d.CreateInterceptPending(0, 0, taskID, agent, tool, input, reason, nulAudit())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _, _ = d.Exec(`DELETE FROM intercept_pending WHERE id=$1`, id) })
		checkNULRow(t, d, id)
		if ok, err := d.ResolveIntercept(id, "allowed", "allow", "ok\x00 ..\\backups", "manual"); err != nil || !ok {
			t.Fatalf("resolve: %v, %v", ok, err)
		}
		if err := d.CompleteIntercept(id, "run", "call", "success", "\x7fELF\x00\x01 C:\\backups \\u0000", false); err != nil {
			t.Fatal(err)
		}
		got := checkNULRow(t, d, id)
		if got.Audit.ExecutionStatus != "success" || got.Audit.Output != "\x7fELF\x01 C:\\backups \\u0000" {
			t.Fatalf("completed audit = %q, %q", got.Audit.ExecutionStatus, got.Audit.Output)
		}
		if got.Audit.DecisionReason != "ok ..\\backups" {
			t.Fatalf("decision_reason = %q", got.Audit.DecisionReason)
		}
	})

	t.Run("already decided", func(t *testing.T) {
		id, err := d.CreateDecidedIntercept(0, 0, taskID, agent, tool, input, "denied", reason, nulAudit())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _, _ = d.Exec(`DELETE FROM intercept_pending WHERE id=$1`, id) })
		checkNULRow(t, d, id)
	})
}

func TestInterceptInputTakesWhatJSONBRefuses(t *testing.T) {
	d := openTestDB(t)
	task, err := d.CreateTask("jsonb intercept", "goal", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.DeleteTask(task.ID) })
	taskID := fmt.Sprint(task.ID)

	for name, c := range map[string]struct{ input, want string }{
		"lone surrogate": {`{"command":"a\ud800b \\ud800"}`, "a\ufffdb \\ud800"},
		"invalid UTF-8":  {"{\"command\":\"a\xffb\"}", "a\ufffdb"},
		"surrogate pair": {`{"command":"a\ud83d\ude00b"}`, "a\U0001F600b"},
		"empty":          {"", ""},
	} {
		t.Run(name, func(t *testing.T) {
			id, err := d.CreateInterceptPending(0, 0, taskID, "worker", "Bash", []byte(c.input), "why")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _, _ = d.Exec(`DELETE FROM intercept_pending WHERE id=$1`, id) })
			got, err := d.GetInterceptDetail(id)
			if err != nil || got == nil {
				t.Fatalf("read back: %+v, %v", got, err)
			}
			var in struct {
				Command string `json:"command"`
			}
			if err := json.Unmarshal(got.ToolInput, &in); err != nil || in.Command != c.want {
				t.Fatalf("stored input = %q, %v; want %q", in.Command, err, c.want)
			}
		})
	}
}

func TestInsertLLMRecordTakesInvalidUTF8AndNUL(t *testing.T) {
	d := openTestDB(t)
	profile := fmt.Sprintf("wire-bytes-%d", time.Now().UnixNano())
	t.Cleanup(func() { _, _ = d.Exec(`DELETE FROM llm_records WHERE profile_name=$1`, profile) })

	for name, rec := range map[string]LLMRecord{
		"truncated utf8": {Model: "fixture", ProfileName: profile, SessionID: "s1", Status: "ok", RawResponse: "abc\xe4\xb8"},
		"latin-1 body":   {Model: "fixture", ProfileName: profile, SessionID: "s2", Status: "ok", RawRequest: "req\xe9", RawResponse: "<h1>Erreur \xe9</h1>"},
		"nul byte":       {Model: "fixture", ProfileName: profile, SessionID: "s3", Status: "ok", RawResponse: "data: a\x00b\n\n"},
		"latin-1 error":  {Model: "fixture", ProfileName: profile, SessionID: "s4", Status: "error", Error: "status 502: Erreur \xe9\x00"},
	} {
		t.Run(name, func(t *testing.T) {
			r := rec
			if err := d.InsertLLMRecord(&r); err != nil {
				t.Fatalf("InsertLLMRecord(%s): %v", name, err)
			}
		})
	}

	var count int
	if err := d.QueryRow(`SELECT count(*) FROM llm_records WHERE profile_name=$1`, profile).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 4 {
		t.Fatalf("llm_records rows = %d, want 4", count)
	}
}
