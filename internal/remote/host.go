// Package remote connects an opted-in Host to its Hub. Only curated archive
// projections leave the data directory. Local management uses private IPC.
package remote

import (
	"context"
	"crypto/ed25519"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"net/url"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"lever/internal/app"
	"lever/internal/bonjour"
	"lever/internal/device"
	"lever/internal/lanclient"
	"lever/internal/model"
	"lever/internal/pushclient"
	"lever/internal/realtime"
	"lever/internal/relay"
	p "lever/internal/remoteproto"
	"lever/internal/store"
)

type Host struct {
	nodesMu                   sync.RWMutex
	nodes                     map[string]*connectedNode
	hubDirectories            map[model.SharedScope][]p.Device
	hubDirectoryFails         map[model.SharedScope]int
	nodesChanged              chan struct{}
	peerOnce                  sync.Once
	peerMux                   http.Handler
	rtMu                      sync.Mutex
	rtByScope                 map[model.SharedScope]*realtime.Broker
	rtCancel                  context.CancelFunc
	webE2EEMu                 sync.Mutex
	webE2EESessions           map[*webE2EESession]struct{}
	localBrokerMu             sync.RWMutex
	localBroker               *realtime.Broker
	works                     http.Handler
	lanClient                 lanclient.Client
	sshPool                   *sshTunnelPool
	relayCloud                *relayCloudManager
	lanMu                     sync.Mutex
	listenAddr, advertiseAddr string
	lan                       *lanServer
	lanAddr                   string
	lanAddrs                  []string
	lanError                  string
	lanAttempts               int
	lanTickets                map[string]int64
	lanNoncesMu               sync.Mutex
	lanNonces                 map[string]int64
	pushMu                    sync.RWMutex
	push                      *pushclient.Providers
	pushWake                  chan struct{}
	directNoticeSeq           atomic.Int64
	policyVersion             atomic.Uint64
	App                       *app.App
	ctx                       context.Context
	cancel                    context.CancelFunc
	wg                        sync.WaitGroup
	mu                        sync.Mutex
	configMu                  sync.Mutex
	configChanged             chan struct{}
	clients                   map[model.SharedScope]*connection
	loginMu                   sync.Mutex
	loginKnown                bool
	loginEnabled              bool
	loginCheck                func(string) bool
}
type connection struct {
	state         p.ClientState
	cancel        context.CancelFunc
	policyCh      chan p.Frame
	online        bool
	detail        string
	quicPort      int
	quicNextCheck time.Time
}

var (
	hubTunnelReadTimeout    = 45 * time.Second
	hubTunnelMaxRetryDelay  = 15 * time.Second
	hubQUICProbeCacheTTL    = 5 * time.Minute
	hubQUICProbeFailBackoff = 1 * time.Minute
	originProxyFunc         = http.ProxyFromEnvironment
)

func originUsesHTTPProxy(origin string) bool {
	req, err := http.NewRequest(http.MethodGet, origin, nil)
	if err != nil {
		return false
	}
	proxyURL, err := originProxyFunc(req)
	return err == nil && proxyURL != nil
}

func resolveHubQUICPort(ctx context.Context, c *connection) int {
	st := c.state
	if !strings.HasPrefix(st.Origin, "https://") || originUsesHTTPProxy(st.Origin) {
		return 0
	}
	now := time.Now()
	if c.quicNextCheck.IsZero() || !now.Before(c.quicNextCheck) {
		probeCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		var me struct {
			QUICPort int `json:"quicPort"`
		}
		if st.Do(probeCtx, http.MethodGet, "/api/me", nil, &me) == nil {
			c.quicPort = me.QUICPort
			c.quicNextCheck = time.Now().Add(hubQUICProbeCacheTTL)
		} else {
			c.quicPort = 0
			c.quicNextCheck = time.Now().Add(hubQUICProbeFailBackoff)
		}
		cancel()
	}
	return c.quicPort
}
type Binding struct {
	AccessLevel     p.AccessLevel `json:"accessLevel"`
	ReadOnlyFS      bool          `json:"readOnlyFs"`
	RequireApproval bool          `json:"requireApproval"`
	Login           bool          `json:"login"`
	LoginSupported  bool          `json:"loginSupported"`
	LAN             bool          `json:"lan"`
	LANAddr         string        `json:"lanAddr,omitempty"`
	LANError        string        `json:"lanError,omitempty"`
	Direct          bool          `json:"direct,omitempty"`
	model.SharedScope
	Origin          string   `json:"origin"`
	TLSPin          string   `json:"tlsPin,omitempty"`
	SpaceKind       string   `json:"spaceKind,omitempty"`
	Role            p.Role   `json:"role"`
	DeviceID        string   `json:"deviceId"`
	Online          bool     `json:"online"`
	Error           string   `json:"error,omitempty"`
	ExposeAll       bool     `json:"exposeAll"`
	AllowDelegation bool     `json:"allowDelegation"`
	Agents          []string `json:"agents"`
}

type LocalPolicy struct {
	AccessLevel     p.AccessLevel `json:"accessLevel"`
	ReadOnlyFS      bool          `json:"readOnlyFs"`
	RequireApproval bool          `json:"requireApproval"`
	ExposeAll       bool          `json:"exposeAll"`
	AllowDelegation bool          `json:"allowDelegation"`
	Agents          []string      `json:"agents"`
	LAN             bool          `json:"lan"`
}

