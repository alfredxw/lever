package realtime

import (
	"context"
	"strings"
	"time"

	"lever/internal/model"
	"lever/internal/store"
)

const (
	hydrateRetryDelay = 150 * time.Millisecond
	maxHydrateRetries = 5
	maxStoreRetryWait = time.Second
)

func storeRetryBackoff(attempt int) time.Duration {
	if attempt < 0 {
		attempt = 0
	}
	delay := hydrateRetryDelay << min(attempt, 3)
	if delay > maxStoreRetryWait {
		return maxStoreRetryWait
	}
	return delay
}

func waitRetryTimer(ctx context.Context, delay time.Duration, wake <-chan struct{}) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-wake:
		return true
	case <-timer.C:
		return true
	}
}

var worksEventSet = func() map[string]bool {
	out := map[string]bool{}
	for _, name := range strings.Split(store.WorksEventTypes, ",") {
		out[strings.Trim(name, "'")] = true
	}
	return out
}()

// IsWorksEvent reports whether an event type belongs to the Works / Automations stream.
func IsWorksEvent(eventType string) bool {
	return worksEventSet[eventType]
}

var remoteOverviewEventSet = map[string]bool{
	"agents":                  true,
	"projects":                true,
	"worktrees":               true,
	"provider-usage":          true,
	"providers":               true,
	"skills":                  true,
	"agent-skills":            true,
	"delegation-settings":     true,
	"permission-settings":     true,
	"change-actions-settings": true,
	"starred-models":          true,
	"peer-visibility":         true,
}

var remoteWorksExtraEventSet = map[string]bool{
	"script-decision":          true,
	"pr-alert":                 true,
	"agent-memory":             true,
	"mcp-servers":              true,
	"plugins":                  true,
	"auto-retry-settings":      true,
	"guardrail-settings":       true,
	"keep-awake-settings":      true,
	"terminal-settings":        true,
	"question-settings":        true,
	"text-generators":          true,
	"text-generation-settings": true,
}

// IsRemoteOverviewEvent reports whether a chat-less event is safe for AccessChat+
// subscribers on node:<id>:overview.
func IsRemoteOverviewEvent(eventType string) bool {
	return remoteOverviewEventSet[eventType]
}

// IsRemoteWorksEvent reports whether a chat-less event belongs strictly to
// node:<id>:works (requires AccessWorkspace+).
func IsRemoteWorksEvent(eventType string) bool {
	return worksEventSet[eventType] || remoteWorksExtraEventSet[eventType]
}

// BridgeOptions customizes how store events are projected onto Centrifuge channels.
type BridgeOptions struct {
	// NodeID selects channel naming: empty uses `local:*`, non-empty uses `node:<id>:*`.
	NodeID string
	// Visible optionally filters events (e.g. for remote peer scope enforcement).
	Visible func(*model.Event) (bool, error)
	// Project optionally mutates/sanitizes an event before publication.
	Project func(*model.Event)
}

// WatchStore reads committed SQLite events in strict sequence order and forwards
// 60ms coalesced latest-wins LiveText frames. It advances the replay cursor only
// after HydrateEvents succeeds; transient errors back off and retry, emitting a
// reset after repeated failures rather than silently dropping a batch.
func WatchStore(
	ctx context.Context,
	st *store.Store,
	hasListeners func() bool,
	onSkipped func(),
	onLive func(model.Event),
	onBatch func(events []model.Event, reset bool, cursor int64),
) {
	WatchStoreFrom(ctx, st, 0, false, hasListeners, onSkipped, onLive, onBatch)
}

