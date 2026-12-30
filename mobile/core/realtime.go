package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	cgo "github.com/centrifugal/centrifuge-go"
	"lever/internal/realtime"
	p "lever/internal/remoteproto"
)

const (
	lanRealtimeMaxErrors     = 2
	relayRealtimeMaxErrors   = 4
	resumeChatReconcileLimit = 15 * time.Second
)

// realtimeConnTracker tracks in-flight dials and raw net.Conns owned by a
// single centrifuge-go client so teardown can preempt a stalled writeData
// (WriteTimeout=12s), WriteControl (1s), TLS closeNotify (5s), or handshake
// without waiting for transport mutexes.
type realtimeConnTracker struct {
	mu         sync.Mutex
	aborted    bool
	nextID     uint64
	conns      map[uint64]*trackedRealtimeConn
	dialCancel map[uint64]context.CancelFunc
}

func newRealtimeConnTracker() *realtimeConnTracker {
	return &realtimeConnTracker{
		conns:      make(map[uint64]*trackedRealtimeConn),
		dialCancel: make(map[uint64]context.CancelFunc),
	}
}

func (t *realtimeConnTracker) wrapDial(base func(context.Context, string, string) (net.Conn, error)) func(context.Context, string, string) (net.Conn, error) {
	if base == nil {
		base = (&net.Dialer{}).DialContext
	}
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		dctx, cancel := context.WithCancel(ctx)
		t.mu.Lock()
		if t.aborted {
			t.mu.Unlock()
			cancel()
			return nil, context.Canceled
		}
		t.nextID++
		dialID := t.nextID
		t.dialCancel[dialID] = cancel
		t.mu.Unlock()

		conn, err := base(dctx, network, addr)

		t.mu.Lock()
		delete(t.dialCancel, dialID)
		aborted := t.aborted
		var tracked *trackedRealtimeConn
		if err == nil && !aborted {
			t.nextID++
			connID := t.nextID
			tracked = &trackedRealtimeConn{Conn: conn, tracker: t, id: connID}
			t.conns[connID] = tracked
		}
		t.mu.Unlock()
		cancel()

		if err != nil {
			return nil, err
		}
		if aborted {
			_ = conn.SetDeadline(time.Now())
			_ = conn.Close()
			return nil, context.Canceled
		}
		return tracked, nil
	}
}

func (t *realtimeConnTracker) untrack(id uint64) {
	t.mu.Lock()
	delete(t.conns, id)
	t.mu.Unlock()
}

func (t *realtimeConnTracker) abort() {
	if t == nil {
		return
	}
	t.mu.Lock()
	if t.aborted {
		t.mu.Unlock()
		return
	}
	t.aborted = true
	cancels := make([]context.CancelFunc, 0, len(t.dialCancel))
	for _, fn := range t.dialCancel {
		cancels = append(cancels, fn)
	}
	clear(t.dialCancel)
	conns := make([]*trackedRealtimeConn, 0, len(t.conns))
	for _, tc := range t.conns {
		conns = append(conns, tc)
	}
	clear(t.conns)
	t.mu.Unlock()

	for _, fn := range cancels {
		fn()
	}
	now := time.Now()
	for _, tc := range conns {
		tc.abort(now)
	}
}

type trackedRealtimeConn struct {
	net.Conn
	tracker *realtimeConnTracker
	id      uint64
	once    sync.Once
}

func (c *trackedRealtimeConn) abort(now time.Time) {
	_ = c.Conn.SetDeadline(now)
	_ = c.Close()
}

func (c *trackedRealtimeConn) Close() error {
	var err error
	c.once.Do(func() {
		c.tracker.untrack(c.id)
		err = c.Conn.Close()
	})
	return err
}

type realtimeTeardown struct {
	cancel  context.CancelFunc
	tracker *realtimeConnTracker
	client  *cgo.Client
}

func (td realtimeTeardown) cancelContext() {
	if td.cancel != nil {
		td.cancel()
	}
}

