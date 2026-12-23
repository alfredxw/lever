package remote

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"lever/internal/app"
	"lever/internal/model"
	"lever/internal/multinode"
	p "lever/internal/remoteproto"
	"lever/internal/store"
)

func (q *peerRequest) delegate(w http.ResponseWriter, r *http.Request) (any, error) {
	var i p.Intent
	if err := peerBody(w, r, &i); err != nil {
		return nil, err
	}
	if _, err := uuid.Parse(q.actor.device); err != nil || i.DeviceID != q.host.App.Store.DeviceID {
		return nil, os.ErrPermission
	}
	i.ActorUserID = q.actor.user
	i.OriginDeviceID = q.actor.device
	if d := i.Delegation; d != nil {
		if d.DeviceID != q.actor.device || d.Depth < 1 || d.Depth != len(d.Chain) || d.MaxDepth < d.Depth || d.MaxDepth > model.MaxDelegationHops || d.Chain[d.Depth-1] != d.DeviceID+":"+d.AgentID {
			return nil, &app.Error{Status: 400, Message: "invalid delegation chain"}
		}
		seen := map[string]bool{i.DeviceID + ":" + i.AgentID: true}
		for _, hop := range d.Chain {
			device, agent, ok := strings.Cut(hop, ":")
			_, de := uuid.Parse(device)
			_, ae := uuid.Parse(agent)
			if !ok || de != nil || ae != nil || seen[hop] {
				return nil, &app.Error{Status: 400, Message: "invalid or circular delegation"}
			}
			seen[hop] = true
		}
	}
	return q.apply(r, i)
}

func (q *peerRequest) run(_ http.ResponseWriter, r *http.Request) (any, error) {
	ctx := r.Context()
	id := r.PathValue("id")
	run, err := q.host.App.Store.ReadRun(ctx, id, r.URL.Query().Get("toolOutput") == "lazy")
	if err != nil {
		return nil, err
	}
	peerRun(&run, q.policy.level.Allows(p.AccessWorkspace))
	return run, nil
}

func (q *peerRequest) runRequests(_ http.ResponseWriter, r *http.Request) (any, error) {
	id := r.PathValue("id")
	requests, err := store.List[model.Request](r.Context(), q.host.App.Store.ReadDB(), "SELECT data FROM requests WHERE run_id=? AND status='pending' ORDER BY rowid", id)
	if err != nil {
		return nil, err
	}
	if requests == nil {
		requests = []model.Request{}
	}
	return requests, nil
}

func (h *Host) delegationNode(scope *model.SharedScope, id string) (*multinode.Node, bool) {
	h.nodesMu.RLock()
	defer h.nodesMu.RUnlock()
	n := h.nodes[id]
	if n == nil || !n.router.Status().Supports(p.FeatureDelegate) {
		return nil, false
	}
	_, ok := n.router.DelegationScope(scope)
	return n.router, ok
}

func (h *Host) peerDelegationCall(ctx context.Context, scope model.SharedScope, deviceID, requiredFeature, method, path string, in, out any) (bool, error) {
	if node, ok := h.delegationNode(&scope, deviceID); ok {
		if requiredFeature != "" && !node.Status().Supports(requiredFeature) {
			return false, nil
		}
		return true, peerJSON(ctx, node, method, path, in, out)
	}
	// Respect advertised peer capabilities once the node has been probed online.
	h.nodesMu.RLock()
	n := h.nodes[deviceID]
	h.nodesMu.RUnlock()
	if n != nil {
		status := n.router.Status()
		if status.NodeID != "" && status.Online && (!status.Supports(p.FeatureDelegate) || (requiredFeature != "" && !status.Supports(requiredFeature))) {
			return false, nil
		}
	}
	// Wake directory polling when the node directory or initial probe has not caught up yet.
	select {
	case h.nodesChanged <- struct{}{}:
	default:
	}
	return false, nil
}

