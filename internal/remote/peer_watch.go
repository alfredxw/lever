package remote

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"time"

	"lever/internal/eventstream"
	"lever/internal/model"
	"lever/internal/realtime"
	"lever/internal/workspace"
)

type peerWorkspaceWatchKey struct {
	scope   model.SharedScope
	channel string
}

type peerWorkspaceWatchEntry struct {
	count  int
	cancel context.CancelFunc
	closed bool
	unsubs []func()
}

type remoteWorkspaceWatchEntry struct {
	count  int
	cancel context.CancelFunc
}

func (h *Host) peerAgentVisible(ctx context.Context, scope model.SharedScope, agentID string) bool {
	if agentID == "" {
		return false
	}
	var exists bool
	err := h.App.Store.ReadDB().QueryRowContext(
		ctx,
		"SELECT EXISTS(SELECT 1 FROM peer_agents WHERE hub=? AND space=? AND agent_id=?)",
		scope.HubID, scope.SpaceID, agentID,
	).Scan(&exists)
	return err == nil && exists
}

func (h *Host) peerSessionVisible(ctx context.Context, scope model.SharedScope, sessionID string) bool {
	if sessionID == "" {
		return true
	}
	var exists bool
	err := h.App.Store.ReadDB().QueryRowContext(
		ctx,
		"SELECT EXISTS(SELECT 1 FROM peer_chats v JOIN sessions s USING(chat_id) WHERE v.hub=? AND v.space=? AND s.id=?)",
		scope.HubID, scope.SpaceID, sessionID,
	).Scan(&exists)
	return err == nil && exists
}

func (h *Host) peerWorkspaceWatchAllowed(ctx context.Context, scope model.SharedScope, spec string) bool {
	agentID, sessionID, _, ok := realtime.ParseWorkspaceWatchSpec(spec)
	if !ok {
		return false
	}
	if !h.peerAgentVisible(ctx, scope, agentID) {
		return false
	}
	if sessionID != "" && !h.peerSessionVisible(ctx, scope, sessionID) {
		return false
	}
	return true
}

func (h *Host) subscribePeerWorkspaceRoots(
	ctx context.Context,
	agentID, sessionID, workingCopyID string,
	emit func(workspace.WorkspaceChangeEvent),
) ([]func(), bool) {
	resolveCtx, resolveCancel := context.WithTimeout(ctx, 5*time.Second)
	dirs, release, err := h.App.UseScope(resolveCtx, agentID, sessionID, workingCopyID, false)
	resolveCancel()
	if err != nil {
		return nil, false
	}
	roots := slices.Clone(dirs.Roots)
	release()

	dataDir, err := workspace.Canonical(h.App.Store.Dir)
	if err != nil {
		return nil, false
	}
	unsubs := make([]func(), 0, len(roots))
	for _, root := range roots {
		if !workspace.PeerAllowsRoot(root.Path, dataDir) {
			continue
		}
		rootPath := root.Path
		unsub := workspace.DefaultWatcher.Subscribe(
			rootPath,
			workspace.WatchOptions{
				RootID: root.ID,
				Filter: func(relPath string) bool {
					return !workspace.IsSensitivePeerPath(relPath) && workspace.PeerAllowsPath(rootPath, relPath, dataDir)
				},
			},
			emit,
		)
		unsubs = append(unsubs, unsub)
	}
	return unsubs, true
}

func (h *Host) onPeerWorkspaceSubscribe(scope model.SharedScope, broker *realtime.Broker, channel string) {
	if h == nil || broker == nil {
		return
	}
	nodeID, spec, isLocal, ok := realtime.ParseWorkspaceChannel(channel)
	if !ok || isLocal || nodeID != h.App.Store.DeviceID {
		return
	}
	agentID, sessionID, workingCopyID, ok := realtime.ParseWorkspaceWatchSpec(spec)
	if !ok {
		return
	}
	key := peerWorkspaceWatchKey{scope: scope, channel: channel}
	h.wsWatchMu.Lock()
	if h.wsWatchClosed {
		h.wsWatchMu.Unlock()
		return
	}
	if h.peerWSWatches == nil {
		h.peerWSWatches = make(map[peerWorkspaceWatchKey]*peerWorkspaceWatchEntry)
	}
	if existing, found := h.peerWSWatches[key]; found {
		existing.count++
		h.wsWatchMu.Unlock()
		return
	}
	parentCtx := h.ctx
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	ctx, cancel := context.WithCancel(parentCtx)
	entry := &peerWorkspaceWatchEntry{count: 1, cancel: cancel}
	h.peerWSWatches[key] = entry
	h.wsWatchMu.Unlock()

	go func() {
		unsubs, ok := h.subscribePeerWorkspaceRoots(ctx, agentID, sessionID, workingCopyID, func(ev workspace.WorkspaceChangeEvent) {
			if ctx.Err() != nil {
				return
			}
			_, _ = broker.PublishNoHistory(channel, ev)
		})
		if !ok {
			return
		}
		h.wsWatchMu.Lock()
		stillActive := !h.wsWatchClosed && h.peerWSWatches[key] == entry && !entry.closed
		if stillActive {
			entry.unsubs = unsubs
		}
		h.wsWatchMu.Unlock()
		if !stillActive {
			for _, u := range unsubs {
				u()
			}
		}
	}()
}

