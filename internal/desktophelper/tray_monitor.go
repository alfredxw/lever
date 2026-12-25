package desktophelper

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"lever/internal/model"
)

// TrayMonitor follows the local Lever HTTP/SSE API in the background to compute
// glanceable status counts, optional quota/today stats, and background notices.
type TrayMonitor struct {
	origin string
	token  string
	client *http.Client

	onSummary func(TrayStatusSummary)
	onNotice  func(TrayNotice)

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	mu            sync.Mutex
	mode          string
	summary       TrayStatusSummary
	hasEmitted    bool
	refreshTrig   chan struct{}
	summaryTrig   chan struct{}
	keepAwakeTrig chan struct{}

	metricsInterval time.Duration
	summaryInterval time.Duration

	agents        map[string]string
	conversations map[string]model.Conversation
	runs          map[string]model.Run
	requests      map[string]model.Request
	delegationVis     string
	keepAwake         model.KeepAwakeSettings
	seeded            bool
	seenNotices       map[string]struct{}
	hasUnifiedSummary bool
	unifiedPending    int
	unifiedRunning    int
	offlineHostCount  int
}

func NewTrayMonitor(origin, pairURL, initialMode string, onSummary func(TrayStatusSummary), onNotice func(TrayNotice)) *TrayMonitor {
	return &TrayMonitor{
		origin:        strings.TrimRight(origin, "/"),
		token:         TrayPairToken(pairURL),
		client:        &http.Client{Timeout: 15 * time.Second},
		onSummary:     onSummary,
		onNotice:      onNotice,
		mode:          initialMode,
		summary:       DefaultTraySummary(),
		refreshTrig:   make(chan struct{}, 1),
		summaryTrig:   make(chan struct{}, 1),
		keepAwakeTrig: make(chan struct{}, 1),
		agents:        make(map[string]string),
		conversations: make(map[string]model.Conversation),
		runs:          make(map[string]model.Run),
		requests:      make(map[string]model.Request),
		seenNotices:   make(map[string]struct{}),
	}
}

func (m *TrayMonitor) Start() {
	m.ctx, m.cancel = context.WithCancel(context.Background())
	m.wg.Add(2)
	go func() {
		defer m.wg.Done()
		m.runEventLoop()
	}()
	go func() {
		defer m.wg.Done()
		m.runMetricsLoop()
	}()
}

func (m *TrayMonitor) Stop() {
	if m.cancel != nil {
		m.cancel()
	}
	m.wg.Wait()
}

func (m *TrayMonitor) SetMode(mode string) {
	m.mu.Lock()
	changed := m.mode != mode
	m.mode = mode
	m.mu.Unlock()
	if changed && (mode == TrayStatusTextQuota || mode == TrayStatusTextToday) {
		m.triggerMetricsRefresh()
	}
}

func (m *TrayMonitor) SetKeepAwakeMode(mode string) {
	ctx, cancel := context.WithTimeout(m.ctx, 5*time.Second)
	defer cancel()
	payload, err := json.Marshal(model.KeepAwakeSettings{Mode: model.KeepAwakeMode(mode)})
	if err != nil {
		return
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, m.origin+"/api/settings/keep-awake", bytes.NewReader(payload))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	if m.token != "" {
		req.Header.Set("Authorization", "Bearer "+m.token)
	}
	res, err := m.client.Do(req)
	if err != nil {
		return
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return
	}
	var updated model.KeepAwakeSettings
	if json.NewDecoder(res.Body).Decode(&updated) != nil {
		return
	}
	m.applyKeepAwake(updated)
}

func (m *TrayMonitor) refreshKeepAwake() {
	var cfg model.KeepAwakeSettings
	if err := m.fetchJSON(m.ctx, "/api/settings/keep-awake", &cfg); err != nil {
		return
	}
	m.applyKeepAwake(cfg)
}

func (m *TrayMonitor) applyKeepAwake(cfg model.KeepAwakeSettings) {
	m.mu.Lock()
	m.keepAwake = cfg
	summary, changed := m.recomputeCountsLocked()
	m.mu.Unlock()
	if changed && m.onSummary != nil {
		m.onSummary(summary)
	}
}

