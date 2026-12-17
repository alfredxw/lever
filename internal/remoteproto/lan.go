package remoteproto

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	// DefaultLANPort is the preferred stable TCP port for Lever's LAN TLS listener.
	DefaultLANPort = 4779
	// MaxSavedLANAddrs bounds per-device remembered and Hub-hinted LAN addresses.
	MaxSavedLANAddrs = 8
	// SSHAddrPrefix identifies a peer address routed through an SSH SMUX tunnel.
	SSHAddrPrefix = "ssh://"
	// RelayAddrPrefix identifies a peer address routed through a Lever Blind Relay.
	RelayAddrPrefix = "relay://"
)

// IsSSHAddr reports whether addr identifies an SSH-tunneled remote peer.
func IsSSHAddr(addr string) bool {
	return strings.HasPrefix(strings.TrimSpace(addr), SSHAddrPrefix)
}

// SSHHostFromAddr extracts the SSH host/alias from an ssh:// peer address.
func SSHHostFromAddr(addr string) string {
	return strings.TrimPrefix(strings.TrimSpace(addr), SSHAddrPrefix)
}

// IsRelayAddr reports whether addr identifies a peer routed via Lever Blind Relay.
func IsRelayAddr(addr string) bool {
	return strings.HasPrefix(strings.TrimSpace(addr), RelayAddrPrefix)
}

// RelayHostFromAddr extracts the target host ID from a relay:// peer address.
func RelayHostFromAddr(addr string) string {
	return strings.TrimPrefix(strings.TrimSpace(addr), RelayAddrPrefix)
}

type Grant struct {
	Via        string   `json:"via,omitempty"`
	Draining   bool     `json:"draining,omitempty"`
	HubID      string   `json:"hubId"`
	SpaceID    string   `json:"spaceId"`
	UserID     string   `json:"userId"`
	Controller Identity `json:"controller"`
	Host       Identity `json:"host"`
	Policy     int64    `json:"policy"`
	Expires    int64    `json:"expires"`
}
type SignedGrant struct {
	Grant     Grant  `json:"grant"`
	Signature []byte `json:"signature"`
}

func (g Grant) canonical() []byte {
	domain := "lever-lan-v2"
	if g.Via != "" {
		domain = "lever-ssh-via-v1:" + base64.RawURLEncoding.EncodeToString([]byte(g.Via))
	}
	return []byte(strings.Join([]string{
		domain,
		g.HubID,
		g.SpaceID,
		g.UserID,
		g.Controller.ID,
		base64.RawURLEncoding.EncodeToString(g.Controller.PublicKey),
		g.Host.ID,
		base64.RawURLEncoding.EncodeToString(g.Host.PublicKey),
		strconv.FormatInt(g.Policy, 10),
		strconv.FormatInt(g.Expires, 10),
		strconv.FormatBool(g.Draining),
	}, "\n"))
}

func IssueGrant(g Grant, key ed25519.PrivateKey) string {
	raw, _ := json.Marshal(SignedGrant{g, ed25519.Sign(key, g.canonical())})
	return base64.RawURLEncoding.EncodeToString(raw)
}
func ParseGrant(token string) (SignedGrant, error) {
	var s SignedGrant
	if len(token) > 8192 {
		return s, errors.New("invalid LAN grant")
	}
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err == nil {
		err = Decode(raw, &s)
	}
	return s, err
}
func (s SignedGrant) Valid(hub Identity, host, space string, policy int64, t time.Time) bool {
	return s.Grant.Expires > t.Unix() && s.Grant.Expires <= t.Add(5*time.Minute+5*time.Second).Unix() && s.Grant.Policy == policy && s.Authentic(hub, host, space)
}

// Authentic verifies the identities on the Hub's certificate. Using an expired
// certificate also requires a separate, revocable authorization on the Host.
func (s SignedGrant) Authentic(hub Identity, host, space string) bool {
	g := s.Grant
	return len(hub.PublicKey) == ed25519.PublicKeySize && len(g.Controller.PublicKey) == ed25519.PublicKeySize && len(g.Host.PublicKey) == ed25519.PublicKeySize && g.Host.ID == host && g.SpaceID == space && g.HubID == hub.ID && ed25519.Verify(hub.PublicKey, g.canonical(), s.Signature)
}

