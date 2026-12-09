package db

import "testing"

func TestSeverityRankOrdering(t *testing.T) {
	t.Parallel()
	if !(SeverityRank(SeverityCritical) > SeverityRank(SeverityHigh) &&
		SeverityRank(SeverityHigh) > SeverityRank(SeverityMedium) &&
		SeverityRank(SeverityMedium) > SeverityRank(SeverityLow) &&
		SeverityRank(SeverityLow) > SeverityRank("") &&
		SeverityRank("") == SeverityRank("unknown")) {
		t.Fatalf("unexpected severity rank ordering: critical=%d high=%d medium=%d low=%d empty=%d unknown=%d",
			SeverityRank(SeverityCritical), SeverityRank(SeverityHigh), SeverityRank(SeverityMedium),
			SeverityRank(SeverityLow), SeverityRank(""), SeverityRank("unknown"))
	}
}

func TestTaskLifecycleValidationAndPhase(t *testing.T) {
	t.Parallel()
	valid := []struct {
		task Task
		want TaskPhase
	}{
		{Task{Status: "created"}, TaskPhaseCreated},
		{Task{Status: "running"}, TaskPhaseRunning},
		{Task{Status: "running", Paused: true}, TaskPhasePaused},
		{Task{Status: "running", Queued: true}, TaskPhaseQueued},
		{Task{Status: "done"}, TaskPhaseDone},
		{Task{Status: "failed"}, TaskPhaseFailed},
		{Task{Status: "timeout"}, TaskPhaseTimeout},
	}
	for _, tc := range valid {
		if err := tc.task.ValidateLifecycle(); err != nil {
			t.Errorf("ValidateLifecycle(%+v) unexpected error: %v", tc.task, err)
		}
		if got := tc.task.Phase(); got != tc.want {
			t.Errorf("Phase(%+v) = %q, want %q", tc.task, got, tc.want)
		}
	}

	invalid := []Task{
		{ID: 1, Status: "unknown"},
		{ID: 2, Status: "running", Paused: true, Queued: true},
		{ID: 3, Status: "done", Paused: true},
		{ID: 4, Status: "failed", Queued: true},
		{ID: 5, Status: "timeout", Paused: true, Queued: true},
	}
	for _, task := range invalid {
		if err := task.ValidateLifecycle(); err == nil {
			t.Errorf("ValidateLifecycle(%+v) expected error, got nil", task)
		}
	}

	if err := ValidateTaskTransition(TaskStatusCreated, TaskStatusRunning); err != nil {
		t.Errorf("created->running: %v", err)
	}
	if err := ValidateTaskTransition(TaskStatusTimeout, TaskStatusRunning); err != nil {
		t.Errorf("timeout->running reopen: %v", err)
	}
	if err := ValidateTaskTransition(TaskStatusDone, TaskStatusCreated); err == nil {
		t.Error("expected done->created transition to be rejected")
	}
	if err := ValidateTaskTransition(TaskStatus("bogus"), TaskStatusRunning); err == nil {
		t.Error("expected bogus source status transition to be rejected")
	}
}

func TestParseFindingStatusAndNodeKind(t *testing.T) {
	t.Parallel()
	if s, err := ParseFindingStatus(FindingConfirmed); err != nil || !s.Valid() || s.IsExcluded() {
		t.Fatalf("ParseFindingStatus(confirmed) = %q, %v", s, err)
	}
	if s, err := ParseFindingStatus(FindingFalsePositive); err != nil || !s.IsExcluded() {
		t.Fatalf("ParseFindingStatus(false_positive) = %q, %v", s, err)
	}
	if _, err := ParseFindingStatus("bogus"); err == nil {
		t.Fatal("expected invalid finding status error")
	}
	if k, err := ParseNodeKind(KindFinding); err != nil || !k.Valid() {
		t.Fatalf("ParseNodeKind(finding) = %q, %v", k, err)
	}
	if _, err := ParseNodeKind("bogus"); err == nil {
		t.Fatal("expected invalid node kind error")
	}
}
