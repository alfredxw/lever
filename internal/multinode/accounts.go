package multinode

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"lever/internal/bonjour"
	"lever/internal/lanclient"
	p "lever/internal/remoteproto"
)

// The primary slot remains at the original keychain location and shape. Older
// installations with a single credential decode without a destructive migration.
type Accounts struct {
	p.ClientState
	Peers []p.ClientState `json:"peers,omitempty"`
}

func (a *Accounts) Pair(ctx context.Context, link, name, platform string) error {
	return a.PairWithDiscover(ctx, link, name, platform, bonjour.DiscoverAddrs)
}

func (a *Accounts) PairWithDiscover(ctx context.Context, link, name, platform string, discoverAddrs func(context.Context, string) ([]string, error)) error {
	params, direct, err := p.ParseDirectPairLink(link)
	if err != nil {
		return err
	}
	var hubParams p.HubPairParams
	if !direct {
		hubParams, err = p.ParseHubPairLink(link)
		if err != nil {
			return err
		}
		if a.Origin != "" && a.Origin != hubParams.Origin {
			return errors.New("已有 Hub 连接，请先解除该 Hub 配对")
		}
	}
	key := a.Key
	id := a.Membership.DeviceID
	if len(key) == 0 {
		_, key, err = ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return err
		}
		id = p.NewID()
	}
	if len(key) != ed25519.PrivateKeySize {
		return errors.New("invalid controller identity")
	}
	in := p.PairInput{Identity: p.Identity{ID: id, PublicKey: key.Public().(ed25519.PublicKey)}, Role: p.Controller, Name: name, Platform: platform}
	var st p.ClientState
	if direct {
		if discoverAddrs != nil && params.HostID != "" {
			params.DiscoverAddrs = discoverAddrs
		}
		var receipt p.DirectPairReceipt
		st, receipt, err = p.PairDirect(ctx, params, in, key)
		if err != nil {
			return err
		}
		st.DirectGrant = receipt.Grant
	} else {
		in.Code = hubParams.Code
		st, err = p.PairWithPin(ctx, hubParams.Origin, hubParams.TLSPin, in, key)
		if err != nil {
			return err
		}
		if a.Origin == hubParams.Origin && len(a.Membership.Hub.PublicKey) > 0 && !bytes.Equal(a.Membership.Hub.PublicKey, st.Membership.Hub.PublicKey) {
			return errors.New("Hub 身份公钥已变更，请先解除旧配对")
		}
	}
	targetID := st.Membership.Hub.ID
	switch {
	case direct && a.IsDirect() && a.Membership.Hub.ID == targetID:
		if len(a.Membership.Hub.PublicKey) > 0 && !bytes.Equal(a.Membership.Hub.PublicKey, st.Membership.Hub.PublicKey) {
			return errors.New("该设备公钥已变更，请先解除旧配对")
		}
		st.MergeLANAddrs(a.ClientState.SavedLANAddrs())
		a.ClientState = st
	case direct:
		replaced := false
		for i, saved := range a.Peers {
			if saved.Membership.Hub.ID == targetID {
				if len(saved.Membership.Hub.PublicKey) > 0 && !bytes.Equal(saved.Membership.Hub.PublicKey, st.Membership.Hub.PublicKey) {
					return errors.New("该设备公钥已变更，请先解除旧配对")
				}
				st.MergeLANAddrs(saved.SavedLANAddrs())
				a.Peers[i] = st
				replaced = true
				break
			}
		}
		if !replaced {
			if a.Membership.DeviceID == "" {
				a.ClientState = st
			} else {
				a.Peers = append(a.Peers, st)
			}
		}
	case !direct && a.Origin == hubParams.Origin:
		a.ClientState = st
	case id == a.Membership.DeviceID && !direct:
		a.Peers = append([]p.ClientState{a.ClientState}, a.Peers...)
		a.ClientState = st
	case a.Membership.DeviceID == "":
		a.ClientState = st
	default:
		a.Peers = append(a.Peers, st)
	}
	return nil
}

