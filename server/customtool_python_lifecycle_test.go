package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func pythonFixture(t *testing.T) string {
	t.Helper()
	if configured := os.Getenv("ARTEX_TEST_PYTHON"); configured != "" {
		p, err := exec.LookPath(configured)
		if err != nil {
			t.Fatalf("configured Python interpreter %q unavailable: %v", configured, err)
		}
		return p
	}
	p, err := exec.LookPath("python3")
	if err != nil {
		p, err = exec.LookPath("python")
	}
	if err != nil {
		t.Skip("Python 3 is required for lifecycle fixture")
	}
	return p
}

func TestPythonLifecycleNormalAndStartFailure(t *testing.T) {
	p := pythonFixture(t)
	body, err := execPython(context.Background(), p, "normal", `import json,os,sys
p=json.load(sys.stdin)
print(p['value'],os.environ['TOOL_VALUE'],os.environ['FIXTURE_ENV'],os.getcwd())
safe_ok=(not sys.flags.safe_path if sys.version_info < (3, 11) else bool(getattr(sys.flags, 'safe_path', False)) and os.path.realpath(os.path.dirname(__file__)) not in [os.path.realpath(x) for x in sys.path]) if hasattr(sys.flags, 'safe_path') else os.path.realpath(sys.path[0])==os.path.realpath(os.path.dirname(__file__))
print(len(sys.argv)==1,sys.argv[0]==__file__,safe_ok)
print(p['unicode'])`, map[string]any{"value": "fixture", "unicode": "参数-é"}, t.TempDir(), []string{"FIXTURE_ENV=isolated", "PYTHONIOENCODING=utf-8"}, time.Second*5)
	if err != nil || !strings.Contains(body, "fixture fixture isolated") || !strings.Contains(body, "True True True") || !strings.Contains(body, "参数-é") || strings.Contains(body, "[exit:") {
		t.Fatalf("normal output %q, err %v", body, err)
	}
	body, err = execPython(context.Background(), filepath.Join(t.TempDir(), "missing-python"), "missing", "", nil, t.TempDir(), nil, time.Second)
	if err == nil || !strings.Contains(err.Error(), "[exit:") {
		t.Fatalf("start failure contract %q, %v", body, err)
	}
}

// The descendant holds its inherited pipes until the test releases it or its
// process tree is terminated. Closing the socket makes termination observable.
func pythonChildSocket(t *testing.T) (code string, accept func() *net.TCPConn) {
	t.Helper()
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	code = fmt.Sprintf("import socket; s=socket.create_connection(('127.0.0.1', %d), 15); s.sendall(s.recv(1)); s.close()", listener.Addr().(*net.TCPAddr).Port)
	return code, func() *net.TCPConn {
		t.Helper()
		if err := listener.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
			t.Fatal(err)
		}
		conn, err := listener.AcceptTCP()
		if err != nil {
			t.Fatalf("wait for descendant: %v", err)
		}
		t.Cleanup(func() { conn.Close() })
		if err := conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
			t.Fatal(err)
		}
		return conn
	}
}

func TestPythonLifecycleTree(t *testing.T) {
	p := pythonFixture(t)
	for _, timeout := range []bool{false, true} {
		name := "cancel"
		if timeout {
			name = "timeout"
		}
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			child, accept := pythonChildSocket(t)
			code := `import subprocess
print('started',flush=True)
subprocess.run([` + pythonStringLiteral(p) + `, '-c', ` + pythonStringLiteral(child) + `])`
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			limit := time.Second * 10
			if timeout {
				limit = time.Millisecond * 1500
			}
			type pyResult struct {
				body string
				err  error
			}
			done := make(chan pyResult, 1)
			go func() {
				body, err := execPython(ctx, p, "tree", code, nil, dir, nil, limit)
				done <- pyResult{body: body, err: err}
			}()
			conn := accept()
			start := time.Now()
			if !timeout {
				cancel()
			}
			select {
			case res := <-done:
				if !strings.Contains(res.body, "started") {
					t.Fatalf("lost output: %q", res.body)
				}
				if timeout && (res.err == nil || !strings.Contains(res.err.Error(), "[超时终止]")) {
					t.Fatalf("missing timeout error: body=%q err=%v", res.body, res.err)
				}
				if !timeout && res.err == nil {
					t.Fatalf("expected cancel error: body=%q", res.body)
				}
			case <-time.After(time.Second * 3):
				t.Fatal("cancellation blocked on descendant pipes")
			}
			if time.Since(start) > time.Second*3 {
				t.Fatal("unbounded cancellation")
			}
			var buf [1]byte
			// POSIX process termination closes sockets with FIN (io.EOF);
			// Windows Job Object termination resets them with RST (WSAECONNRESET = 10054).
			const wsaeconnreset = syscall.Errno(10054)
			if n, err := conn.Read(buf[:]); n != 0 || (!errors.Is(err, io.EOF) && !errors.Is(err, syscall.ECONNRESET) && !errors.Is(err, wsaeconnreset)) {
				t.Fatalf("descendant socket after termination: read %d bytes, err %v", n, err)
			}
		})
	}
}

func TestPythonLifecycleAlreadyCanceled(t *testing.T) {
	p := pythonFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	dir := t.TempDir()
	body, err := execPython(ctx, p, "canceled", `open('should-not-exist','w').write('started')`, nil, dir, nil, time.Second)
	if err == nil || !strings.Contains(err.Error(), "[exit:") {
		t.Fatalf("cancel contract: %q, %v", body, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "should-not-exist")); !os.IsNotExist(err) {
		t.Fatal("pre-canceled script executed")
	}
}

func TestPythonLifecycleNormalInheritedPipeBound(t *testing.T) {
	p := pythonFixture(t)
	// Descendants of a normally completed script retain the existing background
	// operation semantics. They must not hold the output collector indefinitely.
	child, accept := pythonChildSocket(t)
	code := `import subprocess
subprocess.Popen([` + pythonStringLiteral(p) + `, '-c', ` + pythonStringLiteral(child) + `])
print('parent finished',flush=True)`
	start := time.Now()
	body, err := execPython(context.Background(), p, "pipe", code, nil, t.TempDir(), nil, time.Second*5)
	elapsed := time.Since(start)
	if err != nil || !strings.Contains(body, "parent finished") {
		t.Fatalf("normal inherited pipe: %q, %v", body, err)
	}
	if elapsed > time.Millisecond*1800 {
		t.Fatalf("output waited for background child: %s", elapsed)
	}
	conn := accept()
	if _, err := conn.Write([]byte{'x'}); err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(conn)
	if err != nil || string(data) != "x" {
		t.Fatalf("background child after parent exit: reply %q, err %v", data, err)
	}
}

func pythonStringLiteral(s string) string { b, _ := json.Marshal(s); return string(b) }
