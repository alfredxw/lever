package desktophelper

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"lever/internal/model"
)

func TestTrayMonitorNoQuotaAmplificationOnSummaryTick(t *testing.T) {
	var (
		providersCalls atomic.Int32
		usageCalls     atomic.Int32
		todayCalls     atomic.Int32
		summaryCalls   atomic.Int32
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/providers":
			providersCalls.Add(1)
			_ = json.NewEncoder(w).Encode([]model.ProviderInfo{{
				ID: "p1", Type: "codex", Available: true, Installed: true, ReportsUsage: true,
			}})
		case "/api/providers/p1/usage":
			usageCalls.Add(1)
			_ = json.NewEncoder(w).Encode(model.ProviderUsage{
				Windows: []model.UsageWindow{{UsedPercent: 30}},
			})
		case "/api/stats/local/summary":
			todayCalls.Add(1)
			_ = json.NewEncoder(w).Encode(model.LocalStatsQuickSummary{})
		case "/api/attention/summary":
			summaryCalls.Add(1)
			_ = json.NewEncoder(w).Encode(model.AttentionSummary{
				Counts: model.AttentionSummaryCounts{TotalPending: 2, RunningCount: 1},
			})
		case "/api/overview":
			_ = json.NewEncoder(w).Encode(model.Overview{Cursor: 1})
		case "/api/events":
			// Hold open until client cancels.
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			<-r.Context().Done()
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	m := NewTrayMonitor(srv.URL, "", TrayStatusTextQuota, nil, nil)
	m.metricsInterval = 10 * time.Second
	m.summaryInterval = 25 * time.Millisecond
	m.Start()
	defer m.Stop()

	deadline := time.Now().Add(2 * time.Second)
	for summaryCalls.Load() < 4 && time.Now().Before(deadline) {
		time.Sleep(15 * time.Millisecond)
	}
	if summaryCalls.Load() < 4 {
		t.Fatalf("expected >=4 summary ticks, got %d", summaryCalls.Load())
	}
	if got := providersCalls.Load(); got != 1 {
		t.Fatalf("expected /api/providers to be polled once (not amplified by summaryTicker), got %d", got)
	}
	if got := usageCalls.Load(); got != 1 {
		t.Fatalf("expected /api/providers/p1/usage to be polled once, got %d", got)
	}

	// Switching to today mode triggers exactly one immediate refresh, not amplified by summary ticks.
	m.SetMode(TrayStatusTextToday)
	deadline = time.Now().Add(2 * time.Second)
	for todayCalls.Load() < 1 && time.Now().Before(deadline) {
		time.Sleep(15 * time.Millisecond)
	}
	beforeSummary := summaryCalls.Load()
	deadline = time.Now().Add(500 * time.Millisecond)
	for summaryCalls.Load() < beforeSummary+3 && time.Now().Before(deadline) {
		time.Sleep(15 * time.Millisecond)
	}
	if got := todayCalls.Load(); got != 1 {
		t.Fatalf("expected /api/stats/local/summary to be polled once on mode switch, got %d", got)
	}
}

func TestTrayMonitorSerializesAttentionSummaryAndKeepAwakeUnderRace(t *testing.T) {
	var (
		inFlightSummary atomic.Int32
		maxConcurrent   atomic.Int32
		summarySeq      atomic.Int32
		keepAwakeCalls  atomic.Int32
		overviewCalls   atomic.Int32
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/attention/summary":
			cur := inFlightSummary.Add(1)
			for {
				prev := maxConcurrent.Load()
				if cur <= prev || maxConcurrent.CompareAndSwap(prev, cur) {
					break
				}
			}
			time.Sleep(10 * time.Millisecond)
			seq := int(summarySeq.Add(1))
			inFlightSummary.Add(-1)
			_ = json.NewEncoder(w).Encode(model.AttentionSummary{
				Counts: model.AttentionSummaryCounts{TotalPending: seq, RunningCount: 1},
			})
		case "/api/settings/keep-awake":
			keepAwakeCalls.Add(1)
			_ = json.NewEncoder(w).Encode(model.KeepAwakeSettings{
				Enabled: true, Mode: model.KeepAwakeAlways, Active: true, Reason: "always",
			})
		case "/api/overview":
			overviewCalls.Add(1)
			_ = json.NewEncoder(w).Encode(model.Overview{Cursor: 1})
		case "/api/events":
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			<-r.Context().Done()
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	var (
		mu          sync.Mutex
		lastPending int
		monotoneErr bool
		lastSummary TrayStatusSummary
	)
	m := NewTrayMonitor(srv.URL, "", TrayStatusTextCounts, func(s TrayStatusSummary) {
		mu.Lock()
		defer mu.Unlock()
		if s.PendingCount < lastPending {
			monotoneErr = true
		}
		lastPending = s.PendingCount
		lastSummary = s
	}, nil)
	m.metricsInterval = 10 * time.Second
	m.summaryInterval = 10 * time.Second

	// Calling applyEvent before Start must not panic or spawn untracked goroutines.
	m.applyEvent(model.Event{Type: "issues"})
	m.applyEvent(model.Event{Type: "keep-awake-settings"})

	m.Start()
	// Wait for initial overview sync so SSE-order events arrive after baseline overview.
	deadline := time.Now().Add(2 * time.Second)
	for overviewCalls.Load() < 1 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}

	// Fire a burst of SSE-style events concurrently; they must coalesce and run serially.
	for i := 0; i < 20; i++ {
		m.applyEvent(model.Event{Type: "automation-runs"})
		m.applyEvent(model.Event{Type: "issues"})
		m.applyEvent(model.Event{Type: "keep-awake-settings"})
		time.Sleep(2 * time.Millisecond)
	}

	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		gotKA := lastSummary.KeepAwakeActive && lastSummary.KeepAwakeReason == "always"
		mu.Unlock()
		if summarySeq.Load() >= 2 && keepAwakeCalls.Load() >= 1 && gotKA {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	m.Stop()

	if maxConcurrent.Load() > 1 {
		t.Fatalf("expected /api/attention/summary calls to be serialized (max 1 concurrent), got %d", maxConcurrent.Load())
	}
	if keepAwakeCalls.Load() < 1 {
		t.Fatalf("expected keep-awake refresh to run via coalesced trigger, got %d", keepAwakeCalls.Load())
	}
	mu.Lock()
	defer mu.Unlock()
	if monotoneErr {
		t.Fatal("observed out-of-order PendingCount regression")
	}
	if !lastSummary.KeepAwakeActive || lastSummary.KeepAwakeReason != "always" {
		t.Fatalf("expected updated keep-awake state in summary, got %+v", lastSummary)
	}
}

func TestTrayMonitorSuppressesAutoWakeAndAlreadyReadNotices(t *testing.T) {
	m := NewTrayMonitor("http://127.0.0.1:1", "", TrayStatusTextQuota, nil, nil)
	m.agents["a1"] = "Coder"

	topicConv := model.Conversation{ID: "t1", ChatID: "c1", AgentID: "a1", Kind: "topic", UnreadSequence: 10}
	if _, _, notice := m.applyEvent(model.Event{
		Type:         "run",
		Conversation: &topicConv,
		Run:          &model.Run{ID: "r-bg-ok", SessionID: "t1", ChatID: "c1", AgentID: "a1", Status: "completed", AutoWakeReceipt: true},
	}); notice != nil {
		t.Fatalf("expected autoWakeReceipt completed notice suppressed, got %+v", notice)
	}
	if _, _, notice := m.applyEvent(model.Event{
		Type:         "run",
		Conversation: &topicConv,
		Run:          &model.Run{ID: "r-bg-fail", SessionID: "t1", ChatID: "c1", AgentID: "a1", Status: "failed", AutoWakeReceipt: true},
	}); notice != nil {
		t.Fatalf("expected autoWakeReceipt failed notice suppressed, got %+v", notice)
	}
	if _, _, notice := m.applyEvent(model.Event{
		Type:         "request",
		Conversation: &topicConv,
		Request:      &model.Request{ID: "req-bg", RunID: "r-bg-ok", ChatID: "c1", SessionID: "t1", Kind: "approval", Status: "pending"},
	}); notice == nil || notice.Kind != "approval" {
		t.Fatalf("expected pending approval on auto-wake topic to emit notice, got %+v", notice)
	}

	readMain := model.Conversation{ID: "m1", ChatID: "c1", AgentID: "a1", Kind: "main", UnreadSequence: 20, ReadSequence: 20}
	if _, _, notice := m.applyEvent(model.Event{
		Type:         "run",
		Conversation: &readMain,
		Run:          &model.Run{ID: "r-wake-read", SessionID: "m1", ChatID: "c1", AgentID: "a1", Status: "completed", UnreadSequence: 20},
	}); notice != nil {
		t.Fatalf("expected already-read main wake run suppressed, got %+v", notice)
	}
	unreadMain := model.Conversation{ID: "m1", ChatID: "c1", AgentID: "a1", Kind: "main", UnreadSequence: 30, ReadSequence: 20}
	if _, _, notice := m.applyEvent(model.Event{
		Type:         "run",
		Conversation: &unreadMain,
		Run:          &model.Run{ID: "r-wake-unread", SessionID: "m1", ChatID: "c1", AgentID: "a1", Status: "completed", UnreadSequence: 30},
	}); notice == nil || notice.ID != "r-wake-unread" {
		t.Fatalf("expected unread main wake run to emit notice, got %+v", notice)
	}
}
