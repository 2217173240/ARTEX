package db

import "testing"

func rule(kind, pattern string, enabled bool) AssetInterceptRule {
	return AssetInterceptRule{Kind: kind, Pattern: pattern, Enabled: enabled}
}

func TestMatchAssetInterceptRules(t *testing.T) {
	cases := []struct {
		name    string
		rules   []AssetInterceptRule
		domains []string
		ips     []string
		urls    []string
		want    bool
		wantVal string
	}{
		{"内置模糊政府域名命中", []AssetInterceptRule{rule("fuzzy_domain", ".gov.cn", true)},
			[]string{"www.beijing.gov.cn"}, nil, nil, true, "www.beijing.gov.cn"},
		{"模糊教育域名命中", []AssetInterceptRule{rule("fuzzy_domain", ".edu", true)},
			[]string{"mit.edu"}, nil, nil, true, "mit.edu"},
		{"全等域名命中大小写不敏感", []AssetInterceptRule{rule("exact_domain", "Example.com", true)},
			[]string{"example.com"}, nil, nil, true, "example.com"},
		{"全等域名不命中子域", []AssetInterceptRule{rule("exact_domain", "example.com", true)},
			[]string{"a.example.com"}, nil, nil, false, ""},
		{"全等IP命中", []AssetInterceptRule{rule("exact_ip", "203.0.113.5", true)},
			nil, []string{"203.0.113.5"}, nil, true, "203.0.113.5"},
		{"模糊IP前缀命中", []AssetInterceptRule{rule("fuzzy_ip", "203.0.113.", true)},
			nil, []string{"203.0.113.99"}, nil, true, "203.0.113.99"},
		{"CIDR 命中", []AssetInterceptRule{rule("cidr", "192.168.0.0/16", true)},
			nil, []string{"192.168.5.20"}, nil, true, "192.168.5.20"},
		{"CIDR 不命中", []AssetInterceptRule{rule("cidr", "192.168.0.0/16", true)},
			nil, []string{"10.0.0.1"}, nil, false, ""},
		{"全等URL命中", []AssetInterceptRule{rule("exact_url", "https://a.gov.cn/login", true)},
			nil, nil, []string{"https://a.gov.cn/login"}, true, "https://a.gov.cn/login"},
		{"模糊URL命中路径", []AssetInterceptRule{rule("fuzzy_url", "/admin", true)},
			nil, nil, []string{"https://x.com/admin/panel"}, true, "https://x.com/admin/panel"},
		{"禁用规则不命中", []AssetInterceptRule{rule("fuzzy_domain", ".gov.cn", false)},
			[]string{"www.gov.cn"}, nil, nil, false, ""},
		{"无规则不命中", nil, []string{"www.gov.cn"}, nil, nil, false, ""},
		{"空pattern不命中", []AssetInterceptRule{rule("fuzzy_domain", "  ", true)},
			[]string{"www.gov.cn"}, nil, nil, false, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r, val, ok := MatchAssetInterceptRules(c.rules, c.domains, c.ips, c.urls)
			if ok != c.want {
				t.Fatalf("命中 = %v, 期望 %v (rule=%+v)", ok, c.want, r)
			}
			if ok && val != c.wantVal {
				t.Fatalf("命中值 = %q, 期望 %q", val, c.wantVal)
			}
		})
	}
}

