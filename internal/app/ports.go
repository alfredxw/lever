package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/url"
	"runtime"
	"slices"
	"sort"
	"strconv"

	"lever/internal/device"
	"lever/internal/model"
)

const (
	exposedPortsSettingKey = "remote_exposed_ports"
	// ScreenSharePort is the standard loopback VNC / macOS Screen Sharing port.
	ScreenSharePort = 5900
)

// PortAccessPurpose describes which remote/preview action is requesting access
// to a host loopback port.
type PortAccessPurpose string

const (
	PortAccessProbe   PortAccessPurpose = "probe"
	PortAccessTunnel  PortAccessPurpose = "tunnel"
	PortAccessPreview PortAccessPurpose = "preview"
)

// PortAccessDecision reports whether a host loopback port may be accessed and
// which literal loopback host ("127.0.0.1" or "::1") should be dialed.
type PortAccessDecision struct {
	Allowed     bool
	ConnectHost string
	Ownership   string
	Reason      string
}

// sensitiveLocalDaemonPorts are never auto-tunneled or auto-previewed to remote
// peers unless the host owner explicitly adds them to remote_exposed_ports.
var sensitiveLocalDaemonPorts = map[int]bool{
	2375:  true, // Docker unencrypted API
	2376:  true, // Docker TLS API
	5900:  true, // VNC / Screen Sharing (must be explicitly enabled)
	6443:  true, // Kubernetes API server
	8001:  true, // kubectl proxy
	8200:  true, // HashiCorp Vault
	8500:  true, // Consul HTTP API
	9222:  true, // Chrome DevTools Protocol
	9229:  true, // Node.js V8 Inspector
	10250: true, // Kubelet API
	11434: true, // Ollama API
}

// InternalPorts returns Lever's own loopback listener ports and active managed
// helper ports (main HTTP, plugin views, LAN peer, provider relays, OAuth
// callbacks, and headless preview DevTools) so they are never listed as user
// dev servers, probed, tunneled, or previewed.
func (a *App) InternalPorts() []int {
	seen := map[int]bool{}
	var out []int
	add := func(p int) {
		if p >= 1 && p <= 65535 && !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	if a != nil && a.URL != "" {
		if u, err := url.Parse(a.URL); err == nil {
			if p, err := strconv.Atoi(u.Port()); err == nil {
				add(p)
			}
		}
	}
	for _, p := range device.InternalPorts() {
		add(p)
	}
	sort.Ints(out)
	return out
}

func (a *App) isInternalPort(port int, extraExclude ...int) bool {
	if port < 1 || port > 65535 {
		return true
	}
	for _, ex := range extraExclude {
		if ex == port {
			return true
		}
	}
	if device.IsInternalPort(port) {
		return true
	}
	if a != nil && a.URL != "" {
		if u, err := url.Parse(a.URL); err == nil {
			if p, err := strconv.Atoi(u.Port()); err == nil && p == port {
				return true
			}
		}
	}
	return false
}

// ExposedPorts returns the user-configured list of loopback TCP ports
// explicitly exposed to paired peers and CLI tunnels.
func (a *App) ExposedPorts(ctx context.Context) (model.ExposedPortsConfig, error) {
	var raw string
	err := a.Store.ReadDB().QueryRowContext(ctx, "SELECT value FROM settings WHERE key=?", exposedPortsSettingKey).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return model.ExposedPortsConfig{Ports: []int{}}, nil
	}
	if err != nil {
		return model.ExposedPortsConfig{}, err
	}
	var cfg model.ExposedPortsConfig
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return model.ExposedPortsConfig{Ports: []int{}}, nil
	}
	if cfg.Ports == nil {
		cfg.Ports = []int{}
	}
	return cfg, nil
}

