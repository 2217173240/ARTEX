package tool

import (
	"strconv"
	"strings"
	"testing"
)

func TestMonitorExitNoteStatusFollowsExitCode(t *testing.T) {
	zero, three := 0, 3
	for _, tc := range []struct {
		name string
		exit *int
		want TaskStatus
	}{
		{"exited 0", &zero, TaskCompleted},
		{"exited 3", &three, TaskFailed},
		{"exit unknown", nil, TaskCompleted},
	} {
		s := &ptySession{id: "mon-1", command: "tail -f app.log", exitCode: tc.exit}
		status, summary := monitorExitNote(s, "tail\n")
		if status != tc.want {
			t.Errorf("%s: status = %q, want %q", tc.name, status, tc.want)
		}
		if !strings.Contains(summary, "监听会话 mon-1") || !strings.Contains(summary, "已结束(exit") {
			t.Errorf("%s: unexpected summary: %q", tc.name, summary)
		}
		wantExit := "?"
		if tc.exit != nil {
			wantExit = strconv.Itoa(*tc.exit)
		}
		if !strings.Contains(summary, "exit "+wantExit) {
			t.Errorf("%s: summary missing exit code %q: %q", tc.name, wantExit, summary)
		}
		if got := sessionNoteStatus(false, tc.exit); got != tc.want {
			t.Errorf("%s: sessionNoteStatus(false) = %q, want %q", tc.name, got, tc.want)
		}
	}
	if got := sessionNoteStatus(true, &three); got != TaskCompleted {
		t.Fatalf("running session status = %q, want %q", got, TaskCompleted)
	}
}
