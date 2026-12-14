// Package main builds LeverCore (XCFramework for iOS and shared library for Android).
// It reuses Lever's Ed25519 request signing, TLS 1.3 leaf pinning, Bonjour
// discovery, LAN-first routing, Hub failover, and sealed push payloads while
// delegating secret persistence to the platform keystore (Keychain / Android Keystore).
package main

/*
#include <stdlib.h>
#include <stdint.h>

typedef struct {
    int32_t status;
    char* content_type;
    char* error;
    void* data;
    int64_t length;
} lever_binary_result;

typedef char* (*lever_secret_get_fn)(const char* key);
typedef int   (*lever_secret_set_fn)(const char* key, const char* value);
typedef int   (*lever_secret_del_fn)(const char* key);
typedef void  (*lever_event_fn)(const char* kind, const char* payload);
typedef void  (*lever_free_fn)(char* ptr);
typedef void  (*lever_discover_hook_fn)(void);

static char* lever_call_secret_get(lever_secret_get_fn fn, const char* key) {
    return fn ? fn(key) : NULL;
}
static int lever_call_secret_set(lever_secret_set_fn fn, const char* key, const char* val) {
    return fn ? fn(key, val) : -1;
}
static int lever_call_secret_del(lever_secret_del_fn fn, const char* key) {
    return fn ? fn(key) : -1;
}
static void lever_call_event(lever_event_fn fn, const char* kind, const char* payload) {
    if (fn) fn(kind, payload);
}
static void lever_call_free(lever_free_fn fn, char* ptr) {
    if (fn && ptr) fn(ptr);
}
static void lever_call_discover_hook(lever_discover_hook_fn fn) {
    if (fn) fn();
}
*/
import "C"

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"lever/internal/bonjour"
	"lever/internal/cloudclient"
	"lever/internal/lanclient"
	"lever/internal/markdownpreview"
	"lever/internal/model"
	"lever/internal/multinode"
	"lever/internal/relay"
	p "lever/internal/remoteproto"
	"lever/web/hubassets"
)

const (
	accountKey = "paired-controller-v1"
	grantsKey  = "lan-controller-certificates-v1"
	pushKey    = "push-controller-v1"
)

var errSecretNotFound = errors.New("secret not found")

type pushPreference struct {
	DeviceID               string `json:"deviceId"`
	Token                  string `json:"token"`
	Key                    []byte `json:"key"`
	LiveActivityStartToken string `json:"liveActivityStartToken,omitempty"`
	LiveActivityEnv        string `json:"liveActivityEnv,omitempty"`
	LiveActivityMode       string `json:"liveActivityMode,omitempty"`
	LiveActivitySilence    bool   `json:"liveActivitySilence,omitempty"`
}

type core struct {
	mu             sync.Mutex
	accountMu      sync.Mutex
	pushMu         sync.Mutex
	reqMu          sync.Mutex
	reqCancels     map[uint64]context.CancelFunc
	directory      multinode.MobileDirectory
	workspace      multinode.MobileWorkspace
	terminal       multinode.MobileTerminal
	ports          multinode.MobilePortForwarder
	lan            lanclient.Client
	stopWatch      context.CancelFunc
	watchCtx       context.Context
	watchGen       uint64
	hubRealtime    *mobileRealtime
	directRTs      map[string]*directPeerRealtime
	chatWatchMu    sync.Mutex
	chatWatchKey   string
	chatWatchRoute string
	reconcileMu          sync.Mutex
	lastHubDevices       []p.Device
	lastHubDevicesFailed atomic.Bool
	hubDirectoryTimeout  time.Duration
	demo                 *demoState

	secretCacheMu sync.RWMutex
	secretCache   map[string][]byte

	cloudCfgMu    sync.Mutex
	cloudCliMu    sync.Mutex
	cloudCli      *cloudclient.Client
	cloudCliBase  string
	cloudCliDevID string
	oauthMu            sync.Mutex
	pendingOAuth       map[string]mobilePendingOAuth
	activeCloudInvites map[string]mobileActiveCloudInvite

	cbMu         sync.RWMutex
	getFn        C.lever_secret_get_fn
	setFn        C.lever_secret_set_fn
	delFn        C.lever_secret_del_fn
	eventFn      C.lever_event_fn
	freeFn       C.lever_free_fn
	discoverFn   C.lever_discover_hook_fn
	platformName string
	defaultName  string
	locale       string
	memStore     map[string]string
}

func normalizeCoreLocale(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if strings.HasPrefix(strings.ToLower(trimmed), "zh") {
		return "zh-CN"
	}
	return "en-US"
}

func (c *core) currentLocale() string {
	c.cbMu.RLock()
	loc := c.locale
	c.cbMu.RUnlock()
	if loc == "" {
		return "en-US"
	}
	return loc
}

func (c *core) isChinese() bool {
	return c.currentLocale() == "zh-CN"
}

func (c *core) tr(zh, en string) string {
	if c.isChinese() {
		return zh
	}
	return en
}

func (c *core) setLocale(raw string, syncPush *bool) string {
	loc := normalizeCoreLocale(raw)
	c.cbMu.Lock()
	prev := c.locale
	c.locale = loc
	c.cbMu.Unlock()

	if prev != loc {
		c.mu.Lock()
		if c.demo != nil {
			c.demo.close()
			c.demo = newDemoState(loc == "zh-CN")
			c.mu.Unlock()
			c.emit("refresh", "")
		} else {
			c.mu.Unlock()
		}
		shouldSync := prev != ""
		if syncPush != nil {
			shouldSync = *syncPush
		}
		if shouldSync {
			go c.syncPushLocale(loc)
		}
	}
	return loc
}

func acceptLanguageHeader(loc string) http.Header {
	if strings.TrimSpace(loc) == "" {
		return nil
	}
	return http.Header{"Accept-Language": {loc}}
}

func (c *core) syncPushLocale(loc string) {
	if c.isDemoMode() {
		return
	}
	accounts, err := c.accounts()
	if err != nil {
		return
	}
	payload, err := json.Marshal(p.PushPreferences{Locale: &loc})
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	if !accounts.IsDirect() {
		_ = accounts.ClientState.DoRawIdempotent(ctx, http.MethodPatch, accounts.SpacePath()+"/push", payload, acceptLanguageHeader(loc), nil)
	}
	for _, peer := range accounts.DirectPeers() {
		tctx, tcancel := context.WithTimeout(ctx, 4*time.Second)
		_ = c.directPeerPush(tctx, peer, http.MethodPatch, "/push", payload, nil)
		tcancel()
	}
}

var instance = newCore()

func newCore() *core {
	c := &core{
		memStore:    map[string]string{},
		secretCache: map[string][]byte{},
		reqCancels:  map[uint64]context.CancelFunc{},
	}
	c.lan.LoadGrant = c.loadGrant
	c.lan.SaveGrant = c.saveGrant
	c.lan.OnAddressResolved = c.rememberDirectAddr
	c.lan.OnNetworkChanged = relay.ResetTransportHints
	c.lan.DialCustom = c.dialRelayPeer
	c.lan.CanDialRelay = c.canDialRelayPeer
	c.directory.OnRevoked = c.handleDirectRevoked
	c.directory.OnRouteChanged = func() { go c.reconcileRealtimeRoutes() }
	return c
}

func (c *core) beginRequestContext(reqID uint64, timeout time.Duration) (context.Context, func()) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	if reqID == 0 {
		return ctx, cancel
	}
	c.reqMu.Lock()
	if prev := c.reqCancels[reqID]; prev != nil {
		prev()
	}
	c.reqCancels[reqID] = cancel
	c.reqMu.Unlock()
	return ctx, func() {
		c.reqMu.Lock()
		delete(c.reqCancels, reqID)
		c.reqMu.Unlock()
		cancel()
	}
}

