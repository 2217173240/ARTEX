package db

import (
	"fmt"
	"net/netip"
	"net/url"
	"strings"
	"unicode"

	"golang.org/x/net/idna"
)

// 资产拦截规则的匹配/执行层。asset_intercept.go 只负责规则存储，这里负责把
// 「目标资产」的域名/IP/URL 与启用中的规则做匹配。供 agent 工具（add_intent、
// insert_assets）在下发意图 / 插入资产前调用，命中则拒绝。

// AssetInterceptKindLabel 返回 kind 的中文标签，用于给 agent 的说明消息。
func AssetInterceptKindLabel(kind string) string {
	switch kind {
	case "exact_domain":
		return "域名(全等)"
	case "exact_ip":
		return "IP(全等)"
	case "exact_url":
		return "URL(全等)"
	case "domain_suffix":
		return "域名(后缀)"
	case "fuzzy_domain":
		return "域名(模糊)"
	case "fuzzy_ip":
		return "IP(模糊)"
	case "fuzzy_url":
		return "URL(模糊)"
	case "cidr":
		return "CIDR 网段"
	}
	return kind
}

// Reason 返回一条可读的命中原因，形如：命中资产拦截规则 [域名(模糊): .gov.cn]（备注）。
func (r AssetInterceptRule) Reason() string {
	s := fmt.Sprintf("命中资产拦截规则 [%s: %s]", AssetInterceptKindLabel(r.Kind), r.Pattern)
	if note := strings.TrimSpace(r.Note); note != "" {
		s += "（" + note + "）"
	}
	return s
}

// normalizeDomainForMatch extracts a lowercased hostname without scheme, path,
// port, or trailing dots so domain rules match consistently across host:port,
// URLs, and trailing-dot FQDNs.
// toLowerASCIIFast lowercases ASCII input without allocating when all bytes are
// already lowercase ASCII. Any non-ASCII byte delegates to strings.ToLower.
func toLowerASCIIFast(s string) string {
	hasUpper := false
	for i := 0; i < len(s); i++ {
		b := s[i]
		if b >= 0x80 {
			return strings.ToLower(s)
		}
		if b >= 'A' && b <= 'Z' {
			hasUpper = true
		}
	}
	if !hasUpper {
		return s
	}
	buf := make([]byte, len(s))
	for i := 0; i < len(s); i++ {
		b := s[i]
		if b >= 'A' && b <= 'Z' {
			b += 'a' - 'A'
		}
		buf[i] = b
	}
	return string(buf)
}

// isPlainASCIIDomain reports whether a lowercased string contains only ASCII
// LDH/dot bytes and no "xn--" punycode label, so idna.Lookup.ToASCII is a no-op
// (or an error that preserves the input unchanged).
func isPlainASCIIDomain(s string) bool {
	if len(s) == 0 {
		return false
	}
	labelStart := 0
	for i := 0; i < len(s); i++ {
		b := s[i]
		if b == '.' {
			if i-labelStart >= 4 && s[labelStart] == 'x' && s[labelStart+1] == 'n' && s[labelStart+2] == '-' && s[labelStart+3] == '-' {
				return false
			}
			labelStart = i + 1
			continue
		}
		if !((b >= 'a' && b <= 'z') || (b >= '0' && b <= '9') || b == '-') {
			return false
		}
	}
	if len(s)-labelStart >= 4 && s[labelStart] == 'x' && s[labelStart+1] == 'n' && s[labelStart+2] == '-' && s[labelStart+3] == '-' {
		return false
	}
	return true
}

func normalizeDomainForMatch(raw string) string {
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
	if strings.IndexByte(s, ':') >= 0 {
		s = stripHostPort(s)
	}
	s = toLowerASCIIFast(strings.TrimSpace(s))
	s = strings.TrimRight(s, ".")
	if s == "" {
		return ""
	}
	if !isPlainASCIIDomain(s) {
		if ascii, err := idna.Lookup.ToASCII(s); err == nil && ascii != "" {
			s = strings.TrimRight(toLowerASCIIFast(ascii), ".")
		}
	}
	return s
}

