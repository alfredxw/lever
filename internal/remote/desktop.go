package remote

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"os"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"lever/internal/app"
	"lever/internal/device"
	"lever/internal/model"
	"lever/internal/multinode"
	p "lever/internal/remoteproto"
	"lever/internal/store"
)

// DesktopPolicy is deliberately separate from port exposure. In particular,
// enabling system login never grants workspace members access to 5900/3389.
type DesktopPolicy struct {
	Mode             string `json:"mode"`
	System           bool   `json:"system"`
	Audio            bool   `json:"audio"`
	LockOnDisconnect bool   `json:"lockOnDisconnect"`
	AllowPrivacy     bool   `json:"allowPrivacy"`
}

type desktopCapabilities struct {
	Screens          int  `json:"screens"`
	VirtualDisplay   bool `json:"virtualDisplay,omitempty"`
	PrivacySupported bool `json:"privacySupported,omitempty"`
	Capture          bool `json:"capture"`
	Input            bool `json:"input"`
	Locked           bool `json:"locked"`
}

type DesktopStatus struct {
	DesktopPolicy
	desktopCapabilities
	OS            string `json:"os"`
	Online        bool   `json:"online"`
	Busy          bool   `json:"busy"`
	Device        string `json:"device,omitempty"`
	SystemPort    int    `json:"systemPort,omitempty"`
	SystemReady   bool   `json:"systemReady"`
	ResumeDesktop bool   `json:"resumeDesktop,omitempty"`
}

type desktopPreparation struct {
	device  string
	scope   model.SharedScope
	expires time.Time
	ice     []desktopICE
}

type desktopBridge struct {
	systemPort int // Fixed at host startup, never supplied by a controller.
	prepared   map[string]desktopPreparation
	forwards   multinode.MobilePortForwarder
	mu         sync.Mutex
	policy     DesktopPolicy
	shell      *desktopShell
	active     *desktopSession
}

type desktopShell struct {
	caps   desktopCapabilities
	send   chan desktopMessage
	cancel context.CancelFunc
}

type desktopSession struct {
	id, name      string
	systemReady   bool
	startedLocked bool
	frames        bool
	readOnly      bool
	stream        *desktopStream
	nextICE       time.Time
	actor         peerActor
	answer        chan desktopMessage
	ctx           context.Context
	cancel        context.CancelFunc
}

type desktopCandidate struct {
	Candidate string  `json:"candidate"`
	Mid       *string `json:"sdpMid,omitempty"`
	Line      *uint16 `json:"sdpMLineIndex,omitempty"`
	Fragment  *string `json:"usernameFragment,omitempty"`
}

type desktopMessage struct {
	Frames     bool                 `json:"frames,omitempty"`
	Channel    string               `json:"channel,omitempty"`
	Candidates []desktopCandidate   `json:"candidates,omitempty"`
	Type       string               `json:"type"`
	ID         string               `json:"id,omitempty"`
	Device     string               `json:"device,omitempty"`
	SDP        string               `json:"sdp,omitempty"`
	Error      string               `json:"error,omitempty"`
	Policy     *DesktopPolicy       `json:"policy,omitempty"`
	Caps       *desktopCapabilities `json:"caps,omitempty"`
	ICE        []desktopICE         `json:"iceServers,omitempty"`
}

type desktopICE struct {
	URLs       []string `json:"urls"`
	Username   string   `json:"username,omitempty"`
	Credential string   `json:"credential,omitempty"`
}

func (h *Host) loadDesktopPolicy() {
	var raw string
	var policy DesktopPolicy
	if h.App.Store.ReadDB().QueryRow("SELECT value FROM settings WHERE key='remote_desktop'").Scan(&raw) != nil || json.Unmarshal([]byte(raw), &policy) != nil || !policy.valid() {
		policy = DesktopPolicy{Mode: "off"}
	}
	h.desktop.policy = policy
	h.desktop.systemPort = systemDesktopPort()
}

func (p DesktopPolicy) valid() bool {
	switch p.Mode {
	case "off":
		return !p.Audio && !p.System && !p.LockOnDisconnect && !p.AllowPrivacy
	case "view":
		return !p.System && !p.LockOnDisconnect && !p.AllowPrivacy
	case "control":
		return true
	default:
		return false
	}
}

