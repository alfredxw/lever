package app

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"unicode/utf8"

	"lever/internal/model"
	"lever/internal/plugin/builtin/larkx"
	"lever/internal/store"
)

const (
	maxLarkxSendRunes  = 32000
	maxLarkxMentions   = 50
	maxLarkxQueryRunes = 200
)

type resolvedLarkx struct {
	plugin model.Plugin
	config personalConfig
	worker *personalWorker
	state  string
	ready  bool
	reason string
}

func (a *App) resolveBuiltinLarkxLocked(ctx context.Context) (resolvedLarkx, error) {
	p, err := store.Get[model.Plugin](ctx, a.Store.ReadDB(), `SELECT data FROM plugins
WHERE json_extract(data,'$.installed')=1 AND json_extract(data,'$.builtin')=1
  AND json_extract(data,'$.manifest.id')=? LIMIT 1`, larkx.PluginID)
	if errors.Is(err, sql.ErrNoRows) {
		return resolvedLarkx{
			state:  "unavailable",
			reason: "Built-in Larkx plugin is not installed.",
		}, nil
	}
	if err != nil {
		return resolvedLarkx{}, err
	}
	_, config, err := a.personalConfig(ctx, p.ID)
	if err != nil {
		return resolvedLarkx{}, err
	}
	out := resolvedLarkx{
		plugin: p,
		config: config,
		state:  "signedOut",
	}
	worker := a.personal[p.ID]
	switch {
	case !p.Enabled:
		out.state = "disabled"
		out.reason = "Larkx plugin is disabled. Enable it under Plugins → Larkx."
	case unsupportedPersonalChannel(p):
		out.state = "unsupported"
		out.reason = "Larkx requires a macOS or Linux host with an arm64 or x86_64 processor."
	case worker != nil:
		out.worker = worker
		out.state = worker.state
	case config.Account != "":
		out.state = "paused"
	}
	if out.reason == "" {
		if config.Account != "" && worker != nil && worker.state == "online" {
			out.ready = true
		} else {
			switch out.state {
			case "signedOut", "pairing":
				out.reason = "Larkx is not signed in. Open Plugins → Larkx and scan the QR code to connect."
			case "paused":
				out.reason = "Larkx connection is paused. Open Plugins → Larkx and reconnect."
			case "connecting", "preparing":
				out.reason = "Larkx is still connecting. Retry once it is online."
			case "expired":
				out.reason = "Larkx login expired. Open Plugins → Larkx to sign in again."
			default:
				out.reason = "Larkx is not online. Check its connection under Plugins → Larkx."
			}
		}
	}
	return out, nil
}

func (a *App) LarkxStatus(ctx context.Context) (model.LarkxStatusView, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	res, err := a.resolveBuiltinLarkxLocked(ctx)
	if err != nil {
		return model.LarkxStatusView{}, err
	}
	return model.LarkxStatusView{
		PluginID:            res.plugin.ID,
		Enabled:             res.plugin.Enabled,
		State:               res.state,
		Region:              res.config.Region,
		Account:             res.config.Account,
		Ready:               res.ready,
		Reason:              res.reason,
		DefaultSignature:    res.config.Signature,
		SendSignature:       res.config.effectiveSendSignature(),
		SendSignatureCustom: res.config.SendSignature != nil,
		ArchiveEnabled:      res.config.effectiveArchiveSettings().Enabled,
	}, nil
}

func (a *App) LarkxStatusCLI(ctx context.Context, authHeader string) (model.LarkxStatusView, error) {
	if authHeader != "" {
		if err := a.AuthorizeOperatorCLIRead(ctx, authHeader); err != nil {
			return model.LarkxStatusView{}, err
		}
	}
	return a.LarkxStatus(ctx)
}

