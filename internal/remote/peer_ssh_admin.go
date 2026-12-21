package remote

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"lever/internal/app"
	p "lever/internal/remoteproto"
	"lever/internal/workspace"
)

func (h *Host) bootstrapLocalNode(ctx context.Context, in Management) (any, error) {
	access := in.AccessLevel
	if access == "" {
		access = p.AccessAdmin
	}
	if !access.Allows(p.AccessChat) {
		return nil, errors.New("access must be chat, workspace or admin")
	}
	exposeAll := true
	if in.ExposeAll != nil {
		exposeAll = *in.ExposeAll
	}
	h.configMu.Lock()
	scope, _, err := h.ensureDirectScope(ctx, true)
	if err != nil {
		h.configMu.Unlock()
		return nil, err
	}
	err = h.App.Store.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec("UPDATE remote_memberships SET lan=1,expose_all=?,allow_delegation=1 WHERE hub=? AND space=?",
			exposeAll, scope.HubID, scope.SpaceID); err != nil {
			return err
		}
		_, err := tx.Exec(`INSERT INTO remote_access(hub,space,level,read_only,confirm) VALUES(?,?,?,0,0)
			ON CONFLICT(hub,space) DO UPDATE SET level=excluded.level,confirm=0`,
			scope.HubID, scope.SpaceID, access)
		return err
	})
	if err != nil {
		h.configMu.Unlock()
		return nil, err
	}

	existingRoots, _ := h.browseRoots(ctx)
	addCandidate := func(path string) {
		path = strings.TrimSpace(path)
		if path == "" || !filepath.IsAbs(path) {
			return
		}
		info, statErr := os.Stat(path)
		if statErr != nil || !info.IsDir() {
			return
		}
		_, _ = h.addBrowseRoot(ctx, path)
	}
	for _, root := range in.BrowseRoots {
		addCandidate(root)
	}
	if in.AddDefaultRoots && len(existingRoots) == 0 && len(in.BrowseRoots) == 0 {
		if home, herr := os.UserHomeDir(); herr == nil && home != "" {
			addCandidate(home)
		}
		for _, common := range []string{"/data00", "/workspace"} {
			addCandidate(common)
		}
	}
	finalRoots, _ := h.browseRoots(ctx)
	rootPaths := make([]string, 0, len(finalRoots))
	for _, r := range finalRoots {
		if r.Path != "" {
			rootPaths = append(rootPaths, r.Path)
		}
	}

	// Optionally upgrade or revert the peer TLS listener for Direct Intranet mode.
	if in.DirectLAN || in.DisableDirectLAN {
		h.lanMu.Lock()
		port := 8091
		isLoopback := h.lan == nil || h.lan.loopback
		if h.lan != nil && h.lan.port > 0 {
			port = h.lan.port
		}
		h.lanMu.Unlock()
		if in.DirectLAN && isLoopback {
			bind := "0.0.0.0:" + strconv.Itoa(port)
			if _, lerr := h.ListenPeer(bind, ""); lerr != nil {
				h.configMu.Unlock()
				return nil, &app.Error{Status: 400, Message: "无法开启内网直连监听: " + lerr.Error()}
			}
			_ = h.savePeerListenAddr(ctx, bind)
		} else if in.DirectLAN && !isLoopback {
			_ = h.savePeerListenAddr(ctx, "0.0.0.0:"+strconv.Itoa(port))
		} else if in.DisableDirectLAN && !isLoopback {
			if _, lerr := h.ListenPeer("127.0.0.1:"+strconv.Itoa(port), ""); lerr != nil {
				h.configMu.Unlock()
				return nil, lerr
			}
			_ = h.savePeerListenAddr(ctx, "")
		} else if in.DisableDirectLAN {
			_ = h.savePeerListenAddr(ctx, "")
		}
	}
	h.configMu.Unlock()

	var ticket LANTicketResult
	if in.IssueTicket {
		h.configMu.Lock()
		ticket, err = h.IssueLANTicket(ctx)
		h.configMu.Unlock()
		if err != nil {
			return nil, err
		}
	}
	h.reload()

	hostName, _ := os.Hostname()
	if hostName == "" {
		hostName = "Lever"
	}
	h.mu.Lock()
	lanAddr := h.lanAddr
	lanAddrs := append([]string(nil), h.lanAddrs...)
	h.mu.Unlock()
	if isLoopbackPeerAddr(lanAddr) {
		lanAddr = ""
	}
	return remoteBootstrapOutput{
		SupportsSharing: true,
		NodeID:          h.App.Store.DeviceID,
		HostName:        hostName,
		Version:         h.App.Version,
		Access:          access,
		BrowseRoots:     rootPaths,
		LANAddr:         lanAddr,
		LANAddrs:        lanAddrs,
		Ticket:          ticket,
	}, nil
}

