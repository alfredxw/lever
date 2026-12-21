package channelcore

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"
)

func TestSupervisorRetriesAndCancelsGeneration(t *testing.T) {
	sup := NewSupervisor(nil)
	sup.Backoff = Backoff{Base: 5 * time.Millisecond, Max: 20 * time.Millisecond, JitterMin: 1}

	var calls atomic.Int32
	var genCanceled atomic.Int32
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	err := sup.Run(ctx, func(genCtx context.Context, markHealthy func()) error {
		n := calls.Add(1)
		go func() {
			<-genCtx.Done()
			genCanceled.Add(1)
		}()
		if n < 3 {
			return errors.New("transient disconnect")
		}
		markHealthy()
		return MarkTerminal("auth_failed", errors.New("bad token"))
	})

	var term *TerminalError
	if !errors.As(err, &term) || term.State != "auth_failed" {
		t.Fatalf("expected auth_failed TerminalError, got %v", err)
	}
	if calls.Load() != 3 {
		t.Fatalf("expected 3 attempts, got %d", calls.Load())
	}
	deadline := time.Now().Add(time.Second)
	for genCanceled.Load() < 3 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if genCanceled.Load() != 3 {
		t.Fatalf("expected all 3 generation contexts canceled, got %d", genCanceled.Load())
	}
}

func TestRateGateCircuitBreaker(t *testing.T) {
	now := time.Now()
	gate := NewRateGate(RateGateConfig{
		QPS:              100,
		Burst:            100,
		FailureThreshold: 3,
		FailureWindow:    30 * time.Second,
		ProbeInterval:    10 * time.Second,
		Now:              func() time.Time { return now },
	})

	ctx := context.Background()
	for i := 0; i < 3; i++ {
		if err := gate.Acquire(ctx, "bot-1"); err != nil {
			t.Fatalf("acquire %d failed: %v", i, err)
		}
		gate.RecordFailure("bot-1")
	}

	if err := gate.Acquire(ctx, "bot-1"); !errors.Is(err, ErrCircuitOpen) {
		t.Fatalf("expected ErrCircuitOpen, got %v", err)
	}

	// Advance past probe interval: single half-open probe succeeds and closes circuit.
	now = now.Add(11 * time.Second)
	if err := gate.Acquire(ctx, "bot-1"); err != nil {
		t.Fatalf("expected half-open probe to succeed, got %v", err)
	}
	gate.RecordSuccess("bot-1")
	if err := gate.Acquire(ctx, "bot-1"); err != nil {
		t.Fatalf("expected closed circuit after success, got %v", err)
	}
}

func TestSplitMessagePreservesCodeFences(t *testing.T) {
	code := "```go\n" + strings.Repeat("fmt.Println(\"hello world\")\n", 15) + "```"
	chunks := SplitMessage("Intro line\n\n"+code+"\n\nOutro", 140)
	if len(chunks) < 2 {
		t.Fatalf("expected multiple chunks, got %d", len(chunks))
	}
	for i, chunk := range chunks {
		if utf8.RuneCountInString(chunk) > 140 {
			t.Fatalf("chunk %d exceeded maxRunes: %d", i, utf8.RuneCountInString(chunk))
		}
		if strings.Count(chunk, "```")%2 != 0 {
			t.Fatalf("chunk %d has unbalanced code fence:\n%s", i, chunk)
		}
	}
}

func TestRateGateHalfOpenProbeReleaseAndSafetyExpiry(t *testing.T) {
	now := time.Unix(2000, 0)
	gate := NewRateGate(RateGateConfig{
		QPS:              100,
		Burst:            100,
		FailureThreshold: 2,
		FailureWindow:    30 * time.Second,
		ProbeInterval:    10 * time.Second,
		Now:              func() time.Time { return now },
	})
	ctx := context.Background()
	gate.RecordFailure("b")
	gate.RecordFailure("b")
	if !errors.Is(gate.Acquire(ctx, "b"), ErrCircuitOpen) {
		t.Fatal("expected open circuit")
	}
	// Advance past probe interval -> half-open probe allowed.
	now = now.Add(11 * time.Second)
	if err := gate.Acquire(ctx, "b"); err != nil {
		t.Fatalf("expected half-open probe, got %v", err)
	}
	// While a half-open probe is in flight, concurrent callers are rejected.
	now = now.Add(1 * time.Second)
	if !errors.Is(gate.Acquire(ctx, "b"), ErrCircuitOpen) {
		t.Fatal("expected concurrent caller to be rejected while probe is in flight")
	}
	// Non-retryable error releases probe immediately without waiting another ProbeInterval.
	gate.ReleaseProbe("b")
	if err := gate.Acquire(ctx, "b"); err != nil {
		t.Fatalf("expected immediate next probe after ReleaseProbe, got %v", err)
	}
	// A failed half-open probe re-arms the full ProbeInterval cooldown.
	gate.RecordFailure("b")
	now = now.Add(5 * time.Second)
	if !errors.Is(gate.Acquire(ctx, "b"), ErrCircuitOpen) {
		t.Fatal("expected cooldown after failed half-open probe")
	}
	now = now.Add(6 * time.Second)
	if err := gate.Acquire(ctx, "b"); err != nil {
		t.Fatalf("expected probe after failure cooldown, got %v", err)
	}
	// Even without explicit release, concurrent probes are blocked until safety expiry (ProbeInterval).
	now = now.Add(5 * time.Second)
	if !errors.Is(gate.Acquire(ctx, "b"), ErrCircuitOpen) {
		t.Fatal("expected hung probe to block concurrent callers before safety expiry")
	}
	now = now.Add(6 * time.Second)
	if err := gate.Acquire(ctx, "b"); err != nil {
		t.Fatalf("expected safety-expired probe to recover, got %v", err)
	}
	gate.RecordSuccess("b")
}

func TestSplitMessageLongOpeningFenceAndInlineBackticks(t *testing.T) {
	longFence := "```" + strings.Repeat("x", 250) + "\nline1\nline2\n```"
	chunks := SplitMessage(longFence, 80)
	if len(chunks) < 2 {
		t.Fatalf("expected split chunks for long opening fence, got %d", len(chunks))
	}
	inline := "Use ```inline``` here\n" + strings.Repeat("plain text ", 20)
	inlineChunks := SplitMessage(inline, 80)
	if len(inlineChunks) < 2 {
		t.Fatalf("expected split chunks for inline backticks, got %d", len(inlineChunks))
	}
	if strings.HasPrefix(inlineChunks[1], "```") {
		t.Fatalf("inline triple backticks must not reopen a code fence: %q", inlineChunks[1])
	}
}

func TestSupervisorConcurrentMarkHealthyNoRace(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sup := NewSupervisor(nil)
	sup.Backoff = Backoff{Base: time.Millisecond, Max: 5 * time.Millisecond}
	var calls int
	_ = sup.Run(ctx, func(genCtx context.Context, markHealthy func()) error {
		calls++
		go markHealthy()
		if calls >= 3 {
			cancel()
			return context.Canceled
		}
		return errors.New("transient")
	})
}
