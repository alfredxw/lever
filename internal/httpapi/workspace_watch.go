package httpapi

import (
	"context"
	"slices"
	"sync"
	"time"

	"lever/internal/realtime"
	"lever/internal/workspace"
)

type localWorkspaceWatchEntry struct {
	count  int
	cancel context.CancelFunc
	closed bool
	unsubs []func()
}

type workspaceWatchManager struct {
	server  *Server
	mu      sync.Mutex
	entries map[string]*localWorkspaceWatchEntry
	closed  bool
}

func newWorkspaceWatchManager(s *Server) *workspaceWatchManager {
	return &workspaceWatchManager{
		server:  s,
		entries: make(map[string]*localWorkspaceWatchEntry),
	}
}

func (m *workspaceWatchManager) onSubscribe(channel string) {
	if m == nil {
		return
	}
	nodeID, spec, isLocal, ok := realtime.ParseWorkspaceChannel(channel)
	if !ok {
		return
	}
	if !isLocal {
		if m.server != nil && m.server.Remote != nil {
			if nodeID == m.server.App.Store.DeviceID {
				m.subscribeLocal(channel, spec)
				return
			}
			m.server.Remote.WatchRemoteWorkspace(nodeID, spec, channel)
		}
		return
	}
	m.subscribeLocal(channel, spec)
}

func (m *workspaceWatchManager) onUnsubscribe(channel string) {
	if m == nil {
		return
	}
	nodeID, _, isLocal, ok := realtime.ParseWorkspaceChannel(channel)
	if !ok {
		return
	}
	if !isLocal {
		if m.server != nil && m.server.Remote != nil {
			if nodeID == m.server.App.Store.DeviceID {
				m.unsubscribeLocal(channel)
				return
			}
			m.server.Remote.UnwatchRemoteWorkspace(channel)
		}
		return
	}
	m.unsubscribeLocal(channel)
}

func (m *workspaceWatchManager) subscribeLocal(channel, spec string) {
	agentID, sessionID, workingCopyID, ok := realtime.ParseWorkspaceWatchSpec(spec)
	if !ok {
		return
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	if existing, found := m.entries[channel]; found {
		existing.count++
		m.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(m.server.App.Context())
	entry := &localWorkspaceWatchEntry{count: 1, cancel: cancel}
	m.entries[channel] = entry
	m.mu.Unlock()

	go func() {
		resolveCtx, resolveCancel := context.WithTimeout(ctx, 5*time.Second)
		scope, release, err := m.server.App.UseScope(resolveCtx, agentID, sessionID, workingCopyID, false)
		resolveCancel()
		if err != nil {
			return
		}
		roots := slices.Clone(scope.Roots)
		release()

		if ctx.Err() != nil {
			return
		}
		broker := m.server.Realtime
		if broker == nil {
			return
		}
		unsubs := make([]func(), 0, len(roots))
		for _, root := range roots {
			unsub := workspace.DefaultWatcher.Subscribe(
				root.Path,
				workspace.WatchOptions{RootID: root.ID},
				func(ev workspace.WorkspaceChangeEvent) {
					if ctx.Err() != nil {
						return
					}
					_, _ = broker.PublishNoHistory(channel, ev)
				},
			)
			unsubs = append(unsubs, unsub)
		}
		m.mu.Lock()
		stillActive := !m.closed && m.entries[channel] == entry && !entry.closed
		if stillActive {
			entry.unsubs = unsubs
		}
		m.mu.Unlock()
		if !stillActive {
			for _, u := range unsubs {
				u()
			}
		}
	}()
}

func (m *workspaceWatchManager) unsubscribeLocal(channel string) {
	m.mu.Lock()
	entry := m.entries[channel]
	if entry == nil {
		m.mu.Unlock()
		return
	}
	entry.count--
	if entry.count > 0 {
		m.mu.Unlock()
		return
	}
	delete(m.entries, channel)
	entry.closed = true
	cancel := entry.cancel
	unsubs := entry.unsubs
	entry.unsubs = nil
	m.mu.Unlock()

	cancel()
	for _, u := range unsubs {
		u()
	}
}

func (m *workspaceWatchManager) close() {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.closed = true
	entries := make([]*localWorkspaceWatchEntry, 0, len(m.entries))
	for ch, entry := range m.entries {
		entry.closed = true
		entries = append(entries, entry)
		delete(m.entries, ch)
	}
	m.mu.Unlock()
	for _, entry := range entries {
		entry.cancel()
		for _, u := range entry.unsubs {
			u()
		}
	}
}
