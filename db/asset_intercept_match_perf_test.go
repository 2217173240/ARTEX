package db

import (
	"fmt"
	"net"
	"net/url"
	"strings"
	"testing"

	"golang.org/x/net/idna"
)

func refNormalizeDomainForMatch(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if strings.Contains(s, "://") {
		if u, err := url.Parse(s); err == nil {
			s = u.Hostname()
		} else {
			_, rest, _ := strings.Cut(s, "://")
			if i := strings.IndexByte(rest, '/'); i >= 0 {
				rest = rest[:i]
			}
			s = rest
		}
	} else if idx := strings.IndexByte(s, '/'); idx >= 0 {
		s = s[:idx]
	}
	s = stripHostPort(s)
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.TrimRight(s, ".")
	if s == "" {
		return ""
	}
	if ascii, err := idna.Lookup.ToASCII(s); err == nil && ascii != "" {
		s = strings.ToLower(strings.TrimRight(ascii, "."))
	}
	return s
}

func refMatchOne(r AssetInterceptRule, domains, ips, urls []string) (string, bool) {
	p := strings.TrimSpace(r.Pattern)
	if p == "" {
		return "", false
	}
	switch r.Kind {
	case "exact_domain":
		lp := normalizeDomainPattern(p)
		if lp == "" {
			return "", false
		}
		for _, d := range domains {
			if nd := refNormalizeDomainForMatch(d); nd != "" && nd == lp {
				return d, true
			}
		}
	case "exact_ip":
		cp := CanonicalInterceptIP(p)
		for _, ip := range ips {
			if cp != "" {
				if CanonicalInterceptIP(ip) == cp {
					return ip, true
				}
				continue
			}
			if strings.EqualFold(strings.TrimSpace(ip), p) {
				return ip, true
			}
		}
	case "exact_url":
		for _, u := range urls {
			if strings.TrimSpace(u) == p {
				return u, true
			}
		}
	case "domain_suffix":
		want := DomainSuffixPattern(p)
		if want == "" {
			return "", false
		}
		for _, d := range domains {
			if nd := refNormalizeDomainForMatch(d); nd != "" && (nd == want || strings.HasSuffix(nd, "."+want)) {
				return d, true
			}
		}
	case "fuzzy_domain":
		lp := normalizeDomainPattern(p)
		if lp == "" {
			return "", false
		}
		isDotRule := strings.HasPrefix(lp, ".")
		for _, d := range domains {
			ld := refNormalizeDomainForMatch(d)
			if ld == "" {
				continue
			}
			if isDotRule {
				if strings.HasSuffix(ld, lp) || strings.Contains(ld, lp+".") {
					return d, true
				}
			} else if strings.Contains(ld, lp) {
				return d, true
			}
		}
	case "fuzzy_ip":
		lp := strings.ToLower(p)
		if cp := CanonicalInterceptIP(p); cp != "" {
			lp = cp
		}
		for _, ip := range ips {
			raw := strings.ToLower(strings.TrimSpace(ip))
			if raw == "" {
				continue
			}
			if strings.Contains(raw, lp) {
				return ip, true
			}
			if cip := CanonicalInterceptIP(raw); cip != "" && strings.Contains(cip, lp) {
				return ip, true
			}
		}
	case "fuzzy_url":
		lp := strings.ToLower(p)
		for _, u := range urls {
			if u != "" && strings.Contains(strings.ToLower(u), lp) {
				return u, true
			}
		}
	case "cidr":
		_, ipnet, err := net.ParseCIDR(p)
		if err != nil {
			return "", false
		}
		for _, ip := range ips {
			if cip := CanonicalInterceptIP(ip); cip != "" {
				if pip := net.ParseIP(cip); pip != nil && ipnet.Contains(pip) {
					return ip, true
				}
			}
		}
	}
	return "", false
}