func (h *Host) ReadRemoteRun(ctx context.Context, scope model.SharedScope, nodeID, id string) (model.Run, []model.Request, bool, error) {
	var run model.Run
	ok, err := h.peerDelegationCall(ctx, scope, nodeID, "", http.MethodGet, "/runs/"+url.PathEscape(id), nil, &run)
	if err != nil || !ok {
		return run, nil, ok, err
	}
	requests := []model.Request{}
	if run.Status == "waiting_user" || run.Status == "running" || run.Status == "starting" {
		if _, reqErr := h.peerDelegationCall(ctx, scope, nodeID, "", http.MethodGet, "/runs/"+url.PathEscape(id)+"/requests", nil, &requests); reqErr != nil {
			return run, nil, true, reqErr
		}
	}
	return run, requests, true, nil
}
func peerJSON(ctx context.Context, node *multinode.Node, method, path string, in, out any) error {
	var body []byte
	var err error
	if in != nil {
		body, err = json.Marshal(in)
		if err != nil {
			return err
		}
	}
	resp, err := node.Open(ctx, method, path, body, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		detail, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return &p.HTTPError{Status: resp.StatusCode, Message: strings.TrimSpace(string(detail))}
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

func targetSummary(a model.Agent) model.RemoteAgentTarget {
	avatar := ""
	if a.Avatar != nil {
		if a.Avatar.Kind == "emoji" {
			avatar = a.Avatar.Value
		} else if a.Avatar.Kind == "image" && a.Avatar.Source != nil && a.Avatar.Source.Kind == "emoji" {
			avatar = a.Avatar.Source.Value
		}
	}
	return model.RemoteAgentTarget{AgentID: a.ID, Name: a.Name, Description: a.Profile.Description, Provider: a.Profile.Provider, Model: a.Profile.Model, PermissionMode: string(a.Profile.Permission), Avatar: avatar}
}

func (q *peerRequest) delegationTargets(_ http.ResponseWriter, r *http.Request) (any, error) {
	ctx := r.Context()
	scope := q.actor.scope
	agents, err := store.List[model.Agent](ctx, q.host.App.Store.DB, "SELECT data FROM agents WHERE id IN (SELECT agent_id FROM peer_agents WHERE hub=? AND space=?) ORDER BY id", scope.HubID, scope.SpaceID)
	if err != nil {
		return nil, err
	}
	rows := []model.RemoteAgentTarget{}
	for _, a := range agents {
		if !a.Profile.CanAcceptDelegations() {
			continue
		}
		target := targetSummary(a)
		target.DefaultBusy, target.WorkingCopies = q.host.App.DelegationWorkspace(ctx, a)
		rows = append(rows, target)
	}
	return rows, nil
}

func identifyTargets(rows []model.RemoteAgentTarget, scope model.SharedScope, id, name string, online, draining bool) {
	for i := range rows {
		t := &rows[i]
		t.HubID, t.SpaceID, t.SpaceKind = scope.HubID, scope.SpaceID, "personal"
		t.DeviceID, t.DeviceName, t.Online, t.Draining = id, name, online, draining
	}
}
func (h *Host) nativeDelegationTargets(ctx context.Context, scope *model.SharedScope) ([]model.RemoteAgentTarget, map[string]bool) {
	type owner struct {
		router  *multinode.Node
		agents  []model.Agent
		binding model.SharedScope
		status  multinode.Status
	}
	var owners []owner
	handled := map[string]bool{}
	h.nodesMu.RLock()
	for _, n := range h.nodes {
		status := n.router.Status()
		binding, ok := n.router.DelegationScope(scope)
		if !ok || !status.Supports(p.FeatureDelegate) {
			continue
		}
		owners = append(owners, owner{n.router, n.view.Agents, binding, status})
		handled[status.NodeID] = true
	}
	h.nodesMu.RUnlock()
	perOwner := make([][]model.RemoteAgentTarget, len(owners))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 8)
	for idx, n := range owners {
		if n.status.Online && n.status.Supports(p.FeatureDelegationTargets) {
			wg.Add(1)
			go func(i int, o owner) {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				var rows []model.RemoteAgentTarget
				quick, cancel := context.WithTimeout(ctx, 3*time.Second)
				err := peerJSON(quick, o.router, http.MethodGet, "/delegation-targets", nil, &rows)
				cancel()
				if err != nil {
					return
				}
				identifyTargets(rows, o.binding, o.status.NodeID, o.status.Name, o.status.Online, o.status.Draining)
				perOwner[i] = rows
			}(idx, n)
			continue
		}
		var rows []model.RemoteAgentTarget
		for _, a := range n.agents {
			if a.Profile.CanAcceptDelegations() {
				rows = append(rows, targetSummary(a))
			}
		}
		identifyTargets(rows, n.binding, n.status.NodeID, n.status.Name, n.status.Online, n.status.Draining)
		perOwner[idx] = rows
	}
	wg.Wait()
	out := []model.RemoteAgentTarget{}
	for _, rows := range perOwner {
		out = append(out, rows...)
	}
	return out, handled
}

// Manual reviews use the already authenticated Owner and retain the original
// command ID. An approval revalidates the controller and the current exposure.
func (q *peerRequest) reviewReceipt(ctx context.Context, id string, intent *p.Intent) (p.Receipt, error) {
	var stored p.Intent
	var raw, data string
	var receipt p.Receipt
	err := q.host.App.Store.DB.QueryRowContext(ctx, "SELECT intent,receipt FROM peer_delegation_reviews WHERE id=? AND json_extract(intent,'$.originDeviceId')=?", id, q.actor.device).Scan(&raw, &data)
	if err != nil {
		return receipt, err
	}
	if err = json.Unmarshal([]byte(raw), &stored); err != nil {
		return receipt, err
	}
	kind, target := "chat", stored.ChatID
	if target == "" {
		kind, target = "agent", stored.AgentID
	}
	if _, err = q.target(ctx, kind, target); err != nil {
		return receipt, err
	}
	if intent != nil {
		v := *intent
		v.ActorUserID = stored.ActorUserID
		if store.JSON(v) != raw {
			return receipt, &app.Error{Status: 409, Message: "command ID is bound to a different input"}
		}
	}
	err = json.Unmarshal([]byte(data), &receipt)
	return receipt, err
}
func (h *Host) reviewPeerDelegation(ctx context.Context, st p.ClientState, in Management) (p.Receipt, bool, error) {
	var item p.InboxItem
	var raw, itemJSON string
	err := h.App.Store.DB.QueryRowContext(ctx, "SELECT json_object('intent',json(intent),'receipt',json(receipt)),grant FROM peer_delegation_reviews WHERE id=? AND hub=? AND space=?", in.ID, in.Scope.HubID, in.Scope.SpaceID).Scan(&itemJSON, &raw)
	if err == nil {
		err = json.Unmarshal([]byte(itemJSON), &item)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return p.Receipt{}, false, nil
	}
	if err != nil || item.Receipt.Status != "pending" {
		return item.Receipt, true, err
	}
	i := item.Intent
	rec := p.Receipt{ID: i.ID, Status: "declined"}
	if in.Action == "accept" {
		actor := peerActor{scope: in.Scope, user: i.ActorUserID, device: i.OriginDeviceID}
		if err = json.Unmarshal([]byte(raw), &actor.lan); err != nil {
			return rec, true, err
		}
		if actor.lan == nil {
			return rec, true, os.ErrPermission
		}
		policy, err := h.peerPolicy(ctx, actor)
		if err != nil || !policy.level.Allows(p.AccessChat) {
			return rec, true, os.ErrPermission
		}
		ok, err := h.delegationAllowed(ctx, in.Scope, i, true)
		if err != nil || !ok {
			return rec, true, os.ErrPermission
		}
		rec, err = h.App.ApplyPeer(ctx, in.Scope, i)
		if err != nil {
			return rec, true, err
		}
	}
	_, err = h.App.Store.DB.ExecContext(ctx, "UPDATE peer_delegation_reviews SET receipt=? WHERE id=?", store.JSON(rec), i.ID)
	return rec, true, err
}

func (q *peerRequest) sessionContext(_ http.ResponseWriter, r *http.Request) (any, error) {
	id := r.PathValue("id")
	chat, err := q.target(r.Context(), "session", id)
	if err != nil {
		return nil, err
	}
	var anchor *app.ContextAnchor
	if value := r.URL.Query().Get("anchor"); value != "" {
		if err := json.Unmarshal([]byte(value), &anchor); err != nil {
			return nil, &app.Error{Status: 400, Message: "invalid message anchor"}
		}
	}
	return q.host.App.PeerSessionContext(r.Context(), chat, id, anchor, r.URL.Query().Get("direction"))
}
func (h *Host) ReadPeerContext(ctx context.Context, scope model.SharedScope, nodeID, session string, anchor *app.ContextAnchor, direction string) (app.ReadContextResult, bool, error) {
	var out app.ReadContextResult
	params := url.Values{"direction": {direction}}
	if anchor != nil {
		params.Set("anchor", store.JSON(anchor))
	}
	ok, err := h.peerDelegationCall(ctx, scope, nodeID, p.FeatureChatControls, http.MethodGet, "/sessions/"+url.PathEscape(session)+"/context?"+params.Encode(), nil, &out)
	return out, ok, err
}

func (q *peerRequest) scopedChatDelegations(ctx context.Context, chatID string) (model.ChatDelegations, error) {
	return q.host.App.Store.ChatDelegations(ctx, chatID)
}

func (q *peerRequest) scopedChatDelegationsTx(ctx context.Context, tx *sql.Tx, chatID string) (model.ChatDelegations, error) {
	return q.host.App.Store.ChatDelegationsTx(ctx, tx, chatID)
}

func (q *peerRequest) appendDelegatedChildRequests(ctx context.Context, existing []model.Request, d model.ChatDelegations) []model.Request {
	return q.appendDelegatedChildRequestsQuery(ctx, q.host.App.Store.ReadDB(), existing, d)
}

func (q *peerRequest) appendDelegatedChildRequestsQuery(ctx context.Context, db store.Queryer, existing []model.Request, d model.ChatDelegations) []model.Request {
	if len(d.Outgoing) == 0 {
		return existing
	}
	seen := map[string]bool{}
	for _, req := range existing {
		seen[req.ID] = true
	}
	childRunIDs := []string{}
	seenRuns := map[string]bool{}
	for _, list := range d.Outgoing {
		for _, item := range list {
			if item.DeviceID == "" && item.RunID != "" && !seenRuns[item.RunID] {
				seenRuns[item.RunID] = true
				childRunIDs = append(childRunIDs, item.RunID)
			}
		}
	}
	if len(childRunIDs) == 0 {
		return existing
	}
	extra, err := store.List[model.Request](ctx, db, `SELECT req.data FROM requests req
		JOIN peer_chats v ON v.chat_id=req.chat_id
		WHERE v.hub=?1 AND v.space=?2 AND req.status='pending'
		AND req.run_id IN (SELECT value FROM json_each(?3)) ORDER BY req.rowid`,
		q.actor.scope.HubID, q.actor.scope.SpaceID, store.JSON(childRunIDs))
	if err != nil || len(extra) == 0 {
		return existing
	}
	out := slices.Clone(existing)
	for _, req := range extra {
		if !seen[req.ID] {
			seen[req.ID] = true
			out = append(out, req)
		}
	}
	return out
}

func (q *peerRequest) chatDelegations(_ http.ResponseWriter, r *http.Request) (any, error) {
	return q.scopedChatDelegations(r.Context(), r.PathValue("id"))
}

func (q *peerRequest) stopDelegation(_ http.ResponseWriter, r *http.Request) (any, error) {
	if err := q.host.App.StopDelegation(r.Context(), r.PathValue("id")); err != nil {
		return nil, err
	}
	return map[string]bool{"accepted": true}, nil
}

func (q *peerRequest) stopSessionDelegations(_ http.ResponseWriter, r *http.Request) (any, error) {
	if err := q.host.App.StopSessionDelegations(r.Context(), r.PathValue("id")); err != nil {
		return nil, err
	}
	return map[string]bool{"accepted": true}, nil
}

func (q *peerRequest) stopRemoteDelegation(_ http.ResponseWriter, r *http.Request) (any, error) {
	if err := q.host.App.StopRemoteDelegation(r.Context(), r.PathValue("id")); err != nil {
		return nil, err
	}
	return map[string]bool{"accepted": true}, nil
}

func (q *peerRequest) answerRemoteDelegation(w http.ResponseWriter, r *http.Request) (any, error) {
	var in struct {
		RequestID string        `json:"requestId"`
		Answer    *model.Answer `json:"answer,omitempty"`
		AllowRun  bool          `json:"allowRun,omitempty"`
	}
	if err := peerBody(w, r, &in); err != nil {
		return nil, err
	}
	if err := q.host.App.AnswerRemoteDelegationRequest(r.Context(), r.PathValue("id"), in.RequestID, in.Answer, in.AllowRun); err != nil {
		return nil, err
	}
	return map[string]bool{"accepted": true}, nil
}

func (q *peerRequest) remoteDelegationRuns(_ http.ResponseWriter, r *http.Request) (any, error) {
	runs, requests, err := q.host.App.RemoteDelegationRuns(r.Context(), r.PathValue("id"))
	if err != nil {
		return nil, err
	}
	allowWorkspace := q.policy.level.Allows(p.AccessWorkspace)
	for i := range runs {
		peerRun(&runs[i], allowWorkspace)
	}
	if requests == nil {
		requests = []model.Request{}
	}
	return struct {
		Runs     []model.Run     `json:"runs"`
		Requests []model.Request `json:"requests"`
	}{Runs: runs, Requests: requests}, nil
}

func (q *peerRequest) remoteDelegationTargets(_ http.ResponseWriter, r *http.Request) (any, error) {
	ctx := r.Context()
	query := r.URL.Query()
	chatID := query.Get("chatId")
	agentID := query.Get("agentId")
	if chatID != "" {
		if _, err := q.target(ctx, "chat", chatID); err != nil {
			return nil, err
		}
	}
	if agentID != "" {
		if _, err := q.adminExposedAgent(ctx, agentID); err != nil {
			return nil, err
		}
	}
	tctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	items, err := q.host.App.RemoteDelegationTargets(tctx, chatID, agentID)
	if err != nil {
		return nil, err
	}
	if items == nil {
		items = []model.RemoteAgentTarget{}
	}
	return items, nil
}

func (q *peerRequest) delegationSettings(_ http.ResponseWriter, r *http.Request) (any, error) {
	return q.host.App.DelegationSettings(r.Context())
}

func (q *peerRequest) saveDelegationSettings(w http.ResponseWriter, r *http.Request) (any, error) {
	if q.policy.readOnly {
		return nil, os.ErrPermission
	}
	var in model.DelegationSettings
	if err := peerBody(w, r, &in); err != nil {
		return nil, err
	}
	return q.host.App.SaveDelegationSettings(r.Context(), in)
}

func (q *peerRequest) permissionSettings(_ http.ResponseWriter, r *http.Request) (any, error) {
	return q.host.App.PermissionSettings(r.Context())
}

func (q *peerRequest) savePermissionSettings(w http.ResponseWriter, r *http.Request) (any, error) {
	if q.policy.readOnly {
		return nil, os.ErrPermission
	}
	var in model.PermissionSettings
	if err := peerBody(w, r, &in); err != nil {
		return nil, err
	}
	return q.host.App.SavePermissionSettings(r.Context(), in)
}

func (q *peerRequest) changeActionSettings(_ http.ResponseWriter, r *http.Request) (any, error) {
	return q.host.App.ChangeActionSettings(r.Context())
}

func (q *peerRequest) saveChangeActionSettings(w http.ResponseWriter, r *http.Request) (any, error) {
	if q.policy.readOnly {
		return nil, os.ErrPermission
	}
	var in model.ChangeActionSettings
	if err := peerBody(w, r, &in); err != nil {
		return nil, err
	}
	return q.host.App.SaveChangeActionSettings(r.Context(), in)
}

func (q *peerRequest) textGenerationSettings(_ http.ResponseWriter, r *http.Request) (any, error) {
	return q.host.App.TextGenerationSettings(r.Context())
}

func (q *peerRequest) saveTextGenerationSettings(w http.ResponseWriter, r *http.Request) (any, error) {
	if q.policy.readOnly {
		return nil, os.ErrPermission
	}
	var in model.TextGenerationSettings
	if err := peerBody(w, r, &in); err != nil {
		return nil, err
	}
	return q.host.App.SaveTextGenerationSettings(r.Context(), in)
}