func readLocalPolicy(ctx context.Context, db *sql.DB) LocalPolicy {
	out := LocalPolicy{
		AccessLevel:     p.AccessWorkspace,
		ExposeAll:       true,
		AllowDelegation: true,
		Agents:          []string{},
	}
	var hubID, spaceID string
	err := db.QueryRowContext(ctx, `SELECT m.hub,m.space,m.lan,m.expose_all,m.allow_delegation,coalesce(x.level,'workspace'),coalesce(x.read_only,0)
		FROM remote_memberships m LEFT JOIN remote_access x USING(hub,space)
		WHERE json_extract(m.credential,'$.role') IN ('workstation','executor')
		AND (m.origin='' OR coalesce(json_extract(m.credential,'$.spaceKind'),'personal')='personal')
		ORDER BY (m.origin='') DESC, m.rowid LIMIT 1`).Scan(&hubID, &spaceID, &out.LAN, &out.ExposeAll, &out.AllowDelegation, &out.AccessLevel, &out.ReadOnlyFS)
	if err == nil {
		if agents, aerr := store.List[string](ctx, db, "SELECT json_quote(agent_id) FROM hub_exposed_agents WHERE hub=? AND space=? ORDER BY agent_id", hubID, spaceID); aerr == nil && agents != nil {
			out.Agents = agents
		}
	}
	_ = db.QueryRowContext(ctx, `SELECT coalesce(x.confirm,0) FROM remote_memberships m JOIN remote_access x USING(hub,space)
		WHERE m.origin<>'' AND coalesce(json_extract(m.credential,'$.spaceKind'),'personal')='personal'
		ORDER BY m.rowid LIMIT 1`).Scan(&out.RequireApproval)
	return out
}

// Start runs remote access. works serves the local Works API to paired devices.
func Start(a *app.App, works http.Handler) *Host {
	ctx, cancel := context.WithCancel(a.Context())
	h := &Host{works: works, nodes: map[string]*connectedNode{}, nodesChanged: make(chan struct{}, 1), pushWake: make(chan struct{}, 1), App: a, ctx: ctx, cancel: cancel, configChanged: make(chan struct{}, 1), clients: map[model.SharedScope]*connection{}, lanTickets: map[string]int64{}}
	h.sshPool = newSSHTunnelPool(h.recordSSHPeerError)
	h.relayCloud = newRelayCloudManager(h)
	h.lanClient.DialCustom = h.dialCustomPeer
	h.lanClient.CanDialRelay = h.canDialRelayPeer
	h.lanClient.OnNetworkChanged = relay.ResetTransportHints
	h.loadInitialPushConfig()
	h.lanClient.OnAddressResolved = func(_ p.ClientState, host, addr string) {
		if host == "" || addr == "" {
			return
		}
		go func() {
			wctx, wcancel := context.WithTimeout(h.ctx, 3*time.Second)
			defer wcancel()
			_, _ = h.App.Store.DB.ExecContext(wctx, "UPDATE remote_peers SET address=? WHERE node_id=? AND address<>?", addr, host, addr)
		}()
	}
	a.SetVisibilityChangeHook(func() {
		h.invalidateAllPeerRealtime(false)
		h.notifyHubPolicyAll("")
	})
	h.wg.Add(4)
	go h.pollNodes()
	go h.manage()
	go h.runDirectPush()
	go h.relayCloud.run()
	return h
}
// SetLocalRealtimeBroker attaches Desktop's embedded Centrifuge broker so
// remote connected nodes automatically fan out their events onto
// node:<id>:overview, node:<id>:chat:<chatId>, node:<id>:live:<chatId>, and
// node:<id>:works over Desktop's single /api/realtime WebSocket.
func (h *Host) SetLocalRealtimeBroker(b *realtime.Broker) {
	h.localBrokerMu.Lock()
	h.localBroker = b
	h.localBrokerMu.Unlock()
}

func (h *Host) getLocalRealtimeBroker() *realtime.Broker {
	h.localBrokerMu.RLock()
	b := h.localBroker
	h.localBrokerMu.RUnlock()
	return b
}

func (h *Host) SetSSHDialFunc(fn SSHDialFunc) {
	if h.sshPool != nil {
		h.sshPool.SetDialFunc(fn)
	}
}

func (h *Host) Close() {
	h.closePeerRealtime()
	if h.sshPool != nil {
		h.sshPool.CloseAll()
	}
	ClearPeerAddr(h.App.Store.Dir)
	h.cancel()
	h.wg.Wait()
}

func (h *Host) notifyHubPolicy(scope model.SharedScope, controllerID string) {
	h.policyVersion.Add(1)
	h.mu.Lock()
	c := h.clients[scope]
	h.mu.Unlock()
	if c == nil || c.policyCh == nil {
		return
	}
	select {
	case c.policyCh <- p.Frame{Type: "policy", ControllerID: controllerID}:
	default:
	}
}

