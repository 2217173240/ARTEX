package agent

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/Autumn-27/artex/db"
)

func TestAutoScopeReasonNamesAssetAndIntent(t *testing.T) {
	cases := []struct{ got, want string }{
		{insertAssetsScopeReason("endpoint", 192, 57), "endpoint asset #192 registered via insert_assets by worker intent #57"},
		{insertAssetsScopeReason("subdomain", 195, 0), "subdomain asset #195 registered by the agent via insert_assets"},
		{intentTargetScopeReason("service", 12, 57), "service asset #12 targeted by worker intent #57"},
		{intentTargetScopeReason("ip", 0, 0), "ip asset targeted by a worker intent"},
	}
	for _, c := range cases {
		if c.got != c.want {
			t.Errorf("reason = %q, want %q", c.got, c.want)
		}
	}
}

func TestAutoScopeRowRecordsItsOrigin(t *testing.T) {
	d := testDB(t)
	t.Cleanup(func() { _ = d.Close() })

	root := fmt.Sprintf("f1666-%d.invalid", time.Now().UnixNano())
	workerHost := "subdomain." + root
	plannerHost := "planner." + root
	targetHost := "target." + root

	task, err := d.CreateTask("auto scope origin", "test "+root, nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	assets := d.Assets()
	t.Cleanup(func() {
		_ = d.DeleteTask(task.ID)
		_, _ = d.Exec(`DELETE FROM assets WHERE domain LIKE $1 OR root_domain LIKE $1`, "%"+root)
	})
	store := d.Exploration(task.ExplorationID)
	intentID, err := store.AddNode(db.KindIntent, map[string]any{"summary": "recon"}, 0, "open", "planner", nil)
	if err != nil {
		t.Fatal(err)
	}

	callInsert := func(ts *ToolSet, input map[string]any) int64 {
		t.Helper()
		var insertTool = ts.insertAssets()
		raw, _ := json.Marshal(input)
		res, err := insertTool.Call(t.Context(), raw, nil)
		if err != nil || res.IsError {
			t.Fatalf("insert_assets failed: res=%+v err=%v", res, err)
		}
		var out struct {
			Results []struct {
				ID int64 `json:"id"`
			} `json:"results"`
			Errors []any `json:"errors"`
		}
		if len(res.Content) == 0 {
			t.Fatal("empty insert_assets result")
		}
		if err := json.Unmarshal([]byte(res.Content[0].Text), &out); err != nil {
			t.Fatalf("unmarshal insert_assets: %v (%s)", err, res.Content[0].Text)
		}
		if len(out.Errors) > 0 || len(out.Results) != 1 || out.Results[0].ID <= 0 {
			t.Fatalf("unexpected insert_assets output: %+v", out)
		}
		return out.Results[0].ID
	}

	worker := NewToolSet(store, "worker")
	worker.SetTaskID(task.ID)
	worker.SetAssetStore(assets, d.Companies())
	worker.SetOwnerNode(intentID)
	endpointID := callInsert(worker, map[string]any{"assets": []any{
		map[string]any{"type": "endpoint", "url": "https://" + workerHost + "/login", "method": "GET"},
	}})

	planner := NewToolSet(store, "planner")
	planner.SetTaskID(task.ID)
	planner.SetAssetStore(assets, d.Companies())
	subdomainID := callInsert(planner, map[string]any{"assets": []any{
		map[string]any{"type": "subdomain", "domain": plannerHost},
	}})

	targetID, err := assets.UpsertSubdomain(db.UpsertSubdomainReq{Domain: targetHost, TaskID: task.ID})
	if err != nil {
		t.Fatal(err)
	}
	targets, err := assets.GetByIDs([]int64{targetID, endpointID})
	if err != nil || len(targets) != 2 {
		t.Fatalf("intent target assets = %d (err=%v), want 2", len(targets), err)
	}
	writeIntentAutoScope(assets, task.ID, intentID, targets, true)

	scope, err := assets.ListTaskScope(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, row := range scope {
		if row.Source == "auto" {
			got[row.Domain] = row.Reason
		}
	}
	want := map[string]string{
		workerHost:  fmt.Sprintf("endpoint asset #%d registered via insert_assets by worker intent #%d", endpointID, intentID),
		plannerHost: fmt.Sprintf("subdomain asset #%d registered by the agent via insert_assets", subdomainID),
		targetHost:  fmt.Sprintf("subdomain asset #%d targeted by worker intent #%d", targetID, intentID),
	}
	if len(got) != len(want) {
		t.Fatalf("auto scope rows = %v, want %v", got, want)
	}
	for host, reason := range want {
		if got[host] != reason {
			t.Errorf("auto scope reason for %s = %q, want %q", host, got[host], reason)
		}
	}
}
