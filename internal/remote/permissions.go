package remote

import (
	"context"
	"crypto/ed25519"
	"database/sql"
	"errors"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
	"lever/internal/model"
	p "lever/internal/remoteproto"
	"lever/internal/store"
)

type trustedController struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func (h *Host) manageController(ctx context.Context, st p.ClientState, in Management) (any, error) {
	m := st.Membership
	if !m.Role.Executes() {
		return nil, errors.New("executor role required")
	}
	if in.Action == "pending_controllers" {
		return store.List[trustedController](ctx, h.App.Store.DB, `SELECT json_object('id',controller,'name',name) FROM remote_pending_controllers WHERE hub=? AND space=? ORDER BY name,controller`, m.Hub.ID, m.SpaceID)
	}
	if in.Action == "trusted" {
		return store.List[trustedController](ctx, h.App.Store.DB, `SELECT json_object('id',controller,'name',name) FROM remote_trusted_controllers WHERE hub=? AND space=? ORDER BY name,controller`, m.Hub.ID, m.SpaceID)
	}
	if _, err := uuid.Parse(in.ControllerID); err != nil {
		return nil, errors.New("select a paired personal controller")
	}
	h.configMu.Lock()
	defer h.configMu.Unlock()
	args := []any{m.Hub.ID, m.SpaceID, in.ControllerID}
	switch in.Action {
	case "discard_controller":
		_, err := h.App.Store.DB.ExecContext(ctx, "DELETE FROM remote_pending_controllers WHERE hub=? AND space=? AND controller=?", args...)
		return true, err
	case "trust":
		if st.Origin == "" {
			return true, h.App.Store.Write(ctx, func(tx *sql.Tx) error {
				var pub []byte
				var name string
				if err := tx.QueryRow("SELECT pub,name FROM remote_pending_controllers WHERE hub=? AND space=? AND controller=?", args...).Scan(&pub, &name); err != nil {
					return err
				}
				if err := saveLANController(tx, in.Scope, p.Identity{ID: in.ControllerID, PublicKey: pub}, name, false); err != nil {
					return err
				}
				if err := approveReturnPeer(tx, in.Scope.HubID, in.Scope.SpaceID, in.ControllerID); err != nil {
					return err
				}
				_, err := tx.Exec("DELETE FROM remote_pending_controllers WHERE hub=? AND space=? AND controller=?", args...)
				return err
			})
		}
		var d p.Device
		if err := st.Do(ctx, "GET", st.SpacePath()+"/controllers/"+url.PathEscape(in.ControllerID), nil, &d); err != nil {
			return nil, err
		}
		if d.ID != in.ControllerID || len(d.PublicKey) != ed25519.PublicKeySize {
			return nil, errors.New("invalid personal controller")
		}
		res, err := h.App.Store.DB.ExecContext(ctx, "INSERT INTO remote_trusted_controllers VALUES(?,?,?,?,?) ON CONFLICT(hub,space,controller) DO UPDATE SET name=excluded.name WHERE pub=excluded.pub", m.Hub.ID, m.SpaceID, d.ID, d.PublicKey, d.Name)
		if err != nil {
			return nil, err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return nil, errors.New("controller identity changed; remove its prior trust first")
		}
		return true, nil
	case "untrust":
		if st.Origin == "" {
			if key, peers, perr := h.directPeerLookup(ctx); perr == nil {
				for _, peer := range peers {
					if peer.Membership.Hub.ID == in.ControllerID {
						peer.Key = key
						short, cancel := context.WithTimeout(ctx, 5*time.Second)
						_ = h.lanClient.UnpairDirect(short, peer, in.ControllerID)
						cancel()
						h.lanClient.Forget(peer)
						break
					}
				}
			}
		}
		err := h.App.Store.Write(ctx, func(tx *sql.Tx) error {
			if _, err := tx.Exec("DELETE FROM remote_trusted_controllers WHERE hub=? AND space=? AND controller=?", args...); err != nil {
				return err
			}
			if _, err := tx.Exec("DELETE FROM remote_pending_controllers WHERE hub=? AND space=? AND controller=?", args...); err != nil {
				return err
			}
			if st.Origin == "" {
				_, err := tx.Exec("DELETE FROM remote_peers WHERE node_id=?", in.ControllerID)
				return err
			}
			return nil
		})
		if err == nil {
			h.disconnectPeerRealtime(m.Hub.ID, m.SpaceID, in.ControllerID)
			h.notifyHubPolicy(model.SharedScope{HubID: m.Hub.ID, SpaceID: m.SpaceID}, in.ControllerID)
		}
		if err == nil && st.Origin == "" {
			h.nodesMu.Lock()
			if n := h.nodes[in.ControllerID]; n != nil {
				n.cancel()
				delete(h.nodes, in.ControllerID)
			}
			h.nodesMu.Unlock()
			h.reload()
		}
		return true, err
	case "rename_trusted":
		name := strings.TrimSpace(in.Name)
		if name == "" || len(name) > 80 {
			return nil, errors.New("invalid device name")
		}
		_, err := h.App.Store.DB.ExecContext(ctx, "UPDATE remote_trusted_controllers SET name=? WHERE hub=? AND space=? AND controller=?", name, m.Hub.ID, m.SpaceID, in.ControllerID)
		return true, err
	}
	return nil, errors.New("unknown controller setting")
}