func (h *Host) onPeerWorkspaceUnsubscribe(scope model.SharedScope, channel string) {
	if h == nil {
		return
	}
	if _, _, isLocal, ok := realtime.ParseWorkspaceChannel(channel); !ok || isLocal {
		return
	}
	key := peerWorkspaceWatchKey{scope: scope, channel: channel}
	h.wsWatchMu.Lock()
	entry := h.peerWSWatches[key]
	if entry == nil {
		h.wsWatchMu.Unlock()
		return
	}
	entry.count--
	if entry.count > 0 {
		h.wsWatchMu.Unlock()
		return
	}
	delete(h.peerWSWatches, key)
	entry.closed = true
	cancel := entry.cancel
	unsubs := entry.unsubs
	entry.unsubs = nil
	h.wsWatchMu.Unlock()

	cancel()
	for _, u := range unsubs {
		u()
	}
}

func (h *Host) releasePeerWorkspaceScope(scope model.SharedScope) {
	if h == nil {
		return
	}
	h.wsWatchMu.Lock()
	var removed []*peerWorkspaceWatchEntry
	for key, entry := range h.peerWSWatches {
		if key.scope != scope {
			continue
		}
		entry.closed = true
		removed = append(removed, entry)
		delete(h.peerWSWatches, key)
	}
	h.wsWatchMu.Unlock()
	for _, entry := range removed {
		entry.cancel()
		for _, u := range entry.unsubs {
			u()
		}
	}
}

// watchWorkspace serves an on-demand SSE stream of workspace file and Git
// invalidation events for remote controllers (such as Desktop following a
// paired remote node via router.Open).
func (q *peerRequest) watchWorkspace(w http.ResponseWriter, r *http.Request) (any, error) {
	ctx := r.Context()
	agentID := r.PathValue("id")
	query := r.URL.Query()
	sessionID := query.Get("sessionId")
	workingCopyID := query.Get("workingCopyId")
	if sessionID != "" {
		if _, err := q.target(ctx, "session", sessionID); err != nil {
			return nil, err
		}
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return nil, nil
	}
	_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})

	events := make(chan workspace.WorkspaceChangeEvent, 32)
	unsubs, ok := q.host.subscribePeerWorkspaceRoots(ctx, agentID, sessionID, workingCopyID, func(ev workspace.WorkspaceChangeEvent) {
		select {
		case events <- ev:
		default:
			// Drop individual burst frames when congested and emit a single overflow marker.
			select {
			case <-events:
			default:
			}
			select {
			case events <- workspace.WorkspaceChangeEvent{
				Type:      "workspace-changed",
				RootID:    ev.RootID,
				Overflow:  true,
				GitStatus: true,
				GitRefs:   true,
			}:
			default:
			}
		}
	})
	if !ok {
		return nil, http.ErrAbortHandler
	}
	defer func() {
		for _, u := range unsubs {
			u()
		}
	}()

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(": ok\n\n"))
	flusher.Flush()

	ping := time.NewTicker(25 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil, nil
		case <-ping.C:
			if _, err := w.Write([]byte(": ping\n\n")); err != nil {
				return nil, nil
			}
			flusher.Flush()
		case ev := <-events:
			raw, err := json.Marshal(ev)
			if err != nil {
				continue
			}
			if _, err := w.Write([]byte("event: workspace-changed\ndata: ")); err != nil {
				return nil, nil
			}
			if _, err := w.Write(raw); err != nil {
				return nil, nil
			}
			if _, err := w.Write([]byte("\n\n")); err != nil {
				return nil, nil
			}
			flusher.Flush()
		}
	}
}

// WatchRemoteWorkspace opens an on-demand SSE workspace watch stream to a
// followed remote peer node and republishes events onto Desktop's local
// Centrifuge channel (`node:<nodeId>:ws:<spec>`).
func (h *Host) WatchRemoteWorkspace(nodeID, spec, channel string) {
	if h == nil || nodeID == "" || spec == "" || channel == "" {
		return
	}
	agentID, sessionID, workingCopyID, ok := realtime.ParseWorkspaceWatchSpec(spec)
	if !ok {
		return
	}
	h.wsWatchMu.Lock()
	if h.wsWatchClosed {
		h.wsWatchMu.Unlock()
		return
	}
	if h.remoteWSWatches == nil {
		h.remoteWSWatches = make(map[string]*remoteWorkspaceWatchEntry)
	}
	if existing, found := h.remoteWSWatches[channel]; found {
		existing.count++
		h.wsWatchMu.Unlock()
		return
	}
	parentCtx := h.ctx
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	ctx, cancel := context.WithCancel(parentCtx)
	h.remoteWSWatches[channel] = &remoteWorkspaceWatchEntry{count: 1, cancel: cancel}
	h.wsWatchMu.Unlock()

	h.wg.Add(1)
	go func() {
		defer h.wg.Done()
		h.runRemoteWorkspaceWatch(ctx, nodeID, agentID, sessionID, workingCopyID, channel)
	}()
}

