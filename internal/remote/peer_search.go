package remote

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"time"

	"lever/internal/app"
	"lever/internal/device"
	"lever/internal/model"
)

func (q *peerRequest) searchMessages(_ http.ResponseWriter, r *http.Request) (any, error) {
	params := r.URL.Query()
	agentID := params.Get("agentId")
	chatID := params.Get("chatId")
	if agentID != "" {
		if _, err := q.target(r.Context(), "agent", agentID); err != nil {
			return []model.MessageMatch{}, nil
		}
	}
	if chatID != "" {
		if _, err := q.target(r.Context(), "chat", chatID); err != nil {
			return []model.MessageMatch{}, nil
		}
	}
	limit, _ := strconv.Atoi(params.Get("limit"))
	beforePos, _ := strconv.ParseInt(params.Get("beforePosition"), 10, 64)
	includeArchived := params.Get("includeArchived") == "true"

	// Enforce peer visibility BEFORE limit truncation so localOnly or unexposed
	// chats can never crowd out visible matches from the result cap.
	checked := make(map[string]bool)
	allowChat := func(cid string) bool {
		if chatID != "" && cid == chatID {
			return true
		}
		if allow, seen := checked[cid]; seen {
			return allow
		}
		_, tErr := q.target(r.Context(), "chat", cid)
		allow := tErr == nil
		checked[cid] = allow
		return allow
	}
	return q.host.App.SearchMessagesWithOptions(r.Context(), app.MessageSearchOptions{
		Query:           params.Get("query"),
		AgentID:         agentID,
		ChatID:          chatID,
		Kind:            params.Get("kind"),
		Limit:           limit,
		BeforePosition:  beforePos,
		IncludeArchived: includeArchived,
		AllowChat:       allowChat,
	})
}

func (q *peerRequest) findConversation(_ http.ResponseWriter, r *http.Request) (any, error) {
	params := r.URL.Query()
	chatID := params.Get("chatId")
	sessionID := params.Get("sessionId")
	if chatID != "" {
		if _, err := q.target(r.Context(), "chat", chatID); err != nil {
			return []model.ConversationFindMatch{}, nil
		}
	}
	if sessionID != "" {
		if _, err := q.target(r.Context(), "session", sessionID); err != nil {
			return []model.ConversationFindMatch{}, nil
		}
	}
	return q.host.App.FindConversationMatches(r.Context(), params.Get("query"), chatID, sessionID)
}

func (q *peerRequest) systemMetrics(_ http.ResponseWriter, _ *http.Request) (any, error) {
	return device.CollectSystemMetrics(""), nil
}

// SearchMessagesAcrossNodes fans out a full-text message search concurrently
// across all currently online paired nodes with a tight per-node timeout so a
// slow or unreachable peer never stalls local search results.
func (h *Host) SearchMessagesAcrossNodes(ctx context.Context, query, kind string) []model.MessageMatch {
	h.nodesMu.RLock()
	targets := make([]*connectedNode, 0, len(h.nodes))
	for _, n := range h.nodes {
		if st := n.router.Status(); st.Online && st.NodeID != "" {
			targets = append(targets, n)
		}
	}
	h.nodesMu.RUnlock()

	if len(targets) == 0 {
		return nil
	}

	params := url.Values{"query": {query}}
	if kind != "" {
		params.Set("kind", kind)
	}
	route := "/search/messages?" + params.Encode()

	var (
		mu  sync.Mutex
		wg  sync.WaitGroup
		all []model.MessageMatch
	)
	sem := make(chan struct{}, 8)
	for _, node := range targets {
		wg.Add(1)
		go func(n *connectedNode) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				return
			}
			nCtx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
			defer cancel()
			resp, err := n.router.Open(nCtx, http.MethodGet, route, nil, nil)
			if err != nil {
				return
			}
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				return
			}
			var items []model.MessageMatch
			if err := json.NewDecoder(resp.Body).Decode(&items); err != nil || len(items) == 0 {
				return
			}
			st := n.router.Status()
			for i := range items {
				items[i].NodeID = st.NodeID
				items[i].NodeName = st.Name
			}
			mu.Lock()
			all = append(all, items...)
			mu.Unlock()
		}(node)
	}
	wg.Wait()
	model.SortMessageMatchesNewestFirst(all)
	return all
}
