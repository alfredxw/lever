// Package terminal owns interactive shells independently of their viewers.
package terminal

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/charmbracelet/x/xpty"

	"lever/internal/device"
)

const (
	reconnectGrace      = 30 * time.Second
	defaultShellIdleTTL = 30 * time.Minute
	ptyExitDrainTimeout = 200 * time.Millisecond
)

var wrapPTY = func(p xpty.Pty) xpty.Pty { return p }

var ErrBusy = errors.New("terminal already has a connected viewer")

// Key separates workspace, setup, and provider terminals.
type Key struct {
	Agent, Conversation, Worktree, Provider, ID string
}

// AttachOptions configures a single viewer attachment to a terminal session.
type AttachOptions struct {
	Start      bool
	ClientID   string
	ClientType string // "desktop" (default) or "mobile"
	Mode       string // "control" (default) or "observe"
	AfterSeq   int64  // >0 requests incremental replay after this frame sequence
	Generation string // session generation matching AfterSeq
}

// Summary describes an active or recently exited interactive shell session.
type Summary struct {
	ID          string `json:"id"`
	AgentID     string `json:"agentId"`
	SessionID   string `json:"sessionId,omitempty"`
	Cwd         string `json:"cwd"`
	Cols        int    `json:"cols"`
	Rows        int    `json:"rows"`
	Status       string `json:"status"`
	ExitCode     *int   `json:"exitCode,omitempty"`
	LastCommand  string `json:"lastCommand,omitempty"`
	LastExitCode *int   `json:"lastExitCode,omitempty"`
	ViewerCount  int    `json:"viewerCount"`
	CreatedAt   string `json:"createdAt"`
	UpdatedAt   string `json:"updatedAt"`
}

func normalizeMode(mode string) string {
	if mode == "observe" {
		return "observe"
	}
	return "control"
}

func normalizeClientType(kind string) string {
	if kind == "mobile" {
		return "mobile"
	}
	return "desktop"
}

// Manager's zero value is ready to use.
type Manager struct {
	mu        sync.Mutex
	sessions  map[Key]*Session
	closed    bool
	ended     map[Key]time.Time
	grace     time.Duration // zero uses reconnectGrace
	shellIdle time.Duration // zero uses defaultShellIdleTTL
	genSeq    atomic.Uint64
}

func (m *Manager) reconnectGrace() time.Duration {
	if m.grace > 0 {
		return m.grace
	}
	return reconnectGrace
}

func (m *Manager) shellIdleGrace() time.Duration {
	if m.shellIdle > 0 {
		return m.shellIdle
	}
	return defaultShellIdleTTL
}

func (m *Manager) nextGeneration() string {
	return strconv.FormatUint(m.genSeq.Add(1), 36)
}

// Attach reuses an existing PTY, or starts one when explicitly requested.
// lease transfers ownership of the Scope lease only on a successful start.
func (m *Manager) Attach(key Key, cwd string, cols, rows int, start bool, lease func()) (*Session, *Viewer, bool, error) {
	return m.AttachWithOptions(key, cwd, cols, rows, AttachOptions{Start: start}, lease)
}

// AttachWithOptions attaches a viewer (supporting multiple concurrent viewers,
// seamless same-clientId replacement, observe/control modes, and incremental
// sequence resume) or starts an interactive shell when opts.Start is true.
func (m *Manager) AttachWithOptions(key Key, cwd string, cols, rows int, opts AttachOptions, lease func()) (*Session, *Viewer, bool, error) {
	opts.Mode = normalizeMode(opts.Mode)
	opts.ClientType = normalizeClientType(opts.ClientType)

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil, nil, false, errors.New("terminal service is shutting down")
	}
	if s := m.sessions[key]; s != nil {
		select {
		case <-s.Closing:
			return nil, nil, false, ErrBusy
		default:
		}
		if key.Worktree == "" && s.cmd.Dir != cwd {
			return nil, nil, false, errors.New("terminal working directory has changed")
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if opts.ClientID != "" {
			for old := range s.viewers {
				if old.clientID == opts.ClientID {
					delete(s.viewers, old)
					if s.controller == old {
						s.controller = nil
					}
					old.kick()
				}
			}
		}
		if s.expiry != nil {
			s.expiry.Stop()
			s.expiry = nil
		}
		s.expiryGen++
		viewer := s.attachLocked(opts, Size{Cols: cols, Rows: rows})
		if viewer.mode == "control" {
			s.claimControlLocked(viewer, false)
		}
		return s, viewer, false, nil
	}
	if !opts.Start || time.Now().Before(m.ended[key]) {
		return nil, nil, false, nil
	}
	s, err := m.startLocked(key, shellCommand(), cwd, cols, rows, lease, true)
	if err != nil {
		return nil, nil, false, err
	}
	s.mu.Lock()
	viewer := s.attachLocked(opts, Size{Cols: cols, Rows: rows})
	if viewer.mode == "control" {
		s.controller = viewer
	}
	s.mu.Unlock()
	go s.readOutput(func() { m.onSessionExit(key, s) })
	go s.writeInput()
	return s, viewer, true, nil
}

