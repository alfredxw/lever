package remote

import (
	"context"
	"crypto/ed25519"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"time"

	"github.com/coder/websocket"
	"github.com/google/uuid"
	"lever/internal/app"
	p "lever/internal/remoteproto"
)

var errSSHSharing = errors.New("共享需要已验证的个人 Cloud 账号和 SSH 节点管理权限")

func (h *Host) sharingAccount(ctx context.Context) string {
	if h.relayCloud == nil {
		return ""
	}
	c := h.relayCloud.loadCloudConfig(ctx)
	if !c.Enabled || !c.Registered || (!c.Endorsed && !c.IsRoot) || c.AccessToken == "" {
		return ""
	}
	return c.AccountID
}

func saveSSHSharing(tx *sql.Tx, id, account string, enabled bool) error {
	if !enabled {
		_, err := tx.Exec("DELETE FROM remote_ssh_shares WHERE node_id=?", id)
		return err
	}
	if account == "" {
		return errSSHSharing
	}
	_, err := tx.Exec("INSERT INTO remote_ssh_shares(node_id,account_id) VALUES(?,?) ON CONFLICT(node_id) DO UPDATE SET account_id=excluded.account_id", id, account)
	return err
}

func (h *Host) setSSHSharing(ctx context.Context, id string, enabled bool) error {
	account := h.sharingAccount(ctx)
	if enabled {
		if account == "" {
			return errSSHSharing
		}
		if _, err := h.sshTarget(id); err != nil {
			return err
		}
	}
	return h.App.Store.Write(ctx, func(tx *sql.Tx) error { return saveSSHSharing(tx, id, account, enabled) })
}

// The target comes exclusively from a locally paired SSH peer, never from
// a caller-supplied host, port, or another gateway's directory.
func (h *Host) sshTarget(id string) (p.ClientState, error) {
	h.nodesMu.RLock()
	n := h.nodes[id]
	h.nodesMu.RUnlock()
	if n == nil {
		return p.ClientState{}, os.ErrNotExist
	}
	st, ok := n.router.DirectState()
	status := n.router.Status()
	if !ok || st.Via != nil || !p.IsSSHAddr(st.LANAddr) || status.Route != "ssh" || !status.Online {
		return p.ClientState{}, &app.Error{Status: 503, Message: "SSH 节点离线，请先恢复连接"}
	}
	if !status.Supports(p.FeatureSSHIngress) {
		return p.ClientState{}, &app.Error{Status: 426, Message: "请先更新 SSH 节点程序，再开启共享"}
	}
	if status.AccessLevel != p.AccessAdmin || status.ReadOnlyFS {
		return p.ClientState{}, os.ErrPermission
	}
	return st, nil
}