func (td realtimeTeardown) abortAndClose() {
	if td.tracker != nil {
		td.tracker.abort()
	}
	if td.client != nil {
		td.client.Close()
	}
}

func (td realtimeTeardown) run() {
	td.cancelContext()
	td.abortAndClose()
}

func subscribeNodeOverviewPair(client *cgo.Client, c *core, nodeID string, isClosed func() bool, onOverviewSub func(cgo.SubscribedEvent)) []*cgo.Subscription {
	var created []*cgo.Subscription
	overviewCh := realtime.NodeOverviewChannel(nodeID)
	for _, ch := range []string{overviewCh, realtime.NodeWorksChannel(nodeID)} {
		isOverview := ch == overviewCh
		sub, err := client.NewSubscription(ch, cgo.SubscriptionConfig{
			Positioned:  true,
			Recoverable: true,
		})
		if err != nil {
			continue
		}
		sub.OnPublication(func(e cgo.PublicationEvent) {
			if isClosed != nil && isClosed() {
				return
			}
			if len(e.Data) > 0 {
				c.emit("node_event", string(e.Data))
			}
		})
		sub.OnSubscribed(func(e cgo.SubscribedEvent) {
			if isClosed != nil && isClosed() {
				return
			}
			if isOverview && onOverviewSub != nil {
				onOverviewSub(e)
				return
			}
			if e.WasRecovering && !e.Recovered {
				c.emit("refresh", "")
			}
		})
		_ = sub.Subscribe()
		created = append(created, sub)
	}
	return created
}

func subscribeChatPair(client *cgo.Client, c *core, nodeID, chatID string, isClosed func() bool, onChatSub func(cgo.SubscribedEvent)) []*cgo.Subscription {
	var created []*cgo.Subscription
	if chatSub, err := client.NewSubscription(realtime.NodeChatChannel(nodeID, chatID), cgo.SubscriptionConfig{
		Positioned:  true,
		Recoverable: true,
	}); err == nil {
		chatSub.OnPublication(func(e cgo.PublicationEvent) {
			if isClosed != nil && isClosed() {
				return
			}
			if len(e.Data) == 0 {
				return
			}
			if bytes.Contains(e.Data, []byte(`"reset"`)) {
				var check struct {
					Type string `json:"type"`
				}
				if json.Unmarshal(e.Data, &check) == nil && check.Type == "reset" {
					c.emit("chat_event", `{"nodeId":`+strconv.Quote(nodeID)+`,"chatId":`+strconv.Quote(chatID)+`,"event":{"type":"reset"}}`)
					return
				}
			}
			c.emit("chat_event", `{"nodeId":`+strconv.Quote(nodeID)+`,"chatId":`+strconv.Quote(chatID)+`,"event":`+string(e.Data)+`}`)
		})
		chatSub.OnSubscribed(func(e cgo.SubscribedEvent) {
			if isClosed != nil && isClosed() {
				return
			}
			if onChatSub != nil {
				onChatSub(e)
				return
			}
			if e.WasRecovering && !e.Recovered {
				c.emit("chat_event", `{"nodeId":`+strconv.Quote(nodeID)+`,"chatId":`+strconv.Quote(chatID)+`,"event":{"type":"reset"}}`)
			}
		})
		_ = chatSub.Subscribe()
		created = append(created, chatSub)
	}

	if liveSub, err := client.NewSubscription(realtime.NodeLiveChannel(nodeID, chatID)); err == nil {
		liveSub.OnPublication(func(e cgo.PublicationEvent) {
			if isClosed != nil && isClosed() {
				return
			}
			if len(e.Data) > 0 {
				c.emit("run_progress", `{"nodeId":`+strconv.Quote(nodeID)+`,"chatId":`+strconv.Quote(chatID)+`,"event":`+string(e.Data)+`}`)
			}
		})
		_ = liveSub.Subscribe()
		created = append(created, liveSub)
	}
	return created
}

