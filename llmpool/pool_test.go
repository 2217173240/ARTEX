package llmpool

import (
	"context"
	"errors"
	"fmt"
	"io"
	"iter"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/norma/llm"
)

// fakeProv is a scripted provider: script[i] is what the i-th call yields —
// some events, then optionally an error.
type fakeProv struct {
	name   string
	calls  int
	events [][]llm.StreamEvent // events emitted before the error, per call
	errs   []error             // error to end each call with (nil = clean finish)
}

type fakeProviderError struct {
	provider int
	cause    error
}

func (e *fakeProviderError) Error() string {
	return fmt.Sprintf("provider %d: %v", e.provider, e.cause)
}
func (e *fakeProviderError) Unwrap() error { return e.cause }

// at returns script entry n, repeating the last one once the script runs out, so
// a provider defined as "always succeeds" / "always 402" keeps behaving that way
// across repeated calls.
func at[T any](s []T, n int) (T, bool) {
	var zero T
	if len(s) == 0 {
		return zero, false
	}
	if n >= len(s) {
		n = len(s) - 1
	}
	return s[n], true
}

func (f *fakeProv) Stream(ctx context.Context, req llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	n := f.calls
	f.calls++
	return func(yield func(llm.StreamEvent, error) bool) {
		if evs, ok := at(f.events, n); ok {
			for _, e := range evs {
				if !yield(e, nil) {
					return
				}
			}
		}
		err, _ := at(f.errs, n)
		if err != nil {
			yield(llm.StreamEvent{}, err)
			return
		}
		yield(llm.StreamEvent{Type: llm.SEMessageStop}, nil)
	}
}

func (f *fakeProv) Complete(ctx context.Context, req llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	acc := llm.NewAccumulator()
	for ev, err := range f.Stream(ctx, req) {
		if err != nil {
			return llm.Message{}, "", llm.Usage{}, err
		}
		acc.Add(ev)
	}
	return acc.Message(), acc.StopReason, acc.Usage, nil
}

// ok builds a provider that always succeeds with one text delta.
func okProv(name, text string) *fakeProv {
	return &fakeProv{name: name, events: [][]llm.StreamEvent{{{Type: llm.SETextDelta, Text: text}}}}
}

// failProv builds a provider that fails immediately (before any event) with status.
func failProv(name string, status int) *fakeProv {
	return &fakeProv{name: name, errs: []error{fmt.Errorf("anthropic: status %d: nope", status)}}
}

func member(id int64, name string, rank int, p llm.Provider) *Member {
	return &Member{ID: id, Name: name, Model: "m" + name, Rank: rank, Prov: p}
}

// drain consumes a stream, returning the concatenated text and terminal error.
func drain(seq iter.Seq2[llm.StreamEvent, error]) (string, error) {
	var sb strings.Builder
	for ev, err := range seq {
		if err != nil {
			return sb.String(), err
		}
		if ev.Type == llm.SETextDelta {
			sb.WriteString(ev.Text)
		}
	}
	return sb.String(), nil
}

func TestFailoverOnNoCredit(t *testing.T) {
	a, b := failProv("a", 402), okProv("b", "hello")
	p := New([]*Member{member(1, "a", 10, a), member(2, "b", 5, b)}, NewRegistry(nil, nil))

	got, err := drain(p.Stream(context.Background(), llm.CompletionRequest{}))
	if err != nil {
		t.Fatalf("expected failover to succeed, got %v", err)
	}
	if got != "hello" {
		t.Fatalf("text = %q, want %q", got, "hello")
	}
	if a.calls != 1 || b.calls != 1 {
		t.Fatalf("calls: a=%d b=%d, want 1/1", a.calls, b.calls)
	}
}

// A header or usage update has not delivered model output. Discard metadata
// from the failed attempt so the caller accumulates only the backup's usage.
func TestFailoverAfterMetadata(t *testing.T) {
	for _, streamErr := range []error{io.ErrUnexpectedEOF, errors.New("anthropic: overloaded")} {
		t.Run(streamErr.Error(), func(t *testing.T) {
			a := &fakeProv{
				name: "a",
				events: [][]llm.StreamEvent{{
					{Type: llm.SEMessageStart, Usage: llm.Usage{InputTokens: 100}},
					{Type: llm.SETextDelta},
					{Type: llm.SEThinkingDelta},
					{Type: llm.SEToolInputJSON},
					{Type: llm.SEThinkingSignature, Text: "discarded-signature"},
					{Type: llm.SEMessageDelta, Usage: llm.Usage{OutputTokens: 10}},
				}},
				errs: []error{streamErr},
			}
			backupEvents := []llm.StreamEvent{
				{Type: llm.SEMessageStart, Usage: llm.Usage{InputTokens: 20}},
				{Type: llm.SETextDelta, Text: "backup"},
				{Type: llm.SEMessageDelta, StopReason: "end_turn", Usage: llm.Usage{OutputTokens: 2}},
			}
			b := &fakeProv{name: "b", events: [][]llm.StreamEvent{backupEvents}}
			reg := NewRegistry(nil, nil)
			p := New([]*Member{member(1, "a", 10, a), member(2, "b", 5, b)}, reg)

			var got []llm.StreamEvent
			acc := llm.NewAccumulator()
			for ev, err := range p.Stream(context.Background(), llm.CompletionRequest{}) {
				if err != nil {
					t.Fatalf("expected failover to succeed, got %v", err)
				}
				got = append(got, ev)
				acc.Add(ev)
			}
			want := append(append([]llm.StreamEvent(nil), backupEvents...), llm.StreamEvent{Type: llm.SEMessageStop})
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("events = %#v, want only backup events %#v", got, want)
			}
			if acc.Usage.InputTokens != 20 || acc.Usage.OutputTokens != 2 {
				t.Fatalf("usage = %#v, want backup usage 20 input / 2 output", acc.Usage)
			}
			if a.calls != 1 || b.calls != 1 {
				t.Fatalf("calls: a=%d b=%d, want 1/1", a.calls, b.calls)
			}
			if got := reg.Get(1).Fails; got != 1 {
				t.Fatalf("failed profile count = %d, want 1", got)
			}
		})
	}
}

