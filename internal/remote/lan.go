package remote

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"lever/internal/analytics"
	"lever/internal/bonjour"
	"lever/internal/device"
	"lever/internal/model"
	p "lever/internal/remoteproto"
)

type lanServer struct {
	ln                net.Listener
	unregisterPort    func()
	http              *http.Server
	mdns              io.Closer
	addr              string
	port              int
	ips               []string
	explicitAdvertise bool
	loopback          bool
}

type LANTicketResult struct {
	Fingerprint string            `json:"fingerprint"`
	Code        string            `json:"code"`
	Expires     int64             `json:"expires"`
	HostID      string            `json:"hostId"`
	HostName    string            `json:"hostName"`
	LAN         string            `json:"lan"`
	Link        string            `json:"link"`
	Scope       model.SharedScope `json:"scope"`
}

func (l *lanServer) close() {
	if l.mdns != nil {
		l.mdns.Close()
	}
	if l.ln != nil {
		_ = l.ln.Close()
	}
	if l.unregisterPort != nil {
		l.unregisterPort()
	}
	l.http.Close()
}
func isLANIPv4(ip net.IP) bool {
	v4 := ip.To4()
	if v4 == nil || v4.IsLoopback() || v4.IsLinkLocalUnicast() {
		return false
	}
	if v4.IsPrivate() {
		return true
	}
	// RFC 6598 CGNAT (100.64.0.0/10) is widely used by corporate Wi-Fi and overlay LANs.
	return v4[0] == 100 && v4[1] >= 64 && v4[1] <= 127
}

func classifyLANInterfaceName(rawName string) (isVirtual, isPhysicalName bool) {
	name := strings.ToLower(strings.TrimSpace(rawName))
	isVirtual = strings.HasPrefix(name, "utun") ||
		strings.HasPrefix(name, "awdl") ||
		strings.HasPrefix(name, "llw") ||
		strings.HasPrefix(name, "bridge") ||
		strings.HasPrefix(name, "docker") ||
		strings.HasPrefix(name, "veth") ||
		strings.HasPrefix(name, "anpi") ||
		strings.Contains(name, "vmware") ||
		strings.Contains(name, "vmnet") ||
		strings.Contains(name, "virtualbox") ||
		strings.Contains(name, "vbox") ||
		strings.Contains(name, "hyper-v") ||
		strings.Contains(name, "wsl")
	isPhysicalName = strings.HasPrefix(name, "en") ||
		strings.HasPrefix(name, "eth") ||
		strings.HasPrefix(name, "ethernet") ||
		strings.HasPrefix(name, "wl") ||
		strings.HasPrefix(name, "wi-fi") ||
		strings.HasPrefix(name, "以太网") ||
		strings.HasPrefix(name, "本地连接")
	return isVirtual, isPhysicalName
}

func collectLANIPs() []net.IP {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var primary, secondary, fallback []net.IP
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		isVirtual, isPhysicalName := classifyLANInterfaceName(iface.Name)
		isBroadcast := iface.Flags&net.FlagBroadcast != 0 && iface.Flags&net.FlagPointToPoint == 0
		for _, addr := range addrs {
			ip, _, err := net.ParseCIDR(addr.String())
			if err != nil || !isLANIPv4(ip) {
				continue
			}
			v4 := ip.To4()
			switch {
			case isBroadcast && !isVirtual && isPhysicalName:
				primary = append(primary, v4)
			case isBroadcast && !isVirtual:
				secondary = append(secondary, v4)
			default:
				fallback = append(fallback, v4)
			}
		}
	}
	if len(primary) > 0 {
		return append(primary, secondary...)
	}
	if len(secondary) > 0 {
		return secondary
	}
	return fallback
}

func issueSelfSignedCert(priv ed25519.PrivateKey) (*tls.Certificate, time.Time, error) {
	sn, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return nil, time.Time{}, err
	}
	now := time.Now()
	leaf := x509.Certificate{
		SerialNumber: sn,
		NotBefore:    now.Add(-time.Minute),
		NotAfter:     now.Add(90 * 24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, &leaf, &leaf, priv.Public(), priv)
	if err != nil {
		return nil, time.Time{}, err
	}
	return &tls.Certificate{Certificate: [][]byte{der}, PrivateKey: priv}, now.Add(60 * 24 * time.Hour), nil
}

