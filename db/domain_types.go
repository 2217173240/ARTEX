package db

import (
	"fmt"
	"strings"
)

// TaskStatus is the persisted lifecycle status stored in tasks.status.
type TaskStatus string

const (
	TaskStatusCreated TaskStatus = "created"
	TaskStatusRunning TaskStatus = "running"
	TaskStatusDone    TaskStatus = "done"
	TaskStatusFailed  TaskStatus = "failed"
	TaskStatusTimeout TaskStatus = "timeout"
)

// Valid reports whether s is a known persisted task status.
func (s TaskStatus) Valid() bool {
	switch s {
	case TaskStatusCreated, TaskStatusRunning, TaskStatusDone, TaskStatusFailed, TaskStatusTimeout:
		return true
	}
	return false
}

// IsTerminal reports whether s is a finished task status.
func (s TaskStatus) IsTerminal() bool {
	return s == TaskStatusDone || s == TaskStatusFailed || s == TaskStatusTimeout
}

// String returns the string representation of s.
func (s TaskStatus) String() string { return string(s) }

// ParseTaskStatus validates and converts a raw persisted status string.
func ParseTaskStatus(raw string) (TaskStatus, error) {
	s := TaskStatus(strings.TrimSpace(raw))
	if !s.Valid() {
		return "", fmt.Errorf("invalid task status %q", raw)
	}
	return s, nil
}

// ValidateTaskTransition verifies whether transitioning a task from -> to is
// permitted. Reopening a terminal task into TaskStatusRunning is explicitly
// supported (e.g. deepening a finding or resuming a timed-out task), whereas
// transitioning back into TaskStatusCreated or using unknown states is rejected.
func ValidateTaskTransition(from, to TaskStatus) error {
	if !from.Valid() {
		return fmt.Errorf("invalid source task status %q", from)
	}
	if !to.Valid() {
		return fmt.Errorf("invalid target task status %q", to)
	}
	if to == TaskStatusCreated && from != TaskStatusCreated {
		return fmt.Errorf("cannot transition task status from %q back to %q", from, to)
	}
	return nil
}

// TaskPhase is the canonical single-enum view of a task's runtime lifecycle
// derived from (Status, Paused, Queued). It prevents callers from interpreting
// conflicting combinations of the separate persisted columns.
type TaskPhase string

const (
	TaskPhaseCreated TaskPhase = "created"
	TaskPhaseRunning TaskPhase = "running"
	TaskPhaseQueued  TaskPhase = "queued"
	TaskPhasePaused  TaskPhase = "paused"
	TaskPhaseDone    TaskPhase = "done"
	TaskPhaseFailed  TaskPhase = "failed"
	TaskPhaseTimeout TaskPhase = "timeout"
)

// ValidateLifecycle checks that a Task's persisted lifecycle fields do not
// represent an impossible state (e.g. terminal while paused/queued, or paused
// and queued simultaneously).
func (t Task) ValidateLifecycle() error {
	status, err := ParseTaskStatus(t.Status)
	if err != nil {
		return err
	}
	if t.Paused && t.Queued {
		return fmt.Errorf("invalid task lifecycle: task %d cannot be both paused and queued", t.ID)
	}
	if status.IsTerminal() && (t.Paused || t.Queued) {
		return fmt.Errorf("invalid task lifecycle: terminal task %d (%s) cannot be paused=%v queued=%v", t.ID, status, t.Paused, t.Queued)
	}
	return nil
}

// Phase returns the canonical TaskPhase for t. Terminal states take precedence
// over transient flags, followed by Paused and Queued.
func (t Task) Phase() TaskPhase {
	status := TaskStatus(strings.TrimSpace(t.Status))
	switch status {
	case TaskStatusDone:
		return TaskPhaseDone
	case TaskStatusFailed:
		return TaskPhaseFailed
	case TaskStatusTimeout:
		return TaskPhaseTimeout
	}
	if t.Paused {
		return TaskPhasePaused
	}
	if t.Queued {
		return TaskPhaseQueued
	}
	if status == TaskStatusRunning {
		return TaskPhaseRunning
	}
	return TaskPhaseCreated
}

// FindingStatus is a typed vulnerability triage state (findings.status).
type FindingStatus string

// Valid reports whether s is a known finding triage status.
func (s FindingStatus) Valid() bool { return ValidFindingStatus(string(s)) }

// IsExcluded reports whether s excludes the finding from deliverables.
func (s FindingStatus) IsExcluded() bool { return IsExcludedTriageStatus(string(s)) }

// String returns the string representation of s.
func (s FindingStatus) String() string { return string(s) }

// ParseFindingStatus validates and converts a raw finding triage status.
func ParseFindingStatus(raw string) (FindingStatus, error) {
	s := FindingStatus(strings.TrimSpace(raw))
	if !s.Valid() {
		return "", fmt.Errorf("invalid finding status %q", raw)
	}
	return s, nil
}

// NodeKind is a typed exploration graph node kind (exploration_nodes.kind).
type NodeKind string

// Valid reports whether k is a known exploration node kind.
func (k NodeKind) Valid() bool {
	switch string(k) {
	case KindBegin, KindGoal, KindIntent, KindFact, KindFinding, KindHint, KindDigest, KindObservation, KindValidityGate:
		return true
	}
	return false
}

// String returns the string representation of k.
func (k NodeKind) String() string { return string(k) }

// ParseNodeKind validates and converts a raw exploration node kind.
func ParseNodeKind(raw string) (NodeKind, error) {
	k := NodeKind(strings.TrimSpace(raw))
	if !k.Valid() {
		return "", fmt.Errorf("invalid node kind %q", raw)
	}
	return k, nil
}