func TestMetadataOnlyCompletion(t *testing.T) {
	events := []llm.StreamEvent{
		{Type: llm.SEMessageStart, Usage: llm.Usage{InputTokens: 4}},
		{Type: llm.SETextDelta},
		{Type: llm.SEThinkingDelta},
		{Type: llm.SEToolInputJSON},
		{Type: llm.SEThinkingSignature, Text: "signature"},
		{Type: llm.SEMessageDelta, StopReason: "end_turn", Usage: llm.Usage{OutputTokens: 1}},
	}
	a := &fakeProv{name: "a", events: [][]llm.StreamEvent{events}}
	b := okProv("b", "backup")
	p := New([]*Member{member(1, "a", 10, a), member(2, "b", 5, b)}, NewRegistry(nil, nil))

	var got []llm.StreamEvent
	for ev, err := range p.Stream(context.Background(), llm.CompletionRequest{}) {
		if err != nil {
			t.Fatalf("metadata-only completion returned error: %v", err)
		}
		got = append(got, ev)
	}
	want := append(append([]llm.StreamEvent(nil), events...), llm.StreamEvent{Type: llm.SEMessageStop})
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("events = %#v, want completed stream %#v", got, want)
	}
	if b.calls != 0 {
		t.Fatalf("backup calls = %d, want 0 for a clean empty completion", b.calls)
	}
}

func TestMetadataFailureExhausted(t *testing.T) {
	for _, count := range []int{1, 2} {
		t.Run(fmt.Sprintf("%d-members", count), func(t *testing.T) {
			reg := NewRegistry(nil, nil)
			var members []*Member
			var provs []*fakeProv
			var lastErr *fakeProviderError
			for i := range count {
				lastErr = &fakeProviderError{provider: i, cause: io.ErrUnexpectedEOF}
				prov := &fakeProv{
					name:   fmt.Sprintf("p%d", i),
					events: [][]llm.StreamEvent{{{Type: llm.SEMessageStart, Usage: llm.Usage{InputTokens: 100}}}},
					errs:   []error{lastErr},
				}
				provs = append(provs, prov)
				members = append(members, member(int64(i+1), prov.name, count-i, prov))
			}
			p := New(members, reg)
			var streamErr error
			for ev, err := range p.Stream(context.Background(), llm.CompletionRequest{}) {
				if err == nil {
					t.Fatalf("failed attempt leaked event: %#v", ev)
				}
				streamErr = err
			}
			if !errors.Is(streamErr, ErrExhausted) || !strings.Contains(streamErr.Error(), lastErr.Error()) {
				t.Fatalf("error = %v, want ErrExhausted with last failure %v", streamErr, lastErr)
			}
			if !errors.Is(streamErr, io.ErrUnexpectedEOF) {
				t.Errorf("error = %v, want original unexpected EOF in the error chain", streamErr)
			}
			var providerErr *fakeProviderError
			if !errors.As(streamErr, &providerErr) || providerErr != lastErr {
				t.Errorf("typed cause = %v, want original provider error %v", providerErr, lastErr)
			}
			for i, prov := range provs {
				if prov.calls != 1 || reg.Get(int64(i+1)).Fails != 1 {
					t.Fatalf("provider %d: calls=%d fails=%d, want 1/1", i, prov.calls, reg.Get(int64(i+1)).Fails)
				}
			}
		})
	}
}

func TestCompleteExhaustedPreservesCause(t *testing.T) {
	for _, count := range []int{1, 2} {
		t.Run(fmt.Sprintf("%d-members", count), func(t *testing.T) {
			var members []*Member
			var lastErr *fakeProviderError
			for i := range count {
				lastErr = &fakeProviderError{provider: i, cause: io.ErrUnexpectedEOF}
				prov := &fakeProv{name: fmt.Sprintf("p%d", i), errs: []error{lastErr}}
				members = append(members, member(int64(i+1), prov.name, count-i, prov))
			}
			p := New(members, NewRegistry(nil, nil))
			_, _, _, err := p.Complete(context.Background(), llm.CompletionRequest{})
			if !errors.Is(err, ErrExhausted) || !errors.Is(err, io.ErrUnexpectedEOF) {
				t.Errorf("error = %v, want ErrExhausted and original unexpected EOF in the error chain", err)
			}
			var providerErr *fakeProviderError
			if !errors.As(err, &providerErr) || providerErr != lastErr {
				t.Errorf("typed cause = %v, want original provider error %v", providerErr, lastErr)
			}
		})
	}
}

