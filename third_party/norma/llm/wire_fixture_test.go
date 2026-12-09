package llm

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type wireReply struct {
	status      int
	contentType string
	body        string
}

func wireJSON(body string) wireReply { return wireReply{http.StatusOK, "application/json", body} }
func wireSSE(body string) wireReply  { return wireReply{http.StatusOK, "text/event-stream", body} }

func wireError(status int, body string) wireReply { return wireReply{status, "application/json", body} }

func sse(lines ...string) string { return strings.Join(lines, "\n") + "\n" }

func event(name, data string) string { return "event: " + name + "\ndata: " + data + "\n" }

func wireServer(t *testing.T, path string, respond func(*http.Request) wireReply) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != path {
			t.Errorf("received %s %s, want POST %s", r.Method, r.URL.Path, path)
			http.NotFound(w, r)
			return
		}
		reply := respond(r)
		w.Header().Set("Content-Type", reply.contentType)
		w.WriteHeader(reply.status)
		if _, err := io.WriteString(w, reply.body); err != nil {
			t.Errorf("write fixture response: %v", err)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func fixedWireServer(t *testing.T, path string, reply wireReply) *httptest.Server {
	t.Helper()
	return wireServer(t, path, func(*http.Request) wireReply { return reply })
}

// captureWire sends the decoded request to the test goroutine before replying.
func captureWire(t *testing.T, path string, reply wireReply) (*httptest.Server, <-chan map[string]any) {
	t.Helper()
	requests := make(chan map[string]any, 1)
	srv := wireServer(t, path, func(r *http.Request) wireReply {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode request: %v", err)
		}
		select {
		case requests <- body:
		default:
			t.Error("unexpected additional request")
		}
		return reply
	})
	return srv, requests
}

func wirePath(t *testing.T, format Format) string {
	t.Helper()
	switch format {
	case FormatAnthropic:
		return "/v1/messages"
	case FormatOpenAI:
		return "/chat/completions"
	case FormatOpenAIResponses:
		return "/responses"
	default:
		t.Fatalf("unknown wire format %q", format)
		return ""
	}
}