func subscribeWorkspaceChannel(client *cgo.Client, c *core, nodeID, spec string, isClosed func() bool) *cgo.Subscription {
	if client == nil || nodeID == "" || spec == "" {
		return nil
	}
	sub, err := client.NewSubscription(realtime.NodeWorkspaceChannel(nodeID, spec))
	if err != nil {
		return nil
	}
	sub.OnPublication(func(e cgo.PublicationEvent) {
		if isClosed != nil && isClosed() {
			return
		}
		if len(e.Data) > 0 {
			c.emit("workspace_event", `{"nodeId":`+strconv.Quote(nodeID)+`,"spec":`+strconv.Quote(spec)+`,"event":`+string(e.Data)+`}`)
		}
	})
	_ = sub.Subscribe()
	return sub
}

// directPeerRealtime maintains a single Ed25519 TLS-pinned Centrifuge WebSocket
// directly to a Host's `/peer/v1/realtime` endpoint (over LAN or Blind Relay).
// It supervises address discovery, IP changes, Wi-Fi transitions, and
// multiplexing of overview, works, active chat, and ephemeral live frames on
// one socket.
type directPeerRealtime struct {
	core                       *core
	st                         p.ClientState
	nodeID                     string
	connected                  atomic.Bool
	viaRelay                   atomic.Bool
	reconcileFullRefreshOnSub  atomic.Bool
	reconcileOverviewOnSub     atomic.Bool
	reconcileChatOnSub         atomic.Bool
	reconcileChatUntilUnixNano atomic.Int64
	startedAtUnixNano          atomic.Int64
	closed                     atomic.Bool

	mu             sync.Mutex
	subMu          sync.Mutex
	client         *cgo.Client
	tracker        *realtimeConnTracker
	overviewActive bool
	overviewSubs   []*cgo.Subscription
	chatID         string
	chatSubs       []*cgo.Subscription
	workspaceSpec  string
	workspaceSub   *cgo.Subscription
	cancel         context.CancelFunc
	reconnect      chan struct{}
}

func (dr *directPeerRealtime) isClosed() bool {
	return dr == nil || dr.closed.Load()
}

func newDirectPeerRealtime(c *core, st p.ClientState, nodeID string) *directPeerRealtime {
	if nodeID == "" {
		nodeID = st.Membership.Hub.ID
	}
	return &directPeerRealtime{
		core:           c,
		st:             st,
		nodeID:         nodeID,
		overviewActive: true,
		reconnect:      make(chan struct{}, 1),
	}
}

// enableResumeReconcile closes the brief foreground-resume blind window where
// Swift/Kotlin's warm HTTP/2 refreshAll can finish before a newly recreated
// Centrifuge WebSocket finishes subscribing after watch(false) discarded its
// prior recovery offset.
func (dr *directPeerRealtime) enableResumeReconcile() {
	if dr == nil {
		return
	}
	dr.reconcileOverviewOnSub.Store(true)
	dr.reconcileChatOnSub.Store(true)
	dr.reconcileChatUntilUnixNano.Store(time.Now().Add(resumeChatReconcileLimit).UnixNano())
}

func (dr *directPeerRealtime) onOverviewSubscribed(e cgo.SubscribedEvent) {
	if dr.isClosed() {
		return
	}
	if e.WasRecovering && !e.Recovered {
		dr.reconcileFullRefreshOnSub.Store(false)
		dr.reconcileOverviewOnSub.Store(false)
		dr.core.emit("refresh", "")
		return
	}
	if dr.reconcileFullRefreshOnSub.Swap(false) {
		dr.reconcileOverviewOnSub.Store(false)
		dr.core.emit("refresh", "")
		return
	}
	if !e.WasRecovering && dr.reconcileOverviewOnSub.Swap(false) {
		dr.core.emit("node_event", `{"type":"sync","nodeId":`+strconv.Quote(dr.nodeID)+`}`)
	}
}

