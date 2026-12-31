package provider

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"
	"lever/internal/device"
	"lever/internal/model"
)

type stubPoolSink struct {
	mu      sync.Mutex
	runtime model.SessionRuntime
	asked   chan struct{}
	release chan struct{}
}

func (s *stubPoolSink) Bind(string) error     { return nil }
func (s *stubPoolSink) BindTurn(string) error { return nil }
func (s *stubPoolSink) UpdateRuntime(fn func(*model.SessionRuntime)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	fn(&s.runtime)
	return nil
}
func (s *stubPoolSink) Usage([]model.UsageWindow) error                             { return nil }
func (s *stubPoolSink) Title(string) error                                          { return nil }
func (s *stubPoolSink) Item(model.Item) error                                       { return nil }
func (s *stubPoolSink) TurnDiff(string) error                                       { return nil }
func (s *stubPoolSink) EnablePermissionChanges(func(context.Context, string) error) {}
func (s *stubPoolSink) SyncPermission(string) error                                 { return nil }
func (s *stubPoolSink) SetFinishWaiting(func() error)                                 {}
func (s *stubPoolSink) SetBackgroundTasks([]model.BackgroundTask)                     {}
func (s *stubPoolSink) SetBackgroundOutcome(string)                                   {}
func (s *stubPoolSink) SetSteerState(SteerState) error                              { return nil }
func (s *stubPoolSink) SetModelQueue(*int)                                          {}
func (s *stubPoolSink) SetIdleExempt(bool)                                          {}
func (s *stubPoolSink) NextSteer() (*Input, error)                                  { return nil, nil }
func (s *stubPoolSink) Steered(string, error) error                                 { return nil }
func (s *stubPoolSink) Ask(context.Context, model.Request) (model.Answer, error) {
	if s.asked != nil {
		select {
		case s.asked <- struct{}{}:
		default:
		}
	}
	if s.release != nil {
		<-s.release
	}
	return model.Answer{Allow: true, OptionID: "allow"}, nil
}