func TestMetadataFailureNonFailover(t *testing.T) {
	for _, streamErr := range []error{context.Canceled, context.DeadlineExceeded, errors.New("anthropic: status 400: bad request")} {
		t.Run(streamErr.Error(), func(t *testing.T) {
			want := []llm.StreamEvent{{Type: llm.SEMessageStart, Usage: llm.Usage{InputTokens: 4}}}
			a := &fakeProv{name: "a", events: [][]llm.StreamEvent{want}, errs: []error{streamErr}}
			b := okProv("b", "backup")
			reg := NewRegistry(nil, nil)
			p := New([]*Member{member(1, "a", 10, a), member(2, "b", 5, b)}, reg)

			var got []llm.StreamEvent
			var gotErr error
			for ev, err := range p.Stream(context.Background(), llm.CompletionRequest{}) {
				if err != nil {
					gotErr = err
					break
				}
				got = append(got, ev)
			}
			if gotErr != streamErr || !reflect.DeepEqual(got, want) {
				t.Fatalf("events/error = %#v / %v, want original %#v / %v", got, gotErr, want, streamErr)
			}
			if b.calls != 0 || reg.Get(1).Fails != 0 {
				t.Fatalf("backup calls=%d fails=%d, want 0/0", b.calls, reg.Get(1).Fails)
			}
		})
	}
}

// A 402 is deterministic: one failure must open the breaker, so the NEXT request
// skips that profile entirely instead of paying for another round-trip.
func TestHardFailureTripsBreakerImmediately(t *testing.T) {
	a, b := failProv("a", 402), okProv("b", "x")
	reg := NewRegistry(nil, nil)
	p := New([]*Member{member(1, "a", 10, a), member(2, "b", 5, b)}, reg)

	_, _ = drain(p.Stream(context.Background(), llm.CompletionRequest{}))
	if !reg.IsOpen(1) {
		t.Fatal("402 should have tripped the breaker on the first failure")
	}
	_, _ = drain(p.Stream(context.Background(), llm.CompletionRequest{}))
	if a.calls != 1 {
		t.Fatalf("tripped profile was called again: calls=%d, want 1", a.calls)
	}
	if b.calls != 2 {
		t.Fatalf("fallback calls=%d, want 2", b.calls)
	}
}

// 429 is transient: the SDK already retried, but we shouldn't write a profile off
// until it fails repeatedly.
func TestSoftFailureNeedsRepeats(t *testing.T) {
	reg := NewRegistry(nil, nil)
	for i := 1; i < softTripAfter; i++ {
		if reg.Trip(1, "429", false) {
			t.Fatalf("tripped after %d transient failures, want %d", i, softTripAfter)
		}
	}
	if !reg.Trip(1, "429", false) {
		t.Fatalf("should trip on failure #%d", softTripAfter)
	}
	if !reg.IsOpen(1) {
		t.Fatal("breaker should be open")
	}
}

// A success must fully clear the counters, so an intermittent profile never
// accumulates its way to a trip.
func TestPassResetsCounters(t *testing.T) {
	reg := NewRegistry(nil, nil)
	reg.Trip(1, "429", false)
	reg.Trip(1, "429", false)
	reg.Pass(1)
	if got := reg.Get(1).Fails; got != 0 {
		t.Fatalf("fails=%d after Pass, want 0", got)
	}
	if reg.Trip(1, "429", false) {
		t.Fatal("tripped immediately after a success — counters were not reset")
	}
}

func TestBackoffLadderGrows(t *testing.T) {
	reg := NewRegistry(nil, nil)
	var prev time.Duration
	for i := range 4 {
		reg.Reset(1)
		st := State{Trips: i}
		reg.Restore(1, st)
		reg.Trip(1, "402", true)
		d := time.Until(reg.Get(1).OpenUntil)
		// Non-decreasing, with a second of slack: the ladder plateaus at its last
		// rung, and each Trip stamps its own time.Now().
		if i > 0 && d < prev-time.Second {
			t.Fatalf("trip #%d cools for %v, shorter than the previous %v", i+1, d, prev)
		}
		prev = d
	}
	if prev < 25*time.Minute {
		t.Fatalf("ladder tops out at %v, want ~30m", prev)
	}
}