func TestNormalizeDomainForMatchEquivalence(t *testing.T) {
	inputs := []string{
		"",
		"   ",
		".",
		"...",
		"example.com",
		"EXAMPLE.COM.",
		"api-1.Example.COM:8443",
		"https://user:pass@Example.COM:8443/v1/items?a=1",
		"http://[::1]:8080/path",
		"政府.cn",
		"www.xn--mxtq1m.cn.",
		"XN--MXTQ1M.CN",
		"ab--cd.example.com",
		"sub_domain.example.com",
		"http://invalid host/path",
		"host/path/to/resource",
		"  api.gov.cn.  ",
	}
	for _, in := range inputs {
		got := normalizeDomainForMatch(in)
		want := refNormalizeDomainForMatch(in)
		if got != want {
			t.Fatalf("normalizeDomainForMatch(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestMatchAssetInterceptRulesEquivalence(t *testing.T) {
	rules := []AssetInterceptRule{
		{ID: 1, Enabled: false, Kind: "exact_domain", Pattern: "example.com"},
		{ID: 2, Enabled: true, Kind: "exact_domain", Pattern: "   "},
		{ID: 3, Enabled: true, Kind: "exact_domain", Pattern: "xn--mxtq1m.cn"},
		{ID: 4, Enabled: true, Kind: "domain_suffix", Pattern: "*.Example.GOV."},
		{ID: 5, Enabled: true, Kind: "fuzzy_domain", Pattern: ".政府.cn"},
		{ID: 6, Enabled: true, Kind: "fuzzy_domain", Pattern: "internal-api"},
		{ID: 7, Enabled: true, Kind: "exact_ip", Pattern: "2001:db8::1"},
		{ID: 8, Enabled: true, Kind: "exact_ip", Pattern: "not-an-ip"},
		{ID: 9, Enabled: true, Kind: "fuzzy_ip", Pattern: "10.0."},
		{ID: 10, Enabled: true, Kind: "fuzzy_ip", Pattern: "203.0.113.5"},
		{ID: 11, Enabled: true, Kind: "exact_url", Pattern: "https://target.local/admin"},
		{ID: 12, Enabled: true, Kind: "fuzzy_url", Pattern: "/Secret"},
		{ID: 13, Enabled: true, Kind: "cidr", Pattern: "::ffff:192.0.2.0/120"},
		{ID: 14, Enabled: true, Kind: "cidr", Pattern: "192.168.0.0/16"},
		{ID: 15, Enabled: true, Kind: "cidr", Pattern: "invalid-cidr"},
		{ID: 16, Enabled: true, Kind: "cidr", Pattern: "fe80::/10"},
	}

	candidates := []struct {
		domains, ips, urls []string
	}{
		{[]string{"政府.cn"}, nil, nil},
		{[]string{"sub.example.gov:443"}, nil, nil},
		{[]string{"https://user:pw@www.xn--mxtq1m.cn:8443/x"}, nil, nil},
		{[]string{"my-internal-api.corp"}, nil, nil},
		{[]string{"safe.example.org"}, []string{"2001:0DB8:0:0:0:0:0:1"}, nil},
		{nil, []string{"  NOT-AN-IP  "}, nil},
		{nil, []string{"::ffff:cb00:7105"}, nil},
		{nil, []string{"192.0.2.42"}, nil},
		{nil, []string{"::ffff:192.168.10.20"}, nil},
		{nil, []string{"fe80::99%eth0"}, nil},
		{nil, []string{"10.0.5.5"}, nil},
		{nil, nil, []string{"  https://target.local/admin  "}},
		{nil, nil, []string{"https://example.org/api/secret/key"}},
		{[]string{"safe.example.org"}, []string{"198.51.100.7"}, []string{"https://safe.example.org/"}},
	}

	for i, c := range candidates {
		compiled := compileAssetInterceptRules(rules)
		st := newAssetMatchState(c.domains, c.ips, c.urls)
		gotRule, gotVal, gotOK := compiled.match(&st)
		gotRule2, gotVal2, gotOK2 := MatchAssetInterceptRules(rules, c.domains, c.ips, c.urls)

		var wantRule AssetInterceptRule
		var wantVal string
		wantOK := false
		for _, r := range rules {
			if !r.Enabled {
				continue
			}
			if v, ok := refMatchOne(r, c.domains, c.ips, c.urls); ok {
				wantRule, wantVal, wantOK = r, v, true
				break
			}
		}
		if gotOK != wantOK || gotVal != wantVal || gotRule.ID != wantRule.ID {
			t.Fatalf("case %d compiled mismatch: got (%v, %q, id=%d), want (%v, %q, id=%d)",
				i, gotOK, gotVal, gotRule.ID, wantOK, wantVal, wantRule.ID)
		}
		if gotOK2 != wantOK || gotVal2 != wantVal || gotRule2.ID != wantRule.ID {
			t.Fatalf("case %d direct mismatch: got (%v, %q, id=%d), want (%v, %q, id=%d)",
				i, gotOK2, gotVal2, gotRule2.ID, wantOK, wantVal, wantRule.ID)
		}
	}

	// Verify IPv6 ::/0 matches unmapped IPv4 just like net.IPNet.Contains.
	allV6 := compileAssetInterceptRules([]AssetInterceptRule{{ID: 99, Enabled: true, Kind: "cidr", Pattern: "::/0"}})
	st := newAssetMatchState(nil, []string{"1.2.3.4"}, nil)
	if _, _, ok := allV6.match(&st); !ok {
		t.Fatal("expected ::/0 CIDR to match 1.2.3.4 identically to net.IPNet.Contains")
	}
	// Verify IPv4 0.0.0.0/0 does not match non-mapped IPv6.
	allV4 := compileAssetInterceptRules([]AssetInterceptRule{{ID: 100, Enabled: true, Kind: "cidr", Pattern: "0.0.0.0/0"}})
	st2 := newAssetMatchState(nil, []string{"::1"}, nil)
	if _, _, ok := allV4.match(&st2); ok {
		t.Fatal("expected 0.0.0.0/0 CIDR not to match ::1")
	}
}

func BenchmarkCheckAssetsInterceptBatchPath(b *testing.B) {
	rules := make([]AssetInterceptRule, 0, 60)
	for i := range 20 {
		rules = append(rules, AssetInterceptRule{ID: int64(i + 1), Enabled: true, Kind: "cidr", Pattern: fmt.Sprintf("10.%d.0.0/16", i+1)})
	}
	for i := range 20 {
		rules = append(rules, AssetInterceptRule{ID: int64(i + 21), Enabled: true, Kind: "domain_suffix", Pattern: fmt.Sprintf("*.forbidden-%d.gov.cn", i)})
	}
	for i := range 10 {
		rules = append(rules, AssetInterceptRule{ID: int64(i + 41), Enabled: true, Kind: "fuzzy_domain", Pattern: fmt.Sprintf("internal-bank-%d.local", i)})
	}
	for i := range 10 {
		rules = append(rules, AssetInterceptRule{ID: int64(i + 51), Enabled: true, Kind: "fuzzy_ip", Pattern: fmt.Sprintf("192.168.%d.", i+10)})
	}
	type cands struct{ domains, ips, urls []string }
	assets := make([]cands, 500)
	for i := range assets {
		assets[i] = cands{
			domains: []string{
				fmt.Sprintf("api-%d.customer-app.example.com:8443", i),
				fmt.Sprintf("https://admin-%d.customer-app.example.com/v1/login", i),
			},
			ips:  []string{fmt.Sprintf("203.0.113.%d", i%250+1), fmt.Sprintf("2001:db8::%x", i+1)},
			urls: []string{fmt.Sprintf("https://api-%d.customer-app.example.com/api/v1/resource?id=%d", i, i)},
		}
	}
	b.Run("BeforeRefLoop", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			for _, a := range assets {
				for _, r := range rules {
					if _, ok := refMatchOne(r, a.domains, a.ips, a.urls); ok {
						b.Fatal("unexpected hit")
					}
				}
			}
		}
	})
	b.Run("AfterCompiledBatch", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			compiled := compileAssetInterceptRules(rules)
			var allow compiledAssetRules
			for _, a := range assets {
				st := newAssetMatchState(a.domains, a.ips, a.urls)
				if d := evaluateCompiledAssetGate(compiled, allow, &st); !d.Allowed {
					b.Fatal("unexpected block")
				}
			}
		}
	})
}