func (h *Host) SetDesktopPolicy(ctx context.Context, policy DesktopPolicy) error {
	if !policy.valid() {
		return &app.Error{Status: 400, Message: "Invalid remote desktop policy"}
	}
	b := &h.desktop
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := h.App.Store.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "INSERT INTO settings(key,value) VALUES('remote_desktop',?) ON CONFLICT(key) DO UPDATE SET value=excluded.value", store.JSON(policy))
		return err
	}); err != nil {
		return err
	}
	if policy != b.policy {
		b.stopLocked("stop")
		clear(b.prepared)
		b.policy = policy
	}
	b.sendLocked(desktopMessage{Type: "configure", Policy: &policy})
	return nil
}

const macScreenSharingPort = 5900

func systemDesktopPort() int {
	switch runtime.GOOS {
	case "darwin":
		return macScreenSharingPort
	case "windows":
		return 3389
	}
	return 0
}

func systemDesktopReady(ctx context.Context, port int) bool {
	if port == 0 || device.IsInternalPort(port) {
		return false
	}
	if port == macScreenSharingPort {
		return device.ProbeVNCPort(ctx, port)
	}
	_, ok := device.ResolveListeningLoopbackHost(ctx, port, "")
	return ok
}

func (h *Host) DesktopStatus(ctx context.Context) DesktopStatus {
	return h.desktopStatus(ctx, nil)
}

func (h *Host) desktopStatus(ctx context.Context, viewer *peerActor) DesktopStatus {
	b := &h.desktop
	b.mu.Lock()
	st := DesktopStatus{DesktopPolicy: b.policy, OS: runtime.GOOS, Online: b.shell != nil, Busy: b.active != nil}
	if b.active != nil {
		st.Device = b.active.name
		st.SystemReady = b.active.systemReady
	}
	if b.shell != nil {
		st.desktopCapabilities = b.shell.caps
	}
	// Screen Sharing can be authenticated while the console is still
	// locked. Only hand back a login that started at this Mac's lock screen.
	if s := b.active; s != nil && viewer != nil && s.startedLocked && s.systemReady &&
		b.systemPort == macScreenSharingPort && st.Online && !st.Locked && st.Capture && st.System {
		st.ResumeDesktop = s.sameController(*viewer)
	}
	b.mu.Unlock()
	if port := b.systemPort; st.System && port != 0 {
		st.SystemPort = port
		// Never open a second socket to probe a login service already in
		// use. Some servers accept only one authentication at a time.
		if !st.Busy {
			st.SystemReady = systemDesktopReady(ctx, port)
		}
	}
	return st
}

func (h *Host) StopDesktop() {
	b := &h.desktop
	b.mu.Lock()
	defer b.mu.Unlock()
	b.stopLocked("stop")
}

func (b *desktopBridge) sendLocked(m desktopMessage) {
	if b.shell == nil {
		return
	}
	select {
	case b.shell.send <- m:
	default:
		// A wedged shell must lose its entire lease, never just a stop message.
		b.shell.cancel()
	}
}

func (b *desktopBridge) stopLocked(reason string) {
	if s := b.active; s != nil {
		b.active = nil
		s.cancel()
		b.sendLocked(desktopMessage{Type: reason, ID: s.id})
	}
}

func (b *desktopBridge) end(s *desktopSession) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if s == b.active {
		b.stopLocked("stop")
	}
}