// The safety rule: once output has reached the caller, a mid-stream failure must
// NOT be retried on another model — that would duplicate the assistant turn.
func TestNoFailoverAfterEmit(t *testing.T) {
	for _, output := range []llm.StreamEvent{
		{Type: llm.SETextDelta, Text: "partial"},
		{Type: llm.SEThinkingDelta, Text: "partial reasoning"},
		{Type: llm.SEToolUseStart, ToolID: "call-1", ToolName: "run_shell"},
		{Type: llm.SEToolInputJSON, Text: `{"command":`},
	} {
		t.Run(string(output.Type), func(t *testing.T) {
			streamErr := fmt.Errorf("anthropic: status 500: mid-stream drop")
			want := []llm.StreamEvent{
				{Type: llm.SEMessageStart, Usage: llm.Usage{InputTokens: 10}},
				output,
			}
			a := &fakeProv{name: "a", events: [][]llm.StreamEvent{want}, errs: []error{streamErr}}
			b := okProv("b", "full")
			p := New([]*Member{member(1, "a", 10, a), member(2, "b", 5, b)}, NewRegistry(nil, nil))

			var got []llm.StreamEvent
			var gotErr error
			for ev, err := range p.Stream(context.Background(), llm.CompletionRequest{}) {
				if err != nil {
					gotErr = err
					break
				}
				got = append(got, ev)
			}
			if gotErr != streamErr {
				t.Fatalf("error = %v, want original mid-stream error %v", gotErr, streamErr)
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("events = %#v, want original partial output %#v", got, want)
			}
			if b.calls != 0 {
				t.Fatalf("fell over to the backup after emitting output (calls=%d) — would duplicate the turn", b.calls)
			}
		})
	}
}

// Cancelling a task must not burn a backup key, and must not be diagnosed as an
// LLM fault.
func TestNoFailoverOnCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	a := &fakeProv{name: "a", errs: []error{context.Canceled}}
	b := okProv("b", "x")
	reg := NewRegistry(nil, nil)
	p := New([]*Member{member(1, "a", 10, a), member(2, "b", 5, b)}, reg)

	_, err := drain(p.Stream(ctx, llm.CompletionRequest{}))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if b.calls != 0 {
		t.Fatalf("failed over on cancellation (backup calls=%d)", b.calls)
	}
	if reg.Get(1).Fails != 0 {
		t.Fatal("cancellation counted as a profile failure")
	}
}

func TestShouldFailoverByStatus(t *testing.T) {
	cases := []struct {
		status int
		want   bool
	}{
		{400, false}, // bad/over-long request fails identically everywhere
		{422, true},  // "model not found" from a gateway is profile-specific; handled as transient
		{401, true}, {402, true}, {403, true}, {404, true},
		{408, true}, {429, true}, {500, true}, {503, true},
		{200, false},
	}
	for _, c := range cases {
		err := fmt.Errorf("openai: status %d: body", c.status)
		if got := shouldFailover(context.Background(), err); got != c.want {
			t.Errorf("status %d: shouldFailover=%v, want %v", c.status, got, c.want)
		}
	}
	// A transport error carries no status and must fail over.
	if !shouldFailover(context.Background(), errors.New("dial tcp: connection reset by peer")) {
		t.Error("network error should fail over")
	}
}

func TestHardVsSoftClassification(t *testing.T) {
	for _, s := range []int{401, 402, 403, 404} {
		if !isHardFailure(fmt.Errorf("status %d: x", s)) {
			t.Errorf("status %d should be a hard failure", s)
		}
	}
	for _, s := range []int{408, 429, 500, 502, 503} {
		if isHardFailure(fmt.Errorf("status %d: x", s)) {
			t.Errorf("status %d should be transient, not hard", s)
		}
	}
}

// A member whose context window can't hold the request is a guaranteed 400 —
// skip it rather than spend a round-trip proving it.
func TestSkipsMembersTooSmallForRequest(t *testing.T) {
	small, big := okProv("small", "s"), okProv("big", "b")
	ms := member(1, "small", 10, small)
	ms.WindowTokens = 1000
	mb := member(2, "big", 5, big)
	mb.WindowTokens = 1_000_000
	p := New([]*Member{ms, mb}, NewRegistry(nil, nil))

	req := llm.CompletionRequest{Messages: []llm.Message{llm.UserText(strings.Repeat("x", 100_000))}}
	got, err := drain(p.Stream(context.Background(), req))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != "b" {
		t.Fatalf("text=%q, want the large-window member to serve it", got)
	}
	if small.calls != 0 {
		t.Fatalf("sent a request to a member that can't hold it (calls=%d)", small.calls)
	}
}

// Everything tripped: probing the head beats stalling the engine outright.
func TestAllTrippedStillProbesHead(t *testing.T) {
	a, b := okProv("a", "a"), okProv("b", "b")
	reg := NewRegistry(nil, nil)
	reg.Trip(1, "402", true)
	reg.Trip(2, "402", true)
	p := New([]*Member{member(1, "a", 10, a), member(2, "b", 5, b)}, reg)

	got, err := drain(p.Stream(context.Background(), llm.CompletionRequest{}))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != "a" || a.calls != 1 {
		t.Fatalf("text=%q a.calls=%d — want the head probed as a last resort", got, a.calls)
	}
}

func TestExhaustedChainReportsClearly(t *testing.T) {
	a, b := failProv("a", 402), failProv("b", 402)
	p := New([]*Member{member(1, "a", 10, a), member(2, "b", 5, b)}, NewRegistry(nil, nil))

	_, err := drain(p.Stream(context.Background(), llm.CompletionRequest{}))
	if !errors.Is(err, ErrExhausted) {
		t.Fatalf("err = %v, want it to wrap ErrExhausted", err)
	}
}

