package httpapi

import (
	"net/http"
	"os"
	"runtime"

	"lever/internal/app"
	"lever/internal/model"
	p "lever/internal/remoteproto"
)

func (s *Server) overview(w http.ResponseWriter, r *http.Request) {
	lazy := r.URL.Query().Get("toolOutput") == "lazy"
	local, err := s.App.OverviewLazy(r.Context(), lazy)
	if err != nil {
		respond(w, nil, err)
		return
	}
	if lazy {
		deferHistoryToolOutput(local.Runs)
	}
	id := s.App.Store.DeviceID
	name, _ := os.Hostname()
	localView := p.NodeOverview{Node: p.NodeDescriptor{NodeID: id, Name: name, Platform: runtime.GOOS, Online: true, CanControl: true, ProtocolVersion: p.Version, MinCompatibleProtocol: p.Version, AccessLevel: p.AccessAdmin}, Agents: local.Agents, Chats: local.Chats, Conversations: local.Conversations, Requests: p.SlicePtr(local.Requests)}
	localView.TagResources()
	nodes := []p.NodeDescriptor{localView.Node}
	if r.URL.Query().Get("scope") != "local" {
		for _, v := range s.Remote.Nodes() {
			nodes = append(nodes, v.Node)
			local.Agents = append(local.Agents, v.Agents...)
			local.Chats = append(local.Chats, v.Chats...)
			local.Conversations = append(local.Conversations, v.Conversations...)
		}
	}
	respond(w, struct {
		model.Overview
		LocalNodeID string             `json:"localNodeId"`
		Nodes       []p.NodeDescriptor `json:"nodes"`
	}{local, id, nodes}, nil)
}

func (s *Server) attentionSummary(w http.ResponseWriter, r *http.Request) {
	var remotes []app.RemoteHostSummaryInput
	if s.Remote != nil {
		views := s.Remote.Nodes()
		remotes = make([]app.RemoteHostSummaryInput, 0, len(views))
		for _, v := range views {
			remotes = append(remotes, app.RemoteHostSummaryInput{
				HostID:           v.Node.NodeID,
				Name:             v.Node.Name,
				Online:           v.Node.Online,
				CanControl:       v.Node.CanControl,
				LastSyncedAt:     v.LastSyncedAt,
				LastSeenAt:       v.LastSeenAt,
				DisconnectStage:  v.DisconnectStage,
				DisconnectReason: v.DisconnectReason,
				Agents:           v.Agents,
				Chats:            v.Chats,
				Conversations:    v.Conversations,
				Runs:             v.RunList(),
				Requests:         v.RequestList(),
			})
		}
	}
	summary, err := s.App.AttentionSummary(r.Context(), remotes)
	respond(w, summary, err)
}
