package remoteproto

import (
	"crypto/ed25519"
	"net/url"
	"slices"
	"strings"
)

type ClientState struct {
	// Via is an in-memory route, never an independently paired or saved peer.
	Via            *ClientState       `json:"-"`
	DirectGrant    string             `json:"directGrant,omitempty"`
	Origin         string             `json:"origin,omitempty"`
	Direct         bool               `json:"direct,omitempty"`
	CloudAccountID string             `json:"cloudAccountId,omitempty"`
	LANAddr        string             `json:"lanAddr,omitempty"`
	LANAddrs       []string           `json:"lanAddrs,omitempty"`
	HostName       string             `json:"hostName,omitempty"`
	HostPlatform   string             `json:"hostPlatform,omitempty"`
	Membership     Membership         `json:"membership"`
	Key            ed25519.PrivateKey `json:"key"`
}

func (s ClientState) IsDirect() bool { return s.Direct || s.Origin == "" }

// SavedLANAddrs returns the deduplicated, most-recently-verified LAN addresses
// for a direct peer, starting with LANAddr followed by historical LANAddrs.
func (s ClientState) SavedLANAddrs() []string {
	out := make([]string, 0, len(s.LANAddrs)+1)
	seen := make(map[string]bool, len(s.LANAddrs)+1)
	add := func(addr string) {
		addr = strings.TrimSpace(addr)
		if addr == "" || seen[addr] || !ValidPeerAddress(addr) || len(out) >= MaxSavedLANAddrs {
			return
		}
		seen[addr] = true
		out = append(out, addr)
	}
	add(s.LANAddr)
	for _, addr := range s.LANAddrs {
		add(addr)
	}
	return out
}

// RememberLANAddr promotes addr to the head of the peer's remembered LAN
// address list (LRU, capped at MaxSavedLANAddrs). Returns false when the
// primary address is unchanged and already at the head.
func (s *ClientState) RememberLANAddr(addr string) bool {
	addr = strings.TrimSpace(addr)
	if !ValidPeerAddress(addr) {
		return false
	}
	if s.LANAddr == addr && (len(s.LANAddrs) == 0 || s.LANAddrs[0] == addr) {
		return false
	}
	prev := s.SavedLANAddrs()
	next := make([]string, 0, min(len(prev)+1, MaxSavedLANAddrs))
	next = append(next, addr)
	for _, item := range prev {
		if item == addr {
			continue
		}
		if len(next) >= MaxSavedLANAddrs {
			break
		}
		next = append(next, item)
	}
	if s.LANAddr == addr && slices.Equal(s.LANAddrs, next) {
		return false
	}
	s.LANAddr = addr
	s.LANAddrs = next
	return true
}

// MergeLANAddrs appends older known LAN addresses after the current head,
// preserving remembered environments when an existing peer is refreshed.
func (s *ClientState) MergeLANAddrs(addrs []string) {
	combined := s.SavedLANAddrs()
	seen := make(map[string]bool, len(combined)+len(addrs))
	for _, a := range combined {
		seen[a] = true
	}
	for _, raw := range addrs {
		addr := strings.TrimSpace(raw)
		if addr == "" || seen[addr] || !ValidPeerAddress(addr) || len(combined) >= MaxSavedLANAddrs {
			continue
		}
		seen[addr] = true
		combined = append(combined, addr)
	}
	if len(combined) > 0 {
		s.LANAddr = combined[0]
		s.LANAddrs = combined
	}
}

func (s ClientState) SpacePath() string { return "/api/spaces/" + url.PathEscape(s.Membership.SpaceID) }
