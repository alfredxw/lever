package relay

import (
	"context"
	"crypto/ed25519"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/quic-go/quic-go"
	"golang.org/x/time/rate"

	"lever/internal/pushclient"
	"lever/internal/tunnelmux"
)

// Mode selects how the relay authenticates hosts and clients.
type Mode string

const (
	// ModeCloud verifies short-lived EdDSA JWT tickets minted by lever-cloud
	// and reports node health & per-account byte usage back to lever-cloud.
	ModeCloud Mode = "cloud"
	// ModeStandalone authenticates devices using a static owner secret with no
	// control plane or database, replacing self-hosted lever-hub with a pure
	// zero-knowledge blind relay.
	ModeStandalone Mode = "standalone"

	quicMaxHandshakeBytes    = 16 << 10 // 16 KiB pre-auth QUICHandshake frame limit
	quicMaxPendingHandshakes = 256      // bounded concurrency for unauthenticated QUIC handshakes
)

// Config configures a Relay instance.
type Config struct {
	IssueTURN func(TURNLease) *TURNCredentials
	Mode      Mode

	// Identity & advertising metadata (required for cloud heartbeat reporting).
	RelayID           string
	Region            string
	PublicEndpoint    string
	Tier              string // "standard" | "pro"
	AdvertiseQUICPort int

	// Cloud mode settings.
	ControlPlaneOrigin  string
	SigningKeys         map[string]ed25519.PublicKey
	InternalToken       string
	ReportInterval      time.Duration
	JWKSRefreshInterval time.Duration

	// Standalone mode settings.
	Secret string

	// Optional zero-knowledge encrypted dropbox directory (empty disables dropbox).
	DropboxDir string
	DropboxTTL time.Duration

	// Optional zero-knowledge push relay provider.
	Push                 *pushclient.Providers
	MountLegacyPushAlias bool // Also serve POST /api/push-relay (used in pure cloud/standalone modes)

	// Allowed browser origins for web-e2ee-v1 CORS & WebSocket upgrades.
	CORSOrigins []string

	HTTPClient *http.Client
	Logger     *slog.Logger
}

type hostKey struct {
	accountID string
	hostID    string
}

type hostTunnel struct {
	turnRooms, turnBytes atomic.Int64
	key                  hostKey
	generation           int64
	session              tunnelmux.Session
	ctrl                 *tunnelmux.ControlConn
	dropboxWake          chan int
	maxBytes             int64
	turnBlocked          bool
	connected            time.Time
	cancel               context.CancelFunc

	mu      sync.Mutex
	bridges map[*activeBridge]struct{}

	invite enrollment // protected by mu, discarded on disconnect
}

func (h *hostTunnel) addBridge(b *activeBridge) {
	h.mu.Lock()
	h.bridges[b] = struct{}{}
	h.mu.Unlock()
}

func (h *hostTunnel) removeBridge(b *activeBridge) {
	h.mu.Lock()
	delete(h.bridges, b)
	h.mu.Unlock()
}

func (h *hostTunnel) bridgeCount() int {
	h.mu.Lock()
	n := len(h.bridges)
	h.mu.Unlock()
	return n
}

func (h *hostTunnel) drainAndClose(r *Relay, reason string, grace time.Duration) {
	if grace > 0 && h.bridgeCount() > 0 {
		deadline := time.Now().Add(grace)
		ticker := time.NewTicker(50 * time.Millisecond)
		defer ticker.Stop()
		for h.bridgeCount() > 0 && time.Now().Before(deadline) {
			if r != nil && r.isRevoked(h.key.accountID, h.key.hostID, h.connected.Unix()) {
				break
			}
			select {
			case <-h.session.CloseChan():
				goto done
			case <-ticker.C:
			}
		}
	}
done:
	h.closeWithNotice(reason)
}

func (h *hostTunnel) closeAllBridges() {
	h.mu.Lock()
	list := make([]*activeBridge, 0, len(h.bridges))
	for b := range h.bridges {
		list = append(list, b)
	}
	h.mu.Unlock()
	for _, b := range list {
		b.close()
	}
}

func (h *hostTunnel) closeBridgesForDevice(deviceID string) int {
	h.mu.Lock()
	var list []*activeBridge
	for b := range h.bridges {
		if b.clientDeviceID == deviceID {
			list = append(list, b)
		}
	}
	h.mu.Unlock()
	for _, b := range list {
		b.close()
	}
	return len(list)
}

const relayNoticeWriteTimeout = 2 * time.Second

func (h *hostTunnel) closeWithNotice(reason string) {
	sentNotice := false
	if reason != "" && h.ctrl != nil {
		sentNotice = h.ctrl.WriteFrameWithTimeout(ControlFrame{
			Type:      "revoke",
			HostID:    h.key.hostID,
			Reason:    reason,
			Timestamp: time.Now().Unix(),
		}, relayNoticeWriteTimeout) == nil
	}
	h.cancel()
	// A stalled SMUX stream may itself block sending FIN. Abort the
	// transport first if there is no successful notice to flush.
	if !sentNotice && h.session != nil {
		_ = h.session.Close()
	}
	h.closeAllBridges()
	if h.ctrl != nil {
		_ = h.ctrl.Close()
	}
	if sentNotice && h.session != nil {
		// Allow a brief flush window so QUIC CONNECTION_CLOSE does not race ahead
		// of the control stream's revoke frame before the host reads it.
		select {
		case <-h.session.CloseChan():
		case <-time.After(30 * time.Millisecond):
		}
		_ = h.session.Close()
	}
}

type activeBridge struct {
	accountID      string
	hostID         string
	clientDeviceID string
	cancel         context.CancelFunc
	closeOnce      sync.Once
	a, b           net.Conn
}

func (ab *activeBridge) close() {
	ab.closeOnce.Do(func() {
		if ab.cancel != nil {
			ab.cancel()
		}
		now := time.Now()
		for _, c := range []net.Conn{ab.a, ab.b} {
			if c == nil {
				continue
			}
			_ = c.SetDeadline(now)
			_ = c.Close()
		}
	})
}

type relayMetrics struct {
	activeHosts   atomic.Int64
	activeBridges atomic.Int64
	totalHosts    atomic.Int64
	totalBridges  atomic.Int64
	bytesIn       atomic.Int64
	bytesOut      atomic.Int64
	rejectedAuth  atomic.Int64
	quotaBlocked  atomic.Int64
	dropboxStored atomic.Int64
	pushDelivered atomic.Int64
	reportsSent   atomic.Int64
}