func (c *core) cancelRequest(reqID uint64) {
	if reqID == 0 {
		return
	}
	c.reqMu.Lock()
	cancel := c.reqCancels[reqID]
	delete(c.reqCancels, reqID)
	c.reqMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (c *core) secretGet(key string) ([]byte, error) {
	c.cbMu.RLock()
	fn, freeFn := c.getFn, c.freeFn
	c.cbMu.RUnlock()
	if fn == nil {
		c.mu.Lock()
		v, ok := c.memStore[key]
		c.mu.Unlock()
		if !ok {
			return nil, errSecretNotFound
		}
		return []byte(v), nil
	}
	c.secretCacheMu.RLock()
	if cached, ok := c.secretCache[key]; ok {
		out := append([]byte(nil), cached...)
		c.secretCacheMu.RUnlock()
		return out, nil
	}
	c.secretCacheMu.RUnlock()
	ck := C.CString(key)
	defer C.free(unsafe.Pointer(ck))
	out := C.lever_call_secret_get(fn, ck)
	if out == nil {
		return nil, errSecretNotFound
	}
	val := C.GoString(out)
	if freeFn != nil {
		C.lever_call_free(freeFn, out)
	} else {
		C.free(unsafe.Pointer(out))
	}
	raw := []byte(val)
	c.secretCacheMu.Lock()
	if c.secretCache == nil {
		c.secretCache = map[string][]byte{}
	}
	c.secretCache[key] = append([]byte(nil), raw...)
	c.secretCacheMu.Unlock()
	return raw, nil
}

func (c *core) secretSet(key string, val []byte) error {
	c.cbMu.RLock()
	fn := c.setFn
	c.cbMu.RUnlock()
	if fn == nil {
		c.mu.Lock()
		c.memStore[key] = string(val)
		c.mu.Unlock()
		return nil
	}
	ck := C.CString(key)
	cv := C.CString(string(val))
	defer C.free(unsafe.Pointer(ck))
	defer C.free(unsafe.Pointer(cv))
	if C.lever_call_secret_set(fn, ck, cv) != 0 {
		return errors.New(c.tr("无法保存凭证到系统钥匙串", "Unable to save credentials to system keychain"))
	}
	c.secretCacheMu.Lock()
	if c.secretCache == nil {
		c.secretCache = map[string][]byte{}
	}
	c.secretCache[key] = append([]byte(nil), val...)
	c.secretCacheMu.Unlock()
	return nil
}

func (c *core) secretDelete(key string) error {
	c.cbMu.RLock()
	fn := c.delFn
	c.cbMu.RUnlock()
	if fn == nil {
		c.mu.Lock()
		delete(c.memStore, key)
		c.mu.Unlock()
		return nil
	}
	ck := C.CString(key)
	defer C.free(unsafe.Pointer(ck))
	if C.lever_call_secret_del(fn, ck) != 0 {
		return errors.New(c.tr("无法从系统钥匙串移除凭证", "Unable to remove credentials from system keychain"))
	}
	c.secretCacheMu.Lock()
	delete(c.secretCache, key)
	c.secretCacheMu.Unlock()
	return nil
}

func (c *core) emit(kind, payload string) {
	c.cbMu.RLock()
	fn := c.eventFn
	c.cbMu.RUnlock()
	if fn == nil {
		return
	}
	ck := C.CString(kind)
	cp := C.CString(payload)
	defer C.free(unsafe.Pointer(ck))
	defer C.free(unsafe.Pointer(cp))
	C.lever_call_event(fn, ck, cp)
}

func (c *core) accounts() (multinode.Accounts, error) {
	var a multinode.Accounts
	raw, err := c.secretGet(accountKey)
	if err != nil {
		return a, err
	}
	if err = json.Unmarshal(raw, &a); err != nil {
		return a, err
	}
	if len(a.Key) != ed25519.PrivateKeySize || a.Membership.Role != p.Controller {
		return a, errors.New("invalid controller credential")
	}
	return a, nil
}
func (c *core) paired() (p.ClientState, error) { a, err := c.accounts(); return a.ClientState, err }

func (c *core) savedGrants() map[string]string {
	out := map[string]string{}
	raw, err := c.secretGet(grantsKey)
	if err == nil {
		_ = json.Unmarshal(raw, &out)
	}
	return out
}

func (c *core) loadGrant(key string) string {
	c.accountMu.Lock()
	defer c.accountMu.Unlock()
	return c.savedGrants()[key]
}

func (c *core) saveGrant(key, token string) {
	c.accountMu.Lock()
	defer c.accountMu.Unlock()
	a, err := c.accounts()
	if err != nil || !a.OwnsRouteKey(key) {
		return
	}
	grants := c.savedGrants()
	grants[key] = token
	raw, _ := json.Marshal(grants)
	_ = c.secretSet(grantsKey, raw)
}

type directPeerSummary struct {
	NodeID       string   `json:"nodeId"`
	HostName     string   `json:"hostName"`
	HostPlatform string   `json:"hostPlatform"`
	LANAddr      string   `json:"lanAddr,omitempty"`
	LANAddrs     []string `json:"lanAddrs,omitempty"`
}

func (c *core) listDirectPeers(accounts multinode.Accounts) []directPeerSummary {
	peers := accounts.DirectPeers()
	out := make([]directPeerSummary, 0, len(peers))
	for _, st := range peers {
		addrs := st.SavedLANAddrs()
		primary := st.LANAddr
		if primary == "" && len(addrs) > 0 {
			primary = addrs[0]
		}
		out = append(out, directPeerSummary{
			NodeID:       st.Membership.Hub.ID,
			HostName:     st.HostName,
			HostPlatform: st.HostPlatform,
			LANAddr:      primary,
			LANAddrs:     addrs,
		})
	}
	return out
}

func (c *core) reconnectDirectPeer(ctx context.Context, hostID, rawInput string) (map[string]any, error) {
	accounts, err := c.accounts()
	if err != nil {
		return nil, err
	}
	st, ok := accounts.DirectPeer(hostID)
	if !ok {
		return nil, errors.New(c.tr("未找到对应的已配对直连设备", "Paired direct device not found"))
	}
	var savedPorts []int
	for _, addr := range st.SavedLANAddrs() {
		if _, portStr, err := net.SplitHostPort(addr); err == nil {
			if port, err := strconv.Atoi(portStr); err == nil && port > 0 && port <= 65535 {
				savedPorts = append(savedPorts, port)
			}
		}
	}
	candidates, err := p.ResolveReconnectTargets(rawInput, hostID, savedPorts...)
	if err != nil {
		return nil, err
	}
	verifyCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	verifiedAddr, dev, err := c.lan.VerifyAndPinDirectAddr(verifyCtx, st, hostID, candidates)
	if err != nil {
		var he *p.HTTPError
		if errors.As(err, &he) && he.Revoked {
			c.handleDirectRevoked(st)
			return nil, errors.New(c.tr("电脑端已撤销此设备的局域网授权", "LAN authorization for this device was revoked on the host computer"))
		}
		return nil, err
	}

	var savedAddrs []string
	c.accountMu.Lock()
	if current, readErr := c.accounts(); readErr == nil {
		addrChanged := current.UpdateDirectAddr(hostID, verifiedAddr)
		metaChanged := current.UpdateDirectMeta(hostID, dev.Name, dev.Platform)
		if addrChanged || metaChanged {
			if raw, mErr := json.Marshal(current); mErr == nil {
				_ = c.secretSet(accountKey, raw)
			}
		}
		if updated, found := current.DirectPeer(hostID); found {
			savedAddrs = updated.SavedLANAddrs()
		}
	}
	c.accountMu.Unlock()
	if len(savedAddrs) == 0 {
		savedAddrs = []string{verifiedAddr}
	}
	c.restartWatchIfActive()
	c.emit("refresh", "")
	return map[string]any{
		"nodeId":   hostID,
		"lanAddr":  verifiedAddr,
		"lanAddrs": savedAddrs,
		"device":   dev,
	}, nil
}

func (c *core) reconnectDirectLink(ctx context.Context, link string) (map[string]any, error) {
	params, ok, err := p.ParseDirectAddrLink(link)
	if !ok {
		return nil, errors.New(c.tr("无效的局域网地址二维码", "Invalid LAN address QR code"))
	}
	if err != nil {
		return nil, err
	}
	accounts, err := c.accounts()
	if err != nil {
		return nil, err
	}
	if _, found := accounts.DirectPeer(params.HostID); !found {
		return nil, errors.New(c.tr("该地址码对应的电脑尚未与此手机配对，请先配对新设备", "This computer is not paired with your phone yet. Pair it as a new device first"))
	}
	return c.reconnectDirectPeer(ctx, params.HostID, link)
}

func (c *core) rememberDirectAddr(st p.ClientState, host, addr string) {
	if !st.IsDirect() || host == "" || addr == "" {
		return
	}
	c.accountMu.Lock()
	defer c.accountMu.Unlock()
	a, err := c.accounts()
	if err != nil || !a.UpdateDirectAddr(host, addr) {
		return
	}
	raw, err := json.Marshal(a)
	if err != nil {
		return
	}
	_ = c.secretSet(accountKey, raw)
}

func (c *core) closeRealtimeLocked() {
	c.watchCtx = nil
	if c.hubRealtime != nil {
		c.hubRealtime.Close()
		c.hubRealtime = nil
	}
	for id, dr := range c.directRTs {
		dr.Close()
		delete(c.directRTs, id)
	}
}

func (c *core) restartWatchIfActive() {
	c.mu.Lock()
	active := c.stopWatch != nil
	gen := c.watchGen
	if active {
		c.stopWatch()
		c.stopWatch = nil
		c.closeRealtimeLocked()
	}
	c.mu.Unlock()
	if active {
		_ = c.watch(true, gen)
	}
}

func (c *core) closeIdleHubConnections() {
	if accounts, err := c.accounts(); err == nil && !accounts.IsDirect() && accounts.Origin != "" {
		accounts.ClientState.CloseIdleConnections()
	}
}

func (c *core) networkChanged() {
	if c.isDemoMode() {
		return
	}
	c.lan.NetworkChanged()
	c.directory.ResetRouteHysteresis()
	c.closeIdleHubConnections()
	c.restartWatchIfActive()
	c.restartChatWatchIfActive()
	c.emit("refresh", "")
}

func (c *core) prepareReconnect(forceRestart bool) {
	if c.isDemoMode() {
		return
	}
	c.lan.ResetIdle()
	c.closeIdleHubConnections()
	if forceRestart || c.directory.HasOfflineNode() {
		c.directory.ResetRouteHysteresis()
		if c.directory.HasOfflineNode() {
			c.lan.NetworkChanged()
		}
		c.restartWatchIfActive()
		c.restartChatWatchIfActive()
	}
}

func isValidPairLink(link string) bool {
	if isDemoPairLink(link) {
		return true
	}
	if _, ok := cloudclient.ParseDeviceInviteLink(link); ok {
		return true
	}
	if _, isDirect, err := p.ParseDirectPairLink(link); isDirect {
		return err == nil
	}
	_, err := p.ParseHubPairLink(link)
	return err == nil
}

func (c *core) forget(st p.ClientState) (bool, error) {
	a, err := c.accounts()
	if err != nil {
		return false, err
	}
	removed, remaining := a.Remove(st)
	if !removed {
		return false, nil
	}
	c.lan.Forget(st)
	c.workspace.Close()
	c.terminal.Close()
	c.ports.CloseAll()
	c.directory.Clear()
	c.mu.Lock()
	if c.stopWatch != nil {
		c.stopWatch()
		c.stopWatch = nil
	}
	c.closeRealtimeLocked()
	c.lastHubDevices = nil
	c.mu.Unlock()
	c.stopChatWatchStream()
	if remaining {
		raw, err := json.Marshal(a)
		if err != nil {
			return false, err
		}
		if err = c.secretSet(accountKey, raw); err != nil {
			return false, err
		}
		if !st.IsDirect() {
			_ = c.secretDelete(pushKey)
			_ = c.secretDelete(grantsKey)
		}
		return true, nil
	}
	_ = c.secretDelete(grantsKey)
	_ = c.secretDelete(pushKey)
	if err := c.secretDelete(accountKey); err != nil {
		return false, err
	}
	return true, nil
}

func (c *core) handleDirectRevoked(st p.ClientState) {
	c.accountMu.Lock()
	removed, err := c.forget(st)
	c.accountMu.Unlock()
	if err == nil && removed {
		c.emit("unpaired", st.Membership.Hub.ID)
	}
}

func (c *core) clientPlatform() string {
	c.cbMu.RLock()
	p := strings.TrimSpace(c.platformName)
	c.cbMu.RUnlock()
	if p != "" {
		return p
	}
	if runtime.GOOS == "android" {
		return "android"
	}
	return "ios"
}

func (c *core) clientDefaultName() string {
	c.cbMu.RLock()
	name := strings.TrimSpace(c.defaultName)
	c.cbMu.RUnlock()
	if name != "" {
		return name
	}
	if c.clientPlatform() == "android" {
		return "Android"
	}
	return "iPhone"
}

func (c *core) callDiscoveryHook() {
	c.cbMu.RLock()
	fn := c.discoverFn
	c.cbMu.RUnlock()
	if fn != nil {
		C.lever_call_discover_hook(fn)
	}
}

func (c *core) pair(link, deviceName string) error {
	if isDemoPairLink(link) {
		return c.enterDemoMode()
	}
	if _, ok := cloudclient.ParseDeviceInviteLink(link); ok {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_, err := c.joinMobileCloudInvite(ctx, link, deviceName)
		return err
	}
	c.accountMu.Lock()
	defer c.accountMu.Unlock()
	a, err := c.accounts()
	if err != nil && !errors.Is(err, errSecretNotFound) {
		return err
	}
	name := strings.TrimSpace(deviceName)
	if name == "" {
		name = "Lever"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	discover := func(dctx context.Context, host string) ([]string, error) {
		c.callDiscoveryHook()
		if c.lan.DiscoverAddrs != nil {
			return c.lan.DiscoverAddrs(dctx, host)
		}
		return bonjour.DiscoverAddrs(dctx, host)
	}
	if err = a.PairWithDiscover(ctx, link, name, c.clientPlatform(), discover); err != nil {
		// If direct LAN pairing failed while a Standalone or Cloud Relay is configured,
		// automatically fall back to pairing with the target Host over Blind Relay.
		if params, isDirect, perr := p.ParseDirectPairLink(link); isDirect && perr == nil && params.HostID != "" && len(params.HostPub) == ed25519.PublicKeySize && c.canDialRelayPeer(params.HostID) {
			if rerr := c.pairDirectViaRelay(ctx, &a, params, name); rerr != nil {
				return err
			}
		} else {
			return err
		}
	}
	raw, err := json.Marshal(a)
	if err != nil {
		return err
	}
	if err = c.secretSet(accountKey, raw); err != nil {
		return err
	}
	c.clearDemoModeLocked()
	c.lan.NetworkChanged()
	c.directory.Clear()
	c.mu.Lock()
	if c.stopWatch != nil {
		c.stopWatch()
		c.stopWatch = nil
	}
	c.closeRealtimeLocked()
	c.lastHubDevices = nil
	c.mu.Unlock()
	c.stopChatWatchStream()
	return nil
}

func (c *core) unpair(id string) error {
	if c.isDemoMode() {
		return c.exitDemoMode()
	}
	c.accountMu.Lock()
	a, err := c.accounts()
	c.accountMu.Unlock()
	if err != nil {
		if errors.Is(err, errSecretNotFound) {
			return nil
		}
		return err
	}
	st, err := a.SelectForRemoval(id)
	if err != nil {
		return err
	}
	// Best-effort remote revocation (short timeout). Never trap the user on an
	// already shut-down or unreachable Hub server when disconnecting locally.
	_ = multinode.Revoke(context.Background(), &c.lan, st)
	c.accountMu.Lock()
	defer c.accountMu.Unlock()
	_, err = c.forget(st)
	return err
}

func (c *core) requestDirect(ctx context.Context, st p.ClientState, method, path, body string) (json.RawMessage, error) {
	mb := st.Membership
	spacePath := st.SpacePath()
	if method == http.MethodPost && (path == spacePath+"/read" || path == spacePath+"/cleared") {
		var envelope struct {
			DeviceID string          `json:"deviceId"`
			Items    json.RawMessage `json:"items"`
		}
		if err := json.Unmarshal([]byte(body), &envelope); err != nil {
			return nil, err
		}
		if envelope.DeviceID == "" {
			return nil, errors.New("missing deviceId")
		}
		peerPath := "/peer/v1/sessions/read"
		if path == spacePath+"/cleared" {
			peerPath = "/peer/v1/sessions/cleared"
		}
		payload, err := json.Marshal(map[string]json.RawMessage{"items": envelope.Items})
		if err != nil {
			return nil, err
		}
		resp, err := c.lan.OpenPeer(ctx, st, envelope.DeviceID, http.MethodPost, peerPath, payload, nil)
		if err != nil {
			var he *p.HTTPError
			if errors.As(err, &he) && he.Revoked {
				c.handleDirectRevoked(st)
				return nil, err
			}
			if isOfflineTransportError(err) {
				cursorRoute := "/sessions/read"
				if path == spacePath+"/cleared" {
					cursorRoute = "/sessions/cleared"
				}
				if c.tryEnqueueMobileDropboxForRequest(ctx, envelope.DeviceID, st.Membership.Hub.PublicKey, http.MethodPost, cursorRoute, payload) {
					return json.RawMessage(`{"queued":true,"via":"dropbox"}`), nil
				}
			}
			return nil, err
		}
		defer resp.Body.Close()
		raw, err := io.ReadAll(resp.Body)
		if err != nil {
			return nil, err
		}
		if resp.StatusCode >= 400 {
			if resp.Header.Get(p.HeaderRevoked) == "1" {
				c.handleDirectRevoked(st)
			}
			return nil, &p.HTTPError{Status: resp.StatusCode, Message: strings.TrimSpace(string(raw)), Revoked: resp.Header.Get(p.HeaderRevoked) == "1"}
		}
		return json.RawMessage(raw), nil
	}
	if method == "GET" && path == "/api/me" {
		name := st.HostName
		if name == "" {
			name = c.tr("局域网直连", "LAN Direct")
		}
		raw, _ := json.Marshal(map[string]any{
			"hub":      mb.Hub,
			"userId":   mb.UserID,
			"spaces":   []p.Space{{ID: mb.SpaceID, Kind: "personal", Name: name}},
			"deviceId": mb.DeviceID,
			"origin":   "",
		})
		return raw, nil
	}
	if method == "GET" && path == spacePath+"/devices" {
		hostName := st.HostName
		if hostName == "" {
			hostName = c.tr("我的电脑", "My Computer")
		}
		hostPlatform := st.HostPlatform
		if hostPlatform == "" {
			hostPlatform = "darwin"
		}
		hostDev := p.Device{
			Identity: mb.Hub,
			SpaceID:  mb.SpaceID,
			Name:     hostName,
			Role:     p.Workstation,
			Platform: hostPlatform,
			Online:   false,
		}
		pingCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		if live, err := c.lan.HostInfo(pingCtx, st, mb.Hub.ID); err == nil {
			hostDev = live
		} else {
			var he *p.HTTPError
			if errors.As(err, &he) && he.Revoked {
				c.handleDirectRevoked(st)
			}
		}
		selfDev := p.Device{
			Identity: p.Identity{ID: mb.DeviceID},
			SpaceID:  mb.SpaceID,
			Name:     c.clientDefaultName(),
			Role:     p.Controller,
			Platform: c.clientPlatform(),
			Online:   true,
		}
		raw, _ := json.Marshal([]p.Device{hostDev, selfDev})
		return raw, nil
	}
	if method == "GET" && path == spacePath+"/read" {
		return json.RawMessage("{}"), nil
	}
	if method == "GET" && path == spacePath+"/cleared" {
		return json.RawMessage("{}"), nil
	}
	if method == "GET" && path == spacePath+"/push" {
		return json.RawMessage(`{"available":false,"enabled":false,"silenceWhenDesktopActive":true,"notifyRequests":true,"notifyAlerts":true,"notifyResults":true,"notifyFailures":true,"liveActivityMode":"always","liveActivitySilence":false}`), nil
	}
	if strings.HasPrefix(path, spacePath+"/nodes/") {
		return nil, errors.New(c.tr("暂时无法连接目标电脑，请检查网络或中继状态", "Unable to reach the computer; check network or relay status"))
	}
	return nil, errors.New(c.tr("该功能仅在连接 Lever Hub 时可用", "This feature requires Lever Hub"))
}

func requestTimeout(method, path string) time.Duration {
	if method == http.MethodGet {
		if u, err := url.ParseRequestURI(path); err == nil {
			if strings.HasSuffix(u.Path, "/composer") || strings.HasSuffix(u.Path, "/models") {
				ref := u.Query().Get("refresh")
				if ref == "true" || ref == "1" {
					return 100 * time.Second
				}
			}
		}
	}
	if method == http.MethodPost || method == http.MethodPut {
		clean := path
		if idx := strings.IndexByte(clean, '?'); idx >= 0 {
			clean = clean[:idx]
		}
		if clean == "/native/attachments/upload" || clean == "/native/attachments/download" {
			return 15 * time.Minute
		}
		if strings.HasSuffix(clean, "/attachments") ||
			strings.HasSuffix(clean, "/file") ||
			strings.HasSuffix(clean, "/avatars") ||
			strings.HasSuffix(clean, "/tasks/note-assets") ||
			(strings.Contains(clean, "/outbox/") && strings.Contains(clean, "/assets/")) {
			return 60 * time.Second
		}
	}
	return 30 * time.Second
}

// tryColdHubPeerGET lets cold-start read-only node requests (e.g. /overview,
// /chats, /tasks) reach the Hub in the very first RTT concurrently with
// GET /devices, before MobileDirectory has finished its initial Refresh().
// Hub still enforces full Ed25519 device auth, membership, revocation, and
// Host-side access/approval checks.
func (c *core) tryColdHubPeerGET(
	ctx context.Context,
	accounts multinode.Accounts,
	method, path string,
	dirErr error,
) (json.RawMessage, string, bool, error) {
	if method != http.MethodGet || accounts.IsDirect() || accounts.Origin == "" || c.directory.HasRefreshed() {
		return nil, "", false, nil
	}
	var he *p.HTTPError
	if !errors.As(dirErr, &he) || he.Status != http.StatusNotFound || he.Message != "unknown device" {
		return nil, "", false, nil
	}
	suffix, matched := strings.CutPrefix(path, accounts.SpacePath()+"/nodes/")
	if !matched {
		suffix, matched = strings.CutPrefix(path, "/api/nodes/")
	}
	if !matched {
		return nil, "", false, nil
	}
	nodeID, route, okSplit := strings.Cut(suffix, "/")
	if !okSplit || nodeID == "" || route == "" {
		return nil, "", false, nil
	}
	if _, isDirect := accounts.DirectPeer(nodeID); isDirect {
		return nil, "", false, nil
	}
	hubTarget := accounts.SpacePath() + "/nodes/" + url.PathEscape(nodeID) + "/" + route
	req, err := accounts.ClientState.Request(ctx, http.MethodGet, hubTarget, nil)
	if err != nil {
		return nil, "", true, err
	}
	req.Header.Set("Accept-Language", c.currentLocale())
	httpClient := accounts.ClientState.HTTPClient()
	if requestTimeout(method, path) > 30*time.Second {
		httpClient = accounts.ClientState.StreamingClient()
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, "", true, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		msg := strings.TrimSpace(string(b))
		revoked := resp.Header.Get(p.HeaderRevoked) == "1"
		if resp.StatusCode == http.StatusUnauthorized && (revoked || !strings.Contains(msg, "clock skew")) {
			var unpaired bool
			c.accountMu.Lock()
			current, readErr := c.paired()
			if readErr == nil && current.Membership.Token == accounts.ClientState.Membership.Token {
				removed, ferr := c.forget(accounts.ClientState)
				unpaired = ferr == nil && removed
			}
			c.accountMu.Unlock()
			if unpaired {
				c.emit("unpaired", "")
			}
		}
		if resp.StatusCode == http.StatusNotFound {
			// Defer authoritative deletion/cache-eviction to GET /devices.
			return nil, "", true, &p.HTTPError{Status: http.StatusNotFound, Message: "unknown device"}
		}
		return nil, "", true, &p.HTTPError{Status: resp.StatusCode, Message: msg, Revoked: revoked}
	}
	var raw json.RawMessage
	if err := json.NewDecoder(resp.Body).Decode(&raw); err != nil {
		return nil, "", true, err
	}
	return raw, resp.Header.Get("X-Lever-Source"), true, nil
}

func (c *core) request(reqID uint64, method, path, body string) (json.RawMessage, string, error) {
	if method == "POST" && path == "/native/locale" {
		var args struct {
			Locale   string `json:"locale"`
			SyncPush *bool  `json:"syncPush,omitempty"`
		}
		if err := json.Unmarshal([]byte(body), &args); err != nil {
			return nil, "", err
		}
		loc := c.setLocale(args.Locale, args.SyncPush)
		raw, err := json.Marshal(map[string]string{"locale": loc})
		return raw, "", err
	}
	if method == "POST" && path == "/native/markdown/render" {
		var args struct {
			Markdown       string `json:"markdown"`
			DocPath        string `json:"docPath"`
			RootPath       string `json:"rootPath"`
			AllowHostPaths bool   `json:"allowHostPaths"`
		}
		if err := json.Unmarshal([]byte(body), &args); err != nil {
			return nil, "", err
		}
		rendered := markdownpreview.Render(args.Markdown, markdownpreview.Options{
			DocumentPath:   args.DocPath,
			RootPath:       args.RootPath,
			AllowHostPaths: args.AllowHostPaths,
		})
		raw, err := json.Marshal(map[string]string{"html": rendered})
		return raw, "", err
	}
	if raw, ok, rerr := c.handleRelayCloudRequest(reqID, method, path, body); ok {
		return raw, "", rerr
	}
	if c.isDemoMode() {
		return c.demoRequest(method, path, body)
	}
	accounts, err := c.accounts()
	if err != nil {
		return nil, "", err
	}
	ctx, finish := c.beginRequestContext(reqID, requestTimeout(method, path))
	defer finish()
	if method == "POST" && path == "/native/attachments/upload" {
		var args struct {
			TransferID string `json:"transferId"`
			DeviceID   string `json:"deviceId"`
			ChatID     string `json:"chatId"`
			AgentID    string `json:"agentId"`
			Name       string `json:"name"`
			Path       string `json:"path"`
		}
		if err := json.Unmarshal([]byte(body), &args); err != nil {
			return nil, "", err
		}
		var lastEmit time.Time
		emitProgress := func(done, total int64) {
			if args.TransferID == "" {
				return
			}
			now := time.Now()
			if done > 0 && done < total && !lastEmit.IsZero() && now.Sub(lastEmit) < 150*time.Millisecond {
				return
			}
			lastEmit = now
			b, _ := json.Marshal(map[string]any{
				"transferId": args.TransferID,
				"direction":  "upload",
				"done":       done,
				"total":      total,
			})
			c.emit("transfer.progress", string(b))
		}
		att, err := c.directory.UploadFileChunked(ctx, args.DeviceID, args.ChatID, args.AgentID, args.Name, args.Path, emitProgress)
		if err != nil {
			return nil, "", err
		}
		raw, err := json.Marshal(att)
		return raw, "", err
	}
	if method == "POST" && path == "/native/attachments/download" {
		var args struct {
			TransferID   string `json:"transferId"`
			DeviceID     string `json:"deviceId"`
			AttachmentID string `json:"attachmentId"`
			DestPath     string `json:"destPath"`
		}
		if err := json.Unmarshal([]byte(body), &args); err != nil {
			return nil, "", err
		}
		if args.AttachmentID == "" || strings.ContainsAny(args.AttachmentID, "/\\%?#") || strings.Contains(args.AttachmentID, "..") {
			return nil, "", errors.New(c.tr("无效的附件 ID", "Invalid attachment ID"))
		}
		emitProgress := func(done, total int64) {
			if args.TransferID == "" {
				return
			}
			b, _ := json.Marshal(map[string]any{
				"transferId": args.TransferID,
				"direction":  "download",
				"done":       done,
				"total":      total,
			})
			c.emit("transfer.progress", string(b))
		}
		ct, written, err := c.directory.DownloadToFile(ctx, args.DeviceID, "/attachments/"+url.PathEscape(args.AttachmentID), args.DestPath, model.MaxAttachmentBytes, emitProgress)
		if err != nil {
			return nil, "", err
		}
		raw, err := json.Marshal(map[string]any{
			"path":        args.DestPath,
			"contentType": ct,
			"size":        written,
		})
		return raw, "", err
	}
	if method == "GET" && path == "/native/direct-peers" {
		raw, err := json.Marshal(c.listDirectPeers(accounts))
		return raw, "", err
	}
	if method == "POST" && path == "/native/direct-peers/reconnect-link" {
		var args struct {
			Link string `json:"link"`
		}
		if err := json.Unmarshal([]byte(body), &args); err != nil {
			return nil, "", err
		}
		res, err := c.reconnectDirectLink(ctx, args.Link)
		if err != nil {
			return nil, "", err
		}
		raw, err := json.Marshal(res)
		return raw, "", err
	}
	if method == "POST" && strings.HasPrefix(path, "/native/direct-peers/") && strings.HasSuffix(path, "/reconnect") {
		id := strings.TrimSuffix(strings.TrimPrefix(path, "/native/direct-peers/"), "/reconnect")
		if id == "" || strings.Contains(id, "/") {
			return nil, "", errors.New("missing node id")
		}
		var args struct {
			Address string `json:"address"`
		}
		if err := json.Unmarshal([]byte(body), &args); err != nil {
			return nil, "", err
		}
		res, err := c.reconnectDirectPeer(ctx, id, args.Address)
		if err != nil {
			return nil, "", err
		}
		raw, err := json.Marshal(res)
		return raw, "", err
	}
	if method == "DELETE" && strings.HasPrefix(path, "/native/direct-peers/") {
		id := strings.TrimPrefix(path, "/native/direct-peers/")
		if id == "" {
			return nil, "", errors.New("missing node id")
		}
		return json.RawMessage("true"), "", c.unpair(id)
	}
	if method == "POST" && (path == "/native/workspace/close" || path == "/native/terminal/close") {
		if path == "/native/workspace/close" && (body == "" || body == "{}" || body == "null") {
			c.workspace.Close()
			return json.RawMessage("true"), "", nil
		}
		var args struct{ Host string }
		if err := json.Unmarshal([]byte(body), &args); err != nil {
			return nil, "", err
		}
		switch path {
		case "/native/terminal/close":
			c.terminal.CloseHost(args.Host)
		default:
			c.workspace.CloseHost(args.Host)
		}
		return json.RawMessage("true"), "", nil
	}
	if path == "/native/terminal" && method == "POST" {
		var args multinode.TerminalRequest
		if err := json.Unmarshal([]byte(body), &args); err != nil {
			return nil, "", err
		}
		location, err := c.terminal.Open(&c.directory, args)
		if err != nil {
			return nil, "", err
		}
		raw, err := json.Marshal(location)
		return raw, "", err
	}
	if path == "/native/workspace" && method == "POST" {
		var args struct{ Node, Agent, Chat string }
		if err := json.Unmarshal([]byte(body), &args); err != nil {
			return nil, "", err
		}
		location, err := c.workspace.Open(&c.directory, hubassets.Assets(), args.Node, args.Agent, args.Chat)
		if err != nil {
			return nil, "", err
		}
		raw, err := json.Marshal(location)
		return raw, "", err
	}
	if path == "/native/ports/forward" && method == "GET" {
		raw, err := json.Marshal(c.ports.List())
		return raw, "", err
	}
	if path == "/native/ports/forward" && method == "POST" {
		var args struct {
			Node string `json:"node"`
			Port int    `json:"port"`
		}
		if err := json.Unmarshal([]byte(body), &args); err != nil {
			return nil, "", err
		}
		info, err := c.ports.Start(&c.directory, args.Node, args.Port)
		if err != nil {
			return nil, "", err
		}
		raw, err := json.Marshal(info)
		return raw, "", err
	}
	if strings.HasPrefix(path, "/native/ports/forward/") && method == "DELETE" {
		id := strings.TrimPrefix(path, "/native/ports/forward/")
		c.ports.Stop(id)
		return json.RawMessage("true"), "", nil
	}
	if raw, ok, e := c.handlePushRequest(ctx, accounts, method, path, body); ok {
		return raw, "", e
	}
	if raw, source, ok, e := c.directory.Request(ctx, accounts.SpacePath(), method, path, body); ok {
		if e != nil {
			var he *p.HTTPError
			if errors.As(e, &he) && he.Status == http.StatusNotFound && he.Message == "unknown device" {
				// Cold-start background push / Live Activity inline action (approval answer
				// or mark-read) before GET /devices has run: lazily probe just this target host.
				if nodeID, route := extractNodeRouteFromPath(accounts.SpacePath(), path); nodeID != "" && isColdStartPushAction(method, route) && c.directory.EnsureNode(ctx, accounts, &c.lan, nodeID) {
					if retryRaw, retrySource, retryOK, retryErr := c.directory.Request(ctx, accounts.SpacePath(), method, path, body); retryOK {
						raw, source, e = retryRaw, retrySource, retryErr
					}
				}
			}
		}
		if e != nil {
			if coldRaw, coldSource, handled, coldErr := c.tryColdHubPeerGET(ctx, accounts, method, path, e); handled {
				return coldRaw, coldSource, coldErr
			}
		}
		if e != nil && isOfflineTransportError(e) {
			suffix, matched := strings.CutPrefix(path, accounts.SpacePath()+"/nodes/")
			if !matched {
				suffix, matched = strings.CutPrefix(path, "/api/nodes/")
			}
			if matched {
				if nodeID, route, okSplit := strings.Cut(suffix, "/"); okSplit && nodeID != "" && route != "" {
					if peer, okPeer := accounts.DirectPeer(nodeID); okPeer {
						if c.tryEnqueueMobileDropboxForRequest(ctx, nodeID, peer.Membership.Hub.PublicKey, method, "/"+route, []byte(body)) {
							return json.RawMessage(`{"queued":true,"via":"dropbox"}`), "dropbox", nil
						}
					}
				}
			}
		}
		return raw, source, e
	}
	st, path, _ := accounts.Resolve(method, path, body)
	if method == "GET" && path == accounts.SpacePath()+"/devices" && accounts.IsDirect() {
		base := []p.Device{{Identity: p.Identity{ID: accounts.Membership.DeviceID}, Name: "Lever", Role: p.Controller, Online: true}}
		raw, err := json.Marshal(c.directory.Refresh(ctx, accounts, &c.lan, base))
		c.reconcileRealtimeRoutes()
		return raw, "", err
	}
	if st.IsDirect() {
		raw, err := c.requestDirect(ctx, st, method, path, body)
		return raw, "", err
	}
	if method == "GET" && path == "/api/me" {
		var quick context.CancelFunc
		ctx, quick = context.WithTimeout(ctx, 2*time.Second)
		defer quick()
	}
	target := path
	directory := method == "GET" && path == st.SpacePath()+"/devices"
	reqCtx := ctx
	var reqCancel context.CancelFunc
	if directory {
		target += "?lan=1"
		c.mu.Lock()
		hasCached := len(c.lastHubDevices) > 0
		customTimeout := c.hubDirectoryTimeout
		c.mu.Unlock()
		dirTimeout := 12 * time.Second
		if (hasCached && c.lan.LANAvailable()) || len(accounts.Peers) > 0 {
			dirTimeout = 8 * time.Second
		}
		if customTimeout > 0 {
			dirTimeout = customTimeout
		}
		reqCtx, reqCancel = context.WithTimeout(ctx, dirTimeout)
	}
	var out json.RawMessage
	if requestTimeout(method, path) > 30*time.Second {
		var req *http.Request
		req, err = st.Request(reqCtx, method, target, []byte(body))
		if err == nil {
			req.Header.Set("Accept-Language", c.currentLocale())
			err = p.Exchange(st.StreamingClient(), req, &out)
		}
	} else {
		err = st.DoRaw(reqCtx, method, target, []byte(body), acceptLanguageHeader(c.currentLocale()), &out)
	}
	if reqCancel != nil {
		reqCancel()
	}
	if err != nil {
		var response *p.HTTPError
		if errors.As(err, &response) {
			if response.Status == 401 && (response.Revoked || !strings.Contains(response.Message, "clock skew")) {
				var unpaired bool
				c.accountMu.Lock()
				current, readErr := c.paired()
				if readErr == nil && current.Membership.Token == st.Membership.Token {
					removed, ferr := c.forget(st)
					unpaired = ferr == nil && removed
				}
				c.accountMu.Unlock()
				if unpaired {
					c.emit("unpaired", "")
				}
			}
			return nil, "", err
		}
		if directory {
			c.lastHubDevicesFailed.Store(true)
			c.mu.Lock()
			cachedHub := append([]p.Device(nil), c.lastHubDevices...)
			c.mu.Unlock()
			for i := range cachedHub {
				cachedHub[i].Online = false
				if cachedHub[i].Node != nil {
					nodeCopy := *cachedHub[i].Node
					nodeCopy.Online = false
					cachedHub[i].Node = &nodeCopy
				}
			}
			if len(accounts.Peers) > 0 || len(cachedHub) > 0 {
				raw, err := json.Marshal(c.directory.Refresh(ctx, accounts, &c.lan, cachedHub))
				c.reconcileRealtimeRoutes()
				return raw, "cache", err
			}
		}
		if method == "GET" && path == "/api/me" {
			mb := st.Membership
			raw, _ := json.Marshal(map[string]any{
				"hub":      mb.Hub,
				"userId":   mb.UserID,
				"spaces":   []p.Space{{ID: mb.SpaceID, Kind: "personal", Name: "Hub"}},
				"deviceId": mb.DeviceID,
				"origin":   st.Origin,
			})
			return raw, "cache", nil
		}
		var network *url.Error
		if errors.As(err, &network) {
			return nil, "", errors.New(c.tr("暂时无法连接 Hub", "Unable to connect to Hub right now"))
		}
		return nil, "", err
	}
	if path == "/api/me" {
		var v map[string]any
		if json.Unmarshal(out, &v) == nil {
			v["origin"] = st.Origin
			out, _ = json.Marshal(v)
		}
	}
	if directory {
		c.lastHubDevicesFailed.Store(false)
		var entries []struct {
			p.Device
			LANProof string `json:"lanProof"`
		}
		if err := json.Unmarshal(out, &entries); err != nil {
			return nil, "", err
		}
		devices := make([]p.Device, 0, len(entries))
		for _, d := range entries {
			if d.LANProof != "" {
				c.lan.RememberHost(st, d.ID, d.LANProof)
			}
			if d.Node != nil {
				c.lan.RememberHostAddrs(st, d.ID, d.Node.LANAddrs)
			}
			devices = append(devices, d.Device)
		}
		c.mu.Lock()
		c.lastHubDevices = append([]p.Device(nil), devices...)
		c.mu.Unlock()
		out, _ = json.Marshal(c.directory.Refresh(ctx, accounts, &c.lan, devices))
		c.reconcileRealtimeRoutes()
	}
	return out, "", nil
}

func (c *core) watch(active bool, gen uint64) error {
	if c.isDemoMode() {
		return nil
	}
	var slots multinode.Accounts
	if active {
		var err error
		slots, err = c.accounts()
		if err != nil {
			return err
		}
	}
	c.mu.Lock()
	if gen > 0 && gen < c.watchGen {
		c.mu.Unlock()
		return nil
	}
	if gen > c.watchGen {
		c.watchGen = gen
	}
	if !active {
		c.terminal.Close()
		c.ports.CloseAll()
		if c.stopWatch != nil {
			c.stopWatch()
			c.stopWatch = nil
		}
		c.closeRealtimeLocked()
		c.mu.Unlock()
		c.stopChatWatchStream()
		return nil
	}
	if c.stopWatch != nil {
		c.mu.Unlock()
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	c.stopWatch = cancel
	c.watchCtx = ctx
	var rt *mobileRealtime
	var initialNodes []string
	if !slots.IsDirect() {
		rt = newMobileRealtime(c, slots.ClientState)
		c.hubRealtime = rt
		for _, d := range c.lastHubDevices {
			if !d.Revoked && d.Role != p.Controller {
				initialNodes = append(initialNodes, d.ID)
			}
		}
	}
	directPeers := slots.DirectPeers()
	var createdDirect []*directPeerRealtime
	if len(directPeers) > 0 {
		if c.directRTs == nil {
			c.directRTs = make(map[string]*directPeerRealtime, len(directPeers))
		}
		for _, peer := range directPeers {
			hostID := peer.Membership.Hub.ID
			if hostID == "" {
				continue
			}
			dr := newDirectPeerRealtime(c, peer, hostID)
			c.directRTs[hostID] = dr
			createdDirect = append(createdDirect, dr)
		}
	}
	c.mu.Unlock()

	if rt != nil {
		rt.Start(ctx, initialNodes)
	}
	for _, dr := range createdDirect {
		dr.Start(ctx)
	}
	c.reconcileRealtimeRoutes()
	return nil
}

func (c *core) stopChatWatchStream() {
	c.mu.Lock()
	rt := c.hubRealtime
	directs := make([]*directPeerRealtime, 0, len(c.directRTs))
	for _, dr := range c.directRTs {
		directs = append(directs, dr)
	}
	c.mu.Unlock()
	if rt != nil {
		rt.WatchChat("", "")
	}
	for _, dr := range directs {
		dr.WatchChat("")
	}
	c.chatWatchMu.Lock()
	c.chatWatchKey = ""
	c.chatWatchRoute = ""
	c.chatWatchMu.Unlock()
}

func (c *core) useDirectRealtime(nodeID string, dr *directPeerRealtime, hasHub bool) bool {
	if dr == nil {
		return false
	}
	if !hasHub {
		return true
	}
	if c.directory.Route(nodeID) == "hub" {
		return false
	}
	return dr.IsConnected()
}

// reconcileRealtimeRoutes assigns each node and the active chat to exactly one
// live transport (direct LAN when connected and not routed via Hub, otherwise
// Hub), avoiding duplicate node_event fan-out on Wi-Fi and freezing off-LAN.
func (c *core) reconcileRealtimeRoutes() {
	c.reconcileMu.Lock()
	defer c.reconcileMu.Unlock()

	var (
		toStart []*directPeerRealtime
		toClose []*directPeerRealtime
	)
	c.mu.Lock()
	rt := c.hubRealtime
	watchCtx := c.watchCtx
	hubDevices := append([]p.Device(nil), c.lastHubDevices...)
	if rt != nil && watchCtx != nil && watchCtx.Err() == nil {
		wantHubLAN := make(map[string]bool)
		for _, d := range hubDevices {
			if !d.Revoked && d.Role.Executes() && d.ID != "" && c.directory.Route(d.ID) == "lan" {
				wantHubLAN[d.ID] = true
			}
		}
		for id, dr := range c.directRTs {
			if dr != nil && dr.hubScoped && (!wantHubLAN[id] || dr.st.Membership.Token != rt.st.Membership.Token) {
				toClose = append(toClose, dr)
				delete(c.directRTs, id)
			}
		}
		for id := range wantHubLAN {
			if c.directRTs[id] == nil {
				if c.directRTs == nil {
					c.directRTs = make(map[string]*directPeerRealtime)
				}
				dr := newDirectPeerRealtime(c, rt.st, id)
				c.directRTs[id] = dr
				toStart = append(toStart, dr)
			}
		}
	} else {
		for id, dr := range c.directRTs {
			if dr != nil && dr.hubScoped {
				toClose = append(toClose, dr)
				delete(c.directRTs, id)
			}
		}
	}
	directs := make(map[string]*directPeerRealtime, len(c.directRTs))
	for id, dr := range c.directRTs {
		directs[id] = dr
	}
	c.mu.Unlock()

	for _, dr := range toClose {
		dr.Close()
	}
	for _, dr := range toStart {
		dr.Start(watchCtx)
	}

	if rt == nil && len(directs) == 0 {
		return
	}

	hubDeviceSet := make(map[string]bool, len(hubDevices))
	var hubNodeIDs []string
	for _, d := range hubDevices {
		if d.Revoked || d.Role == p.Controller || d.ID == "" {
			continue
		}
		hubDeviceSet[d.ID] = true
		if dr := directs[d.ID]; c.useDirectRealtime(d.ID, dr, true) {
			dr.SetOverviewActive(true)
			continue
		}
		if dr := directs[d.ID]; dr != nil {
			dr.SetOverviewActive(false)
		}
		hubNodeIDs = append(hubNodeIDs, d.ID)
	}
	for id, dr := range directs {
		if !hubDeviceSet[id] {
			dr.SetOverviewActive(true)
		}
		// If a direct peer upgraded from Blind Relay back to direct LAN,
		// cycle its Centrifuge WebSocket off Relay onto direct LAN.
		if dr != nil && dr.IsConnected() && dr.IsViaRelay() && c.directory.Route(id) == "lan" {
			dr.Reconnect()
		}
	}
	if rt != nil {
		rt.SyncNodes(hubNodeIDs)
	}

	c.chatWatchMu.Lock()
	activeKey := c.chatWatchKey
	prevRoute := c.chatWatchRoute
	c.chatWatchMu.Unlock()

	nodeID, chatID, hasChat := strings.Cut(activeKey, "\x00")
	if !hasChat || nodeID == "" || chatID == "" {
		return
	}

	targetDirect := directs[nodeID]
	hasHub := rt != nil && (hubDeviceSet[nodeID] || c.directory.Route(nodeID) == "hub")
	useDirect := c.useDirectRealtime(nodeID, targetDirect, hasHub)
	nextRoute := "hub"
	if useDirect {
		nextRoute = "lan"
	} else if rt == nil {
		nextRoute = ""
	}

	for id, dr := range directs {
		if id != nodeID || !useDirect {
			dr.WatchChat("")
		}
	}
	if useDirect {
		if rt != nil {
			rt.WatchChat("", "")
		}
		targetDirect.WatchChat(chatID)
	} else if rt != nil {
		rt.WatchChat(nodeID, chatID)
	}

	routeSwitched := false
	c.chatWatchMu.Lock()
	if c.chatWatchKey == activeKey {
		routeSwitched = prevRoute != "" && nextRoute != "" && prevRoute != nextRoute
		c.chatWatchRoute = nextRoute
	}
	c.chatWatchMu.Unlock()
	if routeSwitched {
		c.emit("chat_event", `{"nodeId":`+strconv.Quote(nodeID)+`,"chatId":`+strconv.Quote(chatID)+`,"event":{"type":"reset"}}`)
	}
}

func (c *core) restartChatWatchIfActive() {
	c.chatWatchMu.Lock()
	key := c.chatWatchKey
	c.chatWatchMu.Unlock()
	if key == "" {
		return
	}
	nodeID, chatID, ok := strings.Cut(key, "\x00")
	if !ok || nodeID == "" || chatID == "" {
		return
	}
	c.watchChat(nodeID, chatID, "latest", true)
}

func (c *core) watchChat(nodeID, chatID, _ string, forceRestart bool) {
	if c.isDemoMode() {
		return
	}
	nodeID = strings.TrimSpace(nodeID)
	chatID = strings.TrimSpace(chatID)
	if nodeID == "" || chatID == "" {
		c.stopChatWatchStream()
		return
	}
	key := nodeID + "\x00" + chatID
	c.chatWatchMu.Lock()
	if c.chatWatchKey != key {
		c.chatWatchKey = key
		c.chatWatchRoute = ""
	}
	c.chatWatchMu.Unlock()

	c.reconcileRealtimeRoutes()
	if forceRestart {
		c.mu.Lock()
		targetDirect := c.directRTs[nodeID]
		rt := c.hubRealtime
		c.mu.Unlock()
		if targetDirect != nil && c.useDirectRealtime(nodeID, targetDirect, rt != nil) {
			targetDirect.Reconnect()
		}
	}
}

func (c *core) directPeerPush(ctx context.Context, st p.ClientState, method, subPath string, body []byte, out any) error {
	resp, err := c.lan.OpenPeer(ctx, st, st.Membership.Hub.ID, method, "/peer/v1"+subPath, body, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		revoked := resp.Header.Get(p.HeaderRevoked) == "1"
		if revoked {
			c.handleDirectRevoked(st)
		}
		msg := strings.TrimSpace(string(b))
		if msg == "" {
			msg = http.StatusText(resp.StatusCode)
		}
		return &p.HTTPError{Status: resp.StatusCode, Message: msg, Revoked: revoked}
	}
	if out == nil {
		_, _ = io.Copy(io.Discard, resp.Body)
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

func (c *core) handlePushRequest(ctx context.Context, accounts multinode.Accounts, method, path, body string) (json.RawMessage, bool, error) {
	sub := ""
	if strings.HasPrefix(path, "/native/push") {
		sub = strings.TrimPrefix(path, "/native")
	} else if prefix := accounts.SpacePath() + "/push"; path == prefix || strings.HasPrefix(path, prefix+"/") {
		sub = strings.TrimPrefix(path, accounts.SpacePath())
	} else {
		return nil, false, nil
	}

	directPeers := accounts.DirectPeers()
	findDirect := func(hostID string) (p.ClientState, bool) {
		for _, peer := range directPeers {
			if peer.Membership.Hub.ID == hostID {
				return peer, true
			}
		}
		return p.ClientState{}, false
	}

	switch sub {
	case "/push/targets":
		if method != http.MethodGet {
			return nil, true, errors.New("method not allowed")
		}
		type targetsResp struct {
			Hub           bool     `json:"hub"`
			Cloud         bool     `json:"cloud,omitempty"`
			DirectHostIDs []string `json:"directHostIds"`
		}
		res := targetsResp{DirectHostIDs: []string{}}
		var (
			mu        sync.Mutex
			probed    int
			succeeded int
			firstErr  error
			wg        sync.WaitGroup
		)
		recordProbe := func(err error) {
			mu.Lock()
			if err == nil {
				succeeded++
			} else if firstErr == nil {
				firstErr = err
			}
			mu.Unlock()
		}
		if ccfg := c.loadMobileCloudConfig(); ccfg.Enabled && ccfg.AccessToken != "" && ccfg.Registered {
			probed++
			wg.Add(1)
			go func() {
				defer wg.Done()
				tctx, cancel := context.WithTimeout(ctx, 4*time.Second)
				defer cancel()
				cli, err := c.mobileCloudClient(ccfg)
				if err != nil {
					recordProbe(err)
					return
				}
				pc, err := cli.GetPushConfig(tctx)
				if err == nil && pc.Available {
					mu.Lock()
					res.Cloud = true
					mu.Unlock()
				}
				recordProbe(err)
			}()
		}
		if !accounts.IsDirect() {
			probed++
			wg.Add(1)
			go func() {
				defer wg.Done()
				tctx, cancel := context.WithTimeout(ctx, 4*time.Second)
				defer cancel()
				var s p.PushSettings
				err := accounts.ClientState.Do(tctx, http.MethodGet, accounts.SpacePath()+"/push", nil, &s)
				if err == nil && s.Available {
					mu.Lock()
					res.Hub = true
					mu.Unlock()
				}
				recordProbe(err)
			}()
		}
		for _, peer := range directPeers {
			st := peer
			probed++
			wg.Add(1)
			go func() {
				defer wg.Done()
				tctx, cancel := context.WithTimeout(ctx, 3*time.Second)
				defer cancel()
				var s p.PushSettings
				err := c.directPeerPush(tctx, st, http.MethodGet, "/push", nil, &s)
				if err == nil && s.Available {
					mu.Lock()
					res.DirectHostIDs = append(res.DirectHostIDs, st.Membership.Hub.ID)
					mu.Unlock()
				}
				recordProbe(err)
			}()
		}
		wg.Wait()
		if probed > 0 && succeeded == 0 && firstErr != nil {
			return nil, true, firstErr
		}
		raw, err := json.Marshal(res)
		return raw, true, err

	case "/push":
		switch method {
		case http.MethodGet:
			defaultAlerts := true
			merged := p.PushSettings{
				Available:                false,
				Enabled:                  false,
				SilenceWhenDesktopActive: true,
				NotifyRequests:           true,
				NotifyAlerts:             &defaultAlerts,
				NotifyResults:            true,
				NotifyFailures:           true,
				LiveActivityMode:         "always",
				LiveActivitySilence:      false,
			}
			// Probe Hub, direct peers, and Lever Cloud push config concurrently,
			// then merge in deterministic priority order (Hub -> peers -> Cloud).
			type pushResult struct {
				ok bool
				s  p.PushSettings
			}
			var hubRes pushResult
			peerRes := make([]pushResult, len(directPeers))
			cloudAvailable := false
			cloudFirebase := merged.Firebase
			ccfg := c.loadMobileCloudConfig()
			wantCloud := ccfg.Enabled && ccfg.AccessToken != "" && ccfg.Registered

			var (
				probeMu   sync.Mutex
				probed    int
				succeeded int
				firstErr  error
				wg        sync.WaitGroup
			)
			recordProbe := func(err error) {
				probeMu.Lock()
				if err == nil {
					succeeded++
				} else if firstErr == nil {
					firstErr = err
				}
				probeMu.Unlock()
			}
			if !accounts.IsDirect() {
				probed++
				wg.Add(1)
				go func() {
					defer wg.Done()
					tctx, cancel := context.WithTimeout(ctx, 4*time.Second)
					defer cancel()
					var s p.PushSettings
					err := accounts.ClientState.Do(tctx, http.MethodGet, accounts.SpacePath()+"/push", nil, &s)
					if err == nil {
						hubRes = pushResult{ok: true, s: s}
					}
					recordProbe(err)
				}()
			}
			for i, peer := range directPeers {
				probed++
				wg.Add(1)
				go func(idx int, peer p.ClientState) {
					defer wg.Done()
					tctx, cancel := context.WithTimeout(ctx, 3*time.Second)
					defer cancel()
					var s p.PushSettings
					err := c.directPeerPush(tctx, peer, http.MethodGet, "/push", nil, &s)
					if err == nil {
						peerRes[idx] = pushResult{ok: true, s: s}
					}
					recordProbe(err)
				}(i, peer)
			}
			if wantCloud {
				probed++
				wg.Add(1)
				go func() {
					defer wg.Done()
					tctx, cancel := context.WithTimeout(ctx, 4*time.Second)
					defer cancel()
					cli, err := c.mobileCloudClient(ccfg)
					if err != nil {
						recordProbe(err)
						return
					}
					pc, err := cli.GetPushConfig(tctx)
					if err == nil && pc.Available {
						plat := c.clientPlatform()
						if (plat == "android" && pc.Android) || (plat != "android" && pc.IOS) {
							cloudAvailable = true
							cloudFirebase = pc.Firebase
						}
					}
					recordProbe(err)
				}()
			}
			wg.Wait()
			if probed > 0 && succeeded == 0 && firstErr != nil {
				return nil, true, firstErr
			}

			haveBase := false
			if hubRes.ok {
				merged = hubRes.s
				haveBase = true
			}
			for _, pr := range peerRes {
				if !pr.ok {
					continue
				}
				if !haveBase || (!merged.Available && pr.s.Available) {
					merged = pr.s
					haveBase = true
				} else {
					merged.Available = merged.Available || pr.s.Available
					merged.Enabled = merged.Enabled || pr.s.Enabled
				}
			}
			if cloudAvailable {
				merged.Available = true
				if merged.Firebase == nil && cloudFirebase != nil {
					merged.Firebase = cloudFirebase
				}
				pref := c.pushPreference()
				if pref.LiveActivityMode != "" && !hubRes.ok {
					merged.LiveActivityMode = pref.LiveActivityMode
					merged.LiveActivitySilence = pref.LiveActivitySilence
				}
			}
			raw, err := json.Marshal(merged)
			return raw, true, err

		case http.MethodPut:
			var in struct {
				Token       string `json:"token"`
				Environment string `json:"environment,omitempty"`
			}
			if err := json.Unmarshal([]byte(body), &in); err != nil {
				return nil, true, err
			}
			if err := c.registerPushToken(in.Token, in.Environment); err != nil {
				return nil, true, err
			}
			return json.RawMessage("true"), true, nil
		case http.MethodPatch:
			var patchIn struct {
				LiveActivityMode    *string `json:"liveActivityMode,omitempty"`
				LiveActivitySilence *bool   `json:"liveActivitySilence,omitempty"`
			}
			_ = json.Unmarshal([]byte(body), &patchIn)
			var savedStartToken, savedEnv, effectiveMode string
			var effectiveSilence bool
			if patchIn.LiveActivityMode != nil || patchIn.LiveActivitySilence != nil {
				c.pushMu.Lock()
				pref := c.pushPreference()
				if patchIn.LiveActivityMode != nil && strings.TrimSpace(*patchIn.LiveActivityMode) != "" {
					pref.LiveActivityMode = strings.TrimSpace(*patchIn.LiveActivityMode)
				}
				if patchIn.LiveActivitySilence != nil {
					pref.LiveActivitySilence = *patchIn.LiveActivitySilence
				}
				savedStartToken = pref.LiveActivityStartToken
				savedEnv = pref.LiveActivityEnv
				effectiveMode = pref.LiveActivityMode
				if effectiveMode == "" {
					effectiveMode = "always"
				}
				effectiveSilence = pref.LiveActivitySilence
				if b, err := json.Marshal(pref); err == nil {
					_ = c.secretSet(pushKey, b)
				}
				c.pushMu.Unlock()
			}
			var merged p.PushSettings
			var have bool
			var firstErr error
			if !accounts.IsDirect() {
				var s p.PushSettings
				err := accounts.ClientState.DoRawIdempotent(ctx, http.MethodPatch, accounts.SpacePath()+"/push", []byte(body), acceptLanguageHeader(c.currentLocale()), &s)
				if err == nil {
					merged = s
					have = true
				} else {
					firstErr = err
				}
			}
			for _, peer := range directPeers {
				tctx, cancel := context.WithTimeout(ctx, 5*time.Second)
				var s p.PushSettings
				err := c.directPeerPush(tctx, peer, http.MethodPatch, "/push", []byte(body), &s)
				cancel()
				if err == nil {
					if !have {
						merged = s
						have = true
					} else {
						merged.Available = merged.Available || s.Available
						merged.Enabled = merged.Enabled || s.Enabled
					}
				} else if firstErr == nil {
					firstErr = err
				}
			}
			if patchIn.LiveActivityMode != nil || patchIn.LiveActivitySilence != nil {
				if ccfg := c.loadMobileCloudConfig(); ccfg.Enabled && ccfg.AccessToken != "" && ccfg.Registered && ccfg.Endorsed {
					if cli, cerr := c.mobileCloudClient(ccfg); cerr == nil {
						tctx, tcancel := context.WithTimeout(ctx, 5*time.Second)
						var cloudErr error
						if effectiveMode == "off" {
							cloudErr = cli.DeleteLiveActivityStart(tctx)
						} else if savedStartToken != "" {
							cloudErr = cli.UpsertLiveActivityStart(tctx, savedStartToken, savedEnv, effectiveMode, c.currentLocale(), effectiveSilence)
						}
						tcancel()
						if cloudErr == nil {
							if !have {
								defaultAlerts := true
								merged = p.PushSettings{
									Available:                true,
									Enabled:                  c.pushPreference().Token != "",
									SilenceWhenDesktopActive: true,
									NotifyRequests:           true,
									NotifyAlerts:             &defaultAlerts,
									NotifyResults:            true,
									NotifyFailures:           true,
									LiveActivityMode:         effectiveMode,
									LiveActivitySilence:      effectiveSilence,
								}
								have = true
							} else {
								merged.LiveActivityMode = effectiveMode
								merged.LiveActivitySilence = effectiveSilence
							}
						}
					}
				}
			}
			if !have {
				if firstErr != nil {
					return nil, true, firstErr
				}
				return nil, true, errors.New(c.tr("无法更新推送偏好", "Unable to update push preferences"))
			}
			raw, err := json.Marshal(merged)
			return raw, true, err
		default:
			return nil, false, nil
		}

	case "/push/test":
		if method != http.MethodPost {
			return nil, true, errors.New("method not allowed")
		}
		var firstErr error
		if !accounts.IsDirect() {
			var out json.RawMessage
			req, err := accounts.ClientState.Request(ctx, http.MethodPost, accounts.SpacePath()+"/push/test", nil)
			if err == nil {
				req.Header.Set("Accept-Language", c.currentLocale())
				err = p.Exchange(accounts.ClientState.HTTPClient(), req, &out)
			}
			if err == nil {
				return out, true, nil
			}
			firstErr = err
		}
		for _, peer := range directPeers {
			tctx, cancel := context.WithTimeout(ctx, 12*time.Second)
			var out json.RawMessage
			err := c.directPeerPush(tctx, peer, http.MethodPost, "/push/test", nil, &out)
			cancel()
			if err == nil {
				return out, true, nil
			}
			if firstErr == nil {
				firstErr = err
			}
		}
		if firstErr == nil {
			firstErr = errors.New(c.tr("当前没有已启用推送的 Lever Cloud 或直连主机", "No Lever Cloud or direct host push channel is enabled"))
		}
		return nil, true, firstErr

	case "/push/live-activity":
		if method != http.MethodPut && method != http.MethodDelete {
			return nil, true, errors.New("method not allowed")
		}
		var reg p.LiveActivityRegistration
		_ = json.Unmarshal([]byte(body), &reg)
		// Sync Live Activity update token with Lever Cloud when signed in & endorsed.
		cloudSynced := false
		if ccfg := c.loadMobileCloudConfig(); ccfg.Enabled && ccfg.AccessToken != "" && ccfg.Registered && ccfg.Endorsed {
			if cli, cerr := c.mobileCloudClient(ccfg); cerr == nil {
				tctx, tcancel := context.WithTimeout(ctx, 5*time.Second)
				if method == http.MethodDelete {
					if cli.DeleteLiveActivityToken(tctx, reg.ActivityID) == nil {
						cloudSynced = true
					}
				} else if reg.ActivityID != "" && reg.Token != "" {
					if cli.UpsertLiveActivityToken(tctx, reg.ActivityID, reg.Token, reg.Environment, c.currentLocale()) == nil {
						cloudSynced = true
					}
				}
				tcancel()
			}
		}
		if strings.HasPrefix(reg.Scope, "cloud:") || reg.Scope == "cloud" {
			if cloudSynced || method == http.MethodDelete {
				return json.RawMessage("true"), true, nil
			}
			return nil, true, errors.New("failed to sync Lever Cloud Live Activity token")
		}
		if hostID, isDirectScope := strings.CutPrefix(reg.Scope, "direct:"); isDirectScope && hostID != "" {
			peer, ok := findDirect(hostID)
			if !ok {
				if cloudSynced || method == http.MethodDelete {
					return json.RawMessage("true"), true, nil
				}
				return nil, true, errors.New(c.tr("未找到对应的直连主机", "Direct host not found"))
			}
			var out json.RawMessage
			err := c.directPeerPush(ctx, peer, method, "/push/live-activity", []byte(body), &out)
			if err != nil {
				if cloudSynced {
					return json.RawMessage("true"), true, nil
				}
				return nil, true, err
			}
			return out, true, nil
		}
		if !accounts.IsDirect() {
			var out json.RawMessage
			if err := accounts.ClientState.DoRaw(ctx, method, accounts.SpacePath()+"/push/live-activity", []byte(body), acceptLanguageHeader(c.currentLocale()), &out); err != nil {
				return nil, true, err
			}
			return out, true, nil
		}
		// Pure direct mode without explicit scope: route to primary direct peer (or all on DELETE).
		if method == http.MethodDelete {
			for _, peer := range directPeers {
				tctx, cancel := context.WithTimeout(ctx, 4*time.Second)
				_ = c.directPeerPush(tctx, peer, http.MethodDelete, "/push/live-activity", []byte(body), nil)
				cancel()
			}
			return json.RawMessage("true"), true, nil
		}
		var firstErr error
		for _, peer := range directPeers {
			var out json.RawMessage
			err := c.directPeerPush(ctx, peer, method, "/push/live-activity", []byte(body), &out)
			if err == nil {
				return out, true, nil
			}
			if firstErr == nil {
				firstErr = err
			}
		}
		if firstErr == nil {
			if cloudSynced {
				return json.RawMessage("true"), true, nil
			}
			firstErr = errors.New(c.tr("当前没有已启用推送的主机", "No host currently has push notifications enabled"))
		} else if cloudSynced {
			return json.RawMessage("true"), true, nil
		}
		return nil, true, firstErr

	case "/push/live-activity-start":
		if method != http.MethodPut && method != http.MethodDelete {
			return nil, true, errors.New("method not allowed")
		}
		var (
			resMu     sync.Mutex
			succeeded bool
			firstErr  error
			wg        sync.WaitGroup
			sem       = make(chan struct{}, 6)
		)
		recordResult := func(err error, ignore503 bool) {
			resMu.Lock()
			defer resMu.Unlock()
			if err == nil {
				succeeded = true
				return
			}
			if firstErr == nil {
				if ignore503 {
					var he *p.HTTPError
					if errors.As(err, &he) && he.Status == http.StatusServiceUnavailable {
						return
					}
				}
				firstErr = err
			}
		}
		var startIn struct {
			Token          string `json:"token"`
			Environment    string `json:"environment,omitempty"`
			Mode           string `json:"mode,omitempty"`
			SilenceDesktop *bool  `json:"silenceDesktop,omitempty"`
		}
		_ = json.Unmarshal([]byte(body), &startIn)
		c.pushMu.Lock()
		laPref := c.pushPreference()
		if method == http.MethodDelete {
			laPref.LiveActivityStartToken = ""
			laPref.LiveActivityEnv = ""
		} else if tok := strings.TrimSpace(startIn.Token); tok != "" {
			laPref.LiveActivityStartToken = tok
			laPref.LiveActivityEnv = strings.TrimSpace(startIn.Environment)
			if m := strings.TrimSpace(startIn.Mode); m != "" {
				laPref.LiveActivityMode = m
			}
			if startIn.SilenceDesktop != nil {
				laPref.LiveActivitySilence = *startIn.SilenceDesktop
			}
		}
		if b, err := json.Marshal(laPref); err == nil {
			_ = c.secretSet(pushKey, b)
		}
		cloudLAMode := laPref.LiveActivityMode
		if cloudLAMode == "" {
			cloudLAMode = "always"
		}
		cloudLASilence := laPref.LiveActivitySilence
		c.pushMu.Unlock()

		if ccfg := c.loadMobileCloudConfig(); ccfg.Enabled && ccfg.AccessToken != "" && ccfg.Registered && ccfg.Endorsed {
			if cli, cerr := c.mobileCloudClient(ccfg); cerr == nil {
				wg.Add(1)
				go func() {
					defer wg.Done()
					tctx, tcancel := context.WithTimeout(ctx, 5*time.Second)
					defer tcancel()
					if method == http.MethodDelete || cloudLAMode == "off" {
						if cli.DeleteLiveActivityStart(tctx) == nil {
							recordResult(nil, false)
						}
						return
					}
					if tok := strings.TrimSpace(startIn.Token); tok != "" {
						recordResult(cli.UpsertLiveActivityStart(tctx, tok, strings.TrimSpace(startIn.Environment), cloudLAMode, c.currentLocale(), cloudLASilence), false)
					}
				}()
			}
		}
		if !accounts.IsDirect() {
			wg.Add(1)
			go func() {
				defer wg.Done()
				err := accounts.ClientState.DoRaw(ctx, method, accounts.SpacePath()+"/push/live-activity-start", []byte(body), acceptLanguageHeader(c.currentLocale()), nil)
				recordResult(err, false)
			}()
		}
		for _, peer := range directPeers {
			wg.Add(1)
			go func(peer p.ClientState) {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				tctx, cancel := context.WithTimeout(ctx, 5*time.Second)
				err := c.directPeerPush(tctx, peer, method, "/push/live-activity-start", []byte(body), nil)
				cancel()
				recordResult(err, true)
			}(peer)
		}
		wg.Wait()
		if succeeded || method == http.MethodDelete {
			return json.RawMessage("true"), true, nil
		}
		if firstErr == nil {
			firstErr = errors.New(c.tr("当前没有配置 APNs / Push Relay 的主机", "No host is configured with APNs / Push Relay"))
		}
		return nil, true, firstErr
	}
	return nil, false, nil
}

func (c *core) pushPreference() pushPreference {
	var pref pushPreference
	raw, err := c.secretGet(pushKey)
	if err == nil {
		_ = json.Unmarshal(raw, &pref)
	}
	return pref
}

func (c *core) registerPushToken(token, environment string) error {
	if c.isDemoMode() {
		return errors.New(c.tr("演示模式暂不支持系统远程推送，登录 Lever Cloud 或配对真实电脑后可用", "Remote push notifications are unavailable in Demo Mode. Sign in to Lever Cloud or pair a real computer to enable them"))
	}
	token = strings.TrimSpace(token)
	if token == "" {
		return errors.New("missing push token")
	}
	// Hold pushMu only around local push preference persistence, never across network I/O.
	c.pushMu.Lock()
	accounts, accErr := c.accounts()
	ccfg := c.loadMobileCloudConfig()
	cloudSignedIn := ccfg.Enabled && ccfg.AccessToken != "" && ccfg.Registered
	var devID string
	if accErr == nil {
		devID = accounts.Membership.DeviceID
	} else if errors.Is(accErr, errSecretNotFound) && cloudSignedIn {
		if id, idErr := c.loadOrCreateMobileIdentity(); idErr == nil {
			devID = id.ID
		} else {
			c.pushMu.Unlock()
			return idErr
		}
	} else {
		c.pushMu.Unlock()
		return accErr
	}
	pref := c.pushPreference()
	prefChanged := false
	if pref.DeviceID != devID || len(pref.Key) != 32 {
		pref.DeviceID = devID
		pref.Token = ""
		pref.Key = make([]byte, 32)
		_, _ = rand.Read(pref.Key)
		prefChanged = true
	}
	sealKey := append([]byte(nil), pref.Key...)
	if prefChanged {
		b, _ := json.Marshal(pref)
		if err := c.secretSet(pushKey, b); err != nil {
			c.pushMu.Unlock()
			return err
		}
	}
	c.pushMu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	payload := p.PushRegistration{
		Token:       token,
		Key:         sealKey,
		Platform:    c.clientPlatform(),
		Environment: strings.TrimSpace(environment),
		Locale:      c.currentLocale(),
	}
	rawBody, _ := json.Marshal(payload)

	var (
		resMu     sync.Mutex
		succeeded bool
		firstErr  error
		wg        sync.WaitGroup
		sem       = make(chan struct{}, 6)
	)
	recordResult := func(err error, ignore503 bool) {
		resMu.Lock()
		defer resMu.Unlock()
		if err == nil {
			succeeded = true
			return
		}
		if firstErr == nil {
			if ignore503 {
				var he *p.HTTPError
				if errors.As(err, &he) && he.Status == http.StatusServiceUnavailable {
					return
				}
			}
			firstErr = err
		}
	}
	if accErr == nil && !accounts.IsDirect() {
		wg.Add(1)
		go func() {
			defer wg.Done()
			recordResult(accounts.ClientState.DoRaw(ctx, http.MethodPut, accounts.SpacePath()+"/push", rawBody, acceptLanguageHeader(c.currentLocale()), nil), false)
		}()
	}
	if accErr == nil {
		for _, peer := range accounts.DirectPeers() {
			wg.Add(1)
			go func(peer p.ClientState) {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				tctx, tcancel := context.WithTimeout(ctx, 5*time.Second)
				err := c.directPeerPush(tctx, peer, http.MethodPut, "/push", rawBody, nil)
				tcancel()
				recordResult(err, true)
			}(peer)
		}
	}
	if cloudSignedIn {
		if cli, cerr := c.mobileCloudClient(ccfg); cerr == nil {
			plat := c.clientPlatform()
			if plat != "android" {
				plat = "ios"
			}
			env := strings.TrimSpace(environment)
			wg.Add(1)
			go func() {
				defer wg.Done()
				tctx, tcancel := context.WithTimeout(ctx, 6*time.Second)
				err := cli.UpsertPushEndpoint(tctx, plat, token, env)
				tcancel()
				recordResult(err, false)
			}()
		}
	}
	wg.Wait()
	if succeeded {
		c.pushMu.Lock()
		latest := c.pushPreference()
		latest.DeviceID = devID
		latest.Key = sealKey
		latest.Token = token
		b, _ := json.Marshal(latest)
		saveErr := c.secretSet(pushKey, b)
		c.pushMu.Unlock()
		if saveErr != nil {
			return saveErr
		}
		return nil
	}
	if firstErr != nil {
		return firstErr
	}
	return errors.New(c.tr("当前没有配置系统推送服务的 Lever Cloud 或主机", "No Lever Cloud or host is configured for push notifications"))
}

func (c *core) disablePush() error {
	if c.isDemoMode() {
		return nil
	}
	c.pushMu.Lock()
	accounts, err := c.accounts()
	c.pushMu.Unlock()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if !accounts.IsDirect() {
		if err := accounts.ClientState.Do(ctx, http.MethodDelete, accounts.SpacePath()+"/push", nil, nil); err != nil {
			return err
		}
	}
	var wg sync.WaitGroup
	sem := make(chan struct{}, 6)
	for _, peer := range accounts.DirectPeers() {
		wg.Add(1)
		go func(peer p.ClientState) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			tctx, tcancel := context.WithTimeout(ctx, 4*time.Second)
			_ = c.directPeerPush(tctx, peer, http.MethodDelete, "/push", nil, nil)
			tcancel()
		}(peer)
	}
	if ccfg := c.loadMobileCloudConfig(); ccfg.Enabled && ccfg.AccessToken != "" && ccfg.Registered {
		if cli, cerr := c.mobileCloudClient(ccfg); cerr == nil {
			wg.Add(1)
			go func() {
				defer wg.Done()
				tctx, tcancel := context.WithTimeout(ctx, 4*time.Second)
				_ = cli.DeletePushEndpoint(tctx)
				_ = cli.DeleteLiveActivityStart(tctx)
				tcancel()
			}()
		}
	}
	wg.Wait()
	c.pushMu.Lock()
	defer c.pushMu.Unlock()
	return c.secretDelete(pushKey)
}

func (c *core) openPush(payload string) (*p.PushNotice, error) {
	accounts, err := c.accounts()
	if err != nil {
		return nil, err
	}
	pref := c.pushPreference()
	n, err := p.OpenPush(payload, pref.Key)
	if err != nil || pref.DeviceID != accounts.Membership.DeviceID {
		return nil, errors.New(c.tr("无法解析推送通知", "Unable to decrypt push notification"))
	}
	matched := n.HubID == accounts.Membership.Hub.ID && n.SpaceID == accounts.Membership.SpaceID
	if !matched {
		for _, peer := range accounts.DirectPeers() {
			if n.HubID == peer.Membership.Hub.ID && n.SpaceID == peer.Membership.SpaceID {
				matched = true
				break
			}
		}
	}
	if !matched {
		return nil, errors.New(c.tr("无法解析推送通知", "Unable to decrypt push notification"))
	}
	return &n, nil
}

func okJSON(data any) *C.char {
	b, err := json.Marshal(map[string]any{"ok": true, "data": data})
	if err != nil {
		return errJSON(err)
	}
	return C.CString(string(b))
}

func okRawJSON(raw json.RawMessage, source string) *C.char {
	if len(raw) == 0 {
		raw = json.RawMessage("null")
	}
	env := map[string]any{"ok": true, "data": raw}
	if source != "" {
		env["source"] = source
	}
	b, err := json.Marshal(env)
	if err != nil {
		return errJSON(err)
	}
	return C.CString(string(b))
}

func errJSON(err error) *C.char {
	msg := "unknown error"
	if err != nil {
		msg = err.Error()
	}
	payload := map[string]any{"ok": false, "error": msg}
	var httpErr *p.HTTPError
	if errors.As(err, &httpErr) {
		payload["status"] = httpErr.Status
	}
	b, _ := json.Marshal(payload)
	return C.CString(string(b))
}

//export LeverCore_Init
func LeverCore_Init(
	getFn C.lever_secret_get_fn,
	setFn C.lever_secret_set_fn,
	delFn C.lever_secret_del_fn,
	eventFn C.lever_event_fn,
	freeFn C.lever_free_fn,
) {
	instance.cbMu.Lock()
	instance.getFn = getFn
	instance.setFn = setFn
	instance.delFn = delFn
	instance.eventFn = eventFn
	instance.freeFn = freeFn
	instance.cbMu.Unlock()
	instance.secretCacheMu.Lock()
	clear(instance.secretCache)
	instance.secretCacheMu.Unlock()
}

//export LeverCore_SetPlatform
func LeverCore_SetPlatform(platform *C.char, defaultName *C.char) {
	instance.cbMu.Lock()
	if platform != nil {
		instance.platformName = strings.TrimSpace(C.GoString(platform))
	}
	if defaultName != nil {
		instance.defaultName = strings.TrimSpace(C.GoString(defaultName))
	}
	instance.cbMu.Unlock()
}

//export LeverCore_SetDiscoveryHook
func LeverCore_SetDiscoveryHook(fn C.lever_discover_hook_fn) {
	instance.cbMu.Lock()
	instance.discoverFn = fn
	instance.cbMu.Unlock()
	if fn != nil {
		instance.lan.OnDiscover = instance.callDiscoveryHook
	} else {
		instance.lan.OnDiscover = nil
	}
}

//export LeverCore_FetchBinary
func LeverCore_FetchBinary(reqID C.uint64_t, path *C.char) *C.lever_binary_result {
	res := (*C.lever_binary_result)(C.calloc(1, C.size_t(C.sizeof_lever_binary_result)))
	if res == nil {
		return nil
	}
	b, mime, err := instance.media(uint64(reqID), C.GoString(path))
	if err != nil {
		res.error = C.CString(err.Error())
		var he *p.HTTPError
		if errors.As(err, &he) {
			res.status = C.int32_t(he.Status)
		}
		return res
	}
	res.status = 200
	res.content_type = C.CString(mime)
	res.length = C.int64_t(len(b))
	res.data = C.CBytes(b)
	return res
}

//export LeverCore_FreeBinary
func LeverCore_FreeBinary(res *C.lever_binary_result) {
	if res == nil {
		return
	}
	C.free(res.data)
	C.free(unsafe.Pointer(res.error))
	C.free(unsafe.Pointer(res.content_type))
	C.free(unsafe.Pointer(res))
}

func isNoteAssetHash(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

func (c *core) media(reqID uint64, path string) ([]byte, string, error) {
	if c.isDemoMode() {
		return c.demoMedia(path)
	}
	accounts, err := c.accounts()
	if err != nil {
		return nil, "", err
	}
	u, err := url.ParseRequestURI(path)
	if err != nil || u.IsAbs() || u.Host != "" || u.Fragment != "" {
		return nil, "", errors.New(c.tr("无效的媒体路径", "Invalid media path"))
	}
	rawPath := u.Path
	if suffix, ok := strings.CutPrefix(rawPath, "/api/nodes/"); ok && !strings.ContainsAny(suffix, "%\\") && !strings.Contains(suffix, "..") {
		parts := strings.Split(suffix, "/")
		if len(parts) == 2 && parts[0] != "" && parts[1] == "host-file" {
			q := u.Query()
			filePath := q.Get("path")
			if filePath == "" || q.Get("raw") != "true" {
				return nil, "", errors.New(c.tr("无效的宿主机文件路径", "Invalid host file path"))
			}
			cleanQuery := url.Values{"path": {filePath}, "raw": {"true"}}.Encode()
			ctx, finish := c.beginRequestContext(reqID, 45*time.Second)
			defer finish()
			return c.directory.Binary(ctx, parts[0], "/host-file?"+cleanQuery)
		}
		if len(parts) == 4 && parts[0] != "" && parts[1] == "agents" && parts[2] != "" && parts[3] == "file" {
			q := u.Query()
			root, filePath := q.Get("root"), q.Get("path")
			if root == "" || filePath == "" || q.Get("raw") != "true" {
				return nil, "", errors.New(c.tr("无效的工作区文件路径", "Invalid workspace file path"))
			}
			cleanQuery := url.Values{"root": {root}, "path": {filePath}, "raw": {"true"}}.Encode()
			ctx, finish := c.beginRequestContext(reqID, 45*time.Second)
			defer finish()
			return c.directory.Binary(ctx, parts[0], "/agents/"+parts[2]+"/file?"+cleanQuery)
		}
		if len(parts) == 4 && parts[0] != "" && parts[1] == "runs" && parts[2] != "" && parts[3] == "preview" {
			q := u.Query()
			kind, filePath := q.Get("kind"), q.Get("path")
			if (kind != "image" && kind != "html" && kind != "visualization" && kind != "asset") || filePath == "" {
				return nil, "", errors.New(c.tr("无效的预览路径", "Invalid preview path"))
			}
			cleanQuery := url.Values{"kind": {kind}, "path": {filePath}}.Encode()
			ctx, finish := c.beginRequestContext(reqID, 45*time.Second)
			defer finish()
			return c.directory.Binary(ctx, parts[0], "/runs/"+parts[2]+"/preview?"+cleanQuery)
		}
		if len(parts) == 4 && parts[0] != "" && parts[1] == "tasks" && parts[2] == "note-assets" && isNoteAssetHash(parts[3]) {
			ctx, finish := c.beginRequestContext(reqID, 45*time.Second)
			defer finish()
			return c.directory.Binary(ctx, parts[0], "/tasks/note-assets/"+parts[3])
		}
		if len(parts) == 3 && parts[0] != "" && parts[1] == "avatars" && parts[2] != "" {
			pctx, finish := c.beginRequestContext(reqID, 10*time.Second)
			data, mime, bErr := c.directory.Binary(pctx, parts[0], "/avatars/"+parts[2])
			finish()
			if bErr == nil && len(data) > 0 {
				return data, mime, nil
			}
			if bErr != nil {
				return nil, "", bErr
			}
			return nil, "", errors.New(c.tr("头像暂不可用", "Avatar unavailable"))
		}
	}
	suffix, ok := strings.CutPrefix(path, accounts.SpacePath()+"/")
	parts := strings.Split(suffix, "/")
	if !ok || strings.ContainsAny(suffix, "%?#\\\\") || strings.Contains(suffix, "..") {
		return nil, "", errors.New(c.tr("无效的媒体路径", "Invalid media path"))
	}
	if len(parts) == 4 && parts[0] == "nodes" && parts[2] == "attachments" && parts[3] != "" {
		ctx, finish := c.beginRequestContext(reqID, 45*time.Second)
		defer finish()
		return c.directory.Attachment(ctx, parts[1], parts[3])
	}
	if len(parts) == 3 && parts[0] == "avatars" && parts[1] != "" && parts[2] != "" {
		pctx, finish := c.beginRequestContext(reqID, 10*time.Second)
		data, mime, bErr := c.directory.Binary(pctx, parts[1], "/avatars/"+parts[2])
		finish()
		if bErr == nil && len(data) > 0 {
			return data, mime, nil
		}
		if bErr != nil {
			return nil, "", bErr
		}
		return nil, "", errors.New(c.tr("头像暂不可用", "Avatar unavailable"))
	}
	return nil, "", errors.New(c.tr("无效的媒体路径", "Invalid media path"))
}

//export LeverCore_Free
func LeverCore_Free(ptr *C.char) {
	if ptr != nil {
		C.free(unsafe.Pointer(ptr))
	}
}

//export LeverCore_Status
func LeverCore_Status() *C.char {
	st, err := instance.accounts()
	if err != nil {
		if instance.isDemoMode() {
			return okJSON(instance.ensureDemo().demoStatusPayload())
		}
		return okJSON(map[string]any{"paired": false})
	}
	pref := instance.pushPreference()
	return okJSON(map[string]any{
		"paired":        true,
		"directPeerIds": st.DirectIDs(),
		"direct":        st.IsDirect(),
		"hostName":      st.HostName,
		"hostPlatform":  st.HostPlatform,
		"origin":        st.Origin,
		"hubId":         st.Membership.Hub.ID,
		"spaceId":       st.Membership.SpaceID,
		"deviceId":      st.Membership.DeviceID,
		"userId":        st.Membership.UserID,
		"pushEnabled":   pref.DeviceID == st.Membership.DeviceID && pref.Token != "",
	})
}

//export LeverCore_ValidPairLink
func LeverCore_ValidPairLink(link *C.char) C.int {
	if isValidPairLink(C.GoString(link)) {
		return 1
	}
	return 0
}

//export LeverCore_Pair
func LeverCore_Pair(link *C.char, deviceName *C.char) *C.char {
	if err := instance.pair(C.GoString(link), C.GoString(deviceName)); err != nil {
		return errJSON(err)
	}
	return okJSON(true)
}

//export LeverCore_Unpair
func LeverCore_Unpair() *C.char {
	if err := instance.unpair(""); err != nil {
		return errJSON(err)
	}
	return okJSON(true)
}

//export LeverCore_Request
func LeverCore_Request(reqID C.uint64_t, method *C.char, path *C.char, body *C.char) *C.char {
	raw, source, err := instance.request(uint64(reqID), C.GoString(method), C.GoString(path), C.GoString(body))
	if err != nil {
		return errJSON(err)
	}
	return okRawJSON(raw, source)
}

//export LeverCore_CancelRequest
func LeverCore_CancelRequest(reqID C.uint64_t) {
	instance.cancelRequest(uint64(reqID))
}

//export LeverCore_Watch
func LeverCore_Watch(active C.int, gen C.uint64_t) *C.char {
	if err := instance.watch(active != 0, uint64(gen)); err != nil {
		return errJSON(err)
	}
	return okJSON(true)
}

//export LeverCore_WatchChat
func LeverCore_WatchChat(nodeID *C.char, chatID *C.char, after *C.char) {
	instance.watchChat(C.GoString(nodeID), C.GoString(chatID), C.GoString(after), false)
}

//export LeverCore_SetLANAvailable
func LeverCore_SetLANAvailable(available C.int) {
	instance.lan.SetLANAvailable(available != 0)
}

//export LeverCore_NetworkChanged
func LeverCore_NetworkChanged() {
	instance.networkChanged()
}

//export LeverCore_PrepareReconnect
func LeverCore_PrepareReconnect(forceRestart C.int) {
	instance.prepareReconnect(forceRestart != 0)
}

//export LeverCore_RegisterPushToken
func LeverCore_RegisterPushToken(token *C.char) *C.char {
	if err := instance.registerPushToken(C.GoString(token), ""); err != nil {
		return errJSON(err)
	}
	return okJSON(true)
}

//export LeverCore_DisablePush
func LeverCore_DisablePush() *C.char {
	if err := instance.disablePush(); err != nil {
		return errJSON(err)
	}
	return okJSON(true)
}

//export LeverCore_OpenPush
func LeverCore_OpenPush(payload *C.char) *C.char {
	notice, err := instance.openPush(C.GoString(payload))
	if err != nil {
		return errJSON(err)
	}
	return okJSON(notice)
}

func main() {}
