package relay

import (
	"net/http"
	"time"
)

// TURN credentials are independent per endpoint. The viewer receives
// neither the host ticket nor the host allocation's password.
type TURNUser struct {
	Username   string `json:"username"`
	Credential string `json:"credential"`
}

type TURNCredentials struct {
	Endpoint string   `json:"endpoint"`
	Host     TURNUser `json:"host"`
	Viewer   TURNUser `json:"viewer"`
}

// TURNLease lets the optional server check revocation and charge usage without
// linking the TURN implementation into every mobile and desktop client.
type TURNLease struct {
	relay  *Relay
	host   *hostTunnel
	Expiry time.Time
}

func (l TURNLease) Active() bool {
	h := l.host
	return time.Now().Before(l.Expiry) && l.relay.lookupHost(h.key.accountID, h.key.hostID) == h && !l.relay.isRevoked(h.key.accountID, h.key.hostID, h.connected.Unix())
}

func (l TURNLease) Release() { l.host.turnRooms.Add(-1) }

// Charge follows the same one-count-per-payload convention as the stream
// relay. Inbound denotes controller to host, outbound denotes host to controller.
func (l TURNLease) Charge(size int, inbound bool) bool {
	if size <= 0 || !l.Active() {
		return false
	}
	h := l.host
	if h.turnBlocked {
		l.relay.metrics.quotaBlocked.Add(1)
		return false
	}
	n := int64(size)
	if h.maxBytes > 0 && h.turnBytes.Add(n) > h.maxBytes {
		h.turnBytes.Add(-n)
		l.relay.metrics.quotaBlocked.Add(1)
		return false
	}
	if inbound {
		l.relay.recordAccountBytes(h.key.accountID, n, 0)
	} else {
		l.relay.recordAccountBytes(h.key.accountID, 0, n)
	}
	return true
}

func (r *Relay) handleTURN(w http.ResponseWriter, req *http.Request) {
	if r.cfg.IssueTURN == nil {
		http.NotFound(w, req)
		return
	}
	token := bearerToken(req)
	p, status, err := r.authenticate(req.Context(), ActionHost, token, req.Header.Get("X-Lever-Device-ID"), "", "", false)
	if err != nil {
		writeError(w, status, "host authentication required")
		return
	}
	h := r.lookupHost(p.AccountID, p.DeviceID)
	if h == nil {
		writeError(w, http.StatusForbidden, "host is offline")
		return
	}

	if h.turnBlocked || p.TurnBlocked {
		r.metrics.quotaBlocked.Add(1)
		writeJSON(w, http.StatusTooManyRequests, map[string]string{
			"error": "monthly free relay quota reached; direct LAN/P2P remains available or upgrade to Pro",
			"code":  "relay_quota_turn_paused",
		})
		return
	}
	if h.turnRooms.Add(1) > 16 || (h.maxBytes > 0 && h.turnBytes.Load() >= h.maxBytes) {
		h.turnRooms.Add(-1)
		writeError(w, http.StatusTooManyRequests, "desktop relay quota reached")
		return
	}
	expiry := time.Now().Add(12 * time.Hour)
	if !p.ExpiresAt.IsZero() && p.ExpiresAt.Before(expiry) {
		expiry = p.ExpiresAt
	}
	creds := r.cfg.IssueTURN(TURNLease{relay: r, host: h, Expiry: expiry})
	if creds == nil {
		h.turnRooms.Add(-1)
		writeError(w, http.StatusTooManyRequests, "desktop relay busy")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, creds)
}