func (h *Host) notifyHubPolicyAll(controllerID string) {
	h.policyVersion.Add(1)
	h.mu.Lock()
	conns := make([]*connection, 0, len(h.clients))
	for _, c := range h.clients {
		conns = append(conns, c)
	}
	h.mu.Unlock()
	for _, c := range conns {
		if c == nil || c.policyCh == nil {
			continue
		}
		select {
		case c.policyCh <- p.Frame{Type: "policy", ControllerID: controllerID}:
		default:
		}
	}
}
func (h *Host) reload() {
	h.policyVersion.Add(1)
	select {
	case h.nodesChanged <- struct{}{}:
	default:
	}
	select {
	case h.configChanged <- struct{}{}:
	default:
	}
	h.App.WakeKeepAwake()
}
func stateFor(ctx context.Context, s *store.Store, scope model.SharedScope) (p.ClientState, error) {
	var st p.ClientState
	var key []byte
	if err := s.ReadDB().QueryRowContext(ctx, "SELECT origin,key FROM remote_memberships,remote_identity WHERE hub=? AND space=?", scope.HubID, scope.SpaceID).Scan(&st.Origin, &key); err != nil {
		return st, err
	}
	m, err := store.Get[p.Membership](ctx, s.ReadDB(), "SELECT credential FROM remote_memberships WHERE hub=? AND space=?", scope.HubID, scope.SpaceID)
	st.Membership = m
	st.Key = key
	return st, err
}
func (h *Host) checkLoginEnabled() bool {
	if h.loginCheck != nil {
		return h.loginCheck(h.App.Store.Dir)
	}
	return device.LoginEnabled(h.App.Store.Dir)
}

func (h *Host) refreshLoginEnabled() bool {
	enabled := h.checkLoginEnabled()
	h.loginMu.Lock()
	h.loginEnabled = enabled
	h.loginKnown = true
	h.loginMu.Unlock()
	return enabled
}

func (h *Host) cachedLoginEnabled() bool {
	h.loginMu.Lock()
	if h.loginKnown {
		enabled := h.loginEnabled
		h.loginMu.Unlock()
		return enabled
	}
	h.loginMu.Unlock()
	return h.refreshLoginEnabled()
}

func (h *Host) Bindings(ctx context.Context) ([]Binding, error) {
	return h.bindings(ctx, true)
}

