package db

import (
	"context"
	"fmt"
	"reflect"
	"testing"
	"time"
)

func TestWave2AToolStatsEdgeCases(t *testing.T) {
	d, _, _ := testSetup(t)
	expID, err := d.CreateExploration("wave2a toolstats", "edge cases")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = d.Exec(`DELETE FROM explorations WHERE id=$1`, expID) })
	es := d.Exploration(expID)

	appendRow := func(a Activity) {
		t.Helper()
		if _, err := es.AppendActivity(a); err != nil {
			t.Fatal(err)
		}
	}
	// Missing result -> not an error.
	appendRow(Activity{Kind: "tool_use", Tool: "bash", ToolUseID: "no-res"})
	// Multiple results -> latest wins (error then ok -> not error).
	appendRow(Activity{Kind: "tool_use", Tool: "bash", ToolUseID: "multi-ok"})
	appendRow(Activity{Kind: "tool_result", Tool: "bash", ToolUseID: "multi-ok", IsError: true})
	appendRow(Activity{Kind: "tool_result", Tool: "bash", ToolUseID: "multi-ok", IsError: false})
	// Multiple results -> latest wins (ok then error -> error).
	appendRow(Activity{Kind: "tool_use", Tool: "curl", ToolUseID: "multi-err"})
	appendRow(Activity{Kind: "tool_result", Tool: "curl", ToolUseID: "multi-err", IsError: false})
	appendRow(Activity{Kind: "tool_result", Tool: "curl", ToolUseID: "multi-err", IsError: true})
	// NULL tool_use_id must never pair with NULL tool_use_id result.
	appendRow(Activity{Kind: "tool_use", Tool: "", ToolUseID: ""})
	appendRow(Activity{Kind: "tool_result", Tool: "", ToolUseID: "", IsError: true})

	stats, err := d.ToolStats(&expID, "")
	if err != nil {
		t.Fatal(err)
	}
	want := []ToolStat{
		{Tool: "bash", Total: 2, Errors: 0},
		{Tool: "-", Total: 1, Errors: 0},
		{Tool: "curl", Total: 1, Errors: 1},
	}
	if !reflect.DeepEqual(stats, want) {
		t.Fatalf("ToolStats = %+v, want %+v", stats, want)
	}

	filtered, err := d.ToolStats(&expID, "curl")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(filtered, []ToolStat{{Tool: "curl", Total: 1, Errors: 1}}) {
		t.Fatalf("filtered ToolStats = %+v", filtered)
	}

	emptyExp, err := d.CreateExploration("wave2a toolstats empty", "empty")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = d.Exec(`DELETE FROM explorations WHERE id=$1`, emptyExp) })
	empty, err := d.ToolStats(&emptyExp, "")
	if err != nil {
		t.Fatal(err)
	}
	if empty == nil || len(empty) != 0 {
		t.Fatalf("empty ToolStats = %#v, want non-nil empty slice", empty)
	}
}