// List returns active and recently exited interactive shells for an Agent
// (optionally narrowed to a specific conversation/session ID).
func (m *Manager) List(agentID, sessionID string) []Summary {
	m.mu.Lock()
	type entry struct {
		key Key
		s   *Session
	}
	items := make([]entry, 0, len(m.sessions))
	for k, s := range m.sessions {
		if k.Provider != "" || k.Worktree != "" {
			continue
		}
		if agentID != "" && k.Agent != agentID {
			continue
		}
		if sessionID != "" && k.Conversation != sessionID {
			continue
		}
		select {
		case <-s.Closing:
			continue
		default:
		}
		items = append(items, entry{key: k, s: s})
	}
	m.mu.Unlock()

	out := make([]Summary, 0, len(items))
	for _, it := range items {
		it.s.mu.Lock()
		status := "running"
		var exitCode *int
		if it.s.exited {
			status = "exited"
			if it.s.cmd.ProcessState != nil {
				code := it.s.cmd.ProcessState.ExitCode()
				exitCode = &code
			}
		}
		out = append(out, Summary{
			ID:          it.key.ID,
			AgentID:     it.key.Agent,
			SessionID:   it.key.Conversation,
			Cwd:         it.s.cmd.Dir,
			Cols:        it.s.size.Cols,
			Rows:        it.s.size.Rows,
			Status:       status,
			ExitCode:     exitCode,
			LastCommand:  it.s.osc.lastCommand,
			LastExitCode: cloneIntPtr(it.s.osc.lastExitCode),
			ViewerCount:  len(it.s.viewers),
			CreatedAt:   it.s.createdAt.UTC().Format(time.RFC3339Nano),
			UpdatedAt:   it.s.updatedAt.UTC().Format(time.RFC3339Nano),
		})
		it.s.mu.Unlock()
	}
	slices.SortFunc(out, func(a, b Summary) int {
		if a.CreatedAt != b.CreatedAt {
			return strings.Compare(a.CreatedAt, b.CreatedAt)
		}
		return strings.Compare(a.ID, b.ID)
	})
	return out
}

// Knows reports both live sessions and recent attempts that were closed.
func (m *Manager) Knows(key Key) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.sessions[key] != nil || time.Now().Before(m.ended[key])
}

// StartCommand runs a setup command to completion even without an attached
// viewer, only starting the cleanup timer after the process exits and detaches.
func (m *Manager) StartCommand(key Key, command, cwd string, lease func()) (bool, error) {
	return m.startProcess(key, setupCommand(command), cwd, lease, true)
}

func (m *Manager) StartProcess(key Key, cmd *exec.Cmd, cwd string, lease func()) (bool, error) {
	return m.startProcess(key, cmd, cwd, lease, false)
}

func (m *Manager) startProcess(key Key, cmd *exec.Cmd, cwd string, lease func(), runToExit bool) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return false, errors.New("terminal service is shutting down")
	}
	if m.sessions[key] != nil || time.Now().Before(m.ended[key]) {
		return false, nil
	}
	s, err := m.startLocked(key, cmd, cwd, 80, 16, lease, false)
	if err != nil {
		return false, err
	}
	s.runToExit = runToExit
	if !runToExit {
		s.expiryGen++
		gen := s.expiryGen
		s.expiry = time.AfterFunc(m.reconnectGrace(), func() { m.expire(key, s, gen) })
	}
	go s.readOutput(func() { m.onSessionExit(key, s) })
	go s.writeInput()
	return true, nil
}