func (h *Host) bindings(ctx context.Context, includeLogin bool) ([]Binding, error) {
	rows, err := h.App.Store.DB.QueryContext(ctx, "SELECT hub,space,origin,coalesce(json_extract(credential,'$.tlsPin'),''),coalesce(json_extract(credential,'$.spaceKind'),'personal'),json_extract(credential,'$.role'),lan,expose_all,allow_delegation,coalesce(level,'workspace'),coalesce(read_only,0),CASE WHEN origin='' THEN 0 ELSE coalesce(confirm,0) END FROM remote_memberships LEFT JOIN remote_access USING(hub,space) ORDER BY origin,space")
	if err != nil {
		return nil, err
	}
	list := []Binding{}
	loginSupported := runtime.GOOS == "darwin" || runtime.GOOS == "windows"
	for rows.Next() {
		var v Binding
		if err = rows.Scan(&v.HubID, &v.SpaceID, &v.Origin, &v.TLSPin, &v.SpaceKind, &v.Role, &v.LAN, &v.ExposeAll, &v.AllowDelegation, &v.AccessLevel, &v.ReadOnlyFS, &v.RequireApproval); err != nil {
			rows.Close()
			return nil, err
		}
		v.LoginSupported = loginSupported
		v.DeviceID = h.App.Store.DeviceID
		if !v.Role.Executes() {
			v.AccessLevel = p.AccessNone
		}
		list = append(list, v)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	login := false
	if includeLogin && len(list) > 0 {
		login = h.cachedLoginEnabled()
	}
	for j := range list {
		v := &list[j]
		v.Login = login
		groups, err := store.List[string](ctx, h.App.Store.DB, "SELECT json_quote(agent_id) FROM hub_exposed_agents WHERE hub=? AND space=? ORDER BY agent_id", v.HubID, v.SpaceID)
		if err != nil {
			return nil, err
		}
		v.Agents = groups
		v.Direct = v.Origin == ""
		h.mu.Lock()
		if v.LAN {
			v.LANError = h.lanError
			v.LANAddr = h.lanAddr
		}
		if v.Direct {
			v.Online = v.LAN && h.lanError == "" && h.lanAddr != ""
			v.Error = v.LANError
		} else if c := h.clients[v.SharedScope]; c != nil {
			v.Online = c.online
			v.Error = c.detail
		}
		h.mu.Unlock()
	}
	return list, nil
}

// ListenPeer configures the dedicated, authenticated TLS listener for a headless
// Node. Its full local workbench continues to use a separate loopback listener.
func (h *Host) ListenPeer(bind, advertise string) (string, error) {
	h.lanMu.Lock()
	if h.lan != nil {
		h.lan.close()
		h.lan = nil
	}
	h.listenAddr, h.advertiseAddr = bind, advertise
	addr, err := h.syncLANLocked(true)
	h.lanMu.Unlock()
	h.reload()
	return addr, err
}
func (h *Host) syncLAN(want bool) (string, error) {
	h.lanMu.Lock()
	defer h.lanMu.Unlock()
	return h.syncLANLocked(want || h.listenAddr != "" && h.ctx.Err() == nil)
}
func (h *Host) syncLANLocked(want bool) (string, error) {
	if want && h.lan == nil {
		lan, err := h.listenLAN()
		h.mu.Lock()
		h.lanError = ""
		h.lanAddr = ""
		h.lanAddrs = nil
		if err != nil {
			h.lanError = err.Error()
		} else {
			h.lan = lan
			h.lanAddr = lan.addr
			h.lanAddrs = lan.allAddrs()
			_ = WritePeerAddr(h.App.Store.Dir, PeerAddrRecord{
				NodeID:    h.App.Store.DeviceID,
				LocalAddr: localDialAddr(lan.ln),
				Advertise: lan.addr,
			})
		}
		h.mu.Unlock()
		if err != nil {
			return "", err
		}
	} else if want && h.lan != nil {
		h.refreshLANLocked()
	} else if !want && h.lan != nil {
		h.lan.close()
		h.lan = nil
		ClearPeerAddr(h.App.Store.Dir)
		h.mu.Lock()
		h.lanAddr = ""
		h.lanAddrs = nil
		h.lanError = ""
		h.mu.Unlock()
	}
	if h.lan != nil {
		return h.lan.addr, nil
	}
	return "", nil
}
func (h *Host) manage() {
	defer h.wg.Done()
	defer func() {
		_, _ = h.syncLAN(false)
	}()
	for {
		bindings, err := h.bindings(h.ctx, false)
		wantLAN := false
		if err == nil {
			for _, v := range bindings {
				wantLAN = wantLAN || (v.LAN && v.Role.Executes())
			}
			_, _ = h.syncLAN(wantLAN)
			current := map[model.SharedScope]bool{}
			for _, v := range bindings {
				if v.Origin == "" {
					continue
				}
				st, err := stateFor(h.ctx, h.App.Store, v.SharedScope)
				if err != nil {
					continue
				}
				current[v.SharedScope] = true
				h.mu.Lock()
				old := h.clients[v.SharedScope]
				if old == nil || old.state.Membership.Token != st.Membership.Token {
					if old != nil {
						old.cancel()
					}
					ctx, cancel := context.WithCancel(h.ctx)
					c := &connection{state: st, cancel: cancel, policyCh: make(chan p.Frame, 8)}
					h.clients[v.SharedScope] = c
					h.wg.Add(1)
					go h.run(ctx, c)
				}
				h.mu.Unlock()
			}
			h.mu.Lock()
			for k, c := range h.clients {
				if !current[k] {
					c.cancel()
					delete(h.clients, k)
				}
			}
			h.mu.Unlock()
		}

		h.lanMu.Lock()
		needLANRefresh := wantLAN || h.lan != nil || h.listenAddr != ""
		h.lanMu.Unlock()

		var lanTick *time.Ticker
		var lanCh <-chan time.Time
		if needLANRefresh {
			lanTick = time.NewTicker(5 * time.Second)
			lanCh = lanTick.C
		}
		var retryTimer *time.Timer
		var retryCh <-chan time.Time
		if err != nil {
			retryTimer = time.NewTimer(5 * time.Second)
			retryCh = retryTimer.C
		}

	waitLoop:
		for {
			select {
			case <-h.ctx.Done():
				if lanTick != nil {
					lanTick.Stop()
				}
				if retryTimer != nil {
					retryTimer.Stop()
				}
				return
			case <-h.configChanged:
				break waitLoop
			case <-retryCh:
				break waitLoop
			case <-lanCh:
				_, _ = h.syncLAN(wantLAN)
			}
		}
		if lanTick != nil {
			lanTick.Stop()
		}
		if retryTimer != nil {
			retryTimer.Stop()
		}
	}
}
func (h *Host) run(ctx context.Context, c *connection) {
	defer h.wg.Done()
	retry := time.Second
	for ctx.Err() == nil {
		start := time.Now()
		err := h.sync(ctx, c)
		if time.Since(start) > 30*time.Second {
			retry = time.Second
		}
		if err != nil && ctx.Err() == nil {
			slog.Warn("hub tunnel disconnected", "origin", c.state.Origin, "hub", c.state.Membership.Hub.ID, "retryIn", retry, "error", err)
		}
		h.mu.Lock()
		c.online = false
		if err != nil {
			c.detail = err.Error()
		}
		h.mu.Unlock()
		select {
		case <-ctx.Done():
			return
		case <-time.After(retry + time.Duration(rand.IntN(400))*time.Millisecond):
		}
		retry = min(retry*2, hubTunnelMaxRetryDelay)
	}
}
func (h *Host) sync(ctx context.Context, c *connection) error {
	st := c.state
	m := st.Membership
	quicPort := resolveHubQUICPort(ctx, c)
	session, ctrl, err := h.dialHubTunnel(ctx, st, quicPort)
	if err != nil {
		return err
	}
	defer func() {
		_ = ctrl.Close()
		_ = session.Close()
	}()
	stop := context.AfterFunc(ctx, func() {
		_ = ctrl.Close()
		_ = session.Close()
	})
	defer stop()

	_ = ctrl.SetReadDeadline(time.Now().Add(15 * time.Second))
	var hello p.Frame
	if err = ctrl.ReadFrame(&hello); err != nil {
		return err
	}
	_ = ctrl.SetReadDeadline(time.Time{})
	if hello.Type != "hello" || hello.Protocol != p.Version || hello.SpaceID != m.SpaceID || hello.DeviceID != m.DeviceID {
		return errors.New("Hub protocol or identity mismatch")
	}
	if _, err = h.App.Store.DB.ExecContext(ctx, "UPDATE remote_memberships SET policy=? WHERE hub=? AND space=? AND json_extract(credential,'$.token')=?", hello.Policy, m.Hub.ID, m.SpaceID, m.Token); err != nil {
		return err
	}
	h.mu.Lock()
	c.online = true
	c.detail = ""
	h.mu.Unlock()

	ch := make(chan p.Frame, 8)
	readErrCh := make(chan error, 1)
	readctx, done := context.WithCancel(ctx)
	defer done()
	go func() {
		defer close(ch)
		for {
			if hubTunnelReadTimeout > 0 {
				_ = ctrl.SetReadDeadline(time.Now().Add(hubTunnelReadTimeout))
			}
			var f p.Frame
			if rerr := ctrl.ReadFrame(&f); rerr != nil {
				readErrCh <- rerr
				return
			}
			select {
			case ch <- f:
			case <-readctx.Done():
				return
			}
		}
	}()

	mailbox := make(chan struct{}, 1)
	if m.Role.Executes() {
		var reports sync.WaitGroup
		reports.Add(1)
		go func() {
			defer reports.Done()
			h.serveTunnelPeer(readctx, st, session)
		}()
		if slices.Contains(hello.Features, p.FeatureMailbox) {
			reports.Add(1)
			go func() { defer reports.Done(); h.serveMailbox(readctx, st, mailbox) }()
		}
		defer func() {
			done()
			_ = session.Close()
			reports.Wait()
		}()
	}

	storeChanged, unsubStore := h.App.Store.Subscribe()
	defer unsubStore()

	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	send := func(f p.Frame) error {
		f.SpaceID = m.SpaceID
		f.DeviceID = m.DeviceID
		return ctrl.WriteFrame(f)
	}
	lastPresenceSent := false
	lastPresenceAt := time.Time{}
	lastDescriptor := ""
	var lastNode p.NodeDescriptor
	var checkedDescriptorAt time.Time
	supportsLiveRuns := slices.Contains(hello.Features, p.FeatureLiveRuns)
	supportsClearSync := slices.Contains(hello.Features, p.FeatureClearSync)
	supportsPushNotices := slices.Contains(hello.Features, p.FeaturePushNotices)
	clearSyncReady := false
	var lastClearEventSeq int64
	lastLiveRunsDigest := ""
	lastLiveRunsEmpty := true
	var checkedLiveRunsAt time.Time
	var lastNoticeSeq int64
	var inFlightNoticeSeq int64
	var inFlightSentAt time.Time
	if supportsPushNotices && m.Role.Executes() {
		_ = h.App.Store.ReadDB().QueryRowContext(ctx, "SELECT last_notice_seq FROM remote_memberships WHERE hub=? AND space=?", m.Hub.ID, m.SpaceID).Scan(&lastNoticeSeq)
	}
	saveNoticeSeq := func(seq int64) {
		if seq <= lastNoticeSeq {
			return
		}
		lastNoticeSeq = seq
		_, _ = h.App.Store.DB.ExecContext(ctx, "UPDATE remote_memberships SET last_notice_seq=? WHERE hub=? AND space=? AND last_notice_seq<?", seq, m.Hub.ID, m.SpaceID, seq)
	}
	storeDirty := true
	sendPresence := func(force bool) error {
		if !m.Role.Executes() {
			return nil
		}
		dirty := force || storeDirty
		if force || time.Since(checkedDescriptorAt) >= 2*time.Second {
			checkedDescriptorAt = time.Now()
			node, err := h.descriptor(ctx, m)
			if err != nil {
				return err
			}
			lastNode = node
			if data := store.JSON(node); node.Supports(p.FeaturePeer) && data != lastDescriptor {
				if err = send(p.Frame{Type: "node", Node: &node}); err != nil {
					return err
				}
				lastDescriptor = data
			}
		}
		var pendingNotices []p.PushNoticeEvent
		var pendingNoticeSeq int64
		if supportsPushNotices {
			if inFlightNoticeSeq > 0 && time.Since(inFlightSentAt) > 30*time.Second {
				inFlightNoticeSeq = 0
				dirty = true
			}
			if inFlightNoticeSeq == 0 && dirty {
				canEmit := m.SpaceKind == "personal" && lastNode.AccessLevel.Allows(p.AccessChat) && !lastNode.RequireApproval
				if !canEmit {
					if latest, err := h.App.Store.LatestEventSequence(ctx); err == nil && latest > lastNoticeSeq {
						saveNoticeSeq(latest)
					}
				} else if notices, nextSeq, err := collectPushNoticesSince(ctx, h.App.Store.ReadDB(), m.Hub.ID, m.SpaceID, lastNoticeSeq); err == nil {
					if len(notices) > 0 {
						pendingNotices = notices
						pendingNoticeSeq = nextSeq
					} else if nextSeq > lastNoticeSeq {
						saveNoticeSeq(nextSeq)
					}
				}
			}
		}
		if supportsLiveRuns {
			if dirty || (!lastLiveRunsEmpty && time.Since(checkedLiveRunsAt) >= 5*time.Second) {
				checkedLiveRunsAt = time.Now()
				if items, err := liveRunsSnapshot(ctx, h.App.Store.ReadDB(), m.Hub.ID, m.SpaceID); err == nil {
					digest := store.JSON(items)
					if force || digest != lastLiveRunsDigest {
						if err = send(p.Frame{Type: "live_runs", LiveRuns: items}); err != nil {
							return err
						}
						lastLiveRunsDigest = digest
						lastLiveRunsEmpty = len(items) == 0
					}
				}
			}
		}
		if supportsClearSync && clearSyncReady && dirty {
			marks, nextSeq, err := h.scopeClearedEventsSince(ctx, m.Hub.ID, m.SpaceID, lastClearEventSeq)
			if err != nil {
				return err
			}
			lastClearEventSeq = nextSeq
			if len(marks) > 0 {
				if err = send(p.Frame{Type: "cleared_state", ClearMarks: marks}); err != nil {
					return err
				}
			}
		}
		storeDirty = false
		var active bool
		if len(pendingNotices) > 0 {
			active = h.App.DesktopActiveFresh()
		} else {
			active = h.App.DesktopActive()
		}
		if force || active != lastPresenceSent || (active && time.Since(lastPresenceAt) >= 20*time.Second) {
			if err = send(p.Frame{Type: "desktop_presence", DesktopActive: active}); err != nil {
				return err
			}
			lastPresenceSent = active
			lastPresenceAt = time.Now()
		}
		if len(pendingNotices) > 0 {
			if err = send(p.Frame{Type: "push_notices", PushNotices: pendingNotices, Version: pendingNoticeSeq}); err != nil {
				return err
			}
			inFlightNoticeSeq = pendingNoticeSeq
			inFlightSentAt = time.Now()
		}
		return nil
	}
	if err = sendPresence(true); err != nil {
		return err
	}
	for {
		if err = sendPresence(false); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-session.CloseChan():
			return errors.New("Hub tunnel closed")
		case <-storeChanged:
			storeDirty = true
		case <-tick.C:
		case pf := <-c.policyCh:
			if m.Role.Executes() {
				if node, err := h.descriptor(ctx, m); err == nil && node.Supports(p.FeaturePeer) {
					lastNode = node
					pf.Node = &node
					lastDescriptor = store.JSON(node)
					checkedDescriptorAt = time.Now()
				}
				if err = send(pf); err != nil {
					return err
				}
			}
		case f, ok := <-ch:
			if !ok {
				select {
				case rerr := <-readErrCh:
					if rerr != nil {
						return fmt.Errorf("Hub disconnected: %w", rerr)
					}
				default:
				}
				return errors.New("Hub disconnected")
			}
			if f.SpaceID != m.SpaceID || f.DeviceID != m.DeviceID {
				return errors.New("unexpected scope")
			}
			switch f.Type {
			case "ping":
				if err = send(p.Frame{Type: "pong"}); err != nil {
					return err
				}
			case "push_notices_ack":
				if f.AckSeq > lastNoticeSeq {
					saveNoticeSeq(f.AckSeq)
				}
				if inFlightNoticeSeq > 0 && f.AckSeq >= inFlightNoticeSeq {
					inFlightNoticeSeq = 0
					storeDirty = true
				}
			case "mailbox":
				select {
				case mailbox <- struct{}{}:
				default:
				}
			case "refresh":
				h.lanClient.ClearDiscoveryBackoff()
				if _, err = h.App.Store.DB.ExecContext(ctx, "UPDATE remote_memberships SET policy=? WHERE hub=? AND space=? AND json_extract(credential,'$.token')=? AND policy<>?", f.Policy, m.Hub.ID, m.SpaceID, m.Token, f.Policy); err != nil {
					return err
				}
				select {
				case h.nodesChanged <- struct{}{}:
				default:
				}
			case "mark_read":
				if m.Role.Executes() && len(f.ReadMarks) > 0 && len(f.ReadMarks) <= 500 {
					_ = h.markScopeSessionsRead(ctx, m.Hub.ID, m.SpaceID, "", f.ReadMarks)
				}
			case "mark_cleared":
				if m.Role.Executes() && len(f.ClearMarks) > 0 && len(f.ClearMarks) <= 500 {
					_ = h.markScopeSessionsCleared(ctx, m.Hub.ID, m.SpaceID, "", f.ClearMarks)
					if supportsClearSync {
						if actual, err := h.scopeSessionClearedMarks(ctx, m.Hub.ID, m.SpaceID, f.ClearMarks); err == nil && len(actual) > 0 {
							if err = send(p.Frame{Type: "cleared_state", Base: f.Version, ClearMarks: actual}); err != nil {
								return err
							}
						}
					}
				}
			case "cleared_sync_done":
				if m.Role.Executes() && supportsClearSync {
					marks, seq, err := h.scopeClearedSnapshot(ctx, m.Hub.ID, m.SpaceID)
					if err != nil {
						return err
					}
					if err = send(p.Frame{Type: "cleared_state", Full: true, Base: f.Version, ClearMarks: marks}); err != nil {
						return err
					}
					lastClearEventSeq = seq
					clearSyncReady = true
				}
			}
		}
	}
}