func TestFinishClaudePreservesCacheExpiry(t *testing.T) {
	live := startSleepingProcess(t)
	r := &claudeResident{p: live}
	sink := &stubPoolSink{
		runtime: model.SessionRuntime{
			Context: &model.ContextUsage{
				Used:                  120000,
				Window:                200000,
				PromptCacheExpiresAt:  1893456000000,
				PromptCacheTTLSeconds: 3600,
				CacheRunID:            "run-cache-owner",
			},
		},
	}
	resp, err := json.Marshal(object{
		"type": "control_response",
		"response": object{
			"request_id": "lever-context-1",
			"subtype":    "success",
			"response": object{
				"totalTokens":          150000,
				"maxTokens":            200000,
				"autoCompactThreshold": 180000,
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	live.Frames <- json.RawMessage(resp)
	reusable, err := finishClaude(t.Context(), r, sink, false, true, 0)
	if err != nil || !reusable {
		t.Fatalf("finishClaude failed: reusable=%v err=%v", reusable, err)
	}
	got := sink.runtime.Context
	if got == nil || got.Used != 150000 || got.Window != 200000 || got.AutoCompactThreshold != 180000 {
		t.Fatalf("unexpected refreshed context: %+v", got)
	}
	if got.PromptCacheExpiresAt != 1893456000000 || got.PromptCacheTTLSeconds != 3600 || got.CacheRunID != "run-cache-owner" {
		t.Fatalf("finishClaude wiped prompt cache metadata: %+v", got)
	}
}

func TestACPSinkSnapshotSafeWhenParkingConcurrently(t *testing.T) {
	for _, method := range []string{"session/request_permission", acp.ClientMethodElicitationCreate} {
		t.Run(method, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			sink := &stubPoolSink{asked: make(chan struct{}, 1), release: make(chan struct{})}
			c := &acpRuntime{
				ctx:     ctx,
				cancel:  cancel,
				sink:    sink,
				active:  true,
				session: "sess-1",
				items:   map[string]model.Item{},
				tools:   map[string]*acpToolState{},
			}
			var raw json.RawMessage
			var err error
			if method == "session/request_permission" {
				raw, err = json.Marshal(acp.RequestPermissionRequest{
					SessionId: "sess-1",
					ToolCall:  acp.ToolCallUpdate{ToolCallId: "tc-1"},
					Options: []acp.PermissionOption{{
						OptionId: "allow",
						Name:     "Allow once",
						Kind:     acp.PermissionOptionKindAllowOnce,
					}},
				})
			} else {
				raw, err = json.Marshal(object{
					"sessionId":       "sess-1",
					"mode":            "form",
					"message":         "Confirm?",
					"requestedSchema": object{"type": "object", "properties": object{}},
				})
			}
			if err != nil {
				t.Fatal(err)
			}
			done := make(chan *acp.RequestError, 1)
			go func() {
				_, handleErr := c.handle(ctx, method, raw)
				done <- handleErr
			}()
			select {
			case <-sink.asked:
			case <-time.After(2 * time.Second):
				t.Fatal("timed out waiting for sink.Ask")
			}
			// Simulate resident park clearing c.sink while Ask is in flight.
			c.mu.Lock()
			c.active = false
			c.sink = nil
			c.mu.Unlock()
			close(sink.release)
			if err := <-done; err != nil {
				t.Fatalf("unexpected handle error: %v", err)
			}
		})
	}
}

type slowCloseResident struct {
	idleWatcher
	delay  time.Duration
	closed atomic.Bool
	count  *atomic.Int32
}

func (r *slowCloseResident) kind() string          { return "claude" }
func (r *slowCloseResident) boundNativeID() string { return "native-1" }
func (r *slowCloseResident) matchesSpec(any) bool  { return true }
func (r *slowCloseResident) matches(f EvictFilter) bool {
	return f.All || f.PathPrefix != "" || f.SessionID != ""
}
func (r *slowCloseResident) alive() bool { return !r.closed.Load() }
func (r *slowCloseResident) startIdle(onExpire func() func(), timeout time.Duration) {
	r.idleWatcher.start(func(stop <-chan struct{}, timer <-chan time.Time) bool {
		select {
		case <-stop:
			return r.alive()
		case <-timer:
			return false
		}
	}, func() {
		finish := onExpire()
		defer finish()
		r.close()
	}, timeout)
}
func (r *slowCloseResident) stopIdle() bool { return r.idleWatcher.stop(r.alive) }
func (r *slowCloseResident) close() {
	time.Sleep(r.delay)
	r.closed.Store(true)
	if r.count != nil {
		r.count.Add(1)
	}
}

func TestRuntimePoolEvictParallelAndAsyncWait(t *testing.T) {
	pool := &runtimePool{entries: map[runtimePoolKey]resident{}}
	const dir = "/tmp/pool-evict-test"

	// 1. Synchronous evict closes multiple residents in parallel.
	var closedCount atomic.Int32
	for i := range 4 {
		pool.entries[runtimePoolKey{stateDir: dir, sessionID: "sync-" + string(rune('a'+i))}] = &slowCloseResident{
			delay: 80 * time.Millisecond,
			count: &closedCount,
		}
	}
	start := time.Now()
	if got := pool.evict(dir, EvictFilter{All: true}); got != 4 {
		t.Fatalf("evict returned %d, want 4", got)
	}
	if elapsed := time.Since(start); elapsed >= 260*time.Millisecond {
		t.Fatalf("parallel evict took %v, expected < 260ms (4x80ms serial would be >=320ms)", elapsed)
	}
	if closedCount.Load() != 4 {
		t.Fatalf("sync evict closed %d residents, want 4", closedCount.Load())
	}

	// 2. Async evict detaches immediately without blocking on slow close, and
	// a subsequent sync All/PathPrefix evict waits for in-flight async closes.
	closedCount.Store(0)
	for i := range 4 {
		pool.entries[runtimePoolKey{stateDir: dir, sessionID: "async-" + string(rune('a'+i))}] = &slowCloseResident{
			delay: 100 * time.Millisecond,
			count: &closedCount,
		}
	}
	asyncStart := time.Now()
	if got := pool.evictAsync(dir, EvictFilter{All: true}); got != 4 {
		t.Fatalf("evictAsync returned %d, want 4", got)
	}
	if elapsed := time.Since(asyncStart); elapsed >= 50*time.Millisecond {
		t.Fatalf("evictAsync blocked for %v, expected immediate return", elapsed)
	}
	if pool.has(dir, "async-a", "claude") {
		t.Fatal("evictAsync left detached resident visible via has()")
	}
	// Sync barrier (like CloseRuntimeSessions or worktree delete) must drain async closes.
	pool.evict(dir, EvictFilter{All: true})
	if closedCount.Load() != 4 {
		t.Fatalf("sync evict barrier did not wait for async closes: got %d, want 4", closedCount.Load())
	}
}

func TestRuntimePoolSessionClosingBarrierAndIdleExpiry(t *testing.T) {
	pool := &runtimePool{entries: map[runtimePoolKey]resident{}}
	const dir = "/tmp/pool-session-barrier-test"

	// 1. evictAsync(SessionID) must block subsequent evict(SessionID) and
	// takeIf(SessionID) for the SAME session without blocking other sessions.
	var closedCount atomic.Int32
	pool.entries[runtimePoolKey{stateDir: dir, sessionID: "sess-1"}] = &slowCloseResident{
		delay: 120 * time.Millisecond,
		count: &closedCount,
	}
	if got := pool.evictAsync(dir, EvictFilter{SessionID: "sess-1"}); got != 1 {
		t.Fatalf("evictAsync = %d, want 1", got)
	}

	otherStart := time.Now()
	if _, ok := pool.takeIf(dir, "sess-2", "claude", "native-2", nil); ok {
		t.Fatal("unexpected hit for unrelated session")
	}
	if elapsed := time.Since(otherStart); elapsed >= 50*time.Millisecond {
		t.Fatalf("unrelated session waited on sess-1 close: %v", elapsed)
	}

	sameStart := time.Now()
	if _, ok := pool.takeIf(dir, "sess-1", "claude", "native-1", nil); ok {
		t.Fatal("unexpected hit for evicted session")
	}
	if closedCount.Load() != 1 || time.Since(sameStart) < 80*time.Millisecond {
		t.Fatalf("takeIf did not wait for sess-1 async close: closed=%d elapsed=%v", closedCount.Load(), time.Since(sameStart))
	}

	// 2. evict(SessionID) also waits on an in-flight async close for that session.
	closedCount.Store(0)
	pool.entries[runtimePoolKey{stateDir: dir, sessionID: "sess-3"}] = &slowCloseResident{
		delay: 100 * time.Millisecond,
		count: &closedCount,
	}
	pool.evictAsync(dir, EvictFilter{SessionID: "sess-3"})
	pool.evict(dir, EvictFilter{SessionID: "sess-3"})
	if closedCount.Load() != 1 {
		t.Fatalf("sync evict(SessionID) did not wait for async close: closed=%d", closedCount.Load())
	}

	// 3. Idle-expiring resident is tracked in closing maps so shutdown barrier waits for it.
	t.Setenv("LEVER_CLAUDE_IDLE_TIMEOUT", "25ms")
	closedCount.Store(0)
	expiring := &slowCloseResident{
		delay: 120 * time.Millisecond,
		count: &closedCount,
	}
	pool.park(dir, "sess-expire", expiring)
	// Wait until expiry triggers and detaches from entries while still mid-close().
	deadline := time.Now().Add(2 * time.Second)
	for pool.has(dir, "sess-expire", "claude") && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if pool.has(dir, "sess-expire", "claude") {
		t.Fatal("resident did not expire from pool")
	}
	pool.evict(dir, EvictFilter{All: true})
	if closedCount.Load() != 1 {
		t.Fatalf("shutdown evict(All) did not wait for idle-expiring resident: closed=%d", closedCount.Load())
	}
}

func TestWatchTurnCancelFlushesInterruptBeforeClose(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX sh fixture")
	}
	receivedFile := filepath.Join(t.TempDir(), "received.txt")
	cmd := device.Command("/bin/sh", "-c", `IFS= read -r line; printf '%s\n' "$line" > "$1"`, "sh", receivedFile)
	p, err := device.Start(cmd)
	if err != nil {
		t.Fatalf("device.Start failed: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	stopWatch, triggered := watchTurnCancel(ctx, p, func() {
		// Simulate scheduler lag before interrupt frame is written to stdin.
		time.Sleep(40 * time.Millisecond)
		_ = p.Send(object{"type": "abort"})
	})
	cancel()
	// Immediately run stopWatch() + p.Close(), reproducing the Stop-vs-stdin-close race.
	stopWatch()
	p.Close()

	if !triggered.Load() {
		t.Fatal("expected watchTurnCancel triggered flag to be set")
	}
	raw, err := os.ReadFile(receivedFile)
	if err != nil || !strings.Contains(string(raw), `"abort"`) {
		t.Fatalf("expected child to receive abort frame before stdin closed; got %q (err=%v)", string(raw), err)
	}
}

func TestRuntimePoolParkEvictionTracksClosingBarrier(t *testing.T) {
	t.Setenv("LEVER_RUNTIME_MAX_IDLE", "1")
	pool := &runtimePool{entries: map[runtimePoolKey]resident{}}
	const dir = "/tmp/pool-park-evict-barrier-test"

	var closedCount atomic.Int32
	victim := &slowCloseResident{
		delay: 140 * time.Millisecond,
		count: &closedCount,
	}
	pool.park(dir, "sess-victim", victim)

	parkDone := make(chan struct{})
	go func() {
		defer close(parkDone)
		pool.park(dir, "sess-new", &slowCloseResident{delay: 10 * time.Millisecond})
	}()

	// Wait until park() has evicted sess-victim from entries and started closing it.
	deadline := time.Now().Add(2 * time.Second)
	for pool.has(dir, "sess-victim", "claude") && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if pool.has(dir, "sess-victim", "claude") {
		t.Fatal("sess-victim was not evicted by park")
	}

	// takeIf for the evicted session must wait until victim.close() completes.
	start := time.Now()
	if _, ok := pool.takeIf(dir, "sess-victim", "claude", "native-v", nil); ok {
		t.Fatal("unexpected hit for evicted sess-victim")
	}
	if closedCount.Load() != 1 || time.Since(start) < 60*time.Millisecond {
		t.Fatalf("takeIf did not wait for park-evicted resident close: closed=%d elapsed=%v", closedCount.Load(), time.Since(start))
	}
	<-parkDone
	pool.evict(dir, EvictFilter{All: true})
}