const (
	lanListenPortSetting  = "lan_listen_port"
	peerListenAddrSetting = "remote_peer_listen_addr"
)

func isLoopbackPeerAddr(addr string) bool {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return false
	}
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		host = strings.Trim(addr, "[]")
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func (l *lanServer) allAddrs() []string {
	if l == nil {
		return nil
	}
	if l.explicitAdvertise {
		return p.SanitizePeerAddrs([]string{l.addr})
	}
	if l.loopback {
		return nil
	}
	raw := make([]string, 0, len(l.ips)+1)
	if l.addr != "" && !isLoopbackPeerAddr(l.addr) {
		raw = append(raw, l.addr)
	}
	if l.port > 0 {
		portStr := strconv.Itoa(l.port)
		for _, ip := range l.ips {
			raw = append(raw, net.JoinHostPort(ip, portStr))
		}
	}
	return p.SanitizePeerAddrs(raw)
}

func (h *Host) openLANListener() (net.Listener, int, error) {
	if h.listenAddr != "" {
		l, err := net.Listen("tcp", h.listenAddr)
		return l, 0, err
	}
	var savedPort int
	var raw string
	if err := h.App.Store.DB.QueryRow("SELECT value FROM settings WHERE key=?", lanListenPortSetting).Scan(&raw); err == nil {
		if n, err := strconv.Atoi(strings.TrimSpace(raw)); err == nil && n > 0 && n <= 65535 {
			savedPort = n
		}
	}
	candidates := make([]int, 0, 3)
	candidates = append(candidates, p.DefaultLANPort)
	if savedPort > 0 && savedPort != p.DefaultLANPort {
		candidates = append(candidates, savedPort)
	}
	candidates = append(candidates, 0)

	var (
		l   net.Listener
		err error
	)
	for _, port := range candidates {
		l, err = net.Listen("tcp", ":"+strconv.Itoa(port))
		if err == nil {
			return l, savedPort, nil
		}
	}
	return nil, savedPort, err
}

func (h *Host) hostTLSConfig() (*tls.Config, error) {
	var key []byte
	if err := h.App.Store.DB.QueryRow("SELECT key FROM remote_identity").Scan(&key); err != nil {
		return nil, err
	}
	if len(key) != ed25519.PrivateKeySize {
		return nil, errors.New("invalid Host identity")
	}
	priv := ed25519.PrivateKey(key)
	initialCert, initialRotateAt, err := issueSelfSignedCert(priv)
	if err != nil {
		return nil, err
	}
	var certMu sync.Mutex
	cachedCert := initialCert
	rotateAt := initialRotateAt
	getCert := func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
		certMu.Lock()
		defer certMu.Unlock()
		if time.Now().After(rotateAt) {
			if fresh, nextRotate, err := issueSelfSignedCert(priv); err == nil {
				cachedCert = fresh
				rotateAt = nextRotate
			}
		}
		return cachedCert, nil
	}
	return &tls.Config{
		MinVersion:     tls.VersionTLS13,
		NextProtos:     []string{"h2", "http/1.1"},
		GetCertificate: getCert,
	}, nil
}

