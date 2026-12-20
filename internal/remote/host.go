package remote

import (
	"context"
	"crypto/ed25519"
	"database/sql"
	"errors"
	"net/http"
	"os"
	"runtime"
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
	desktop                   desktopBridge
	nodesMu                   sync.RWMutex
	nodes                     map[string]*connectedNode
	nodesChanged              chan struct{}
	peerOnce                  sync.Once
	peerMux                   http.Handler
	rtMu                      sync.Mutex
	rtByScope                 map[model.SharedScope]*realtime.Broker
	rtLastActive              map[model.SharedScope]time.Time
	rtCancel                  context.CancelFunc
	webE2EEMu                 sync.Mutex
	webE2EESessions           map[*webE2EESession]struct{}
	localBrokerMu             sync.RWMutex
	localBroker               *realtime.Broker
	works                     http.Handler
	lanClient                 lanclient.Client
	sshPool                   *sshTunnelPool
	sshOps                    *sshRemoteOps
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
	loginMu                   sync.Mutex
	loginKnown                bool
	loginEnabled              bool
	loginCheck                func(string) bool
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
	h := &Host{works: works, nodes: map[string]*connectedNode{}, nodesChanged: make(chan struct{}, 1), pushWake: make(chan struct{}, 1), App: a, ctx: ctx, cancel: cancel, configChanged: make(chan struct{}, 1), lanTickets: map[string]int64{}}
	h.sshPool = newSSHTunnelPool(h.recordSSHPeerError)
	h.relayCloud = newRelayCloudManager(h)
	h.lanClient.DialCustom = h.dialCustomPeer
	h.lanClient.CanDialRelay = h.canDialRelayPeer
	h.lanClient.OnNetworkChanged = func() {
		relay.ResetTransportHints()
		if h.relayCloud != nil {
			h.relayCloud.OnNetworkChanged()
		}
	}
	h.loadDesktopPolicy()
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
	h.desktop.forwards.CloseAll()
	h.closePeerRealtime()
	if h.sshPool != nil {
		h.sshPool.CloseAll()
	}
	ClearPeerAddr(h.App.Store.Dir)
	h.cancel()
	h.wg.Wait()
}

func (h *Host) notifyHubPolicy(_ model.SharedScope, _ string) {
	h.policyVersion.Add(1)
}

func (h *Host) notifyHubPolicyAll(_ string) {
	h.policyVersion.Add(1)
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
		}
		h.mu.Unlock()
	}
	return list, nil
}

// SavedPeerListenAddr returns the persisted peer listener address when a
// headless node has opted into non-loopback intranet listening, or "".
func (h *Host) SavedPeerListenAddr(ctx context.Context) string {
	var raw string
	if err := h.App.Store.ReadDB().QueryRowContext(ctx, "SELECT value FROM settings WHERE key=?", peerListenAddrSetting).Scan(&raw); err != nil {
		return ""
	}
	return strings.TrimSpace(raw)
}

func (h *Host) savePeerListenAddr(ctx context.Context, bind string) error {
	bind = strings.TrimSpace(bind)
	return h.App.Store.Write(ctx, func(tx *sql.Tx) error {
		if bind == "" {
			_, err := tx.Exec("DELETE FROM settings WHERE key=?", peerListenAddrSetting)
			return err
		}
		_, err := tx.Exec("INSERT INTO settings(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value", peerListenAddrSetting, bind)
		return err
	})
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
				LANAddrs:  lan.allAddrs(),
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

type PairConfig struct {
	reciprocal *p.DirectPairReceipt
	Link       string        `json:"link,omitempty"`
	Access     p.AccessLevel `json:"access,omitempty"`
	ExposeAll  *bool         `json:"exposeAll,omitempty"`
	AgentIDs   []string      `json:"agentIds,omitempty"`
	NoControl  bool          `json:"noControl,omitempty"`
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
	params, direct, err := p.ParseDirectPairLink(in.Link)
	if err != nil {
		return scope, err
	}
	if !direct {
		return scope, errors.New("unsupported pairing link: use Lever Cloud, Blind Relay, or direct LAN pairing")
	}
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
func (h *Host) Unpair(ctx context.Context, scope model.SharedScope) error {
	st, err := stateFor(ctx, h.App.Store, scope)
	if err != nil {
		return err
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