// Relay is Lever's stateless zero-knowledge blind relay.
type Relay struct {
	cfg        Config
	logger     *slog.Logger
	httpClient *http.Client
	keySet     *KeySet
	jti        *jtiCache
	usage      *usageTracker
	dropbox    *dropboxStore
	push       *pushclient.Providers
	corsSet    map[string]bool
	corsAny    bool
	startedAt  time.Time
	quicPort   atomic.Int32
	genSeq     atomic.Int64
	metrics    relayMetrics

	mu    sync.RWMutex
	hosts map[hostKey]*hostTunnel

	revokedMu sync.RWMutex
	revokedAt map[string]int64 // "acc:<aid>" or "dev:<aid>:<did>" -> unix revocation timestamp

	presenceNotifyCh chan struct{}
	quicAuthSem      chan struct{}

	bgCancel context.CancelFunc
	bgWG     sync.WaitGroup
}

var copyBufPool = sync.Pool{
	New: func() any {
		buf := make([]byte, 32<<10)
		return &buf
	},
}

// New validates cfg and constructs a Relay ready to serve HTTP/WS and QUIC.
func New(cfg Config) (*Relay, error) {
	if cfg.Mode == "" {
		return nil, errors.New("relay mode is required (cloud or standalone)")
	}
	if cfg.Mode != ModeCloud && cfg.Mode != ModeStandalone {
		return nil, fmt.Errorf("unsupported relay mode %q", cfg.Mode)
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	if cfg.HTTPClient == nil {
		cfg.HTTPClient = &http.Client{Timeout: 10 * time.Second}
	}
	if cfg.Tier == "" {
		cfg.Tier = "standard"
	}
	if cfg.ReportInterval <= 0 {
		cfg.ReportInterval = 30 * time.Second
	}
	if cfg.JWKSRefreshInterval <= 0 {
		cfg.JWKSRefreshInterval = 5 * time.Minute
	}
	cfg.ControlPlaneOrigin = strings.TrimRight(strings.TrimSpace(cfg.ControlPlaneOrigin), "/")
	cfg.PublicEndpoint = strings.TrimRight(strings.TrimSpace(cfg.PublicEndpoint), "/")

	if cfg.Mode == ModeCloud && cfg.ControlPlaneOrigin == "" && len(cfg.SigningKeys) == 0 {
		return nil, errors.New("cloud mode requires ControlPlaneOrigin or at least one SigningKey")
	}
	if cfg.Mode == ModeStandalone && strings.TrimSpace(cfg.Secret) == "" {
		return nil, errors.New("standalone mode requires Secret")
	}

	var dbx *dropboxStore
	if strings.TrimSpace(cfg.DropboxDir) != "" {
		var err error
		dbx, err = newDropboxStore(cfg.DropboxDir, cfg.DropboxTTL)
		if err != nil {
			return nil, fmt.Errorf("init dropbox: %w", err)
		}
	}

	corsSet := map[string]bool{}
	corsAny := false
	for _, raw := range cfg.CORSOrigins {
		o := strings.TrimRight(strings.TrimSpace(raw), "/")
		if o == "" {
			continue
		}
		if o == "*" {
			corsAny = true
			continue
		}
		corsSet[o] = true
	}

	r := &Relay{
		cfg:              cfg,
		logger:           cfg.Logger,
		httpClient:       cfg.HTTPClient,
		keySet:           newKeySet(cfg.ControlPlaneOrigin, cfg.SigningKeys, cfg.HTTPClient),
		jti:              newJTICache(),
		usage:            newUsageTracker(),
		dropbox:          dbx,
		push:             cfg.Push,
		corsSet:          corsSet,
		corsAny:          corsAny,
		startedAt:        time.Now().UTC(),
		hosts:            map[hostKey]*hostTunnel{},
		revokedAt:        map[string]int64{},
		presenceNotifyCh: make(chan struct{}, 1),
		quicAuthSem:      make(chan struct{}, quicMaxPendingHandshakes),
	}
	if cfg.AdvertiseQUICPort > 0 {
		r.quicPort.Store(int32(cfg.AdvertiseQUICPort))
	}
	return r, nil
}

// Start initializes control-plane JWKS discovery and launches background tasks
// (JWKS refresh, usage/heartbeat reporting, JTI & dropbox cleanup).
func (r *Relay) Start(ctx context.Context) error {
	if r.cfg.Mode == ModeCloud && r.cfg.ControlPlaneOrigin != "" {
		initCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
		err := r.keySet.Refresh(initCtx)
		cancel()
		if err != nil {
			if r.keySet.Count() == 0 {
				r.logger.Warn("initial control plane JWKS fetch failed; will retry in background", "error", err)
			}
		}
		hbCtx, cancelHB := context.WithTimeout(ctx, 8*time.Second)
		if err := r.ReportUsage(hbCtx, true); err != nil {
			r.logger.Warn("initial relay heartbeat failed", "error", err)
		}
		cancelHB()
	}

	bgCtx, cancel := context.WithCancel(ctx)
	r.bgCancel = cancel

	// Periodic JWKS refresh (cloud mode)
	if r.cfg.Mode == ModeCloud && r.cfg.ControlPlaneOrigin != "" {
		r.bgWG.Add(1)
		go func() {
			defer r.bgWG.Done()
			t := time.NewTicker(r.cfg.JWKSRefreshInterval)
			defer t.Stop()
			for {
				select {
				case <-bgCtx.Done():
					return
				case <-t.C:
					rCtx, c := context.WithTimeout(bgCtx, 8*time.Second)
					if err := r.keySet.Refresh(rCtx); err != nil {
						r.logger.Warn("JWKS refresh failed", "error", err)
					}
					c()
				}
			}
		}()

		// Periodic heartbeat + byte usage reporting + event-driven presence flush
		if r.cfg.InternalToken != "" {
			r.bgWG.Add(1)
			go func() {
				defer r.bgWG.Done()
				t := time.NewTicker(r.cfg.ReportInterval)
				defer t.Stop()
				for {
					select {
					case <-bgCtx.Done():
						return
					case <-r.presenceNotifyCh:
						// Coalesce burst reconnects for 400ms before pushing presence snapshot.
						timer := time.NewTimer(400 * time.Millisecond)
						select {
						case <-bgCtx.Done():
							timer.Stop()
							return
						case <-timer.C:
						}
						rCtx, c := context.WithTimeout(bgCtx, 10*time.Second)
						if err := r.ReportUsage(rCtx, true); err != nil {
							r.logger.Warn("event-driven presence report failed", "error", err)
						}
						c()
					case <-t.C:
						rCtx, c := context.WithTimeout(bgCtx, 10*time.Second)
						if err := r.ReportUsage(rCtx, true); err != nil {
							r.logger.Warn("usage report failed", "error", err)
						}
						c()
					}
				}
			}()
		}
	}

	// Periodic JTI cache, revocation watermark & dropbox TTL cleanup
	r.bgWG.Add(1)
	go func() {
		defer r.bgWG.Done()
		t := time.NewTicker(2 * time.Minute)
		defer t.Stop()
		for {
			select {
			case <-bgCtx.Done():
				return
			case <-t.C:
				nowUnix := time.Now().UTC().Unix()
				r.jti.prune(nowUnix)
				r.pruneRevocations(nowUnix)
				if r.dropbox != nil {
					r.dropbox.PruneAll()
				}
			}
		}
	}()

	return nil
}

// Shutdown drains active tunnels, flushes remaining usage deltas, and marks the
// relay node unhealthy with the control plane.
func (r *Relay) Shutdown(ctx context.Context) {
	if r.bgCancel != nil {
		r.bgCancel()
	}
	r.bgWG.Wait()

	r.mu.Lock()
	allHosts := make([]*hostTunnel, 0, len(r.hosts))
	for k, h := range r.hosts {
		allHosts = append(allHosts, h)
		delete(r.hosts, k)
	}
	r.mu.Unlock()
	if len(allHosts) > 0 {
		done := make(chan struct{})
		go func() {
			defer close(done)
			var wg sync.WaitGroup
			wg.Add(len(allHosts))
			for _, h := range allHosts {
				go func(ht *hostTunnel) {
					defer wg.Done()
					ht.closeWithNotice("relay shutting down")
				}(h)
			}
			wg.Wait()
		}()
		select {
		case <-done:
		case <-ctx.Done():
		}
	}

	if err := r.ReportUsage(ctx, false); err != nil {
		r.logger.Warn("final usage flush failed", "error", err)
	}
}

// SetQUICPort records the bound UDP QUIC port for health and heartbeat reporting.
func (r *Relay) SetQUICPort(port int) {
	r.quicPort.Store(int32(port))
}

// Handler returns the HTTP handler serving all /relay/v1/* endpoints.
func (r *Relay) Handler() http.Handler {
	mux := http.NewServeMux()
	r.RegisterRoutes(mux, true)
	return r.wrapMiddleware(mux)
}

// RegisterRoutes mounts /relay/v1/* endpoints onto mux. When standaloneRoot is
// true, top-level /health and /healthz (and optional /api/push-relay) are also mounted.
func (r *Relay) RegisterRoutes(mux *http.ServeMux, standaloneRoot bool) {
	if r.cfg.Mode == ModeStandalone {
		mux.HandleFunc("POST /relay/v1/enroll/issue", r.issueEnrollment)
		mux.HandleFunc("POST /relay/v1/enroll/redeem", r.redeemEnrollment)
	}
	mux.HandleFunc("POST /relay/v1/turn", r.handleTURN)
	mux.HandleFunc("GET /relay/v1/health", r.handleHealth)
	mux.HandleFunc("GET /relay/v1/metrics", r.handleMetrics)
	mux.HandleFunc("GET /relay/v1/host", r.handleHostWS)
	mux.HandleFunc("GET /relay/v1/connect", r.handleConnectWS)
	mux.HandleFunc("GET /relay/v1/hosts", r.handleListHosts)
	mux.HandleFunc("GET /relay/v1/hosts/{id}", r.handleHostStatus)
	mux.HandleFunc("POST /relay/v1/dropbox/{hostId}", r.handleDropboxPut)
	mux.HandleFunc("GET /relay/v1/dropbox", r.handleDropboxList)
	mux.HandleFunc("GET /relay/v1/dropbox/{itemId}", r.handleDropboxGet)
	mux.HandleFunc("DELETE /relay/v1/dropbox/{itemId}", r.handleDropboxDelete)
	mux.HandleFunc("GET /relay/v1/push/config", r.handlePushConfig)
	mux.HandleFunc("POST /relay/v1/push", r.handlePush)
	mux.HandleFunc("POST /relay/v1/internal/disconnect", r.handleInternalDisconnect)
	mux.HandleFunc("POST /relay/v1/internal/notify-devices", r.handleInternalNotifyDevices)

	if standaloneRoot {
		mux.HandleFunc("GET /health", r.handleHealth)
		mux.HandleFunc("GET /healthz", r.handleHealth)
		if r.cfg.MountLegacyPushAlias {
			mux.HandleFunc("POST /api/push-relay", r.handlePush)
		}
	}
}

// WrapHandler wraps mux with Relay security headers and CORS preflight handling.
func (r *Relay) wrapMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Cache-Control", "no-store")

		if origin := strings.TrimRight(strings.TrimSpace(req.Header.Get("Origin")), "/"); origin != "" {
			if r.originAllowed(origin, req.Host) {
				w.Header().Set("Access-Control-Allow-Origin", origin)
				w.Header().Set("Vary", "Origin")
				w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
				w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type, X-Lever-Device-ID, X-Lever-Target-Host, X-Lever-Protocol, X-Lever-Dropbox-Kind")
				w.Header().Set("Access-Control-Max-Age", "86400")
			}
			if req.Method == http.MethodOptions {
				if !r.originAllowed(origin, req.Host) {
					writeError(w, http.StatusForbidden, "origin not allowed")
					return
				}
				w.WriteHeader(http.StatusNoContent)
				return
			}
		}
		next.ServeHTTP(w, req)
	})
}