// Equal-rank members take turns leading, so duplicate keys share the load.
func TestEqualRankRotates(t *testing.T) {
	a, b := okProv("a", "a"), okProv("b", "b")
	head := member(1, "head", RankActive, failProv("head", 402))
	p := New([]*Member{head, member(2, "a", 5, a), member(3, "b", 5, b)}, NewRegistry(nil, nil))

	first := map[string]int{}
	for range 4 {
		txt, _ := drain(p.Stream(context.Background(), llm.CompletionRequest{}))
		first[txt]++
	}
	if first["a"] == 0 || first["b"] == 0 {
		t.Fatalf("same-rank members did not rotate: %v", first)
	}
}

// The head keeps its own rank and never joins a rotation group.
func TestHeadAlwaysFirst(t *testing.T) {
	head := okProv("head", "H")
	p := New([]*Member{
		member(1, "head", RankActive, head),
		member(2, "a", 5, okProv("a", "a")),
		member(3, "b", 5, okProv("b", "b")),
	}, NewRegistry(nil, nil))
	for range 5 {
		if txt, _ := drain(p.Stream(context.Background(), llm.CompletionRequest{})); txt != "H" {
			t.Fatalf("head was not tried first, got %q", txt)
		}
	}
}

// A single-member chain must behave exactly like the bare provider.
func TestSingleMemberPassthrough(t *testing.T) {
	a := okProv("a", "solo")
	p := New([]*Member{member(1, "a", RankActive, a)}, NewRegistry(nil, nil))
	got, err := drain(p.Stream(context.Background(), llm.CompletionRequest{}))
	if err != nil || got != "solo" {
		t.Fatalf("got %q / %v, want solo / nil", got, err)
	}
}

func TestNewEmptyChainIsNil(t *testing.T) {
	if New(nil, nil) != nil {
		t.Fatal("empty chain should yield a nil pool so callers use the bare provider")
	}
}

// An expired cooling-off window must not keep a profile out of the chain.
func TestExpiredWindowIsClosed(t *testing.T) {
	reg := NewRegistry(nil, nil)
	reg.Restore(1, State{Trips: 1, OpenUntil: time.Now().Add(-time.Second)})
	if reg.IsOpen(1) {
		t.Fatal("expired window should read as closed")
	}
}

// The exported failure classifiers exist so callers outside this package
// (task_llm, which runs single profiles without a Pool) classify failures the
// same way the Pool does. Pin both the concrete expectations and the delegation
// to the internal rules, so a future edit to one side cannot silently diverge.
func TestExportedFailureClassifiers(t *testing.T) {
	t.Parallel()
	cases := []struct {
		err      error
		failover bool
		hard     bool
	}{
		{errors.New("anthropic: status 402: credit balance is too low"), true, true},
		{errors.New("openai: status 401: invalid api key"), true, true},
		{errors.New("openai: status 404: model not found"), true, true},
		{errors.New("openai: status 422: invalid_model_error"), true, false},
		{errors.New("openai: status 429: rate limit exceeded"), true, false},
		{errors.New("openai: status 500: internal server error"), true, false},
		{errors.New(`openai: status 400: {"error":{"code":"cyber_policy"}}`), true, false},
		{errors.New("openai: status 400: invalid request"), false, false},
		{errors.New("dial tcp: connection reset by peer"), true, false},
	}
	ctx := context.Background()
	for _, tc := range cases {
		if got := ShouldFailover(ctx, tc.err); got != tc.failover || got != shouldFailover(ctx, tc.err) {
			t.Errorf("ShouldFailover(%v)=%v, want %v (internal %v)", tc.err, got, tc.failover, shouldFailover(ctx, tc.err))
		}
		if got := IsHardFailure(tc.err); got != tc.hard || got != isHardFailure(tc.err) {
			t.Errorf("IsHardFailure(%v)=%v, want %v (internal %v)", tc.err, got, tc.hard, isHardFailure(tc.err))
		}
		if got := TrimErr(tc.err); got != trimErr(tc.err) {
			t.Errorf("TrimErr(%v)=%q, internal %q", tc.err, got, trimErr(tc.err))
		}
	}
	// Cancellation never fails over: a cancelled ctx and a context.Canceled error
	// each suppress it, whatever the wrapped status says.
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if ShouldFailover(cancelled, errors.New("openai: status 500: down")) {
		t.Error("cancelled ctx must not fail over")
	}
	if ShouldFailover(ctx, context.Canceled) {
		t.Error("context.Canceled must not fail over")
	}
	// TrimErr shortens provider bodies to 300 bytes + ellipsis.
	if got, want := TrimErr(errors.New(strings.Repeat("x", 500))), strings.Repeat("x", 300)+"…"; got != want {
		t.Errorf("TrimErr long error = %d bytes, want %d", len(got), len(want))
	}
}