// WatchStoreFrom behaves like WatchStore, except when hasInitialCursor is true
// it starts replaying directly from initialCursor instead of asynchronously
// sampling LatestEventSequence after the goroutine begins running.
func WatchStoreFrom(
	ctx context.Context,
	st *store.Store,
	initialCursor int64,
	hasInitialCursor bool,
	hasListeners func() bool,
	onSkipped func(),
	onLive func(model.Event),
	onBatch func(events []model.Event, reset bool, cursor int64),
) {
	if st == nil || onBatch == nil {
		return
	}
	cursor := initialCursor
	if !hasInitialCursor {
		for attempt := 0; ; attempt++ {
			var err error
			cursor, err = st.LatestEventSequence(ctx)
			if err == nil {
				break
			}
			if ctx.Err() != nil {
				return
			}
			if !waitRetryTimer(ctx, storeRetryBackoff(attempt), nil) {
				return
			}
		}
	}

	if onLive != nil {
		stopLive := st.LiveText.RegisterHook(func(e model.Event) {
			if ctx.Err() != nil || e.ChatID == "" || e.Progress == nil {
				return
			}
			if hasListeners != nil && !hasListeners() {
				return
			}
			e.Epoch = st.Epoch()
			onLive(e)
		})
		defer stopLive()
	}

	watch, unsubscribe := st.Subscribe()
	defer unsubscribe()

	hydrateFailures := 0
	replayFailures := 0
	for ctx.Err() == nil {
		page, err := st.ReplayPage(ctx, cursor)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			delay := storeRetryBackoff(replayFailures)
			replayFailures++
			if !waitRetryTimer(ctx, delay, watch) {
				return
			}
			continue
		}
		replayFailures = 0
		if hasListeners != nil && !hasListeners() {
			if (page.Reset || len(page.Events) > 0) && onSkipped != nil {
				onSkipped()
			}
			cursor = page.Cursor
			hydrateFailures = 0
			if page.Full {
				continue
			}
			select {
			case <-ctx.Done():
				return
			case <-watch:
				continue
			}
		}

		var hydrated []model.Event
		if len(page.Events) > 0 {
			hydrated, err = st.HydrateEvents(ctx, page.Events, true)
			if err != nil {
				if ctx.Err() != nil {
					return
				}
				hydrateFailures++
				if hydrateFailures < maxHydrateRetries {
					timer := time.NewTimer(hydrateRetryDelay)
					select {
					case <-ctx.Done():
						timer.Stop()
						return
					case <-timer.C:
						continue
					}
				}
				hydrateFailures = 0
				cursor = page.Cursor
				onBatch(nil, true, cursor)
				continue
			}
			for i := range hydrated {
				if hydrated[i].Run != nil {
					st.LiveText.Overlay(hydrated[i].Run)
				}
			}
		}
		hydrateFailures = 0
		cursor = page.Cursor
		if page.Reset || len(hydrated) > 0 {
			onBatch(hydrated, page.Reset, cursor)
		}
		if page.Full {
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-watch:
		}
	}
}

