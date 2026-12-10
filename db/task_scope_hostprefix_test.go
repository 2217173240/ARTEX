package db

import "testing"

// TestTaskScopeHostPrefixIsIP verifies that /32 and /128 CIDR inputs normalize
// to kind="ip" so manual approvals share the same uq_task_scope_v2 key as
// single-host IP scope rows instead of creating duplicate cidr rows.
func TestTaskScopeHostPrefixIsIP(t *testing.T) {
	d, a, _ := testSetup(t)
	task, err := d.CreateTask("hostprefix-task", "goal", nil, 0, 0)
	if err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	t.Cleanup(func() { _ = d.DeleteTask(task.ID) })

	if _, err := a.AddAgentScope(task.ID, "ip", "198.51.100.40", "agent", "agent"); err != nil {
		t.Fatalf("AddAgentScope: %v", err)
	}
	for _, in := range []struct{ kind, value string }{
		{"ip", "198.51.100.40/32"},
		{"cidr", "198.51.100.41/32"},
		{"cidr", "2001:db8::1/128"},
		{"cidr", "198.51.100.0/24"},
	} {
		if _, err := a.AddAgentScope(task.ID, in.kind, in.value, "op", "manual"); err != nil {
			t.Fatalf("AddAgentScope(%s,%s): %v", in.kind, in.value, err)
		}
	}
	rows, err := a.ListTaskScope(task.ID)
	if err != nil {
		t.Fatalf("ListTaskScope: %v", err)
	}
	want := map[string]string{
		"198.51.100.40/32": "ip",
		"198.51.100.41/32": "ip",
		"2001:db8::1/128":   "ip",
		"198.51.100.0/24":  "cidr",
	}
	if len(rows) != len(want) {
		t.Fatalf("got %d rows, want %d (duplicate row?): %+v", len(rows), len(want), rows)
	}
	for _, r := range rows {
		if want[r.Net] != r.Kind {
			t.Errorf("row %s: kind=%s, want %s", r.Net, r.Kind, want[r.Net])
		}
	}
}