func (r *Relay) originAllowed(origin, reqHost string) bool {
	if origin == "" {
		return true
	}
	if r.corsAny || r.corsSet[origin] {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	return strings.EqualFold(u.Host, reqHost)
}

func (r *Relay) wsAcceptOptions(req *http.Request, matchedSubproto string) *websocket.AcceptOptions {
	opts := &websocket.AcceptOptions{}
	if matchedSubproto != "" {
		opts.Subprotocols = []string{matchedSubproto}
	}
	if r.corsAny {
		opts.InsecureSkipVerify = true
	} else if len(r.corsSet) > 0 {
		patterns := make([]string, 0, len(r.corsSet)+1)
		if req.Host != "" {
			patterns = append(patterns, req.Host)
		}
		for o := range r.corsSet {
			if u, err := url.Parse(o); err == nil && u.Host != "" {
				patterns = append(patterns, u.Host)
			}
		}
		opts.OriginPatterns = patterns
	}
	return opts
}

// --- Health & Metrics ---

func (r *Relay) handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":             true,
		"service":        "lever-relay",
		"mode":           r.cfg.Mode,
		"relayId":        r.cfg.RelayID,
		"region":         r.cfg.Region,
		"tier":           r.cfg.Tier,
		"quicPort":       int(r.quicPort.Load()),
		"activeHosts":    r.metrics.activeHosts.Load(),
		"activeBridges":  r.metrics.activeBridges.Load(),
		"jwksKeys":       r.keySet.Count(),
		"dropboxEnabled": r.dropbox != nil,
		"pushEnabled":    r.push != nil,
		"uptimeSeconds":  int64(time.Since(r.startedAt).Seconds()),
	})
}