func (q *peerRequest) mkdirInBrowseRoot(w http.ResponseWriter, r *http.Request) (any, error) {
	if q.policy.readOnly {
		return nil, os.ErrPermission
	}
	var in struct {
		RootID string `json:"rootId"`
		Path   string `json:"path"`
		Name   string `json:"name"`
	}
	if err := peerBody(w, r, &in); err != nil {
		return nil, err
	}
	name := strings.TrimSpace(in.Name)
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\`) || strings.ContainsRune(name, 0) {
		return nil, &app.Error{Status: 400, Message: "Invalid folder name"}
	}
	roots, err := q.host.browseRoots(r.Context())
	if err != nil {
		return nil, err
	}
	var base string
	for _, root := range roots {
		if root.ID == in.RootID {
			base = root.Path
			break
		}
	}
	if base == "" {
		return nil, os.ErrPermission
	}
	dataDir, err := workspace.Canonical(q.host.App.Store.Dir)
	if err != nil {
		return nil, err
	}
	baseCanon, err := workspace.Canonical(base)
	if err != nil || !workspace.PeerAllowsRoot(baseCanon, dataDir) {
		return nil, os.ErrPermission
	}
	relParent := strings.TrimSpace(strings.TrimPrefix(filepath.ToSlash(in.Path), "/"))
	if relParent == "." {
		relParent = ""
	}
	if relParent != "" && !filepath.IsLocal(filepath.FromSlash(relParent)) {
		return nil, &app.Error{Status: 400, Message: "Invalid parent path"}
	}
	parentPath := baseCanon
	if relParent != "" {
		parentPath = filepath.Join(baseCanon, filepath.FromSlash(relParent))
	}
	parentCanon, err := workspace.Canonical(parentPath)
	if err != nil || !workspace.Contains(baseCanon, parentCanon) || !workspace.PeerAllowsRoot(parentCanon, dataDir) {
		return nil, os.ErrPermission
	}
	target := filepath.Join(parentCanon, name)
	if !workspace.Contains(baseCanon, target) {
		return nil, os.ErrPermission
	}
	if err := os.Mkdir(target, 0o755); err != nil && !errors.Is(err, os.ErrExist) {
		return nil, err
	}
	targetCanon, err := workspace.Canonical(target)
	if err != nil || !workspace.Contains(baseCanon, targetCanon) || !workspace.PeerAllowsRoot(targetCanon, dataDir) {
		return nil, os.ErrPermission
	}
	relCreated, err := filepath.Rel(baseCanon, targetCanon)
	if err != nil {
		return nil, err
	}
	return map[string]string{
		"name":     filepath.Base(targetCanon),
		"path":     targetCanon,
		"relative": filepath.ToSlash(relCreated),
	}, nil
}

// issueAdminLANTicket upgrades a loopback-only peer listener to bind the local
// intranet/VPN interface on demand and issues a 10-minute direct pairing ticket
// so mobile devices on the same office network / VPN can pair without any Hub.
func (q *peerRequest) issueAdminLANTicket(_ http.ResponseWriter, r *http.Request) (any, error) {
	if q.policy.readOnly || (q.actor.lan != nil && q.actor.lan.Via != "") {
		return nil, os.ErrPermission
	}
	h := q.host
	h.configMu.Lock()
	defer h.configMu.Unlock()

	h.lanMu.Lock()
	needUpgrade := h.lan == nil || h.lan.loopback
	port := 8091
	if h.lan != nil && h.lan.port > 0 {
		port = h.lan.port
	}
	h.lanMu.Unlock()

	if needUpgrade {
		bind := "0.0.0.0:" + strconv.Itoa(port)
		if _, err := h.ListenPeer(bind, ""); err != nil {
			return nil, &app.Error{Status: 400, Message: "无法开启内网直连监听: " + err.Error()}
		}
		_ = h.savePeerListenAddr(r.Context(), bind)
	}
	return h.IssueLANTicket(r.Context())
}

// disableAdminLAN switches a non-loopback peer listener back to 127.0.0.1 so
// only local / SSH-tunneled connections can reach the node.
func (q *peerRequest) disableAdminLAN(_ http.ResponseWriter, r *http.Request) (any, error) {
	if q.policy.readOnly || (q.actor.lan != nil && q.actor.lan.Via != "") {
		return nil, os.ErrPermission
	}
	h := q.host
	h.configMu.Lock()
	defer h.configMu.Unlock()

	h.lanMu.Lock()
	isPublic := h.lan != nil && !h.lan.loopback
	port := 8091
	if h.lan != nil && h.lan.port > 0 {
		port = h.lan.port
	}
	h.lanMu.Unlock()

	if isPublic {
		if _, err := h.ListenPeer("127.0.0.1:"+strconv.Itoa(port), ""); err != nil {
			return nil, err
		}
	}
	_ = h.savePeerListenAddr(r.Context(), "")
	return map[string]bool{"loopback": true}, nil
}