func TestWave2AHostsForTaskDeletionParity(t *testing.T) {
	d, _, _ := testSetup(t)
	suffix := fmt.Sprintf("%d.w2a.invalid", time.Now().UnixNano())
	target, err := d.CreateTask("w2a host target", "test", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	other, err := d.CreateTask("w2a host other", "test", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	deletedOther, err := d.CreateTask("w2a host deleted other", "test", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = d.Exec(`DELETE FROM assets WHERE domain LIKE $1 OR url LIKE $2 OR ip='::1'`, "%"+suffix, "%"+suffix+"%")
		_ = d.DeleteTask(target.ID)
		_ = d.DeleteTask(other.ID)
		_ = d.DeleteTask(deletedOther.ID)
	})
	if _, err := d.Exec(`UPDATE tasks SET deleted_at=now() WHERE id=$1`, deletedOther.ID); err != nil {
		t.Fatal(err)
	}

	mustInsert := func(query string, args ...any) int64 {
		t.Helper()
		var id int64
		if err := d.QueryRow(query, args...).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	// Unique host owned by target.
	mustInsert(`INSERT INTO assets(type, domain, task_ids) VALUES ('subdomain', $1, $2) RETURNING id`, "uniq."+suffix, []int64{target.ID})
	// Shared via mixed-case domain.
	mustInsert(`INSERT INTO assets(type, domain, task_ids) VALUES ('subdomain', $1, $2) RETURNING id`, "mix."+suffix, []int64{target.ID})
	mustInsert(`INSERT INTO assets(type, domain, task_ids) VALUES ('subdomain', $1, $2) RETURNING id`, "MIX."+suffix, []int64{other.ID})
	// Shared via URL hostname only (no domain/ip column).
	mustInsert(`INSERT INTO assets(type, domain, task_ids) VALUES ('subdomain', $1, $2) RETURNING id`, "urlshared."+suffix, []int64{target.ID})
	mustInsert(`INSERT INTO assets(type, url, service_type, task_ids) VALUES ('service', $1, 'http', $2) RETURNING id`, "https://user:pass@URLSHARED."+suffix+":8443/api", []int64{other.ID})
	// Shared via IPv6 URL hostname.
	mustInsert(`INSERT INTO assets(type, ip, task_ids) VALUES ('ip', '::1', $1) RETURNING id`, []int64{target.ID})
	mustInsert(`INSERT INTO assets(type, url, service_type, task_ids) VALUES ('service', 'http://[::1]:8080/health', 'http', $1) RETURNING id`, []int64{other.ID})
	// Shared only with deleted other task -> still deletable.
	mustInsert(`INSERT INTO assets(type, domain, task_ids) VALUES ('subdomain', $1, $2) RETURNING id`, "delonly."+suffix, []int64{target.ID, deletedOther.ID})
	// Non-ASCII domain shared via lowercase folding.
	mustInsert(`INSERT INTO assets(type, domain, task_ids) VALUES ('subdomain', $1, $2) RETURNING id`, "café."+suffix, []int64{target.ID})
	mustInsert(`INSERT INTO assets(type, domain, task_ids) VALUES ('subdomain', $1, $2) RETURNING id`, "CAFÉ."+suffix, []int64{other.ID})

	got, err := hostsForTaskDeletion(d.DB, target.ID, target.ExplorationID)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"delonly." + suffix, "uniq." + suffix}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("hostsForTaskDeletion = %v, want %v", got, want)
	}
	// Task with no assets returns empty slice.
	emptyTask, err := d.CreateTask("w2a host empty", "test", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.DeleteTask(emptyTask.ID) })
	empty, err := hostsForTaskDeletion(d.DB, emptyTask.ID, emptyTask.ExplorationID)
	if err != nil {
		t.Fatal(err)
	}
	if len(empty) != 0 {
		t.Fatalf("expected empty hosts, got %v", empty)
	}
}