// CanonicalInterceptDomain lowercases a domain name, strips at most one
// trailing dot, and maps valid IDNA names to ASCII punycode. It never refuses
// malformed targets so target matching stays lenient; pattern validation on
// write lives in ValidInterceptDomain.
func CanonicalInterceptDomain(s string) string {
	d := strings.TrimSuffix(toLowerASCIIFast(strings.TrimSpace(s)), ".")
	if d == "" {
		return ""
	}
	if isPlainASCIIDomain(d) {
		return d
	}
	if ascii, err := idna.Lookup.ToASCII(d); err == nil && ascii != "" {
		return toLowerASCIIFast(ascii)
	}
	return d
}

func canonicalInterceptDomain(s string) (d string, mapped bool) {
	d = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(s)), ".")
	if d == "" {
		return "", false
	}
	if ascii, err := idna.Lookup.ToASCII(d); err == nil && ascii != "" {
		return strings.ToLower(ascii), true
	}
	return d, false
}

func normalizeDomainPattern(raw string) string {
	return CanonicalInterceptDomain(raw)
}

func domainSuffixDomain(s string) string {
	d := strings.TrimSpace(s)
	if rest, ok := strings.CutPrefix(d, "*."); ok {
		return rest
	}
	return strings.TrimPrefix(d, ".")
}

// DomainSuffixPattern canonicalizes a domain_suffix pattern by dropping at most
// one leading "*." or "." prefix so "*.Example.COM." and ".example.com" normalize
// to "example.com".
func DomainSuffixPattern(s string) string {
	return CanonicalInterceptDomain(domainSuffixDomain(s))
}

// ValidInterceptDomain validates an exact_domain rule pattern before storage
// and returns its CanonicalInterceptDomain spelling.
func ValidInterceptDomain(s string) (string, error) {
	for _, r := range strings.TrimSpace(s) {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return "", fmt.Errorf("不能包含空白或控制字符")
		}
	}
	d, mapped := canonicalInterceptDomain(s)
	if d == "" {
		return "", fmt.Errorf("域名不能为空")
	}
	if _, err := netip.ParseAddr(d); err == nil {
		return "", fmt.Errorf("不能填写 IP 地址（请使用 exact_ip 或 cidr）")
	}
	labels := strings.Split(d, ".")
	for _, l := range labels {
		if l == "" {
			return "", fmt.Errorf("包含空标签（如前导点、连续点或多余尾点）")
		}
	}
	if len(labels) < 2 {
		return "", fmt.Errorf("不能仅填写单个标签（请填写完整域名，如 example.com）")
	}
	if strings.Trim(labels[len(labels)-1], "0123456789") == "" {
		return "", fmt.Errorf("末级标签不能全为数字（请使用 exact_ip 或 cidr）")
	}
	if strings.ContainsAny(d, "*/:") {
		return "", fmt.Errorf("不能包含 URL 或通配符字符（*、/、:）")
	}
	if !mapped {
		for _, r := range d {
			if r > unicode.MaxASCII {
				return "", fmt.Errorf("不是有效的国际化域名")
			}
		}
		for _, l := range labels {
			if strings.HasPrefix(l, "xn--") {
				return "", fmt.Errorf("包含无效的 punycode 标签：%s", l)
			}
		}
	}
	return d, nil
}

// ValidDomainSuffixPattern validates a domain_suffix rule pattern after stripping
// one leading "*." or "." prefix.
func ValidDomainSuffixPattern(s string) (string, error) {
	return ValidInterceptDomain(domainSuffixDomain(s))
}

// ValidFuzzyDomainPattern validates a fuzzy_domain rule pattern (allowing
// leading/trailing dots and single labels like ".gov" while rejecting whitespace,
// controls, and empty internal labels such as "..").
func ValidFuzzyDomainPattern(s string) (string, error) {
	t := strings.TrimSpace(s)
	for _, r := range t {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return "", fmt.Errorf("不能包含空白或控制字符")
		}
	}
	if strings.Contains(t, "..") {
		return "", fmt.Errorf("包含空标签（连续点 ..）")
	}
	d := CanonicalInterceptDomain(t)
	if d == "" {
		return "", fmt.Errorf("域名不能为空")
	}
	if strings.Contains(d, "..") {
		return "", fmt.Errorf("包含空标签（连续点 ..）")
	}
	return d, nil
}