func (h *Host) delegationPermitted(ctx context.Context, scope model.SharedScope, i p.Intent) (bool, error) {
	return h.delegationAllowed(ctx, scope, i, false)
}

func (h *Host) delegationAllowed(ctx context.Context, scope model.SharedScope, i p.Intent, reviewed bool) (bool, error) {
	if i.Private || i.OriginDeviceID == "" || i.ActorUserID == "" {
		return false, nil
	}
	var allowedMembership bool
	err := h.App.Store.DB.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM remote_memberships
		WHERE hub=? AND space=? AND (allow_delegation=1 OR ?)
		AND json_extract(credential,'$.userId')=?
		AND coalesce(nullif(json_extract(credential,'$.spaceKind'),''),'personal')='personal')`,
		scope.HubID, scope.SpaceID, reviewed, i.ActorUserID).Scan(&allowedMembership)
	if err != nil || !allowedMembership {
		return false, err
	}
	if i.Kind == "send" && i.ChatID == "" {
		if i.Delegation == nil || i.Delegation.DeviceID != i.OriginDeviceID {
			return false, nil
		}
		var ok bool
		err = h.App.Store.DB.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM agents a
			JOIN remote_memberships m ON m.hub=? AND m.space=?
			WHERE a.id=? AND coalesce(json_extract(a.data,'$.archived'),0)=0 AND coalesce(json_extract(a.data,'$.localOnly'),0)=0
			AND coalesce(json_extract(a.data,'$.profile.acceptDelegations'),1)=1
			AND (m.expose_all=1 OR EXISTS(SELECT 1 FROM hub_exposed_agents e WHERE e.hub=m.hub AND e.space=m.space AND e.agent_id=a.id)))`,
			scope.HubID, scope.SpaceID, i.AgentID).Scan(&ok)
		return ok, err
	}
	if i.ChatID == "" {
		return false, nil
	}
	switch i.Kind {
	case "send":
		if i.Delegation == nil || i.Delegation.DeviceID != i.OriginDeviceID {
			return false, nil
		}
	case "stop", "finish_waiting", "answer", "cancel_request_timeout", "allow_run":
	default:
		return false, nil
	}
	var ok bool
	switch i.Kind {
	case "send":
		if i.SessionID != "" {
			err = h.App.Store.DB.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM chats c
				JOIN sessions s ON s.chat_id=c.id AND s.id=?
				JOIN agents a ON a.id=c.agent_id
				JOIN remote_memberships m ON m.hub=? AND m.space=?
				WHERE c.id=? AND (json_type(c.data,'$.sharedScope') IS NULL OR (json_extract(c.data,'$.sharedScope.hubId')=? AND json_extract(c.data,'$.sharedScope.spaceId')=?))
				AND json_extract(s.data,'$.delegatedFrom.deviceId')=?
				AND coalesce(json_extract(a.data,'$.archived'),0)=0 AND coalesce(json_extract(a.data,'$.localOnly'),0)=0
				AND (m.expose_all=1 OR EXISTS(SELECT 1 FROM hub_exposed_agents e WHERE e.hub=m.hub AND e.space=m.space AND e.agent_id=a.id)))`,
				i.SessionID, scope.HubID, scope.SpaceID, i.ChatID, scope.HubID, scope.SpaceID, i.OriginDeviceID).Scan(&ok)
		} else {
			err = h.App.Store.DB.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM chats c
				JOIN sessions s ON s.chat_id=c.id AND s.kind='main'
				JOIN agents a ON a.id=c.agent_id
				JOIN remote_memberships m ON m.hub=? AND m.space=?
				WHERE c.id=? AND (json_type(c.data,'$.sharedScope') IS NULL OR (json_extract(c.data,'$.sharedScope.hubId')=? AND json_extract(c.data,'$.sharedScope.spaceId')=?))
				AND json_extract(s.data,'$.delegatedFrom.deviceId')=?
				AND coalesce(json_extract(a.data,'$.archived'),0)=0 AND coalesce(json_extract(a.data,'$.localOnly'),0)=0
				AND (m.expose_all=1 OR EXISTS(SELECT 1 FROM hub_exposed_agents e WHERE e.hub=m.hub AND e.space=m.space AND e.agent_id=a.id)))`,
				scope.HubID, scope.SpaceID, i.ChatID, scope.HubID, scope.SpaceID, i.OriginDeviceID).Scan(&ok)
		}
	case "stop", "finish_waiting", "allow_run":
		err = h.App.Store.DB.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM chats c
			JOIN runs r ON r.chat_id=c.id AND r.id=?
			JOIN sessions s ON s.id=r.session_id
			JOIN agents a ON a.id=c.agent_id
			JOIN remote_memberships m ON m.hub=? AND m.space=?
			WHERE c.id=? AND (json_type(c.data,'$.sharedScope') IS NULL OR (json_extract(c.data,'$.sharedScope.hubId')=? AND json_extract(c.data,'$.sharedScope.spaceId')=?))
			AND json_extract(s.data,'$.delegatedFrom.deviceId')=?
			AND (? IN ('stop','finish_waiting') OR (coalesce(json_extract(a.data,'$.archived'),0)=0 AND coalesce(json_extract(a.data,'$.localOnly'),0)=0
				AND (m.expose_all=1 OR EXISTS(SELECT 1 FROM hub_exposed_agents e WHERE e.hub=m.hub AND e.space=m.space AND e.agent_id=a.id)))))`,
			i.RunID, scope.HubID, scope.SpaceID, i.ChatID, scope.HubID, scope.SpaceID, i.OriginDeviceID, i.Kind).Scan(&ok)
	case "answer", "cancel_request_timeout":
		err = h.App.Store.DB.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM chats c
			JOIN requests req ON req.chat_id=c.id AND req.id=?
			JOIN runs r ON r.id=req.run_id
			JOIN sessions s ON s.id=r.session_id
			JOIN agents a ON a.id=c.agent_id
			JOIN remote_memberships m ON m.hub=? AND m.space=?
			WHERE c.id=? AND (json_type(c.data,'$.sharedScope') IS NULL OR (json_extract(c.data,'$.sharedScope.hubId')=? AND json_extract(c.data,'$.sharedScope.spaceId')=?))
			AND json_extract(s.data,'$.delegatedFrom.deviceId')=?
			AND coalesce(json_extract(a.data,'$.archived'),0)=0 AND coalesce(json_extract(a.data,'$.localOnly'),0)=0
			AND (m.expose_all=1 OR EXISTS(SELECT 1 FROM hub_exposed_agents e WHERE e.hub=m.hub AND e.space=m.space AND e.agent_id=a.id)))`,
			i.RequestID, scope.HubID, scope.SpaceID, i.ChatID, scope.HubID, scope.SpaceID, i.OriginDeviceID).Scan(&ok)
	}
	return ok, err
}
