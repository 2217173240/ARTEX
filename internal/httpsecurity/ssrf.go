package httpsecurity

import (
	"crypto/tls"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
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

// NewSafeTransport builds a cloned http.Transport with dial-time SSRF control,
// optional explicit proxy (ignoring *_PROXY environment variables), and optional
// InsecureSkipVerify.
func NewSafeTransport(prefix string, allowLoopback bool, proxyURL *url.URL, insecure bool) *http.Transport {
	dialer := &net.Dialer{
		Timeout:   15 * time.Second,
		KeepAlive: 30 * time.Second,
		Control: func(_, address string, _ syscall.RawConn) error {
			return CheckDialAddress(prefix, address, allowLoopback)
		},
	}
	var tr *http.Transport
	if base, ok := http.DefaultTransport.(*http.Transport); ok && base != nil {
		tr = base.Clone()
	} else {
		tr = &http.Transport{}
	}
	tr.Proxy = nil
	if proxyURL != nil {
		tr.Proxy = http.ProxyURL(proxyURL)
	}
	tr.DialContext = dialer.DialContext
	if insecure {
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