func (a *App) LarkxChatsCLI(ctx context.Context, authHeader string, limit int) ([]model.PersonalChannelChatItem, error) {
	if authHeader != "" {
		if err := a.AuthorizeOperatorCLIRead(ctx, authHeader); err != nil {
			return nil, err
		}
	}
	if limit <= 0 {
		limit = 30
	}
	if limit > 50 {
		limit = 50
	}
	a.mu.Lock()
	res, err := a.resolveBuiltinLarkxLocked(ctx)
	a.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if !res.ready || res.worker == nil {
		return nil, conflict(res.reason)
	}
	reply := res.worker.call(ctx, personalRequest{Method: "chats", Limit: limit})
	if reply.Status != "ok" {
		msg := strings.TrimSpace(reply.Error)
		if msg == "" {
			msg = "Could not list Feishu/Lark conversations"
		}
		return nil, &Error{Status: http.StatusBadGateway, Message: msg}
	}
	if reply.Chats == nil {
		return []model.PersonalChannelChatItem{}, nil
	}
	return reply.Chats, nil
}

func (a *App) LarkxSearchCLI(ctx context.Context, authHeader, query string, limit int) ([]model.PersonalChannelSearchItem, error) {
	if authHeader != "" {
		if err := a.AuthorizeOperatorCLIRead(ctx, authHeader); err != nil {
			return nil, err
		}
	}
	query = strings.TrimSpace(query)
	if query == "" || utf8.RuneCountInString(query) > maxLarkxQueryRunes || strings.ContainsAny(query, "\x00\r\n") {
		return nil, invalid("Provide a search query (1–200 characters, single line)")
	}
	if limit <= 0 {
		limit = 20
	}
	if limit > 50 {
		limit = 50
	}
	a.mu.Lock()
	res, err := a.resolveBuiltinLarkxLocked(ctx)
	a.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if !res.ready || res.worker == nil {
		return nil, conflict(res.reason)
	}
	reply := res.worker.call(ctx, personalRequest{Method: "search", Query: query, Limit: limit})
	if reply.Status != "ok" {
		msg := strings.TrimSpace(reply.Error)
		if msg == "" {
			msg = "Could not search Feishu/Lark contacts and groups"
		}
		return nil, &Error{Status: http.StatusBadGateway, Message: msg}
	}
	if reply.Items == nil {
		return []model.PersonalChannelSearchItem{}, nil
	}
	return reply.Items, nil
}

func validateLarkxSendInput(in model.PersonalChannelSendInput) (model.PersonalChannelSendInput, error) {
	in.ChatID = strings.TrimSpace(in.ChatID)
	in.UserID = strings.TrimSpace(in.UserID)
	in.ReplyTo = strings.TrimSpace(in.ReplyTo)
	in.Text = strings.TrimSpace(in.Text)

	if (in.ChatID == "" && in.UserID == "") || (in.ChatID != "" && in.UserID != "") {
		return in, invalid("Provide exactly one of chatId or userId")
	}
	if in.ChatID != "" && !personalID.MatchString(in.ChatID) {
		return in, invalid("chatId must be a numeric Feishu/Lark conversation ID")
	}
	if in.UserID != "" && !personalID.MatchString(in.UserID) {
		return in, invalid("userId must be a numeric Feishu/Lark user ID")
	}
	if in.ReplyTo != "" && !personalID.MatchString(in.ReplyTo) {
		return in, invalid("replyTo must be a numeric Feishu/Lark message ID")
	}
	if in.InThread && in.ReplyTo == "" {
		return in, invalid("inThread requires replyTo")
	}
	if in.Text == "" || utf8.RuneCountInString(in.Text) > maxLarkxSendRunes || strings.ContainsRune(in.Text, '\x00') {
		return in, invalid("Message text must be 1–32000 characters with no NUL bytes")
	}
	if len(in.Mentions) > maxLarkxMentions {
		return in, invalid("At most 50 mentions are allowed per message")
	}
	cleanMentions := make([]model.PersonalChannelMention, 0, len(in.Mentions))
	for _, m := range in.Mentions {
		uid := strings.TrimSpace(m.UserID)
		name := strings.TrimSpace(m.Name)
		if !personalID.MatchString(uid) {
			return in, invalid("Each mention userId must be a numeric Feishu/Lark user ID")
		}
		if name == "" || utf8.RuneCountInString(name) > 128 || strings.ContainsAny(name, "\x00\r\n") {
			return in, invalid("Each mention name must be 1–128 single-line characters")
		}
		cleanMentions = append(cleanMentions, model.PersonalChannelMention{UserID: uid, Name: name})
	}
	in.Mentions = cleanMentions
	return in, nil
}