func (dr *directPeerRealtime) onChatSubscribed(chatID string, e cgo.SubscribedEvent) {
	if dr.isClosed() {
		return
	}
	dr.mu.Lock()
	current := dr.chatID
	dr.mu.Unlock()
	if current != chatID || dr.isClosed() {
		return
	}
	if e.WasRecovering && !e.Recovered {
		dr.reconcileChatOnSub.Store(false)
		dr.core.emit("chat_event", `{"nodeId":`+strconv.Quote(dr.nodeID)+`,"chatId":`+strconv.Quote(chatID)+`,"event":{"type":"reset"}}`)
		return
	}
	if !dr.reconcileChatOnSub.Swap(false) {
		return
	}
	until := dr.reconcileChatUntilUnixNano.Load()
	if until == 0 || time.Now().UnixNano() < until {
		dr.core.emit("chat_event", `{"nodeId":`+strconv.Quote(dr.nodeID)+`,"chatId":`+strconv.Quote(chatID)+`,"event":{"type":"reset"}}`)
	}
}

func (dr *directPeerRealtime) IsConnected() bool {
	return dr != nil && dr.connected.Load()
}

func (dr *directPeerRealtime) IsViaRelay() bool {
	return dr != nil && dr.viaRelay.Load()
}

func (dr *directPeerRealtime) SetOverviewActive(active bool) {
	dr.subMu.Lock()
	defer dr.subMu.Unlock()

	dr.mu.Lock()
	if dr.closed.Load() || dr.overviewActive == active {
		dr.mu.Unlock()
		return
	}
	dr.overviewActive = active
	client := dr.client
	var oldSubs []*cgo.Subscription
	needSubscribe := false
	if client != nil {
		if active {
			needSubscribe = len(dr.overviewSubs) == 0
		} else {
			oldSubs = dr.overviewSubs
			dr.overviewSubs = nil
		}
	}
	dr.mu.Unlock()

	if client == nil {
		return
	}
	if active {
		if !needSubscribe {
			return
		}
		subs := subscribeNodeOverviewPair(client, dr.core, dr.nodeID, dr.isClosed, dr.onOverviewSubscribed)
		dr.mu.Lock()
		keep := !dr.closed.Load() && dr.client == client && dr.overviewActive
		if keep {
			dr.overviewSubs = subs
		}
		dr.mu.Unlock()
		if !keep {
			for _, s := range subs {
				_ = s.Unsubscribe()
				_ = client.RemoveSubscription(s)
			}
		}
		return
	}
	for _, s := range oldSubs {
		_ = s.Unsubscribe()
		_ = client.RemoveSubscription(s)
	}
}

func (dr *directPeerRealtime) Start(parent context.Context) {
	ctx, cancel := context.WithCancel(parent)
	dr.startedAtUnixNano.Store(time.Now().UnixNano())
	dr.mu.Lock()
	if dr.closed.Load() {
		dr.mu.Unlock()
		cancel()
		return
	}
	dr.cancel = cancel
	dr.mu.Unlock()
	go dr.supervise(ctx)
}

func (dr *directPeerRealtime) Reconnect() {
	select {
	case dr.reconnect <- struct{}{}:
	default:
	}
}

// detach synchronously seals dr against further callbacks and claims its active
// cancel/tracker/client handles for lock-free teardown outside core.mu.
func (dr *directPeerRealtime) detach() (realtimeTeardown, bool) {
	if dr == nil {
		return realtimeTeardown{}, false
	}
	dr.mu.Lock()
	if dr.closed.Swap(true) {
		dr.mu.Unlock()
		return realtimeTeardown{}, false
	}
	dr.connected.Store(false)
	td := realtimeTeardown{
		cancel:  dr.cancel,
		tracker: dr.tracker,
		client:  dr.client,
	}
	dr.cancel = nil
	dr.tracker = nil
	dr.client = nil
	dr.overviewSubs = nil
	dr.chatSubs = nil
	dr.workspaceSub = nil
	dr.mu.Unlock()
	return td, true
}

