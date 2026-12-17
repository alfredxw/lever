package multinode

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"time"

	"github.com/google/uuid"
	p "lever/internal/remoteproto"
)

// RefreshShares updates only the ephemeral directory of a paired gateway.
// Retain it during a network outage, but drop it on denial or unsharing.
func (n *Node) RefreshShares(ctx context.Context) bool {
	st, ok := n.DirectState()
	if !ok || st.Via != nil || p.IsSSHAddr(st.LANAddr) {
		return false
	}
	status := n.Status()
	if status.Route == "" && !status.Denied && !status.Revoked {
		return false
	}
	var shares []p.SSHShare
	if status.Route != "" && status.Supports(p.FeatureSSHGateway) && status.AccessLevel == p.AccessAdmin && !status.ReadOnlyFS {
		ctx, cancel := context.WithTimeout(ctx, 7*time.Second)
		defer cancel()
		res, err := n.lan.OpenPeer(ctx, st, st.Membership.Hub.ID, "GET", "/peer/v1/ssh-shares", nil, nil)
		if err != nil {
			return false
		}
		defer res.Body.Close()
		switch res.StatusCode {
		case http.StatusOK:
			if json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&shares) != nil {
				return false
			}
		case 401, 403, 404:
		default:
			return false
		}
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.target.LAN == nil || n.target.LAN.DirectGrant != st.DirectGrant {
		return false
	}
	// An offline node remains in the directory without a fresh grant. Only
	// retain its previously verified identity until it responds again.
	for i, entry := range shares {
		if entry.Grant == "" {
			for _, old := range n.shares {
				if old.NodeID == entry.NodeID {
					shares[i].Grant = old.Grant
					break
				}
			}
		}
	}
	if slices.Equal(n.shares, shares) {
		return false
	}
	n.shares = shares
	return true
}

func (n *Node) AddSharedTargets(targets map[string]Target) {
	n.mu.RLock()
	defer n.mu.RUnlock()
	gateway := n.target.LAN
	if gateway == nil || gateway.Via != nil || len(gateway.Key) != ed25519.PrivateKeySize {
		return
	}
	for _, entry := range n.shares {
		id := entry.NodeID
		if uuid.Validate(id) != nil || id == gateway.Membership.DeviceID || id == gateway.Membership.Hub.ID {
			continue
		}
		if _, exists := targets[id]; exists {
			continue
		}
		signed, err := p.ParseGrant(entry.Grant)
		g := signed.Grant
		if err != nil || g.Via != gateway.Membership.Hub.ID || g.Controller.ID != gateway.Membership.DeviceID || !bytes.Equal(g.Controller.PublicKey, gateway.Key.Public().(ed25519.PublicKey)) || !signed.Authentic(g.Host, id, id) {
			continue
		}
		name := entry.Name + " · 经 " + gateway.HostName
		st := &p.ClientState{Via: gateway, Direct: true, HostName: name, HostPlatform: entry.Platform, DirectGrant: entry.Grant, Key: gateway.Key,
			Membership: p.Membership{Hub: g.Host, SpaceID: id, DeviceID: g.Controller.ID, UserID: g.UserID, Role: p.Controller}}
		targets[id] = Target{Info: p.Device{Identity: g.Host, Name: name, Platform: entry.Platform, SpaceID: id, Role: p.Workstation}, LAN: st}
	}
}

func (d *MobileDirectory) SharedPeers() map[string]p.ClientState {
	d.mu.RLock()
	defer d.mu.RUnlock()
	out := map[string]p.ClientState{}
	for id, n := range d.nodes {
		if st, ok := n.DirectState(); ok && st.Via != nil {
			out[id] = st
		}
	}
	return out
}
