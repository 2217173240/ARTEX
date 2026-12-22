package cert

import (
	"crypto/x509"
	"fmt"
	"sync"
	"testing"
)

func TestDummyCertSerialsAreUniqueAndRandom(t *testing.T) {
	ca, err := NewSelfSignCAMemory()
	if err != nil {
		t.Fatal(err)
	}
	selfCA := ca.(*SelfSignCA)
	const count = 32
	serials := make([]string, count)
	var wg sync.WaitGroup
	errs := make(chan error, count)
	for i := range count {
		wg.Go(func() {
			c, err := selfCA.DummyCert(fmt.Sprintf("h-%d.example", i))
			if err != nil {
				errs <- err
				return
			}
			parsed, err := x509.ParseCertificate(c.Certificate[0])
			if err != nil {
				errs <- err
				return
			}
			if parsed.SerialNumber.Sign() <= 0 || parsed.SerialNumber.BitLen() <= 64 {
				errs <- fmt.Errorf("serial not >64-bit random positive integer: %s (bits=%d)", parsed.SerialNumber, parsed.SerialNumber.BitLen())
				return
			}
			serials[i] = parsed.SerialNumber.String()
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	seen := make(map[string]struct{}, count)
	for _, s := range serials {
		if _, dup := seen[s]; dup {
			t.Fatalf("duplicate certificate serial %s", s)
		}
		seen[s] = struct{}{}
	}
}
