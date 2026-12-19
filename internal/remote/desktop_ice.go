package remote

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/netip"
	"os"
	"strings"
	"time"

	"lever/internal/relay"
)

type desktopICEPair struct {
	host, viewer []desktopICE
}

// New TURN allocations expire earlier than a running session. Renew only
// during recovery, without issuing a second desktop grant or accepting
// server addresses or credentials supplied by the viewer.
func (q *peerRequest) desktopRefreshICE(w http.ResponseWriter, r *http.Request) (any, error) {
	var input struct {
		ID string `json:"id"`
	}
	if err := peerBody(w, r, &input); err != nil {
		return nil, err
	}
	if _, err := q.desktopController(r.Context()); err != nil {
		return nil, err
	}
	b := &q.host.desktop
	b.mu.Lock()
	s := q.streamSessionLocked(input.ID)
	if s == nil || s.stream == nil || s.stream.ctx.Err() != nil || time.Now().Before(s.nextICE) {
		b.mu.Unlock()
		return nil, os.ErrPermission
	}
	s.nextICE = time.Now().Add(time.Minute)
	stream := s.stream
	b.mu.Unlock()

	ice := q.host.desktopICE(r.Context())
	b.mu.Lock()
	defer b.mu.Unlock()
	if q.streamSessionLocked(input.ID) != s || s.stream != stream || stream.ctx.Err() != nil {
		return nil, os.ErrPermission
	}
	b.sendLocked(desktopMessage{Type: "ice", ID: s.id, ICE: ice.host})
	return map[string]any{"iceServers": ice.viewer}, nil
}

// Request separate, short-lived ICE credentials for the two endpoints.
// A client cannot provide an ICE server URL to the desktop. Missing, old or
// unreachable relays leave local ICE candidates available.
func (h *Host) desktopICE(parent context.Context) desktopICEPair {
	m := h.relayCloud
	if m == nil {
		return desktopICEPair{}
	}
	ctx, cancel := context.WithTimeout(parent, 2500*time.Millisecond)
	defer cancel()
	cfg := m.loadCloudConfig(ctx)
	if cfg.Enabled && cfg.Registered && cfg.AccessToken != "" {
		if cli, err := m.cloudClientFor(ctx, cfg); err == nil {
			if lease, err := m.getOrMintHostTicket(ctx, cli, cfg, false); err == nil {
				endpoint := lease.Relay.Endpoint
				if cfg.CustomRelayURL != "" {
					endpoint = cfg.CustomRelayURL
				}
				if ice := m.requestDesktopICE(ctx, endpoint, cfg.RelayTLSPin, lease.Ticket, cli.DeviceID); len(ice.host) > 0 {
					return ice
				}
			}
		}
	}
	if rc := m.loadRelayConfig(ctx); rc.Enabled && rc.Endpoint != "" && rc.Secret != "" {
		return m.requestDesktopICE(ctx, rc.Endpoint, rc.TLSPin, rc.Secret, h.App.Store.DeviceID)
	}
	return desktopICEPair{}
}

func (m *relayCloudManager) requestDesktopICE(ctx context.Context, endpoint, pin, token, deviceID string) desktopICEPair {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(endpoint, "/")+"/relay/v1/turn", nil)
	if err != nil {
		return desktopICEPair{}
	}
	if req.URL.Scheme != "https" {
		ip, err := netip.ParseAddr(req.URL.Hostname())
		if err != nil || !ip.IsLoopback() || req.URL.Scheme != "http" {
			return desktopICEPair{}
		}
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-Lever-Device-ID", deviceID)
	cli := *m.httpClientForRelay(pin)
	cli.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := cli.Do(req)
	if err != nil {
		return desktopICEPair{}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return desktopICEPair{}
	}
	var creds relay.TURNCredentials
	if json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&creds) != nil || creds.Host.Username == "" || creds.Host.Credential == "" || creds.Viewer.Username == "" || creds.Viewer.Credential == "" || creds.Host.Username == creds.Viewer.Username {
		return desktopICEPair{}
	}
	addr, err := netip.ParseAddrPort(creds.Endpoint)
	if err != nil || !addr.Addr().Is4() || addr.Port() == 0 {
		return desktopICEPair{}
	}
	config := func(user relay.TURNUser) []desktopICE {
		return []desktopICE{
			{URLs: []string{"stun:" + addr.String()}},
			{URLs: []string{"turn:" + addr.String() + "?transport=udp", "turn:" + addr.String() + "?transport=tcp"}, Username: user.Username, Credential: user.Credential},
		}
	}
	return desktopICEPair{host: config(creds.Host), viewer: config(creds.Viewer)}
}