func (r *Relay) handleMetrics(w http.ResponseWriter, req *http.Request) {
	if r.cfg.InternalToken != "" || (r.cfg.Mode == ModeStandalone && r.cfg.Secret != "") {
		tok := bearerToken(req)
		if !constantTimeSecretMatch(tok, r.cfg.InternalToken) &&
			!(r.cfg.Mode == ModeStandalone && constantTimeSecretMatch(tok, r.cfg.Secret)) {
			writeError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
	}
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	fmt.Fprintf(w, "lever_relay_active_hosts %d\n", r.metrics.activeHosts.Load())
	fmt.Fprintf(w, "lever_relay_active_bridges %d\n", r.metrics.activeBridges.Load())
	fmt.Fprintf(w, "lever_relay_total_hosts %d\n", r.metrics.totalHosts.Load())
	fmt.Fprintf(w, "lever_relay_total_bridges %d\n", r.metrics.totalBridges.Load())
	fmt.Fprintf(w, "lever_relay_bytes_in_total %d\n", r.metrics.bytesIn.Load())
	fmt.Fprintf(w, "lever_relay_bytes_out_total %d\n", r.metrics.bytesOut.Load())
	fmt.Fprintf(w, "lever_relay_rejected_auth_total %d\n", r.metrics.rejectedAuth.Load())
	fmt.Fprintf(w, "lever_relay_quota_blocked_total %d\n", r.metrics.quotaBlocked.Load())
	fmt.Fprintf(w, "lever_relay_dropbox_stored_total %d\n", r.metrics.dropboxStored.Load())
	fmt.Fprintf(w, "lever_relay_push_delivered_total %d\n", r.metrics.pushDelivered.Load())
	fmt.Fprintf(w, "lever_relay_usage_reports_total %d\n", r.metrics.reportsSent.Load())
}

// --- Host presence query ---

func (r *Relay) handleListHosts(w http.ResponseWriter, req *http.Request) {
	if r.cfg.Mode != ModeStandalone {
		writeError(w, http.StatusNotFound, "host listing is only enabled in standalone mode")
		return
	}
	tok, _ := extractRequestTicket(req)
	if !constantTimeSecretMatch(tok, r.cfg.Secret) {
		r.metrics.rejectedAuth.Add(1)
		writeError(w, http.StatusUnauthorized, "invalid relay secret")
		return
	}
	type hostInfo struct {
		HostID      string `json:"hostId"`
		ConnectedAt int64  `json:"connectedAt"`
		Transport   string `json:"transport"`
	}
	r.mu.RLock()
	out := make([]hostInfo, 0, len(r.hosts))
	for k, h := range r.hosts {
		if k.accountID == StandaloneAccountID {
			out = append(out, hostInfo{
				HostID:      k.hostID,
				ConnectedAt: h.connected.Unix(),
				Transport:   h.session.Transport(),
			})
		}
	}
	r.mu.RUnlock()
	writeJSON(w, http.StatusOK, map[string]any{"hosts": out})
}

func (r *Relay) handleHostStatus(w http.ResponseWriter, req *http.Request) {
	hostID := strings.TrimSpace(req.PathValue("id"))
	tok, _ := extractRequestTicket(req)
	deviceID := strings.TrimSpace(req.Header.Get("X-Lever-Device-ID"))
	if deviceID == "" {
		deviceID = strings.TrimSpace(req.URL.Query().Get("deviceId"))
	}
	p, status, err := r.authenticate(req.Context(), ActionConnect, tok, deviceID, hostID, ProtocolMTLS, false)
	if err != nil {
		writeError(w, status, err.Error())
		return
	}
	if p.TargetHostID != hostID {
		writeError(w, http.StatusForbidden, "ticket target host mismatch")
		return
	}
	r.mu.RLock()
	h := r.hosts[hostKey{accountID: p.AccountID, hostID: hostID}]
	r.mu.RUnlock()
	resp := map[string]any{
		"hostId": hostID,
		"online": h != nil,
	}
	if h != nil {
		resp["transport"] = h.session.Transport()
		resp["connectedAt"] = h.connected.Unix()
	}
	writeJSON(w, http.StatusOK, resp)
}

// --- Internal revocation / forced disconnect ---

func (r *Relay) handleInternalDisconnect(w http.ResponseWriter, req *http.Request) {
	if r.cfg.InternalToken == "" && r.cfg.Mode == ModeCloud {
		writeError(w, http.StatusServiceUnavailable, "internal disconnect disabled")
		return
	}
	tok := bearerToken(req)
	if !constantTimeSecretMatch(tok, r.cfg.InternalToken) &&
		!(r.cfg.Mode == ModeStandalone && constantTimeSecretMatch(tok, r.cfg.Secret)) {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var in struct {
		AccountID string `json:"accountId"`
		DeviceID  string `json:"deviceId,omitempty"`
		Reason    string `json:"reason,omitempty"`
	}
	if err := decodeJSONLimit(req, &in, 16<<10); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if r.cfg.Mode == ModeStandalone && in.AccountID == "" {
		in.AccountID = StandaloneAccountID
	}
	if in.AccountID == "" {
		writeError(w, http.StatusBadRequest, "accountId is required")
		return
	}
	if in.Reason == "" {
		in.Reason = "revoked"
	}
	hostsClosed, bridgesClosed := r.Disconnect(in.AccountID, in.DeviceID, in.Reason)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":            true,
		"hostsClosed":   hostsClosed,
		"bridgesClosed": bridgesClosed,
	})
}

func (r *Relay) handleInternalNotifyDevices(w http.ResponseWriter, req *http.Request) {
	if r.cfg.InternalToken == "" && r.cfg.Mode == ModeCloud {
		writeError(w, http.StatusServiceUnavailable, "internal notify disabled")
		return
	}
	tok := bearerToken(req)
	if !constantTimeSecretMatch(tok, r.cfg.InternalToken) &&
		!(r.cfg.Mode == ModeStandalone && constantTimeSecretMatch(tok, r.cfg.Secret)) {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var in struct {
		AccountID       string `json:"accountId"`
		ExcludeDeviceID string `json:"excludeDeviceId,omitempty"`
		Reason          string `json:"reason,omitempty"`
	}
	if err := decodeJSONLimit(req, &in, 16<<10); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if r.cfg.Mode == ModeStandalone && in.AccountID == "" {
		in.AccountID = StandaloneAccountID
	}
	if in.AccountID == "" {
		writeError(w, http.StatusBadRequest, "accountId is required")
		return
	}
	notified := r.NotifyDevicesChanged(in.AccountID, in.ExcludeDeviceID, in.Reason)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"notified": notified,
	})
}

