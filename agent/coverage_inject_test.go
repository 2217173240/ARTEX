package agent

import "testing"

// TestAllDomainToolsExcludesCoverageOnlyTools ensures task-less domain registries
// never re-inject coverage-only tools into runs where coverage_enabled=false.
func TestAllDomainToolsExcludesCoverageOnlyTools(t *testing.T) {
	t.Parallel()
	ts := NewToolSet(nil, "")
	all := ts.AllDomainTools()
	for name := range coverageOnlyTools {
		for _, tool := range all {
			if tool.Name() == name {
				t.Fatalf("%s is in AllDomainTools; a task-less registry would re-inject it when coverage is off", name)
			}
		}
	}
	if len(all) == 0 {
		t.Fatal("AllDomainTools is empty")
	}
	for _, want := range []string{"insert_assets", "list_assets", "report_finding"} {
		found := false
		for _, tool := range all {
			if tool.Name() == want {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("%s is missing from AllDomainTools", want)
		}
	}
}