func (m *Manager) onSessionExit(key Key, s *Session) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.sessions[key] != s {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.viewers) > 0 {
		return
	}
	select {
	case <-s.Closing:
		return
	default:
	}
	// Replace any long shell idle timer with the short post-exit grace period.
	if s.expiry != nil {
		s.expiry.Stop()
		s.expiry = nil
	}
	s.expiryGen++
	gen := s.expiryGen
	s.expiry = time.AfterFunc(m.reconnectGrace(), func() { m.expire(key, s, gen) })
}

func (m *Manager) startLocked(key Key, cmd *exec.Cmd, cwd string, cols, rows int, lease func(), shell bool) (*Session, error) {
	if len(m.sessions) >= 32 {
		return nil, errors.New("close an existing terminal before opening another")
	}
	s, err := newSession(cmd, cwd, cols, rows, lease, m.nextGeneration(), shell)
	if err != nil {
		return nil, err
	}
	if m.sessions == nil {
		m.sessions = make(map[Key]*Session)
	}
	m.sessions[key] = s
	return s, nil
}

func (m *Manager) Detach(key Key, s *Session, viewer *Viewer) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.sessions[key] != s {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.viewers[viewer]; !ok {
		return
	}
	delete(s.viewers, viewer)
	s.releaseControllerLocked(viewer)
	s.signalLocked()
	if len(s.viewers) > 0 {
		return
	}
	select {
	case <-s.Closing:
		return
	default:
	}
	if s.runToExit && !s.exited {
		return
	}
	grace := m.reconnectGrace()
	if s.shell && !s.exited {
		grace = m.shellIdleGrace()
	}
	if s.expiry != nil {
		s.expiry.Stop()
	}
	s.expiryGen++
	gen := s.expiryGen
	s.expiry = time.AfterFunc(grace, func() { m.expire(key, s, gen) })
}

// Terminate explicitly closes a terminal and tombstones its key for
// reconnectGrace so concurrent reconnects cannot accidentally reopen it.
func (m *Manager) Terminate(key Key) { m.terminate(key, nil, 0, true) }

func (m *Manager) expire(key Key, expected *Session, gen uint64) {
	m.terminate(key, expected, gen, false)
}

func (m *Manager) terminate(key Key, expected *Session, expectedGen uint64, tombstone bool) {
	m.mu.Lock()
	s := m.sessions[key]
	if expected != nil {
		if s != expected {
			m.mu.Unlock()
			return
		}
		s.mu.Lock()
		stale := len(s.viewers) > 0 || s.expiry == nil || s.expiryGen != expectedGen
		s.mu.Unlock()
		if stale {
			m.mu.Unlock()
			return
		}
	}
	if tombstone {
		// An explicit close may beat the first WebSocket to the manager.
		if m.ended == nil {
			m.ended = make(map[Key]time.Time)
		}
		now := time.Now()
		for k, until := range m.ended {
			if !now.Before(until) {
				delete(m.ended, k)
			}
		}
		m.ended[key] = now.Add(m.reconnectGrace())
	}
	if s == nil {
		m.mu.Unlock()
		return
	}
	// Keep the entry reserved while stopping it. Shutdown can still wait
	// for its cleanup, and a concurrent attach sees Closing.
	s.beginClose()
	m.mu.Unlock()
	s.close()
	m.mu.Lock()
	if m.sessions[key] == s {
		delete(m.sessions, key)
	}
	m.mu.Unlock()
}

func (m *Manager) Close() {
	m.mu.Lock()
	m.closed = true
	sessions := make([]*Session, 0, len(m.sessions))
	for _, s := range m.sessions {
		s.beginClose()
		sessions = append(sessions, s)
	}
	m.mu.Unlock()
	var waiting sync.WaitGroup
	for _, s := range sessions {
		waiting.Go(s.close)
	}
	waiting.Wait()
	m.mu.Lock()
	clear(m.sessions)
	m.mu.Unlock()
}

type Session struct {
	xpty.Pty
	done       chan struct{}
	readDone   chan struct{}
	settled    chan struct{}
	Closing    chan struct{}
	cmd        *exec.Cmd
	stop       func()
	release    func()
	generation string
	shell      bool
	runToExit  bool
	createdAt  time.Time
	closing    sync.Once
	once       sync.Once
	ptyOnce    sync.Once

	mu            sync.Mutex
	viewers       map[*Viewer]struct{}
	controller    *Viewer
	restoreSize   Size
	input         chan terminalWrite
	resizeCh      chan struct{}
	pendingResize *Size
	expiry        *time.Timer // guarded by Manager.mu
	expiryGen     uint64      // guarded by Manager.mu and Session.mu
	size          Size
	history       outputHistory
	osc           oscMetadata
	changed       chan struct{}
	updatedAt     time.Time
	exited        bool
}

