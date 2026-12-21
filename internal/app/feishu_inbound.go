package app

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"time"

	"lever/internal/channelcore"
	"lever/internal/model"
	"lever/internal/plugin"
	larkbot "lever/internal/plugin/builtin/lark-bot"
	"lever/internal/store"
)

type feishuTurn struct {
	botID           string
	agentID         string
	chatTitle       string
	sessionTitle    string
	scopeKey        string
	routeKey        string
	fallbackChat    string
	pinnedChatID    string
	pinnedSessionID string
	idleResetHours  int
	preferMain      bool
	needsContext    bool
	recorded        bool
	usedPinned      bool
	prompt          string
	context         string
	origin          *model.ChannelOrigin
	meta            feishuDeliveryMeta
}

type feishuDestination struct {
	chat         model.Chat
	operation    string
	sessionID    string
	chatTitle    string
	sessionTitle string
}

func feishuChatScopeKey(botID string, s model.FeishuBotSettings, remoteChatID string) string {
	if s.Advanced.SessionMapping == "per_feishu_chat" && remoteChatID != "" {
		return "chat:" + remoteChatID
	}
	return "bot:" + botID
}

func upsertFeishuRoute(ctx context.Context, tx *sql.Tx, botID, routeKind, routeKey, chatID, sessionID, updatedAt string) error {
	if botID == "" || routeKey == "" || chatID == "" {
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
		larkbot.ChannelID, botID, routeKind, routeKey, chatID, sessionID, updatedAt)
	return err
}