type PairConfig struct {
	reciprocal *p.DirectPairReceipt
	Link       string        `json:"link,omitempty"`
	Access     p.AccessLevel `json:"access,omitempty"`
	ExposeAll  *bool         `json:"exposeAll,omitempty"`
	AgentIDs   []string      `json:"agentIds,omitempty"`
	NoControl  bool          `json:"noControl,omitempty"`
	Hub        string        `json:"hub"`
	TLSPin     string        `json:"tlsPin,omitempty"`
	Code       string        `json:"code"`
	Role       p.Role        `json:"role"`
	Name       string        `json:"name,omitempty"`
}

func PairStore(ctx context.Context, s *store.Store, in PairConfig) (model.SharedScope, error) {
	var key []byte
	var scope model.SharedScope
	if err := s.DB.QueryRowContext(ctx, "SELECT key FROM remote_identity WHERE singleton=1").Scan(&key); err != nil {
		return scope, err
	}
	if len(key) != ed25519.PrivateKeySize {
		return scope, errors.New("invalid Host private key")
	}
	existing := readLocalPolicy(ctx, s.DB)
	explicitAccess := in.Access != ""
	if !explicitAccess {
		in.Access = existing.AccessLevel
	}
	if !in.Access.Allows(p.AccessChat) {
		return scope, errors.New("access must be chat, workspace or admin")
	}
	if in.NoControl {
		in.Role = p.Executor
	}
	if in.Name == "" {
		in.Name, _ = os.Hostname()
	}
	priv := ed25519.PrivateKey(key)
	pi := p.PairInput{Code: in.Code, Name: in.Name, Platform: runtime.GOOS, Role: in.Role, Identity: p.Identity{ID: s.DeviceID, PublicKey: priv.Public().(ed25519.PublicKey)}}
	if in.Link != "" {
		params, direct, err := p.ParseDirectPairLink(in.Link)
		if err != nil {
			return scope, err
		}
		if direct {
			if in.NoControl || in.Role == p.Executor {
				return scope, errors.New("direct pairing requires a controller or workstation")
			}
			if params.HostID == s.DeviceID {
				return scope, errors.New("cannot pair this device with itself")
			}
			pi.Role = p.Controller
			pi.Reciprocal = in.reciprocal
			if params.HostID != "" {
				params.DiscoverAddrs = bonjour.DiscoverAddrs
			}
			st, receipt, err := p.PairDirect(ctx, params, pi, priv)
			if err != nil {
				return scope, err
			}
			m := st.Membership
			receipt.LANAddr = st.LANAddr
			err = s.Write(ctx, func(tx *sql.Tx) error {
				if err := savePeer(tx, receipt); err != nil {
					return err
				}
				if in.reciprocal != nil {
					localScope := model.SharedScope{HubID: s.DeviceID, SpaceID: s.DeviceID}
					if err := saveLANController(tx, localScope, m.Hub, st.HostName, false); err != nil {
						return err
					}
					if explicitAccess {
						if _, err := tx.Exec("INSERT INTO remote_access(hub,space,level,confirm) VALUES(?,?,?,0) ON CONFLICT(hub,space) DO UPDATE SET level=excluded.level", localScope.HubID, localScope.SpaceID, in.Access); err != nil {
							return err
						}
					}
					if in.ExposeAll != nil {
						if _, err := tx.Exec("UPDATE remote_memberships SET expose_all=? WHERE hub=? AND space=?", *in.ExposeAll, localScope.HubID, localScope.SpaceID); err != nil {
							return err
						}
					}
					for _, id := range in.AgentIDs {
						if _, err := tx.Exec("INSERT OR IGNORE INTO hub_exposed_agents SELECT ?,?,id FROM agents WHERE id=?", localScope.HubID, localScope.SpaceID, id); err != nil {
							return err
						}
					}
				}
				return nil
			})
			return model.SharedScope{HubID: m.Hub.ID, SpaceID: m.SpaceID}, err
		}
		hubParams, err := p.ParseHubPairLink(in.Link)
		if err != nil {
			return scope, err
		}
		in.Hub, pi.Code = hubParams.Origin, hubParams.Code
		if hubParams.TLSPin != "" {
			in.TLSPin = hubParams.TLSPin
		}
	}
	state, err := p.PairWithPin(ctx, in.Hub, in.TLSPin, pi, priv)
	if err != nil {
		return scope, err
	}
	m := state.Membership
	scope = model.SharedScope{HubID: m.Hub.ID, SpaceID: m.SpaceID}
	err = s.Write(ctx, func(tx *sql.Tx) error {
		personalExec := m.SpaceKind == "personal" && m.Role.Executes()
		expose := personalExec && existing.ExposeAll
		if in.ExposeAll != nil {
			expose = *in.ExposeAll && m.Role.Executes()
		}
		allowDelegation := personalExec && existing.AllowDelegation
		var hasPersonalHub bool
		_ = tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM remote_memberships
			WHERE origin<>'' AND coalesce(json_extract(credential,'$.spaceKind'),'personal')='personal'
			AND json_extract(credential,'$.role') IN ('workstation','executor'))`).Scan(&hasPersonalHub)
		enableLAN := personalExec && (existing.LAN || !hasPersonalHub)
		result, err := tx.Exec(`INSERT INTO remote_memberships(hub,space,origin,credential,epoch,expose_all,allow_delegation,lan,last_notice_seq) VALUES(?,?,?,?,?,?,?,?,COALESCE((SELECT MAX(sequence) FROM events),0))
			ON CONFLICT(hub,space) DO UPDATE SET origin=excluded.origin,credential=excluded.credential,epoch=excluded.epoch
			WHERE json_extract(remote_memberships.credential,'$.hub.publicKey')=json_extract(excluded.credential,'$.hub.publicKey') AND json_extract(remote_memberships.credential,'$.userId')=json_extract(excluded.credential,'$.userId')`, scope.HubID, scope.SpaceID, state.Origin, store.JSON(m), p.NewID(), expose, allowDelegation, enableLAN)
		if err != nil {
			return err
		}
		if n, _ := result.RowsAffected(); n != 1 {
			return errors.New("paired Hub identity or owner changed")
		}
		agentIDs := in.AgentIDs
		if in.ExposeAll == nil && len(agentIDs) == 0 && personalExec {
			agentIDs = existing.Agents
		}
		if !expose && m.Role.Executes() {
			for _, id := range agentIDs {
				if _, err = tx.Exec("INSERT OR IGNORE INTO hub_exposed_agents SELECT ?,?,id FROM agents WHERE id=?", scope.HubID, scope.SpaceID, id); err != nil {
					return err
				}
			}
		}
		confirm := m.SpaceKind != "personal" || existing.RequireApproval
		_, err = tx.Exec(`INSERT INTO remote_access(hub,space,level,read_only,confirm) VALUES(?,?,?,?,?)
			ON CONFLICT(hub,space) DO UPDATE SET level=CASE WHEN ?=1 THEN excluded.level ELSE remote_access.level END`, scope.HubID, scope.SpaceID, in.Access, personalExec && existing.ReadOnlyFS, confirm, explicitAccess)
		return err
	})
	return scope, err
}
func (h *Host) Unpair(ctx context.Context, scope model.SharedScope) error {
	st, err := stateFor(ctx, h.App.Store, scope)
	if err != nil {
		return err
	}
	if st.Origin != "" {
		err = st.Do(ctx, "DELETE", st.SpacePath()+"/devices/"+url.PathEscape(st.Membership.DeviceID), nil, nil)
		var httpErr *p.HTTPError
		if err != nil && !(errors.As(err, &httpErr) && httpErr.Status == 401) {
			return fmt.Errorf("revoking Hub credential: %w", err)
		}
	}
	h.lanClient.Forget(st)
	err = h.App.Store.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec("DELETE FROM remote_commands WHERE hub=? AND space=?", scope.HubID, scope.SpaceID); err != nil {
			return err
		}
		_, err := tx.Exec("DELETE FROM remote_memberships WHERE hub=? AND space=?", scope.HubID, scope.SpaceID)
		return err
	})
	if err == nil {
		h.invalidatePeerRealtimeScope(scope, true)
	}
	h.reload()
	return err
}

func (h *Host) ensureDirectScope(ctx context.Context, enableLAN bool) (model.SharedScope, ed25519.PublicKey, error) {
	var key []byte
	scope := model.SharedScope{HubID: h.App.Store.DeviceID, SpaceID: h.App.Store.DeviceID}
	if err := h.App.Store.DB.QueryRowContext(ctx, "SELECT key FROM remote_identity WHERE singleton=1").Scan(&key); err != nil {
		return scope, nil, err
	}
	if len(key) != ed25519.PrivateKeySize {
		return scope, nil, errors.New("invalid Host private key")
	}
	existing := readLocalPolicy(ctx, h.App.Store.DB)
	pub := ed25519.PrivateKey(key).Public().(ed25519.PublicKey)
	m := p.Membership{
		Hub:       p.Identity{ID: h.App.Store.DeviceID, PublicKey: pub},
		SpaceID:   h.App.Store.DeviceID,
		SpaceKind: "personal",
		UserID:    "local",
		DeviceID:  h.App.Store.DeviceID,
		Role:      p.Workstation,
	}
	lanVal := 0
	if enableLAN {
		lanVal = 1
	}
	err := h.App.Store.Write(ctx, func(tx *sql.Tx) error {
		var wasPresent bool
		if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM remote_memberships WHERE hub=? AND space=?)", scope.HubID, scope.SpaceID).Scan(&wasPresent); err != nil {
			return err
		}
		_, err := tx.Exec(`INSERT INTO remote_memberships(hub,space,origin,credential,epoch,lan,policy,expose_all,allow_delegation) VALUES(?,?,'',?,?,?,1,?,?)
			ON CONFLICT(hub,space) DO UPDATE SET credential=excluded.credential,policy=max(policy,1),lan=CASE WHEN ?=1 THEN 1 ELSE lan END`,
			scope.HubID, scope.SpaceID, store.JSON(m), p.NewID(), lanVal, existing.ExposeAll, existing.AllowDelegation, lanVal)
		if err != nil {
			return err
		}
		if _, err = tx.Exec("INSERT OR IGNORE INTO remote_access(hub,space,level,read_only,confirm) VALUES(?,?,?,?,0)", scope.HubID, scope.SpaceID, existing.AccessLevel, existing.ReadOnlyFS); err != nil {
			return err
		}
		if !wasPresent && !existing.ExposeAll {
			for _, id := range existing.Agents {
				if _, err = tx.Exec("INSERT OR IGNORE INTO hub_exposed_agents SELECT ?,?,id FROM agents WHERE id=?", scope.HubID, scope.SpaceID, id); err != nil {
					return err
				}
			}
		}
		return nil
	})
	return scope, pub, err
}