// DesktopShell is registered only on the authenticated loopback server.
// The application renderer's browser cookie is insufficient to register.
func (h *Host) DesktopShell(w http.ResponseWriter, r *http.Request) {
	auth := r.Header.Get("Authorization")
	if r.Header.Get("Origin") != "" || !strings.HasPrefix(auth, "Bearer ") || strings.TrimSpace(strings.TrimPrefix(auth, "Bearer ")) == "" {
		http.Error(w, "desktop process required", 403)
		return
	}
	clearPeerSocketDeadlines(w)
	if key := r.Header.Get("X-Lever-Desktop-Stream"); key != "" {
		h.desktop.connectStream(w, r, key)
		return
	}
	ws, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer ws.CloseNow()
	ws.SetReadLimit(128 << 10)
	ctx, cancel := context.WithCancel(h.ctx)
	defer cancel()
	shell := &desktopShell{send: make(chan desktopMessage, 16), cancel: cancel}
	b := &h.desktop
	b.mu.Lock()
	if b.shell != nil {
		b.mu.Unlock()
		return
	}
	b.shell = shell
	policy := b.policy
	b.sendLocked(desktopMessage{Type: "policy", Policy: &policy})
	b.mu.Unlock()
	defer func() {
		b.mu.Lock()
		b.shell = nil
		clear(b.prepared)
		b.stopLocked("stop")
		b.mu.Unlock()
	}()
	go func() {
		defer cancel()
		tick := time.NewTicker(5 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case m := <-shell.send:
				wc, done := context.WithTimeout(ctx, 3*time.Second)
				err := wsjson.Write(wc, ws, m)
				done()
				if err != nil {
					return
				}
			case <-tick.C:
				pc, done := context.WithTimeout(ctx, 3*time.Second)
				err := ws.Ping(pc)
				done()
				if err != nil {
					return
				}
			}
		}
	}()
	for {
		var m desktopMessage
		if wsjson.Read(ctx, ws, &m) != nil {
			return
		}
		b.mu.Lock()
		if m.Type == "status" && m.Caps != nil {
			shell.caps = *m.Caps
		}
		if s := b.active; s != nil && m.ID == s.id {
			switch m.Type {
			case "answer":
				select {
				case s.answer <- m:
				default:
				}
			case "stop":
				b.stopLocked("stop")
			}
		}
		b.mu.Unlock()
	}
}

// Require the key of the actual paired controller, including its local trust
// expiry. A delegated ingress, shared workspace or forwarded hub identity is
// not a grant to view the physical screen.
func (q *peerRequest) desktopController(ctx context.Context) (string, error) {
	a := q.actor
	if a.lan == nil || a.lan.Via != "" || a.draining || q.policy.level != p.AccessAdmin || !q.isDirectScope() || q.host.cloudDraining() {
		return "", os.ErrPermission
	}
	var name string
	err := q.host.App.Store.ReadDB().QueryRowContext(ctx, `SELECT name FROM remote_trusted_controllers
 WHERE hub=? AND space=? AND controller=? AND pub=? AND (expires_at=0 OR expires_at>?)`, a.scope.HubID, a.scope.SpaceID, a.device, a.lan.Controller.PublicKey, time.Now().Unix()).Scan(&name)
	if err != nil {
		return "", os.ErrPermission
	}
	if name == "" {
		name = a.device
	}
	return name, nil
}

func (q *peerRequest) desktopStatus(_ http.ResponseWriter, r *http.Request) (any, error) {
	if _, err := q.desktopController(r.Context()); err != nil {
		return nil, err
	}
	st := q.host.desktopStatus(r.Context(), &q.actor)
	st.Device = ""
	if q.policy.readOnly {
		if st.Mode == "control" {
			st.Mode = "view"
		}
		st.LockOnDisconnect = false
		st.AllowPrivacy, st.VirtualDisplay, st.PrivacySupported = false, false, false
		st.ResumeDesktop = false
		st.System, st.SystemReady, st.SystemPort, st.Input = false, false, 0, false
	}
	return st, nil
}

// Check before allocating relay credentials and again when the offer arrives.
func (b *desktopBridge) availableLocked(system, readOnly bool) error {
	if b.policy.Mode == "off" || (system && (!b.policy.System || readOnly || b.systemPort == 0)) {
		return os.ErrPermission
	}
	if b.shell == nil {
		return &app.Error{Status: 503, Message: "desktop_offline"}
	}
	if b.active != nil {
		return &app.Error{Status: 409, Message: "desktop_busy"}
	}
	if !system && b.shell.caps.Locked {
		return &app.Error{Status: 423, Message: "desktop_locked"}
	}
	if !system && !b.shell.caps.Capture {
		return &app.Error{Status: 403, Message: "desktop_capture"}
	}
	return nil
}