func (dr *directPeerRealtime) Close() {
	if td, ok := dr.detach(); ok {
		td.run()
	}
}

func (dr *directPeerRealtime) WatchChat(chatID string) {
	dr.subMu.Lock()
	defer dr.subMu.Unlock()

	dr.mu.Lock()
	if dr.closed.Load() || dr.chatID == chatID {
		dr.mu.Unlock()
		return
	}
	dr.chatID = chatID
	client := dr.client
	oldSubs := dr.chatSubs
	dr.chatSubs = nil
	if client != nil && chatID != "" && dr.connected.Load() && !dr.overviewActive {
		// When the node overview channel is inactive, reconcile once on chat
		// subscription. When overviewSub is already live and connected, normal
		// chat switches already receive committed overview signals and initiate
		// their own single chat load without needing a synthetic second reset.
		dr.reconcileChatUntilUnixNano.Store(0)
		dr.reconcileChatOnSub.Store(true)
	}
	dr.mu.Unlock()

	if client == nil {
		return
	}
	for _, s := range oldSubs {
		_ = s.Unsubscribe()
		_ = client.RemoveSubscription(s)
	}
	if chatID == "" || dr.isClosed() {
		return
	}
	subs := subscribeChatPair(client, dr.core, dr.nodeID, chatID, dr.isClosed, func(e cgo.SubscribedEvent) {
		dr.onChatSubscribed(chatID, e)
	})
	dr.mu.Lock()
	keep := !dr.closed.Load() && dr.client == client && dr.chatID == chatID
	if keep {
		dr.chatSubs = subs
	}
	dr.mu.Unlock()
	if !keep {
		for _, s := range subs {
			_ = s.Unsubscribe()
			_ = client.RemoveSubscription(s)
		}
	}
}

func (dr *directPeerRealtime) WatchWorkspace(spec string) {
	dr.subMu.Lock()
	defer dr.subMu.Unlock()

	dr.mu.Lock()
	if dr.closed.Load() || dr.workspaceSpec == spec {
		dr.mu.Unlock()
		return
	}
	dr.workspaceSpec = spec
	client := dr.client
	oldSub := dr.workspaceSub
	dr.workspaceSub = nil
	dr.mu.Unlock()

	if client == nil {
		return
	}
	if oldSub != nil {
		_ = oldSub.Unsubscribe()
		_ = client.RemoveSubscription(oldSub)
	}
	if spec == "" || dr.isClosed() {
		return
	}
	sub := subscribeWorkspaceChannel(client, dr.core, dr.nodeID, spec, dr.isClosed)
	if sub == nil {
		return
	}
	dr.mu.Lock()
	keep := !dr.closed.Load() && dr.client == client && dr.workspaceSpec == spec
	if keep {
		dr.workspaceSub = sub
	}
	dr.mu.Unlock()
	if !keep {
		_ = sub.Unsubscribe()
		_ = client.RemoveSubscription(sub)
	}
}

