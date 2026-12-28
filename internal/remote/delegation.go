package remote

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"lever/internal/model"
	p "lever/internal/remoteproto"
)

func (h *Host) ListRemoteTargets(ctx context.Context, scope *model.SharedScope) ([]model.RemoteAgentTarget, error) {
	out, _ := h.nativeDelegationTargets(ctx, scope)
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
			Kind: "run", ID: r.ID, CommandID: r.CommandID, AgentID: r.AgentID, ChatID: r.ChatID, SessionID: r.SessionID,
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