func (h *Host) listenLAN() (*lanServer, error) {
	tlsCfg, err := h.hostTLSConfig()
	if err != nil {
		return nil, err
	}
	l, savedPort, err := h.openLANListener()
	if err != nil {
		return nil, err
	}
	unregisterPort := device.RegisterInternalAddr(l.Addr())
	ips := collectLANIPs()
	actual := l.Addr().(*net.TCPAddr)
	addr := h.advertiseAddr
	if addr == "" {
		ip := actual.IP
		if ip.IsUnspecified() {
			if len(ips) == 0 {
				unregisterPort()
				l.Close()
				return nil, errors.New("supply an explicit advertise address")
			}
			ip = ips[0]
		}
		addr = net.JoinHostPort(ip.String(), strconv.Itoa(actual.Port))
	}
	hostname, port, err := net.SplitHostPort(addr)
	number, portErr := strconv.Atoi(port)
	if err != nil || hostname == "" || strings.ContainsAny(hostname, "/@?#%") || (net.ParseIP(hostname) != nil && net.ParseIP(hostname).IsUnspecified()) || portErr != nil || number <= 0 || number > 65535 {
		unregisterPort()
		l.Close()
		return nil, errors.New("advertise requires a concrete host and TCP port")
	}
	if h.listenAddr == "" && actual.Port > 0 && actual.Port != savedPort {
		wctx, wcancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = h.App.Store.Write(wctx, func(tx *sql.Tx) error {
			_, err := tx.Exec("INSERT INTO settings(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value", lanListenPortSetting, strconv.Itoa(actual.Port))
			return err
		})
		wcancel()
	}
	var ad io.Closer
	if !actual.IP.IsLoopback() && len(ips) > 0 {
		ad, _ = bonjour.Advertise(h.App.Store.DeviceID, actual.Port, ips)
	}
	s := &http.Server{Handler: http.HandlerFunc(h.ServeLAN), TLSConfig: tlsCfg, ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 8 * time.Second, WriteTimeout: 20 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 16 << 10}
	go s.ServeTLS(l, "", "")
	return &lanServer{
		ln:                l,
		unregisterPort:    unregisterPort,
		http:              s,
		mdns:              ad,
		addr:              addr,
		port:              actual.Port,
		ips:               lanIPStrings(ips),
		explicitAdvertise: h.advertiseAddr != "",
		loopback:          actual.IP.IsLoopback(),
	}, nil
}

func lanIPStrings(ips []net.IP) []string {
	if len(ips) == 0 {
		return nil
	}
	out := make([]string, len(ips))
	for i, ip := range ips {
		out[i] = ip.String()
	}
	return out
}

// refreshLANLocked keeps the advertised LAN address and Bonjour registration
// synchronized when the Host switches Wi-Fi networks, wakes from sleep, or
// recovers from an mDNS daemon restart—without interrupting the TCP listener.
func (h *Host) refreshLANLocked() {
	if h.lan == nil || h.lan.loopback {
		return
	}
	ips := collectLANIPs()
	ipStrs := lanIPStrings(ips)
	ipsChanged := !slices.Equal(h.lan.ips, ipStrs)
	mdnsDead := len(ips) > 0 && !bonjour.Alive(h.lan.mdns)
	if !ipsChanged && !mdnsDead {
		return
	}
	if !h.lan.explicitAdvertise && len(ips) > 0 {
		newAddr := net.JoinHostPort(ips[0].String(), strconv.Itoa(h.lan.port))
		h.lan.addr = newAddr
	}
	h.lan.ips = ipStrs
	if !h.lan.explicitAdvertise {
		addrs := h.lan.allAddrs()
		h.mu.Lock()
		if len(ips) > 0 {
			h.lanAddr = h.lan.addr
			h.lanError = ""
		}
		h.lanAddrs = addrs
		h.mu.Unlock()
	}
	if len(ips) > 0 {
		if h.lan.mdns != nil {
			_ = h.lan.mdns.Close()
			h.lan.mdns = nil
		}
		h.lan.mdns, _ = bonjour.Advertise(h.App.Store.DeviceID, h.lan.port, ips)
	}
	if ipsChanged {
		h.lanClient.NetworkChanged()
	}
}

func randomTicketCode() (string, error) {
	value, err := rand.Int(rand.Reader, big.NewInt(1000000))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%06d", value), nil
}

