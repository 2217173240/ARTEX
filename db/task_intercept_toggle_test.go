package db

import (
	"database/sql"
	"errors"
	"testing"
)

func TestToggleTaskInterceptRuleReturnsErrNoRowsWhenMissing(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })

	task, err := d.CreateTask("toggle-rule-missing-test", "verify 404 on missing rule", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = d.Exec(`DELETE FROM tasks WHERE id=$1`, task.ID) })

	if err := d.Assets().ToggleTaskInterceptRule(task.ID, 9999999, true); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("ToggleTaskInterceptRule on missing rule = %v, want sql.ErrNoRows", err)
	}

	rule, err := d.Assets().CreateTaskInterceptRule(task.ID, "block", "exact_domain", "example.invalid", "fixture", true)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Assets().ToggleTaskInterceptRule(task.ID, rule.ID, false); err != nil {
		t.Fatalf("ToggleTaskInterceptRule on existing rule failed: %v", err)
	}
	rules, err := d.Assets().ListTaskInterceptRules(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(rules) != 1 || rules[0].Enabled {
		t.Fatalf("expected toggled rule enabled=false, got %+v", rules)
	}
}
