package httpsecurity

import (
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"syscall"
	"time"
)

var (
	metadataIPs = []netip.Addr{
		netip.MustParseAddr("169.254.169.254"),
		netip.MustParseAddr("168.63.129.16"),
		netip.MustParseAddr("100.100.100.200"),
		netip.MustParseAddr("fd00:ec2::254"),
	}
	nat64Prefixes = []netip.Prefix{
		netip.MustParsePrefix("64:ff9b::/96"),
		netip.MustParsePrefix("64:ff9b:1::/48"),
	}
)

// ProxyURL is a validated outbound proxy URL (http, https, socks5, or socks5h)
// with a verified host, optional IPv6 literal syntax, and valid port range.
// Constructing one through ValidateProxyURL guarantees that credentials are
// never echoed back in validation errors.
type ProxyURL struct {
	u *url.URL
}

// URL returns a shallow copy of the underlying *url.URL, or nil when zero.
func (p ProxyURL) URL() *url.URL {
	if p.u == nil {
		return nil
	}
	cp := *p.u
	if p.u.User != nil {
		u := *p.u.User
		cp.User = &u
	}
	return &cp
}

// IsZero reports whether no proxy URL is configured.
func (p ProxyURL) IsZero() bool { return p.u == nil }

// String returns the canonical URL string, or "" when zero.
func (p ProxyURL) String() string {
	if p.u == nil {
		return ""
	}
	return p.u.String()
}

// Redacted returns the proxy URL with any password masked, or "" when zero.
func (p ProxyURL) Redacted() string {
	if p.u == nil {
		return ""
	}
	return p.u.Redacted()
}

// ValidateProxyURL parses and validates a non-empty outbound proxy URL
// (http/https/socks5/socks5h). Never wraps url.Parse errors, which can leak
// embedded user:pass credentials.
func ValidateProxyURL(raw string) (ProxyURL, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ProxyURL{}, errors.New("代理地址不能为空")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ProxyURL{}, errors.New("解析代理地址失败: URL 格式无效")
	}
	switch u.Scheme {
	case "http", "https", "socks5", "socks5h":
	case "":
		return ProxyURL{}, errors.New("代理缺少协议(用 http://、https://、socks5:// 或 socks5h://)")
	default:
		return ProxyURL{}, errors.New("不支持的代理协议(用 http、https、socks5 或 socks5h)")
	}
	host := u.Hostname()
	if host == "" {
		return ProxyURL{}, errors.New("代理缺少主机地址")
	}
	if u.Opaque != "" || (u.Path != "" && u.Path != "/") || u.ForceQuery || u.RawQuery != "" || strings.Contains(raw, "#") {
		return ProxyURL{}, errors.New("代理地址须包含主机，且不能包含路径、查询或片段")
	}
	// URL parsing checks bracket syntax but does not validate IPv6 literals.
	if strings.ContainsAny(host, "[]:") || strings.HasPrefix(u.Host, "[") {
		if addr, err := netip.ParseAddr(host); !strings.HasPrefix(u.Host, "[") || err != nil || !addr.Is6() {
			return ProxyURL{}, errors.New("代理 IP 地址无效")
		}
	}
	if port := u.Port(); port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return ProxyURL{}, errors.New("代理端口须在 1–65535 之间")
		}
	} else if strings.HasSuffix(u.Host, ":") {
		return ProxyURL{}, errors.New("代理端口不能为空")
	}
	return ProxyURL{u: u}, nil
}

// ValidateOptionalProxyURL validates raw when non-empty and returns a zero
// ProxyURL when raw is blank.
func ValidateOptionalProxyURL(raw string) (ProxyURL, error) {
	if strings.TrimSpace(raw) == "" {
		return ProxyURL{}, nil
	}
	return ValidateProxyURL(raw)
}