func hasFeishuSessionRoute(ctx context.Context, q store.Queryer, botID, routeKey string) bool {
	if botID == "" || routeKey == "" {
		return false
	}
	var exists bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS(
SELECT 1 FROM channel_routes r JOIN sessions s ON s.id=r.session_id
WHERE r.channel=? AND r.bot_id=? AND r.route_kind='session' AND r.route_key=?)`,
		larkbot.ChannelID, botID, routeKey).Scan(&exists)
	return err == nil && exists
}

func lookupFeishuChatRoute(ctx context.Context, q store.Queryer, botID, scopeKey, agentID string) string {
	if botID == "" || scopeKey == "" {
		return ""
	}
	var chatID string
	err := q.QueryRowContext(ctx, `SELECT r.chat_id FROM channel_routes r JOIN chats c ON c.id=r.chat_id
WHERE r.channel=? AND r.bot_id=? AND r.route_kind='chat' AND r.route_key=? AND (?='' OR c.agent_id=?)`,
		larkbot.ChannelID, botID, scopeKey, agentID, agentID).Scan(&chatID)
	if err != nil {
		return ""
	}
	return chatID
}

func lookupFeishuPrimaryChatID(ctx context.Context, q store.Queryer, botID string) string {
	var chatID string
	_ = q.QueryRowContext(ctx, `SELECT r.chat_id FROM channel_routes r JOIN chats c ON c.id=r.chat_id
WHERE r.channel=? AND r.bot_id=? AND r.route_kind='chat'
ORDER BY CASE WHEN r.route_key=? THEN 0 ELSE 1 END, r.route_key LIMIT 1`,
		larkbot.ChannelID, botID, "bot:"+botID).Scan(&chatID)
	return chatID
}

func lookupFeishuLastMessageAt(ctx context.Context, q store.Queryer, botID string) string {
	var at string
	_ = q.QueryRowContext(ctx, `SELECT COALESCE(MAX(updated_at),'') FROM channel_routes
WHERE channel=? AND bot_id=? AND route_kind='session'`, larkbot.ChannelID, botID).Scan(&at)
	return at
}

func parseFeishuRFC3339(raw string) time.Time {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}
	}
	if ts, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return ts
	}
	if ts, err := time.Parse(time.RFC3339, raw); err == nil {
		return ts
	}
	return time.Time{}
}

func shouldTrackFeishuReceiptRoot(meta feishuDeliveryMeta) bool {
	if meta.ChatType != "group" || meta.RemoteChatID == "" || meta.ReplyTarget == "main" || meta.ReplyTarget == "dm_first" {
		return false
	}
	return meta.RouteMode == "" || meta.RouteMode == "per_thread" || meta.InThread
}

// resolve runs atomically inside sendLocked's write transaction so concurrent
// inbound bursts in the same Feishu chat/thread never race into duplicate Topics.
func (turn *feishuTurn) resolve(ctx context.Context, tx *sql.Tx) (feishuDestination, error) {
	// 1. Fixed Lever topic binding (main timeline of a pinned group).
	// Pinned sessions never auto-rotate on idle; if deleted/wrong-agent, fall through cleanly.
	if turn.pinnedSessionID != "" {
		var chatData, sessionID, sessionKind string
		err := tx.QueryRowContext(ctx, `SELECT c.data, s.id, s.kind
FROM sessions s
JOIN chats c ON c.id = s.chat_id
WHERE s.id = ? AND c.agent_id = ?`,
			turn.pinnedSessionID, turn.agentID).Scan(&chatData, &sessionID, &sessionKind)
		if err == nil {
			var chat model.Chat
			if uerr := json.Unmarshal([]byte(chatData), &chat); uerr == nil && chat.ID != "" && chat.AgentID == turn.agentID {
				turn.usedPinned = true
				title := chat.Title
				if title == "" {
					title = turn.chatTitle
				}
				if sessionKind == "main" {
					return feishuDestination{chat: chat, operation: "main", chatTitle: title}, nil
				}
				return feishuDestination{chat: chat, operation: "reply", sessionID: sessionID, chatTitle: title}, nil
			}
		} else if !errors.Is(err, sql.ErrNoRows) {
			return feishuDestination{}, err
		}
	}

	var chat model.Chat
	// 2. Thread branch inside a pinned group prefers staying inside the pinned chat.
	if turn.pinnedSessionID == "" && turn.pinnedChatID != "" {
		c, err := store.Get[model.Chat](ctx, tx, "SELECT data FROM chats WHERE id=?", turn.pinnedChatID)
		if err == nil && c.AgentID == turn.agentID {
			chat = c
			turn.usedPinned = true
		} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return feishuDestination{}, err
		}
	}
	if chat.ID == "" && turn.scopeKey != "" {
		c, err := store.Get[model.Chat](ctx, tx, `SELECT c.data FROM channel_routes r
JOIN chats c ON c.id=r.chat_id
WHERE r.channel=? AND r.bot_id=? AND r.route_kind='chat' AND r.route_key=?`,
			larkbot.ChannelID, turn.botID, turn.scopeKey)
		if err == nil && c.AgentID == turn.agentID {
			chat = c
		} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return feishuDestination{}, err
		}
	}
	if chat.ID == "" && turn.fallbackChat != "" {
		c, err := store.Get[model.Chat](ctx, tx, "SELECT data FROM chats WHERE id=?", turn.fallbackChat)
		if err == nil && c.AgentID == turn.agentID {
			chat = c
		} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return feishuDestination{}, err
		}
	}

	idleRolled := false
	if chat.ID != "" && turn.routeKey != "" {
		var sessionID, sessionKind, routeUpdatedAt string
		err := tx.QueryRowContext(ctx, `SELECT s.id, s.kind, COALESCE(r.updated_at,'') FROM channel_routes r
JOIN sessions s ON s.id=r.session_id
WHERE r.channel=? AND r.bot_id=? AND r.route_kind='session' AND r.route_key=? AND s.chat_id=?`,
			larkbot.ChannelID, turn.botID, turn.routeKey, chat.ID).Scan(&sessionID, &sessionKind, &routeUpdatedAt)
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
					return feishuDestination{chat: chat, operation: "main", chatTitle: turn.chatTitle}, nil
				}
				return feishuDestination{chat: chat, operation: "reply", sessionID: sessionID, chatTitle: turn.chatTitle}, nil
			}
		} else if !errors.Is(err, sql.ErrNoRows) {
			return feishuDestination{}, err
		}
	}

	if turn.preferMain && !idleRolled {
		hasMain := false
		if chat.ID != "" {
			if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sessions WHERE chat_id=? AND kind='main')", chat.ID).Scan(&hasMain); err != nil {
				return feishuDestination{}, err
			}
		}
		if !hasMain {
			return feishuDestination{chat: chat, operation: "main", chatTitle: turn.chatTitle}, nil
		}
	}
	sessionTitle := turn.sessionTitle
	if idleRolled && sessionTitle != "" {
		sessionTitle = sessionTitle + " · " + time.Now().Format("01/02")
	}
	return feishuDestination{
		chat:         chat,
		operation:    "topic",
		chatTitle:    turn.chatTitle,
		sessionTitle: sessionTitle,
	}, nil
}

func (turn *feishuTurn) record(ctx context.Context, tx *sql.Tx, run model.Run) error {
	turn.recorded = true
	if !turn.usedPinned && turn.scopeKey != "" && run.ChatID != "" {
		if err := upsertFeishuRoute(ctx, tx, turn.botID, "chat", turn.scopeKey, run.ChatID, "", run.CreatedAt); err != nil {
			return err
		}
	}
	if turn.routeKey != "" && run.ChatID != "" && run.SessionID != "" && !(turn.usedPinned && turn.pinnedSessionID != "") {
		if err := upsertFeishuRoute(ctx, tx, turn.botID, "session", turn.routeKey, run.ChatID, run.SessionID, run.CreatedAt); err != nil {
			return err
		}
	}
	meta := turn.meta
	meta.ContextPending = turn.needsContext && run.Status == "queued"
	_, err := tx.ExecContext(ctx, "INSERT INTO feishu_delivery_meta(run_id,data) VALUES(?,?) ON CONFLICT(run_id) DO UPDATE SET data=excluded.data", run.ID, store.JSON(meta))
	return err
}

func (a *App) receiveChannelMessage(ctx context.Context, r *channelRuntime, m plugin.ChannelMessage) (retErr error) {
	// Persistent pre-side-effect deduplication before acquiring App.mu so
	// at-least-once WebSocket redeliveries never duplicate notices, /reset,
	// access requests, or queued turns—even across daemon restarts.
	if m.ID != "" && r != nil && r.botID != "" {
		claimed, err := channelcore.ClaimInbound(ctx, a.Store, larkbot.ChannelID, r.botID, m.ID, channelcore.DefaultInboundDedupTTL)
		if err != nil {
			slog.Warn("Feishu inbound dedup check failed", "bot", r.botID, "message", m.ID, "error", err)
		} else if !claimed {
			return nil
		} else {
			defer func() {
				if retErr != nil {
					_ = channelcore.ReleaseInbound(context.Background(), a.Store, larkbot.ChannelID, r.botID, m.ID)
				}
			}()
		}
	}
	a.mu.Lock()
	f := &a.feishu
	if a.closed || f.runtimes[r.botID] != r || ctx.Err() != nil {
		a.mu.Unlock()
		return ctx.Err()
	}
	idx, existing := a.findFeishuBotLocked(r.botID)
	if idx < 0 {
		a.mu.Unlock()
		return nil
	}
	cfg := *existing
	b := cfg.Binding
	s := cfg.Settings
	normalizeFeishuSettings(&s)

	// 1. Handle /pair command strictly on p2p + user messages when not yet paired.
	if b.ID == "" && strings.HasPrefix(m.Text, "/pair ") {
		if m.ChatType == "p2p" && m.SenderType == "user" {
			if f.pairs == nil {
				f.pairs = make(map[string]channelPair)
			}
			p := f.pairs[cfg.ID]
			if code, ok := strings.CutPrefix(m.Text, "/pair "); ok && p.code != "" && len(p.rejected) < 5 && p.candidate.UserID == "" && time.Now().Before(p.expires) {
				if subtle.ConstantTimeCompare([]byte(p.code), []byte(strings.TrimSpace(code))) == 1 {
					p.candidate = m
				} else {
					p.rejected[m.ID] = true
				}
				f.pairs[cfg.ID] = p
			}
		}
		a.mu.Unlock()
		return nil
	}

	// 2. Bot must be enabled and not a redundant /pair command.
	if !cfg.Enabled || b.Paused || strings.HasPrefix(m.Text, "/pair ") {
		slog.Info("ignored Feishu message", "bot", cfg.ID, "chatType", m.ChatType, "reason", "paused_or_pair")
		a.mu.Unlock()
		return nil
	}

	// 3. Sender validation (blocklist & bot-to-bot trust).
	if m.SenderType != "user" {
		if !s.Advanced.TrustSameOwnerBots || !a.isSameOwnerBotLocked(cfg.ID, m.UserID) {
			a.mu.Unlock()
			return nil
		}
	}
	if slices.Contains(s.Advanced.BlockedUsers, m.UserID) {
		slog.Info("ignored Feishu message", "bot", cfg.ID, "chatType", m.ChatType, "reason", "blocked_user")
		a.mu.Unlock()
		return nil
	}

	isGroup := m.ChatType == "group"
	hasText := strings.TrimSpace(m.Text) != ""
	mentioned := isGroup && isFeishuBotMentioned(cfg, m)
	agentID := cfg.effectiveAgentID()

	// 4. Bot must be bound to an Agent.
	if agentID == "" {
		a.mu.Unlock()
		slog.Warn("rejected Feishu message: no agent bound", "bot", cfg.ID, "chatType", m.ChatType)
		if hasText && m.SenderType == "user" && (!isGroup || mentioned) {
			a.replyFeishuNotice(r, m.ID, "no-agent",
				"此机器人尚未绑定接收消息的 Agent，请在 Lever 中选择对应 Agent 后重试。\nNo Agent is bound to this bot yet. Select a target Agent in Lever and try again.")
		}
		return nil
	}

	// 5. Determine DM vs Group admission, override, trigger, and effective settings.
	var override *model.FeishuChatOverride
	if !isGroup {
		if !canAccessFeishuDM(cfg, s, m) {
			if !hasText {
				a.mu.Unlock()
				return nil
			}
			recorded := false
			if m.SenderType == "user" {
				recorded = a.recordFeishuAccessRequestLocked(cfg.ID, m)
				if recorded {
					a.rememberFeishuUserLocked(cfg.ID, model.FeishuContact{
						OpenID: m.UserID,
						Source: "recent",
					})
					a.scheduleFeishuUserHydrationLocked(r, []string{m.UserID})
				}
			}
			noAdminConfigured := cfg.Binding.ID == "" && len(s.Admins) == 0 && (s.DMAccess == "admin" || (s.DMAccess == "whitelist" && len(s.DMWhitelist) == 0))
			dmAccess := s.DMAccess
			a.mu.Unlock()
			slog.Info("rejected Feishu DM: unauthorized sender", "bot", cfg.ID, "dmAccess", dmAccess, "hasAdmins", len(s.Admins) > 0, "paired", cfg.Binding.ID != "", "recorded", recorded)
			if m.SenderType == "user" {
				if !recorded {
					a.replyFeishuNotice(r, m.ID, "dm-denied",
						"你暂无使用此机器人的私聊权限，当前待审批申请已满，请直接将你的 Open ID 发送给管理员并在 Lever 中授权（你的 Open ID: "+m.UserID+"）。\nYou don't have permission to DM this bot. Pending access requests are currently full; share your Open ID directly with an admin to add you in Lever (your Open ID: "+m.UserID+").")
				} else if noAdminConfigured && dmAccess == "admin" {
					a.replyFeishuNotice(r, m.ID, "dm-denied",
						"此机器人尚未授权管理员，已向 Lever 提交访问申请，请在 Lever 中批准或使用 /pair 配对（你的 Open ID: "+m.UserID+"）。\nNo admin is authorized for this bot yet. Approve the access request in Lever or pair via /pair (your Open ID: "+m.UserID+").")
				} else if noAdminConfigured {
					a.replyFeishuNotice(r, m.ID, "dm-denied",
						"暂无私聊权限：白名单为空，请在 Lever 中搜索联系人授权或调整「私聊调用权限」（你的 Open ID: "+m.UserID+"）。\nNo DM access: allowlist is empty. Authorize a contact or update DM access in Lever (your Open ID: "+m.UserID+").")
				} else {
					a.replyFeishuNotice(r, m.ID, "dm-denied",
						"你暂无使用此机器人的私聊权限，已向管理员提交访问提示，请在 Lever 中一键通过授权（你的 Open ID: "+m.UserID+"）。\nYou don't have permission to DM this bot. Ask an admin to approve your request in Lever (your Open ID: "+m.UserID+").")
				}
			}
			return nil
		}
		// Automatically capture the primary admin's DM binding on their first DM
		// so "Open chat" and "Test" work without a separate /pair step.
		if m.SenderType == "user" && cfg.Binding.ID == "" && isFeishuAdmin(cfg, s, m.UserID) {
			updated := cfg
			ownerName := a.cachedFeishuUserNameLocked(cfg.ID, m.UserID)
			if ownerName == "" {
				ownerName = "DM"
			}
			updated.Binding = channelBinding{
				ID:     ID(),
				Name:   ownerName,
				UserID: m.UserID,
				ChatID: m.ChatID,
				Tenant: m.Tenant,
				Paused: !updated.Enabled,
			}
			bots := append([]feishuBotConfig(nil), f.bots...)
			err := a.Store.Write(ctx, func(tx *sql.Tx) error {
				if err := bindFeishuDMTarget(ctx, tx, &updated, agentID); err != nil {
					return err
				}
				bots[idx] = updated
				return saveFeishuBots(ctx, tx, bots)
			})
			if err == nil {
				f.bots = bots
				cfg = updated
				b = updated.Binding
				a.scheduleFeishuUserHydrationLocked(r, []string{m.UserID})
			}
		}
	} else {
		if !s.GroupEnabled {
			a.mu.Unlock()
			if hasText && mentioned && m.SenderType == "user" {
				slog.Info("rejected Feishu group mention: group disabled", "bot", cfg.ID, "chat", m.ChatID)
				a.replyFeishuNotice(r, m.ID, "group-disabled",
					"此机器人暂未开启群聊功能，请在 Lever 中开启「允许在群聊中使用」。\nGroup chat is disabled for this bot. Enable \"Allow in group chats\" in Lever.")
			}
			return nil
		}
		override = findFeishuChatOverride(s, m.ChatID)
		if s.GroupAccess == "whitelist" && override == nil {
			a.mu.Unlock()
			if hasText && mentioned && m.SenderType == "user" {
				slog.Info("rejected Feishu group mention: chat not in allowlist", "bot", cfg.ID, "chat", m.ChatID)
				a.replyFeishuNotice(r, m.ID, "group-denied",
					"此群尚未加入机器人的允许列表，请在 Lever 中添加该群规则或开启「允许任意群聊」（群 ID: "+m.ChatID+"）。\nThis group is not in the bot's allowlist. Add a group rule or allow any group in Lever (Chat ID: "+m.ChatID+").")
			}
			return nil
		}
	}

	// Remember observed users & mention display names only after DM/group authorization succeeds.
	if m.SenderType == "user" && m.UserID != "" {
		a.rememberFeishuUserLocked(cfg.ID, model.FeishuContact{
			OpenID: m.UserID,
			Source: "recent",
		})
		a.scheduleFeishuUserHydrationLocked(r, []string{m.UserID})
	}
	for _, mention := range m.Mentions {
		if mention.OpenID != "" && mention.OpenID != cfg.BotOpenID && mention.Name != "" {
			a.rememberFeishuUserLocked(cfg.ID, model.FeishuContact{
				OpenID: mention.OpenID,
				Name:   strings.TrimSpace(mention.Name),
				Source: "recent",
			})
		}
	}

	// Cache observed messages from admitted chats as a fast fallback for quote/context resolution.
	cachedBody := m.Text
	if cachedBody != "" {
		cachedBody = expandFeishuMentions(cachedBody, m.Mentions, func(openID string) string {
			return a.cachedFeishuUserNameLocked(cfg.ID, openID)
		})
	} else {
		cachedBody = strings.TrimSpace(m.Summary)
	}
	if cachedBody != "" {
		a.cacheFeishuMessageLocked(cfg.ID, feishuCachedMessage{
			MessageID:  m.ID,
			ChatID:     m.ChatID,
			RootID:     m.RootID,
			ParentID:   m.ParentID,
			ThreadID:   m.ThreadID,
			SenderID:   m.UserID,
			SenderName: a.cachedFeishuUserNameLocked(cfg.ID, m.UserID),
			SenderType: m.SenderType,
			Text:       cachedBody,
			CreateTime: m.CreateTime,
		})
	}

	// Non-text messages (e.g. cards, images, files) are cached for context but do not trigger runs on their own.
	if strings.TrimSpace(m.Text) == "" {
		a.mu.Unlock()
		return nil
	}

	if isGroup {
		mentionMode := s.GroupMention
		if override != nil && override.GroupMention != "" {
			mentionMode = override.GroupMention
		}
		if !a.matchesGroupMention(ctx, cfg, mentionMode, m) {
			a.mu.Unlock()
			return nil
		}
	}

	// 6. Normalize text (strip this bot's @mention while preserving other users' @mentions).
	cleanText := normalizeFeishuMentions(cfg, m.Text, m.Mentions, func(openID string) string {
		return a.cachedFeishuUserNameLocked(cfg.ID, openID)
	})
	if cleanText == "" {
		if m.ParentID != "" || m.RootID != "" || (isGroup && mentioned) {
			cleanText = "请根据引用或当前上下文回答；意图不明确时请询问。"
		} else {
			a.mu.Unlock()
			return nil
		}
	}

	// 7. Admin /reset command clears the active session route in SQLite.
	if cleanText == "/reset" && isFeishuAdmin(cfg, s, m.UserID) {
		if isGroup && m.ThreadID == "" && override != nil && override.SessionMode == "pinned" && override.TargetSessionID != "" {
			_, _, pinnedAlive, _ := a.lookupFeishuLeverTarget(ctx, agentID, override.TargetSessionID)
			if pinnedAlive {
				a.mu.Unlock()
				a.replyFeishuNotice(r, m.ID, "reset", "当前群已固定绑定到指定 Lever 话题，无法通过 /reset 切换；如需更换请在 Lever 飞书机器人设置中修改。")
				return nil
			}
		}
		resetKeys := []string{threadMapKey(m)}
		if !isGroup {
			resetKeys = append(resetKeys, m.ChatID+":dm")
		} else if m.ThreadID == "" {
			resetKeys = append(resetKeys, m.ChatID+":main")
		} else {
			resetKeys = append(resetKeys, threadMapKey(m))
		}
		err := a.Store.Write(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, `DELETE FROM channel_routes
WHERE channel=? AND bot_id=? AND route_kind='session' AND route_key IN (?,?)`,
				larkbot.ChannelID, cfg.ID, resetKeys[0], resetKeys[1])
			return err
		})
		a.mu.Unlock()
		if err != nil {
			slog.Warn("could not persist Feishu /reset state", "bot", cfg.ID, "error", err)
			return err
		}
		a.replyFeishuNotice(r, m.ID, "reset", "已重置当前会话上下文。")
		return nil
	}
	defer a.mu.Unlock()

	// 8. Compute effective settings, prompt, reply style/target, context needs, and route spec.
	var sel *model.Selection
	if s.Selection != nil {
		cp := *s.Selection
		sel = &cp
	}
	if override != nil && override.Selection != nil {
		cp := *override.Selection
		sel = &cp
	}

	replyStyle := s.ReplyStyle
	if override != nil && override.ReplyStyle != "" {
		replyStyle = override.ReplyStyle
	}
	showThinking := s.ShowThinking
	if override != nil && override.ShowThinking != nil {
		showThinking = *override.ShowThinking
	}
	replyTarget := "quote"
	if !isGroup {
		if s.DMMode == "topic" {
			replyTarget = "topic"
		}
	} else {
		replyTarget = s.GroupReplyTarget
		if override != nil && override.GroupReplyTarget != "" {
			replyTarget = override.GroupReplyTarget
		}
	}

	prompt := composeFeishuPrompt(cfg, s, override, isGroup, replyTarget, replyStyle)
	spec := resolveFeishuRouteSpec(cfg, s, override, m, isGroup)
	reactionEmoji := s.Reaction
	reactionDone := s.ReactionDone
	senderTag := isGroup && s.Advanced.SenderTag
	chatLabel := m.ChatID
	if override != nil && override.ChatName != "" {
		chatLabel = override.ChatName
	}

	historyLimit := 0
	if isGroup {
		historyLimit = s.Advanced.HistoryLimit
		if override != nil && override.HistoryLimit != nil {
			historyLimit = *override.HistoryLimit
		}
	}
	needsContext := r.bot != nil && (m.ParentID != "" || m.RootID != "" || historyLimit > 0)

	initialContext := ""
	if !needsContext && senderTag {
		if name := a.cachedFeishuUserNameLocked(cfg.ID, m.UserID); name != "" {
			initialContext = "[发言人: " + name + " (" + m.UserID + ")]"
		} else {
			initialContext = "[发言人 OpenID: " + m.UserID + "]"
		}
	}

	turn := feishuTurn{
		botID:           cfg.ID,
		agentID:         agentID,
		chatTitle:       spec.chatTitle,
		sessionTitle:    spec.sessionTitle,
		scopeKey:        spec.scopeKey,
		routeKey:        spec.routeKey,
		fallbackChat:    spec.fallbackChat,
		pinnedChatID:    spec.pinnedChatID,
		pinnedSessionID: spec.pinnedSessionID,
		idleResetHours:  spec.idleResetHours,
		preferMain:      spec.preferMain,
		needsContext:    needsContext,
		prompt:          prompt,
		context:         initialContext,
		origin: &model.ChannelOrigin{
			Channel:  larkbot.ChannelID,
			ChatID:   m.ChatID,
			ChatName: chatLabel,
			Kind:     m.ChatType,
		},
		meta: feishuDeliveryMeta{
			BotID:         cfg.ID,
			RemoteChatID:  m.ChatID,
			RemoteUserID:  m.UserID,
			ChatType:      m.ChatType,
			ReplyStyle:    replyStyle,
			ShowThinking:  showThinking,
			ReplyTarget:   replyTarget,
			RouteMode:     spec.routeMode,
			InThread:      m.ThreadID != "",
			ReplyMention:  s.ReplyMention,
			HideLocal:     s.Advanced.HideLocalAddresses,
			ApprovalMode:  s.Advanced.ApprovalMode,
			ReactionAck:   reactionEmoji != "",
			ReactionEmoji: reactionEmoji,
			ReactionDone:  reactionDone,
		},
	}

	origin := channelInput{cfg.ID, m.ID, cleanText}
	input := model.SendInput{
		CommandID: cfg.brand() + ":" + hash([3]string{cfg.AppID, m.Tenant, m.ID}),
		AgentID:   agentID,
		Operation: "main",
		Text:      cleanText,
		Delivery:  "queue",
		Selection: sel,
	}

	run, err := a.sendLocked(ctx, input, sendOrigin{channel: &origin, feishu: &turn})
	if err == nil {
		if turn.recorded {
			if reactionEmoji != "" && r.bot != nil {
				runID := run.ID
				msgID := m.ID
				emoji := reactionEmoji
				botClient := r.bot
				a.wg.Add(1)
				go func() {
					defer a.wg.Done()
					rctx, cancel := context.WithTimeout(r.ctx, 6*time.Second)
					defer cancel()
					reactionID, rerr := botClient.AddReaction(rctx, msgID, emoji)
					if rerr != nil {
						slog.Warn("add Feishu ack reaction failed", "bot", cfg.ID, "emoji", emoji, "error", rerr)
						return
					}
					if reactionID != "" {
						_ = a.Store.Write(a.ctx, func(tx *sql.Tx) error {
							_, err := tx.ExecContext(a.ctx, "UPDATE feishu_delivery_meta SET data=json_set(data,'$.reactionId',?) WHERE run_id=?", reactionID, runID)
							return err
						})
					}
				}()
			}
			if turn.needsContext && run.Status == "queued" {
				ctxReq := feishuContextRequest{
					runtime:      r,
					cfg:          cfg,
					message:      m,
					run:          run,
					isGroup:      isGroup,
					historyLimit: historyLimit,
					senderTag:    senderTag,
				}
				a.wg.Add(1)
				go func() {
					defer a.wg.Done()
					a.prepareFeishuContext(ctxReq)
				}()
			}
		}
		return nil
	}

	var userError *Error
	if errors.As(err, &userError) {
		if errors.Is(err, errCommandConflict) {
			return nil
		}
		slog.Warn("Feishu message rejected by Lever", "bot", cfg.ID, "error", err)
		a.replyFeishuNotice(r, m.ID, hash(origin)[:16],
			"请在 Lever 检查 Agent 或恢复对话后重试。\nCheck the Agent or resume the conversation in Lever.")
		return nil
	}
	slog.Error("accept Feishu channel message", "bot", cfg.ID, "error", err)
	return err
}

func bindFeishuDMTarget(ctx context.Context, tx *sql.Tx, bot *feishuBotConfig, agentID string) error {
	scopeKey := feishuChatScopeKey(bot.ID, bot.Settings, bot.Binding.ChatID)
	if existingChat := lookupFeishuChatRoute(ctx, tx, bot.ID, scopeKey, agentID); existingChat != "" {
		bot.Binding.AgentID = agentID
		bot.Binding.LeverChatID = existingChat
		return nil
	}
	return writeFeishuBotTarget(ctx, tx, bot, agentID)
}

func findFeishuChatOverride(s model.FeishuBotSettings, chatID string) *model.FeishuChatOverride {
	for i := range s.ChatOverrides {
		o := s.ChatOverrides[i]
		if o.ChatID == chatID && o.Enabled {
			return &o
		}
	}
	return nil
}

func (a *App) replyFeishuNotice(r *channelRuntime, messageID, key, text string) {
	if r == nil || r.bot == nil || messageID == "" || text == "" {
		return
	}
	a.wg.Add(1)
	go func() {
		defer a.wg.Done()
		rctx, cancel := context.WithTimeout(r.ctx, 10*time.Second)
		defer cancel()
		a.mu.Lock()
		_, cur := a.findFeishuBotLocked(r.botID)
		current := a.feishu.runtimes[r.botID] == r && cur != nil
		a.mu.Unlock()
		if !current {
			return
		}
		if err := r.bot.Reply(rctx, messageID, hash(messageID + "-" + key)[:40], text); err != nil {
			slog.Warn("send Feishu notice reply failed", "bot", r.botID, "kind", key, "error", err)
		}
	}()
}

func isFeishuSelfMention(cfg feishuBotConfig, mention plugin.ChannelMention) bool {
	if cfg.BotOpenID != "" && mention.OpenID == cfg.BotOpenID {
		return true
	}
	if cfg.BotName != "" && strings.EqualFold(mention.Name, cfg.BotName) {
		return true
	}
	return false
}

func isFeishuBotMentioned(cfg feishuBotConfig, m plugin.ChannelMessage) bool {
	for _, mention := range m.Mentions {
		if isFeishuSelfMention(cfg, mention) {
			return true
		}
	}
	return false
}

func (a *App) isSameOwnerBotLocked(selfBotID, senderOpenID string) bool {
	for _, b := range a.feishu.bots {
		if b.ID != selfBotID && b.BotOpenID != "" && b.BotOpenID == senderOpenID {
			return true
		}
	}
	return false
}

func isFeishuAdmin(cfg feishuBotConfig, s model.FeishuBotSettings, userID string) bool {
	if cfg.Binding.UserID != "" && cfg.Binding.UserID == userID {
		return true
	}
	return slices.Contains(s.Admins, userID)
}

func canAccessFeishuDM(cfg feishuBotConfig, s model.FeishuBotSettings, m plugin.ChannelMessage) bool {
	// Paired DM enforces exact tenant + chat match when dmAccess == "admin" and no extra admins configured.
	if cfg.Binding.ID != "" && s.DMAccess == "admin" && len(s.Admins) == 0 {
		return cfg.Binding.UserID == m.UserID && cfg.Binding.ChatID == m.ChatID && cfg.Binding.Tenant == m.Tenant
	}
	if isFeishuAdmin(cfg, s, m.UserID) {
		return true
	}
	switch s.DMAccess {
	case "all":
		return true
	case "whitelist":
		return slices.Contains(s.DMWhitelist, m.UserID)
	default:
		return false
	}
}

func (a *App) matchesGroupMention(ctx context.Context, cfg feishuBotConfig, mode string, m plugin.ChannelMessage) bool {
	botMentioned := isFeishuBotMentioned(cfg, m)
	switch mode {
	case "free":
		return true
	case "yield":
		return botMentioned || len(m.Mentions) == 0
	case "thread_free":
		if botMentioned {
			return true
		}
		if m.RootID != "" && hasFeishuSessionRoute(ctx, a.Store.ReadDB(), cfg.ID, m.ChatID+":"+m.RootID) {
			return true
		}
		return m.ParentID != "" && a.isFeishuBotSentMessageLocked(cfg.ID, m.ParentID)
	default: // "at_only"
		return botMentioned
	}
}

func expandFeishuMentions(text string, mentions []plugin.ChannelMention, lookupName func(openID string) string) string {
	out := strings.TrimSpace(text)
	for _, m := range mentions {
		if m.Key == "" {
			continue
		}
		label := strings.TrimSpace(m.Name)
		if label == "" && lookupName != nil && m.OpenID != "" {
			label = strings.TrimSpace(lookupName(m.OpenID))
		}
		if label == "" {
			label = strings.TrimSpace(m.OpenID)
		}
		if label != "" {
			out = strings.ReplaceAll(out, m.Key, "@"+label)
		}
	}
	return strings.TrimSpace(out)
}

func normalizeFeishuMentions(cfg feishuBotConfig, text string, mentions []plugin.ChannelMention, lookupName func(openID string) string) string {
	out := text
	for _, m := range mentions {
		if isFeishuSelfMention(cfg, m) {
			if m.Key != "" && strings.Contains(out, m.Key) {
				out = strings.ReplaceAll(out, m.Key, "")
			} else if name := strings.TrimSpace(m.Name); name != "" {
				out = strings.ReplaceAll(out, "@"+name, "")
			}
			continue
		}
		if m.Key == "" {
			continue
		}
		label := strings.TrimSpace(m.Name)
		if label == "" && lookupName != nil && m.OpenID != "" {
			label = strings.TrimSpace(lookupName(m.OpenID))
		}
		if label == "" {
			label = strings.TrimSpace(m.OpenID)
		}
		if label != "" {
			out = strings.ReplaceAll(out, m.Key, "@"+label)
		} else {
			out = strings.ReplaceAll(out, m.Key, "")
		}
	}
	return strings.TrimSpace(out)
}

func composeFeishuPrompt(cfg feishuBotConfig, s model.FeishuBotSettings, override *model.FeishuChatOverride, isGroup bool, replyTarget, replyStyle string) string {
	platform := "飞书"
	if cfg.brand() == larkbot.Lark {
		platform = "Lark"
	}
	scope := "私聊"
	if isGroup {
		scope = "群聊"
	}
	var deliveryLine string
	if isGroup && replyTarget == "dm_first" {
		deliveryLine = "本轮由" + platform + "群聊消息触发。你的最终回复（最后一次工具调用之后的可见文本）会由 Lever 自动以机器人身份直接私聊发送给提问人。请直接输出要发送的正文，不要添加代拟引导语或收尾说明（如“可以直接按下面这样回复：”“你可以这样回复：”），不要包装成待复制草稿，也不要再调用外部发消息工具重复发送本轮回复。"
	} else {
		target := scope
		if replyTarget == "topic" {
			target += "话题"
		}
		deliveryLine = "本轮由" + platform + scope + "消息触发。你的最终回复（最后一次工具调用之后的可见文本）会由 Lever 自动以机器人身份直接发送到该" + target + "，会话内成员均可直接看到。请直接输出要发送的正文，不要添加代拟引导语或收尾说明（如“可以直接按下面这样回复：”“你可以这样回复：”），不要包装成待复制草稿，也不要再调用外部发消息工具重复发送本轮回复。"
	}
	parts := []string{deliveryLine}
	if isGroup && s.ReplyMention == "members" {
		if replyStyle == "card" {
			parts = append(parts, "如需在群聊回复中 @ 某位成员，可使用聊天参考资料中给出的 Open ID，格式为 <at id=open_id></at>。")
		} else {
			parts = append(parts, "如需在群聊回复中 @ 某位成员，可使用聊天参考资料中给出的 Open ID，格式为 <at user_id=\"open_id\"></at>。")
		}
	}

	defaultP := strings.TrimSpace(s.DefaultPrompt)
	groupP := ""
	if override != nil {
		groupP = strings.TrimSpace(override.Prompt)
	}
	if groupP != "" && override.PromptMode == "replace" {
		parts = append(parts, groupP)
	} else {
		if defaultP != "" {
			parts = append(parts, defaultP)
		}
		if groupP != "" {
			parts = append(parts, groupP)
		}
	}
	if s.Advanced.HideLocalAddresses {
		parts = append(parts, "不要在回复中暴露本机绝对文件路径、localhost 或内网地址。")
	}
	return strings.Join(parts, "\n\n")
}

func threadMapKey(m plugin.ChannelMessage) string {
	if m.RootID != "" {
		return m.ChatID + ":" + m.RootID
	}
	return m.ChatID + ":" + m.ID
}

type feishuRouteSpec struct {
	scopeKey        string
	chatTitle       string
	routeKey        string
	sessionTitle    string
	fallbackChat    string
	pinnedChatID    string
	pinnedSessionID string
	idleResetHours  int
	routeMode       string
	preferMain      bool
}

func resolveFeishuRouteSpec(cfg feishuBotConfig, s model.FeishuBotSettings, override *model.FeishuChatOverride, m plugin.ChannelMessage, isGroup bool) feishuRouteSpec {
	platform := "Feishu"
	if cfg.brand() == larkbot.Lark {
		platform = "Lark"
	}
	groupLabel := m.ChatID
	if override != nil && override.ChatName != "" {
		groupLabel = override.ChatName
	}

	pairedDM := !isGroup && cfg.Binding.ID != "" && cfg.Binding.ChatID == m.ChatID
	spec := feishuRouteSpec{
		scopeKey: feishuChatScopeKey(cfg.ID, s, m.ChatID),
	}
	if pairedDM {
		spec.fallbackChat = cfg.Binding.LeverChatID
	}
	if s.Advanced.SessionMapping == "per_feishu_chat" {
		if isGroup {
			spec.chatTitle = platform + " · " + groupLabel
		} else {
			spec.chatTitle = platform + " · " + cfg.displayTitle() + " DM"
		}
	} else {
		spec.chatTitle = platform + " · " + cfg.displayTitle()
	}

	if !isGroup {
		spec.sessionTitle = cfg.displayTitle() + " DM"
		if s.DMMode == "topic" {
			spec.routeKey = threadMapKey(m)
			spec.preferMain = false
		} else {
			spec.routeKey = m.ChatID + ":dm"
			spec.preferMain = pairedDM || s.Advanced.SessionMapping != "single_chat_topics"
		}
		return spec
	}

	spec.sessionTitle = groupLabel
	sessionMode := s.GroupSessionMode
	if sessionMode != "per_group" && sessionMode != "per_thread" {
		replyTarget := s.GroupReplyTarget
		if override != nil && override.GroupReplyTarget != "" {
			replyTarget = override.GroupReplyTarget
		}
		if replyTarget == "main" {
			sessionMode = "per_group"
		} else {
			sessionMode = "per_thread"
		}
	}
	if override != nil && override.SessionMode != "" {
		sessionMode = override.SessionMode
	}
	spec.routeMode = sessionMode

	idleHours := s.GroupIdleResetHours
	if override != nil && override.IdleResetHours != nil {
		idleHours = *override.IdleResetHours
	}

	switch sessionMode {
	case "pinned":
		// Fixed binding to an existing Lever topic/session for main-timeline messages;
		// pulling up a Feishu native thread still branches into an independent Lever topic.
		if override != nil {
			spec.pinnedChatID = override.TargetChatID
		}
		if m.ThreadID != "" {
			spec.routeKey = threadMapKey(m)
			spec.preferMain = false
		} else {
			if override != nil && override.TargetSessionID != "" {
				spec.pinnedSessionID = override.TargetSessionID
			}
			// Fallback route if the pinned topic was deleted/archived.
			spec.routeKey = m.ChatID + ":main"
			spec.preferMain = s.Advanced.SessionMapping == "per_feishu_chat"
		}
	case "per_group":
		// Group main timeline shares one continuous Lever topic (independent of Feishu reply placement);
		// pulling up a Feishu native thread branches into an independent Lever topic.
		if m.ThreadID != "" {
			spec.routeKey = threadMapKey(m)
			spec.preferMain = false
		} else {
			spec.routeKey = m.ChatID + ":main"
			spec.idleResetHours = idleHours
			spec.preferMain = s.Advanced.SessionMapping == "per_feishu_chat"
		}
	default: // "per_thread"
		if m.RootID != "" {
			spec.routeKey = m.ChatID + ":" + m.RootID
		} else {
			spec.routeKey = m.ChatID + ":" + m.ID
		}
		spec.preferMain = false
	}
	return spec
}