func (dr *directPeerRealtime) supervise(ctx context.Context) {
	// Only trigger a full refresh when recovering from a real disconnect/cycle
	// where the Centrifuge client lost its recovery offset; initial startup
	// already runs refreshAll concurrently in Swift/Kotlin, and brief in-client
	// reconnects recover missed publications via Centrifuge Positioned/Recoverable.
	var needsFullRefresh atomic.Bool
	for delay := time.Second; ctx.Err() == nil; delay = min(delay*2, 15*time.Second) {
		info, err := dr.core.lan.ProbeHost(ctx, dr.st, dr.nodeID)
		if err != nil {
			var he *p.HTTPError
			if errors.As(err, &he) && he.Revoked {
				if dr.st.Via == nil {
					dr.core.handleDirectRevoked(dr.st)
				}
				return
			}
			needsFullRefresh.Store(true)
			if !dr.waitRetry(ctx, delay) {
				return
			}
			continue
		}
		if info.Node == nil || !info.Node.Supports(p.FeaturePeer) {
			needsFullRefresh.Store(true)
			if !dr.waitRetry(ctx, delay) {
				return
			}
			continue
		}
		if dr.st.Via == nil && !p.IsSSHAddr(dr.st.LANAddr) && len(info.Node.LANAddrs) > 0 {
			if dr.core.lan.RememberHostAddrs(dr.st, dr.nodeID, info.Node.LANAddrs) &&
				p.IsRelayAddr(dr.core.lan.ActiveRouteAddress(dr.st, dr.nodeID)) {
				if upgraded, uerr := dr.core.lan.ProbeHost(ctx, dr.st, dr.nodeID); uerr == nil && upgraded.Node != nil {
					info = upgraded
				}
			}
		}

		dialCtx, dialCancel := context.WithTimeout(ctx, 5*time.Second)
		target, err := dr.core.lan.DirectRealtimeTarget(dialCtx, dr.st, dr.nodeID)
		dialCancel()
		if err != nil {
			dr.viaRelay.Store(false)
			needsFullRefresh.Store(true)
			if !dr.waitRetry(ctx, delay) {
				return
			}
			continue
		}
		dr.viaRelay.Store(strings.HasPrefix(target.URL, "wss://relay-peer.invalid/"))

		cycleCh := make(chan struct{}, 1)
		triggerCycle := func() {
			select {
			case cycleCh <- struct{}{}:
			default:
			}
		}

		currentGrant := target.Grant
		tracker := newRealtimeConnTracker()

		var errCount atomic.Int32
		client := cgo.NewJsonClient(target.URL, cgo.Config{
			TLSConfig:          target.TLSConfig,
			NetDialContext:     tracker.wrapDial(target.DialContext),
			Proxy:              target.Proxy,
			HandshakeTimeout:   10 * time.Second,
			ReadTimeout:        12 * time.Second,
			WriteTimeout:       12 * time.Second,
			MaxServerPingDelay: 5 * time.Second,
			EnableCompression:  true,
			MinReconnectDelay:  500 * time.Millisecond,
			MaxReconnectDelay:  6 * time.Second,
			GetToken: func(_ cgo.ConnectionTokenEvent) (string, error) {
				return realtime.SignLANToken(currentGrant, dr.st.Key)
			},
		})
		client.OnConnecting(func(e cgo.ConnectingEvent) {
			if dr.isClosed() {
				return
			}
			if e.Code == realtime.DisconnectInvalidated.Code {
				needsFullRefresh.Store(true)
			}
			if dr.connected.Swap(false) {
				go dr.core.reconcileRealtimeRoutes()
			}
		})
		client.OnConnected(func(_ cgo.ConnectedEvent) {
			if dr.isClosed() {
				return
			}
			errCount.Store(0)
			if !dr.connected.Swap(true) {
				go dr.core.reconcileRealtimeRoutes()
			}
			if needsFullRefresh.Swap(false) {
				dr.mu.Lock()
				closed := dr.closed.Load()
				overviewActive := dr.overviewActive
				hasActiveChat := dr.chatID != ""
				activeWorkspaceSpec := dr.workspaceSpec
				dr.mu.Unlock()
				if closed {
					return
				}
				if activeWorkspaceSpec != "" {
					dr.core.emit("workspace_event", `{"nodeId":`+strconv.Quote(dr.nodeID)+`,"spec":`+strconv.Quote(activeWorkspaceSpec)+`,"event":{"type":"workspace-changed","overflow":true,"gitStatus":true,"gitRefs":true}}`)
				}
				if overviewActive {
					dr.reconcileOverviewOnSub.Store(false)
					dr.reconcileFullRefreshOnSub.Store(true)
				} else {
					dr.core.emit("refresh", "")
				}
				if hasActiveChat {
					dr.reconcileChatUntilUnixNano.Store(0)
					dr.reconcileChatOnSub.Store(true)
				} else {
					dr.reconcileChatOnSub.Store(false)
				}
			}
		})
		client.OnError(func(_ cgo.ErrorEvent) {
			if dr.isClosed() {
				return
			}
			// Fail over pinned LAN targets quickly so Host IP changes or Wi-Fi
			// departure switch to Relay in ~2-4s, while giving Relay sockets
			// enough in-place retries to preserve Centrifuge stream recovery
			// across brief cellular blips.
			maxErrors := int32(lanRealtimeMaxErrors)
			if dr.viaRelay.Load() {
				maxErrors = relayRealtimeMaxErrors
			}
			if errCount.Add(1) >= maxErrors {
				// Host IP/port may have rotated or authorization changed; re-resolve via HostInfo.
				triggerCycle()
			}
		})
		client.OnDisconnected(func(_ cgo.DisconnectedEvent) {
			if dr.isClosed() {
				return
			}
			// centrifuge-go emits OnDisconnected only on terminal disconnect
			// (e.g. DisconnectInvalidToken=3500 or server DisconnectUser=3503); re-probe
			// HostInfo immediately to detect revocation or recover.
			if dr.connected.Swap(false) {
				go dr.core.reconcileRealtimeRoutes()
			}
			if ctx.Err() == nil {
				triggerCycle()
			}
		})

		dr.subMu.Lock()
		dr.mu.Lock()
		if dr.closed.Load() {
			dr.mu.Unlock()
			dr.subMu.Unlock()
			tracker.abort()
			client.Close()
			return
		}
		dr.client = client
		dr.tracker = tracker
		overviewActive := dr.overviewActive
		chatID := dr.chatID
		workspaceSpec := dr.workspaceSpec
		dr.mu.Unlock()

		var initOverviewSubs, initChatSubs []*cgo.Subscription
		var initWorkspaceSub *cgo.Subscription
		if overviewActive {
			initOverviewSubs = subscribeNodeOverviewPair(client, dr.core, dr.nodeID, dr.isClosed, dr.onOverviewSubscribed)
		}
		if chatID != "" {
			initChatSubs = subscribeChatPair(client, dr.core, dr.nodeID, chatID, dr.isClosed, func(e cgo.SubscribedEvent) {
				dr.onChatSubscribed(chatID, e)
			})
		}
		if workspaceSpec != "" {
			initWorkspaceSub = subscribeWorkspaceChannel(client, dr.core, dr.nodeID, workspaceSpec, dr.isClosed)
		}
		dr.mu.Lock()
		if dr.closed.Load() || dr.client != client {
			dr.mu.Unlock()
			dr.subMu.Unlock()
			tracker.abort()
			client.Close()
			return
		}
		dr.overviewSubs = initOverviewSubs
		dr.chatSubs = initChatSubs
		dr.workspaceSub = initWorkspaceSub
		dr.mu.Unlock()
		dr.subMu.Unlock()

		_ = client.Connect()
		delay = time.Second

		select {
		case <-ctx.Done():
			dr.detachClient(client, tracker)
			return
		case <-cycleCh:
			needsFullRefresh.Store(true)
			dr.detachClient(client, tracker)
		case <-dr.reconnect:
			needsFullRefresh.Store(true)
			dr.detachClient(client, tracker)
			delay = time.Second
		}
	}
}

func (dr *directPeerRealtime) detachClient(client *cgo.Client, tracker *realtimeConnTracker) {
	changed := dr.connected.Swap(false)
	dr.mu.Lock()
	owned := dr.client == client
	if owned {
		dr.client = nil
		dr.tracker = nil
		dr.overviewSubs = nil
		dr.chatSubs = nil
		dr.workspaceSub = nil
	}
	closed := dr.closed.Load()
	dr.mu.Unlock()
	if owned {
		tracker.abort()
		client.Close()
	}
	if changed && !closed {
		go dr.core.reconcileRealtimeRoutes()
	}
}

func (dr *directPeerRealtime) waitRetry(ctx context.Context, delay time.Duration) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-dr.reconnect:
		return true
	case <-timer.C:
		return true
	}
}
