package db

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestTryInetBehaviorAndLanguage(t *testing.T) {
	d, _, _ := testSetup(t)
	var verNum int
	if err := d.QueryRow(`SELECT current_setting('server_version_num')::int`).Scan(&verNum); err != nil {
		t.Fatal(err)
	}
	var lang string
	if err := d.QueryRow(`SELECT l.lanname FROM pg_proc p JOIN pg_language l ON l.oid=p.prolang WHERE p.proname='try_inet'`).Scan(&lang); err != nil {
		t.Fatal(err)
	}
	if verNum >= 160000 && lang != "sql" {
		t.Fatalf("try_inet language on PG %d = %q, want sql", verNum, lang)
	}
	cases := []struct {
		in   any
		want string
	}{
		{"10.0.0.1", "10.0.0.1/32"},
		{"10.0.0.1/24", "10.0.0.1/24"},
		{"2001:db8::1", "2001:db8::1/128"},
		{"", ""},
		{"not-an-ip", ""},
		{nil, ""},
	}
	for _, tc := range cases {
		var got *string
		if err := d.QueryRow(`SELECT try_inet($1::text)::text`, tc.in).Scan(&got); err != nil {
			t.Fatalf("try_inet(%v): %v", tc.in, err)
		}
		actual := ""
		if got != nil {
			actual = *got
		}
		if actual != tc.want {
			t.Fatalf("try_inet(%v) = %q, want %q", tc.in, actual, tc.want)
		}
	}
}

func TestAssetUpsertsShareCompanyScopeLock(t *testing.T) {
	d, assets, _ := testSetup(t)
	stamp := time.Now().UnixNano()
	domain := fmt.Sprintf("shared-lock-%d.example", stamp)
	t.Cleanup(func() { _, _ = d.Exec(`DELETE FROM assets WHERE domain = $1`, domain) })

	tx, err := d.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err := lockCompanyScopeShared(tx); err != nil {
		t.Fatal(err)
	}

	done := make(chan error, 1)
	go func() {
		_, err := assets.UpsertRootDomain(UpsertRootDomainReq{Domain: domain})
		done <- err
	}()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("UpsertRootDomain under shared lock: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("UpsertRootDomain blocked on shared companyScopeMutationLock")
	}
}

func TestActivityTraceSearchEscapesLikeWildcards(t *testing.T) {
	d, _, _ := testSetup(t)
	expID, err := d.CreateExploration("like-escape-test", "verify wildcards are literal")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = d.Exec(`DELETE FROM explorations WHERE id = $1`, expID) })
	es := d.Exploration(expID)
	nodeID, err := es.AddNode("intent", map[string]any{"summary": "test"}, 0, "open", "planner", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, summary := range []string{"alpha%beta", "alphaXbeta", "alpha_beta", `alpha\beta`} {
		if _, err := es.AppendActivity(Activity{
			NodeID:  &nodeID,
			Worker:  "worker",
			Kind:    "tool_result",
			Summary: summary,
			Detail:  summary,
		}); err != nil {
			t.Fatal(err)
		}
	}
	// Transition intent to terminal state so terminal-intent searches also run.
	if err := es.SetNodeState(nodeID, "done"); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		query string
		want  string
	}{
		{"alpha%b", "alpha%beta"},
		{"alpha_b", "alpha_beta"},
		{`alpha\b`, `alpha\beta`},
	} {
		for name, fn := range map[string]func() ([]Activity, error){
			"scoped":           func() ([]Activity, error) { return es.ActivityTraceSearch(&nodeID, tc.query, 10) },
			"unscoped":         func() ([]Activity, error) { return es.ActivityTraceSearch(nil, tc.query, 10) },
			"terminal_one":     func() ([]Activity, error) { return es.ActivityTraceSearchForTerminalIntent(nodeID, tc.query, 10) },
			"terminal_all":     func() ([]Activity, error) { return es.ActivityTraceSearchTerminalIntents(tc.query, 10) },
			"excluding_other":  func() ([]Activity, error) { return es.ActivityTraceSearchExcluding(nodeID+999, tc.query, 10) },
		} {
			got, err := fn()
			if err != nil {
				t.Fatalf("%s(%q): %v", name, tc.query, err)
			}
			if len(got) != 1 || !strings.Contains(got[0].Summary, tc.want) {
				t.Fatalf("%s(%q) = %+v, want single match %q", name, tc.query, got, tc.want)
			}
		}
	}
}
