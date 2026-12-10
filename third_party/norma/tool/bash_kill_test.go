//go:build !windows

package tool

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func processAlive(pid int) bool {
	if runtime.GOOS == "linux" {
		b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
		if err != nil {
			return false
		}
		i := bytes.LastIndexByte(b, ')')
		return i >= 0 && i+2 < len(b) && b[i+2] != 'Z'
	}
	return syscall.Kill(pid, 0) != syscall.ESRCH
}

func pidsInFile(path string) []int {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var pids []int
	for _, f := range strings.Fields(string(b)) {
		if pid, err := strconv.Atoi(f); err == nil {
			pids = append(pids, pid)
		}
	}
	return pids
}

func readPids(t *testing.T, path string) []int {
	t.Helper()
	pids := pidsInFile(path)
	if len(pids) == 0 {
		t.Fatalf("the command did not record its children in %s", path)
	}
	return pids
}

func assertGone(t *testing.T, pids []int, grace time.Duration) {
	t.Helper()
	deadline := time.Now().Add(grace)
	for {
		var alive []int
		for _, pid := range pids {
			if processAlive(pid) {
				alive = append(alive, pid)
			}
		}
		if len(alive) == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("processes survived the Bash timeout: %v", alive)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func killPids(pids []int) {
	for _, pid := range pids {
		_ = syscall.Kill(-pid, syscall.SIGKILL)
		_ = syscall.Kill(pid, syscall.SIGKILL)
	}
}

func callBashSync(t *testing.T, input map[string]any, limit time.Duration) Result {
	t.Helper()
	raw, _ := json.Marshal(input)
	type outcome struct {
		res Result
		err error
	}
	ch := make(chan outcome, 1)
	go func() {
		res, err := NewBash().Call(context.Background(), raw, &ToolContext{})
		ch <- outcome{res, err}
	}()
	select {
	case o := <-ch:
		if o.err != nil {
			t.Fatalf("Bash: %v", o.err)
		}
		return o.res
	case <-time.After(limit):
		t.Fatalf("Bash did not return within %s: Run is blocked on a pipe held by a process that outlived the shell", limit)
		return Result{}
	}
}

func TestBashSyncTimeoutKillsProcessGroup(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "pids")
	command := fmt.Sprintf(`sleep 30 & p1=$!; sleep 30 & p2=$!; echo $p1 $p2 > %s; wait`, pidFile)

	t.Cleanup(func() { killPids(pidsInFile(pidFile)) })
	res := callBashSync(t, map[string]any{"command": command, "timeout_ms": 300}, 10*time.Second)
	out := res.Flatten()
	if !res.IsError || !strings.Contains(out, "[command timed out after 300ms]") {
		t.Fatalf("expected the unchanged timeout error, got %q (isError=%v)", out, res.IsError)
	}

	assertGone(t, readPids(t, pidFile), 3*time.Second)
}

func TestBashSyncWaitDelayUnblocksPipe(t *testing.T) {
	old := bashWaitDelay
	bashWaitDelay = 200 * time.Millisecond
	t.Cleanup(func() { bashWaitDelay = old })

	pidFile := filepath.Join(t.TempDir(), "pid")
	command := fmt.Sprintf(`set -m; sleep 30 & echo $! > %s; echo started`, pidFile)
	t.Cleanup(func() { killPids(pidsInFile(pidFile)) })

	res := callBashSync(t, map[string]any{"command": command}, 10*time.Second)
	out := res.Flatten()
	if res.IsError || !strings.Contains(out, "started") {
		t.Fatalf("expected the command's own success, got %q (isError=%v)", out, res.IsError)
	}
	readPids(t, pidFile)
}

func TestBashSyncExitOutcomesUnchanged(t *testing.T) {
	cases := []struct {
		name    string
		command string
		want    string
		isError bool
	}{
		{"success", `printf 'out\n'; printf 'err\n' >&2`, "out\nerr\n", false},
		{"nonzero exit", `printf 'partial\n'; exit 3`, "partial\n\n\n[exit code 3]", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := callBashSync(t, map[string]any{"command": tc.command}, 10*time.Second)
			if got := res.Flatten(); got != tc.want || res.IsError != tc.isError {
				t.Fatalf("got %q (isError=%v), want %q (isError=%v)", got, res.IsError, tc.want, tc.isError)
			}
		})
	}
}