func (h *Host) IssueLANTicket(ctx context.Context) (LANTicketResult, error) {
	var out LANTicketResult
	scope, pub, err := h.ensureDirectScope(ctx, true)
	if err != nil {
		return out, err
	}
	addr, err := h.syncLAN(true)
	if err != nil {
		return out, err
	}
	h.reload()
	secret, err := randomTicketCode()
	if err != nil {
		return out, err
	}
	code := p.FormatLANTicketCode(pub, secret)
	expires := time.Now().Add(10 * time.Minute).Unix()
	digest := p.Digest([]byte(code))
	h.mu.Lock()
	// Only the most recent code is live. Invalid proofs cannot be used to
	// bypass the attempt budget by rotating source addresses.
	h.lanTickets = map[string]int64{digest: expires}
	h.lanAttempts = 5
	h.mu.Unlock()
	hostName, _ := os.Hostname()
	if hostName == "" {
		hostName = "Lever"
	}
	return LANTicketResult{
		Fingerprint: p.Fingerprint(pub),
		Code:        code,
		Expires:     expires,
		HostID:      h.App.Store.DeviceID,
		HostName:    hostName,
		LAN:         addr,
		Link:        p.DirectPairLink(addr, h.App.Store.DeviceID, pub, code, hostName),
		Scope:       scope,
	}, nil
}

func (h *Host) consumeLANTicket(code string) bool {
	if code == "" {
		return false
	}
	normalized := strings.ToUpper(strings.TrimSpace(code))
	if _, canonical, ok := p.ParseLANTicketCode(normalized); ok {
		normalized = canonical
	}
	digest := p.Digest([]byte(normalized))
	now := time.Now().Unix()
	h.mu.Lock()
	defer h.mu.Unlock()
	exp, ok := h.lanTickets[digest]
	if !ok || exp <= now {
		h.lanAttempts--
		if h.lanAttempts <= 0 {
			clear(h.lanTickets)
		}
		delete(h.lanTickets, digest)
		return false
	}
	delete(h.lanTickets, digest)
	return true
}

func (h *Host) handleDirectPair(w http.ResponseWriter, r *http.Request, body []byte) {
	var in p.PairInput
	if err := p.Decode(body, &in); err != nil {
		http.Error(w, "invalid pairing request", 400)
		return
	}
	if !in.Valid() || !in.Role.Controls() || in.ID == h.App.Store.DeviceID {
		http.Error(w, "invalid controller identity", 400)
		return
	}
	if !h.consumeLANTicket(in.Code) {
		http.Error(w, "配对码无效或已过期，请在电脑端重新生成", 403)
		return
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = "Lever"
	}
	if len(name) > 80 {
		name = name[:80]
	}
	var key []byte
	if err := h.App.Store.DB.QueryRowContext(r.Context(), "SELECT key FROM remote_identity WHERE singleton=1").Scan(&key); err != nil || len(key) != ed25519.PrivateKeySize {
		http.Error(w, "host identity unavailable", 500)
		return
	}
	priv := ed25519.PrivateKey(key)
	pub := priv.Public().(ed25519.PublicKey)
	if err := validateReturnGrant(in.Reciprocal, in.Identity, p.Identity{ID: h.App.Store.DeviceID, PublicKey: pub}); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	scope, _, err := h.ensureDirectScope(r.Context(), true)
	if err != nil {
		http.Error(w, "failed to prepare direct LAN scope", 500)
		return
	}
	var policy int64
	h.configMu.Lock()
	err = h.App.Store.Write(r.Context(), func(tx *sql.Tx) error {
		// Scanning or entering a host-issued one-time LAN pairing ticket authorizes
		// the device directly without requiring secondary host confirmation.
		if err := tx.QueryRow("SELECT policy FROM remote_memberships WHERE hub=? AND space=?", scope.HubID, scope.SpaceID).Scan(&policy); err != nil {
			return err
		}
		if err := saveLANController(tx, scope, in.Identity, name, false); err != nil {
			return err
		}
		if _, err := tx.Exec("DELETE FROM remote_pending_controllers WHERE hub=? AND space=? AND controller=?", scope.HubID, scope.SpaceID, in.ID); err != nil {
			return err
		}
		if in.Reciprocal == nil {
			return nil
		}
		return savePeer(tx, *in.Reciprocal)
	})
	h.configMu.Unlock()
	if err != nil {
		http.Error(w, "failed to trust controller", 500)
		return
	}
	h.reload()
	hostID := p.Identity{ID: h.App.Store.DeviceID, PublicKey: pub}
	grant := p.IssueGrant(p.Grant{
		HubID:      scope.HubID,
		SpaceID:    scope.SpaceID,
		UserID:     "local",
		Controller: p.Identity{ID: in.ID, PublicKey: in.PublicKey},
		Host:       hostID,
		Policy:     policy,
		// Direct LAN grants always verify remote_trusted_controllers so untrust revokes immediately.
		Expires: time.Now().Unix() - 1,
	}, priv)
	hostName, _ := os.Hostname()
	if hostName == "" {
		hostName = "Lever"
	}
	h.mu.Lock()
	lanAddr := h.lanAddr
	h.mu.Unlock()
	if isLoopbackPeerAddr(lanAddr) {
		lanAddr = ""
	}
	h.App.RecordAnalyticsAction(analytics.ActionDevicePairedLAN)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(p.DirectPairReceipt{
		Membership: p.Membership{
			Hub:      hostID,
			SpaceID:  scope.SpaceID,
			UserID:   "local",
			DeviceID: in.ID,
			Role:     p.Controller,
		},
		Grant: grant,
		Host: p.Device{
			Identity: hostID,
			SpaceID:  scope.SpaceID,
			Name:     hostName,
			Role:     p.Workstation,
			Platform: runtime.GOOS,
			Online:   true,
		},
		LANAddr: lanAddr,
	})
}

