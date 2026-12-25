package llmpool

import (
	"sync"
	"testing"
	"time"
)

// A configured soft-trip threshold replaces the default: two transient failures
// are enough, and the fixed cooldown replaces the 1/5/30min ladder.
func TestSetPolicyOverridesThresholdAndCooldown(t *testing.T) {
	reg := NewRegistry(nil, nil)
	reg.SetPolicy(2, 90*time.Second)
	if reg.Trip(1, "429", false) {
		t.Fatal("tripped on the first transient failure, want the second")
	}
	if !reg.Trip(1, "429", false) {
		t.Fatal("should trip on transient failure #2")
	}
	st := reg.Get(1)
	if d := time.Until(st.OpenUntil); d < 80*time.Second || d > 90*time.Second {
		t.Fatalf("cooldown=%v, want ~90s", d)
	}
	// Every later trip keeps the same fixed window instead of climbing the ladder.
	reg.Trip(1, "429", true)
	st = reg.Get(1)
	if d := time.Until(st.OpenUntil); d < 80*time.Second || d > 90*time.Second {
		t.Fatalf("second cooldown=%v, want ~90s (fixed)", d)
	}
}

// A negative threshold turns off soft tripping entirely: transient failures never
// open the breaker, deterministic ones still do immediately.
func TestSetPolicyDisablesSoftTrip(t *testing.T) {
	reg := NewRegistry(nil, nil)
	reg.SetPolicy(-1, 0)
	for i := range 10 {
		if reg.Trip(1, "429", false) {
			t.Fatalf("transient failure #%d tripped the breaker, want never", i+1)
		}
	}
	if reg.IsOpen(1) {
		t.Fatal("breaker should stay closed for transient failures")
	}
	if !reg.Trip(1, "no credit", true) {
		t.Fatal("a hard failure must still trip immediately")
	}
	if d := time.Until(reg.Get(1).OpenUntil); d < 50*time.Second || d > 60*time.Second {
		t.Fatalf("cooldown=%v, want the default first rung (~1min)", d)
	}
}

// The zero policy is the historical behaviour: 3 transient failures, ladder cooldown.
func TestZeroPolicyKeepsDefaults(t *testing.T) {
	reg := NewRegistry(nil, nil)
	reg.SetPolicy(0, 0)
	for i := 1; i < softTripAfter; i++ {
		if reg.Trip(1, "429", false) {
			t.Fatalf("tripped after %d transient failures, want %d", i, softTripAfter)
		}
	}
	if !reg.Trip(1, "429", false) {
		t.Fatalf("should trip on failure #%d", softTripAfter)
	}
	if d := time.Until(reg.Get(1).OpenUntil); d < 50*time.Second || d > 60*time.Second {
		t.Fatalf("cooldown=%v, want the first ladder rung (~1min)", d)
	}
}

func TestRegistryPersistSerializedWithLatestState(t *testing.T) {
	firstEntered := make(chan struct{})
	releaseFirst := make(chan struct{})
	var (
		mu       sync.Mutex
		dbState  State
		dbExists bool
		calls    int
	)
	reg := NewRegistry(
		func(_ int64, st State) {
			mu.Lock()
			calls++
			n := calls
			mu.Unlock()
			if n == 1 {
				close(firstEntered)
				<-releaseFirst
			}
			mu.Lock()
			dbState = st
			dbExists = true
			mu.Unlock()
		},
		func(_ int64) {
			mu.Lock()
			dbState = State{}
			dbExists = false
			mu.Unlock()
		},
	)

	done1 := make(chan struct{})
	go func() {
		reg.Trip(1, "first", true)
		close(done1)
	}()
	<-firstEntered

	done2 := make(chan struct{})
	go func() {
		reg.Trip(1, "second", true)
		close(done2)
	}()
	// Wait until Trip #2 has updated in-memory state while persist #1 is still blocked.
	deadline := time.Now().Add(2 * time.Second)
	for reg.Get(1).Trips < 2 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if reg.Get(1).Trips != 2 {
		t.Fatalf("expected second Trip to advance memory state while first persist is blocked, got %+v", reg.Get(1))
	}
	close(releaseFirst)
	<-done1
	<-done2

	mem := reg.Get(1)
	mu.Lock()
	gotDB, exists := dbState, dbExists
	mu.Unlock()
	if !exists || gotDB.Trips != mem.Trips || !gotDB.OpenUntil.Equal(mem.OpenUntil) {
		t.Fatalf("persisted state diverged after concurrent Trip: db=(exists=%v %+v) mem=%+v", exists, gotDB, mem)
	}

	// Now block a Trip persist while Reset clears the profile; final DB row must be absent.
	resetBlocked := make(chan struct{})
	releaseReset := make(chan struct{})
	var (
		rmu       sync.Mutex
		rdbExists = true
		rcalls    int
	)
	reg2 := NewRegistry(
		func(_ int64, _ State) {
			rmu.Lock()
			rcalls++
			n := rcalls
			rmu.Unlock()
			if n == 1 {
				close(resetBlocked)
				<-releaseReset
			}
			rmu.Lock()
			rdbExists = true
			rmu.Unlock()
		},
		func(_ int64) {
			rmu.Lock()
			rdbExists = false
			rmu.Unlock()
		},
	)
	tDone := make(chan struct{})
	go func() {
		reg2.Trip(2, "hard", true)
		close(tDone)
	}()
	<-resetBlocked
	rDone := make(chan struct{})
	go func() {
		reg2.Reset(2)
		close(rDone)
	}()
	deadline = time.Now().Add(2 * time.Second)
	for reg2.Get(2).Trips != 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	close(releaseReset)
	<-tDone
	<-rDone

	rmu.Lock()
	finalExists := rdbExists
	rmu.Unlock()
	if finalExists {
		t.Fatal("stale Trip persist resurrected a profile cleared by Reset")
	}
}

func TestCoolForGuardsNonPositiveTrips(t *testing.T) {
	reg := NewRegistry(nil, nil)
	if got := reg.coolFor(0); got != backoff[0] {
		t.Fatalf("coolFor(0) = %v, want %v", got, backoff[0])
	}
	if got := reg.coolFor(-3); got != backoff[0] {
		t.Fatalf("coolFor(-3) = %v, want %v", got, backoff[0])
	}
}