// A non-failover error (400 / context canceled) in Complete must neither trip
// the breaker nor wipe out prior transient failures accumulated on that member.
func TestCompleteNonFailoverPreservesPriorFails(t *testing.T) {
	for _, nonFailoverErr := range []error{
		errors.New("anthropic: status 400: bad request"),
		context.Canceled,
	} {
		t.Run(nonFailoverErr.Error(), func(t *testing.T) {
			a := &fakeProv{
				name: "a",
				errs: []error{
					errors.New("anthropic: status 500: transient"),
					nonFailoverErr,
				},
			}
			b := okProv("b", "backup")
			reg := NewRegistry(nil, nil)
			p := New([]*Member{member(1, "a", 10, a), member(2, "b", 5, b)}, reg)

			// First call hits 500 and fails over to b, recording Fails=1 on member 1.
			msg, _, _, err := p.Complete(context.Background(), llm.CompletionRequest{})
			if err != nil || msg.Text() != "backup" {
				t.Fatalf("first call: msg=%q err=%v, want backup / nil", msg.Text(), err)
			}
			if got := reg.Get(1).Fails; got != 1 {
				t.Fatalf("fails after transient 500 = %d, want 1", got)
			}

			// Second call hits a non-failover error on member 1: must surface err without
			// calling backup and must preserve Fails=1 (neither reset to 0 nor incremented).
			_, _, _, err = p.Complete(context.Background(), llm.CompletionRequest{})
			if !errors.Is(err, nonFailoverErr) {
				t.Fatalf("second call err = %v, want %v", err, nonFailoverErr)
			}
			if b.calls != 1 {
				t.Fatalf("backup calls = %d, want 1 (no failover on non-failover error)", b.calls)
			}
			if got := reg.Get(1).Fails; got != 1 {
				t.Fatalf("fails after non-failover error = %d, want 1 (prior failure count must not be cleared)", got)
			}
		})
	}
}

func TestWindowFilterIncludesMaxTokens(t *testing.T) {
	// Prompt alone is ~1000 tokens (3500 chars * 2/7 = 1000).
	prompt := strings.Repeat("a", 3500)
	req := llm.CompletionRequest{
		Messages:  []llm.Message{llm.UserText(prompt)},
		MaxTokens: 2048,
	}

	// Member 1 has WindowTokens=2000: fits prompt alone (1000 <= 2000), but not prompt + MaxTokens (3048 > 2000).
	// Member 2 has WindowTokens=8000: fits both cleanly.
	small := okProv("small", "from-small")
	large := okProv("large", "from-large")
	m1 := member(1, "small", 10, small)
	m1.WindowTokens = 2000
	m2 := member(2, "large", 5, large)
	m2.WindowTokens = 8000

	p := New([]*Member{m1, m2}, NewRegistry(nil, nil))

	got, err := drain(p.Stream(context.Background(), req))
	if err != nil {
		t.Fatalf("Stream failed: %v", err)
	}
	if got != "from-large" {
		t.Fatalf("got %q, want %q (small window should be skipped when prompt+MaxTokens exceeds WindowTokens)", got, "from-large")
	}
	if small.calls != 0 || large.calls != 1 {
		t.Fatalf("calls: small=%d large=%d, want 0/1", small.calls, large.calls)
	}

	// Without MaxTokens, the small window suffices and takes the request.
	reqNoMax := llm.CompletionRequest{Messages: []llm.Message{llm.UserText(prompt)}}
	got, err = drain(p.Stream(context.Background(), reqNoMax))
	if err != nil || got != "from-small" {
		t.Fatalf("without MaxTokens: got=%q err=%v, want from-small", got, err)
	}
}

func TestShouldFailoverContentPolicy(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"openai cyber_policy", fmt.Errorf(`openai: status 400: {"error":{"code":"cyber_policy"}}`), true},
		{"openai moderation", fmt.Errorf("openai: status 400: content_policy_violation"), true},
		{"openai invalid_prompt", fmt.Errorf(`openai: status 400: {"code":"invalid_prompt"}`), true},
		{"azure content_filter", fmt.Errorf(`azure: status 400: {"code":"content_filter"}`), true},
		{"openai safety_identifier param", fmt.Errorf("openai: status 400: Unknown parameter: 'safety_identifier'"), false},
		{"gemini safety_settings param", fmt.Errorf("gemini: status 400: invalid safety_settings"), false},
		{"plain malformed 400", fmt.Errorf("openai: status 400: bad request"), false},
		{"gateway 422 invalid_model_error", fmt.Errorf(`openai: status 422: {"error":{"code":"invalid_model_error"}}`), true},
	}
	for _, c := range cases {
		if got := shouldFailover(ctx, c.err); got != c.want {
			t.Errorf("%s: shouldFailover=%v, want %v", c.name, got, c.want)
		}
	}
}

func TestPoolContentPolicyRefusalFailoverIsHealthNeutral(t *testing.T) {
	t.Parallel()
	reg := NewRegistry(nil, nil)
	refusalProv := &fakeProv{
		name: "refuser",
		errs: []error{fmt.Errorf(`openai: status 400: {"error":{"code":"cyber_policy","message":"flagged"}}`)},
	}
	fallbackProv := okProv("fallback", "accepted")
	p := New([]*Member{member(1, "refuser", 10, refusalProv), member(2, "fallback", 5, fallbackProv)}, reg)

	got, err := drain(p.Stream(context.Background(), llm.CompletionRequest{}))
	if err != nil || got != "accepted" {
		t.Fatalf("Stream failover got=%q err=%v, want accepted", got, err)
	}
	if st := reg.Get(1); st.Fails != 0 || st.Trips != 0 || st.Open() {
		t.Fatalf("Stream refusal modified health state: %+v", st)
	}

	msg, _, _, cerr := p.Complete(context.Background(), llm.CompletionRequest{})
	if cerr != nil || len(msg.Content) == 0 || msg.Content[0].Text != "accepted" {
		t.Fatalf("Complete failover got=%+v err=%v, want accepted", msg, cerr)
	}
	if st := reg.Get(1); st.Fails != 0 || st.Trips != 0 || st.Open() {
		t.Fatalf("Complete refusal modified health state: %+v", st)
	}

	// Refusal must not clear a prior real failure on record.
	reg.Trip(1, "openai: status 500: down", false)
	if _, err := drain(p.Stream(context.Background(), llm.CompletionRequest{})); err != nil {
		t.Fatalf("Stream after prior fail: %v", err)
	}
	if st := reg.Get(1); st.Fails != 1 {
		t.Fatalf("refusal cleared existing fail counter: %+v", st)
	}
}

