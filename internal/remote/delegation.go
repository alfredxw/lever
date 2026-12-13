package remote

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"

	"lever/internal/model"
	p "lever/internal/remoteproto"
)

func (h *Host) ListRemoteTargets(ctx context.Context, scope *model.SharedScope) ([]model.RemoteAgentTarget, error) {
	bindings, err := h.bindings(ctx, false)
	if err != nil {
		return nil, err
	}
	out, handled := h.nativeDelegationTargets(ctx, scope)
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, 8)
	for _, b := range bindings {
		if b.Direct || !b.Role.Controls() {
			continue
		}
		if scope != nil && (b.HubID != scope.HubID || b.SpaceID != scope.SpaceID) {
			continue
		}
		wg.Add(1)
		go func(b Binding) {
			defer wg.Done()
			st, err := stateFor(ctx, h.App.Store, b.SharedScope)
			if err != nil {
				return
			}
			var devices []p.Device
			if err := st.Do(ctx, "GET", st.SpacePath()+"/devices", nil, &devices); err != nil {
				return
			}
			var devWG sync.WaitGroup
			for _, d := range devices {
				if d.ID == h.App.Store.DeviceID || d.Revoked || !d.Role.Executes() || handled[d.ID] {
					continue
				}
				if d.Node != nil && d.Node.Supports(p.FeatureDelegationTargets) && d.Online {
					select {
					case h.nodesChanged <- struct{}{}:
					default:
					}
					devWG.Add(1)
					go func(d p.Device) {
						defer devWG.Done()
						sem <- struct{}{}
						defer func() { <-sem }()
						var rows []model.RemoteAgentTarget
						if st.Do(ctx, "GET", st.SpacePath()+"/nodes/"+url.PathEscape(d.ID)+"/delegation-targets", nil, &rows) == nil {
							identifyTargets(rows, b.SharedScope, d.ID, d.Name, d.Online, d.Draining)
							mu.Lock()
							out = append(out, rows...)
							mu.Unlock()
						}
					}(d)
				}
			}
			devWG.Wait()
		}(b)
	}
	wg.Wait()
	slices.SortFunc(out, func(a, b model.RemoteAgentTarget) int {
		if c := strings.Compare(a.DeviceName, b.DeviceName); c != 0 {
			return c
		}
		if c := strings.Compare(a.Name, b.Name); c != 0 {
			return c
		}
		return strings.Compare(a.AgentID, b.AgentID)
	})
	return out, nil
}

func (h *Host) SubmitRemoteIntent(ctx context.Context, scope model.SharedScope, intent p.Intent) (p.InboxItem, error) {
	var item p.InboxItem
	ok, err := h.peerDelegationCall(ctx, scope, intent.DeviceID, "", http.MethodPost, "/delegations", intent, &item.Receipt)
	if !ok {
		return item, errors.New("target device is offline or does not support peer delegations")
	}
	return item, err
}

func (h *Host) LookupRemoteCommand(ctx context.Context, scope model.SharedScope, deviceID, commandID string) (p.InboxItem, error) {
	var item p.InboxItem
	ok, err := h.peerDelegationCall(ctx, scope, deviceID, "", http.MethodGet, "/commands/"+url.PathEscape(commandID), nil, &item.Receipt)
	if !ok {
		return item, errors.New("target device is offline or does not support peer commands")
	}
	return item, err
}

func (h *Host) ReadRemoteChat(ctx context.Context, scope model.SharedScope, deviceID, chatID string) ([]p.Record, error) {
	var view model.ChatView
	ok, err := h.peerDelegationCall(ctx, scope, deviceID, "", http.MethodGet, fmt.Sprintf("/chats/%s?limit=%d&steps=lazy", url.PathEscape(chatID), p.MaxHistoryPageSize), nil, &view)
	if !ok {
		return nil, errors.New("target device is offline")
	}
	if err != nil {
		return nil, err
	}
	out := make([]p.Record, 0, len(view.Runs)+len(view.Requests)+1)
	if view.Chat.ID != "" {
		out = append(out, p.Record{Kind: "chat", ID: view.Chat.ID, AgentID: view.Chat.AgentID, Title: view.Chat.Title})
	}
	for _, r := range view.Runs {
		items := make([]p.Item, 0, len(r.Items))
		for _, it := range r.Items {
			items = append(items, p.Item{ID: it.ID, Kind: it.Kind, Phase: string(it.Phase), Title: it.Title, Text: it.Text})
		}
		out = append(out, p.Record{
			Kind: "run", ID: r.ID, AgentID: r.AgentID, ChatID: r.ChatID, SessionID: r.SessionID,
			Status: r.Status, Text: r.Input, Error: r.Error, Sequence: r.Sequence, Superseded: r.Superseded,
			Items: items, CreatedAt: r.CreatedAt, FinishedAt: r.FinishedAt,
		})
	}
	for _, req := range view.Requests {
		out = append(out, p.Record{
			Kind: "request", ID: req.ID, ChatID: req.ChatID, SessionID: req.SessionID, RunID: req.RunID,
			Title: req.Title, Status: req.Status, Type: req.Kind, Text: req.Detail,
		})
	}
	return out, nil
}