// SaveExposedPorts validates, deduplicates, sorts, and persists the exposed
// loopback TCP port allowlist.
func (a *App) SaveExposedPorts(ctx context.Context, cfg model.ExposedPortsConfig) (model.ExposedPortsConfig, error) {
	seen := map[int]bool{}
	clean := make([]int, 0, len(cfg.Ports))
	for _, p := range cfg.Ports {
		if p < 1 || p > 65535 {
			return model.ExposedPortsConfig{}, invalid("Port must be between 1 and 65535")
		}
		if !seen[p] {
			seen[p] = true
			clean = append(clean, p)
		}
	}
	sort.Ints(clean)
	out := model.ExposedPortsConfig{Ports: clean}
	encoded, err := json.Marshal(out)
	if err != nil {
		return model.ExposedPortsConfig{}, err
	}
	if err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO settings(key,value) VALUES(?,?)
			ON CONFLICT(key) DO UPDATE SET value=excluded.value`, exposedPortsSettingKey, string(encoded))
		return err
	}); err != nil {
		return model.ExposedPortsConfig{}, err
	}
	return out, nil
}

func (a *App) activeWorkspaceDirs(ctx context.Context) []string {
	var dirs []string
	rows, err := a.Store.ReadDB().QueryContext(ctx, "SELECT data FROM agents WHERE json_extract(data,'$.archived') IS NOT 1")
	if err != nil {
		return nil
	}
	defer rows.Close()
	for rows.Next() {
		var raw string
		if rows.Scan(&raw) == nil {
			var ag model.Agent
			if json.Unmarshal([]byte(raw), &ag) == nil {
				for _, root := range ag.Profile.Roots {
					if root.Path != "" {
						dirs = append(dirs, root.Path)
					}
				}
			}
		}
	}
	return dirs
}

// DiscoverPorts lists locally listening dev-server HTTP ports and explicitly
// exposed TCP ports on this host for local/admin callers, incorporating any
// launch.json definitions in active Agent workspaces.
func (a *App) DiscoverPorts(ctx context.Context, extraExclude ...int) ([]model.DiscoveredPort, error) {
	return a.DiscoverPortsForAccess(ctx, true, extraExclude...)
}

// DiscoverPortsForAccess lists discovered ports filtered by caller privilege:
//   - admin (local operator / AccessAdmin paired device): returns all active
//     HTTP dev servers (workspace first, including Docker/external terminal
//     servers) plus explicitly exposed ports, excluding Lever internal ports
//     and unexposed sensitive local daemons.
//   - non-admin (AccessWorkspace shared peer): returns only workspace-attributed,
//     launch.json-declared, and explicitly exposed ports.
func (a *App) DiscoverPortsForAccess(ctx context.Context, admin bool, extraExclude ...int) ([]model.DiscoveredPort, error) {
	exposed, err := a.ExposedPorts(ctx)
	if err != nil {
		return nil, err
	}
	exclude := append(a.InternalPorts(), extraExclude...)
	dirs := a.activeWorkspaceDirs(ctx)
	all := device.DiscoverPorts(ctx, exclude, exposed.Ports, dirs)
	out := make([]model.DiscoveredPort, 0, len(all))
	for _, item := range all {
		if a.isInternalPort(item.Port, extraExclude...) {
			continue
		}
		if sensitiveLocalDaemonPorts[item.Port] && !item.Exposed {
			continue
		}
		if !admin && item.Ownership == device.PortOwnershipExternal && !item.Exposed {
			continue
		}
		out = append(out, item)
	}
	return out, nil
}

// AuthorizePortAccess is the single policy gate shared by port probing, TCP
// tunneling, and remote headless preview navigation.
//
// Invariants:
//  1. Lever internal ports (control plane, plugin views, LAN peer, provider
//     relays, OAuth callbacks, and active preview DevTools ports) are ALWAYS
//     denied for every access level, even if listed in remote_exposed_ports.
//  2. Explicitly exposed ports are allowed for both admin and workspace peers.
//  3. Unexposed sensitiveLocalDaemonPorts are always denied.
//  4. AccessAdmin (the host owner's own paired devices) retains zero-friction
//     access to normal loopback HTTP services (including Docker and external
//     terminal dev servers).
//  5. Non-admin peers (AccessWorkspace) are restricted to workspace-attributed
//     or launch.json-declared ports (plus explicitly exposed ports).
func (a *App) AuthorizePortAccess(ctx context.Context, admin bool, port int, purpose PortAccessPurpose, extraExclude ...int) PortAccessDecision {
	if port < 1 || port > 65535 {
		return PortAccessDecision{Reason: "Invalid port number"}
	}
	if a.isInternalPort(port, extraExclude...) {
		return PortAccessDecision{Reason: "Access to Lever internal port is forbidden"}
	}

	var exposedPorts []int
	if cfg, err := a.ExposedPorts(ctx); err == nil {
		exposedPorts = cfg.Ports
	}
	isExposed := slices.Contains(exposedPorts, port)
	dirs := a.activeWorkspaceDirs(ctx)
	inspected, found := device.InspectPort(ctx, port, exposedPorts, dirs)

	if isExposed {
		host := inspected.ConnectHost
		if host == "" {
			if resolved, ok := device.ResolveListeningLoopbackHost(ctx, port, ""); ok {
				host = resolved
			} else {
				host = device.LoopbackHostIPv4
			}
		}
		return PortAccessDecision{
			Allowed:     true,
			ConnectHost: host,
			Ownership:   device.PortOwnershipExposed,
		}
	}

	if sensitiveLocalDaemonPorts[port] {
		return PortAccessDecision{Reason: "Port belongs to a sensitive local daemon and is not exposed"}
	}
	if found && device.IsIgnoredPortProcess(inspected.Process) {
		return PortAccessDecision{Reason: "Port belongs to an internal runtime or system daemon"}
	}

	if !admin {
		if !found || (inspected.Ownership != device.PortOwnershipWorkspace && inspected.Ownership != device.PortOwnershipLaunch) {
			return PortAccessDecision{Reason: "Port is not owned by an active workspace and is not exposed"}
		}
	}

	preferredHost := inspected.ConnectHost
	ownership := inspected.Ownership
	if ownership == "" {
		ownership = device.PortOwnershipExternal
	}

	switch purpose {
	case PortAccessTunnel:
		probe := device.ProbeHTTPPortHint(ctx, port, preferredHost)
		if !probe.HTTP {
			return PortAccessDecision{Reason: "Port is not an active HTTP dev server and is not in exposed ports"}
		}
		return PortAccessDecision{
			Allowed:     true,
			ConnectHost: probe.ConnectHost,
			Ownership:   ownership,
		}
	case PortAccessPreview:
		host := preferredHost
		if resolved, ok := device.ResolveListeningLoopbackHost(ctx, port, preferredHost); ok {
			host = resolved
		} else if host == "" {
			host = device.LoopbackHostIPv4
		}
		return PortAccessDecision{
			Allowed:     true,
			ConnectHost: host,
			Ownership:   ownership,
		}
	case PortAccessProbe:
		host := preferredHost
		if host == "" {
			host = device.LoopbackHostIPv4
		}
		return PortAccessDecision{
			Allowed:     true,
			ConnectHost: host,
			Ownership:   ownership,
		}
	default:
		return PortAccessDecision{Reason: "Unsupported port access purpose"}
	}
}

// CanPeerConnectPort checks whether a paired admin peer is allowed to tunnel
// to loopback:<port>.
func (a *App) CanPeerConnectPort(ctx context.Context, port int, extraExclude ...int) bool {
	return a.AuthorizePortAccess(ctx, true, port, PortAccessTunnel, extraExclude...).Allowed
}

// ScreenShareStatus reports whether remote VNC screen sharing (port 5900) is
// explicitly exposed and whether a local RFB server is currently listening.
func (a *App) ScreenShareStatus(ctx context.Context) (model.ScreenShareStatus, error) {
	cfg, err := a.ExposedPorts(ctx)
	if err != nil {
		return model.ScreenShareStatus{}, err
	}
	probe := device.ProbeVNCPort(ctx, ScreenSharePort)
	return model.ScreenShareStatus{
		Enabled:   slices.Contains(cfg.Ports, ScreenSharePort),
		Listening: probe.Listening,
		Port:      ScreenSharePort,
		Banner:    probe.Banner,
		OS:        runtime.GOOS,
	}, nil
}

// SetScreenShareEnabled toggles port 5900 in remote_exposed_ports (host-only).
func (a *App) SetScreenShareEnabled(ctx context.Context, enabled bool) (model.ScreenShareStatus, error) {
	cfg, err := a.ExposedPorts(ctx)
	if err != nil {
		return model.ScreenShareStatus{}, err
	}
	ports := slices.DeleteFunc(slices.Clone(cfg.Ports), func(p int) bool { return p == ScreenSharePort })
	if enabled {
		ports = append(ports, ScreenSharePort)
	}
	if _, err := a.SaveExposedPorts(ctx, model.ExposedPortsConfig{Ports: ports}); err != nil {
		return model.ScreenShareStatus{}, err
	}
	return a.ScreenShareStatus(ctx)
}
