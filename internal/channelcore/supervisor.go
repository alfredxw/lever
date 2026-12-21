// Package channelcore provides shared reliability primitives for messaging
// channels: connection supervision with generational cancellation, per-binding
// outbound rate limiting and circuit breaking, persistent inbound deduplication,
// reconnect cursors, and fenced-code-safe message splitting.
package channelcore

import (
	"context"
	"errors"
	"math/rand/v2"
	"sync"
	"sync/atomic"
	"time"
)

const (
	DefaultBackoffBase = time.Second
	DefaultBackoffMax  = 30 * time.Second
	DefaultJitterMin   = 0.8
)

// TerminalError wraps an error that must stop automatic supervisor retries
// (for example invalid credentials, expired login, or multi-device conflict).
type TerminalError struct {
	State string
	Err   error
}

func (e *TerminalError) Error() string {
	if e == nil || e.Err == nil {
		return "terminal channel error"
	}
	return e.Err.Error()
}

func (e *TerminalError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// MarkTerminal tags err as non-retryable with the final connection state name.
func MarkTerminal(state string, err error) error {
	if err == nil {
		err = errors.New(state)
	}
	return &TerminalError{State: state, Err: err}
}

// TerminalState extracts the terminal state if err wraps a *TerminalError.
func TerminalState(err error) (string, bool) {
	var term *TerminalError
	if errors.As(err, &term) && term != nil {
		return term.State, true
	}
	return "", false
}

// Backoff computes bounded exponential delays with downward jitter.
type Backoff struct {
	Base      time.Duration
	Max       time.Duration
	JitterMin float64
	Rand      func() float64
	attempt   int
}

func (b *Backoff) Reset() {
	b.attempt = 0
}

func (b *Backoff) Next() time.Duration {
	base := b.Base
	if base <= 0 {
		base = DefaultBackoffBase
	}
	maxDelay := b.Max
	if maxDelay <= 0 {
		maxDelay = DefaultBackoffMax
	}
	delay := base
	for i := 0; i < b.attempt && delay < maxDelay; i++ {
		delay *= 2
	}
	if delay > maxDelay {
		delay = maxDelay
	}
	b.attempt++

	jitterMin := b.JitterMin
	if jitterMin <= 0 || jitterMin > 1 {
		jitterMin = DefaultJitterMin
	}
	if jitterMin == 1 {
		return delay
	}
	rng := b.Rand
	if rng == nil {
		rng = rand.Float64
	}
	factor := jitterMin + rng()*(1-jitterMin)
	out := time.Duration(float64(delay) * factor)
	if out < time.Millisecond {
		return time.Millisecond
	}
	return out
}

// Supervisor runs a channel connection function across generations, canceling
// every per-generation resource before starting the next retry. Transient
// failures retry with exponential backoff; TerminalError stops retries cleanly.
type Supervisor struct {
	Backoff Backoff
	OnState func(state string, err error)

	mu        sync.Mutex
	wake      chan struct{}
	genCancel context.CancelFunc
}

func NewSupervisor(onState func(state string, err error)) *Supervisor {
	return &Supervisor{
		Backoff: Backoff{
			Base:      DefaultBackoffBase,
			Max:       DefaultBackoffMax,
			JitterMin: DefaultJitterMin,
		},
		OnState: onState,
		wake:    make(chan struct{}, 1),
	}
}

// Wake interrupts any backoff wait and cancels the active generation so the
// supervisor immediately attempts a fresh connection (e.g. after system sleep
// wake or user-requested reconnect).
func (s *Supervisor) Wake() {
	if s == nil {
		return
	}
	s.mu.Lock()
	cancel := s.genCancel
	wake := s.wake
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if wake != nil {
		select {
		case wake <- struct{}{}:
		default:
		}
	}
}

// Run blocks until ctx is canceled or fn returns a TerminalError.
// fn receives a per-generation context that is always canceled before the next
// generation starts, plus a markHealthy callback that resets retry backoff once
// the connection is established.
func (s *Supervisor) Run(ctx context.Context, fn func(genCtx context.Context, markHealthy func()) error) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	if s.wake == nil {
		s.wake = make(chan struct{}, 1)
	}
	wakeCh := s.wake
	s.mu.Unlock()

	for ctx.Err() == nil {
		// Drain any stale wake signal before launching this generation.
		select {
		case <-wakeCh:
		default:
		}

		genCtx, genCancel := context.WithCancel(ctx)
		s.mu.Lock()
		s.genCancel = genCancel
		s.mu.Unlock()

		var healthy atomic.Bool
		markHealthy := func() {
			healthy.Store(true)
			s.mu.Lock()
			s.Backoff.Reset()
			s.mu.Unlock()
		}

		err := fn(genCtx, markHealthy)
		genCancel()

		s.mu.Lock()
		s.genCancel = nil
		s.mu.Unlock()

		if ctx.Err() != nil {
			return ctx.Err()
		}
		var term *TerminalError
		if errors.As(err, &term) {
			if s.OnState != nil {
				state := term.State
				if state == "" {
					state = "error"
				}
				s.OnState(state, term.Err)
			}
			return term
		}
		if healthy.Load() {
			s.mu.Lock()
			s.Backoff.Reset()
			s.mu.Unlock()
		}
		if s.OnState != nil {
			s.OnState("connecting", err)
		}

		// If woken explicitly (e.g. host wake or manual reconnect), retry right away.
		select {
		case <-wakeCh:
			s.mu.Lock()
			s.Backoff.Reset()
			s.mu.Unlock()
			continue
		default:
		}

		s.mu.Lock()
		delay := s.Backoff.Next()
		s.mu.Unlock()
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-wakeCh:
			timer.Stop()
			s.mu.Lock()
			s.Backoff.Reset()
			s.mu.Unlock()
		case <-timer.C:
		}
	}
	return ctx.Err()
}

// WatchSleepJump detects host suspend/resume wall-clock jumps and calls onWake.
// It uses a lightweight ticker comparing wall-clock progression against expected
// elapsed time so macOS/Linux/Windows sleep wake resets dead TCP sockets quickly.
func WatchSleepJump(ctx context.Context, interval, tolerance time.Duration, onWake func()) {
	if interval <= 0 {
		interval = 5 * time.Second
	}
	if tolerance <= 0 {
		tolerance = 20 * time.Second
	}
	tick := time.NewTicker(interval)
	defer tick.Stop()
	last := time.Now().Round(0) // strip monotonic reading to compare wall clock
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			now := time.Now().Round(0)
			if now.Sub(last) > interval+tolerance {
				if onWake != nil {
					onWake()
				}
			}
			last = now
		}
	}
}
