package mcphttp

import (
	"crypto/tls"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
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

func allowLocalMCP() bool {
	return strings.TrimSpace(os.Getenv("ARTEX_MCP_ALLOW_LOCAL")) == "1"
}

// isExplicitLoopbackURL reports whether the configured MCP server URL host is
// explicitly localhost or a loopback IP literal (127.0.0.0/8 or ::1).
func isExplicitLoopbackURL(rawURL string) bool {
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

// checkDialAddress enforces SSRF dial restrictions against the resolved socket
// peer address before connect(2) executes. ARTEX_MCP_ALLOW_LOCAL=1 permits
// loopback targets on non-loopback hostnames (e.g. local bridge aliases) while
// still blocking cloud metadata, link-local, multicast, unspecified, and NAT64.
func checkDialAddress(address string, allowLoopback bool) error {
	ap, err := netip.ParseAddrPort(address)
	if err != nil {
		return fmt.Errorf("mcp: blocked dial to unparseable address %q", address)
	}
	addr := ap.Addr().Unmap()
	if !addr.IsValid() {
		return fmt.Errorf("mcp: blocked dial to invalid address %q", address)
	}
	bare := addr.WithZone("")
	for _, m := range metadataIPs {
		if bare == m {
			return fmt.Errorf("mcp: blocked dial to cloud metadata address %s", addr)
		}
	}
	if addr.IsUnspecified() {
		return fmt.Errorf("mcp: blocked dial to unspecified address %s", addr)
	}
	if addr.IsMulticast() {
		return fmt.Errorf("mcp: blocked dial to multicast address %s", addr)
	}
	if addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() {
		return fmt.Errorf("mcp: blocked dial to link-local address %s", addr)
	}
	for _, p := range nat64Prefixes {
		if p.Contains(bare) {
			return fmt.Errorf("mcp: blocked dial to NAT64 address %s", addr)
		}
	}
	if addr.IsLoopback() && !allowLoopback && !allowLocalMCP() {
		return fmt.Errorf("mcp: blocked dial to loopback address %s from non-loopback host", addr)
	}
	return nil
}

func newSSRFTransport(rawURL string, insecure bool) *http.Transport {
	allowLoopback := isExplicitLoopbackURL(rawURL)
	dialer := &net.Dialer{
		Timeout:   30 * time.Second,
		KeepAlive: 30 * time.Second,
		Control: func(_, address string, _ syscall.RawConn) error {
			return checkDialAddress(address, allowLoopback)
		},
	}
	var tr *http.Transport
	if base, ok := http.DefaultTransport.(*http.Transport); ok && base != nil {
		tr = base.Clone()
	} else {
		tr = &http.Transport{}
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