func (m *TrayMonitor) triggerMetricsRefresh() {
	if m.refreshTrig == nil {
		return
	}
	select {
	case m.refreshTrig <- struct{}{}:
	default:
	}
}

func (m *TrayMonitor) triggerAttentionSummaryRefresh() {
	if m.summaryTrig == nil {
		return
	}
	select {
	case m.summaryTrig <- struct{}{}:
	default:
	}
}

func (m *TrayMonitor) triggerKeepAwakeRefresh() {
	if m.keepAwakeTrig == nil {
		return
	}
	select {
	case m.keepAwakeTrig <- struct{}{}:
	default:
	}
}

func (m *TrayMonitor) authedRequest(ctx context.Context, path string) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, m.origin+path, nil)
	if err != nil {
		return nil, err
	}
	if m.token != "" {
		req.Header.Set("Authorization", "Bearer "+m.token)
	}
	return req, nil
}

func (m *TrayMonitor) fetchJSON(ctx context.Context, path string, dst any) error {
	req, err := m.authedRequest(ctx, path)
	if err != nil {
		return err
	}
	res, err := m.client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("GET %s: status %d", path, res.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(res.Body, 16<<20)).Decode(dst)
}

func (m *TrayMonitor) runEventLoop() {
	backoff := time.Second
	for {
		if m.ctx.Err() != nil {
			return
		}
		cursor, err := m.syncOverview()
		if err != nil {
			if !sleepContext(m.ctx, backoff) {
				return
			}
			backoff = min(backoff*2, 15*time.Second)
			continue
		}
		backoff = time.Second
		if err := m.streamEvents(cursor); err != nil && m.ctx.Err() == nil {
			if !sleepContext(m.ctx, backoff) {
				return
			}
			backoff = min(backoff*2, 15*time.Second)
		}
	}
}

func (m *TrayMonitor) syncOverview() (int64, error) {
	var ov model.Overview
	if err := m.fetchJSON(m.ctx, "/api/overview?scope=local&toolOutput=lazy", &ov); err != nil {
		return 0, err
	}
	m.applyOverview(ov)
	m.triggerAttentionSummaryRefresh()
	return ov.Cursor, nil
}

func (m *TrayMonitor) refreshAttentionSummary() {
	var summary model.AttentionSummary
	if err := m.fetchJSON(m.ctx, "/api/attention/summary", &summary); err != nil {
		return
	}
	m.mu.Lock()
	m.hasUnifiedSummary = true
	m.unifiedPending = summary.Counts.TotalPending
	m.unifiedRunning = summary.Counts.RunningCount
	m.offlineHostCount = summary.Counts.OfflineHostCount
	next, changed := m.recomputeCountsLocked()
	m.mu.Unlock()
	if changed && m.onSummary != nil {
		m.onSummary(next)
	}
}

func (m *TrayMonitor) applyOverview(ov model.Overview) {
	m.mu.Lock()
	clear(m.agents)
	for _, a := range ov.Agents {
		m.agents[a.ID] = a.Name
	}
	clear(m.conversations)
	for _, c := range ov.Conversations {
		m.conversations[c.ID] = c
	}
	clear(m.runs)
	for _, r := range ov.Runs {
		m.runs[r.ID] = r
	}
	clear(m.requests)
	for _, req := range ov.Requests {
		if req.Status == "pending" {
			m.requests[req.ID] = req
		}
	}
	m.delegationVis = string(ov.DelegationSettings.Visibility)
	m.keepAwake = ov.KeepAwakeSettings
	if !m.seeded {
		for _, req := range ov.Requests {
			if req.Status == "pending" {
				m.seenNotices[req.ID] = struct{}{}
			}
		}
		for _, r := range ov.Runs {
			if r.Status == "completed" || r.Status == "failed" {
				m.seenNotices[r.ID] = struct{}{}
			} else if r.Status == "unknown" {
				m.seenNotices[r.ID+":unknown"] = struct{}{}
			}
		}
		m.seeded = true
	}
	summary, changed := m.recomputeCountsLocked()
	m.mu.Unlock()
	if changed && m.onSummary != nil {
		m.onSummary(summary)
	}
}

