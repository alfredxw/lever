package provider

import (
	"context"
	"encoding/json"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"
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
	return f.All || f.PathPrefix != ""
}
func (r *slowCloseResident) alive() bool { return !r.closed.Load() }
func (r *slowCloseResident) startIdle(func(), time.Duration) {
}
func (r *slowCloseResident) stopIdle() bool { return true }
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
