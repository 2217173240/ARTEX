package server

import (
	"context"
	"errors"
	"testing"
)

func TestFinishGoalMetFailedWriteDoesNotCancelWorkers(t *testing.T) {
	e := NewEngine(nil)
	task := &Task{ID: "533", Status: "running", notify: make(chan struct{}, 1)}
	execCtx := e.execContextFor(context.Background(), task.ID)

	writeErr := errors.New("injected: status write failed")
	var writes []string
	setStatus := func(id, status string) error {
		if id != task.ID {
			t.Errorf("status write for task %q, want %q", id, task.ID)
		}
		writes = append(writes, status)
		return writeErr
	}

	if e.finishGoalMet(task, setStatus) {
		t.Fatal("a failed durable status write was reported as completion")
	}
	if err := execCtx.Err(); err != nil {
		t.Fatalf("workers were cancelled after a failed status write: %v (cause %v)", err, context.Cause(execCtx))
	}
	if len(writes) != 1 || writes[0] != "done" {
		t.Fatalf("status writes = %v, want exactly one attempt at \"done\"", writes)
	}
	if st := task.lifecycleSnapshot(); st.Status != "running" || st.CompletedAt != 0 {
		t.Fatalf("in-memory lifecycle shows a terminal state: status=%q completed_at=%d", st.Status, st.CompletedAt)
	}
}