func TestEvaluateAssetGate(t *testing.T) {
	block := []AssetInterceptRule{rule("fuzzy_domain", ".gov.cn", true)}
	allow := []AssetInterceptRule{rule("fuzzy_domain", "example.com", true)}

	// 1. 命中拦截规则 → 拒绝（拦截原因优先）。
	if d := EvaluateAssetGate(block, allow, []string{"www.gov.cn"}, nil, nil); d.Allowed {
		t.Fatal("命中拦截规则应被拒绝")
	}

	// 2. 未命中拦截、有允许规则但不命中 → 拒绝（不允许）。
	d := EvaluateAssetGate(block, allow, []string{"foo.other.com"}, nil, nil)
	if d.Allowed {
		t.Fatal("有白名单且不命中应被拒绝")
	}
	if d.Reason == "" {
		t.Fatal("拒绝应带原因")
	}

	// 3. 未命中拦截、命中允许规则 → 放行。
	if d := EvaluateAssetGate(block, allow, []string{"api.example.com"}, nil, nil); !d.Allowed {
		t.Fatal("命中白名单应放行")
	}

	// 4. 无允许规则（白名单未启用）→ 未命中拦截即放行。
	if d := EvaluateAssetGate(block, nil, []string{"foo.other.com"}, nil, nil); !d.Allowed {
		t.Fatal("无白名单时未命中拦截应放行")
	}

	// 5. 允许规则全部禁用 → 视为白名单未启用，放行。
	disabledAllow := []AssetInterceptRule{rule("fuzzy_domain", "example.com", false)}
	if d := EvaluateAssetGate(nil, disabledAllow, []string{"foo.other.com"}, nil, nil); !d.Allowed {
		t.Fatal("白名单全禁用时应放行")
	}

	// 6. 拦截优先于允许：同一目标既命中拦截又命中允许 → 拒绝。
	if d := EvaluateAssetGate(
		[]AssetInterceptRule{rule("fuzzy_domain", ".gov.cn", true)},
		[]AssetInterceptRule{rule("fuzzy_domain", ".gov.cn", true)},
		[]string{"www.gov.cn"}, nil, nil,
	); d.Allowed {
		t.Fatal("拦截应优先于允许")
	}
}

func TestAssetInterceptCandidates(t *testing.T) {
	// 只带 URL 的服务资产：host 应被拆出并归入域名候选，从而被 fuzzy_domain 命中。
	a := &Asset{Type: "service", URL: "https://portal.beijing.gov.cn:8443/app"}
	domains, _, urls := a.interceptCandidates()
	if len(urls) != 1 || urls[0] != a.URL {
		t.Fatalf("urls = %v", urls)
	}
	found := false
	for _, d := range domains {
		if d == "portal.beijing.gov.cn" {
			found = true
		}
	}
	if !found {
		t.Fatalf("URL host 未拆入域名候选: %v", domains)
	}
	r, _, ok := MatchAssetInterceptRules([]AssetInterceptRule{rule("fuzzy_domain", ".gov.cn", true)}, domains, nil, urls)
	if !ok {
		t.Fatalf("仅带 URL 的政府服务资产应被 fuzzy_domain 命中, rule=%+v", r)
	}

	// URL host 是 IP 时应归入 IP 候选，可被 CIDR 命中。
	b := &Asset{Type: "service", URL: "http://10.1.2.3/x"}
	_, ips, _ := b.interceptCandidates()
	if r, _, ok := MatchAssetInterceptRules([]AssetInterceptRule{rule("cidr", "10.0.0.0/8", true)}, nil, ips, nil); !ok {
		t.Fatalf("URL 中的 IP 应被 CIDR 命中, ips=%v rule=%+v", ips, r)
	}

	// Zone-qualified and expanded IPv6 URL hosts are IPs too, not domains.
	for _, u := range []string{"http://[fe80::1%25eth0]:8080/x", "http://[FE80:0:0:0:0:0:0:1]/"} {
		c := &Asset{Type: "service", URL: u}
		_, cips, _ := c.interceptCandidates()
		for _, r := range []AssetInterceptRule{
			rule("exact_ip", "fe80::1", true),
			rule("fuzzy_ip", "fe80::1", true),
			rule("cidr", "fe80::/10", true),
		} {
			if _, _, ok := MatchAssetInterceptRules([]AssetInterceptRule{r}, nil, cips, nil); !ok {
				t.Fatalf("URL %s: %s rule %s missed, ips=%v", u, r.Kind, r.Pattern, cips)
			}
		}
	}
}