// NotifyDevicesChanged sends a lightweight devices_changed control frame to
// online host tunnels of accountID (except excludeDeviceID) so they immediately
// sync pending device endorsements or clear resolved ones.
func (r *Relay) NotifyDevicesChanged(accountID, excludeDeviceID, reason string) int {
	type targetHost struct {
		hostID string
		tunnel *hostTunnel
	}
	var targets []targetHost
	r.mu.RLock()
	for k, h := range r.hosts {
		if k.accountID != accountID {
			continue
		}
		if excludeDeviceID != "" && k.hostID == excludeDeviceID {
			continue
		}
		targets = append(targets, targetHost{hostID: k.hostID, tunnel: h})
	}
	r.mu.RUnlock()

	if reason == "" {
		reason = "devices_changed"
	}
	now := time.Now().Unix()
	var notified atomic.Int64
	var wg sync.WaitGroup
	for _, t := range targets {
		if t.tunnel.ctrl == nil {
			continue
		}
		wg.Add(1)
		go func(t targetHost) {
			defer wg.Done()
			if err := t.tunnel.ctrl.WriteFrameWithTimeout(ControlFrame{
				Type:      "devices_changed",
				HostID:    t.hostID,
				Reason:    reason,
				Timestamp: now,
			}, relayNoticeWriteTimeout); err == nil {
				notified.Add(1)
			}
		}(t)
	}
	wg.Wait()
	return int(notified.Load())
}

func (r *Relay) notifyPresenceChanged() {
	if r.presenceNotifyCh == nil {
		return
	}
	select {
	case r.presenceNotifyCh <- struct{}{}:
	default:
	}
}

func (r *Relay) recordRevocation(accountID, deviceID string) {
	nowUnix := time.Now().UTC().Unix()
	r.revokedMu.Lock()
	if deviceID == "" {
		r.revokedAt["acc:"+accountID] = nowUnix
	} else {
		r.revokedAt["dev:"+accountID+":"+deviceID] = nowUnix
	}
	r.revokedMu.Unlock()
}

func (r *Relay) isRevoked(accountID, deviceID string, issuedAtUnix int64) bool {
	if accountID == "" {
		return false
	}
	r.revokedMu.RLock()
	defer r.revokedMu.RUnlock()
	if ts, ok := r.revokedAt["acc:"+accountID]; ok && issuedAtUnix <= ts {
		return true
	}
	if deviceID != "" {
		if ts, ok := r.revokedAt["dev:"+accountID+":"+deviceID]; ok && issuedAtUnix <= ts {
			return true
		}
	}
	return false
}

func (r *Relay) pruneRevocations(nowUnix int64) {
	// Retain revocation watermarks slightly longer than max 24h Host Lease TTL.
	const maxRetentionSeconds = 26 * 3600
	r.revokedMu.Lock()
	for k, ts := range r.revokedAt {
		if nowUnix-ts > maxRetentionSeconds {
			delete(r.revokedAt, k)
		}
	}
	r.revokedMu.Unlock()
}

// Disconnect immediately severs active host tunnels and/or client bridges for an
// account or specific device. Used when devices are revoked or accounts suspended.
func (r *Relay) Disconnect(accountID, deviceID, reason string) (hostsClosed, bridgesClosed int) {
	if r.cfg.Mode == ModeCloud && accountID != "" {
		r.recordRevocation(accountID, deviceID)
	}
	var toCloseHosts []*hostTunnel
	var remainingAccountHosts []*hostTunnel

	r.mu.Lock()
	for k, h := range r.hosts {
		if k.accountID != accountID {
			continue
		}
		if deviceID == "" || k.hostID == deviceID {
			toCloseHosts = append(toCloseHosts, h)
			delete(r.hosts, k)
		} else {
			remainingAccountHosts = append(remainingAccountHosts, h)
		}
	}
	r.mu.Unlock()

	var closeWG sync.WaitGroup
	for _, h := range toCloseHosts {
		h.mu.Lock()
		bridgesClosed += len(h.bridges)
		h.mu.Unlock()
		hostsClosed++
		closeWG.Add(1)
		go func(ht *hostTunnel) {
			defer closeWG.Done()
			ht.closeWithNotice(reason)
		}(h)
	}
	closeWG.Wait()
	if hostsClosed > 0 {
		r.notifyPresenceChanged()
	}
	if deviceID != "" {
		for _, h := range remainingAccountHosts {
			bridgesClosed += h.closeBridgesForDevice(deviceID)
		}
	}
	return hostsClosed, bridgesClosed
}

// --- WebSocket Host & Client Endpoints ---

func (r *Relay) handleHostWS(w http.ResponseWriter, req *http.Request) {
	token, matchedSubproto := extractRequestTicket(req)
	deviceID := strings.TrimSpace(req.Header.Get("X-Lever-Device-ID"))
	if deviceID == "" {
		deviceID = strings.TrimSpace(req.URL.Query().Get("deviceId"))
	}
	p, status, err := r.authenticate(req.Context(), ActionHost, token, deviceID, "", "", false)
	if err != nil {
		writeError(w, status, err.Error())
		return
	}
	ws, err := websocket.Accept(w, req, r.wsAcceptOptions(req, matchedSubproto))
	if err != nil {
		return
	}
	defer ws.CloseNow()

	conn := tunnelmux.WebSocketNetConn(req.Context(), ws)
	session, err := tunnelmux.NewSMUXClient(conn)
	if err != nil {
		return
	}
	defer session.Close()

	ctrlStream, err := session.OpenStream(req.Context())
	if err != nil {
		return
	}
	ctrl := tunnelmux.NewControlConn(ctrlStream)
	r.serveHostTunnel(req.Context(), p, session, ctrl)
}

