package remote

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"sync"
	"time"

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
	rawMatches, err := q.host.App.SearchMessages(
		r.Context(),
		params.Get("query"),
		agentID,
		chatID,
		params.Get("kind"),
	)
	if err != nil {
		return nil, err
	}
	// Enforce peer visibility: never return matches from localOnly or unexposed chats.
	visible := make([]model.MessageMatch, 0, len(rawMatches))
	checked := make(map[string]bool, len(rawMatches))
	for _, m := range rawMatches {
		allow, seen := checked[m.ChatID]
		if !seen {
			_, tErr := q.target(r.Context(), "chat", m.ChatID)
			allow = tErr == nil
			checked[m.ChatID] = allow
		}
		if allow {
			visible = append(visible, m)
		}
	}
	return visible, nil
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
