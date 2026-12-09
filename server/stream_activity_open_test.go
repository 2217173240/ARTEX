package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

type activityOpenFlushRecorder struct {
	*httptest.ResponseRecorder
	notify func()
}

func (r *activityOpenFlushRecorder) Flush() {
	r.ResponseRecorder.Flush()
	if r.notify != nil {
		r.notify()
	}
}

// TestStreamActivityOpensBeforeReplay ensures streamActivity flushes an initial
// SSE comment line before running history replay queries so clients do not sit
// in "reconnecting" until the first live event arrives.
func TestStreamActivityOpensBeforeReplay(t *testing.T) {
	s := streamAuthFixture(t)
	task, err := s.m.CreateTask("activity stream open", "goal", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.m.pg.SetSetting(authPassKey, "sse-open-secret"); err != nil {
		t.Fatal(err)
	}
	token, err := s.signAdminJWT("sse-open-secret")
	if err != nil {
		t.Fatal(err)
	}

	rec := httptest.NewRecorder()
	first := make(chan string, 1)
	w := &activityOpenFlushRecorder{
		ResponseRecorder: rec,
		notify: func() {
			select {
			case first <- rec.Body.String():
			default:
			}
		},
	}
	ctx, cancel := context.WithCancel(context.Background())
	req := httptest.NewRequest(http.MethodGet, "/api/exploration/activity/stream?task="+task.ID, nil).WithContext(ctx)
	req.AddCookie(&http.Cookie{Name: "artex_token", Value: token})

	done := make(chan struct{})
	go func() {
		s.streamActivity(w, req)
		close(done)
	}()
	defer func() {
		cancel()
		<-done
	}()

	select {
	case body := <-first:
		if body != ": ok\n\n" {
			t.Fatalf("first flush wrote %q, want %q", body, ": ok\n\n")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("activity stream flushed nothing within 3s")
	}
}