func TestMatchAssetInterceptRulesFuzzyDomainLabelBoundary(t *testing.T) {
	cases := []struct {
		name    string
		pattern string
		domain  string
		want    bool
	}{
		// True positives for dot-prefixed rules
		{"dot-gov matches .gov", ".gov", "whitehouse.gov", true},
		{"dot-gov matches .gov.uk", ".gov", "www.gov.uk", true},
		{"dot-gov matches .gov.cn", ".gov", "www.beijing.gov.cn", true},
		{"dot-gov matches trailing dot FQDN", ".gov", "WHITEHOUSE.GOV.", true},
		{"dot-gov-cn matches .gov.cn", ".gov.cn", "www.beijing.gov.cn", true},
		{"dot-gov-cn matches trailing dot", ".gov.cn", "sub.gov.cn.", true},
		{"dot-edu matches .edu", ".edu", "mit.edu", true},
		{"dot-edu matches .edu.cn", ".edu", "tsinghua.edu.cn", true},
		{"dot-edu matches trailing dot", ".edu", "mit.edu.", true},
		{"dot-edu-cn matches .edu.cn", ".edu.cn", "tsinghua.edu.cn", true},

		// False-positive regressions for dot-prefixed rules
		{"dot-gov rejects governance.acme.com", ".gov", "governance.acme.com", false},
		{"dot-gov rejects mygov.com", ".gov", "mygov.com", false},
		{"dot-gov rejects mygov.example.com", ".gov", "mygov.example.com", false},
		{"dot-gov-cn rejects mygov.cn", ".gov.cn", "mygov.cn", false},
		{"dot-edu rejects education.io", ".edu", "education.io", false},
		{"dot-edu rejects education.acme.com", ".edu", "education.acme.com", false},
		{"dot-edu-cn rejects myedu.cn", ".edu.cn", "myedu.cn", false},

		// Non-dot substring rules keep backward-compatible substring matching
		{"non-dot substring matches subdomain", "example.com", "api.example.com", true},
		{"non-dot substring matches infix", "example.com", "myexample.com", true},

		// Port, URL, trailing-dot, and allow-control cases
		{"governance.example.com allowed under .gov", ".gov", "governance.example.com", false},
		{"education.example.org allowed under .edu", ".edu", "education.example.org", false},
		{"whitehouse.gov:22 blocked under .gov", ".gov", "whitehouse.gov:22", true},
		{"mit.edu:8443 blocked under .edu", ".edu", "mit.edu:8443", true},
		{"https://whitehouse.gov/admin blocked under .gov", ".gov", "https://whitehouse.gov/admin", true},
		{"whitehouse.gov. blocked under .gov", ".gov", "whitehouse.gov.", true},
		{"trailing-dot rule .gov. blocks whitehouse.gov", ".gov.", "whitehouse.gov", true},
		{"bare dot rule . does not match", ".", "whitehouse.gov", false},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rules := []AssetInterceptRule{rule("fuzzy_domain", c.pattern, true)}
			_, val, ok := MatchAssetInterceptRules(rules, []string{c.domain}, nil, nil)
			if ok != c.want {
				t.Fatalf("MatchAssetInterceptRules(%q, %q) = (%v, %q), want %v", c.pattern, c.domain, ok, val, c.want)
			}
		})
	}

	t.Run("bound_domains host:port blocked under .gov", func(t *testing.T) {
		a := &Asset{
			Type:         "domain",
			Domain:       "app.example.com",
			BoundDomains: []string{"whitehouse.gov:443"},
		}
		domains, ips, urls := a.interceptCandidates()
		_, val, ok := MatchAssetInterceptRules([]AssetInterceptRule{rule("fuzzy_domain", ".gov", true)}, domains, ips, urls)
		if !ok || val != "whitehouse.gov:443" {
			t.Fatalf("expected bound_domains host:port to match .gov, got ok=%v val=%q", ok, val)
		}
	})

	t.Run("exact_domain normalizes host:port and trailing dots", func(t *testing.T) {
		rules := []AssetInterceptRule{rule("exact_domain", "WhiteHouse.gov.", true)}
		if _, _, ok := MatchAssetInterceptRules(rules, []string{"whitehouse.gov:443"}, nil, nil); !ok {
			t.Fatal("exact_domain should match host:port")
		}
		if _, _, ok := MatchAssetInterceptRules(rules, []string{"https://whitehouse.gov/admin"}, nil, nil); !ok {
			t.Fatal("exact_domain should match URL domain")
		}
		if _, _, ok := MatchAssetInterceptRules([]AssetInterceptRule{rule("exact_domain", ".", true)}, []string{"whitehouse.gov"}, nil, nil); ok {
			t.Fatal("bare dot exact_domain rule must not match")
		}
	})

	t.Run("exact_ip and fuzzy_ip canonicalize IPv6 and mapped IPv4", func(t *testing.T) {
		if _, _, ok := MatchAssetInterceptRules([]AssetInterceptRule{rule("exact_ip", "2001:0db8:0000:0000:0000:0000:0000:0001", true)}, nil, []string{"2001:DB8::1"}, nil); !ok {
			t.Fatal("exact_ip should canonicalize IPv6 forms")
		}
		if _, _, ok := MatchAssetInterceptRules([]AssetInterceptRule{rule("exact_ip", "127.0.0.1", true)}, nil, []string{"::ffff:127.0.0.1"}, nil); !ok {
			t.Fatal("exact_ip should match IPv4-mapped IPv6")
		}
		if _, _, ok := MatchAssetInterceptRules([]AssetInterceptRule{rule("fuzzy_ip", "fe80:", true)}, nil, []string{"FE80::1"}, nil); !ok {
			t.Fatal("fuzzy_ip should be case-insensitive")
		}
		if _, _, ok := MatchAssetInterceptRules([]AssetInterceptRule{rule("fuzzy_ip", "::1", true)}, nil, []string{"0:0:0:0:0:0:0:1"}, nil); !ok {
			t.Fatal("fuzzy_ip should match expanded IPv6 spelling")
		}
		if _, _, ok := MatchAssetInterceptRules([]AssetInterceptRule{rule("fuzzy_ip", "::1", true)}, nil, []string{"::0001"}, nil); !ok {
			t.Fatal("fuzzy_ip should match zero-padded IPv6 spelling")
		}
		if _, _, ok := MatchAssetInterceptRules([]AssetInterceptRule{rule("fuzzy_ip", "0:0:0:0:0:0:0:1", true)}, nil, []string{"::1"}, nil); !ok {
			t.Fatal("fuzzy_ip should canonicalize whole-address IPv6 rules")
		}
		if _, _, ok := MatchAssetInterceptRules([]AssetInterceptRule{rule("fuzzy_ip", "203.0.113.5", true)}, nil, []string{"::ffff:cb00:7105"}, nil); !ok {
			t.Fatal("fuzzy_ip should match mapped IPv4")
		}
		if _, _, ok := MatchAssetInterceptRules([]AssetInterceptRule{rule("fuzzy_ip", "fe80::1", true)}, nil, []string{"FE80:0:0:0:0:0:0:1%eth0"}, nil); !ok {
			t.Fatal("fuzzy_ip should match zone-qualified IPv6")
		}
		if _, _, ok := MatchAssetInterceptRules([]AssetInterceptRule{rule("fuzzy_ip", "10.0.", true)}, nil, []string{"10.0.0.0/8"}, nil); !ok {
			t.Fatal("fuzzy_ip should preserve partial prefix matching")
		}
		if _, _, ok := MatchAssetInterceptRules([]AssetInterceptRule{rule("fuzzy_ip", "::1", true)}, nil, []string{"0:0:0:0:0:0:0:2"}, nil); ok {
			t.Fatal("fuzzy_ip ::1 must not match ::2")
		}
		if _, _, ok := MatchAssetInterceptRules([]AssetInterceptRule{rule("cidr", "fe80::/10", true)}, nil, []string{"fe80::1%eth0"}, nil); !ok {
			t.Fatal("cidr should match zone-qualified IPv6")
		}
	})

	t.Run("IDNA domain normalization matches Punycode and Unicode equivalently", func(t *testing.T) {
		if _, _, ok := MatchAssetInterceptRules([]AssetInterceptRule{rule("exact_domain", "xn--mxtq1m.cn", true)}, []string{"政府.cn"}, nil, nil); !ok {
			t.Fatal("Punycode rule should match Unicode domain candidate")
		}
		if _, _, ok := MatchAssetInterceptRules([]AssetInterceptRule{rule("fuzzy_domain", ".政府.cn", true)}, []string{"www.xn--mxtq1m.cn"}, nil, nil); !ok {
			t.Fatal("Unicode dot rule should match Punycode domain candidate")
		}
	})
}
