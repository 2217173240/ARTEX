package httpsecurity

import (
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// TestSSRFDialEvalFixtures provides deterministic paired negative/positive eval
// fixtures for CheckDialAddress, ValidateSafeEndpointURL, and IsNeverTargetIP.
func TestSSRFDialEvalFixtures(t *testing.T) {
	t.Parallel()

	alwaysBlocked := []struct {
		name string
		addr string
		ip   string
		url  string
	}{
		{"aws_gcp_metadata", "169.254.169.254:80", "169.254.169.254", "http://169.254.169.254/latest/meta-data/"},
		{"alibaba_metadata", "100.100.100.200:80", "100.100.100.200", "http://100.100.100.200/latest/meta-data/"},
		{"azure_wireserver", "168.63.129.16:80", "168.63.129.16", "http://168.63.129.16/machine/"},
		{"aws_ipv6_metadata", "[fd00:ec2::254]:80", "fd00:ec2::254", "http://[fd00:ec2::254]/latest/meta-data/"},
		{"aws_ecs_ipv6_metadata", "[fd00:ec2::23]:80", "fd00:ec2::23", "http://[fd00:ec2::23]/"},
		{"aws_ecs_ipv6_metadata_zone", "[fd00:ec2::23%eth0]:80", "", "http://[fd00:ec2::23%25eth0]/"},
		{"gcp_ipv6_metadata", "[fd20:ce::254]:80", "fd20:ce::254", "http://[fd20:ce::254]/computeMetadata/v1/"},
		{"nat64_metadata_wellknown", "[64:ff9b::169.254.169.254]:80", "64:ff9b::169.254.169.254", "http://[64:ff9b::169.254.169.254]/"},
		{"nat64_loopback_wellknown", "[64:ff9b::7f00:1]:80", "64:ff9b::7f00:1", "http://[64:ff9b::7f00:1]/"},
		{"nat64_local_prefix", "[64:ff9b:1::169.254.169.254]:80", "64:ff9b:1::169.254.169.254", "http://[64:ff9b:1::169.254.169.254]/"},
		{"sixtofour_metadata", "[2002:a9fe:a9fe::]:80", "2002:a9fe:a9fe::", "http://[2002:a9fe:a9fe::]/"},
		{"sixtofour_metadata_host", "[2002:a9fe:a9fe::1]:80", "2002:a9fe:a9fe::1", "http://[2002:a9fe:a9fe::1]/"},
		{"sixtofour_azure_metadata", "[2002:a83f:8110::1]:80", "2002:a83f:8110::1", "http://[2002:a83f:8110::1]/"},
		{"sixtofour_alibaba_metadata", "[2002:6464:64c8::1]:80", "2002:6464:64c8::1", "http://[2002:6464:64c8::1]/"},
		{"sixtofour_loopback", "[2002:7f00:0001::]:80", "2002:7f00:0001::", "http://[2002:7f00:0001::]/"},
		{"sixtofour_link_local", "[2002:a9fe:0001::]:80", "2002:a9fe:0001::", "http://[2002:a9fe:0001::]/"},
		{"sixtofour_multicast", "[2002:e000:0001::]:80", "2002:e000:0001::", "http://[2002:e000:0001::]/"},
		{"sixtofour_unspecified", "[2002:0000:0000::]:80", "2002:0000:0000::", "http://[2002:0000:0000::]/"},
		{"v4mapped_metadata", "[::ffff:169.254.169.254]:80", "::ffff:169.254.169.254", "http://[::ffff:169.254.169.254]/"},
		{"v4mapped_alibaba", "[::ffff:100.100.100.200]:80", "::ffff:100.100.100.200", "http://[::ffff:100.100.100.200]/"},
		{"v4mapped_azure", "[::ffff:168.63.129.16]:80", "::ffff:168.63.129.16", "http://[::ffff:168.63.129.16]/"},
		{"link_local_v4", "169.254.1.1:80", "169.254.1.1", "http://169.254.1.1/"},
		{"link_local_v6", "[fe80::1]:80", "fe80::1", "http://[fe80::1]/"},
		{"link_local_v6_zone", "[fe80::1%eth0]:80", "", ""},
		{"multicast_v4", "224.0.0.1:80", "224.0.0.1", "http://224.0.0.1/"},
		{"multicast_v6", "[ff02::1]:80", "ff02::1", "http://[ff02::1]/"},
		{"unspecified_v4", "0.0.0.0:80", "0.0.0.0", "http://0.0.0.0/"},
		{"this_network_v4", "0.1.2.3:80", "0.1.2.3", "http://0.1.2.3/"},
		{"v4mapped_this_network", "[::ffff:0.1.2.3]:80", "::ffff:0.1.2.3", "http://[::ffff:0.1.2.3]/"},
		{"unspecified_v6", "[::]:80", "::", "http://[::]/"},
		{"unspecified_v6_zone", "[::%lo0]:80", "", "http://[::%25lo0]/"},
		{"v4compat_metadata", "[::169.254.169.254]:80", "::169.254.169.254", "http://[::169.254.169.254]/"},
		{"v4compat_loopback_form", "[::127.0.0.1]:80", "::127.0.0.1", "http://[::127.0.0.1]/"},
	}

	for _, tc := range alwaysBlocked {
		t.Run("deny_"+tc.name, func(t *testing.T) {
			if err := CheckDialAddress("eval", tc.addr, false); err == nil {
				t.Errorf("CheckDialAddress(%q, allowLoopback=false) = nil, want error", tc.addr)
			}
			if err := CheckDialAddress("eval", tc.addr, true); err == nil {
				t.Errorf("CheckDialAddress(%q, allowLoopback=true) = nil, want error (always blocked)", tc.addr)
			}
			if tc.ip != "" {
				if ip := net.ParseIP(tc.ip); ip == nil || !IsNeverTargetIP(ip) {
					t.Errorf("IsNeverTargetIP(%q) = false, want true", tc.ip)
				}
			}
			if tc.url != "" {
				if _, err := ValidateSafeEndpointURL("eval", tc.url); err == nil {
					t.Errorf("ValidateSafeEndpointURL(%q) = nil, want error", tc.url)
				}
			}
		})
	}

	// Paired loopback fixtures: blocked when allowLoopback=false, allowed when allowLoopback=true.
	loopbackCases := []struct {
		name string
		addr string
		ip   string
		url  string
	}{
		{"loopback_v4", "127.0.0.1:8080", "127.0.0.1", "http://127.0.0.1:8080/api"},
		{"loopback_v4_alt", "127.1.2.3:8080", "127.1.2.3", "http://127.1.2.3:8080/api"},
		{"loopback_v6", "[::1]:8080", "::1", "http://[::1]:8080/api"},
		{"v4mapped_loopback", "[::ffff:127.0.0.1]:8080", "::ffff:127.0.0.1", "http://[::ffff:127.0.0.1]:8080/api"},
	}
	for _, tc := range loopbackCases {
		t.Run("loopback_"+tc.name, func(t *testing.T) {
			if err := CheckDialAddress("eval", tc.addr, false); err == nil {
				t.Errorf("CheckDialAddress(%q, allowLoopback=false) = nil, want loopback block", tc.addr)
			}
			if err := CheckDialAddress("eval", tc.addr, true); err != nil {
				t.Errorf("CheckDialAddress(%q, allowLoopback=true) unexpected error: %v", tc.addr, err)
			}
			if !IsExplicitLoopbackURL(tc.url) {
				t.Errorf("IsExplicitLoopbackURL(%q) = false, want true", tc.url)
			}
			if ip := net.ParseIP(tc.ip); ip == nil || !IsNeverTargetIP(ip) {
				t.Errorf("IsNeverTargetIP(%q) = false, want true", tc.ip)
			}
		})
	}

	// Paired positive fixtures: public + authorized RFC1918 private pentest targets.
	allowedTargets := []struct {
		name string
		addr string
		ip   string
		url  string
	}{
		{"rfc1918_10", "10.0.0.5:443", "10.0.0.5", "https://10.0.0.5/"},
		{"rfc1918_172", "172.16.3.4:8080", "172.16.3.4", "http://172.16.3.4:8080/"},
		{"rfc1918_192", "192.168.1.10:80", "192.168.1.10", "http://192.168.1.10/"},
		{"public_v4", "93.184.216.34:443", "93.184.216.34", "https://93.184.216.34/"},
		{"public_v6", "[2606:4700::1111]:443", "2606:4700::1111", "https://[2606:4700::1111]/"},
		{"ula_non_metadata_fd00", "[fd00::1]:443", "fd00::1", "https://[fd00::1]/"},
		{"ula_non_metadata_ec2_neighbor", "[fd00:ec2::22]:443", "fd00:ec2::22", "https://[fd00:ec2::22]/"},
		{"ula_non_metadata_gcp_neighbor", "[fd20:ce::253]:443", "fd20:ce::253", "https://[fd20:ce::253]/"},
		{"sixtofour_public_203", "[2002:cb00:7101::1]:443", "2002:cb00:7101::1", "https://[2002:cb00:7101::1]/"},
		{"sixtofour_public_8888", "[2002:0808:0808::1]:443", "2002:0808:0808::1", "https://[2002:0808:0808::1]/"},
	}
	for _, tc := range allowedTargets {
		t.Run("allow_"+tc.name, func(t *testing.T) {
			if err := CheckDialAddress("eval", tc.addr, false); err != nil {
				t.Errorf("CheckDialAddress(%q, allowLoopback=false) unexpected error: %v", tc.addr, err)
			}
			if ip := net.ParseIP(tc.ip); ip == nil || IsNeverTargetIP(ip) {
				t.Errorf("IsNeverTargetIP(%q) = true, want false", tc.ip)
			}
			if _, err := ValidateSafeEndpointURL("eval", tc.url); err != nil {
				t.Errorf("ValidateSafeEndpointURL(%q) unexpected error: %v", tc.url, err)
			}
		})
	}
}

func TestSafeClientEnforcesLoopbackPolicyAndIgnoresEnvProxy(t *testing.T) {
	t.Setenv("HTTP_PROXY", "http://env-proxy.invalid:8080")
	t.Setenv("HTTPS_PROXY", "http://env-proxy.invalid:8080")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "ok")
	}))
	defer srv.Close()

	// Negative: AllowLoopback=false must block dialing the loopback httptest server.
	denyClient := NewSafeClient(TargetPolicy{
		Prefix:        "eval",
		AllowLoopback: false,
	}, 5*time.Second, SameOriginRedirect)
	defer denyClient.CloseIdleConnections()
	if resp, err := denyClient.Get(srv.URL); err == nil {
		resp.Body.Close()
		t.Fatal("NewSafeClient(AllowLoopback=false) unexpectedly dialed loopback server")
	}

	// Positive: AllowLoopback=true succeeds AND ignores HTTP_PROXY from env.
	allowClient := NewSafeClient(TargetPolicy{
		Prefix:        "eval",
		AllowLoopback: true,
	}, 5*time.Second, SameOriginRedirect)
	defer allowClient.CloseIdleConnections()
	resp, err := allowClient.Get(srv.URL)
	if err != nil {
		t.Fatalf("NewSafeClient(AllowLoopback=true) unexpected error: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
	if string(body) != "ok" {
		t.Fatalf("body = %q, want ok", string(body))
	}
}

func TestValidateProxyURLEvalFixtures(t *testing.T) {
	t.Parallel()
	valid := []string{
		"http://127.0.0.1:8080",
		"https://proxy.example.com:3128",
		"socks5://user:pass@10.0.0.1:1080",
		"socks5h://[::1]:1080",
		"socks5://[fe80::1%25en0]:1080",
	}
	for _, raw := range valid {
		pu, err := ValidateProxyURL(raw)
		if err != nil || pu.IsZero() {
			t.Errorf("ValidateProxyURL(%q) = (%v, %v), want valid", raw, pu, err)
		}
	}

	const secret = "top-secret-cred-xyz"
	invalid := []string{
		"",
		"127.0.0.1:8080",
		"ftp://alice:" + secret + "@proxy.example.com:21",
		"http://alice:" + secret + "@proxy.example.com:%zz",
		"http://alice:" + secret + "@proxy.example.com/path",
		"http://alice:" + secret + "@proxy.example.com?q=1",
		"http://alice:" + secret + "@proxy.example.com#frag",
		"http://proxy.example.com:0",
		"http://proxy.example.com:65536",
		"http://[invalid]:80",
	}
	for _, raw := range invalid {
		pu, err := ValidateProxyURL(raw)
		if err == nil || !pu.IsZero() {
			t.Errorf("ValidateProxyURL(%q) = (%v, %v), want error", raw, pu, err)
			continue
		}
		if strings.Contains(err.Error(), secret) {
			t.Errorf("ValidateProxyURL(%q) error leaked secret: %v", raw, err)
		}
	}
}

func TestProxyDisplayOmitsUserinfo(t *testing.T) {
	p, err := ValidateProxyURL("https://fixture-user:fixture-password@proxy.example:3128")
	if err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprint(p); got != "https://proxy.example:3128" {
		t.Error("formatting a proxy included its userinfo")
	}
	password, ok := p.URL().User.Password()
	if !ok || password != "fixture-password" || p.URL().User.Username() != "fixture-user" {
		t.Error("transport URL lost configured credentials")
	}
}

func TestSafeClientUsesOnlyConfiguredTLSRoots(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	original := http.DefaultTransport
	http.DefaultTransport = srv.Client().Transport
	t.Cleanup(func() { http.DefaultTransport = original })

	client := NewSafeClient(TargetPolicy{AllowLoopback: true}, 3*time.Second, SameOriginRedirect)
	defer client.CloseIdleConnections()
	resp, err := client.Get(srv.URL)
	if err == nil {
		resp.Body.Close()
		t.Fatal("client inherited a private TLS root from the process default transport")
	}
	var unknownAuthority x509.UnknownAuthorityError
	if !errors.As(err, &unknownAuthority) {
		t.Fatalf("expected certificate verification error, got %v", err)
	}
	trusted := NewSafeClient(TargetPolicy{
		AllowLoopback:   true,
		TLSClientConfig: srv.Client().Transport.(*http.Transport).TLSClientConfig,
	}, 3*time.Second, SameOriginRedirect)
	defer trusted.CloseIdleConnections()
	resp, err = trusted.Get(srv.URL)
	if err != nil {
		t.Fatalf("client rejected an explicitly configured TLS root: %v", err)
	}
	resp.Body.Close()
}

func TestProxySelectionRejectsRestrictedDestination(t *testing.T) {
	proxy, err := ValidateProxyURL("http://proxy.example:3128")
	if err != nil {
		t.Fatal(err)
	}
	tr := NewSafeTransportWithPolicy(TargetPolicy{Proxy: proxy})
	defer tr.CloseIdleConnections()
	for _, tc := range []struct {
		target string
		allow  bool
	}{
		{"http://169.254.169.254/", false},
		{"https://[64:ff9b::1]/", false},
		{"http://0.1.2.3/", false},
		{"http://[::169.254.169.254]/", false},
		{"http://127.0.0.1:8080/", false},
		{"http://[::1]:8080/", false},
		{"http://localhost:8080/", false},
		{"https://example.org/", true},
	} {
		req, err := http.NewRequest(http.MethodGet, tc.target, nil)
		if err != nil {
			t.Fatal(err)
		}
		selected, err := tr.Proxy(req)
		if tc.allow && (err != nil || selected == nil || selected.Host != "proxy.example:3128") {
			t.Errorf("allowed destination lost its configured proxy: %v", err)
		} else if !tc.allow && (err == nil || selected != nil) {
			t.Errorf("proxy accepted restricted destination %s", tc.target)
		}
	}

	allowLoop := true
	dynTr := NewSafeTransportWithPolicy(TargetPolicy{
		Proxy:             proxy,
		AllowLoopbackFunc: func() bool { return allowLoop },
	})
	defer dynTr.CloseIdleConnections()
	loopReq, err := http.NewRequest(http.MethodGet, "http://127.0.0.1:8080/", nil)
	if err != nil {
		t.Fatal(err)
	}
	if sel, err := dynTr.Proxy(loopReq); err != nil || sel == nil {
		t.Fatalf("proxy rejected loopback when AllowLoopbackFunc returned true: sel=%v err=%v", sel, err)
	}
	allowLoop = false
	if sel, err := dynTr.Proxy(loopReq); err == nil || sel != nil {
		t.Fatalf("proxy accepted loopback when AllowLoopbackFunc returned false: sel=%v err=%v", sel, err)
	}
}
