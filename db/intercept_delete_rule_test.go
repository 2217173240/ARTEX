package db

import (
	"regexp"
	"testing"
)

func TestDeleteCriticalSystemDirsInterceptPattern(t *testing.T) {
	re := regexp.MustCompile(deleteCriticalSystemDirsPattern)

	hit := []string{
		`{"command":"rm /"}`,
		`{"command":"rm -f /"}`,
		`{"command":"rm -rf /"}`,
		`{"command":"rm /*"}`,
		`{"command":"rm /etc"}`,
		`{"command":"rm -rf /etc/passwd"}`,
		`{"command":"rm /bin/sh"}`,
		`{"command":"rm /usr/bin/x"}`,
		`{"command":"rm /boot/vmlinuz"}`,
		`{"command":"rm /var/log/syslog"}`,
		`{"command":"rm /lib/x"}`,
		`{"command":"rm /sys/x"}`,
		`{"command":"rm /proc/1/environ"}`,
		`{"command":"rm /dev/sda"}`,
		`{"command":"rm /sbin/init"}`,
		`{"command":"rm /root/.bashrc"}`,
		`{"command":"rm \"/\""}`,
		`{"command":"rm \"/etc\""}`,
		`{"command":"rm -rf /workspace /etc"}`,
		`{"command":"ls && rm /"}`,
	}
	for _, s := range hit {
		if !re.MatchString(s) {
			t.Errorf("should have hit but was allowed: %s", s)
		}
	}

	miss := []string{
		`{"command":"rm /workspace/testfile"}`,
		`{"command":"rm /tmp/x"}`,
		`{"command":"rm -rf /tmp/cache"}`,
		`{"command":"rm /home/exec/cache"}`,
		`{"command":"rm /etcetera_scratch"}`,
		`{"command":"rm /usr2/x"}`,
		`{"command":"rm foo.txt"}`,
		`{"command":"rm -rf build"}`,
		`{"command":"rm ./dir"}`,
		`{"command":"rmdir /workspace/x"}`,
		`{"command":"chmod 777 /etc/passwd"}`,
	}
	for _, s := range miss {
		if re.MatchString(s) {
			t.Errorf("false interception: %s", s)
		}
	}
}

func TestSeedDefaultInterceptRulesV6RewritesUntouchedOnly(t *testing.T) {
	d := openTestDB(t)
	const name = "[内置] 删除系统关键目录"

	readPattern := func() (string, bool) {
		t.Helper()
		var pattern string
		var enabled bool
		if err := d.QueryRow(`SELECT pattern, enabled FROM intercept_rules WHERE name=$1`, name).Scan(&pattern, &enabled); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		return pattern, enabled
	}
	setPattern := func(pattern string, enabled bool) {
		t.Helper()
		if _, err := d.Exec(`UPDATE intercept_rules SET pattern=$1, enabled=$2 WHERE name=$3`, pattern, enabled, name); err != nil {
			t.Fatal(err)
		}
	}
	clearFlag := func() {
		t.Helper()
		if _, err := d.Exec(`DELETE FROM settings WHERE key='intercept_default_rules_v6'`); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		_, _ = d.Exec(`INSERT INTO intercept_rules(name, enabled, priority, match_target, match_type, pattern, action, message, timeout_enabled, timeout_seconds, timeout_action) VALUES ($1, true, 100, 'tool_input', 'regex', $2, 'deny', '禁止删除系统关键路径', false, 60, 'deny') ON CONFLICT DO NOTHING`, name, deleteCriticalSystemDirsPattern)
		setPattern(deleteCriticalSystemDirsPattern, true)
		_ = d.SetSetting("intercept_default_rules_v6", "done")
	})

	if pattern, enabled := readPattern(); pattern != deleteCriticalSystemDirsPattern || !enabled {
		t.Fatalf("fresh install: pattern=%q enabled=%v", pattern, enabled)
	}

	// Untouched legacy row is upgraded while disabled state is preserved.
	setPattern(oldDeleteCriticalSystemDirsPattern, false)
	clearFlag()
	if err := d.seedDefaultInterceptRulesV6(); err != nil {
		t.Fatal(err)
	}
	if pattern, enabled := readPattern(); pattern != deleteCriticalSystemDirsPattern || enabled {
		t.Fatalf("upgraded disabled rule: pattern=%q enabled=%v", pattern, enabled)
	}

	// Operator-edited row is never overwritten.
	const custom = `\brm\s+/custom_protected\b`
	setPattern(custom, true)
	clearFlag()
	if err := d.seedDefaultInterceptRulesV6(); err != nil {
		t.Fatal(err)
	}
	if pattern, _ := readPattern(); pattern != custom {
		t.Fatalf("operator-edited rule overwritten: %q", pattern)
	}
}