// UnwatchRemoteWorkspace decrements the reference count for a forwarded remote
// workspace watch channel and tears down the upstream stream when unused.
func (h *Host) UnwatchRemoteWorkspace(channel string) {
	if h == nil || channel == "" {
		return
	}
	h.wsWatchMu.Lock()
	entry := h.remoteWSWatches[channel]
	if entry == nil {
		h.wsWatchMu.Unlock()
		return
	}
	entry.count--
	if entry.count > 0 {
		h.wsWatchMu.Unlock()
		return
	}
	delete(h.remoteWSWatches, channel)
	cancel := entry.cancel
	h.wsWatchMu.Unlock()
	cancel()
}

func (h *Host) runRemoteWorkspaceWatch(ctx context.Context, nodeID, agentID, sessionID, workingCopyID, channel string) {
	q := url.Values{}
	if sessionID != "" {
		q.Set("sessionId", sessionID)
	}
	if workingCopyID != "" {
		q.Set("workingCopyId", workingCopyID)
	}
	path := "/agents/" + url.PathEscape(agentID) + "/watch"
	if encoded := q.Encode(); encoded != "" {
		path += "?" + encoded
	}

	backoff := time.Second
	hadStream := false
	for ctx.Err() == nil {
		h.nodesMu.RLock()
		node := h.nodes[nodeID]
		h.nodesMu.RUnlock()
		if node == nil || node.router == nil {
			if !sleepCtx(ctx, backoff) {
				return
			}
			backoff = min(backoff*2, 15*time.Second)
			continue
		}

		started := time.Now()
		resp, err := node.router.Open(ctx, http.MethodGet, path, nil, nil)
		if err != nil {
			if !sleepCtx(ctx, backoff) {
				return
			}
			backoff = min(backoff*2, 15*time.Second)
			continue
		}
		if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusMethodNotAllowed {
			_ = resp.Body.Close()
			if broker := h.getLocalRealtimeBroker(); broker != nil {
				_, _ = broker.PublishNoHistory(channel, workspace.WorkspaceChangeEvent{
					Type:     "workspace-changed",
					Degraded: true,
				})
			}
			return
		}
		if resp.StatusCode != http.StatusOK {
			_ = resp.Body.Close()
			if !sleepCtx(ctx, backoff) {
				return
			}
			backoff = min(backoff*2, 15*time.Second)
			continue
		}
		if hadStream {
			if broker := h.getLocalRealtimeBroker(); broker != nil {
				_, _ = broker.PublishNoHistory(channel, workspace.WorkspaceChangeEvent{
					Type:      "workspace-changed",
					Overflow:  true,
					GitStatus: true,
					GitRefs:   true,
				})
			}
		}
		hadStream = true
		backoff = time.Second
		_ = eventstream.Consume(ctx, resp.Body, func(rec eventstream.Record) error {
			if len(rec.Data) == 0 {
				return ctx.Err()
			}
			var ev workspace.WorkspaceChangeEvent
			if json.Unmarshal(rec.Data, &ev) == nil && ev.Type != "" {
				if broker := h.getLocalRealtimeBroker(); broker != nil {
					_, _ = broker.PublishNoHistory(channel, ev)
				}
			}
			return ctx.Err()
		})
		_ = resp.Body.Close()
		if time.Since(started) < time.Second {
			if !sleepCtx(ctx, backoff) {
				return
			}
			backoff = min(backoff*2, 15*time.Second)
		}
	}
}

func (h *Host) closeWorkspaceWatches() {
	if h == nil {
		return
	}
	h.wsWatchMu.Lock()
	h.wsWatchClosed = true
	peerEntries := make([]*peerWorkspaceWatchEntry, 0, len(h.peerWSWatches))
	for k, e := range h.peerWSWatches {
		e.closed = true
		peerEntries = append(peerEntries, e)
		delete(h.peerWSWatches, k)
	}
	remoteCancels := make([]context.CancelFunc, 0, len(h.remoteWSWatches))
	for k, e := range h.remoteWSWatches {
		remoteCancels = append(remoteCancels, e.cancel)
		delete(h.remoteWSWatches, k)
	}
	h.wsWatchMu.Unlock()

	for _, e := range peerEntries {
		e.cancel()
		for _, u := range e.unsubs {
			u()
		}
	}
	for _, cancel := range remoteCancels {
		cancel()
	}
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}