func saveLANController(tx *sql.Tx, scope model.SharedScope, controller p.Identity, name string, pending bool) error {
	table := "remote_trusted_controllers"
	if pending {
		table = "remote_pending_controllers"
	}
	// A returning controller keeps the permissions the owner assigned to it.
	result, err := tx.Exec("UPDATE "+table+" SET name=? WHERE hub=? AND space=? AND controller=? AND pub=?",
		name, scope.HubID, scope.SpaceID, controller.ID, []byte(controller.PublicKey))
	if err != nil {
		return err
	}
	if n, _ := result.RowsAffected(); n == 1 {
		return nil
	}
	result, err = tx.Exec("INSERT INTO "+table+"(hub,space,controller,pub,name) VALUES(?,?,?,?,?) ON CONFLICT(hub,space,controller) DO NOTHING",
		scope.HubID, scope.SpaceID, controller.ID, []byte(controller.PublicKey), name)
	if err != nil {
		return err
	}
	if n, _ := result.RowsAffected(); n != 1 {
		return errors.New("paired controller public key changed")
	}
	return nil
}

// saveCloudController upserts a Lever Cloud-managed controller into
// remote_trusted_controllers tagged with cloudAccountID and optional expiresAt
// (0 = long-lived until revoked, >0 = Unix timestamp expiry for temporary web).
func saveCloudController(tx *sql.Tx, scope model.SharedScope, controller p.Identity, name, cloudAccountID string, expiresAt int64) error {
	result, err := tx.Exec(
		"UPDATE remote_trusted_controllers SET name=?, cloud_account_id=?, expires_at=? WHERE hub=? AND space=? AND controller=? AND pub=?",
		name, cloudAccountID, expiresAt, scope.HubID, scope.SpaceID, controller.ID, []byte(controller.PublicKey),
	)
	if err != nil {
		return err
	}
	if n, _ := result.RowsAffected(); n == 1 {
		return nil
	}
	result, err = tx.Exec(
		"INSERT INTO remote_trusted_controllers(hub,space,controller,pub,name,cloud_account_id,expires_at) VALUES(?,?,?,?,?,?,?) ON CONFLICT(hub,space,controller) DO NOTHING",
		scope.HubID, scope.SpaceID, controller.ID, []byte(controller.PublicKey), name, cloudAccountID, expiresAt,
	)
	if err != nil {
		return err
	}
	if n, _ := result.RowsAffected(); n != 1 {
		return errors.New("paired controller public key changed")
	}
	return nil
}

