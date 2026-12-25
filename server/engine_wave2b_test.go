package server

import (
	"context"
	"encoding/json"
	"regexp"
	"testing"
	"time"

	"github.com/Autumn-27/artex/db"
)

func TestBroadcasterSubscribeEncodedAndLogSinkEncoded(t *testing.T) {
	b := NewBroadcaster()
	ch1, unsub1 := b.SubscribeEncoded("t1")
	defer unsub1()
	ch2, unsub2 := b.SubscribeEncoded("t1")
	defer unsub2()

	nid := int64(77)
	act := db.Activity{ID: 12, NodeID: &nid, Worker: "w1", Kind: "text", Summary: "hello"}
	b.Publish("t1", act)
	want, _ := json.Marshal(activityDTO(act))
	for _, ch := range []<-chan *encodedActivity{ch1, ch2} {
		got := <-ch
		if got.id != 12 || got.nodeID == nil || *got.nodeID != 77 || string(got.bytes()) != string(want) {
			t.Fatalf("encodedActivity mismatch: got=%+v want=%s", got, want)
		}
	}

	sink := &logSinkT{cap: 10, subs: map[chan LogLine]struct{}{}, encSubs: map[chan *encodedLogLine]struct{}{}}
	lch1, lunsub1 := sink.subscribeEncoded()
	defer lunsub1()
	lch2, lunsub2 := sink.subscribeEncoded()
	defer lunsub2()
	sink.add(LogLine{TS: "2026-12-22T00:00:00Z", Level: "info", Tag: "sys", Text: "[sys] ok"})
	l1, l2 := <-lch1, <-lch2
	if l1.seq != 1 || l2.seq != 1 || string(l1.bytes()) != string(l2.bytes()) {
		t.Fatalf("encodedLogLine mismatch: %+v vs %+v", l1, l2)
	}
}

func TestCompleteTargetMatchParity(t *testing.T) {
	re := regexp.MustCompile(`([a-zA-Z0-9-]+(?:\.[a-zA-Z0-9-]+)+)(?::([0-9]{1,5}))?`)
	cases := []struct {
		text   string
		wantOK bool
		wantG1 string
		wantG2 string
	}{
		{"visit example.com:8443 now", true, "example.com", "8443"},
		{"visit example.com now", true, "example.com", ""},
		{"visit example.com. next", true, "example.com", ""},
		{"visit example.com:844391", false, "example.com", "84439"},
		{"visit example.com_test", false, "example.com", ""},
	}
	for _, tc := range cases {
		m, ok := completeTargetMatch(re, tc.text)
		if ok != tc.wantOK || len(m) < 3 || m[1] != tc.wantG1 || m[2] != tc.wantG2 {
			t.Fatalf("completeTargetMatch(%q)=(%v,%v), want (%q,%q,%v)", tc.text, m, ok, tc.wantG1, tc.wantG2, tc.wantOK)
		}
	}
}

func TestFinishGoalMetGuardedDoesNotOverwriteTerminalTimeout(t *testing.T) {
	e := NewEngine(nil)
	task := &Task{ID: "901", Status: "running", notify: make(chan struct{}, 1)}
	execCtx := e.execContextFor(context.Background(), task.ID)

	calls := 0
	setGuarded := func(id, status string) (bool, error) {
		calls++
		if id != task.ID || status != "done" {
			t.Errorf("unexpected call (%q, %q)", id, status)
		}
		// Simulate timeout winning the CAS before plannerLoop finishes.
		task.updateLifecycle(func(st *taskLifecycleState) {
			st.Status = "timeout"
			st.CompletedAt = time.Now().Unix()
		})
		return false, nil
	}
	if e.finishGoalMetGuarded(task, setGuarded) {
		t.Fatal("finishGoalMetGuarded reported win when guarded CAS returned false")
	}
	if calls != 1 {
		t.Fatalf("guarded CAS calls = %d, want 1", calls)
	}
	if st := task.lifecycleSnapshot(); st.Status != "timeout" {
		t.Fatalf("status overwritten to %q, want timeout", st.Status)
	}
	if execCtx.Err() != nil {
		t.Fatalf("execCtx cancelled despite guarded CAS losing: %v", execCtx.Err())
	}
}

func TestFinishGoalMetGuardedCancelsWorkersOnWin(t *testing.T) {
	e := NewEngine(nil)
	task := &Task{ID: "902", Status: "running", notify: make(chan struct{}, 1)}
	execCtx := e.execContextFor(context.Background(), task.ID)

	setGuarded := func(id, status string) (bool, error) {
		task.updateLifecycle(func(st *taskLifecycleState) {
			st.Status = status
			st.CompletedAt = time.Now().Unix()
		})
		return true, nil
	}
	if !e.finishGoalMetGuarded(task, setGuarded) {
		t.Fatal("finishGoalMetGuarded returned false on win")
	}
	if execCtx.Err() == nil {
		t.Fatal("execCtx was not cancelled after guarded CAS won")
	}
}