func TestWave2AApplyStampOpsAndDigestMembersBatch(t *testing.T) {
	d, _, _ := testSetup(t)
	expID, err := d.CreateExploration("wave2a digest", "test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = d.Exec(`DELETE FROM explorations WHERE id=$1`, expID) })
	es := d.Exploration(expID)

	f1, _ := es.AddNode(KindFact, map[string]any{"summary": "f1"}, 0, "confirmed", "t", nil)
	f2, _ := es.AddNode(KindFact, map[string]any{"summary": "f2"}, 0, "confirmed", "t", nil)
	f3, _ := es.AddNode(KindFact, map[string]any{"summary": "f3"}, 0, "confirmed", "t", nil)

	// Duplicate IDs: last op wins.
	if err := es.ApplyStampOps([]StampOp{
		{ID: f1, Set: true, Round: 5},
		{ID: f2, Set: true, Round: 7},
		{ID: f1, Set: false},
		{ID: f2, Set: true, Round: 9},
	}); err != nil {
		t.Fatal(err)
	}
	stamps, err := es.ColdStamps()
	if err != nil {
		t.Fatal(err)
	}
	if stamps[f1] != nil || stamps[f2] == nil || *stamps[f2] != 9 || stamps[f3] != nil {
		t.Fatalf("unexpected stamps: f1=%v f2=%v f3=%v", stamps[f1], stamps[f2], stamps[f3])
	}

	d1, err := es.AddDigest(map[string]any{"body": "d1"}, []int64{f3, f1})
	if err != nil {
		t.Fatal(err)
	}
	d2, err := es.AddDigest(map[string]any{"body": "d2"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	batch, err := es.DigestMembersBatch([]int64{d1, d2})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(batch[d1], []int64{f1, f3}) || len(batch[d2]) != 0 {
		t.Fatalf("DigestMembersBatch = %+v", batch)
	}
}

func TestWave2AInsertScopeRulesTxBatch(t *testing.T) {
	d, _, _ := testSetup(t)
	var coID int64
	name := fmt.Sprintf("w2a-co-%d", time.Now().UnixNano())
	if err := d.QueryRow(`INSERT INTO companies(name, nkey) VALUES ($1, $1) RETURNING id`, name).Scan(&coID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = d.Exec(`DELETE FROM companies WHERE id=$1`, coID) })

	// Keyword-only batch must keep needsAttribution=false.
	tx, err := d.Begin()
	if err != nil {
		t.Fatal(err)
	}
	added, skipped, needsAttr, err := insertScopeRulesTx(tx, coID, []ParsedScope{
		{Kind: "keyword", Value: "kw1", Raw: "kw1"},
		{Kind: "keyword", Value: "kw1", Raw: "kw1"},
	}, "test")
	if err != nil || added != 1 || skipped != 1 || needsAttr {
		_ = tx.Rollback()
		t.Fatalf("keyword batch: added=%d skipped=%d needsAttr=%v err=%v", added, skipped, needsAttr, err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	// Mixed batch with ip+cidr sharing the same /32 net and pre-existing keyword.
	tx2, err := d.Begin()
	if err != nil {
		t.Fatal(err)
	}
	added, skipped, needsAttr, err = insertScopeRulesTx(tx2, coID, []ParsedScope{
		{Kind: "domain", Domain: "a.w2a.example", Raw: "a.w2a.example"},
		{Kind: "domain", Domain: "a.w2a.example", Raw: "a.w2a.example"},
		{Kind: "ip", Net: "10.0.0.1/32", Raw: "10.0.0.1"},
		{Kind: "cidr", Net: "10.0.0.1/32", Raw: "10.0.0.1/32"},
		{Kind: "icp", Value: "京ICP备00000001号", Raw: "京ICP备00000001号"},
		{Kind: "keyword", Value: "kw1", Raw: "kw1"},
	}, "test")
	if err != nil || added != 3 || skipped != 3 || !needsAttr {
		_ = tx2.Rollback()
		t.Fatalf("mixed batch: added=%d skipped=%d needsAttr=%v err=%v", added, skipped, needsAttr, err)
	}
	// Unsupported kind must fail cleanly.
	if _, _, _, err := insertScopeRulesTx(tx2, coID, []ParsedScope{{Kind: "bogus"}}, "test"); err == nil {
		_ = tx2.Rollback()
		t.Fatal("expected unsupported kind error")
	}
	_ = tx2.Rollback()
}

func TestWave2ALLMRecordsAndInsertLogsBatch(t *testing.T) {
	d, _, _ := testSetup(t)
	if err := d.EnsureLLMRecordsTable(); err != nil {
		t.Fatal(err)
	}
	sentinel := fmt.Sprintf("w2a-llm-%d", time.Now().UnixNano())
	t.Cleanup(func() {
		_, _ = d.Exec(`DELETE FROM llm_records WHERE session_id=$1`, sentinel)
	})
	if _, err := d.Exec(`INSERT INTO llm_records(model, session_id, task_id, status) VALUES ('m', $1, NULL, 'ok'), ('m', $1, '', 'ok'), ('m', $1, $2, 'ok')`, sentinel, sentinel); err != nil {
		t.Fatal(err)
	}
	tasks, err := d.LLMTasks()
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, tk := range tasks {
		if tk.TaskID == "" {
			t.Fatal("LLMTasks returned empty task_id")
		}
		if tk.TaskID == sentinel && tk.Count == 1 {
			found = true
		}
	}
	if !found {
		t.Fatalf("LLMTasks did not find %s: %+v", sentinel, tasks)
	}
	n, err := d.DeleteLLMRecords(sentinel)
	if err != nil || n != 1 {
		t.Fatalf("DeleteLLMRecords = %d, %v; want 1, nil", n, err)
	}

	ctx := context.Background()
	entries := []LogEntry{
		{Level: "info", Tag: "w2a", Text: sentinel + "-1"},
		{Level: "warn", Tag: "w2a", Text: sentinel + "-2"},
		{Level: "error", Tag: "w2a", Text: sentinel + "-3"},
	}
	ids, err := d.InsertLogsBatchContext(ctx, entries)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = d.Exec(`DELETE FROM server_logs WHERE id = ANY($1::bigint[])`, ids)
	})
	if len(ids) != 3 || !(ids[0] < ids[1] && ids[1] < ids[2]) {
		t.Fatalf("InsertLogsBatchContext ids = %v, want 3 ascending ids", ids)
	}
	rows, err := d.Query(`SELECT id, level, tag, text FROM server_logs WHERE id = ANY($1::bigint[]) ORDER BY id`, ids)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	i := 0
	for rows.Next() {
		var id int64
		var level, tag, text string
		if err := rows.Scan(&id, &level, &tag, &text); err != nil {
			t.Fatal(err)
		}
		if id != ids[i] || level != entries[i].Level || tag != entries[i].Tag || text != entries[i].Text {
			t.Fatalf("row %d mismatch: got (%d,%q,%q,%q) want (%d,%+v)", i, id, level, tag, text, ids[i], entries[i])
		}
		i++
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if i != 3 {
		t.Fatalf("got %d log rows, want 3", i)
	}
}