func parseCanonicalIP(raw string) (netip.Addr, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return netip.Addr{}, false
	}
	if ap, err := netip.ParseAddrPort(s); err == nil {
		return ap.Addr().Unmap().WithZone(""), true
	}
	s = strings.TrimSuffix(strings.TrimPrefix(s, "["), "]")
	if addr, err := netip.ParseAddr(s); err == nil {
		return addr.Unmap().WithZone(""), true
	}
	return netip.Addr{}, false
}

// CanonicalInterceptIP returns the canonical lowercase textual representation
// of raw (unmapping IPv4-mapped IPv6 addresses and stripping ports/zones), or ""
// if raw cannot be parsed as an IP address.
func CanonicalInterceptIP(raw string) string {
	addr, ok := parseCanonicalIP(raw)
	if !ok {
		return ""
	}
	return addr.String()
}

func prefixContainsAddr(p netip.Prefix, a netip.Addr) bool {
	if p.Addr().Is6() && a.Is4() {
		a = netip.AddrFrom16(a.As16())
	}
	return p.Contains(a)
}

type compiledAssetRule struct {
	rule      AssetInterceptRule
	kind      string
	pattern   string
	norm      string
	dotSuffix string
	isDotRule bool
	addr      netip.Addr
	hasAddr   bool
	prefix    netip.Prefix
	hasPrefix bool
}

func compileAssetRule(r AssetInterceptRule) (compiledAssetRule, bool) {
	p := strings.TrimSpace(r.Pattern)
	if p == "" {
		return compiledAssetRule{}, false
	}
	cr := compiledAssetRule{rule: r, kind: r.Kind, pattern: p}
	switch r.Kind {
	case "exact_domain":
		cr.norm = normalizeDomainPattern(p)
		if cr.norm == "" {
			return compiledAssetRule{}, false
		}
	case "exact_ip":
		if addr, ok := parseCanonicalIP(p); ok {
			cr.addr = addr
			cr.hasAddr = true
		}
	case "exact_url":
	case "domain_suffix":
		cr.norm = DomainSuffixPattern(p)
		if cr.norm == "" {
			return compiledAssetRule{}, false
		}
		cr.dotSuffix = "." + cr.norm
	case "fuzzy_domain":
		cr.norm = normalizeDomainPattern(p)
		if cr.norm == "" {
			return compiledAssetRule{}, false
		}
		cr.isDotRule = strings.HasPrefix(cr.norm, ".")
	case "fuzzy_ip":
		if addr, ok := parseCanonicalIP(p); ok {
			cr.norm = addr.String()
		} else {
			cr.norm = toLowerASCIIFast(p)
		}
	case "fuzzy_url":
		cr.norm = toLowerASCIIFast(p)
	case "cidr":
		prefix, err := netip.ParsePrefix(p)
		if err != nil {
			return compiledAssetRule{}, false
		}
		cr.prefix = prefix
		cr.hasPrefix = true
	default:
		return compiledAssetRule{}, false
	}
	return cr, true
}

type compiledAssetRules struct {
	hasEnabled bool
	rules      []compiledAssetRule
}

func compileAssetInterceptRules(rules []AssetInterceptRule) compiledAssetRules {
	var out compiledAssetRules
	for _, r := range rules {
		if !r.Enabled {
			continue
		}
		out.hasEnabled = true
		if cr, ok := compileAssetRule(r); ok {
			out.rules = append(out.rules, cr)
		}
	}
	return out
}

type normIPCache struct {
	trimmedDone bool
	lowerDone   bool
	addrDone    bool
	canonDone   bool
	trimmed     string
	lower       string
	addr        netip.Addr
	hasAddr     bool
	canon       string
}

type assetMatchState struct {
	domains     []string
	ips         []string
	urls        []string
	normDomains []string
	domainsDone []bool
	normIPs     []normIPCache
	lowerURLs   []string
	urlsDone    []bool
}

func newAssetMatchState(domains, ips, urls []string) assetMatchState {
	return assetMatchState{domains: domains, ips: ips, urls: urls}
}

