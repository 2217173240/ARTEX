package db

import (
	"os"
	"testing"
)

func TestDomainSuffixConstraintUpgradePG(t *testing.T) {
	dsn := os.Getenv("ARTEX_PG_DSN")
	if dsn == "" {
		t.Skip("ARTEX_PG_DSN required for PostgreSQL constraint upgrade test")
	}
	d, err := Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })

	const oldKinds = `('exact_domain','exact_ip','exact_url','fuzzy_domain','fuzzy_ip','fuzzy_url','cidr')`
	if _, err := d.Exec(`
ALTER TABLE asset_intercept_rules DROP CONSTRAINT IF EXISTS asset_intercept_rules_kind_check;
ALTER TABLE asset_intercept_rules ADD CONSTRAINT asset_intercept_rules_kind_check CHECK (kind IN ` + oldKinds + `);
ALTER TABLE task_intercept_rules DROP CONSTRAINT IF EXISTS task_intercept_rules_kind_check;
ALTER TABLE task_intercept_rules ADD CONSTRAINT task_intercept_rules_kind_check CHECK (kind IN ` + oldKinds + `);`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = d.Exec(schemaSQL) })

	if _, err := d.CreateAssetInterceptRule("domain_suffix", "example.com", "before schema upgrade", false); err == nil {
		t.Fatal("old 7-kind constraint unexpectedly accepted domain_suffix")
	}
	// Re-opening applies schemaSQL idempotently and widens both CHECK constraints.
	reopened, err := Open(dsn)
	if err != nil {
		t.Fatalf("Open after old constraints: %v", err)
	}
	_ = reopened.Close()

	r, err := d.CreateAssetInterceptRule("domain_suffix", "example.com", "domain_suffix pg test", false)
	if err != nil {
		t.Fatalf("CreateAssetInterceptRule domain_suffix after upgrade: %v", err)
	}
	t.Cleanup(func() { _ = d.DeleteAssetInterceptRule(r.ID) })

	task, err := d.CreateTaskWithOptions("domain_suffix pg test", "goal", TaskCreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.DeleteTask(task.ID) })
	if _, err := d.Assets().CreateTaskInterceptRule(task.ID, "allow", "domain_suffix", "example.com", "", true); err != nil {
		t.Fatalf("CreateTaskInterceptRule domain_suffix after upgrade: %v", err)
	}
	_, allow, err := d.Assets().TaskInterceptRulesSplit(task.ID)
	if err != nil || len(allow) != 1 || allow[0].Kind != "domain_suffix" {
		t.Fatalf("allow rules = %+v, err=%v", allow, err)
	}
}