func (r *Relay) handleConnectWS(w http.ResponseWriter, req *http.Request) {
	token, matchedSubproto := extractRequestTicket(req)
	deviceID := strings.TrimSpace(req.Header.Get("X-Lever-Device-ID"))
	if deviceID == "" {
		deviceID = strings.TrimSpace(req.URL.Query().Get("deviceId"))
	}
	targetHostID := strings.TrimSpace(req.Header.Get("X-Lever-Target-Host"))
	if targetHostID == "" {
		targetHostID = strings.TrimSpace(req.URL.Query().Get("targetHostId"))
	}
	proto := strings.TrimSpace(req.Header.Get("X-Lever-Protocol"))
	if proto == "" {
		proto = strings.TrimSpace(req.URL.Query().Get("protocol"))
	}

	p, status, err := r.authenticate(req.Context(), ActionConnect, token, deviceID, targetHostID, proto, true)
	if err != nil {
		writeError(w, status, err.Error())
		return
	}
	host := r.lookupHost(p.AccountID, p.TargetHostID)
	if host == nil {
		writeError(w, http.StatusServiceUnavailable, "target host is offline")
		return
	}
	if err := r.consumeConnectTicket(p); err != nil {
		writeError(w, http.StatusUnauthorized, err.Error())
		return
	}

	ws, err := websocket.Accept(w, req, r.wsAcceptOptions(req, matchedSubproto))
	if err != nil {
		return
	}
	defer ws.CloseNow()

	clientConn := &wsBridgeConn{
		Conn: tunnelmux.WebSocketNetConn(req.Context(), ws),
		ws:   ws,
	}
	if err := r.bridgeClientToHost(req.Context(), p, host, clientConn); err != nil {
		_ = ws.Close(websocket.StatusGoingAway, err.Error())
	}
}

type wsBridgeConn struct {
	net.Conn
	ws *websocket.Conn
}

// CloseWrite triggers a WebSocket NormalClosure frame asynchronously so a clean
// host EOF reaches healthy clients without blocking bridge teardown for 5-10s
// inside coder/websocket's close handshake when the client socket is dead.
func (c *wsBridgeConn) CloseWrite() error {
	go func() {
		_ = c.ws.Close(websocket.StatusNormalClosure, "")
	}()
	return nil
}

// --- QUIC Listener & Connection Handler ---

// ServeQUIC accepts QUIC connections negotiated with QUICALPN ("lever-relay/1").
func (r *Relay) ServeQUIC(ctx context.Context, addr string, tlsCfg *tls.Config) error {
	ln, err := tunnelmux.ListenQUICProtos(addr, tlsCfg, []string{QUICALPN})
	if err != nil {
		return err
	}
	defer ln.Close()
	if udpAddr, ok := ln.Addr().(*net.UDPAddr); ok && udpAddr.Port > 0 {
		r.SetQUICPort(udpAddr.Port)
		defer r.SetQUICPort(0)
	}
	go func() {
		<-ctx.Done()
		_ = ln.Close()
	}()
	for {
		conn, err := ln.Accept(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		if r.quicAuthSem != nil {
			select {
			case r.quicAuthSem <- struct{}{}:
				go r.handleQUICConn(ctx, conn, true)
			default:
				r.metrics.rejectedAuth.Add(1)
				_ = conn.CloseWithError(0x100, "too many pending handshakes")
			}
		} else {
			go r.handleQUICConn(ctx, conn, false)
		}
	}
}

func (r *Relay) handleQUICConn(parent context.Context, conn *quic.Conn, heldAuthSlot bool) {
	releaseAuthSlot := func() {
		if heldAuthSlot {
			heldAuthSlot = false
			<-r.quicAuthSem
		}
	}
	defer releaseAuthSlot()
	defer func() {
		if rec := recover(); rec != nil {
			r.logger.Error("QUIC relay panic", "remote", conn.RemoteAddr().String(), "panic", rec)
		}
	}()
	ctx, cancel := context.WithCancel(parent)
	defer cancel()

	session := tunnelmux.NewQUICSession(conn)
	defer session.Close()

	authTimer := time.AfterFunc(10*time.Second, func() { _ = session.Close() })
	st, err := session.Accept()
	authTimer.Stop()
	if err != nil {
		return
	}
	ctrl := tunnelmux.NewControlConn(st)
	_ = ctrl.SetReadDeadline(time.Now().Add(10 * time.Second))
	var hs QUICHandshake
	if err := ctrl.ReadFrameLimit(&hs, quicMaxHandshakeBytes); err != nil {
		return
	}
	_ = ctrl.SetReadDeadline(time.Time{})

	if hs.Action == ActionHost {
		p, status, err := r.authenticate(ctx, hs.Action, hs.Ticket, hs.DeviceID, hs.TargetHostID, hs.Protocol, false)
		if err != nil {
			r.rejectQUICStream(st, ctrl, status, err.Error())
			return
		}
		releaseAuthSlot()
		if err := ctrl.WriteFrame(QUICReply{OK: true, RelayID: r.cfg.RelayID}); err != nil {
			return
		}
		r.serveHostTunnel(ctx, p, session, ctrl)
		return
	}

	if hs.Action != ActionConnect {
		r.rejectQUICStream(st, ctrl, http.StatusBadRequest, "unsupported action")
		return
	}

	// Authenticate Stream #1 synchronously BEFORE entering the multiplexed
	// session.Accept() loop so unauthenticated callers can never open additional
	// streams or hold open a QUIC session; any auth/ticket failure closes session
	// immediately, whereas a transient 503 (target host offline) rejects only
	// Stream #1 so the authenticated session remains usable for other hosts.
	p, status, err := r.authenticate(ctx, hs.Action, hs.Ticket, hs.DeviceID, hs.TargetHostID, hs.Protocol, true)
	if err != nil {
		r.rejectQUICStream(st, ctrl, status, err.Error())
		return
	}
	releaseAuthSlot()

	var wg sync.WaitGroup
	host := r.lookupHost(p.AccountID, p.TargetHostID)
	if host == nil {
		r.rejectQUICStream(st, ctrl, http.StatusServiceUnavailable, "target host is offline")
		_ = st.Close()
	} else {
		if err := r.consumeConnectTicket(p); err != nil {
			r.rejectQUICStream(st, ctrl, http.StatusUnauthorized, err.Error())
			return
		}
		if err := ctrl.WriteFrame(QUICReply{OK: true, RelayID: r.cfg.RelayID}); err != nil {
			_ = st.Close()
			return
		}
		_ = st.SetDeadline(time.Time{})

		// ActionConnect over QUIC supports multiplexing multiple blind streams over
		// one authenticated QUIC connection. Each subsequent stream carries its own
		// QUICHandshake and receives QUICReply before raw byte bridging starts.
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer st.Close()
			_ = r.bridgeClientToHost(ctx, p, host, st)
		}()
	}
	for {
		nextSt, err := session.Accept()
		if err != nil {
			break
		}
		wg.Add(1)
		go func(stream net.Conn) {
			defer wg.Done()
			c := tunnelmux.NewControlConn(stream)
			_ = c.SetReadDeadline(time.Now().Add(10 * time.Second))
			var nextHS QUICHandshake
			if err := c.ReadFrameLimit(&nextHS, quicMaxHandshakeBytes); err != nil {
				_ = stream.Close()
				return
			}
			_ = c.SetReadDeadline(time.Time{})
			if nextHS.Action != ActionConnect {
				r.rejectQUICStream(stream, c, http.StatusBadRequest, "expected connect action")
				return
			}
			r.handleQUICConnectStream(ctx, stream, c, nextHS)
		}(nextSt)
	}
	wg.Wait()
}

