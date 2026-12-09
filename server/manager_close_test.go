package server

import (
	"testing"
	"testing/synctest"

	"github.com/Autumn-27/artex/enrich"
)

func TestManagerCloseDrainsEnrichWithoutDeadlock(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		started := make(chan struct{})
		release := make(chan struct{})
		m := &Manager{globalProxy: "invalid-proxy"}
		m.enrich = enrich.New(nil, func() string {
			close(started)
			<-release
			return m.ProxyAddr()
		}, 1)
		m.enrich.ProbeSite(1, "http://example.invalid/probe")
		<-started
		closed := make(chan error, 1)
		go func() { closed <- m.Close() }()
		synctest.Wait()
		select {
		case err := <-closed:
			t.Fatalf("Close returned before probe drained: %v", err)
		default:
		}
		if got := m.ProxyAddr(); got != m.globalProxy {
			t.Fatalf("ProxyAddr = %q", got)
		}
		close(release)
		if err := <-closed; err != nil {
			t.Fatal(err)
		}
	})
}