// ServeLAN serves the Host's dedicated, authenticated TLS endpoint.
func (h *Host) ServeLAN(w http.ResponseWriter, r *http.Request) {
	_, via := r.Context().Value(ingressKey{}).(sshIngressIdentity)
	if via && !(r.Method == "GET" && r.URL.Path == "/host") && !strings.HasPrefix(r.URL.Path, "/peer/v1/") {
		http.Error(w, "unsupported gateway request", 403)
		return
	}
	if r.Method == "GET" && r.URL.Path == "/identity" {
		var pub []byte
		if err := h.App.Store.ReadDB().QueryRowContext(r.Context(), "SELECT substr(key,33,32) FROM remote_identity WHERE singleton=1").Scan(&pub); err != nil {
			peerError(w, err)
			return
		}
		name, _ := os.Hostname()
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(p.LANIdentity{Identity: p.Identity{ID: h.App.Store.DeviceID, PublicKey: pub}, Name: name, Platform: runtime.GOOS})
		return
	}
	peer := strings.HasPrefix(r.URL.Path, "/peer/v1/")
	if !peer && !(r.Method == http.MethodGet && r.URL.Path == "/host" ||
		r.Method == http.MethodPost && (r.URL.Path == "/pair" || r.URL.Path == "/unpair" || r.URL.Path == "/cloud-handshake")) {
		http.NotFound(w, r)
		return
	}
	if r.Method == http.MethodGet && r.URL.Path == "/peer/v1/realtime" && r.Header.Get("Authorization") == "" {
		h.serveLANRealtime(w, r)
		return
	}
	maxBody := int64(p.MaxFrame)
	if peer && (strings.HasSuffix(r.URL.Path, "/attachments") || strings.HasSuffix(r.URL.Path, "/file") || strings.HasSuffix(r.URL.Path, "/avatars") || strings.HasSuffix(r.URL.Path, "/tasks/note-assets") || strings.HasSuffix(r.URL.Path, "/assets") || strings.HasSuffix(r.URL.Path, "/transfer/write")) {
		maxBody = p.MaxPeerBody
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
	if err != nil {
		http.Error(w, "request too large", 413)
		return
	}
	if r.Method == http.MethodPost && r.URL.Path == "/pair" {
		h.handleDirectPair(w, r, body)
		return
	}
	if r.Method == http.MethodPost && r.URL.Path == "/cloud-handshake" {
		h.handleCloudHandshake(w, r, body)
		return
	}
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	grant, err := p.ParseGrant(token)
	if !ok || err != nil {
		http.Error(w, "invalid grant", 403)
		return
	}
	g := grant.Grant
	if via || g.Via != "" {
		if _, ok := authorizedIngress(r.Context(), g); !ok {
			http.Error(w, "invalid SSH gateway", 403)
			return
		}
	}
	var m p.Membership
	isDirect := g.HubID == h.App.Store.DeviceID && g.SpaceID == h.App.Store.DeviceID
	isUnpair := r.Method == http.MethodPost && r.URL.Path == "/unpair"
	revoked := false
	{
		var policy int64
		var raw string
		now := time.Now()
		err = h.App.Store.ReadDB().QueryRowContext(r.Context(), "SELECT credential,policy FROM remote_memberships WHERE hub=? AND space=? AND lan=1", g.HubID, g.SpaceID).Scan(&raw, &policy)
		if errors.Is(err, sql.ErrNoRows) && isDirect {
			var lanFlag int
			if qerr := h.App.Store.ReadDB().QueryRowContext(r.Context(), "SELECT lan FROM remote_memberships WHERE hub=? AND space=?", g.HubID, g.SpaceID).Scan(&lanFlag); errors.Is(qerr, sql.ErrNoRows) {
				var key []byte
				if kerr := h.App.Store.ReadDB().QueryRowContext(r.Context(), "SELECT key FROM remote_identity WHERE singleton=1").Scan(&key); kerr == nil && len(key) == ed25519.PrivateKeySize {
					hostID := p.Identity{ID: h.App.Store.DeviceID, PublicKey: ed25519.PrivateKey(key).Public().(ed25519.PublicKey)}
					if grant.Authentic(hostID, h.App.Store.DeviceID, h.App.Store.DeviceID) && p.Verify(r, g.Controller.PublicKey, body, now) && h.consumeLANNonce(r.Header.Get("X-Lever-Nonce"), now.Unix()) {
						revoked = true
					}
				}
			}
		}
		if err == nil {
			if json.Unmarshal([]byte(raw), &m) != nil || !m.Role.Executes() || policy <= 0 || policy != g.Policy || !grant.Authentic(m.Hub, h.App.Store.DeviceID, m.SpaceID) || !p.Verify(r, g.Controller.PublicKey, body, now) {
				err = errors.New("invalid LAN authorization")
			}
		}
		if err == nil && !h.consumeLANNonce(r.Header.Get("X-Lever-Nonce"), now.Unix()) {
			err = errors.New("replayed LAN nonce")
		}
		if err == nil {
			if g.Via != "" {
				if g.UserID != m.UserID {
					err = errors.New("invalid gateway scope")
				}
			} else if g.Expires <= now.Unix() {
				var trusted bool
				if err = h.App.Store.ReadDB().QueryRowContext(r.Context(), "SELECT EXISTS(SELECT 1 FROM remote_trusted_controllers WHERE hub=? AND space=? AND controller=? AND pub=? AND (expires_at=0 OR expires_at>?))", g.HubID, g.SpaceID, g.Controller.ID, g.Controller.PublicKey, now.Unix()).Scan(&trusted); err == nil && (!trusted || m.UserID != g.UserID) {
					var pending bool
					if isDirect && m.UserID == g.UserID {
						_ = h.App.Store.ReadDB().QueryRowContext(r.Context(), "SELECT EXISTS(SELECT 1 FROM remote_pending_controllers WHERE hub=? AND space=? AND controller=? AND pub=?)", g.HubID, g.SpaceID, g.Controller.ID, g.Controller.PublicKey).Scan(&pending)
					}
					if !(isUnpair && pending) {
						err = errors.New("expired LAN grant")
						if isDirect && m.UserID == g.UserID && !pending {
							revoked = true
						}
					}
				}
			} else if g.Expires > now.Add(5*time.Minute+5*time.Second).Unix() {
				err = errors.New("invalid LAN expiry")
			}
		}
	}
	if err != nil {
		if revoked {
			w.Header().Set(p.HeaderRevoked, "1")
		}
		http.Error(w, "LAN authorization expired or revoked", 403)
		return
	}
	if peer {
		r.Body = io.NopCloser(bytes.NewReader(body))
		h.servePeer(w, r, peerActor{scope: model.SharedScope{HubID: g.HubID, SpaceID: g.SpaceID}, user: g.UserID, device: g.Controller.ID, draining: g.Draining, lan: &g})
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	if isUnpair {
		var droppedPeer bool
		err := h.App.Store.Write(r.Context(), func(tx *sql.Tx) error {
			if _, err := tx.Exec("DELETE FROM remote_trusted_controllers WHERE hub=? AND space=? AND controller=?", g.HubID, g.SpaceID, g.Controller.ID); err != nil {
				return err
			}
			if _, err := tx.Exec("DELETE FROM remote_pending_controllers WHERE hub=? AND space=? AND controller=?", g.HubID, g.SpaceID, g.Controller.ID); err != nil {
				return err
			}
			if isDirect {
				res, err := tx.Exec("DELETE FROM remote_peers WHERE node_id=? AND json_extract(membership,'$.hub.publicKey')=?", g.Controller.ID, base64.StdEncoding.EncodeToString(g.Controller.PublicKey))
				if err != nil {
					return err
				}
				if n, _ := res.RowsAffected(); n > 0 {
					droppedPeer = true
				}
			}
			return nil
		})
		if err != nil {
			peerError(w, err)
			return
		}
		if droppedPeer {
			h.nodesMu.Lock()
			if n := h.nodes[g.Controller.ID]; n != nil {
				n.cancel()
				delete(h.nodes, g.Controller.ID)
			}
			h.nodesMu.Unlock()
		}
		h.disconnectPeerRealtime(g.HubID, g.SpaceID, g.Controller.ID)
		h.reload()
		_ = json.NewEncoder(w).Encode(true)
		return
	}
	if r.Method == http.MethodGet && r.URL.Path == "/host" {
		node, err := h.descriptor(r.Context(), m)
		if err != nil {
			http.Error(w, "device unavailable", 500)
			return
		}
		if !via && isDirect && node.AccessLevel == p.AccessAdmin {
			var shared bool
			if h.App.Store.ReadDB().QueryRowContext(r.Context(), "SELECT EXISTS(SELECT 1 FROM remote_ssh_shares)").Scan(&shared) == nil && shared {
				node.Features = append(node.Features, p.FeatureSSHGateway)
			}
		}
		hostName, _ := os.Hostname()
		if hostName == "" {
			hostName = "Lever"
		}
		_ = json.NewEncoder(w).Encode(p.Device{
			Node:          &node,
			Identity:      g.Host,
			SpaceID:       g.SpaceID,
			Name:          hostName,
			Role:          m.Role,
			Platform:      runtime.GOOS,
			Online:        true,
			DesktopActive: h.App.DesktopActive(),
		})
		return
	}
	http.NotFound(w, r)
}

func (h *Host) consumeLANNonce(nonce string, now int64) bool {
	if nonce == "" {
		return false
	}
	h.lanNoncesMu.Lock()
	defer h.lanNoncesMu.Unlock()
	if h.lanNonces == nil {
		h.lanNonces = make(map[string]int64, 64)
	}
	if len(h.lanNonces) > 64 {
		for k, exp := range h.lanNonces {
			if exp < now {
				delete(h.lanNonces, k)
			}
		}
	}
	if exp, exists := h.lanNonces[nonce]; exists && exp >= now {
		return false
	}
	h.lanNonces[nonce] = now + 121
	return true
}

const lanGzipMinBytes = 1024

var lanGzipPool = sync.Pool{
	New: func() any {
		gz, _ := gzip.NewWriterLevel(io.Discard, gzip.BestSpeed)
		return gz
	},
}

func writeLANJSON(w http.ResponseWriter, r *http.Request, v any) {
	raw, err := json.Marshal(v)
	if err != nil {
		return
	}
	// Compare the complete, freshly authorized representation, including
	// permissions, pending requests and cursors. A cursor alone isn't a validator.
	if r.Method == http.MethodGet && r.Header.Get(p.HeaderRevalidate) == "1" && len(raw) >= lanGzipMinBytes {
		switch r.Pattern {
		case "GET /peer/v1/overview", "GET /peer/v1/agents/{id}/topics", "GET /peer/v1/chats/{id}", "GET /peer/v1/sessions/{id}/runs":
			tag := fmt.Sprintf(`W/"%x"`, sha256.Sum256(raw))
			w.Header().Set("ETag", tag)
			w.Header().Set("Cache-Control", "private, no-cache")
			w.Header().Set("Vary", "Accept-Encoding, "+p.HeaderRevalidate)
			if r.Header.Get("If-None-Match") == tag {
				w.WriteHeader(http.StatusNotModified)
				return
			}
		}
	}
	if len(raw) >= lanGzipMinBytes && strings.Contains(strings.ToLower(r.Header.Get("Accept-Encoding")), "gzip") {
		w.Header().Set("Content-Encoding", "gzip")
		if w.Header().Get("Vary") == "" {
			w.Header().Set("Vary", "Accept-Encoding")
		}
		gz := lanGzipPool.Get().(*gzip.Writer)
		gz.Reset(w)
		_, _ = gz.Write(raw)
		_, _ = gz.Write([]byte{'\n'})
		_ = gz.Close()
		gz.Reset(io.Discard)
		lanGzipPool.Put(gz)
		return
	}
	_, _ = w.Write(raw)
	_, _ = w.Write([]byte{'\n'})
}