func (m *TrayMonitor) streamEvents(after int64) error {
	streamClient := &http.Client{}
	path := fmt.Sprintf("/api/events?scope=local&toolOutput=lazy&live=0&after=%d", after)
	req, err := m.authedRequest(m.ctx, path)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "text/event-stream")
	res, err := streamClient.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("SSE status %d", res.StatusCode)
	}

	reader := bufio.NewReaderSize(res.Body, 64*1024)
	var eventName string
	var dataLines []string

	var (
		debounceMu    sync.Mutex
		debounceTimer *time.Timer
		pendingEmit   bool
	)
	flushDebounced := func() {
		debounceMu.Lock()
		shouldEmit := pendingEmit
		pendingEmit = false
		debounceMu.Unlock()
		if !shouldEmit || m.ctx.Err() != nil || m.onSummary == nil {
			return
		}
		m.mu.Lock()
		latest := m.summary
		m.mu.Unlock()
		m.onSummary(latest)
	}
	defer func() {
		debounceMu.Lock()
		if debounceTimer != nil {
			debounceTimer.Stop()
		}
		debounceMu.Unlock()
	}()
	scheduleEmit := func() {
		debounceMu.Lock()
		pendingEmit = true
		if debounceTimer == nil {
			debounceTimer = time.AfterFunc(150*time.Millisecond, flushDebounced)
		} else {
			debounceTimer.Reset(150 * time.Millisecond)
		}
		debounceMu.Unlock()
	}

	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			flushDebounced()
			return err
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			if len(dataLines) > 0 {
				payload := strings.Join(dataLines, "\n")
				evType := eventName
				eventName = ""
				dataLines = dataLines[:0]
				if evType == "run-progress" {
					continue
				}
				if evType == "reset" {
					flushDebounced()
					return nil
				}
				var ev model.Event
				if json.Unmarshal([]byte(payload), &ev) == nil {
					if _, changed, notice := m.applyEvent(ev); changed || notice != nil {
						if changed {
							scheduleEmit()
						}
						if notice != nil && m.onNotice != nil {
							m.onNotice(*notice)
						}
					}
				}
			} else {
				eventName = ""
			}
			continue
		}
		if strings.HasPrefix(line, ":") {
			continue
		}
		if v, ok := strings.CutPrefix(line, "event:"); ok {
			eventName = strings.TrimSpace(v)
		} else if v, ok := strings.CutPrefix(line, "data:"); ok {
			dataLines = append(dataLines, strings.TrimSpace(v))
		}
	}
}