func (r *Relay) rejectQUICStream(st net.Conn, ctrl *tunnelmux.ControlConn, status int, msg string) {
	_ = ctrl.WriteFrame(QUICReply{OK: false, Status: status, Error: msg})
	if hc, ok := st.(interface{ CloseWrite() error }); ok {
		_ = hc.CloseWrite()
	} else {
		_ = ctrl.Close()
	}
	_ = st.SetReadDeadline(time.Now().Add(250 * time.Millisecond))
	var drain [1]byte
	_, _ = st.Read(drain[:])
	_ = st.Close()
}

func (r *Relay) handleQUICConnectStream(ctx context.Context, st net.Conn, ctrl *tunnelmux.ControlConn, hs QUICHandshake) {
	defer st.Close()
	p, status, err := r.authenticate(ctx, hs.Action, hs.Ticket, hs.DeviceID, hs.TargetHostID, hs.Protocol, true)
	if err != nil {
		r.rejectQUICStream(st, ctrl, status, err.Error())
		return
	}
	host := r.lookupHost(p.AccountID, p.TargetHostID)
	if host == nil {
		r.rejectQUICStream(st, ctrl, http.StatusServiceUnavailable, "target host is offline")
		return
	}
	if err := r.consumeConnectTicket(p); err != nil {
		r.rejectQUICStream(st, ctrl, http.StatusUnauthorized, err.Error())
		return
	}
	if err := ctrl.WriteFrame(QUICReply{OK: true, RelayID: r.cfg.RelayID}); err != nil {
		return
	}
	_ = st.SetDeadline(time.Time{})
	_ = r.bridgeClientToHost(ctx, p, host, st)
}

// --- Host Tunnel Lifecycle ---

func (r *Relay) serveHostTunnel(parent context.Context, p authPrincipal, session tunnelmux.Session, ctrl *tunnelmux.ControlConn) {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()

	key := hostKey{accountID: p.AccountID, hostID: p.DeviceID}
	ht := &hostTunnel{
		key:         key,
		generation:  r.genSeq.Add(1),
		session:     session,
		ctrl:        ctrl,
		dropboxWake: make(chan int, 1),
		maxBytes:    p.MaxBytes,
		turnBlocked: p.TurnBlocked,
		connected:   time.Now().UTC(),
		cancel:      cancel,
		bridges:     map[*activeBridge]struct{}{},
	}

	r.mu.Lock()
	old := r.hosts[key]
	r.hosts[key] = ht
	r.mu.Unlock()
	if old != nil {
		if old.bridgeCount() == 0 {
			go old.closeWithNotice("replaced by newer tunnel")
		} else {
			go old.drainAndClose(r, "replaced by newer tunnel", 5*time.Second)
		}
	}

	r.metrics.activeHosts.Add(1)
	r.metrics.totalHosts.Add(1)
	r.notifyPresenceChanged()
	defer func() {
		r.metrics.activeHosts.Add(-1)
		r.mu.Lock()
		removed := false
		if r.hosts[key] == ht {
			delete(r.hosts, key)
			removed = true
		}
		r.mu.Unlock()
		if removed {
			r.notifyPresenceChanged()
		}
		ht.closeAllBridges()
		_ = ctrl.Close()
		_ = session.Close()
	}()

	pending := 0
	if r.dropbox != nil {
		pending = r.dropbox.PendingCount(p.AccountID, p.DeviceID)
	}
	hello := ControlFrame{
		Type:           "hello",
		RelayID:        r.cfg.RelayID,
		HostID:         p.DeviceID,
		MaxBytes:       p.MaxBytes,
		DropboxEnabled: r.dropbox != nil,
		PushEnabled:    r.push != nil,
		PendingDropbox: pending,
		Timestamp:      time.Now().Unix(),
	}
	if err := ctrl.WriteFrame(hello); err != nil {
		return
	}

	// Keepalive and coalesced dropbox notifications share one writer.
	go func() {
		var pendingNotice int
		ticker := time.NewTicker(20 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-session.CloseChan():
				cancel()
				_ = ctrl.Close()
				return
			case pendingNotice = <-ht.dropboxWake:
			case <-ticker.C:
				if err := ctrl.WriteFrame(ControlFrame{Type: "ping", Timestamp: time.Now().Unix()}); err != nil {
					cancel()
					_ = ctrl.Close()
					_ = session.Close()
					return
				}
			}
			// On timeout, retry on the next ping or upload without spinning.
			if pendingNotice > 0 {
				err := ctrl.WriteFrameWithTimeout(ControlFrame{
					Type: "dropbox_notify", HostID: key.hostID,
					PendingDropbox: pendingNotice, Timestamp: time.Now().Unix(),
				}, relayNoticeWriteTimeout)
				if err == nil {
					pendingNotice = 0
				}
			}
		}
	}()

	// Control frame read loop
	for {
		_ = ctrl.SetReadDeadline(time.Now().Add(50 * time.Second))
		var frame ControlFrame
		if err := ctrl.ReadFrame(&frame); err != nil {
			return
		}
		if frame.Type == "ping" {
			if err := ctrl.WriteFrame(ControlFrame{Type: "pong", Timestamp: time.Now().Unix()}); err != nil {
				return
			}
		}
	}
}

func (r *Relay) lookupHost(accountID, hostID string) *hostTunnel {
	r.mu.RLock()
	h := r.hosts[hostKey{accountID: accountID, hostID: hostID}]
	r.mu.RUnlock()
	return h
}

func (r *Relay) notifyHostDropbox(accountID, hostID string, pending int) {
	h := r.lookupHost(accountID, hostID)
	if h == nil || h.ctrl == nil {
		return
	}
	// One wake drains all pending items. Coalesce bursts behind the hello
	// frame instead of creating a goroutine for every upload.
	select {
	case h.dropboxWake <- pending:
	default:
	}
}

// --- Zero-Knowledge Bidirectional Blind Stream Bridge ---

