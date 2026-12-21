package channelcore

import (
	"context"
	"errors"
	"sync"
	"time"

	"golang.org/x/time/rate"
)

// ErrCircuitOpen is returned when a binding's outbound circuit breaker is open.
var ErrCircuitOpen = errors.New("channel outbound circuit breaker is open")

// RateGateConfig configures per-key outbound rate limiting and circuit breaking.
type RateGateConfig struct {
	QPS              float64
	Burst            int
	FailureThreshold int
	FailureWindow    time.Duration
	ProbeInterval    time.Duration
	Now              func() time.Time
}

type gateEntry struct {
	limiter        *rate.Limiter
	failures       []time.Time
	open           bool
	nextProbeAt    time.Time
	probeStartedAt time.Time
	probeInFlight  bool
}

// RateGate enforces per-binding outbound QPS budgets and short-window circuit
// breaking so multi-session updates cannot exhaust platform API quotas.
type RateGate struct {
	cfg     RateGateConfig
	mu      sync.Mutex
	entries map[string]*gateEntry
}

func NewRateGate(cfg RateGateConfig) *RateGate {
	if cfg.QPS <= 0 {
		cfg.QPS = 15
	}
	if cfg.Burst <= 0 {
		cfg.Burst = max(1, int(cfg.QPS))
	}
	if cfg.FailureThreshold <= 0 {
		cfg.FailureThreshold = 5
	}
	if cfg.FailureWindow <= 0 {
		cfg.FailureWindow = 30 * time.Second
	}
	if cfg.ProbeInterval <= 0 {
		cfg.ProbeInterval = 30 * time.Second
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &RateGate{
		cfg:     cfg,
		entries: make(map[string]*gateEntry),
	}
}

func (g *RateGate) entryLocked(key string) *gateEntry {
	e := g.entries[key]
	if e == nil {
		e = &gateEntry{
			limiter: rate.NewLimiter(rate.Limit(g.cfg.QPS), g.cfg.Burst),
		}
		g.entries[key] = e
	}
	return e
}

// Acquire checks the circuit breaker and waits for a token-bucket slot.
func (g *RateGate) Acquire(ctx context.Context, key string) error {
	if g == nil || key == "" {
		return nil
	}
	g.mu.Lock()
	e := g.entryLocked(key)
	now := g.cfg.Now()
	claimedProbe := false
	if e.open {
		if e.probeInFlight {
			if now.Sub(e.probeStartedAt) < g.cfg.ProbeInterval {
				g.mu.Unlock()
				return ErrCircuitOpen
			}
		} else if now.Before(e.nextProbeAt) {
			g.mu.Unlock()
			return ErrCircuitOpen
		}
		e.probeInFlight = true
		e.probeStartedAt = now
		claimedProbe = true
	}
	limiter := e.limiter
	g.mu.Unlock()

	if err := limiter.Wait(ctx); err != nil {
		if claimedProbe {
			g.mu.Lock()
			if cur := g.entries[key]; cur != nil && cur.probeInFlight && cur.probeStartedAt.Equal(now) {
				cur.probeInFlight = false
				cur.probeStartedAt = time.Time{}
			}
			g.mu.Unlock()
		}
		return err
	}
	return nil
}

// RecordSuccess closes any open/half-open circuit and clears recent failures.
func (g *RateGate) RecordSuccess(key string) {
	if g == nil || key == "" {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if e := g.entries[key]; e != nil {
		e.failures = e.failures[:0]
		e.open = false
		e.probeInFlight = false
		e.nextProbeAt = time.Time{}
		e.probeStartedAt = time.Time{}
	}
}

// RecordFailure records a transient outbound failure and opens the circuit when
// failures within FailureWindow reach FailureThreshold (or a half-open probe fails).
func (g *RateGate) RecordFailure(key string) bool {
	if g == nil || key == "" {
		return false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	e := g.entryLocked(key)
	now := g.cfg.Now()
	if e.open {
		e.probeInFlight = false
		e.probeStartedAt = time.Time{}
		e.nextProbeAt = now.Add(g.cfg.ProbeInterval)
		return true
	}
	cutoff := now.Add(-g.cfg.FailureWindow)
	kept := e.failures[:0]
	for _, ts := range e.failures {
		if !ts.Before(cutoff) {
			kept = append(kept, ts)
		}
	}
	kept = append(kept, now)
	e.failures = kept
	if len(e.failures) >= g.cfg.FailureThreshold {
		e.open = true
		e.nextProbeAt = now.Add(g.cfg.ProbeInterval)
		e.probeStartedAt = time.Time{}
		e.probeInFlight = false
		return true
	}
	return false
}

// ReleaseProbe clears an in-flight half-open probe flag when an outbound call
// terminates with a non-retryable or inconclusive outcome without changing
// failure counts.
func (g *RateGate) ReleaseProbe(key string) {
	if g == nil || key == "" {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if e := g.entries[key]; e != nil && e.probeInFlight {
		e.probeInFlight = false
		e.probeStartedAt = time.Time{}
	}
}

// Reset removes tracked state for key (for deleted or disabled bindings).
func (g *RateGate) Reset(key string) {
	if g == nil || key == "" {
		return
	}
	g.mu.Lock()
	delete(g.entries, key)
	g.mu.Unlock()
}