type DirectPairParams struct {
	Reciprocal    bool
	LANAddr       string
	HostID        string
	HostPub       ed25519.PublicKey
	Code          string
	HostName      string
	DiscoverAddrs func(context.Context, string) ([]string, error)
	DialContext   func(ctx context.Context, network, addr string) (net.Conn, error)
}

type DirectAddrParams struct {
	LANAddr  string
	HostID   string
	HostName string
}

// DirectAddrLink formats a secret-free, non-expiring address link/QR for
// reconnecting an already-paired device on a new LAN without re-pairing.
func DirectAddrLink(lanAddr, hostID, hostName string) string {
	lanAddr = strings.TrimSpace(lanAddr)
	hostID = strings.TrimSpace(hostID)
	if !ValidPeerAddress(lanAddr) || hostID == "" {
		return ""
	}
	q := url.Values{}
	q.Set("lan", lanAddr)
	q.Set("node", hostID)
	if name := strings.TrimSpace(hostName); name != "" {
		q.Set("name", name)
	}
	return "leverdevice://addr?" + q.Encode()
}

func ParseDirectAddrLink(link string) (DirectAddrParams, bool, error) {
	var out DirectAddrParams
	u, err := url.Parse(strings.TrimSpace(link))
	if err != nil || u.Scheme != "leverdevice" || u.Host != "addr" || u.User != nil {
		return out, false, nil
	}
	q := u.Query()
	lanAddr := strings.TrimSpace(q.Get("lan"))
	if !ValidPeerAddress(lanAddr) {
		return out, true, errors.New("局域网连接地址格式无效")
	}
	hostID := strings.TrimSpace(q.Get("node"))
	if hostID == "" {
		return out, true, errors.New("连接地址二维码缺少设备标识")
	}
	out = DirectAddrParams{
		LANAddr:  lanAddr,
		HostID:   hostID,
		HostName: strings.TrimSpace(q.Get("name")),
	}
	return out, true, nil
}

// ResolveReconnectTargets parses user input from the existing-device reconnect
// flow (bare IP, IP:Port, hostname, leverdevice://addr link, or direct pair QR)
// into validated host:port probe candidates.
func ResolveReconnectTargets(raw, expectedHostID string, defaultPorts ...int) ([]string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, errors.New("请输入电脑当前的局域网 IP 或扫描地址二维码")
	}
	if params, ok, err := ParseDirectAddrLink(trimmed); ok {
		if err != nil {
			return nil, err
		}
		if expectedHostID != "" && params.HostID != expectedHostID {
			if params.HostName != "" {
				return nil, fmt.Errorf("该二维码属于「%s」，与当前要重连的设备不一致", params.HostName)
			}
			return nil, errors.New("该二维码属于其他设备，与当前要重连的设备不一致")
		}
		return []string{params.LANAddr}, nil
	}
	if params, direct, err := ParseDirectPairLink(trimmed); direct {
		if err != nil {
			return nil, err
		}
		if expectedHostID != "" && params.HostID != "" && params.HostID != expectedHostID {
			if params.HostName != "" {
				return nil, fmt.Errorf("该二维码属于「%s」，与当前要重连的设备不一致", params.HostName)
			}
			return nil, errors.New("该二维码属于其他设备，与当前要重连的设备不一致")
		}
		return []string{params.LANAddr}, nil
	}
	if u, err := url.Parse(trimmed); err == nil && u.Scheme != "" {
		switch strings.ToLower(u.Scheme) {
		case "leverdevice":
			return nil, errors.New("该链接不是局域网直连地址，请扫描电脑端「地址码」或直接输入 IP")
		case "http", "https":
			if u.Host == "" {
				return nil, errors.New("请输入有效的电脑 IP 或 IP:端口")
			}
			trimmed = u.Host
		}
	}
	if ValidPeerAddress(trimmed) {
		return []string{trimmed}, nil
	}
	host := trimmed
	if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		inner := host[1 : len(host)-1]
		if net.ParseIP(inner) != nil {
			host = inner
		}
	}
	if strings.ContainsAny(host, "/@?# ") {
		return nil, errors.New("请输入有效的电脑 IP 或 IP:端口（如 192.0.2.10）")
	}
	// Reject malformed host:port inputs (e.g. invalid port) instead of appending another port.
	if net.ParseIP(host) == nil && strings.Contains(host, ":") {
		return nil, errors.New("端口号无效，请输入形如 192.0.2.10 或 192.0.2.10:4779 的地址")
	}
	ports := make([]int, 0, len(defaultPorts)+1)
	seenPort := map[int]bool{}
	addPort := func(port int) {
		if port < 1 || port > 65535 || seenPort[port] {
			return
		}
		seenPort[port] = true
		ports = append(ports, port)
	}
	addPort(DefaultLANPort)
	for _, port := range defaultPorts {
		addPort(port)
	}
	candidates := make([]string, 0, len(ports))
	for _, port := range ports {
		candidate := net.JoinHostPort(host, strconv.Itoa(port))
		if ValidPeerAddress(candidate) {
			candidates = append(candidates, candidate)
		}
	}
	if len(candidates) == 0 {
		return nil, errors.New("请输入有效的电脑 IP 或 IP:端口")
	}
	return candidates, nil
}