func (st *assetMatchState) domainAt(i int) string {
	if st.normDomains == nil {
		st.normDomains = make([]string, len(st.domains))
		st.domainsDone = make([]bool, len(st.domains))
	}
	if !st.domainsDone[i] {
		st.normDomains[i] = normalizeDomainForMatch(st.domains[i])
		st.domainsDone[i] = true
	}
	return st.normDomains[i]
}

func (st *assetMatchState) ipSlot(i int) *normIPCache {
	if st.normIPs == nil {
		st.normIPs = make([]normIPCache, len(st.ips))
	}
	return &st.normIPs[i]
}

func (st *assetMatchState) ipAddrAt(i int) (netip.Addr, bool) {
	slot := st.ipSlot(i)
	if !slot.addrDone {
		slot.addr, slot.hasAddr = parseCanonicalIP(st.ips[i])
		slot.addrDone = true
	}
	return slot.addr, slot.hasAddr
}

func (st *assetMatchState) ipTrimmedAt(i int) string {
	slot := st.ipSlot(i)
	if !slot.trimmedDone {
		slot.trimmed = strings.TrimSpace(st.ips[i])
		slot.trimmedDone = true
	}
	return slot.trimmed
}

func (st *assetMatchState) ipLowerAt(i int) string {
	slot := st.ipSlot(i)
	if !slot.lowerDone {
		slot.lower = toLowerASCIIFast(st.ipTrimmedAt(i))
		slot.lowerDone = true
	}
	return slot.lower
}

func (st *assetMatchState) ipCanonAt(i int) string {
	slot := st.ipSlot(i)
	if !slot.canonDone {
		if addr, ok := st.ipAddrAt(i); ok {
			slot.canon = addr.String()
		}
		slot.canonDone = true
	}
	return slot.canon
}

func (st *assetMatchState) urlLowerAt(i int) string {
	if st.lowerURLs == nil {
		st.lowerURLs = make([]string, len(st.urls))
		st.urlsDone = make([]bool, len(st.urls))
	}
	if !st.urlsDone[i] {
		st.lowerURLs[i] = toLowerASCIIFast(st.urls[i])
		st.urlsDone[i] = true
	}
	return st.lowerURLs[i]
}

func matchCompiledRule(cr compiledAssetRule, st *assetMatchState) (string, bool) {
	switch cr.kind {
	case "exact_domain":
		for i, d := range st.domains {
			if nd := st.domainAt(i); nd != "" && nd == cr.norm {
				return d, true
			}
		}
	case "exact_ip":
		if cr.hasAddr {
			for i, ip := range st.ips {
				if addr, ok := st.ipAddrAt(i); ok && addr == cr.addr {
					return ip, true
				}
			}
			return "", false
		}
		for i, ip := range st.ips {
			if strings.EqualFold(st.ipTrimmedAt(i), cr.pattern) {
				return ip, true
			}
		}
	case "exact_url":
		for _, u := range st.urls {
			if strings.TrimSpace(u) == cr.pattern {
				return u, true
			}
		}
	case "domain_suffix":
		for i, d := range st.domains {
			if nd := st.domainAt(i); nd != "" && (nd == cr.norm || strings.HasSuffix(nd, cr.dotSuffix)) {
				return d, true
			}
		}
	case "fuzzy_domain":
		for i, d := range st.domains {
			ld := st.domainAt(i)
			if ld == "" {
				continue
			}
			if cr.isDotRule {
				if strings.HasSuffix(ld, cr.norm) || strings.Contains(ld, cr.norm+".") {
					return d, true
				}
			} else if strings.Contains(ld, cr.norm) {
				return d, true
			}
		}
	case "fuzzy_ip":
		// Match both the raw written spelling and its canonical IP form (e.g. ::1
		// matches 0:0:0:0:0:0:0:1 and ::0001). Whole-address rules are canonicalized;
		// partial prefix rules such as 10.0. keep raw substring matching.
		for i, ip := range st.ips {
			raw := st.ipLowerAt(i)
			if raw == "" {
				continue
			}
			if strings.Contains(raw, cr.norm) {
				return ip, true
			}
			if cip := st.ipCanonAt(i); cip != "" && strings.Contains(cip, cr.norm) {
				return ip, true
			}
		}
	case "fuzzy_url":
		for i, u := range st.urls {
			if u != "" && strings.Contains(st.urlLowerAt(i), cr.norm) {
				return u, true
			}
		}
	case "cidr":
		if !cr.hasPrefix {
			return "", false
		}
		for i, ip := range st.ips {
			// Canonical first: rejects zone-qualified IPv6 literals identically.
			if addr, ok := st.ipAddrAt(i); ok && prefixContainsAddr(cr.prefix, addr) {
				return ip, true
			}
		}
	}
	return "", false
}