func (m *TrayMonitor) applyEvent(ev model.Event) (TrayStatusSummary, bool, *TrayNotice) {
	if ev.Type == "progress" || ev.Type == "run-progress" {
		return TrayStatusSummary{}, false, nil
	}
	if ev.Type == "keep-awake-settings" {
		m.triggerKeepAwakeRefresh()
		return TrayStatusSummary{}, false, nil
	}
	switch ev.Type {
	case "run", "request", "script-decision", "pr-alert", "session-pr", "automation-runs", "automations", "issues", "work-items", "cloud-devices":
		m.triggerAttentionSummaryRefresh()
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	if ev.Conversation != nil && ev.Conversation.ID != "" {
		m.conversations[ev.Conversation.ID] = *ev.Conversation
	}
	if ev.ReadSequence > 0 && ev.SessionID != "" {
		if conv, ok := m.conversations[ev.SessionID]; ok && ev.ReadSequence > conv.ReadSequence {
			conv.ReadSequence = ev.ReadSequence
			m.conversations[ev.SessionID] = conv
		}
	}
	if ev.Run != nil && ev.Run.ID != "" {
		if isActiveTrayRunStatus(ev.Run.Status) {
			m.runs[ev.Run.ID] = *ev.Run
		} else {
			delete(m.runs, ev.Run.ID)
		}
		if ev.Run.Status == "completed" || ev.Run.Status == "failed" {
			if m.mode == TrayStatusTextQuota || m.mode == TrayStatusTextToday {
				m.triggerMetricsRefresh()
			}
		}
	}
	if ev.Request != nil && ev.Request.ID != "" {
		if ev.Request.Status == "pending" {
			m.requests[ev.Request.ID] = *ev.Request
		} else {
			delete(m.requests, ev.Request.ID)
		}
	}

	notice := m.extractNoticeLocked(ev)
	summary, changed := m.recomputeCountsLocked()
	return summary, changed, notice
}

func (m *TrayMonitor) extractNoticeLocked(ev model.Event) *TrayNotice {
	conv := ev.Conversation
	if conv == nil && ev.SessionID != "" {
		if existing, ok := m.conversations[ev.SessionID]; ok {
			conv = &existing
		}
	}
	if conv == nil {
		return nil
	}
	var id, runID, kind string
	switch {
	case ev.Type == "request" && ev.Request != nil && ev.Request.Status == "pending":
		id = ev.Request.ID
		runID = ev.Request.RunID
		if ev.Request.Kind == "approval" {
			kind = "approval"
		} else {
			kind = "input"
		}
	case ev.Type == "run" && ev.Run != nil && !ev.Run.Superseded:
		r := ev.Run
		alreadyRead := r.UnreadSequence > 0 && (conv.ReadSequence >= r.UnreadSequence || slices.ContainsFunc(conv.ReadAhead, func(rg model.ReadRange) bool {
			return rg.After < r.UnreadSequence && r.UnreadSequence <= rg.Through
		}))
		switch {
		case !r.Quiet && !r.CustomNotified && !r.AutoWakeReceipt && !alreadyRead && r.Status == "completed":
			id, runID, kind = r.ID, r.ID, "completed"
		case !r.QuietFailure && !r.AutoWakeReceipt && r.Status == "failed":
			id, runID, kind = r.ID, r.ID, "failed"
		case r.Quiet && r.Status == "unknown":
			id, runID, kind = r.ID+":unknown", r.ID, "unknown"
		default:
			return nil
		}
	default:
		return nil
	}
	if id == "" {
		return nil
	}
	if _, seen := m.seenNotices[id]; seen {
		return nil
	}
	if len(m.seenNotices) > 2000 {
		clear(m.seenNotices)
	}
	m.seenNotices[id] = struct{}{}

	topicID := ""
	if conv.Kind == "topic" {
		topicID = conv.ID
	}
	return &TrayNotice{
		ID:        id,
		Kind:      kind,
		AgentName: m.agents[conv.AgentID],
		Target: NotificationTarget{
			Kind:    "chat",
			ChatID:  conv.ChatID,
			TopicID: topicID,
			RunID:   runID,
		},
	}
}

func isActiveTrayRunStatus(status string) bool {
	switch status {
	case "starting", "running", "waiting_user", "cancelling", "unknown":
		return true
	default:
		return false
	}
}

func (m *TrayMonitor) recomputeCountsLocked() (TrayStatusSummary, bool) {
	pending := 0
	for _, req := range m.requests {
		if req.Status == "pending" {
			pending++
		}
	}
	showDelegations := m.delegationVis == "running"
	runningSessions := make(map[string]struct{})
	for _, run := range m.runs {
		if !isActiveTrayRunStatus(run.Status) {
			continue
		}
		if run.Quiet && run.Status != "waiting_user" && run.Status != "unknown" {
			if !(showDelegations && run.LocalDelegation) {
				continue
			}
		}
		key := run.SessionID
		if key == "" {
			key = run.ID
		}
		runningSessions[key] = struct{}{}
	}
	unread := 0
	for _, conv := range m.conversations {
		if !conv.BackgroundOnly && conv.UnreadSequence > conv.ReadSequence {
			unread++
		}
	}

	next := m.summary
	if m.hasUnifiedSummary {
		next.PendingCount = m.unifiedPending
		next.RunningCount = m.unifiedRunning
		next.OfflineHostCount = m.offlineHostCount
	} else {
		next.PendingCount = pending
		next.RunningCount = len(runningSessions)
		next.OfflineHostCount = 0
	}
	next.UnreadCount = unread
	next.KeepAwakeMode = string(m.keepAwake.Mode)
	next.KeepAwakeActive = m.keepAwake.Active
	next.KeepAwakeReason = m.keepAwake.Reason
	changed := !m.hasEmitted || next != m.summary
	m.summary = next
	m.hasEmitted = true
	return next, changed
}

func (m *TrayMonitor) refreshModeMetrics() {
	m.mu.Lock()
	mode := m.mode
	m.mu.Unlock()
	if mode == TrayStatusTextQuota {
		m.refreshQuota()
	} else if mode == TrayStatusTextToday {
		m.refreshTodayStats()
	}
}

func (m *TrayMonitor) runMetricsLoop() {
	metricsInterval := m.metricsInterval
	if metricsInterval <= 0 {
		metricsInterval = 2 * time.Minute
	}
	summaryInterval := m.summaryInterval
	if summaryInterval <= 0 {
		summaryInterval = 20 * time.Second
	}
	ticker := time.NewTicker(metricsInterval)
	summaryTicker := time.NewTicker(summaryInterval)
	defer ticker.Stop()
	defer summaryTicker.Stop()

	m.refreshModeMetrics()

	for {
		select {
		case <-m.ctx.Done():
			return
		case <-summaryTicker.C:
			m.refreshAttentionSummary()
		case <-m.summaryTrig:
			m.refreshAttentionSummary()
		case <-m.keepAwakeTrig:
			m.refreshKeepAwake()
		case <-ticker.C:
			m.refreshModeMetrics()
		case <-m.refreshTrig:
			m.refreshModeMetrics()
		}
	}
}

func (m *TrayMonitor) refreshQuota() {
	var providers []model.ProviderInfo
	if err := m.fetchJSON(m.ctx, "/api/providers", &providers); err != nil {
		return
	}
	lowest := -1
	now := time.Now()
	seen := make(map[string]struct{})
	for _, p := range providers {
		if !p.Available || !p.Installed || !p.ReportsUsage {
			continue
		}
		profileKey := p.Type + "|" + p.Path + "|" + p.ConfigPath
		if _, ok := seen[profileKey]; ok {
			continue
		}
		seen[profileKey] = struct{}{}
		var usage model.ProviderUsage
		path := "/api/providers/" + url.PathEscape(p.ID) + "/usage"
		if err := m.fetchJSON(m.ctx, path, &usage); err != nil {
			continue
		}
		for _, w := range usage.Windows {
			if w.ResetsAt != "" {
				if ts, err := time.Parse(time.RFC3339, w.ResetsAt); err == nil && !ts.After(now) {
					continue
				}
			}
			rem := int(math.Round(100 - w.UsedPercent))
			rem = max(0, min(100, rem))
			if lowest < 0 || rem < lowest {
				lowest = rem
			}
		}
	}
	m.mu.Lock()
	changed := m.summary.LowestQuotaPercent != lowest
	m.summary.LowestQuotaPercent = lowest
	summary := m.summary
	m.mu.Unlock()
	if changed && m.onSummary != nil {
		m.onSummary(summary)
	}
}

func (m *TrayMonitor) refreshTodayStats() {
	tz := localTimeZoneName()
	path := "/api/stats/local/summary"
	if tz != "" {
		path += "?tz=" + url.QueryEscape(tz)
	}
	var summary model.LocalStatsQuickSummary
	if err := m.fetchJSON(m.ctx, path, &summary); err != nil {
		return
	}
	m.mu.Lock()
	changed := m.summary.TodayCostUSD != summary.Today.CostUsd || m.summary.TodayTokens != summary.Today.Tokens
	m.summary.TodayCostUSD = summary.Today.CostUsd
	m.summary.TodayTokens = summary.Today.Tokens
	out := m.summary
	m.mu.Unlock()
	if changed && m.onSummary != nil {
		m.onSummary(out)
	}
}

func localTimeZoneName() string {
	loc := time.Now().Location().String()
	if loc != "" && loc != "Local" {
		return loc
	}
	return ""
}

func sleepContext(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
