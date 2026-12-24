package remote

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"lever/internal/store"
	"net/http"
	"os"
	"runtime"
	"slices"
	"strings"
	"time"

	"lever/internal/analytics"
	"lever/internal/app"
	"lever/internal/bonjour"
	"lever/internal/cloudclient"
	"lever/internal/device"
	"lever/internal/model"
	"lever/internal/relay"
	p "lever/internal/remoteproto"
)

type Management struct {
	AccessLevel     p.AccessLevel     `json:"accessLevel,omitempty"`
	ReadOnlyFS      *bool             `json:"readOnlyFs,omitempty"`
	RequireApproval *bool             `json:"requireApproval,omitempty"`
	Operation       string            `json:"operation,omitempty"`
	ControllerID    string            `json:"controllerId,omitempty"`
	Name            string            `json:"name,omitempty"`
	Enabled         bool              `json:"enabled,omitempty"`
	Action          string            `json:"action"`
	Scope           model.SharedScope `json:"scope"`
	Pair            PairConfig        `json:"pair,omitempty"`
	AgentID         string            `json:"agentId,omitempty"`
	ID              string            `json:"id,omitempty"`
	Method          string            `json:"method,omitempty"`
	Path            string            `json:"path,omitempty"`
	Body            json.RawMessage   `json:"body,omitempty"`
	SSH              *SSHAddConfig     `json:"ssh,omitempty"`
	Transport        string            `json:"transport,omitempty"`
	RelayAddress     string            `json:"relayAddress,omitempty"`
	SSHHost          string            `json:"sshHost,omitempty"`
	RemoteBin        string            `json:"remoteBin,omitempty"`
	Rebuild          bool              `json:"rebuild,omitempty"`
	BinaryPath       string            `json:"binaryPath,omitempty"`
	BrowseRoots      []string          `json:"browseRoots,omitempty"`
	AddDefaultRoots  bool              `json:"addDefaultRoots,omitempty"`
	IssueTicket      bool              `json:"issueTicket,omitempty"`
	DirectLAN        bool              `json:"directLan,omitempty"`
	DisableDirectLAN bool              `json:"disableDirectLan,omitempty"`
	ExposeAll        *bool             `json:"exposeAll,omitempty"`
	Relay           *RelayConfig      `json:"relay,omitempty"`
	Cloud           *CloudManageInput `json:"cloud,omitempty"`
}

// CloudManageInput carries parameters for Lever Cloud and standalone Relay management actions.
type CloudManageInput struct {
	ControlPlaneURL string                     `json:"controlPlaneUrl,omitempty"`
	Email           string                     `json:"email,omitempty"`
	Code            string                     `json:"code,omitempty"`
	Provider        string                     `json:"provider,omitempty"`
	ClientType      string                     `json:"clientType,omitempty"`
	Intent          string                     `json:"intent,omitempty"`
	LoginID         string                     `json:"loginId,omitempty"`
	ChallengeID     string                     `json:"challengeId,omitempty"`
	InviteID        string                     `json:"inviteId,omitempty"`
	PollSecret      string                     `json:"pollSecret,omitempty"`
	CodeVerifier    string                     `json:"codeVerifier,omitempty"`
	DeviceName      string                     `json:"deviceName,omitempty"`
	Draining        *bool                      `json:"draining,omitempty"`
	Role            string                     `json:"role,omitempty"`
	TargetDeviceID  string                     `json:"targetDeviceId,omitempty"`
	TargetHostPub   []byte                     `json:"targetHostPub,omitempty"`
	QRLink          string                     `json:"qrLink,omitempty"`
	ExpiresAt       int64                      `json:"expiresAt,omitempty"`
	Persistent      bool                       `json:"persistent,omitempty"`
	PreferredRegion string                     `json:"preferredRegion,omitempty"`
	CustomRelayURL  string                     `json:"customRelayUrl,omitempty"`
	RelayTLSPin     string                     `json:"relayTlsPin,omitempty"`
	Plan            string                     `json:"plan,omitempty"`
	ReferralCode    string                     `json:"referralCode,omitempty"`
	SuccessURL      string                     `json:"successUrl,omitempty"`
	CancelURL       string                     `json:"cancelUrl,omitempty"`
	ReturnURL       string                     `json:"returnUrl,omitempty"`
	DisplayName     *string                    `json:"displayName,omitempty"`
	AvatarSet       bool                       `json:"avatarSet,omitempty"`
	Avatar          *cloudclient.AccountAvatar `json:"avatar,omitempty"`
	SessionID       string                     `json:"sessionId,omitempty"`
	Scope           string                     `json:"scope,omitempty"`      // "summary" | "security" | "full"
	CachedOnly      bool                       `json:"cachedOnly,omitempty"` // return local cached snapshot immediately
}