func (q *peerRequest) beginDesktop(ctx context.Context, msg desktopMessage) (*desktopSession, error) {
	name, err := q.desktopController(ctx)
	if err != nil {
		return nil, err
	}
	h := q.host
	b := &h.desktop
	b.mu.Lock()
	defer b.mu.Unlock()
	system := msg.Type == "system"
	if err := b.availableLocked(system, q.policy.readOnly); err != nil {
		return nil, err
	}
	if !system {
		prep, ok := b.prepared[msg.ID]
		if !ok || prep.scope != q.actor.scope || prep.device != q.actor.device || !time.Now().Before(prep.expires) {
			return nil, &app.Error{Status: 409, Message: "desktop_expired"}
		}
		delete(b.prepared, msg.ID)
		msg.ICE = prep.ice
		policy := b.policy
		if q.policy.readOnly {
			policy.Mode = "view"
			policy.System = false
			policy.LockOnDisconnect = false
			policy.AllowPrivacy = false
		}
		msg.Policy = &policy
	}
	lease, cancel := context.WithCancel(h.ctx)
	s := &desktopSession{id: p.NewID(), name: name, ctx: lease, cancel: cancel, actor: q.actor, readOnly: q.policy.readOnly, answer: make(chan desktopMessage, 1)}
	s.startedLocked = system && b.shell.caps.Locked
	b.active = s
	msg.ID, msg.Device = s.id, s.name
	b.sendLocked(msg)
	go q.watchDesktop(s)
	return s, nil
}

func (q *peerRequest) watchDesktop(s *desktopSession) {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	defer q.host.desktop.end(s)
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-tick.C:
			ctx, cancel := context.WithTimeout(s.ctx, time.Second)
			policy, err := q.host.peerPolicy(ctx, s.actor)
			_, trustErr := q.desktopController(ctx)
			cancel()
			if err != nil || trustErr != nil || policy.level != p.AccessAdmin || policy.readOnly != q.policy.readOnly {
				return
			}
		}
	}
}

func (q *peerRequest) desktopOffer(w http.ResponseWriter, r *http.Request) (any, error) {
	var offer struct {
		Frames     bool               `json:"frames"`
		ID         string             `json:"id"`
		SDP        string             `json:"sdp"`
		Candidates []desktopCandidate `json:"candidates"`
	}
	if err := peerBody(w, r, &offer); err != nil {
		return nil, err
	}
	if len(offer.Candidates) > 128 || len(store.JSON(offer)) > 96<<10 || (!strings.HasPrefix(offer.SDP, "v=0") && !(offer.Frames && offer.SDP == "")) {
		return nil, &app.Error{Status: 400, Message: "Invalid desktop offer"}
	}
	s, err := q.beginDesktop(r.Context(), desktopMessage{Type: "offer", ID: offer.ID, Frames: offer.Frames, SDP: offer.SDP, Candidates: offer.Candidates})
	if err != nil {
		return nil, err
	}
	answer, err := s.waitAnswer(r.Context())
	if err != nil || (answer.SDP == "" && !(offer.Frames && answer.Frames)) {
		q.host.desktop.end(s)
		if err == nil {
			err = &app.Error{Status: 409, Message: "desktop_capture"}
		}
		return nil, err
	}
	q.host.desktop.mu.Lock()
	s.frames = offer.Frames && answer.Frames
	q.host.desktop.mu.Unlock()
	return desktopMessage{Type: "answer", ID: s.id, Frames: s.frames, SDP: answer.SDP, Candidates: answer.Candidates}, nil
}

func (s *desktopSession) waitAnswer(ctx context.Context) (desktopMessage, error) {
	timeout := time.NewTimer(20 * time.Second)
	defer timeout.Stop()
	var answer desktopMessage
	select {
	case <-timeout.C:
		return answer, &app.Error{Status: 504, Message: "desktop_timeout"}
	case <-s.ctx.Done():
		return answer, &app.Error{Status: 409, Message: "desktop_stopped"}
	case <-ctx.Done():
		return answer, ctx.Err()
	case answer = <-s.answer:
		if answer.Error != "" {
			return answer, &app.Error{Status: 409, Message: "desktop_" + answer.Error}
		}
		if s.ctx.Err() != nil {
			return answer, &app.Error{Status: 409, Message: "desktop_stopped"}
		}
		return answer, nil
	}
}