// IsExplicitLoopbackURL reports whether rawURL's host is explicitly localhost
// or a loopback IP literal (127.0.0.0/8 or ::1).
func IsExplicitLoopbackURL(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return false
	}
	host := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(u.Hostname())), ".")
	if host == "" {
		return false
	}
	if host == "localhost" {
		return true
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}
	return ip.Unmap().IsLoopback()
}

// IsNeverTargetAddr reports whether addr can never be a legitimate target
// (cloud metadata, link-local, multicast, unspecified, NAT64, or loopback).
// RFC1918 private addresses are intentionally allowed for internal engagements.
func IsNeverTargetAddr(addr netip.Addr) bool {
	if !addr.IsValid() {
		return true
	}
	return CheckDialAddress("target", netip.AddrPortFrom(addr.Unmap(), 80).String(), false) != nil
}

// IsNeverTargetIP reports whether ip can never be a legitimate target.
func IsNeverTargetIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return true
	}
	return IsNeverTargetAddr(addr)
}

// CheckDialAddress enforces SSRF dial restrictions against a resolved socket
// peer address before connect(2) executes. Cloud metadata, link-local,
// multicast, unspecified, and NAT64 addresses are always blocked; loopback is
// blocked unless allowLoopback is true (e.g. explicit localhost/127.0.0.1 URLs).
func CheckDialAddress(prefix, address string, allowLoopback bool) error {
	ap, err := netip.ParseAddrPort(address)
	if err != nil {
		return fmt.Errorf("%s: blocked dial to unparseable address %q", prefix, address)
	}
	addr := ap.Addr().Unmap()
	if !addr.IsValid() {
		return fmt.Errorf("%s: blocked dial to invalid address %q", prefix, address)
	}
	bare := addr.WithZone("")
	for _, m := range metadataIPs {
		if bare == m {
			return fmt.Errorf("%s: blocked dial to cloud metadata address %s", prefix, addr)
		}
	}
	if addr.IsUnspecified() {
		return fmt.Errorf("%s: blocked dial to unspecified address %s", prefix, addr)
	}
	if addr.IsMulticast() {
		return fmt.Errorf("%s: blocked dial to multicast address %s", prefix, addr)
	}
	if addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() {
		return fmt.Errorf("%s: blocked dial to link-local address %s", prefix, addr)
	}
	for _, p := range nat64Prefixes {
		if p.Contains(bare) {
			return fmt.Errorf("%s: blocked dial to NAT64 address %s", prefix, addr)
		}
	}
	if addr.IsLoopback() && !allowLoopback {
		return fmt.Errorf("%s: blocked dial to loopback address %s from non-loopback host", prefix, addr)
	}
	return nil
}

// ValidateSafeEndpointURL checks that rawURL is an http(s) URL whose host is
// not an unsafe metadata, link-local, multicast, unspecified, or NAT64 literal.
func ValidateSafeEndpointURL(prefix, rawURL string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || strings.TrimSpace(u.Hostname()) == "" {
		return nil, fmt.Errorf("%s: invalid http(s) endpoint URL", prefix)
	}
	host := strings.TrimSuffix(strings.TrimSpace(u.Hostname()), ".")
	if ip, err := netip.ParseAddr(host); err == nil {
		if err := CheckDialAddress(prefix, net.JoinHostPort(ip.String(), "80"), true); err != nil {
			return nil, err
		}
	}
	return u, nil
}

// TargetPolicy configures dial-time SSRF protection, proxy selection, and TLS
// behavior for outbound HTTP transports created by NewSafeTransportWithPolicy.
type TargetPolicy struct {
	Prefix              string
	AllowLoopback       bool
	AllowLoopbackFunc   func() bool
	Proxy               ProxyURL
	ProxyFunc           func(*http.Request) (*url.URL, error)
	AllowEnvProxy       bool
	InsecureSkipVerify  bool
	TLSClientConfig     *tls.Config
	DialTimeout         time.Duration
	TLSHandshakeTimeout time.Duration
	DisableKeepAlives   bool
	ForceAttemptHTTP2   bool
	MapDialError        func(address string, err error) error
}