// UpsertDirectPeer saves or refreshes a direct (LAN or Blind Relay) Host
// credential while preserving Ed25519 public-key pinning and remembered LAN
// addresses.
func (a *Accounts) UpsertDirectPeer(st p.ClientState) error {
	targetID := st.Membership.Hub.ID
	if targetID == "" {
		return errors.New("missing target host ID")
	}
	if a.IsDirect() && a.Membership.Hub.ID == targetID {
		if len(a.Membership.Hub.PublicKey) > 0 && !bytes.Equal(a.Membership.Hub.PublicKey, st.Membership.Hub.PublicKey) {
			return errors.New("该设备公钥已变更，请先解除旧配对")
		}
		st.MergeLANAddrs(a.ClientState.SavedLANAddrs())
		a.ClientState = st
		return nil
	}
	for i, saved := range a.Peers {
		if saved.Membership.Hub.ID == targetID {
			if len(saved.Membership.Hub.PublicKey) > 0 && !bytes.Equal(saved.Membership.Hub.PublicKey, st.Membership.Hub.PublicKey) {
				return errors.New("该设备公钥已变更，请先解除旧配对")
			}
			st.MergeLANAddrs(saved.SavedLANAddrs())
			a.Peers[i] = st
			return nil
		}
	}
	if a.Membership.DeviceID == "" {
		a.ClientState = st
	} else {
		a.Peers = append(a.Peers, st)
	}
	return nil
}

func (a Accounts) OwnsRouteKey(key string) bool {
	check := func(st p.ClientState) bool {
		return st.Membership.DeviceID != "" && strings.HasPrefix(key, st.Membership.Hub.ID+"/"+st.Membership.SpaceID+"/"+st.Membership.DeviceID+"/")
	}
	if check(a.ClientState) {
		return true
	}
	for _, st := range a.Peers {
		if check(st) {
			return true
		}
	}
	return false
}
func (a Accounts) direct() []p.ClientState {
	if a.IsDirect() && a.Membership.DeviceID != "" {
		return append([]p.ClientState{a.ClientState}, a.Peers...)
	}
	return a.Peers
}
func (a Accounts) DirectPeers() []p.ClientState { return a.direct() }
func (a Accounts) DirectIDs() []string {
	peers := a.direct()
	ids := make([]string, 0, len(peers))
	for _, st := range peers {
		ids = append(ids, st.Membership.Hub.ID)
	}
	return ids
}

func (a Accounts) DirectPeer(hostID string) (p.ClientState, bool) {
	if hostID == "" {
		return p.ClientState{}, false
	}
	for _, st := range a.direct() {
		if st.Membership.Hub.ID == hostID {
			return st, true
		}
	}
	return p.ClientState{}, false
}

// UpdateDirectAddr promotes a verified LAN address to the front of a paired
// direct peer's remembered address list so returning to common LANs reconnects
// immediately even when mDNS is unavailable.
func (a *Accounts) UpdateDirectAddr(hostID, addr string) bool {
	if hostID == "" || addr == "" {
		return false
	}
	if a.IsDirect() && a.Membership.Hub.ID == hostID {
		return a.ClientState.RememberLANAddr(addr)
	}
	for i := range a.Peers {
		if a.Peers[i].IsDirect() && a.Peers[i].Membership.Hub.ID == hostID {
			return a.Peers[i].RememberLANAddr(addr)
		}
	}
	return false
}

// UpdateDirectMeta refreshes cached HostName/HostPlatform metadata after a
// verified direct reconnect.
func (a *Accounts) UpdateDirectMeta(hostID, hostName, hostPlatform string) bool {
	update := func(st *p.ClientState) bool {
		changed := false
		if hostName != "" && st.HostName != hostName {
			st.HostName = hostName
			changed = true
		}
		if hostPlatform != "" && st.HostPlatform != hostPlatform {
			st.HostPlatform = hostPlatform
			changed = true
		}
		return changed
	}
	if a.IsDirect() && a.Membership.Hub.ID == hostID {
		return update(&a.ClientState)
	}
	for i := range a.Peers {
		if a.Peers[i].IsDirect() && a.Peers[i].Membership.Hub.ID == hostID {
			return update(&a.Peers[i])
		}
	}
	return false
}