func (h *Host) Paired() bool {
	var paired bool
	_ = h.App.Store.DB.QueryRow(`SELECT EXISTS(SELECT 1 FROM remote_memberships WHERE origin<>'' OR lan=1)
		OR EXISTS(SELECT 1 FROM remote_trusted_controllers)
		OR EXISTS(SELECT 1 FROM remote_peers)
		OR EXISTS(SELECT 1 FROM settings WHERE key='remote_cloud_config' AND coalesce(json_extract(value,'$.enabled'),0)=1 AND (coalesce(json_extract(value,'$.hasSession'),0)=1 OR coalesce(json_extract(value,'$.accessToken'),'')<>''))
		OR EXISTS(SELECT 1 FROM settings WHERE key='remote_relay_config' AND coalesce(json_extract(value,'$.enabled'),0)=1 AND coalesce(json_extract(value,'$.endpoint'),'')<>'')`).Scan(&paired)
	return paired
}
func (h *Host) Manage(ctx context.Context, in Management) (any, error) {
	switch in.Action {
	case "discover_peers":
		peers, err := bonjour.BrowsePeers(ctx)
		return slices.DeleteFunc(peers, func(peer bonjour.PeerHint) bool { return peer.ID == h.App.Store.DeviceID }), err
	case "probe_peer":
		if in.ID != "" {
			var err error
			in.Path, err = bonjour.Discover(ctx, in.ID)
			if err != nil {
				return nil, err
			}
		}
		id, err := p.ProbeLANIdentity(ctx, strings.TrimSpace(in.Path))
		if err != nil {
			return nil, err
		}
		if in.ID != "" && in.ID != id.ID {
			return nil, errors.New("discovered device identity changed")
		}
		return map[string]any{
			"address":     in.Path,
			"id":          id.ID,
			"name":        id.Name,
			"platform":    id.Platform,
			"keyTag":      p.LANKeyTag(id.PublicKey),
			"fingerprint": p.Fingerprint(id.PublicKey),
			"link":        p.DirectPairLink(in.Path, id.ID, id.PublicKey, "confirm", id.Name),
		}, nil
	case "browse_roots":
		return h.browseRoots(ctx)
	case "add_browse_root", "remove_browse_root":
		h.configMu.Lock()
		defer h.configMu.Unlock()
		if in.Action == "add_browse_root" {
			return h.addBrowseRoot(ctx, in.Path)
		}
		err := h.App.Store.Write(ctx, func(tx *sql.Tx) error {
			res, err := tx.ExecContext(ctx, "DELETE FROM remote_browse_roots WHERE id=?", in.ID)
			if err != nil {
				return err
			}
			if n, _ := res.RowsAffected(); n > 0 {
				return store.Event(tx, model.Event{Type: "peer-visibility"})
			}
			return nil
		})
		return true, err
	case "local_only":
		table := ""
		switch in.Operation {
		case "agent":
			table = "agents"
		case "chat":
			table = "chats"
		default:
			return nil, errors.New("select an Agent or Chat")
		}
		err := h.App.Store.Write(ctx, func(tx *sql.Tx) error {
			result, err := tx.Exec("UPDATE "+table+" SET data=json_set(data,'$.localOnly',json(?)) WHERE id=?", store.JSON(in.Enabled), in.ID)
			if err != nil {
				return err
			}
			if n, _ := result.RowsAffected(); n != 1 {
				return sql.ErrNoRows
			}
			if _, err = tx.Exec("UPDATE remote_memberships SET epoch=?", p.NewID()); err != nil {
				return err
			}
			if table == "agents" {
				if err := store.Event(tx, model.Event{Type: "agents"}); err != nil {
					return err
				}
			} else {
				if err := store.Event(tx, model.Event{Type: "chats", ChatID: in.ID}); err != nil {
					return err
				}
			}
			return store.Event(tx, model.Event{Type: "peer-visibility"})
		})
		if err == nil {
			h.invalidateAllPeerRealtime(false)
			h.notifyHubPolicyAll("")
		}
		return true, err
	case "diagnostics":
		bindings, err := h.Bindings(ctx)
		return map[string]any{"nodeId": h.App.Store.DeviceID, "bindings": bindings, "nodes": h.NodeStatus()}, err
	case "ssh_test":
		host := strings.TrimSpace(in.SSHHost)
		remoteBin := strings.TrimSpace(in.RemoteBin)
		if in.SSH != nil {
			if host == "" {
				host = in.SSH.SSHHost
			}
			if remoteBin == "" {
				remoteBin = in.SSH.RemoteBin
			}
		}
		return h.ProbeSSH(ctx, host, remoteBin)
	case "ssh_add":
		var cfg SSHAddConfig
		if in.SSH != nil {
			cfg = *in.SSH
		} else {
			cfg = SSHAddConfig{
				SSHHost:       in.SSHHost,
				Name:          in.Name,
				RemoteBin:     in.RemoteBin,
				Access:        in.AccessLevel,
				RebuildBinary: in.Rebuild,
				BinaryPath:    in.BinaryPath,
				BrowseRoots:   in.BrowseRoots,
			}
		}
		return h.AddSSHHost(ctx, cfg)
	case "ssh_share":
		return true, h.setSSHSharing(ctx, in.ID, in.Enabled)
	case "ssh_list":
		return h.sshPeerConfigs(ctx)
	case "relay_deploy":
		return h.deployRelay(ctx, in.SSHHost, in.RelayAddress)
	case "relay_invite":
		return h.relayInvitation(ctx)
	case "ssh_deploy":
		return h.RedeploySSHHost(ctx, in.ID, in.Rebuild, in.BinaryPath)
	case "ssh_upgrade_transport":
		return h.UpgradeSSHHostTransport(ctx, in.ID, in.Transport)
	case "ssh_wake":
		return h.WakeSSHHost(ctx, in.ID)
	case "ssh_reconnect", "peer_reconnect":
		if strings.TrimSpace(in.ID) == "" {
			return nil, errors.New("select a remote host")
		}
		if h.sshPool != nil {
			h.sshPool.Reset(in.ID)
		}
		relay.ResetTransportHints()
		h.lanClient.ResetIdle()
		if h.relayCloud != nil {
			h.relayCloud.invalidateConnectLease(in.ID)
		}
		h.wakeNode(in.ID)
		h.reload()
		return true, nil
	case "system_resume":
		h.HandleSystemResume()
		return map[string]any{"ok": true}, nil
	case "relay_status", "relay_save", "relay_enroll", "relay_disconnect", "relay_pair",
		"cloud_status", "cloud_providers", "cloud_reconnect", "cloud_email_start", "cloud_email_verify",
		"cloud_oauth_start", "cloud_oauth_poll", "cloud_identities", "cloud_unlink_identity",
		"cloud_register", "cloud_reset_root", "cloud_recover_root",
		"cloud_qr_login_start", "cloud_qr_login_poll",
		"cloud_invite_start", "cloud_invite_poll", "cloud_invite_cancel", "cloud_invite_join",
		"cloud_devices", "cloud_endorse", "cloud_approve_web_qr", "cloud_approve_qr", "cloud_revoke_device",
		"cloud_update_device", "cloud_update_settings", "cloud_sync", "cloud_logout", "cloud_delete_account",
		"cloud_update_profile", "cloud_email_change_start", "cloud_email_change_confirm",
		"cloud_reauth_email_start", "cloud_reauth_email_verify",
		"cloud_sessions", "cloud_revoke_session", "cloud_revoke_other_sessions",
		"cloud_checkout", "cloud_portal",
		"cloud_referrals", "cloud_referral_claim":
		return h.manageRelayCloud(ctx, in)
	case "bootstrap":
		return h.bootstrapLocalNode(ctx, in)
	case "peers":
		return store.List[map[string]any](ctx, h.App.Store.DB, "SELECT json_object('nodeId',node_id,'name',name,'platform',platform,'address',address) FROM remote_peers ORDER BY name,node_id")
	case "forget_peer":
		if in.ID == "" {
			return nil, errors.New("select a paired peer")
		}
		key, peers, err := h.directPeerLookup(ctx)
		if err != nil {
			return nil, err
		}
		var matched bool
		for _, peer := range peers {
			if peer.Membership.Hub.ID == in.ID {
				matched = true
				peer.Key = key
				short, cancel := context.WithTimeout(ctx, 5*time.Second)
				_ = h.lanClient.UnpairDirect(short, peer, in.ID)
				cancel()
				h.lanClient.Forget(peer)
				break
			}
		}
		if !matched {
			return nil, sql.ErrNoRows
		}
		err = h.App.Store.Write(ctx, func(tx *sql.Tx) error {
			if _, err := tx.Exec("DELETE FROM remote_trusted_controllers WHERE hub=? AND space=? AND controller=?", h.App.Store.DeviceID, h.App.Store.DeviceID, in.ID); err != nil {
				return err
			}
			if _, err := tx.Exec("DELETE FROM remote_pending_controllers WHERE hub=? AND space=? AND controller=?", h.App.Store.DeviceID, h.App.Store.DeviceID, in.ID); err != nil {
				return err
			}
			_, err := tx.Exec("DELETE FROM remote_peers WHERE node_id=?", in.ID)
			return err
		})
		if err != nil {
			return nil, err
		}
		h.nodesMu.Lock()
		if n := h.nodes[in.ID]; n != nil {
			n.cancel()
			delete(h.nodes, in.ID)
		}
		h.nodesMu.Unlock()
		if h.sshPool != nil {
			h.sshPool.Reset(in.ID)
		}
		h.disconnectPeerRealtime(h.App.Store.DeviceID, h.App.Store.DeviceID, in.ID)
		h.reload()
		return true, nil
	case "status":
		return h.Bindings(ctx)
	case "local_info":
		hostName, _ := os.Hostname()
		if hostName == "" {
			hostName = "Lever"
		}
		h.mu.Lock()
		lanAddr, lanAddrs, lanError := h.lanAddr, slices.Clone(h.lanAddrs), h.lanError
		h.mu.Unlock()
		return map[string]any{
			"deviceId":       h.App.Store.DeviceID,
			"hostName":       hostName,
			"platform":       runtime.GOOS,
			"login":          h.cachedLoginEnabled(),
			"loginSupported": runtime.GOOS == "darwin" || runtime.GOOS == "windows",
			"lanAddr":        lanAddr,
			"lanAddrs":       lanAddrs,
			"lanAddrLink":    p.DirectAddrLink(lanAddr, h.App.Store.DeviceID, hostName),
			"lanError":       lanError,
			"policy":         readLocalPolicy(ctx, h.App.Store.DB),
		}, nil
	case "login_status":
		return map[string]any{
			"login":          h.refreshLoginEnabled(),
			"loginSupported": runtime.GOOS == "darwin" || runtime.GOOS == "windows",
		}, nil
	case "login":
		err := device.SetLogin(h.App.Store.Dir, in.Enabled)
		if err == nil {
			h.loginMu.Lock()
			h.loginEnabled = in.Enabled
			h.loginKnown = true
			h.loginMu.Unlock()
		} else {
			h.refreshLoginEnabled()
		}
		return true, err
	case "lan_ticket":
		h.configMu.Lock()
		defer h.configMu.Unlock()
		return h.IssueLANTicket(ctx)
	case "pair":
		params, direct, err := p.ParseDirectPairLink(in.Pair.Link)
		if err != nil {
			return nil, err
		}
		var wasLAN bool
		_ = h.App.Store.DB.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM remote_memberships WHERE lan=1)").Scan(&wasLAN)
		if direct && params.Reciprocal && in.Pair.Role == p.Workstation && !in.Pair.NoControl {
			if err = p.ResolveDirectPair(ctx, &params); err != nil {
				return nil, err
			}
			if params.HostID == h.App.Store.DeviceID {
				return nil, errors.New("cannot pair this device with itself")
			}
			in.Pair.Link = p.DirectPairLink(params.LANAddr, params.HostID, params.HostPub, params.Code, params.HostName)
			in.Pair.reciprocal, err = h.returnGrant(ctx, p.Identity{ID: params.HostID, PublicKey: params.HostPub})
			if err != nil {
				return nil, err
			}
		}
		v, err := PairStore(ctx, h.App.Store, in.Pair)
		if err != nil && !wasLAN && in.Pair.reciprocal != nil {
			_, _ = h.App.Store.DB.ExecContext(ctx, "UPDATE remote_memberships SET lan=0 WHERE hub=? AND space=?", h.App.Store.DeviceID, h.App.Store.DeviceID)
			_, _ = h.syncLAN(false)
		}
		h.reload()
		if err == nil {
			h.App.RecordAnalyticsAction(analytics.ActionDevicePairedLAN)
		}
		return v, err
	}
	if in.Scope.HubID == "" || in.Scope.SpaceID == "" {
		bindings, err := h.bindings(ctx, false)
		if err != nil {
			return nil, err
		}
		switch in.Action {
		case "access", "lan", "expose_all", "expose", "hide", "allow_delegation":
			var chosen *Binding
			for i := range bindings {
				if bindings[i].Role.Executes() && (chosen == nil || bindings[i].Direct) {
					chosen = &bindings[i]
				}
			}
			if chosen != nil {
				in.Scope = chosen.SharedScope
			} else if len(bindings) == 0 {
				scope, _, err := h.ensureDirectScope(ctx, in.Action == "lan" && in.Enabled)
				if err != nil {
					return nil, err
				}
				in.Scope = scope
			} else {
				in.Scope = bindings[0].SharedScope
			}
		default:
			if len(bindings) == 1 {
				in.Scope = bindings[0].SharedScope
			} else if in.ControllerID != "" {
				for _, b := range bindings {
					var match bool
					_ = h.App.Store.DB.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM remote_trusted_controllers WHERE hub=?1 AND space=?2 AND controller=?3)
						OR EXISTS(SELECT 1 FROM remote_pending_controllers WHERE hub=?1 AND space=?2 AND controller=?3)`,
						b.HubID, b.SpaceID, in.ControllerID).Scan(&match)
					if match {
						in.Scope = b.SharedScope
						break
					}
				}
			}
			if in.Scope.HubID == "" || in.Scope.SpaceID == "" {
				scope, _, err := h.ensureDirectScope(ctx, false)
				if err != nil {
					return nil, err
				}
				in.Scope = scope
			}
		}
	}
	st, err := stateFor(ctx, h.App.Store, in.Scope)
	if err != nil {
		return nil, err
	}
	isPersonal := st.Origin == "" || st.Membership.SpaceKind == "personal"
	const personalExecCond = `(origin='' OR coalesce(json_extract(credential,'$.spaceKind'),'personal')='personal') AND json_extract(credential,'$.role') IN ('workstation','executor')`
	switch in.Action {
	case "access":
		if !st.Membership.Role.Executes() {
			return nil, errors.New("executor role required")
		}
		if in.AccessLevel != "" && !in.AccessLevel.Allows(p.AccessChat) {
			return nil, errors.New("invalid access level")
		}
		h.configMu.Lock()
		defer h.configMu.Unlock()
		if in.RequireApproval != nil && !*in.RequireApproval && st.Origin != "" && st.Membership.SpaceKind != "personal" {
			return nil, errors.New("automatic trust requires a personal space")
		}
		if !isPersonal {
			err := h.App.Store.Write(ctx, func(tx *sql.Tx) error {
				if _, err := tx.Exec(`INSERT INTO remote_access(hub,space,level,read_only,confirm)
					VALUES(?,?,coalesce(nullif(?,''),'workspace'),coalesce(?,0),coalesce(?,1))
					ON CONFLICT(hub,space) DO UPDATE SET level=coalesce(nullif(?,''),level),read_only=coalesce(?,read_only),confirm=coalesce(?,confirm)`,
					in.Scope.HubID, in.Scope.SpaceID, in.AccessLevel, in.ReadOnlyFS, in.RequireApproval, in.AccessLevel, in.ReadOnlyFS, in.RequireApproval); err != nil {
					return err
				}
				return store.Event(tx, model.Event{Type: "peer-visibility"})
			})
			if err == nil {
				h.invalidatePeerRealtimeScope(in.Scope, false)
				h.notifyHubPolicy(in.Scope, "")
			}
			return true, err
		}
		err = h.App.Store.Write(ctx, func(tx *sql.Tx) error {
			if _, err := tx.Exec(`INSERT INTO remote_access(hub,space,level,read_only,confirm)
				SELECT m.hub,m.space,coalesce(nullif(?1,''),'workspace'),coalesce(?2,0),CASE WHEN m.origin='' THEN 0 ELSE coalesce(?3,0) END
				FROM remote_memberships m WHERE `+personalExecCond+`
				ON CONFLICT(hub,space) DO UPDATE SET
					level=coalesce(nullif(?1,''),remote_access.level),
					read_only=coalesce(?2,remote_access.read_only),
					confirm=CASE WHEN (SELECT origin FROM remote_memberships WHERE hub=remote_access.hub AND space=remote_access.space)='' THEN 0 ELSE coalesce(?3,remote_access.confirm) END`,
				in.AccessLevel, in.ReadOnlyFS, in.RequireApproval); err != nil {
				return err
			}
			return store.Event(tx, model.Event{Type: "peer-visibility"})
		})
		if err == nil {
			h.invalidateAllPeerRealtime(false)
			h.notifyHubPolicyAll("")
		}
		return true, err
	case "pending_controllers", "discard_controller", "trust", "untrust", "rename_trusted", "trusted":
		return h.manageController(ctx, st, in)
	case "allow_delegation":
		if !st.Membership.Role.Executes() {
			return nil, errors.New("device has no executor role")
		}
		h.configMu.Lock()
		defer h.configMu.Unlock()
		err = h.App.Store.Write(ctx, func(tx *sql.Tx) error {
			if isPersonal {
				if _, err := tx.Exec("UPDATE remote_memberships SET allow_delegation=? WHERE "+personalExecCond, in.Enabled); err != nil {
					return err
				}
			} else {
				if _, err := tx.Exec("UPDATE remote_memberships SET allow_delegation=? WHERE hub=? AND space=?", in.Enabled, in.Scope.HubID, in.Scope.SpaceID); err != nil {
					return err
				}
			}
			return store.Event(tx, model.Event{Type: "peer-visibility"})
		})
		if err == nil {
			if isPersonal {
				h.invalidateAllPeerRealtime(false)
				h.notifyHubPolicyAll("")
			} else {
				h.invalidatePeerRealtimeScope(in.Scope, false)
				h.notifyHubPolicy(in.Scope, "")
			}
		}
		return true, err
	case "expose_all":
		if !st.Membership.Role.Executes() {
			return nil, errors.New("device has no executor role")
		}
		h.configMu.Lock()
		defer h.configMu.Unlock()
		err = h.App.Store.Write(ctx, func(tx *sql.Tx) error {
			if in.Enabled {
				res, err := tx.Exec("UPDATE agents SET data=json_remove(data,'$.localOnly') WHERE coalesce(json_extract(data,'$.archived'),0)=0 AND coalesce(json_extract(data,'$.localOnly'),0)!=0")
				if err != nil {
					return err
				}
				if n, _ := res.RowsAffected(); n > 0 {
					if err := store.Event(tx, model.Event{Type: "agents"}); err != nil {
						return err
					}
				}
			}
			if isPersonal {
				if _, err := tx.Exec("UPDATE remote_memberships SET expose_all=? WHERE "+personalExecCond, in.Enabled); err != nil {
					return err
				}
			} else {
				if _, err := tx.Exec("UPDATE remote_memberships SET expose_all=? WHERE hub=? AND space=?", in.Enabled, in.Scope.HubID, in.Scope.SpaceID); err != nil {
					return err
				}
			}
			return store.Event(tx, model.Event{Type: "peer-visibility"})
		})
		if err == nil {
			if isPersonal {
				h.invalidateAllPeerRealtime(false)
				h.notifyHubPolicyAll("")
			} else {
				h.invalidatePeerRealtimeScope(in.Scope, false)
				h.notifyHubPolicy(in.Scope, "")
			}
		}
		return true, err
	case "expose", "hide":
		if !st.Membership.Role.Executes() {
			return nil, errors.New("device has no executor role")
		}
		h.configMu.Lock()
		defer h.configMu.Unlock()
		err = h.App.Store.Write(ctx, func(tx *sql.Tx) error {
			if in.Action == "hide" {
				if isPersonal {
					if _, err := tx.Exec("DELETE FROM hub_exposed_agents WHERE agent_id=? AND EXISTS(SELECT 1 FROM remote_memberships m WHERE m.hub=hub_exposed_agents.hub AND m.space=hub_exposed_agents.space AND "+personalExecCond+")", in.AgentID); err != nil {
						return err
					}
				} else {
					if _, err := tx.Exec("DELETE FROM hub_exposed_agents WHERE hub=? AND space=? AND agent_id=?", in.Scope.HubID, in.Scope.SpaceID, in.AgentID); err != nil {
						return err
					}
				}
				return store.Event(tx, model.Event{Type: "peer-visibility"})
			}
			var id string
			if err := tx.QueryRow("SELECT id FROM agents WHERE id=? AND coalesce(json_extract(data,'$.archived'),0)=0", in.AgentID).Scan(&id); err != nil {
				return err
			}
			res, err := tx.Exec("UPDATE agents SET data=json_remove(data,'$.localOnly') WHERE id=? AND coalesce(json_extract(data,'$.localOnly'),0)!=0", id)
			if err != nil {
				return err
			}
			if n, _ := res.RowsAffected(); n > 0 {
				if err := store.Event(tx, model.Event{Type: "agents"}); err != nil {
					return err
				}
			}
			if isPersonal {
				if _, err := tx.Exec("INSERT OR IGNORE INTO hub_exposed_agents SELECT hub,space,? FROM remote_memberships WHERE "+personalExecCond, id); err != nil {
					return err
				}
			} else {
				if _, err := tx.Exec("INSERT OR IGNORE INTO hub_exposed_agents VALUES(?,?,?)", in.Scope.HubID, in.Scope.SpaceID, id); err != nil {
					return err
				}
			}
			return store.Event(tx, model.Event{Type: "peer-visibility"})
		})
		if err == nil {
			if isPersonal {
				h.invalidateAllPeerRealtime(false)
				h.notifyHubPolicyAll("")
			} else {
				h.invalidatePeerRealtimeScope(in.Scope, false)
				h.notifyHubPolicy(in.Scope, "")
			}
		}
		return true, err
	case "lan":
		if !st.Membership.Role.Executes() {
			return nil, errors.New("executor role required")
		}
		if isPersonal {
			if in.Enabled {
				_, _, _ = h.ensureDirectScope(ctx, true)
			}
			_, err = h.App.Store.DB.ExecContext(ctx, "UPDATE remote_memberships SET lan=? WHERE "+personalExecCond, in.Enabled)
		} else {
			_, err = h.App.Store.DB.ExecContext(ctx, "UPDATE remote_memberships SET lan=? WHERE hub=? AND space=?", in.Enabled, in.Scope.HubID, in.Scope.SpaceID)
		}
		if err == nil {
			if in.Enabled {
				_, _ = h.syncLAN(true)
			} else if isPersonal {
				h.invalidateAllPeerRealtime(true)
			} else {
				h.invalidatePeerRealtimeScope(in.Scope, true)
			}
		}
		h.reload()
		return true, err
	case "inbox":
		if !st.Membership.Role.Executes() {
			return nil, errors.New("executor role required")
		}
		return store.List[p.InboxItem](ctx, h.App.Store.DB, `SELECT json_object('intent',json(intent),'receipt',json(receipt)) FROM peer_delegation_reviews WHERE hub=? AND space=? AND json_extract(receipt,'$.status')='pending'`, in.Scope.HubID, in.Scope.SpaceID)
	case "accept", "decline":
		h.configMu.Lock()
		defer h.configMu.Unlock()
		result, ok, err := h.reviewPeerDelegation(ctx, st, in)
		if !ok {
			return nil, sql.ErrNoRows
		}
		return result, err
	default:
		return nil, errors.New("unknown device management action")
	}
}
func (h *Host) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		var in Management
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
		d.DisallowUnknownFields()
		if err := d.Decode(&in); err != nil {
			http.Error(w, "invalid management request", 400)
			return
		}
		result, err := h.Manage(r.Context(), in)
		if err != nil {
			code := 400
			var e *p.HTTPError
			var ae *app.Error
			var ce *cloudclient.APIError
			if errors.As(err, &ae) {
				code = ae.Status
			}
			if errors.As(err, &e) {
				code = e.Status
			}
			payload := map[string]string{"error": err.Error()}
			if errors.As(err, &ce) {
				if ce.Status >= 400 && ce.Status < 600 {
					code = ce.Status
				}
				if ce.Code != "" {
					payload["code"] = ce.Code
				}
			}
			w.WriteHeader(code)
			json.NewEncoder(w).Encode(payload)
			return
		}
		json.NewEncoder(w).Encode(result)
	})
}
