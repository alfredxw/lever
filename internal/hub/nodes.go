package hub

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"time"

	"lever/internal/model"
	p "lever/internal/remoteproto"
	"lever/internal/tunnelmux"
)

type ownerNode struct {
	key       deviceKey
	node      p.NodeDescriptor
	tunnel    tunnelmux.Session
	transport *http.Transport
}

func (h *Hub) visibleOwners(ctx context.Context, a principal, space string) ([]ownerNode, error) {
	if space == "" {
		space = a.space
	}
	rows, err := h.rdb().QueryContext(ctx, `SELECT d.space_id,d.id,d.node,d.name,d.draining FROM devices d JOIN spaces s ON d.space_id=s.id JOIN memberships m ON (m.space_id,m.user_id)=(d.space_id,d.user_id) WHERE d.user_id=? AND s.kind='personal' AND d.revoked=0 AND d.role IN ('executor','workstation') AND (?='' OR d.space_id=?) ORDER BY d.name,d.id`, a.user, space, space)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ownerNode{}
	for rows.Next() {
		var owner ownerNode
		var raw, name string
		var draining bool
		if err = rows.Scan(&owner.key.space, &owner.key.device, &raw, &name, &draining); err != nil {
			return nil, err
		}
		if json.Unmarshal([]byte(raw), &owner.node) != nil || !owner.node.Supports(p.FeaturePeer) {
			continue
		}
		h.mu.Lock()
		if l := h.links[owner.key]; l != nil {
			owner.tunnel = l.session
			owner.transport = l.pooledTransport(false)
		}
		h.mu.Unlock()
		owner.node.Name = name
		owner.node.Draining = draining
		owner.node.Online = owner.tunnel != nil
		out = append(out, owner)
	}
	return out, rows.Err()
}

func ownerTransport(tunnel tunnelmux.Session) *http.Transport {
	return ownerTransportWithTimeout(tunnel, 30*time.Second)
}

func ownerTransportWithTimeout(tunnel tunnelmux.Session, headerTimeout time.Duration) *http.Transport {
	return &http.Transport{DisableKeepAlives: true, ResponseHeaderTimeout: headerTimeout, DialContext: tunnelmux.SessionDialer(tunnel)}
}

func ownerPooledTransport(tunnel tunnelmux.Session, headerTimeout time.Duration, maxIdle int) *http.Transport {
	return &http.Transport{
		MaxIdleConns:          maxIdle,
		MaxIdleConnsPerHost:   maxIdle,
		IdleConnTimeout:       60 * time.Second,
		ResponseHeaderTimeout: headerTimeout,
		DialContext:           tunnelmux.SessionDialer(tunnel),
	}
}
func ownerRequest(ctx context.Context, a principal, route string) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", "http://owner/peer/v1/"+route, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-Lever-Actor-User", a.user)
	req.Header.Set("X-Lever-Actor-Node", a.device)
	return req, nil
}
func (h *Hub) ownerView(ctx context.Context, a principal, owner ownerNode) (p.NodeOverview, error) {
	view := p.NodeOverview{Node: owner.node, Agents: []model.Agent{}, Chats: []model.Chat{}, Conversations: []model.Conversation{}}
	var err error
	if owner.tunnel != nil {
		req, e := ownerRequest(ctx, a, "overview")
		if e != nil {
			return view, e
		}
		tr := owner.transport
		if tr == nil {
			tr = ownerTransport(owner.tunnel)
			defer tr.CloseIdleConnections()
		}
		client := http.Client{Transport: tr, CheckRedirect: p.Client.CheckRedirect, Timeout: 5 * time.Second}
		err = p.Exchange(&client, req, &view)
	}
	view.Node = owner.node
	return view, err
}

// Shared records can be submitted for local approval even when this controller
// has no permission to read the native overview. The task transaction checks
// those records again before storing a dispatch or source link.
func (h *Hub) taskOwnerView(ctx context.Context, a principal, space, device, kind, id string) (*p.NodeOverview, error) {
	owners, err := h.visibleOwners(ctx, a, space)
	if err != nil {
		return nil, err
	}
	for _, owner := range owners {
		if owner.key.device == device {
			view, err := h.ownerView(ctx, a, owner)
			if err != nil && owner.tunnel != nil {
				var remote *p.HTTPError
				if errors.As(err, &remote) {
					return nil, problem{remote.Status, remote.Message}
				}
				return nil, problem{503, "target device is unavailable"}
			}
			return &view, err
		}
	}
	return nil, nil
}
func (h *Hub) aggregate(w http.ResponseWriter, r *http.Request, a principal) error {
	w.Header().Set("Content-Type", "application/json")
	owners, err := h.visibleOwners(r.Context(), a, r.PathValue("space"))
	if err != nil {
		return err
	}
	views := make([]p.NodeOverview, len(owners))
	var wg sync.WaitGroup
	limit := make(chan struct{}, 8)
	for index, owner := range owners {
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case limit <- struct{}{}:
			case <-r.Context().Done():
				return
			}
			defer func() { <-limit }()
			view, err := h.ownerView(r.Context(), a, owner)
			if err != nil {
				view = p.NodeOverview{Node: owner.node}
			}
			views[index] = view
		}()
	}
	wg.Wait()
	if r.URL.Path == "/api/nodes" {
		return json.NewEncoder(w).Encode(views)
	}
	nodes := make([]p.NodeDescriptor, 0, len(views))
	out := model.Overview{Agents: []model.Agent{}, Chats: []model.Chat{}, Conversations: []model.Conversation{}}
	for _, view := range views {
		nodes = append(nodes, view.Node)
		out.Agents = append(out.Agents, view.Agents...)
		out.Chats = append(out.Chats, view.Chats...)
		out.Conversations = append(out.Conversations, view.Conversations...)
	}
	return json.NewEncoder(w).Encode(struct {
		model.Overview
		Nodes []p.NodeDescriptor `json:"nodes"`
	}{out, nodes})
}
