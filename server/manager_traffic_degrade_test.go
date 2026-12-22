package server

import (
	"net"
	"testing"

	"github.com/Autumn-27/artex/internal/testpg"
)

func TestNewManagerDegradesCleanlyWhenTrafficProxyPortOccupied(t *testing.T) {
	t.Setenv(testpg.EnvDSN, testpg.CreateTempDB(t, "traffic_degrade"))

	occupied, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen occupied port: %v", err)
	}
	defer occupied.Close()

	mgr, err := NewManager(t.TempDir(), occupied.Addr().String())
	if err != nil {
		t.Fatalf("NewManager should succeed when optional traffic proxy port is occupied: %v", err)
	}
	defer mgr.Close()

	if mgr.Traffic() != nil {
		t.Fatalf("mgr.Traffic() = %v, want nil when proxy listener failed to bind", mgr.Traffic())
	}
	if err := mgr.SetTrafficEnabled(true); err != nil {
		t.Fatalf("SetTrafficEnabled: %v", err)
	}
	if got := mgr.ProxyAddr(); got != "" {
		t.Fatalf("mgr.ProxyAddr() = %q, want empty fallback when traffic proxy is unavailable", got)
	}
	if got := mgr.ProxyCACert(); got != "" {
		t.Fatalf("mgr.ProxyCACert() = %q, want empty when traffic proxy is unavailable", got)
	}
	if tools := mgr.HostTools(); len(tools) != 0 {
		t.Fatalf("mgr.HostTools() = %d tools, want 0 when traffic proxy is unavailable", len(tools))
	}
}