func (m compiledAssetRules) match(st *assetMatchState) (AssetInterceptRule, string, bool) {
	for _, cr := range m.rules {
		if v, ok := matchCompiledRule(cr, st); ok {
			return cr.rule, v, true
		}
	}
	return AssetInterceptRule{}, "", false
}

// matchOne 判断单条启用规则是否命中给定的域名/IP/URL 候选串，返回命中的具体值。
func matchOne(r AssetInterceptRule, domains, ips, urls []string) (string, bool) {
	cr, ok := compileAssetRule(r)
	if !ok {
		return "", false
	}
	st := newAssetMatchState(domains, ips, urls)
	return matchCompiledRule(cr, &st)
}

// MatchAssetInterceptRules 返回第一条命中给定 域名/IP/URL 候选串的启用规则，及命中的具体值。
// 供 insert_assets 用原始输入（尚未落库的 assetInputItem）匹配。
func MatchAssetInterceptRules(rules []AssetInterceptRule, domains, ips, urls []string) (AssetInterceptRule, string, bool) {
	if len(rules) == 0 {
		return AssetInterceptRule{}, "", false
	}
	st := newAssetMatchState(domains, ips, urls)
	for _, r := range rules {
		if !r.Enabled {
			continue
		}
		cr, ok := compileAssetRule(r)
		if !ok {
			continue
		}
		if v, ok := matchCompiledRule(cr, &st); ok {
			return r, v, true
		}
	}
	return AssetInterceptRule{}, "", false
}

// interceptCandidates 提取一个已落库资产用于拦截匹配的 域名/IP/URL 候选串。
// URL 的 host 会被拆出并归类，使「只带 URL」的服务类资产也能被 域名/IP 规则命中。
func (a *Asset) interceptCandidates() (domains, ips, urls []string) {
	add := func(dst *[]string, s string) {
		if s = strings.TrimSpace(s); s != "" {
			*dst = append(*dst, s)
		}
	}
	add(&domains, a.Domain)
	add(&domains, a.RootDomain)
	for _, d := range a.BoundDomains {
		add(&domains, d)
	}
	add(&ips, a.IP)
	add(&urls, a.URL)
	if a.URL != "" {
		if u, err := url.Parse(a.URL); err == nil {
			if h := u.Hostname(); h != "" {
				if _, ok := parseCanonicalIP(h); ok {
					add(&ips, h)
				} else {
					add(&domains, h)
				}
			}
		}
	}
	return domains, ips, urls
}

// InterceptLabel 返回资产的简短标识，用于给 agent 的说明消息。
func (a *Asset) InterceptLabel() string {
	var target string
	switch {
	case a.Domain != "":
		target = a.Domain
	case a.URL != "":
		target = a.URL
	case a.IP != "":
		target = a.IP
	default:
		target = fmt.Sprintf("#%d", a.ID)
	}
	return fmt.Sprintf("资产#%d[%s] %s", a.ID, a.Type, target)
}

// hasEnabledRule 判断规则集里是否存在任一启用规则。
func hasEnabledRule(rules []AssetInterceptRule) bool {
	for _, r := range rules {
		if r.Enabled {
			return true
		}
	}
	return false
}

// AssetGateDecision 是「先拦截后允许」闸门对一组候选串的判定结果。
type AssetGateDecision struct {
	Allowed bool
	Reason  string // 被拒原因（不含资产标识）；Allowed=true 时为空
}