func (r *Relay) bridgeClientToHost(parent context.Context, p authPrincipal, host *hostTunnel, clientConn net.Conn) error {
	openCtx, openCancel := context.WithTimeout(parent, 10*time.Second)
	hostStream, err := host.session.OpenStream(openCtx)
	openCancel()
	if err != nil {
		return errors.New("failed to open stream to target host")
	}

	setConnDeadline(hostStream, 5*time.Second)
	err = WritePreamble(hostStream, StreamPreamble{
		Version:        1,
		AccountID:      p.AccountID,
		ClientDeviceID: p.DeviceID,
		Protocol:       p.Protocol,
	})
	setConnDeadline(hostStream, 0)
	if err != nil {
		_ = hostStream.Close()
		return errors.New("failed to initialize host stream")
	}

	bridgeCtx, cancel := context.WithCancel(parent)
	ab := &activeBridge{
		accountID:      p.AccountID,
		hostID:         p.TargetHostID,
		clientDeviceID: p.DeviceID,
		cancel:         cancel,
		a:              clientConn,
		b:              hostStream,
	}
	host.addBridge(ab)
	r.metrics.activeBridges.Add(1)
	r.metrics.totalBridges.Add(1)
	defer func() {
		host.removeBridge(ab)
		r.metrics.activeBridges.Add(-1)
		ab.close()
	}()

	// Enforce per-session byte cap and/or soft rate-limiting when ticket specifies them.
	// When RateLimitBPS > 0:
	//   - If MaxBytes == 0, soft rate-limiting applies immediately (stream stays connected).
	//   - If MaxBytes > 0, full speed applies until budget reaches 0, then smoothly
	//     transitions in-flight to soft rate-limiting instead of dropping the connection.
	var budget atomic.Int64
	limit := p.MaxBytes
	if limit > 0 {
		budget.Store(limit)
	}
	var softLimiter *rate.Limiter
	if p.RateLimitBPS > 0 {
		burst := int(p.RateLimitBPS) * 2
		if burst < 64<<10 {
			burst = 64 << 10
		}
		if burst > 4<<20 {
			burst = 4 << 20
		}
		softLimiter = rate.NewLimiter(rate.Limit(p.RateLimitBPS), burst)
	}

	type copyResult struct {
		dir string
		err error
	}
	done := make(chan copyResult, 2)

	copyDir := func(dir string, dst, src net.Conn, inbound bool) {
		bufPtr := copyBufPool.Get().(*[]byte)
		defer copyBufPool.Put(bufPtr)
		w := &meteredWriter{
			ctx:         bridgeCtx,
			dst:         dst,
			relay:       r,
			accountID:   p.AccountID,
			inbound:     inbound,
			enforced:    limit > 0,
			remaining:   &budget,
			softLimiter: softLimiter,
		}
		_, err := io.CopyBuffer(w, src, *bufPtr)
		done <- copyResult{dir: dir, err: err}
	}

	go copyDir("c2h", hostStream, clientConn, true)
	go copyDir("h2c", clientConn, hostStream, false)

	// Wait for either direction to finish or external cancellation/revocation.
	var first copyResult
	select {
	case <-bridgeCtx.Done():
		ab.close()
		<-done
		<-done
		return bridgeCtx.Err()
	case first = <-done:
	}

	// Propagate half-close cleanly when supported, otherwise tear down both sides
	// promptly so non-half-closeable transports (e.g. WebSocket) never hang.
	type halfCloser interface{ CloseWrite() error }
	if first.err == nil {
		var peer net.Conn
		if first.dir == "c2h" {
			peer = hostStream
		} else {
			peer = clientConn
		}
		if hc, ok := peer.(halfCloser); ok {
			_ = hc.CloseWrite()
			select {
			case <-done:
				return nil
			case <-bridgeCtx.Done():
				ab.close()
				<-done
				return bridgeCtx.Err()
			case <-time.After(3 * time.Second):
				ab.close()
				<-done
				return nil
			}
		}
	}

	ab.close()
	second := <-done
	if errors.Is(first.err, errQuotaExceeded) || errors.Is(second.err, errQuotaExceeded) {
		r.metrics.quotaBlocked.Add(1)
		return errQuotaExceeded
	}
	return nil
}

var errQuotaExceeded = errors.New("relay bandwidth quota exceeded")

const bridgeWriteTimeout = 30 * time.Second

type meteredWriter struct {
	ctx              context.Context
	dst              io.Writer
	relay            *Relay
	accountID        string
	inbound          bool
	enforced         bool
	remaining        *atomic.Int64
	softLimiter      *rate.Limiter
	lastDeadlineBump time.Time
}

func waitRateTokens(ctx context.Context, lim *rate.Limiter, n int) error {
	burst := lim.Burst()
	if burst <= 0 {
		burst = 32 << 10
	}
	for n > 0 {
		chunk := n
		if chunk > burst {
			chunk = burst
		}
		if err := lim.WaitN(ctx, chunk); err != nil {
			return err
		}
		n -= chunk
	}
	return nil
}

func (m *meteredWriter) Write(p []byte) (int, error) {
	throttle := false
	if m.enforced {
		if m.remaining.Add(-int64(len(p))) < 0 {
			if m.softLimiter == nil {
				return 0, errQuotaExceeded
			}
			throttle = true
		}
	} else if m.softLimiter != nil {
		throttle = true
	}
	if throttle && len(p) > 0 {
		ctx := m.ctx
		if ctx == nil {
			ctx = context.Background()
		}
		if err := waitRateTokens(ctx, m.softLimiter, len(p)); err != nil {
			return 0, err
		}
	}
	if conn, ok := m.dst.(net.Conn); ok {
		now := time.Now()
		if now.Sub(m.lastDeadlineBump) >= 5*time.Second {
			_ = conn.SetWriteDeadline(now.Add(bridgeWriteTimeout))
			m.lastDeadlineBump = now
		}
	}
	n, err := m.dst.Write(p)
	if n > 0 {
		if m.inbound {
			m.relay.recordAccountBytes(m.accountID, int64(n), 0)
		} else {
			m.relay.recordAccountBytes(m.accountID, 0, int64(n))
		}
	}
	return n, err
}

func (r *Relay) recordAccountBytes(accountID string, in, out int64) {
	if in > 0 {
		r.metrics.bytesIn.Add(in)
	}
	if out > 0 {
		r.metrics.bytesOut.Add(out)
	}
	if r.cfg.Mode == ModeCloud {
		r.usage.add(accountID, in, out)
	}
}

// --- JSON helpers ---

func decodeJSONLimit(r *http.Request, dst any, maxBytes int64) error {
	defer r.Body.Close()
	dec := json.NewDecoder(io.LimitReader(r.Body, maxBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if dec.Decode(new(any)) != io.EOF {
		return errors.New("unexpected trailing JSON")
	}
	return nil
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}