func (q *peerRequest) sharingAccount(ctx context.Context) string {
	h := q.host
	g := q.actor.lan
	if g == nil || g.Via != "" || g.HubID != h.App.Store.DeviceID || g.SpaceID != g.HubID || q.actor.draining {
		return ""
	}
	policy, err := h.peerPolicy(ctx, q.actor)
	if err != nil || policy.level != p.AccessAdmin || policy.readOnly {
		return ""
	}
	account := h.sharingAccount(ctx)
	if account == "" {
		return ""
	}
	var ok bool
	err = h.App.Store.ReadDB().QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM remote_trusted_controllers WHERE hub=? AND space=? AND controller=? AND pub=? AND cloud_account_id=? AND (expires_at=0 OR expires_at>?))`, g.HubID, g.SpaceID, g.Controller.ID, g.Controller.PublicKey, account, time.Now().Unix()).Scan(&ok)
	if err != nil || !ok {
		return ""
	}
	return account
}

func (q *peerRequest) sshShares(_ http.ResponseWriter, r *http.Request) (any, error) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	account := q.sharingAccount(ctx)
	if account == "" {
		return nil, os.ErrPermission
	}
	configs, err := q.host.sshPeerConfigsForAccount(ctx, account)
	if err != nil {
		return nil, err
	}
	out := []p.SSHShare{}
	body, _ := json.Marshal(q.actor.lan.Controller)
	for _, cfg := range configs {
		if !cfg.Shared || cfg.NodeID == q.actor.device {
			continue
		}
		entry := p.SSHShare{NodeID: cfg.NodeID, Name: cfg.Name, Platform: cfg.Platform}
		target, err := q.host.sshTarget(cfg.NodeID)
		if errors.Is(err, os.ErrPermission) {
			continue
		}
		if err == nil {
			resp, err := q.host.lanClient.OpenPeer(ctx, target, cfg.NodeID, "POST", "/peer/v1/ssh-ingress/grant", body, nil)
			if err == nil {
				if resp.StatusCode == http.StatusOK {
					_ = json.NewDecoder(io.LimitReader(resp.Body, 8192)).Decode(&entry.Grant)
				}
				resp.Body.Close()
				if resp.StatusCode == 401 || resp.StatusCode == 403 || resp.StatusCode == 404 {
					continue
				}
			}
		}
		out = append(out, entry)
	}
	return out, nil
}

func (q *peerRequest) connectSSHShare(w http.ResponseWriter, r *http.Request) (any, error) {
	ctx := r.Context()
	id := r.PathValue("id")
	allowed := func() bool {
		account := q.sharingAccount(ctx)
		var ok bool
		return account != "" && q.host.App.Store.ReadDB().QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM remote_ssh_shares WHERE node_id=? AND account_id=?)", id, account).Scan(&ok) == nil && ok
	}
	if r.Header.Get("Origin") != "" || !allowed() {
		return nil, os.ErrPermission
	}
	st, err := q.host.sshTarget(id)
	if err != nil {
		return nil, err
	}
	up, err := q.host.lanClient.OpenSSHStream(ctx, st, "ssh-ingress/"+q.actor.device)
	if err != nil {
		return nil, &app.Error{Status: 503, Message: "SSH 节点暂时不可用"}
	}
	defer up.Close()
	down, err := acceptSSHStream(w, r)
	if err != nil {
		return nil, nil
	}
	defer down.Close()
	done := make(chan struct{}, 2)
	go func() { _, _ = io.Copy(up, down); done <- struct{}{} }()
	go func() { _, _ = io.Copy(down, up); done <- struct{}{} }()
	watchSSHAccess(ctx, q.host.ctx, done, allowed)
	return nil, nil
}

func acceptSSHStream(w http.ResponseWriter, r *http.Request) (net.Conn, error) {
	clearPeerSocketDeadlines(w)
	ws, err := websocket.Accept(w, r, nil)
	if err != nil {
		return nil, err
	}
	return websocket.NetConn(r.Context(), ws, websocket.MessageBinary), nil
}

func watchSSHAccess(ctx, host context.Context, done <-chan struct{}, allowed func() bool) {
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-host.Done():
			return
		case <-done:
			return
		case <-ticker.C:
			if !allowed() {
				return
			}
		}
	}
}

// On the SSH host, only a directly trusted administrator may sponsor another
// controller. The grant does not add a trusted controller or permit LAN login.
func (q *peerRequest) maySponsor(ctx context.Context) bool {
	g := q.actor.lan
	if g == nil || g.Via != "" || g.HubID != q.host.App.Store.DeviceID || g.SpaceID != g.HubID || q.actor.draining {
		return false
	}
	policy, err := q.host.peerPolicy(ctx, q.actor)
	return err == nil && policy.level == p.AccessAdmin && !policy.readOnly
}

func (q *peerRequest) issueSSHGrant(_ http.ResponseWriter, r *http.Request) (any, error) {
	if !q.maySponsor(r.Context()) {
		return nil, os.ErrPermission
	}
	var controller p.Identity
	if json.NewDecoder(io.LimitReader(r.Body, 1024)).Decode(&controller) != nil || uuid.Validate(controller.ID) != nil || len(controller.PublicKey) != ed25519.PublicKeySize || controller.ID == q.actor.device || controller.ID == q.host.App.Store.DeviceID {
		return nil, os.ErrPermission
	}
	var key []byte
	if err := q.host.App.Store.ReadDB().QueryRowContext(r.Context(), "SELECT key FROM remote_identity WHERE singleton=1").Scan(&key); err != nil || len(key) != ed25519.PrivateKeySize {
		return nil, os.ErrPermission
	}
	g := *q.actor.lan
	g.Controller, g.Via, g.Expires = controller, q.actor.device, 0
	return p.IssueGrant(g, ed25519.PrivateKey(key)), nil
}

type ingressKey struct{}
type sshIngressIdentity struct {
	gateway    peerActor
	controller string
}

// The inner TLS server is reachable only on this authenticated stream. It
// never binds a TCP port and accepts only the named controller's signed grant.
func (q *peerRequest) sshIngress(w http.ResponseWriter, r *http.Request) (any, error) {
	ctx := r.Context()
	id := r.PathValue("id")
	if r.Header.Get("Origin") != "" || uuid.Validate(id) != nil || !q.maySponsor(ctx) {
		return nil, os.ErrPermission
	}
	cfg, err := q.host.hostTLSConfig()
	if err != nil {
		return nil, err
	}
	conn, err := acceptSSHStream(w, r)
	if err != nil {
		return nil, nil
	}
	defer conn.Close()
	// net/http temporarily interrupts pending reads during WebSocket hijack.
	// websocket.NetConn permanently cancels the read on deadline, so give
	// the inner HTTP server a connection with resettable deadlines.
	server, wire := net.Pipe()
	defer server.Close()
	defer wire.Close()
	ln := newSingleConnListener(server)
	go func() { defer ln.Close(); _, _ = io.Copy(conn, wire) }()
	go func() { defer ln.Close(); _, _ = io.Copy(wire, conn) }()
	defer ln.Close()
	inner := context.WithValue(ctx, ingressKey{}, sshIngressIdentity{q.actor, id})
	srv := &http.Server{Handler: http.HandlerFunc(q.host.ServeLAN), TLSConfig: cfg, BaseContext: func(net.Listener) context.Context { return inner }, ReadHeaderTimeout: 8 * time.Second, IdleTimeout: 90 * time.Second, MaxHeaderBytes: 16 << 10}
	go func() { defer ln.Close(); _ = srv.ServeTLS(ln, "", "") }()
	watchSSHAccess(ctx, q.host.ctx, ln.done, func() bool { return q.maySponsor(ctx) })
	return nil, nil
}

func authorizedIngress(ctx context.Context, g p.Grant) (peerActor, bool) {
	v, ok := ctx.Value(ingressKey{}).(sshIngressIdentity)
	a := v.gateway
	return a, ok && a.lan != nil && a.lan.Via == "" && g.Via != "" && g.Via == a.device && g.Controller.ID == v.controller && g.Policy == a.lan.Policy && g.HubID == a.lan.HubID && g.SpaceID == a.lan.SpaceID
}
