package server

import (
	"testing"
	"time"

	"github.com/Autumn-27/artex/db"
)

// TestEventTriggerRecordsLastFire verifies that event-driven triggers
// (on_finding, etc.) record last_fire via fireEvent just like interval triggers.
func TestEventTriggerRecordsLastFire(t *testing.T) {
	m, err := NewManager(t.TempDir(), "")
	if err != nil {
		t.Skipf("database unavailable (%v) — skipping trigger test", err)
	}
	t.Cleanup(func() { _ = m.Close() })
	if m.pg == nil {
		t.Skip("postgres unavailable — skipping trigger test")
	}
	task, err := m.CreateTask("trigger last fire", "goal", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	id := mustTaskID(t, task.ID)
	t.Cleanup(func() { _ = m.pg.DeleteTask(id) })
	stored, err := m.pg.GetTask(id)
	if err != nil {
		t.Fatal(err)
	}

	store := m.pg.Exploration(stored.ExplorationID)
	if _, err := store.AddNode(db.KindFinding, map[string]any{
		"summary": "last fire probe", "vulnclass": "IDOR", "severity": "medium",
	}, 0, "confirmed", "worker", nil); err != nil {
		t.Fatal(err)
	}
	tr, err := m.pg.CreateTrigger(&db.AgentTrigger{
		AgentKey: "trigger-last-fire-test", Enabled: true, OnFinding: true,
		FindingMessage: "write the report",
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.pg.DeleteTrigger(tr.ID) })
	prevWatermark, _ := m.pg.GetSchedState(schedKeyLastFinding)
	t.Cleanup(func() { _ = m.pg.SetSchedState(schedKeyLastFinding, prevWatermark) })
	if err := m.pg.SetSchedState(schedKeyLastFinding, "0"); err != nil {
		t.Fatal(err)
	}

	sc := &Scheduler{s: &Server{m: &Manager{}}, pg: m.pg, tick: time.Second}
	sc.fireFindings([]*db.AgentTrigger{tr})

	list, err := m.pg.ListEnabledTriggers()
	if err != nil {
		t.Fatal(err)
	}
	for _, got := range list {
		if got.ID != tr.ID {
			continue
		}
		if got.LastFire == nil {
			t.Fatal("event trigger fired but last_fire stayed empty")
		}
		if time.Since(*got.LastFire) > time.Minute {
			t.Fatalf("last_fire is not the fire we just made: %s", got.LastFire)
		}
		return
	}
	t.Fatalf("trigger %d disappeared from the list", tr.ID)
}
