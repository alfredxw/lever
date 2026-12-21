package app

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"lever/internal/channelcore"
	"lever/internal/model"
	"lever/internal/plugin"
	"lever/internal/store"
)

type botChannelTurn struct {
	pluginID        string
	channelName     string
	botID           string
	agentID         string
	chatTitle       string
	sessionTitle    string
	scopeKey        string
	routeKey        string
	pinnedChatID    string
	pinnedSessionID string
	idleResetHours  int
	preferMain      bool
	recorded        bool
	usedPinned      bool
	prompt          string
	context         string
	origin          *model.ChannelOrigin
	meta            botDeliveryMeta
}

type botChannelDestination struct {
	chat         model.Chat
	operation    string
	sessionID    string
	chatTitle    string
	sessionTitle string
}

func upsertBotChannelRoute(ctx context.Context, tx *sql.Tx, channel, botID, routeKind, routeKey, chatID, sessionID, updatedAt string) error {
	if channel == "" || botID == "" || routeKey == "" || chatID == "" {
		return nil
	}
	if updatedAt == "" {
		updatedAt = now()
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO channel_routes(channel,bot_id,route_kind,route_key,chat_id,session_id,updated_at)
VALUES(?,?,?,?,?,?,?)
ON CONFLICT(channel,bot_id,route_kind,route_key) DO UPDATE SET
  chat_id=excluded.chat_id,
  session_id=excluded.session_id,
  updated_at=excluded.updated_at`,
		channel, botID, routeKind, routeKey, chatID, sessionID, updatedAt)
	return err
}

func (turn *botChannelTurn) resolve(ctx context.Context, tx *sql.Tx) (botChannelDestination, error) {
	// 1. Pinned Lever topic override
	if turn.pinnedSessionID != "" {
		var chatData, sessionID, sessionKind string
		err := tx.QueryRowContext(ctx, `SELECT c.data, s.id, s.kind
FROM sessions s JOIN chats c ON c.id=s.chat_id
WHERE s.id=? AND c.agent_id=?`, turn.pinnedSessionID, turn.agentID).Scan(&chatData, &sessionID, &sessionKind)
		if err == nil {
			var chat model.Chat
			if uerr := json.Unmarshal([]byte(chatData), &chat); uerr == nil && chat.ID != "" {
				turn.usedPinned = true
				title := chat.Title
				if title == "" {
					title = turn.chatTitle
				}
				if sessionKind == "main" {
					return botChannelDestination{chat: chat, operation: "main", chatTitle: title}, nil
				}
				return botChannelDestination{chat: chat, operation: "reply", sessionID: sessionID, chatTitle: title}, nil
			}
		} else if !errors.Is(err, sql.ErrNoRows) {
			return botChannelDestination{}, err
		}
	}

	var chat model.Chat
	if turn.pinnedChatID != "" {
		if c, err := store.Get[model.Chat](ctx, tx, "SELECT data FROM chats WHERE id=?", turn.pinnedChatID); err == nil && c.AgentID == turn.agentID {
			chat = c
			turn.usedPinned = true
		}
	}
	if chat.ID == "" && turn.scopeKey != "" {
		if c, err := store.Get[model.Chat](ctx, tx, `SELECT c.data FROM channel_routes r
JOIN chats c ON c.id=r.chat_id
WHERE r.channel=? AND r.bot_id=? AND r.route_kind='chat' AND r.route_key=?`,
			turn.pluginID, turn.botID, turn.scopeKey); err == nil && c.AgentID == turn.agentID {
			chat = c
		} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return botChannelDestination{}, err
		}
	}

	idleRolled := false
	if chat.ID != "" && turn.routeKey != "" {
		var sessionID, sessionKind, routeUpdatedAt string
		err := tx.QueryRowContext(ctx, `SELECT s.id, s.kind, COALESCE(r.updated_at,'') FROM channel_routes r
JOIN sessions s ON s.id=r.session_id
WHERE r.channel=? AND r.bot_id=? AND r.route_kind='session' AND r.route_key=? AND s.chat_id=?`,
			turn.pluginID, turn.botID, turn.routeKey, chat.ID).Scan(&sessionID, &sessionKind, &routeUpdatedAt)
		if err == nil {
			expired := false
			if turn.idleResetHours > 0 {
				var lastRunAt string
				_ = tx.QueryRowContext(ctx, `SELECT COALESCE(
  (SELECT json_extract(data,'$.createdAt') FROM runs WHERE session_id=? ORDER BY sequence DESC LIMIT 1),
  ?
)`, sessionID, routeUpdatedAt).Scan(&lastRunAt)
				if lastAt := parseFeishuRFC3339(lastRunAt); !lastAt.IsZero() && time.Since(lastAt) >= time.Duration(turn.idleResetHours)*time.Hour {
					expired = true
					idleRolled = true
				}
			}
			if !expired {
				if sessionKind == "main" {
					return botChannelDestination{chat: chat, operation: "main", chatTitle: turn.chatTitle}, nil
				}
				return botChannelDestination{chat: chat, operation: "reply", sessionID: sessionID, chatTitle: turn.chatTitle}, nil
			}
		} else if !errors.Is(err, sql.ErrNoRows) {
			return botChannelDestination{}, err
		}
	}

	if turn.preferMain && !idleRolled {
		hasMain := false
		if chat.ID != "" {
			if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sessions WHERE chat_id=? AND kind='main')", chat.ID).Scan(&hasMain); err != nil {
				return botChannelDestination{}, err
			}
		}
		if !hasMain {
			return botChannelDestination{chat: chat, operation: "main", chatTitle: turn.chatTitle}, nil
		}
	}
	sessionTitle := turn.sessionTitle
	if idleRolled && sessionTitle != "" {
		sessionTitle = sessionTitle + " · " + time.Now().Format("01/02")
	}
	return botChannelDestination{
		chat:         chat,
		operation:    "topic",
		chatTitle:    turn.chatTitle,
		sessionTitle: sessionTitle,
	}, nil
}

func (turn *botChannelTurn) record(ctx context.Context, tx *sql.Tx, run model.Run) error {
	turn.recorded = true
	if !turn.usedPinned && turn.scopeKey != "" && run.ChatID != "" {
		if err := upsertBotChannelRoute(ctx, tx, turn.pluginID, turn.botID, "chat", turn.scopeKey, run.ChatID, "", run.CreatedAt); err != nil {
			return err
		}
	}
	if turn.routeKey != "" && run.ChatID != "" && run.SessionID != "" && !(turn.usedPinned && turn.pinnedSessionID != "") {
		if err := upsertBotChannelRoute(ctx, tx, turn.pluginID, turn.botID, "session", turn.routeKey, run.ChatID, run.SessionID, run.CreatedAt); err != nil {
			return err
		}
	}
	_, err := tx.ExecContext(ctx,
		"INSERT INTO bot_channel_delivery_meta(run_id,plugin_id,data) VALUES(?,?,?) ON CONFLICT(run_id) DO UPDATE SET data=excluded.data",
		run.ID, turn.pluginID, store.JSON(turn.meta))
	return err
}

func extractBotPairCode(text string, allowBare bool) (string, bool) {
	trimmed := strings.TrimSpace(text)
	for _, prefix := range []string{"/pair ", "/start "} {
		if code, ok := strings.CutPrefix(trimmed, prefix); ok {
			code = strings.TrimSpace(code)
			if isNineDigits(code) {
				return code, true
			}
		}
	}
	if allowBare && isNineDigits(trimmed) {
		return trimmed, true
	}
	return "", false
}

func isNineDigits(s string) bool {
	if len(s) != 9 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func isBotAdmin(cfg botChannelConfig, s model.BotInstanceSettings, userID string) bool {
	if userID == "" {
		return false
	}
	if cfg.Binding.UserID != "" && cfg.Binding.UserID == userID {
		return true
	}
	return slices.Contains(s.Admins, userID)
}

func canAccessBotDM(cfg botChannelConfig, s model.BotInstanceSettings, userID string) bool {
	if isBotAdmin(cfg, s, userID) {
		return true
	}
	switch s.DMAccess {
	case "all":
		return true
	case "whitelist":
		return slices.Contains(s.DMWhitelist, userID)
	default:
		return false
	}
}

func findBotChatOverride(s model.BotInstanceSettings, chatID string) *model.BotChatOverride {
	for i := range s.ChatOverrides {
		o := s.ChatOverrides[i]
		if o.ChatID == chatID && o.Enabled {
			return &o
		}
	}
	return nil
}

func isBotSelfMentioned(m plugin.BotInboundMessage) bool {
	for _, mention := range m.Mentions {
		if mention.IsSelf {
			return true
		}
	}
	return false
}

func stripBotSelfMentions(m plugin.BotInboundMessage) string {
	text := m.Text
	for _, mention := range m.Mentions {
		if mention.IsSelf && mention.Key != "" {
			text = strings.ReplaceAll(text, mention.Key, "")
		} else if !mention.IsSelf && mention.Key != "" && mention.Name != "" {
			text = strings.ReplaceAll(text, mention.Key, "@"+mention.Name)
		}
	}
	return strings.TrimSpace(text)
}

func (a *App) receiveBotChannelMessage(ctx context.Context, rt *botChannelRuntime, m plugin.BotInboundMessage) (retErr error) {
	if m.ID == "" || m.ChatID == "" || m.UserID == "" || rt == nil {
		return nil
	}
	// Persistent pre-side-effect deduplication (no App.mu held!).
	claimed, derr := channelcore.ClaimInbound(ctx, a.Store, rt.pluginID, rt.botID, m.ID, channelcore.DefaultInboundDedupTTL)
	if derr != nil {
		slog.Warn("bot channel inbound dedup error", "plugin", rt.pluginID, "bot", rt.botID, "error", derr)
	} else if !claimed {
		return nil
	} else {
		defer func() {
			if retErr != nil {
				_ = channelcore.ReleaseInbound(context.Background(), a.Store, rt.pluginID, rt.botID, m.ID)
			}
		}()
	}

	bots, err := a.loadBotChannelBots(ctx, a.Store.ReadDB(), rt.pluginID)
	if err != nil {
		return err
	}
	idx := slices.IndexFunc(bots, func(b botChannelConfig) bool { return b.ID == rt.botID })
	if idx < 0 || !bots[idx].Enabled {
		return nil
	}
	cfg := bots[idx]
	s := cfg.Settings
	normalizeBotSettings(&s)

	// Ignore bot senders
	if m.SenderType == "bot" {
		return nil
	}

	// 1. Pairing (/pair <code>, /start <code>, or bare 9-digit code while pair window is open) strictly on DM.
	a.botChannels.mu.Lock()
	activePair, hasPairWindow := a.botChannels.pairs[cfg.ID]
	pairWindowOpen := hasPairWindow && activePair.code != "" && time.Now().Before(activePair.expires)
	a.botChannels.mu.Unlock()

	if code, isPair := extractBotPairCode(m.Text, m.ChatType == "dm" && pairWindowOpen); isPair {
		if m.ChatType == "dm" && (cfg.Binding.ID == "" || pairWindowOpen) {
			a.botChannels.mu.Lock()
			pr, ok := a.botChannels.pairs[cfg.ID]
			if ok && pr.code != "" && len(pr.rejected) < 5 && pr.candidate.UserID == "" && time.Now().Before(pr.expires) {
				if subtle.ConstantTimeCompare([]byte(pr.code), []byte(code)) == 1 {
					pr.candidate = m
					a.botChannels.pairs[cfg.ID] = pr
					a.botChannels.mu.Unlock()
					a.replyBotNotice(rt, m, "pair-ok", "配对码已验证，请在 Lever 中确认绑定。\nPairing code verified. Confirm binding in Lever.")
					return nil
				}
				pr.rejected[m.ID] = true
				a.botChannels.pairs[cfg.ID] = pr
			}
			a.botChannels.mu.Unlock()
		}
		return nil
	}

	if slices.Contains(s.BlockedUsers, m.UserID) {
		return nil
	}

	isGroup := m.ChatType == "group"
	mentioned := isGroup && isBotSelfMentioned(m)
	cleanText := stripBotSelfMentions(m)
	if cleanText == "" {
		if len(m.Attachments) > 0 || (isGroup && mentioned) || m.ParentID != "" {
			cleanText = "请根据当前上下文或附件回答；意图不明确时请询问。"
		} else {
			return nil
		}
	}

	agentID := cfg.effectiveAgentID()
	if agentID == "" {
		if !isGroup || mentioned {
			a.replyBotNotice(rt, m, "no-agent", "此机器人尚未绑定 Agent，请在 Lever 中选择对应 Agent。\nNo Agent is bound to this bot yet. Select an Agent in Lever.")
		}
		return nil
	}

	// 2. Admission checks (DM vs Group)
	var override *model.BotChatOverride
	if !isGroup {
		if !canAccessBotDM(cfg, s, m.UserID) {
			a.recordBotAccessRequest(cfg.ID, m)
			a.replyBotNotice(rt, m, "dm-denied", "你暂无私聊权限，已向 Lever 提交访问申请，请管理员在 Lever 中批准或使用 /pair 配对。\nYou don't have DM access yet. An access request has been sent to Lever.")
			return nil
		}
		// Auto-capture DM binding for an admin on their first DM.
		if cfg.Binding.ID == "" && isBotAdmin(cfg, s, m.UserID) {
			_ = a.Store.Write(ctx, func(tx *sql.Tx) error {
				cur, err := a.loadBotChannelBots(ctx, tx, rt.pluginID)
				if err != nil {
					return err
				}
				i := slices.IndexFunc(cur, func(b botChannelConfig) bool { return b.ID == cfg.ID })
				if i < 0 || cur[i].Binding.ID != "" {
					return nil
				}
				name := strings.TrimSpace(m.UserName)
				if name == "" {
					name = m.UserID
				}
				cur[i].Binding = botChannelBinding{
					ID:      ID(),
					Name:    name,
					UserID:  m.UserID,
					ChatID:  m.ChatID,
					AgentID: agentID,
				}
				return saveBotChannelBotsTx(ctx, tx, rt.pluginID, cur)
			})
		}
	} else {
		if !s.GroupEnabled {
			if mentioned {
				a.replyBotNotice(rt, m, "group-disabled", "此机器人暂未开启群聊功能，请在 Lever 中开启。\nGroup chat is disabled for this bot in Lever.")
			}
			return nil
		}
		override = findBotChatOverride(s, m.ChatID)
		if s.GroupAccess == "whitelist" && override == nil {
			if mentioned {
				a.replyBotNotice(rt, m, "group-denied", fmt.Sprintf("此群尚未加入允许列表（群 ID: %s）。\nThis group is not allowlisted (Chat ID: %s).", m.ChatID, m.ChatID))
			}
			return nil
		}
		mentionMode := s.GroupMention
		if override != nil && override.GroupMention != "" {
			mentionMode = override.GroupMention
		}
		if !a.matchesBotGroupMention(ctx, rt.pluginID, cfg.ID, mentionMode, m, mentioned) {
			return nil
		}
	}

	// 3. Admin /reset command
	if cleanText == "/reset" && isBotAdmin(cfg, s, m.UserID) {
		if isGroup && m.ThreadID == "" && override != nil && override.SessionMode == "pinned" && override.TargetSessionID != "" {
			a.replyBotNotice(rt, m, "reset-pinned", "当前群已固定绑定到指定 Lever 话题，请在 Lever 通道设置中更改。")
			return nil
		}
		routeKey := botRouteKey(m, isGroup)
		_ = a.Store.Write(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx,
				"DELETE FROM channel_routes WHERE channel=? AND bot_id=? AND route_kind='session' AND route_key=?",
				rt.pluginID, cfg.ID, routeKey)
			return err
		})
		a.replyBotNotice(rt, m, "reset", "已重置当前会话上下文。\nConversation context reset.")
		return nil
	}

	// 4. Resolve effective routing & prompt
	var sel *model.Selection
	if s.Selection != nil {
		cp := *s.Selection
		sel = &cp
	}
	if override != nil && override.Selection != nil {
		cp := *override.Selection
		sel = &cp
	}

	sessionMode := s.GroupSessionMode
	idleReset := s.GroupIdleResetHours
	replyTarget := s.GroupReplyTarget
	pinnedChatID, pinnedSessionID := "", ""
	if !isGroup {
		if s.DMMode == "topic" {
			replyTarget = "topic"
		} else {
			replyTarget = "quote"
		}
	} else if override != nil {
		if override.SessionMode != "" {
			sessionMode = override.SessionMode
		}
		if override.IdleResetHours != nil {
			idleReset = *override.IdleResetHours
		}
		if override.GroupReplyTarget != "" {
			replyTarget = override.GroupReplyTarget
		}
		if override.SessionMode == "pinned" && override.TargetSessionID != "" {
			pinnedChatID = override.TargetChatID
			pinnedSessionID = override.TargetSessionID
		}
	}

	chatLabel := strings.TrimSpace(m.ChatName)
	if override != nil && override.ChatName != "" {
		chatLabel = override.ChatName
	}
	if chatLabel == "" {
		chatLabel = m.ChatID
	}

	scopeKey := "bot:" + cfg.ID
	routeKey := botRouteKey(m, isGroup)
	preferMain := !isGroup && s.DMMode == "continuous"
	if isGroup && sessionMode == "per_thread" && m.ThreadID == "" && m.RootID == "" {
		routeKey = m.ChatID + ":" + m.ID
	}
	if isGroup && sessionMode == "per_group" && m.ThreadID == "" {
		routeKey = m.ChatID + ":main"
	}

	chatTitle := rt.channelName + " · " + cfg.displayTitle()
	sessionTitle := chatLabel
	if !isGroup {
		if m.UserName != "" {
			sessionTitle = m.UserName
		} else {
			sessionTitle = "DM"
		}
	}

	prompt := composeBotChannelPrompt(rt.channelName, s, override, isGroup)
	senderCtx := ""
	if isGroup && m.UserName != "" {
		senderCtx = fmt.Sprintf("[Sender: %s (%s)]", m.UserName, m.UserID)
	}

	maxChars := rt.capabilities.MaxMessageChars
	turn := botChannelTurn{
		pluginID:        rt.pluginID,
		channelName:     rt.channelName,
		botID:           cfg.ID,
		agentID:         agentID,
		chatTitle:       chatTitle,
		sessionTitle:    sessionTitle,
		scopeKey:        scopeKey,
		routeKey:        routeKey,
		pinnedChatID:    pinnedChatID,
		pinnedSessionID: pinnedSessionID,
		idleResetHours:  idleReset,
		preferMain:      preferMain,
		prompt:          prompt,
		context:         senderCtx,
		origin: &model.ChannelOrigin{
			Channel:  rt.pluginID,
			ChatID:   m.ChatID,
			ChatName: chatLabel,
			Kind:     m.ChatType,
		},
		meta: botDeliveryMeta{
			PluginID:        rt.pluginID,
			BotID:           cfg.ID,
			RemoteChatID:    m.ChatID,
			RemoteUserID:    m.UserID,
			ChatType:        m.ChatType,
			ReplyTarget:     replyTarget,
			ThreadID:        m.ThreadID,
			Streaming:       s.Streaming && rt.capabilities.EditMessage,
			HideLocal:       s.HideLocalAddresses,
			Reaction:        s.Reaction,
			ReactionDone:    s.ReactionDone,
			MaxMessageChars: maxChars,
		},
	}

	origin := channelInput{BindingID: cfg.ID, MessageID: m.ID, Text: cleanText}
	input := model.SendInput{
		CommandID: rt.pluginID + ":" + hash([3]string{cfg.ID, m.ChatID, m.ID}),
		AgentID:   agentID,
		Operation: "main",
		Text:      cleanText,
		Delivery:  "queue",
		Selection: sel,
	}

	a.mu.Lock()
	run, sendErr := a.sendLocked(ctx, input, sendOrigin{channel: &origin, botChannel: &turn})
	a.mu.Unlock()

	if sendErr == nil {
		if turn.recorded && rt.capabilities.Reactions && s.Reaction != "" {
			if reactInst, ok := rt.instance.(plugin.BotReactionInstance); ok {
				a.wg.Add(1)
				go func() {
					defer a.wg.Done()
					rctx, cancel := context.WithTimeout(rt.ctx, 6*time.Second)
					defer cancel()
					_ = reactInst.AddReaction(rctx, m.ChatID, m.ID, s.Reaction)
				}()
			}
		}
		_ = run
		return nil
	}

	var userErr *Error
	if errors.As(sendErr, &userErr) {
		if errors.Is(sendErr, errCommandConflict) {
			return nil
		}
		a.replyBotNotice(rt, m, "rejected", "请在 Lever 检查 Agent 或恢复对话后重试。\nCheck the Agent or resume the conversation in Lever.")
		return nil
	}
	return sendErr
}

func botRouteKey(m plugin.BotInboundMessage, isGroup bool) string {
	if !isGroup {
		return m.ChatID + ":dm"
	}
	if m.ThreadID != "" {
		return m.ChatID + ":" + m.ThreadID
	}
	if m.RootID != "" {
		return m.ChatID + ":" + m.RootID
	}
	return m.ChatID + ":main"
}

func (a *App) matchesBotGroupMention(ctx context.Context, pluginID, botID, mode string, m plugin.BotInboundMessage, mentioned bool) bool {
	switch mode {
	case "free":
		return true
	case "yield":
		if mentioned {
			return true
		}
		// Respond when no other user is explicitly mentioned.
		return len(m.Mentions) == 0
	case "thread_free":
		if mentioned {
			return true
		}
		if m.ThreadID == "" && m.RootID == "" {
			return false
		}
		key := botRouteKey(m, true)
		var exists bool
		_ = a.Store.ReadDB().QueryRowContext(ctx,
			"SELECT EXISTS(SELECT 1 FROM channel_routes WHERE channel=? AND bot_id=? AND route_kind='session' AND route_key=?)",
			pluginID, botID, key).Scan(&exists)
		return exists
	default: // "at_only"
		return mentioned
	}
}

func composeBotChannelPrompt(channelName string, s model.BotInstanceSettings, override *model.BotChatOverride, isGroup bool) string {
	scope := "DM"
	if isGroup {
		scope = "group chat"
	}
	base := fmt.Sprintf("This turn arrived from %s (%s). Reply directly with the final user-facing message.", channelName, scope)
	custom := strings.TrimSpace(s.DefaultPrompt)
	if override != nil && strings.TrimSpace(override.Prompt) != "" {
		if override.PromptMode == "replace" {
			custom = strings.TrimSpace(override.Prompt)
		} else if custom != "" {
			custom = custom + "\n\n" + strings.TrimSpace(override.Prompt)
		} else {
			custom = strings.TrimSpace(override.Prompt)
		}
	}
	if custom != "" {
		return base + "\n\n" + custom
	}
	return base
}

func (a *App) recordBotAccessRequest(botID string, m plugin.BotInboundMessage) {
	preview := strings.TrimSpace(m.Text)
	if runes := []rune(preview); len(runes) > 120 {
		preview = string(runes[:120]) + "…"
	}
	a.botChannels.mu.Lock()
	defer a.botChannels.mu.Unlock()
	reqs := a.botChannels.accessRequests[botID]
	for i := range reqs {
		if reqs[i].UserID == m.UserID {
			reqs[i].Preview = preview
			reqs[i].RequestedAt = now()
			a.botChannels.accessRequests[botID] = reqs
			return
		}
	}
	if len(reqs) >= 50 {
		reqs = reqs[1:]
	}
	reqs = append(reqs, model.BotAccessRequest{
		UserID:      m.UserID,
		Name:        m.UserName,
		Preview:     preview,
		RequestedAt: now(),
	})
	a.botChannels.accessRequests[botID] = reqs
}

func (a *App) replyBotNotice(rt *botChannelRuntime, m plugin.BotInboundMessage, key, text string) {
	if rt == nil || rt.instance == nil || text == "" {
		return
	}
	a.wg.Add(1)
	go func() {
		defer a.wg.Done()
		rctx, cancel := context.WithTimeout(rt.ctx, 10*time.Second)
		defer cancel()
		if err := a.botChannels.gate.Acquire(rctx, rt.botID); err != nil {
			return
		}
		_, err := rt.instance.Deliver(rctx, plugin.BotDeliverRequest{
			ChatID:     m.ChatID,
			MessageID:  m.ID,
			ThreadID:   m.ThreadID,
			DeliveryID: hash(m.ID + "-" + key)[:32],
			Text:       text,
		})
		if err == nil {
			a.botChannels.gate.RecordSuccess(rt.botID)
		} else if retryable, _ := plugin.IsBotDeliverRetryable(err); retryable {
			a.botChannels.gate.RecordFailure(rt.botID)
		} else {
			a.botChannels.gate.ReleaseProbe(rt.botID)
		}
	}()
}