// NewSafeTransportWithPolicy builds a cloned http.Transport with unconditional
// dial-time SSRF control via CheckDialAddress, explicit proxy handling (never
// reading *_PROXY env vars unless AllowEnvProxy is explicitly set), and
// optional TLS settings.
func NewSafeTransportWithPolicy(policy TargetPolicy) *http.Transport {
	prefix := strings.TrimSpace(policy.Prefix)
	if prefix == "" {
		prefix = "http"
	}
	dialTimeout := policy.DialTimeout
	if dialTimeout <= 0 {
		dialTimeout = 15 * time.Second
	}
	dialer := &net.Dialer{
		Timeout:   dialTimeout,
		KeepAlive: 30 * time.Second,
		Control: func(_, address string, _ syscall.RawConn) error {
			allowLoopback := policy.AllowLoopback
			if !allowLoopback && policy.AllowLoopbackFunc != nil {
				allowLoopback = policy.AllowLoopbackFunc()
			}
			err := CheckDialAddress(prefix, address, allowLoopback)
			if err != nil && policy.MapDialError != nil {
				return policy.MapDialError(address, err)
			}
			return err
		},
	}
	var tr *http.Transport
	if base, ok := http.DefaultTransport.(*http.Transport); ok && base != nil {
		tr = base.Clone()
	} else {
		tr = &http.Transport{}
	}
	tr.Proxy = nil
	switch {
	case policy.ProxyFunc != nil:
		tr.Proxy = policy.ProxyFunc
	case !policy.Proxy.IsZero():
		tr.Proxy = http.ProxyURL(policy.Proxy.URL())
	case policy.AllowEnvProxy:
		tr.Proxy = http.ProxyFromEnvironment
	}
	tr.DialContext = dialer.DialContext
	if policy.DisableKeepAlives {
		tr.DisableKeepAlives = true
	}
	if policy.ForceAttemptHTTP2 {
		tr.ForceAttemptHTTP2 = true
	}
	if policy.TLSHandshakeTimeout > 0 {
		tr.TLSHandshakeTimeout = policy.TLSHandshakeTimeout
	}
	if policy.TLSClientConfig != nil {
		tr.TLSClientConfig = policy.TLSClientConfig.Clone()
	}
	if policy.InsecureSkipVerify {
		if tr.TLSClientConfig == nil {
			tr.TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
		} else {
			cfg := tr.TLSClientConfig.Clone()
			cfg.InsecureSkipVerify = true
			tr.TLSClientConfig = cfg
		}
	}
	return tr
}

// NewSafeTransport builds a cloned http.Transport with dial-time SSRF control,
// optional explicit proxy (ignoring *_PROXY environment variables), and optional
// InsecureSkipVerify.
func NewSafeTransport(prefix string, allowLoopback bool, proxyURL *url.URL, insecure bool) *http.Transport {
	return NewSafeTransportWithPolicy(TargetPolicy{
		Prefix:             prefix,
		AllowLoopback:      allowLoopback,
		Proxy:              ProxyURL{u: proxyURL},
		InsecureSkipVerify: insecure,
	})
}

// NewClientWithTransport constructs an *http.Client bound to an already-built
// safe transport, timeout, and redirect policy.
func NewClientWithTransport(tr *http.Transport, timeout time.Duration, checkRedirect func(*http.Request, []*http.Request) error) *http.Client {
	return &http.Client{
		Transport:     tr,
		Timeout:       timeout,
		CheckRedirect: checkRedirect,
	}
}

// NewSafeClient builds an *http.Client using NewSafeTransportWithPolicy so
// outbound callers never construct an unguarded http.Client or http.Transport.
func NewSafeClient(policy TargetPolicy, timeout time.Duration, checkRedirect func(*http.Request, []*http.Request) error) *http.Client {
	return NewClientWithTransport(NewSafeTransportWithPolicy(policy), timeout, checkRedirect)
}