func newSession(cmd *exec.Cmd, cwd string, cols, rows int, lease func(), generation string, shell bool) (*Session, error) {
	cmd.Dir = cwd
	cmd.Env = environment(cmd.Env)
	prepareCommand(cmd)
	p, err := xpty.NewPty(cols, rows)
	if err != nil {
		return nil, err
	}
	if err = p.Start(cmd); err != nil {
		_ = p.Close()
		return nil, err
	}
	done := make(chan struct{})
	stop, err := ownPTY(p, cmd, done)
	if err != nil {
		_ = cmd.Process.Kill()
		_ = xpty.WaitProcess(context.Background(), cmd)
		_ = p.Close()
		return nil, err
	}
	p = wrapPTY(p)
	now := time.Now()
	s := &Session{
		Pty: p, cmd: cmd, stop: stop, done: done, readDone: make(chan struct{}), settled: make(chan struct{}), release: lease,
		generation: generation, shell: shell, createdAt: now, updatedAt: now,
		Closing:  make(chan struct{}),
		changed:  make(chan struct{}),
		viewers:  make(map[*Viewer]struct{}),
		input:    make(chan terminalWrite, 64),
		resizeCh: make(chan struct{}, 1),
		history:  outputHistory{first: 1, size: Size{cols, rows}},
		size:     Size{cols, rows},
	}
	go func() {
		_ = xpty.WaitProcess(context.Background(), cmd)
		close(s.done)
		finishPTY(s)
		// Wait briefly for buffered kernel PTY output to drain naturally, then
		// force-close the PTY so a daemonized child (setsid) holding the slave
		// FD cannot hang readOutput or leak the Session, FD, buffer, and slot.
		drain := time.NewTimer(ptyExitDrainTimeout)
		select {
		case <-s.readDone:
			drain.Stop()
		case <-drain.C:
			s.closePTY()
			// Wait briefly for readOutput to observe EOF and mark exited.
			waitRead := time.NewTimer(time.Second)
			select {
			case <-s.readDone:
				waitRead.Stop()
			case <-waitRead.C:
			}
		}
		if s.release != nil {
			s.release()
		}
		close(s.settled)
	}()
	return s, nil
}

func (s *Session) ExitCode() int {
	<-s.settled
	if s.cmd.ProcessState == nil {
		return -1
	}
	return s.cmd.ProcessState.ExitCode()
}

func (s *Session) Directory() string { return s.cmd.Dir }

func (s *Session) ViewerCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.viewers)
}

func (s *Session) closePTY() { s.ptyOnce.Do(func() { closePTY(s.Pty) }) }

func (s *Session) beginClose() {
	if s.expiry != nil {
		s.expiry.Stop()
		s.expiry = nil
	}
	s.closing.Do(func() { close(s.Closing) })
}

func (s *Session) close() {
	s.once.Do(func() {
		s.stop()
		s.closePTY()
		<-s.settled
	})
}

func ValidSize(cols, rows int) bool { return cols >= 2 && cols <= 500 && rows >= 1 && rows <= 300 }

func environment(base []string) []string {
	if base == nil {
		base = device.Environment()
	}
	base = device.StripControlPlaneEnv(base)
	var env []string
	for _, entry := range base {
		key, _, _ := strings.Cut(entry, "=")
		switch strings.ToUpper(key) {
		case "TERM", "COLORTERM", "TERM_PROGRAM", "NO_COLOR", "FORCE_COLOR", "CLICOLOR", "CLICOLOR_FORCE",
			"TMUX", "TMUX_PANE", "STY", "WINDOW", "ZELLIJ", "ZELLIJ_SESSION_NAME", "ZELLIJ_PANE_ID",
			"ELECTRON_RUN_AS_NODE", "ELECTRON_RENDERER_PORT":
			continue
		}
		env = append(env, entry)
	}
	if os.Getenv("LANG") == "" {
		env = append(env, "LANG=en_US.UTF-8")
	}
	return append(env, "TERM=xterm-256color", "COLORTERM=truecolor", "TERM_PROGRAM=Lever")
}