func (s *desktopSession) sameController(actor peerActor) bool {
	return s.actor.device == actor.device && s.actor.scope == actor.scope &&
		s.actor.lan != nil && actor.lan != nil && bytes.Equal(s.actor.lan.Controller.PublicKey, actor.lan.Controller.PublicKey)
}

func (q *peerRequest) desktopClose(w http.ResponseWriter, r *http.Request) (any, error) {
	var input struct {
		ID string `json:"id"`
	}
	if err := peerBody(w, r, &input); err != nil {
		return nil, err
	}
	if _, err := q.desktopController(r.Context()); err != nil {
		return nil, err
	}
	b := &q.host.desktop
	b.mu.Lock()
	defer b.mu.Unlock()
	if s := b.active; s != nil && s.id == input.ID && s.sameController(q.actor) {
		b.stopLocked("disconnect")
	}
	return true, nil
}

func (q *peerRequest) desktopPrepare(_ http.ResponseWriter, r *http.Request) (any, error) {
	if _, err := q.desktopController(r.Context()); err != nil {
		return nil, err
	}
	b := &q.host.desktop
	b.mu.Lock()
	shell, policy := b.shell, b.policy
	err := b.availableLocked(false, q.policy.readOnly)
	b.mu.Unlock()
	if err != nil {
		return nil, err
	}
	ice := q.host.desktopICE(r.Context())
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.shell != shell || b.policy != policy {
		return nil, &app.Error{Status: 409, Message: "desktop_stopped"}
	}
	if err := b.availableLocked(false, q.policy.readOnly); err != nil {
		return nil, err
	}
	if b.prepared == nil {
		b.prepared = make(map[string]desktopPreparation)
	}
	now := time.Now()
	for id, prep := range b.prepared {
		if !now.Before(prep.expires) {
			delete(b.prepared, id)
		}
	}
	if len(b.prepared) >= 16 {
		return nil, &app.Error{Status: 429, Message: "desktop_busy"}
	}
	id := p.NewID()
	b.prepared[id] = desktopPreparation{device: q.actor.device, scope: q.actor.scope, expires: now.Add(time.Minute), ice: ice.host}
	// Only an authorized controller can request a private display.
	screens := shell.caps.Screens
	if policy.AllowPrivacy && policy.Mode == "control" && !q.policy.readOnly && shell.caps.Input && shell.caps.VirtualDisplay && shell.caps.PrivacySupported {
		screens++
	}
	return map[string]any{"id": id, "iceServers": ice.viewer, "screens": screens}, nil
}

// System login uses the OS service's own authentication. Neither the requested
// destination nor a password can be supplied through the signaling API.
func (q *peerRequest) desktopSystem(w http.ResponseWriter, r *http.Request) (any, error) {
	port := q.host.desktop.systemPort
	if !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") || r.Header.Get("Origin") != "" || port == 0 || device.IsInternalPort(port) {
		return nil, os.ErrPermission
	}
	s, err := q.beginDesktop(r.Context(), desktopMessage{Type: "system"})
	if err != nil {
		return nil, err
	}
	defer q.host.desktop.end(s)
	if !systemDesktopReady(s.ctx, port) {
		return nil, &app.Error{Status: 503, Message: "desktop_service"}
	}
	q.host.desktop.mu.Lock()
	s.systemReady = true
	q.host.desktop.mu.Unlock()
	if _, err := s.waitAnswer(r.Context()); err != nil {
		return nil, err
	}
	clearPeerSocketDeadlines(w)
	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{device.PortTunnelSubprotocolBinary}})
	if err != nil {
		return nil, nil
	}
	defer ws.CloseNow()
	_ = device.BridgeWebSocketToLoopback(s.ctx, ws, port)
	return nil, nil
}

func (h *Host) StartSystemForward(node string, port int) (multinode.PortForwardInfo, error) {
	h.nodesMu.RLock()
	defer h.nodesMu.RUnlock()
	n := h.nodes[node]
	if n == nil {
		return multinode.PortForwardInfo{}, os.ErrNotExist
	}
	return h.desktop.forwards.StartSystem(n.router, node, port)
}

func (h *Host) StopSystemForward(id string) { h.desktop.forwards.Stop(id) }

func (h *Host) SystemForwards() []multinode.PortForwardInfo { return h.desktop.forwards.List() }
