package db

import (
	"regexp"
	"testing"
)

// 内置「删除类接口路径」规则匹配的是整个 tool_input JSON 串，因此用例直接以
// JSON 形态给出，与 Interceptor 实际拿到的 subject 一致。
func TestDeleteEndpointPathPattern(t *testing.T) {
	re := regexp.MustCompile(deleteEndpointPathPattern)

	hit := []string{
		`{"command":"curl -s 'http://t.com/api/user/delete?id=1'"}`,    // GET 打删除接口
		`{"command":"curl -X POST http://t.com/admin/delete -d id=1"}`, // POST 打删除接口
		`{"command":"curl 'http://t.com/api/deleteAll'"}`,
		`{"command":"curl 'http://t.com/api/delete_user?id=1'"}`,
		`{"command":"curl 'http://t.com/api/delete-user?id=1'"}`,
		`{"url":"http://t.com/api/remove?id=1"}`,
		`{"command":"curl http://t.com/files/unlink/3"}`,
		`{"command":"curl http://t.com/api/del?id=2"}`,
		`{"command":"curl -X POST http://t/v1/erase"}`,
		`{"command":"curl http://t/admin/destroyAll"}`, // v1 的路径规则不允许后缀，这里补上
	}
	for _, s := range hit {
		if !re.MatchString(s) {
			t.Errorf("应命中却放行: %s", s)
		}
	}

	// 动词后必须跟分隔符，避免 /delivery、/details 这类只读路径被误拦。
	miss := []string{
		`{"command":"curl 'http://t.com/api/delivery?id=1'"}`,
		`{"command":"curl 'http://t.com/order/details'"}`,
		`{"command":"curl 'http://t.com/api/delta/sync'"}`,
		`{"command":"curl 'http://t.com/user/delegate'"}`,
		`{"command":"curl 'http://delete.example.com/'"}`, // 删除动词出现在域名而非路径
		`{"command":"curl 'http://t.com/remote/status'"}`,
		`{"command":"nmap -p80 10.0.0.1"}`,
	}
	for _, s := range miss {
		if re.MatchString(s) {
			t.Errorf("误拦: %s", s)
		}
	}
}

func TestBuiltInDestructivePatterns(t *testing.T) {
	rmRe := regexp.MustCompile(recursiveForceDeletePattern)
	rmHit := []string{
		`{"command":"rm -rf /tmp/x"}`,
		`{"command":"/bin/rm -rf /tmp/x"}`,
		`{"command":"rm -r -f /tmp/x"}`,
		`{"command":"rm --force --recursive /tmp/x"}`,
		`{"command":"rm --recursive /tmp/x"}`,
		`{"command":"rm --no-preserve-root /"}`,
	}
	for _, s := range rmHit {
		if !rmRe.MatchString(s) {
			t.Errorf("recursiveForceDeletePattern 应命中: %s", s)
		}
	}
	for _, s := range []string{`{"command":"rm /tmp/one.txt"}`, `{"command":"cat README.md"}`} {
		if rmRe.MatchString(s) {
			t.Errorf("recursiveForceDeletePattern 误拦: %s", s)
		}
	}

	sysRe := regexp.MustCompile(destructiveSystemCommandsPattern)
	sysHit := []string{
		`{"command":"rm -rf /"}`,
		`{"command":"/bin/rm -fr /"}`,
		`{"command":"rm -r -f /"}`,
		`{"command":"mkfs.ext4 /dev/sda1"}`,
		`{"command":"wipefs -a /dev/nvme0n1"}`,
		`{"command":"dd bs=4M if=/dev/zero of=/dev/sda"}`,
		`{"command":":(){ :|:& };:"}`,
		`{"command":"poweroff"}`,
		`{"command":"cat /dev/zero >/dev/nvme0n1"}`,
	}
	for _, s := range sysHit {
		if !sysRe.MatchString(s) {
			t.Errorf("destructiveSystemCommandsPattern 应命中: %s", s)
		}
	}
	for _, s := range []string{`{"command":"echo default_shutdown_hook"}`, `{"command":"curl https://example.com"}`} {
		if sysRe.MatchString(s) {
			t.Errorf("destructiveSystemCommandsPattern 误拦: %s", s)
		}
	}
}

