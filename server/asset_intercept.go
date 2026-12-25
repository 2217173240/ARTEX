package server

import (
	"fmt"
	"net/http"
	"net/netip"
	"strings"

	"github.com/Autumn-27/artex/db"
)

// --- asset intercept rule CRUD ---
//
// Global asset blocklist: exact/fuzzy domain·ip·url + CIDR. This layer only
// persists rules; the actual match/enforcement logic lives elsewhere.

func (s *Server) assetInterceptListRules(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	rules, err := pg.ListAssetInterceptRules()
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if rules == nil {
		rules = []db.AssetInterceptRule{}
	}
	writeJSON(w, 200, map[string]any{"rules": rules})
}

func (s *Server) assetInterceptCreateRule(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	var req assetInterceptRuleReq
	if err := decode(w, r, &req); err != nil {
		writeJSONDecodeErrMsg(w, err, err.Error())
		return
	}
	if err := validateAssetInterceptRuleReq(&req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	rule, err := pg.CreateAssetInterceptRule(req.Kind, req.Pattern, req.Note, req.Enabled)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	s.m.InvalidateEgressScopeCache(0)
	writeJSON(w, 200, rule)
}

func (s *Server) assetInterceptUpdateRule(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	id, ok := pathInt(r, "id")
	if !ok {
		writeErr(w, 400, "bad rule id")
		return
	}
	var req assetInterceptRuleReq
	if err := decode(w, r, &req); err != nil {
		writeJSONDecodeErrMsg(w, err, err.Error())
		return
	}
	if err := validateAssetInterceptRuleReq(&req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	rule, err := pg.UpdateAssetInterceptRule(id, req.Kind, req.Pattern, req.Note, req.Enabled)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	s.m.InvalidateEgressScopeCache(0)
	writeJSON(w, 200, rule)
}

func (s *Server) assetInterceptDeleteRule(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	id, ok := pathInt(r, "id")
	if !ok {
		writeErr(w, 400, "bad rule id")
		return
	}
	if err := pg.DeleteAssetInterceptRule(id); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	s.m.InvalidateEgressScopeCache(0)
	writeJSON(w, 200, map[string]any{"deleted": id})
}

func (s *Server) assetInterceptToggleRule(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	id, ok := pathInt(r, "id")
	if !ok {
		writeErr(w, 400, "bad rule id")
		return
	}
	var req struct {
		Enabled bool `json:"enabled"`
	}
	if err := decode(w, r, &req); err != nil {
		writeJSONDecodeErrMsg(w, err, err.Error())
		return
	}
	if err := pg.ToggleAssetInterceptRule(id, req.Enabled); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	s.m.InvalidateEgressScopeCache(0)
	writeJSON(w, 200, map[string]any{"ok": true, "enabled": req.Enabled})
}

// --- helpers ---

type assetInterceptRuleReq struct {
	Enabled bool   `json:"enabled"`
	Kind    string `json:"kind"`
	Pattern string `json:"pattern"`
	Note    string `json:"note"`
}

// validateAssetInterceptRuleReq normalizes and validates a rule. It trims the
// pattern, validates and canonicalizes domain/suffix/IP/CIDR kinds, and keeps
// URL patterns free-form.
func validateAssetInterceptRuleReq(req *assetInterceptRuleReq) error {
	req.Pattern = strings.TrimSpace(req.Pattern)
	if req.Pattern == "" {
		return fmt.Errorf("pattern 不能为空")
	}
	switch req.Kind {
	case "exact_domain":
		d, err := db.ValidInterceptDomain(req.Pattern)
		if err != nil {
			return fmt.Errorf("exact_domain 不是有效域名（%v）：%s", err, req.Pattern)
		}
		req.Pattern = d
	case "domain_suffix":
		d, err := db.ValidDomainSuffixPattern(req.Pattern)
		if err != nil {
			return fmt.Errorf("domain_suffix 不是有效域名（%v）：%s", err, req.Pattern)
		}
		req.Pattern = d
	case "fuzzy_domain":
		d, err := db.ValidFuzzyDomainPattern(req.Pattern)
		if err != nil {
			return fmt.Errorf("fuzzy_domain 不是有效域名模式（%v）：%s", err, req.Pattern)
		}
		req.Pattern = d
	case "exact_url", "fuzzy_ip", "fuzzy_url":
		// free-form, no format check
	case "exact_ip":
		canonical := db.CanonicalInterceptIP(req.Pattern)
		if canonical == "" {
			return fmt.Errorf("exact_ip 不是有效 IP 地址：%s", req.Pattern)
		}
		req.Pattern = canonical
	case "cidr":
		prefix, err := netip.ParsePrefix(req.Pattern)
		if err != nil {
			return fmt.Errorf("cidr 不是有效网段（形如 192.168.0.0/16）：%s", req.Pattern)
		}
		req.Pattern = prefix.Masked().String()
	default:
		return fmt.Errorf("kind 无效：%s", req.Kind)
	}
	return nil
}