func TestPool422FailsOverAndTripsTransiently(t *testing.T) {
	t.Parallel()
	reg := NewRegistry(nil, nil)
	badModel := failProv("gw", 422)
	backup := okProv("backup", "ok")
	p := New([]*Member{member(1, "gw", 10, badModel), member(2, "backup", 5, backup)}, reg)

	got, err := drain(p.Stream(context.Background(), llm.CompletionRequest{}))
	if err != nil || got != "ok" {
		t.Fatalf("422 failover got=%q err=%v, want ok", got, err)
	}
	if st := reg.Get(1); st.Open() || st.Fails != 1 {
		t.Fatalf("422 must fail over as transient (1 fail, not immediately open): %+v", st)
	}
}

func TestShouldFailoverNilContextDoesNotPanic(t *testing.T) {
	t.Parallel()
	if !shouldFailover(nil, errors.New("dial reset")) {
		t.Fatal("expected nil-context transport error to fail over")
	}
	if shouldFailover(nil, context.Canceled) {
		t.Fatal("expected nil-context context.Canceled not to fail over")
	}
}

type stubLLMTimeoutErr struct{ sentinel error }

func (e stubLLMTimeoutErr) Error() string        { return e.sentinel.Error() }
func (e stubLLMTimeoutErr) Unwrap() []error      { return []error{e.sentinel, context.DeadlineExceeded} }
func (e stubLLMTimeoutErr) Timeout() bool        { return true }
func (e stubLLMTimeoutErr) Temporary() bool      { return true }
func (e stubLLMTimeoutErr) LLMCallTimeout() bool { return true }

// When the caller context is still live, an agent transport timeout
// (ErrLLMResponseHeaderTimeout / ErrLLMStreamIdleTimeout, even though it unwraps
// context.DeadlineExceeded) must trigger failover and record a transient failure
// on the stalled profile. When the caller context itself has expired or been
// canceled, the pool must neither fail over nor penalize the profile.
func TestLLMPoolFailsOverOnTransportTimeoutWithLiveCallerCtx(t *testing.T) {
	timeoutErrs := []struct {
		name string
		err  error
	}{
		{"wrapped idle timeout", fmt.Errorf("stream stalled: %w", stubLLMTimeoutErr{sentinel: agent.ErrLLMStreamIdleTimeout})},
		{"wrapped header timeout", fmt.Errorf("headers stalled: %w", stubLLMTimeoutErr{sentinel: agent.ErrLLMResponseHeaderTimeout})},
	}

	for _, tc := range timeoutErrs {
		t.Run("stream fails over on "+tc.name, func(t *testing.T) {
			a := &fakeProv{name: "a", errs: []error{tc.err}}
			b := okProv("b", "fallback")
			reg := NewRegistry(nil, nil)
			p := New([]*Member{member(1, "a", 10, a), member(2, "b", 5, b)}, reg)

			got, err := drain(p.Stream(context.Background(), llm.CompletionRequest{}))
			if err != nil {
				t.Fatalf("expected failover to succeed, got %v", err)
			}
			if got != "fallback" || a.calls != 1 || b.calls != 1 {
				t.Fatalf("got=%q calls=(%d,%d), want fallback (1,1)", got, a.calls, b.calls)
			}
			if st := reg.Get(1); st.Fails != 1 || st.Trips != 0 {
				t.Fatalf("profile 1 state = %+v, want 1 soft failure", st)
			}
		})

		t.Run("complete fails over on "+tc.name, func(t *testing.T) {
			a := &fakeProv{name: "a", errs: []error{tc.err}}
			b := okProv("b", "fallback")
			reg := NewRegistry(nil, nil)
			p := New([]*Member{member(1, "a", 10, a), member(2, "b", 5, b)}, reg)

			msg, _, _, err := p.Complete(context.Background(), llm.CompletionRequest{})
			if err != nil {
				t.Fatalf("expected Complete failover to succeed, got %v", err)
			}
			if msg.Text() != "fallback" || a.calls != 1 || b.calls != 1 {
				t.Fatalf("text=%q calls=(%d,%d), want fallback (1,1)", msg.Text(), a.calls, b.calls)
			}
			if st := reg.Get(1); st.Fails != 1 || st.Trips != 0 {
				t.Fatalf("profile 1 state = %+v, want 1 soft failure", st)
			}
		})
	}

	t.Run("expired caller deadline does not fail over or penalize", func(t *testing.T) {
		dctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
		defer cancel()
		a := &fakeProv{name: "a", errs: []error{context.DeadlineExceeded}}
		b := okProv("b", "fallback")
		reg := NewRegistry(nil, nil)
		p := New([]*Member{member(1, "a", 10, a), member(2, "b", 5, b)}, reg)

		if _, err := drain(p.Stream(dctx, llm.CompletionRequest{})); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("Stream err = %v, want context.DeadlineExceeded", err)
		}
		if b.calls != 0 || reg.Get(1).Fails != 0 {
			t.Fatalf("Stream failed over or penalized on caller deadline: b.calls=%d state=%+v", b.calls, reg.Get(1))
		}

		if _, _, _, err := p.Complete(dctx, llm.CompletionRequest{}); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("Complete err = %v, want context.DeadlineExceeded", err)
		}
		if b.calls != 0 || reg.Get(1).Fails != 0 {
			t.Fatalf("Complete failed over or penalized on caller deadline: b.calls=%d state=%+v", b.calls, reg.Get(1))
		}
	})
}