func clipOverviewRunes(s string, maxLen int) string {
	s = strings.TrimSpace(s)
	if maxLen <= 0 || s == "" {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= maxLen {
		return s
	}
	return string(runes[:maxLen-1]) + "…"
}

func overviewSignal(e model.Event) model.Event {
	out := model.Event{
		Type:                 e.Type,
		Sequence:             e.Sequence,
		Epoch:                e.Epoch,
		NodeID:               e.NodeID,
		AgentID:              e.AgentID,
		ChatID:               e.ChatID,
		SessionID:            e.SessionID,
		RunID:           e.RunID,
		RequestID:            e.RequestID,
		ReadSequence:         e.ReadSequence,
		ReadAt:               e.ReadAt,
		ManualUnreadSequence: e.ManualUnreadSequence,
		ReadAheadChanged:     e.ReadAheadChanged,
		ClearedSequence:      e.ClearedSequence,
		ClearedAt:       e.ClearedAt,
		Conversation:    e.Conversation,
		TaskNoteID:      e.TaskNoteID,
		TaskNoteVersion: e.TaskNoteVersion,
	}
	if e.ScriptNotification != nil {
		n := *e.ScriptNotification
		n.Title = clipOverviewRunes(n.Title, 240)
		n.Body = clipOverviewRunes(n.Body, 400)
		n.Badge = clipOverviewRunes(n.Badge, 48)
		if len(e.ScriptNotification.Meta) > 0 {
			limit := min(len(e.ScriptNotification.Meta), 4)
			meta := make([]string, 0, limit)
			for _, m := range e.ScriptNotification.Meta[:limit] {
				if clipped := clipOverviewRunes(m, 64); clipped != "" {
					meta = append(meta, clipped)
				}
			}
			n.Meta = meta
		} else {
			n.Meta = nil
		}
		if len(e.ScriptNotification.Actions) > 0 {
			limit := min(len(e.ScriptNotification.Actions), 6)
			actions := make([]model.NotificationAction, 0, limit)
			for _, a := range e.ScriptNotification.Actions[:limit] {
				actions = append(actions, model.NotificationAction{
					ID:    a.ID,
					Label: clipOverviewRunes(a.Label, 48),
					Style: a.Style,
				})
			}
			n.Actions = actions
		} else {
			n.Actions = nil
		}
		if p := e.ScriptNotification.Payload; p != nil {
			clippedPayload := &model.NotificationPayload{
				Label:    clipOverviewRunes(p.Label, 80),
				Editable: p.Editable,
			}
			// Only inline full payload text on :overview when short so clients
			// never submit a truncated draft; longer payloads hydrate via GET /runs/{id}.
			if len([]rune(p.Text)) <= 600 {
				clippedPayload.Text = p.Text
			}
			n.Payload = clippedPayload
		} else {
			n.Payload = nil
		}
		n.Acted = nil
		out.ScriptNotification = &n
	}
	if e.Run != nil && !e.Run.Superseded {
		out.RunStatus = e.Run.Status
		out.RunWaiting = len(e.Run.WaitingOn) > 0
		out.RunModelQueuePosition = e.Run.ModelQueuePosition
		out.RunCanPause = e.Run.CanPause
	}
	return out
}

// BridgeStore streams committed SQLite events (in strict sequence order) and
// 60ms coalesced latest-wins LiveText frames into broker until ctx is cancelled.
func BridgeStore(ctx context.Context, st *store.Store, broker *Broker, opts BridgeOptions) {
	if st == nil || broker == nil {
		return
	}
	overviewCh := LocalOverviewChannel
	worksCh := LocalWorksChannel
	chatCh := LocalChatChannel
	liveCh := LocalLiveChannel
	if opts.NodeID != "" {
		overviewCh = NodeOverviewChannel(opts.NodeID)
		worksCh = NodeWorksChannel(opts.NodeID)
		chatCh = func(chatID string) string { return NodeChatChannel(opts.NodeID, chatID) }
		liveCh = func(chatID string) string { return NodeLiveChannel(opts.NodeID, chatID) }
	}

	onLive := func(e model.Event) {
		if opts.NodeID != "" {
			e.NodeID = opts.NodeID
		}
		if opts.Visible != nil {
			ok, err := opts.Visible(&e)
			if err != nil || !ok {
				return
			}
		}
		if opts.Project != nil {
			opts.Project(&e)
		}
		_, _ = broker.Publish(liveCh(e.ChatID), e)
	}

	onBatch := func(events []model.Event, reset bool, cursor int64) {
		if reset {
			resetEv := model.Event{Type: "reset", Sequence: cursor, Epoch: st.Epoch(), NodeID: opts.NodeID}
			_, _ = broker.Publish(overviewCh, resetEv)
			_, _ = broker.Publish(worksCh, resetEv)
		}
		for _, e := range events {
			if opts.NodeID != "" {
				e.NodeID = opts.NodeID
			}
			if opts.Visible != nil {
				ok, err := opts.Visible(&e)
				if err != nil || !ok {
					continue
				}
			}
			if opts.Project != nil {
				opts.Project(&e)
			}
			if opts.NodeID != "" {
				RouteRemoteEvent(broker, opts.NodeID, e)
				continue
			}
			if e.Type == "session-runtime" {
				if e.ChatID != "" {
					_, _ = broker.Publish(chatCh(e.ChatID), e)
				}
				continue
			}
			if e.ChatID != "" {
				_, _ = broker.Publish(chatCh(e.ChatID), e)
				_, _ = broker.Publish(overviewCh, overviewSignal(e))
			} else {
				_, _ = broker.Publish(overviewCh, e)
			}
			if worksEventSet[e.Type] {
				_, _ = broker.Publish(worksCh, e)
			}
		}
	}

	WatchStore(ctx, st, nil, nil, onLive, onBatch)
}

// RouteRemoteEvent routes an already-hydrated, policy-filtered remote node event
// onto Centrifuge channels for nodeID with bounded recovery history.
func RouteRemoteEvent(broker *Broker, nodeID string, e model.Event) {
	RouteRemoteEventWithOptions(broker, nodeID, e, true)
}

// RouteRemoteEventTo invokes emit for each channel that a remote node event
// should be published to.
func RouteRemoteEventTo(nodeID string, e model.Event, emit func(channel string, ev model.Event, retainHistory bool)) {
	if nodeID == "" || emit == nil {
		return
	}
	e.NodeID = nodeID
	if e.Type == "run-progress" {
		if e.ChatID != "" {
			emit(NodeLiveChannel(nodeID, e.ChatID), e, false)
		}
		return
	}
	if e.Type == "reset" {
		emit(NodeOverviewChannel(nodeID), e, true)
		emit(NodeWorksChannel(nodeID), e, true)
		return
	}
	if e.Type == "provider-usage" || e.Type == "node-overview" {
		emit(NodeOverviewChannel(nodeID), e, false)
		return
	}
	if e.Type == "session-runtime" {
		if e.ChatID != "" {
			emit(NodeChatChannel(nodeID, e.ChatID), e, true)
		}
		return
	}
	if e.ChatID != "" {
		emit(NodeChatChannel(nodeID, e.ChatID), e, true)
		emit(NodeOverviewChannel(nodeID), overviewSignal(e), true)
		if worksEventSet[e.Type] || e.Type == "pr-alert" || e.Type == "session-pr" {
			emit(NodeWorksChannel(nodeID), e, true)
		}
		return
	}
	if remoteOverviewEventSet[e.Type] {
		emit(NodeOverviewChannel(nodeID), e, true)
		return
	}
	if IsRemoteWorksEvent(e.Type) {
		emit(NodeWorksChannel(nodeID), e, true)
	}
}

// RouteRemoteEventWithOptions routes a remote node event onto Centrifuge channels.
// Chat-less events are allowlisted strictly to Works events and delivered only on
// `node:<id>:works` so `AccessChat` subscribers on `:overview` never receive
// Works or admin-only events.
func RouteRemoteEventWithOptions(broker *Broker, nodeID string, e model.Event, retainHistory bool) {
	if broker == nil || nodeID == "" {
		return
	}
	RouteRemoteEventTo(nodeID, e, func(channel string, ev model.Event, retain bool) {
		if retainHistory && retain {
			_, _ = broker.Publish(channel, ev)
		} else {
			_, _ = broker.PublishNoHistory(channel, ev)
		}
	})
}