// An empty id selects the primary Hub (or first direct peer on a LAN-only phone).
func (a Accounts) SelectForRemoval(id string) (p.ClientState, error) {
	if id == "" {
		return a.ClientState, nil
	}
	for _, peer := range a.direct() {
		if peer.Membership.Hub.ID == id {
			return peer, nil
		}
	}
	return p.ClientState{}, errors.New("no matching direct pairing")
}

// Revoke first and then compare credentials during the local commit. A slow
// reply from an old session must never remove a newly paired account.
func Revoke(ctx context.Context, lan *lanclient.Client, st p.ClientState) error {
	if st.IsDirect() {
		timeout, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		_ = lan.UnpairDirect(timeout, st, st.Membership.Hub.ID)
		return nil
	}
	timeout, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	err := st.Do(timeout, http.MethodDelete, st.SpacePath()+"/devices/"+url.PathEscape(st.Membership.DeviceID), nil, nil)
	var he *p.HTTPError
	if errors.As(err, &he) && (he.Status == http.StatusUnauthorized || he.Status == http.StatusNotFound) {
		return nil
	}
	return err
}
func (a *Accounts) Remove(st p.ClientState) (removed, remaining bool) {
	same := func(v p.ClientState) bool {
		return v.Membership.DeviceID == st.Membership.DeviceID && v.Membership.Hub.ID == st.Membership.Hub.ID && v.Membership.SpaceID == st.Membership.SpaceID && v.Membership.Token == st.Membership.Token && v.DirectGrant == st.DirectGrant
	}
	if same(a.ClientState) {
		return true, a.RemovePrimary()
	}
	for i, v := range a.Peers {
		if same(v) {
			a.Peers = slices.Delete(a.Peers, i, i+1)
			return true, true
		}
	}
	return false, a.Membership.DeviceID != ""
}

func (a *Accounts) RemovePrimary() bool {
	if len(a.Peers) == 0 {
		a.ClientState = p.ClientState{}
		return false
	}
	a.ClientState = a.Peers[0]
	a.Peers = a.Peers[1:]
	return true
}

// Route the app's existing space-scoped operations by their authoritative
// device ID. Unknown destinations can never silently reach a different LAN peer.
func (a Accounts) Resolve(method, path, body string) (p.ClientState, string, bool) {
	prefix := a.SpacePath() + "/"
	if !strings.HasPrefix(path, prefix) {
		return a.ClientState, path, false
	}
	suffix := strings.TrimPrefix(path, prefix)
	parts := strings.SplitN(strings.SplitN(suffix, "?", 2)[0], "/", 3)
	var target string
	switch parts[0] {
	case "archive", "private-archive", "commands", "private-commands", "avatars", "attachments", "composer-meta", "starred-models", "nodes":
		if len(parts) > 1 {
			target = parts[1]
		}
	}
	if target == "" && method == "POST" && (suffix == "commands" || suffix == "read" || suffix == "cleared") {
		var in struct {
			DeviceID string `json:"deviceId"`
		}
		if json.Unmarshal([]byte(body), &in) == nil {
			target = in.DeviceID
		}
	}
	for _, st := range a.direct() {
		if target == st.Membership.Hub.ID {
			return st, st.SpacePath() + "/" + suffix, true
		}
	}
	return a.ClientState, path, false
}

func (a Accounts) Devices(ctx context.Context, lan *lanclient.Client, base []p.Device) []p.Device {
	peers := a.direct()
	probed := make([]p.Device, len(peers))
	var wg sync.WaitGroup
	for i, st := range peers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			id := st.Membership.Hub
			device := p.Device{Identity: id, SpaceID: st.Membership.SpaceID, Name: st.HostName, Platform: st.HostPlatform, Role: p.Workstation}
			quick, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
			defer cancel()
			if d, err := lan.HostInfo(quick, st, id.ID); err == nil && d.ID == id.ID {
				device = d
			}
			probed[i] = device
		}()
	}
	wg.Wait()
	seen := map[string]int{}
	for i, d := range base {
		seen[d.ID] = i
	}
	for _, d := range probed {
		if i, ok := seen[d.ID]; ok {
			if d.Online && bytes.Equal(base[i].PublicKey, d.PublicKey) {
				base[i] = d
			}
		} else {
			base = append(base, d)
		}
	}
	return base
}