func TestLLMPoolRealStreamIdleTimeoutFailoverAndEOF(t *testing.T) {
	t.Setenv("ARTEX_LLM_RESPONSE_HEADER_TIMEOUT", "5s")
	t.Setenv("ARTEX_LLM_STREAM_IDLE_TIMEOUT", "80ms")

	newStallingProv := func(t *testing.T, handler http.HandlerFunc) (llm.Provider, func()) {
		t.Helper()
		srv := httptest.NewServer(handler)
		cfg := agent.ConfigFrom("openai", "gpt-4o", srv.URL+"/v1", "synthetic-key", "")
		cfg.Retry.ConnectAttempts = -1
		prov, err := cfg.NewProvider()
		if err != nil {
			srv.Close()
			t.Fatalf("NewProvider: %v", err)
		}
		return prov, srv.Close
	}

	t.Run("pre-commit idle stall fails over and increments prior failures", func(t *testing.T) {
		release := make(chan struct{})
		provA, closeSrv := newStallingProv(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			select {
			case <-r.Context().Done():
			case <-release:
			}
		})
		defer func() {
			close(release)
			closeSrv()
		}()

		b := okProv("b", "fallback")
		reg := NewRegistry(nil, nil)
		reg.Trip(1, "prior transient error", false)

		p := New([]*Member{member(1, "a", 10, provA), member(2, "b", 5, b)}, reg)
		got, err := drain(p.Stream(context.Background(), llm.CompletionRequest{
			Messages: []llm.Message{llm.UserText("ping")},
		}))
		if err != nil {
			t.Fatalf("expected failover to succeed, got %v", err)
		}
		if got != "fallback" || b.calls != 1 {
			t.Fatalf("got=%q b.calls=%d, want fallback / 1", got, b.calls)
		}
		if st := reg.Get(1); st.Fails != 2 || st.Trips != 0 {
			t.Fatalf("profile 1 state = %+v, want Fails=2 Trips=0", st)
		}
	})

	t.Run("mid-stream stall returns idle timeout without replaying or clearing prior failure", func(t *testing.T) {
		release := make(chan struct{})
		provA, closeSrv := newStallingProv(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("data: {\"id\":\"1\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"partial\"}}]}\n\n"))
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			select {
			case <-r.Context().Done():
			case <-release:
			}
		})
		defer func() {
			close(release)
			closeSrv()
		}()

		b := okProv("b", "fallback")
		reg := NewRegistry(nil, nil)
		reg.Trip(1, "prior transient error", false)

		p := New([]*Member{member(1, "a", 10, provA), member(2, "b", 5, b)}, reg)
		got, err := drain(p.Stream(context.Background(), llm.CompletionRequest{
			Messages: []llm.Message{llm.UserText("ping")},
		}))
		if got != "partial" {
			t.Fatalf("got = %q, want partial", got)
		}
		if !errors.Is(err, agent.ErrLLMStreamIdleTimeout) {
			t.Fatalf("err = %v, want ErrLLMStreamIdleTimeout", err)
		}
		if b.calls != 0 {
			t.Fatalf("mid-stream stall must not fail over: b.calls=%d", b.calls)
		}
		if st := reg.Get(1); st.Fails != 1 || st.LastError != "prior transient error" {
			t.Fatalf("profile 1 state = %+v, want prior failure preserved", st)
		}
	})

	t.Run("normal SSE EOF succeeds and clears prior failure", func(t *testing.T) {
		provA, closeSrv := newStallingProv(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("data: {\"id\":\"1\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"ok\"}}]}\n\ndata: {\"id\":\"1\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"))
		})
		defer closeSrv()

		b := okProv("b", "fallback")
		reg := NewRegistry(nil, nil)
		reg.Trip(1, "prior transient error", false)

		p := New([]*Member{member(1, "a", 10, provA), member(2, "b", 5, b)}, reg)
		got, err := drain(p.Stream(context.Background(), llm.CompletionRequest{
			Messages: []llm.Message{llm.UserText("ping")},
		}))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got != "ok" || b.calls != 0 {
			t.Fatalf("got=%q b.calls=%d, want ok / 0", got, b.calls)
		}
		if st := reg.Get(1); st.Fails != 0 || st.Trips != 0 {
			t.Fatalf("profile 1 state = %+v, want cleared after normal EOF success", st)
		}
	})
}
