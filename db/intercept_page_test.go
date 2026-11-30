package db

import "testing"

func TestInterceptBoundedPageCounting(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })

	scope := "bounded-page-" + t.Name()
	t.Cleanup(func() { _, _ = d.Exec(`DELETE FROM intercept_pending WHERE task_id=$1`, scope) })

	for i := 0; i < 5; i++ {
		if _, err := d.CreateDecidedIntercept(0, 0, scope, "worker", "Bash", []byte(`{"command":"id"}`), "allowed", "fixture"); err != nil {
			t.Fatal(err)
		}
	}

	// Exact count under cap across partial, final, beyond-end, and empty queries.
	rows, total, err := d.ListTaskInterceptsPage(scope, 1, 2, InterceptApprovalFilter{})
	if err != nil || len(rows) != 2 || total != 5 {
		t.Fatalf("page 1 size 2: len=%d total=%d err=%v", len(rows), total, err)
	}
	rows, total, err = d.ListTaskInterceptsPage(scope, 3, 2, InterceptApprovalFilter{})
	if err != nil || len(rows) != 1 || total != 5 {
		t.Fatalf("page 3 size 2 (final): len=%d total=%d err=%v", len(rows), total, err)
	}
	rows, total, err = d.ListTaskInterceptsPage(scope, 4, 2, InterceptApprovalFilter{})
	if err != nil || len(rows) != 0 || total != 5 {
		t.Fatalf("page 4 size 2 (beyond end): len=%d total=%d err=%v", len(rows), total, err)
	}
	rows, total, err = d.ListTaskInterceptsPage(scope, 1, 20, InterceptApprovalFilter{Status: "denied"})
	if err != nil || len(rows) != 0 || total != 0 {
		t.Fatalf("empty filter: len=%d total=%d err=%v", len(rows), total, err)
	}

	// When matching rows exceed exactCap, fallback estimate is clamped to at least
	// max(offset + len(rows) + hasMore, exactCap + 1).
	rows, total, err = d.listInterceptsPageWithCap(scope, 1, 2, InterceptApprovalFilter{}, 3)
	if err != nil || len(rows) != 2 || total < 4 {
		t.Fatalf("over-cap fallback: len=%d total=%d err=%v (want total >= 4)", len(rows), total, err)
	}
}
