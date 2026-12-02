package server

import (
	"testing"
)

func TestValidateAssetInterceptRuleDomainsAndSuffix(t *testing.T) {
	bad := []struct {
		kind    string
		pattern string
	}{
		{"exact_domain", "example.com.."},
		{"exact_domain", "a..example.com"},
		{"exact_domain", ".example.com"},
		{"exact_domain", "a b.example.com"},
		{"exact_domain", "a\x00b.example.com"},
		{"exact_domain", "com"},
		{"exact_domain", "192.0.2.1"},
		{"exact_domain", "2001:db8::1"},
		{"exact_domain", "*.example.com"},
		{"exact_domain", "https://example.com"},
		{"exact_domain", "example.com:443"},
		{"exact_domain", "_bücher.example.com"},
		{"exact_domain", "xn--zz.example.com"},
		{"domain_suffix", "example.com.."},
		{"domain_suffix", "*.example.com.."},
		{"domain_suffix", "a..example.com"},
		{"domain_suffix", "com"},
		{"domain_suffix", "*.com"},
		{"domain_suffix", "192.0.2.1"},
		{"domain_suffix", "*."},
		{"fuzzy_domain", "a..example.com"},
		{"fuzzy_domain", "example.com.."},
		{"fuzzy_domain", ".gov .cn"},
		{"fuzzy_domain", ".gov\x00"},
	}
	for _, tc := range bad {
		req := assetInterceptRuleReq{Enabled: true, Kind: tc.kind, Pattern: tc.pattern}
		if err := validateAssetInterceptRuleReq(&req); err == nil {
			t.Errorf("%s %q accepted as %q, want error", tc.kind, tc.pattern, req.Pattern)
		}
		treq := taskInterceptRuleReq{Enabled: true, Action: "allow", Kind: tc.kind, Pattern: tc.pattern}
		if err := validateTaskInterceptRuleReq(&treq); err == nil {
			t.Errorf("task %s %q accepted as %q, want error", tc.kind, tc.pattern, treq.Pattern)
		}
	}

	good := []struct {
		kind    string
		pattern string
		want    string
	}{
		{"exact_domain", "Example.COM.", "example.com"},
		{"exact_domain", "bücher.example", "xn--bcher-kva.example"},
		{"exact_domain", "_dmarc.Example.com", "_dmarc.example.com"},
		{"domain_suffix", "*.Example.COM.", "example.com"},
		{"domain_suffix", ".shop.example.com", "shop.example.com"},
		{"domain_suffix", "bücher.example", "xn--bcher-kva.example"},
		{"fuzzy_domain", " .GOV.CN. ", ".gov.cn"},
		{"fuzzy_domain", ".gov", ".gov"},
	}
	for _, tc := range good {
		req := assetInterceptRuleReq{Enabled: true, Kind: tc.kind, Pattern: tc.pattern}
		if err := validateAssetInterceptRuleReq(&req); err != nil {
			t.Fatalf("%s %q refused: %v", tc.kind, tc.pattern, err)
		}
		if req.Pattern != tc.want {
			t.Fatalf("%s %q normalized to %q, want %q", tc.kind, tc.pattern, req.Pattern, tc.want)
		}
	}

	if _, err := buildTaskInterceptRules([]taskInterceptRuleReq{{Enabled: true, Action: "allow", Kind: "exact_domain", Pattern: "example.com.."}}); err == nil {
		t.Fatal("buildTaskInterceptRules accepted malformed exact_domain")
	}
}