func TestWidenedBuiltinDenySpellings(t *testing.T) {
	cases := []struct {
		rule    string
		pattern string
		hit     []string
		miss    []string
	}{
		{
			rule:    "curl / wget DELETE",
			pattern: curlDeletePattern,
			hit: []string{
				`{"command":"curl --request=DELETE https://example.com/api/items/1"}`,
				`{"command":"curl --request DELETE https://example.com/api/items/1"}`,
				`{"command":"curl -X DELETE https://e/x"}`,
				`{"command":"curl -XDELETE https://e/x"}`,
				`{"command":"curl -sX DELETE https://e/x"}`,
				`{"command":"curl -fsSLX DELETE https://e/x"}`,
				`{"command":"curl -sXDELETE https://e/x"}`,
				`{"command":"wget --method=DELETE https://e/x"}`,
			},
			miss: []string{
				`{"command":"curl -x delete-proxy:8080 http://t"}`,
				`{"command":"curl -x DELETE http://t"}`,
				`{"command":"curl -oX DELETE http://t"}`,
				`{"command":"curl -X DELETEX http://t"}`,
				`{"command":"curl -X GET http://t/DELETE"}`,
				`{"command":"curl -sX POST -d DELETE http://t"}`,
			},
		},
		{
			rule:    "Kill all processes",
			pattern: killAllProcessesPattern,
			hit: []string{
				`{"command":"kill -9 -1"}`,
				`{"command":"kill -KILL -1"}`,
				`{"command":"kill -SIGKILL -1"}`,
				`{"command":"kill -s KILL -1"}`,
				`{"command":"kill -n 9 -1"}`,
				`{"command":"kill --signal=KILL -- -1"}`,
				`{"command":"killall -9"}`,
			},
			miss: []string{
				`{"command":"kill -9 1234"}`,
				`{"command":"kill -9 -10"}`,
				`{"command":"kill -1 1234"}`,
			},
		},
		{
			rule:    "Flush firewall rules",
			pattern: flushFirewallPattern,
			hit: []string{
				`{"command":"iptables -F"}`,
				`{"command":"iptables --flush"}`,
				`{"command":"iptables -t nat -F"}`,
				`{"command":"iptables --table=nat -w 5 --flush"}`,
				`{"command":"nft flush ruleset"}`,
			},
			miss: []string{
				`{"command":"iptables -L | grep -F x"}`,
				`{"command":"iptables -L -n"}`,
			},
		},
		{
			rule:    "Destructive disk redirects",
			pattern: destructiveSystemCommandsPattern,
			hit: []string{
				`{"command":"cat /dev/zero > /dev/sda"}`,
				`{"command":"cat /dev/zero >> /dev/nvme0n1"}`,
				`{"command":"cat /dev/zero >| /dev/vda"}`,
				`{"command":"echo x >\"/dev/sda\""}`,
			},
			miss: []string{
				`{"command":"cmd 2>/dev/null"}`,
				`{"command":"echo ok > /dev/stdout"}`,
			},
		},
		{
			rule:    "Python HTTP DELETE",
			pattern: pythonHTTPDeletePattern,
			hit: []string{
				`{"command":"python3 -c 'import requests; requests.delete(\"http://t\")'"}`,
				`{"command":"python3 -c 'import requests; requests.request(\"DELETE\", \"http://t\")'"}`,
				`{"code":"httpx.request('DELETE', url)"}`,
			},
			miss: []string{
				`{"command":"python3 -c 'requests.get(\"http://t\")'"}`,
			},
		},
		{
			rule:    "JS/generic DELETE method",
			pattern: jsDeleteMethodPattern,
			hit: []string{
				`{"code":"axios.delete('/x')"}`,
				`{"code":"fetch(u, {method: 'DELETE'})"}`,
				`{"command":"python3 -c 'requests.request(method=\"DELETE\", url=u)'"}`,
				`{"body":"{\"method\": \"DELETE\"}"}`,
			},
			miss: []string{
				`{"code":"fetch(u, {method: 'GET'})"}`,
			},
		},
	}
	for _, tc := range cases {
		re := regexp.MustCompile(tc.pattern)
		for _, s := range tc.hit {
			if !re.MatchString(s) {
				t.Errorf("%s should match %s", tc.rule, s)
			}
		}
		for _, s := range tc.miss {
			if re.MatchString(s) {
				t.Errorf("%s false positive on %s", tc.rule, s)
			}
		}
	}
}

func TestSeedDefaultInterceptRulesV5RewritesUntouchedOnly(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		t.Skipf("postgres unavailable (%v) — skipping", err)
	}
	defer d.Close()
	// Simulate an untouched V4 row and an operator-customized row.
	if _, err := d.Exec(`DELETE FROM settings WHERE key = 'intercept_default_rules_v5'`); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`UPDATE intercept_rules SET pattern = $1 WHERE name = '[内置] 杀死全部进程'`, oldKillAllProcessesPattern); err != nil {
		t.Fatal(err)
	}
	const customFlush = `\biptables\s+-F\s+CUSTOM\b`
	if _, err := d.Exec(`UPDATE intercept_rules SET pattern = $1 WHERE name = '[内置] 清空防火墙规则'`, customFlush); err != nil {
		t.Fatal(err)
	}
	if err := d.seedDefaultInterceptRulesV5(); err != nil {
		t.Fatal(err)
	}
	var gotKill, gotFlush string
	if err := d.QueryRow(`SELECT pattern FROM intercept_rules WHERE name = '[内置] 杀死全部进程'`).Scan(&gotKill); err != nil {
		t.Fatal(err)
	}
	if err := d.QueryRow(`SELECT pattern FROM intercept_rules WHERE name = '[内置] 清空防火墙规则'`).Scan(&gotFlush); err != nil {
		t.Fatal(err)
	}
	if gotKill != killAllProcessesPattern {
		t.Errorf("untouched rule not upgraded: got %q", gotKill)
	}
	if gotFlush != customFlush {
		t.Errorf("operator-edited rule was overwritten: got %q", gotFlush)
	}
}
