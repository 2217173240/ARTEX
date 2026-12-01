package enrich

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestResolveDNSResolvers(t *testing.T) {
	resolvConf := filepath.Join(t.TempDir(), "resolv.conf")
	if err := os.WriteFile(resolvConf, []byte(`
# local resolvers
search internal.corp
nameserver 10.10.0.53
nameserver fd00::53
nameserver not-an-ip
nameserver 10.10.0.53
`), 0o644); err != nil {
		t.Fatal(err)
	}

	t.Run("explicit off disables DNS", func(t *testing.T) {
		for _, val := range []string{"off", "OFF", "none", "disabled"} {
			got, off := resolveDNSResolvers(val, resolvConf)
			if !off || len(got) != 0 {
				t.Fatalf("val=%q got (%v, %v), want (nil, true)", val, got, off)
			}
		}
	})

	t.Run("unset or auto reads resolv.conf", func(t *testing.T) {
		for _, val := range []string{"", "auto", "  "} {
			got, off := resolveDNSResolvers(val, resolvConf)
			want := []string{"10.10.0.53:53", "[fd00::53]:53"}
			if off || !reflect.DeepEqual(got, want) {
				t.Fatalf("val=%q got (%v, %v), want (%v, false)", val, got, off, want)
			}
		}
	})

	t.Run("missing resolv.conf fails closed without public DNS fallback", func(t *testing.T) {
		got, off := resolveDNSResolvers("", filepath.Join(t.TempDir(), "missing.conf"))
		if off || len(got) != 0 {
			t.Fatalf("got (%v, %v), want empty slice without hardcoded fallback", got, off)
		}
	})

	t.Run("explicit list normalizes bare IPs and host:port entries", func(t *testing.T) {
		got, off := resolveDNSResolvers("127.0.0.1, [::1]:5353, 10.0.0.2:53, invalid-entry", resolvConf)
		want := []string{"127.0.0.1:53", "[::1]:5353", "10.0.0.2:53"}
		if off || !reflect.DeepEqual(got, want) {
			t.Fatalf("got (%v, %v), want (%v, false)", got, off, want)
		}
	})
}