// EvaluateAssetGate 执行任务级闸门判定：
//  1. 命中任一启用的 blockRules → 拒绝（拦截原因）。
//  2. 否则若 allowRules 存在启用项且都不命中 → 拒绝（不在允许范围）。
//  3. 否则放行。
//
// allowRules 为空/无启用项时，允许闸门不生效（即不启用白名单，全部放行），
// 避免「未配置允许规则」把所有资产挡掉。
func evaluateCompiledAssetGate(block, allow compiledAssetRules, st *assetMatchState) AssetGateDecision {
	if rule, _, ok := block.match(st); ok {
		return AssetGateDecision{Allowed: false, Reason: rule.Reason()}
	}
	if allow.hasEnabled {
		if _, _, ok := allow.match(st); !ok {
			return AssetGateDecision{Allowed: false, Reason: "不在任务允许(白名单)范围内，不允许测试"}
		}
	}
	return AssetGateDecision{Allowed: true}
}

func EvaluateAssetGate(blockRules, allowRules []AssetInterceptRule, domains, ips, urls []string) AssetGateDecision {
	st := newAssetMatchState(domains, ips, urls)
	if rule, _, ok := matchRulesWithState(blockRules, &st); ok {
		return AssetGateDecision{Allowed: false, Reason: rule.Reason()}
	}
	if hasEnabledRule(allowRules) {
		if _, _, ok := matchRulesWithState(allowRules, &st); !ok {
			return AssetGateDecision{Allowed: false, Reason: "不在任务允许(白名单)范围内，不允许测试"}
		}
	}
	return AssetGateDecision{Allowed: true}
}

func matchRulesWithState(rules []AssetInterceptRule, st *assetMatchState) (AssetInterceptRule, string, bool) {
	for _, r := range rules {
		if !r.Enabled {
			continue
		}
		cr, ok := compileAssetRule(r)
		if !ok {
			continue
		}
		if v, ok := matchCompiledRule(cr, st); ok {
			return r, v, true
		}
	}
	return AssetInterceptRule{}, "", false
}

// AssetInterceptHit 描述一个被闸门拒绝的资产（拦截命中 或 不在允许范围）。
type AssetInterceptHit struct {
	Asset  *Asset
	Reason string // 可读原因
}

// Describe 返回一条可读的说明：资产信息 + 原因。
func (h AssetInterceptHit) Describe() string {
	return fmt.Sprintf("%s → %s", h.Asset.InterceptLabel(), h.Reason)
}

// ListAssetInterceptRules 是 *DB 同名方法的透传，让只持有 AssetStore 的调用方
// （如 agent 工具）也能读取规则。
func (s *AssetStore) ListAssetInterceptRules() ([]AssetInterceptRule, error) {
	return s.db.ListAssetInterceptRules()
}

// CheckAssetsIntercept 按 id 载入资产，逐个执行「先拦截后允许」闸门判定，返回所有
// 被拒的资产。拦截规则 = 全局 ∪ 任务级 block；允许规则 = 任务级 allow（仅本任务）。
// 无 id 时快速返回。用全局 GetByIDs（不受任务范围过滤）以保证拦截不被 scope 削弱。
func (s *AssetStore) CheckAssetsIntercept(taskID int64, ids []int64) ([]AssetInterceptHit, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	blockRules, err := s.db.ListAssetInterceptRules()
	if err != nil {
		return nil, err
	}
	var allowRules []AssetInterceptRule
	if taskID > 0 {
		tb, ta, err := s.TaskInterceptRulesSplit(taskID)
		if err != nil {
			return nil, err
		}
		blockRules = append(blockRules, tb...)
		allowRules = ta
	}
	// 既无拦截规则、也无启用的允许规则 → 无需判定，全部放行。
	if len(blockRules) == 0 && !hasEnabledRule(allowRules) {
		return nil, nil
	}
	assets, err := s.GetByIDs(ids)
	if err != nil {
		return nil, err
	}
	blockCompiled := compileAssetInterceptRules(blockRules)
	allowCompiled := compileAssetInterceptRules(allowRules)
	var hits []AssetInterceptHit
	for _, a := range assets {
		domains, ips, urls := a.interceptCandidates()
		st := newAssetMatchState(domains, ips, urls)
		if d := evaluateCompiledAssetGate(blockCompiled, allowCompiled, &st); !d.Allowed {
			hits = append(hits, AssetInterceptHit{Asset: a, Reason: d.Reason})
		}
	}
	return hits, nil
}