func (a *App) LarkxSendCLI(ctx context.Context, authHeader string, rawInput model.PersonalChannelSendInput) (model.PersonalChannelSendResult, error) {
	input, err := validateLarkxSendInput(rawInput)
	if err != nil {
		return model.PersonalChannelSendResult{}, err
	}

	agentName := "Lever"
	if authHeader != "" {
		owner := a.activeExecutionByToken(authHeader)
		if owner == nil {
			return model.PersonalChannelSendResult{}, &Error{Status: http.StatusUnauthorized, Message: "Invalid or expired execution capability"}
		}
		owner.mu.Lock()
		agentID := owner.run.AgentID
		owner.mu.Unlock()
		if agentID != "" {
			if ag, aErr := store.Get[model.Agent](ctx, a.Store.ReadDB(), "SELECT data FROM agents WHERE id=?", agentID); aErr == nil && strings.TrimSpace(ag.Name) != "" {
				agentName = ag.Name
			}
		}
	}

	a.mu.Lock()
	res, err := a.resolveBuiltinLarkxLocked(ctx)
	a.mu.Unlock()
	if err != nil {
		return model.PersonalChannelSendResult{}, err
	}
	if !res.ready || res.worker == nil {
		return model.PersonalChannelSendResult{}, conflict(res.reason)
	}

	signature := strings.ReplaceAll(res.config.effectiveSendSignature(), "{agent}", agentName)
	if authHeader != "" {
		target := "chat " + input.ChatID
		if input.UserID != "" {
			target = "DM user " + input.UserID
		}
		if input.ReplyTo != "" {
			if input.InThread {
				target += " (thread reply to " + input.ReplyTo + ")"
			} else {
				target += " (reply to " + input.ReplyTo + ")"
			}
		}
		detail := fmt.Sprintf("Send as your personal Feishu/Lark account to %s:\n%s", target, clipPersonalRunes(input.Text, 240))
		if trimmedSig := strings.TrimSpace(signature); trimmedSig != "" {
			detail += "\nSuffix: " + clipPersonalRunes(trimmedSig, 120)
		}
		if err := a.AuthorizeOperatorCLIWrite(ctx, authHeader, CLIAccessAction{
			Title:  "Send Feishu/Lark message via Larkx",
			Detail: detail,
		}); err != nil {
			return model.PersonalChannelSendResult{}, err
		}
		// Re-check connection and suffix settings after approval wait.
		a.mu.Lock()
		res, err = a.resolveBuiltinLarkxLocked(ctx)
		a.mu.Unlock()
		if err != nil {
			return model.PersonalChannelSendResult{}, err
		}
		if !res.ready || res.worker == nil {
			return model.PersonalChannelSendResult{}, conflict(res.reason)
		}
		signature = strings.ReplaceAll(res.config.effectiveSendSignature(), "{agent}", agentName)
	}

	reply := res.worker.call(ctx, personalRequest{
		Method:    "send",
		Chat:      input.ChatID,
		User:      input.UserID,
		Text:      input.Text,
		Signature: signature,
		ReplyTo:   input.ReplyTo,
		InThread:  input.InThread,
		Mentions:  input.Mentions,
	})
	switch {
	case reply.Status == "ok" && personalID.MatchString(reply.RemoteID):
		chatID := strings.TrimSpace(reply.Chat)
		if chatID == "" {
			chatID = input.ChatID
		}
		return model.PersonalChannelSendResult{
			Status:    "sent",
			ChatID:    chatID,
			MessageID: reply.RemoteID,
			Signature: signature,
			Account:   res.config.Account,
			Region:    res.config.Region,
		}, nil
	case reply.Status == "failed":
		msg := strings.TrimSpace(reply.Error)
		if msg == "" {
			msg = "Feishu/Lark rejected the message"
		}
		return model.PersonalChannelSendResult{}, invalid(msg)
	default:
		msg := strings.TrimSpace(reply.Error)
		if msg == "" {
			msg = "Message delivery outcome is unconfirmed; check Feishu/Lark before retrying"
		}
		return model.PersonalChannelSendResult{}, &Error{Status: http.StatusBadGateway, Message: msg}
	}
}