// SanitizePeerAddrs filters, deduplicates, and caps a list of LAN host:port strings.
func SanitizePeerAddrs(addrs []string) []string {
	if len(addrs) == 0 {
		return nil
	}
	out := make([]string, 0, min(len(addrs), MaxSavedLANAddrs))
	seen := make(map[string]bool, len(addrs))
	for _, raw := range addrs {
		addr := strings.TrimSpace(raw)
		if addr == "" || seen[addr] || !ValidPeerAddress(addr) {
			continue
		}
		seen[addr] = true
		out = append(out, addr)
		if len(out) >= MaxSavedLANAddrs {
			break
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func DirectPairLink(lanAddr, hostID string, hostPub ed25519.PublicKey, code, hostName string) string {
	q := url.Values{}
	q.Set("lan", lanAddr)
	q.Set("node", hostID)
	q.Set("feature", "reciprocal_v1")
	q.Set("pub", base64.RawURLEncoding.EncodeToString(hostPub))
	q.Set("code", code)
	if hostName != "" {
		q.Set("name", hostName)
	}
	return "leverdevice://pair?" + q.Encode()
}

func AddressPairLink(lanAddr, code string) string {
	q := url.Values{}
	q.Set("addr", strings.TrimSpace(lanAddr))
	q.Set("code", strings.TrimSpace(code))
	q.Set("feature", "reciprocal_v1")
	return "leverdevice://pair?" + q.Encode()
}

func ParseDirectPairLink(link string) (DirectPairParams, bool, error) {
	var out DirectPairParams
	u, err := url.Parse(strings.TrimSpace(link))
	if err != nil || u.Scheme != "leverdevice" || u.Host != "pair" || u.User != nil {
		return out, false, nil
	}
	q := u.Query()
	if addr := strings.TrimSpace(q.Get("addr")); addr != "" && q.Get("hub") == "" {
		if !ValidPeerAddress(addr) {
			return out, true, errors.New("局域网配对地址格式无效")
		}
		_, canonical, ok := ParseLANTicketCode(q.Get("code"))
		if !ok {
			return out, true, errors.New("请输入完整的设备配对码（形如 ABCDE-123456）")
		}
		return DirectPairParams{
			Reciprocal: q.Get("feature") == "" || q.Get("feature") == "reciprocal_v1",
			LANAddr:    addr,
			Code:       canonical,
		}, true, nil
	}
	lanAddr := strings.TrimSpace(q.Get("lan"))
	if lanAddr == "" {
		return out, false, nil
	}
	if !ValidPeerAddress(lanAddr) {
		return out, true, errors.New("局域网配对地址格式无效")
	}
	hostID := strings.TrimSpace(q.Get("node"))
	if hostID == "" {
		hostID = strings.TrimSpace(q.Get("host"))
	} else if old := q.Get("host"); old != "" && old != hostID {
		return out, true, errors.New("conflicting node identities")
	}
	code := strings.TrimSpace(q.Get("code"))
	pubRaw, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(q.Get("pub")))
	if hostID == "" || code == "" || err != nil || len(pubRaw) != ed25519.PublicKeySize {
		return out, true, errors.New("局域网配对链接缺少有效设备公钥或配对码")
	}
	out = DirectPairParams{
		Reciprocal: q.Get("feature") == "reciprocal_v1",
		LANAddr:    lanAddr,
		HostID:     hostID,
		HostPub:    ed25519.PublicKey(pubRaw),
		Code:       code,
		HostName:   strings.TrimSpace(q.Get("name")),
	}
	return out, true, nil
}

// ResolveDirectPair probes /identity and verifies the Argon2id public-key tag
// in params.Code before any pairing secret or reciprocal grant is transmitted.
func ResolveDirectPair(ctx context.Context, params *DirectPairParams) error {
	if len(params.HostPub) == ed25519.PublicKeySize && params.HostID != "" {
		if tag, canonical, ok := ParseLANTicketCode(params.Code); ok {
			if !VerifyLANKeyTag(params.HostPub, tag) {
				return errors.New("配对码与目标设备公钥不匹配")
			}
			params.Code = canonical
		}
		return nil
	}
	tag, canonical, ok := ParseLANTicketCode(params.Code)
	if !ok {
		return errors.New("请输入完整的设备配对码（形如 ABCDE-123456）")
	}
	id, err := ProbeLANIdentity(ctx, params.LANAddr)
	if err != nil {
		return err
	}
	if !VerifyLANKeyTag(id.PublicKey, tag) {
		return errors.New("配对码与目标设备公钥不匹配，请检查地址与配对码")
	}
	params.HostID = id.ID
	params.HostPub = id.PublicKey
	params.Code = canonical
	if params.HostName == "" {
		params.HostName = id.Name
	}
	return nil
}

func wrapDirectPairError(err error) error {
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, syscall.ECONNRESET) {
		return fmt.Errorf("局域网配对失败（若手机已开启 VPN/代理，请将 100.64.0.0/10 加入直连或绕过列表，或暂时关闭后重试）: %w", err)
	}
	return fmt.Errorf("局域网配对失败: %w", err)
}

func resolvePairTarget(ctx context.Context, params DirectPairParams) (string, int, error) {
	if params.DiscoverAddrs == nil || params.HostID == "" {
		iface, err := VerifyLANTLS(ctx, params.LANAddr, params.HostPub, 4*time.Second)
		return params.LANAddr, iface, err
	}
	probeCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	type resolved struct {
		addr  string
		iface int
	}
	winner := make(chan resolved, 1)
	var (
		wg          sync.WaitGroup
		mu          sync.Mutex
		seen        = map[string]bool{}
		primaryErr  error
		fallbackErr error
	)
	recordErr := func(err error, isPrimary bool) {
		if err == nil {
			return
		}
		mu.Lock()
		if isPrimary {
			if primaryErr == nil {
				primaryErr = err
			}
		} else if fallbackErr == nil {
			fallbackErr = err
		}
		mu.Unlock()
	}
	tryAddr := func(addr string, isPrimary bool) {
		addr = strings.TrimSpace(addr)
		if addr == "" || !ValidPeerAddress(addr) {
			return
		}
		mu.Lock()
		if seen[addr] {
			mu.Unlock()
			return
		}
		seen[addr] = true
		mu.Unlock()
		wg.Add(1)
		go func() {
			defer wg.Done()
			iface, err := VerifyLANTLS(probeCtx, addr, params.HostPub, 4*time.Second)
			if err != nil {
				recordErr(err, isPrimary)
				return
			}
			select {
			case winner <- resolved{addr: addr, iface: iface}:
				cancel()
			default:
			}
		}()
	}

	tryAddr(params.LANAddr, true)
	wg.Add(1)
	go func() {
		defer wg.Done()
		addrs, err := params.DiscoverAddrs(probeCtx, params.HostID)
		if err != nil {
			recordErr(err, false)
			return
		}
		for _, addr := range addrs {
			tryAddr(addr, false)
		}
	}()

	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()

	select {
	case got := <-winner:
		cancel()
		return got.addr, got.iface, nil
	case <-done:
		select {
		case got := <-winner:
			return got.addr, got.iface, nil
		default:
		}
		if ctx.Err() != nil {
			return "", 0, ctx.Err()
		}
		if primaryErr != nil {
			return "", 0, primaryErr
		}
		if fallbackErr != nil {
			return "", 0, fallbackErr
		}
		return "", 0, errors.New("无法连接到目标设备")
	}
}

// PairDirect pairs a controller directly with a Host over TLS 1.3 on the LAN
// without requiring a Hub. The TLS certificate is pinned to hostPub.
func PairDirect(ctx context.Context, params DirectPairParams, in PairInput, key ed25519.PrivateKey) (ClientState, DirectPairReceipt, error) {
	var state ClientState
	var receipt DirectPairReceipt
	if err := ResolveDirectPair(ctx, &params); err != nil {
		return state, receipt, err
	}
	if len(params.HostPub) != ed25519.PublicKeySize {
		return state, receipt, errors.New("invalid host public key")
	}
	var (
		targetAddr string
		ifaceIndex int
		err        error
		dialFn     func(context.Context, string, string) (net.Conn, error)
	)
	if params.DialContext != nil {
		targetAddr = "ssh-peer.invalid"
		dialFn = params.DialContext
	} else {
		targetAddr, ifaceIndex, err = resolvePairTarget(ctx, params)
		if err != nil {
			return state, receipt, wrapDirectPairError(err)
		}
		dialFn = LANDialer(4*time.Second, ifaceIndex).DialContext
	}
	in.Code = params.Code
	in.Sign(key)
	body, err := json.Marshal(in)
	if err != nil {
		return state, receipt, err
	}
	client := http.Client{
		Timeout:       12 * time.Second,
		CheckRedirect: Client.CheckRedirect,
		Transport: &http.Transport{
			DialContext:       dialFn,
			DisableKeepAlives: true,
			TLSClientConfig:   LANTLSConfig(params.HostPub),
		},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://"+targetAddr+"/pair", bytes.NewReader(body))
	if err != nil {
		return state, receipt, err
	}
	req.Header.Set("Content-Type", "application/json")
	if err = Exchange(&client, req, &receipt); err != nil {
		return state, receipt, wrapDirectPairError(err)
	}
	m := receipt.Membership
	if m.DeviceID != in.ID || m.Hub.ID != params.HostID || !bytes.Equal(m.Hub.PublicKey, params.HostPub) || m.SpaceID == "" {
		return state, receipt, errors.New("invalid direct pairing receipt")
	}
	grant, err := ParseGrant(receipt.Grant)
	if err != nil || !grant.Authentic(m.Hub, params.HostID, m.SpaceID) || grant.Grant.Controller.ID != in.ID || !bytes.Equal(grant.Grant.Controller.PublicKey, in.PublicKey) {
		return state, receipt, errors.New("invalid direct LAN grant")
	}
	lanAddr := targetAddr
	if params.DialContext != nil {
		lanAddr = params.LANAddr
	} else if lanAddr == "" {
		lanAddr = receipt.LANAddr
	}
	if lanAddr == "" {
		lanAddr = params.LANAddr
	}
	var lanAddrs []string
	if params.DialContext != nil && IsSSHAddr(params.LANAddr) {
		lanAddrs = []string{params.LANAddr}
	} else {
		lanAddrs = SanitizePeerAddrs([]string{targetAddr, receipt.LANAddr, params.LANAddr})
	}
	hostName := receipt.Host.Name
	if hostName == "" {
		hostName = params.HostName
	}
	state = ClientState{
		Origin:       "",
		Direct:       true,
		LANAddr:      lanAddr,
		LANAddrs:     lanAddrs,
		HostName:     hostName,
		HostPlatform: receipt.Host.Platform,
		Membership:   m,
		Key:          key,
	}
	return state, receipt, nil
}

type SSHShare struct {
	NodeID   string `json:"nodeId"`
	Name     string `json:"name"`
	Platform string `json:"platform"`
	Grant    string `json:"grant"`
}
