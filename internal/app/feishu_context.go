package app

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"lever/internal/model"
	"lever/internal/plugin"
	larkbot "lever/internal/plugin/builtin/lark-bot"
	"lever/internal/store"
)

const (
	feishuMaxCachedChats        = 200
	feishuMaxCachedMsgsPerChat  = 60
	feishuMaxCachedMsgsPerBot   = 1200
	feishuChatMembersTTL        = 5 * time.Minute
	feishuMaxChatMembersTracked = 500
	feishuQuoteMaxRunes         = 2000
	feishuHistoryItemMaxRunes   = 500
	feishuMaxContextBytes       = 32 << 10
)

type feishuCachedMessage struct {
	MessageID  string
	ChatID     string
	RootID     string
	ParentID   string
	ThreadID   string
	SenderID   string
	SenderName string
	SenderType string
	Text       string
	CreateTime string
	FromSelf   bool
}

type feishuBotMsgCache struct {
	byID      map[string]feishuCachedMessage
	order     []string
	byChat    map[string][]string
	chatOrder []string
}

func (a *App) ensureFeishuMsgCacheLocked(botID string) *feishuBotMsgCache {
	if a.feishu.msgCache == nil {
		a.feishu.msgCache = make(map[string]*feishuBotMsgCache)
	}
	c := a.feishu.msgCache[botID]
	if c == nil {
		c = &feishuBotMsgCache{
			byID:   make(map[string]feishuCachedMessage),
			byChat: make(map[string][]string),
		}
		a.feishu.msgCache[botID] = c
	}
	return c
}

func (a *App) cacheFeishuMessageLocked(botID string, msg feishuCachedMessage) {
	if botID == "" || msg.MessageID == "" || msg.Text == "" {
		return
	}
	c := a.ensureFeishuMsgCacheLocked(botID)
	_, existed := c.byID[msg.MessageID]
	c.byID[msg.MessageID] = msg
	if !existed {
		c.order = append(c.order, msg.MessageID)
		if msg.ChatID != "" {
			if _, ok := c.byChat[msg.ChatID]; !ok {
				c.chatOrder = append(c.chatOrder, msg.ChatID)
			}
			list := append(c.byChat[msg.ChatID], msg.MessageID)
			if len(list) > feishuMaxCachedMsgsPerChat {
				list = list[len(list)-feishuMaxCachedMsgsPerChat:]
			}
			c.byChat[msg.ChatID] = list
			for len(c.chatOrder) > feishuMaxCachedChats {
				evictChat := c.chatOrder[0]
				c.chatOrder = c.chatOrder[1:]
				delete(c.byChat, evictChat)
			}
		}
		for len(c.order) > feishuMaxCachedMsgsPerBot {
			evictID := c.order[0]
			c.order = c.order[1:]
			delete(c.byID, evictID)
		}
	}
}

func (a *App) lookupFeishuCachedMessageLocked(botID, messageID string) (feishuCachedMessage, bool) {
	if a.feishu.msgCache == nil || botID == "" || messageID == "" {
		return feishuCachedMessage{}, false
	}
	c := a.feishu.msgCache[botID]
	if c == nil {
		return feishuCachedMessage{}, false
	}
	m, ok := c.byID[messageID]
	return m, ok
}

func (a *App) isFeishuBotSentMessageLocked(botID, messageID string) bool {
	m, ok := a.lookupFeishuCachedMessageLocked(botID, messageID)
	return ok && m.FromSelf
}

func (a *App) lookupFeishuCachedHistoryLocked(botID, chatID, threadID, excludeID string, limit int) []larkbot.MessageDetail {
	if a.feishu.msgCache == nil || botID == "" || chatID == "" || limit <= 0 {
		return nil
	}
	c := a.feishu.msgCache[botID]
	if c == nil {
		return nil
	}
	ids := c.byChat[chatID]
	if len(ids) == 0 {
		return nil
	}
	out := make([]larkbot.MessageDetail, 0, min(len(ids), limit))
	for _, id := range ids {
		if id == excludeID {
			continue
		}
		msg, ok := c.byID[id]
		if !ok || msg.Text == "" {
			continue
		}
		if threadID != "" && msg.ThreadID != threadID {
			continue
		}
		if threadID == "" && msg.ThreadID != "" {
			continue
		}
		out = append(out, msg.toDetail())
	}
	if len(out) > limit {
		out = out[len(out)-limit:]
	}
	return out
}

func (m feishuCachedMessage) toDetail() larkbot.MessageDetail {
	return larkbot.MessageDetail{
		MessageID:  m.MessageID,
		ChatID:     m.ChatID,
		RootID:     m.RootID,
		ParentID:   m.ParentID,
		ThreadID:   m.ThreadID,
		SenderID:   m.SenderID,
		SenderName: m.SenderName,
		SenderType: m.SenderType,
		Text:       m.Text,
		CreateTime: m.CreateTime,
	}
}

func (a *App) shouldFetchFeishuChatMembersLocked(botID, chatID string) bool {
	return a.shouldFetchFeishuChatMembersAtLocked(botID, chatID, time.Now())
}

func (a *App) shouldFetchFeishuChatMembersAtLocked(botID, chatID string, nowTime time.Time) bool {
	if botID == "" || chatID == "" {
		return false
	}
	if a.feishu.chatMembersFetched == nil {
		a.feishu.chatMembersFetched = make(map[string]map[string]time.Time)
	}
	perBot := a.feishu.chatMembersFetched[botID]
	if perBot == nil {
		perBot = make(map[string]time.Time)
		a.feishu.chatMembersFetched[botID] = perBot
	}
	if last, ok := perBot[chatID]; ok && nowTime.Sub(last) < feishuChatMembersTTL {
		return false
	}
	if len(perBot) >= feishuMaxChatMembersTracked {
		pruneTimestampMap(perBot, nowTime, feishuChatMembersTTL, feishuMaxChatMembersTracked-1)
	}
	perBot[chatID] = nowTime
	return true
}

func (a *App) updateFeishuMissingScopes(botID string, addScopes, clearScopes []string) {
	if botID == "" || (len(addScopes) == 0 && len(clearScopes) == 0) {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed {
		return
	}
	idx, existing := a.findFeishuBotLocked(botID)
	if idx < 0 {
		return
	}
	next := append([]string(nil), existing.MissingScopes...)
	if len(clearScopes) > 0 {
		next = slices.DeleteFunc(next, func(s string) bool { return slices.Contains(clearScopes, s) })
	}
	for _, s := range addScopes {
		s = strings.TrimSpace(s)
		if s != "" && !slices.Contains(next, s) {
			next = append(next, s)
		}
	}
	next = filterFeishuMissingScopes(next, existing.Settings)
	if slices.Equal(next, existing.MissingScopes) {
		return
	}
	bots := append([]feishuBotConfig(nil), a.feishu.bots...)
	bots[idx].MissingScopes = next
	wctx, wcancel := context.WithTimeout(a.ctx, 5*time.Second)
	err := a.Store.Write(wctx, func(tx *sql.Tx) error { return saveFeishuBots(wctx, tx, bots) })
	wcancel()
	if err != nil {
		slog.Warn("could not persist updated Feishu missing scopes", "bot", botID, "error", err)
		return
	}
	a.feishu.bots = bots
}

type feishuContextRequest struct {
	runtime      *channelRuntime
	cfg          feishuBotConfig
	message      plugin.ChannelMessage
	run          model.Run
	isGroup      bool
	historyLimit int
	senderTag    bool
}

func (a *App) prepareFeishuContext(req feishuContextRequest) {
	builtContext := ""
	defer func() {
		a.finishFeishuContext(req.run, builtContext)
	}()

	botClient := req.runtime.bot
	if botClient == nil {
		return
	}

	m := req.message
	botID := req.cfg.ID
	wantsHistory := req.isGroup && req.historyLimit > 0

	a.mu.Lock()
	fetchMembers := req.isGroup && a.shouldFetchFeishuChatMembersLocked(botID, m.ChatID)
	a.mu.Unlock()

	fctx, cancel := context.WithTimeout(req.runtime.ctx, 6*time.Second)
	defer cancel()

	var (
		wg                  sync.WaitGroup
		parentDetail        larkbot.MessageDetail
		parentErr           error
		rootDetail          larkbot.MessageDetail
		rootErr             error
		historyDetails      []larkbot.MessageDetail
		histErr             error
		usedThreadContainer bool
		chatMembers         []model.FeishuContact
	)

	if m.ParentID != "" {
		wg.Add(1)
		go func() {
			defer wg.Done()
			parentDetail, parentErr = botClient.GetMessage(fctx, m.ParentID)
		}()
	}

	if m.RootID != "" && m.RootID != m.ParentID {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rootDetail, rootErr = botClient.GetMessage(fctx, m.RootID)
		}()
	}

	if wantsHistory {
		wg.Add(1)
		go func() {
			defer wg.Done()
			fetchLimit := min(req.historyLimit+2, 50)
			if m.ThreadID != "" {
				usedThreadContainer = true
				historyDetails, histErr = botClient.ListMessages(fctx, "thread", m.ThreadID, fetchLimit)
				if histErr != nil && !larkbot.IsScopeError(histErr) {
					usedThreadContainer = false
					historyDetails, histErr = botClient.ListMessages(fctx, "chat", m.ChatID, fetchLimit)
				}
				return
			}
			historyDetails, histErr = botClient.ListMessages(fctx, "chat", m.ChatID, fetchLimit)
		}()
	}

	if fetchMembers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if members, err := botClient.ListChatMembers(fctx, m.ChatID, 200); err == nil {
				chatMembers = members
			}
		}()
	}

	wg.Wait()

	// Collect scope errors and update bot missingScopes automatically.
	var scopeMissing []string
	addMissing := func(scopes ...string) {
		for _, s := range scopes {
			s = strings.TrimSpace(s)
			if s != "" && !slices.Contains(scopeMissing, s) {
				scopeMissing = append(scopeMissing, s)
			}
		}
	}
	collectScopeErr := func(err error, groupHistory bool) bool {
		if !larkbot.IsScopeError(err) {
			return false
		}
		if parsed := larkbot.MissingScopesFromError(err); len(parsed) > 0 {
			addMissing(parsed...)
		} else if groupHistory {
			if larkbot.IsPermissionDeniedError(err) {
				addMissing("im:message.group_msg")
			} else {
				addMissing("im:message:readonly", "im:message.group_msg")
			}
		} else {
			addMissing("im:message:readonly")
		}
		return true
	}

	parentScopeBlocked := m.ParentID != "" && collectScopeErr(parentErr, false)
	rootScopeBlocked := m.RootID != "" && m.RootID != m.ParentID && collectScopeErr(rootErr, false)
	histScopeBlocked := wantsHistory && collectScopeErr(histErr, true)

	singleMsgOK := (m.ParentID != "" && parentErr == nil) || (m.RootID != "" && m.RootID != m.ParentID && rootErr == nil)
	var clearScopes []string
	if wantsHistory && histErr == nil {
		clearScopes = append(clearScopes, "im:message:readonly", "im:message.group_msg")
	} else if singleMsgOK {
		clearScopes = append(clearScopes, "im:message:readonly")
		// A successful single-message lookup proves im:message:readonly is granted,
		// so strip it if a parallel group-history error listed both scopes.
		scopeMissing = slices.DeleteFunc(scopeMissing, func(s string) bool {
			return s == "im:message:readonly"
		})
	}
	if len(scopeMissing) > 0 {
		slog.Warn("Feishu context fetch blocked by missing scopes", "bot", botID, "chat", m.ChatID, "scopes", scopeMissing)
	}
	if len(scopeMissing) > 0 || len(clearScopes) > 0 {
		a.updateFeishuMissingScopes(botID, scopeMissing, clearScopes)
	}

	// Remember resolved member names and mention names, and apply local cache fallback.
	a.mu.Lock()
	for _, member := range chatMembers {
		a.rememberFeishuUserLocked(botID, member)
	}
	rememberDetailUsers := func(d larkbot.MessageDetail) {
		if d.SenderID != "" && d.SenderName != "" && strings.HasPrefix(d.SenderID, "ou_") {
			a.rememberFeishuUserLocked(botID, model.FeishuContact{
				OpenID: d.SenderID,
				Name:   d.SenderName,
				Source: "recent",
			})
		}
		for _, mention := range d.Mentions {
			if mention.OpenID != "" && mention.Name != "" && mention.OpenID != req.cfg.BotOpenID {
				a.rememberFeishuUserLocked(botID, model.FeishuContact{
					OpenID: mention.OpenID,
					Name:   mention.Name,
					Source: "recent",
				})
			}
		}
	}
	rememberDetailUsers(parentDetail)
	rememberDetailUsers(rootDetail)
	for _, item := range historyDetails {
		rememberDetailUsers(item)
	}

	// Recover parent/root from fetched history if GetMessage missed it before falling back to local cache.
	if parentDetail.MessageID == "" && m.ParentID != "" {
		for _, item := range historyDetails {
			if item.MessageID == m.ParentID {
				parentDetail = item
				break
			}
		}
	}
	if rootDetail.MessageID == "" && m.RootID != "" && m.RootID != m.ParentID {
		for _, item := range historyDetails {
			if item.MessageID == m.RootID {
				rootDetail = item
				break
			}
		}
	}

	if parentDetail.MessageID == "" && m.ParentID != "" {
		if cached, ok := a.lookupFeishuCachedMessageLocked(botID, m.ParentID); ok {
			parentDetail = cached.toDetail()
		}
	}
	if rootDetail.MessageID == "" && m.RootID != "" && m.RootID != m.ParentID {
		if cached, ok := a.lookupFeishuCachedMessageLocked(botID, m.RootID); ok {
			rootDetail = cached.toDetail()
		}
	}
	if histErr != nil && len(historyDetails) == 0 && wantsHistory {
		historyDetails = a.lookupFeishuCachedHistoryLocked(botID, m.ChatID, m.ThreadID, m.ID, req.historyLimit)
	}

	// Best-effort resolve display names for key uncached open_ids (current speaker + quoted/root authors).
	var unknownIDs []string
	queueUnknown := func(id string) {
		if !strings.HasPrefix(id, "ou_") || id == req.cfg.BotOpenID || slices.Contains(unknownIDs, id) {
			return
		}
		if a.cachedFeishuUserNameLocked(botID, id) == "" {
			unknownIDs = append(unknownIDs, id)
		}
	}
	if req.senderTag {
		queueUnknown(m.UserID)
	}
	if parentDetail.SenderName == "" {
		queueUnknown(parentDetail.SenderID)
	}
	if rootDetail.SenderName == "" {
		queueUnknown(rootDetail.SenderID)
	}
	for _, item := range historyDetails {
		if len(unknownIDs) >= 5 {
			break
		}
		if item.SenderName == "" {
			queueUnknown(item.SenderID)
		}
	}
	a.mu.Unlock()

	if len(unknownIDs) > 0 && fctx.Err() == nil {
		if len(unknownIDs) > 5 {
			unknownIDs = unknownIDs[:5]
		}
		resolved := make([]model.FeishuContact, 0, len(unknownIDs))
		for _, uid := range unknownIDs {
			if fctx.Err() != nil {
				break
			}
			uctx, ucancel := context.WithTimeout(fctx, 1200*time.Millisecond)
			contact, err := botClient.GetUser(uctx, uid, "open_id")
			ucancel()
			if err != nil {
				if larkbot.IsScopeError(err) {
					break
				}
				continue
			}
			if contact.Name != "" {
				resolved = append(resolved, contact)
			}
		}
		if len(resolved) > 0 {
			a.mu.Lock()
			for _, contact := range resolved {
				a.rememberFeishuUserLocked(botID, contact)
			}
			a.mu.Unlock()
		}
	}

	// Build structured context string under a read snapshot of cached user names.
	a.mu.Lock()
	nameOf := func(openID string) string {
		return a.cachedFeishuUserNameLocked(botID, openID)
	}
	formatAuthor := func(d larkbot.MessageDetail) string {
		if isFeishuSelfSender(req.cfg, d) {
			return req.cfg.displayTitle() + " (本机器人)"
		}
		name := strings.TrimSpace(d.SenderName)
		if name == "" && d.SenderID != "" {
			name = nameOf(d.SenderID)
		}
		if name != "" && d.SenderID != "" {
			return name + " (" + d.SenderID + ")"
		}
		if name != "" {
			return name
		}
		if d.SenderID != "" {
			return d.SenderID
		}
		if d.SenderType != "" {
			return d.SenderType
		}
		return "成员"
	}

	var sections []string
	if req.senderTag {
		if name := nameOf(m.UserID); name != "" {
			sections = append(sections, "[发言人: "+name+" ("+m.UserID+")]")
		} else {
			sections = append(sections, "[发言人 OpenID: "+m.UserID+"]")
		}
	}

	shownIDs := map[string]bool{m.ID: true}
	if parentDetail.MessageID != "" {
		shownIDs[parentDetail.MessageID] = true
		if parentDetail.Deleted {
			sections = append(sections, "[引用消息]\n(原消息已撤回)")
		} else if body := clipFeishuContextRunes(parentDetail.Text, feishuQuoteMaxRunes); body != "" {
			sections = append(sections, "[引用消息]\n"+formatAuthor(parentDetail)+": "+body)
		}
	}
	if rootDetail.MessageID != "" && !shownIDs[rootDetail.MessageID] {
		shownIDs[rootDetail.MessageID] = true
		if rootDetail.Deleted {
			sections = append(sections, "[话题根消息]\n(原消息已撤回)")
		} else if body := clipFeishuContextRunes(rootDetail.Text, feishuQuoteMaxRunes); body != "" {
			sections = append(sections, "[话题根消息]\n"+formatAuthor(rootDetail)+": "+body)
		}
	}

	triggerTS := parseFeishuTimestamp(m.CreateTime)
	var historyLines []string
	for _, item := range historyDetails {
		if item.Deleted || item.Text == "" {
			continue
		}
		if item.MessageID != "" && shownIDs[item.MessageID] {
			continue
		}
		if triggerTS > 0 {
			if itemTS := parseFeishuTimestamp(item.CreateTime); itemTS > triggerTS {
				continue
			}
		}
		if item.MessageID != "" {
			shownIDs[item.MessageID] = true
		}
		body := clipFeishuContextRunes(item.Text, feishuHistoryItemMaxRunes)
		if body == "" {
			continue
		}
		historyLines = append(historyLines, "- "+formatAuthor(item)+": "+body)
	}
	a.mu.Unlock()

	if len(historyLines) > req.historyLimit && req.historyLimit > 0 {
		historyLines = historyLines[len(historyLines)-req.historyLimit:]
	}
	if len(historyLines) > 0 {
		header := "[近期群聊消息]"
		if usedThreadContainer {
			header = "[近期话题消息]"
		}
		sections = append(sections, header+"\n"+strings.Join(historyLines, "\n"))
	}

	// Honest permission hint when quote or group history could not be loaded from Feishu due to missing scopes.
	if len(scopeMissing) > 0 {
		scopeList := strings.Join(scopeMissing, ", ")
		switch {
		case m.ParentID != "" && parentDetail.MessageID == "" && parentScopeBlocked:
			sections = append(sections, "[权限提示]: 当前飞书机器人缺少消息读取权限（"+scopeList+"），未能自动拉取被引用消息的内容。如需查看引用内容，请提示管理员在飞书开放平台开通对应权限并发布新版本。")
		case m.RootID != "" && m.RootID != m.ParentID && rootDetail.MessageID == "" && rootScopeBlocked:
			sections = append(sections, "[权限提示]: 当前飞书机器人缺少消息读取权限（"+scopeList+"），未能自动拉取话题根消息的内容。如需查看前文，请提示管理员在飞书开放平台开通对应权限并发布新版本。")
		case wantsHistory && histScopeBlocked:
			sections = append(sections, "[权限提示]: 当前飞书机器人缺少群聊历史读取权限（"+scopeList+"），未能从飞书拉取完整群聊上下文（仅可能包含机器人此前直接收发过的消息）。如回答依赖群内其他成员的前置消息，请简要提示管理员在飞书开放平台开通对应权限并发布新版本。")
		}
	}

	builtContext = clipFeishuContextBytes(strings.Join(sections, "\n\n"), feishuMaxContextBytes)
}

func (a *App) finishFeishuContext(run model.Run, builtContext string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed {
		return
	}
	err := a.Store.Write(a.ctx, func(tx *sql.Tx) error {
		var meta feishuDeliveryMeta
		if loaded, err := store.Get[feishuDeliveryMeta](a.ctx, tx, "SELECT data FROM feishu_delivery_meta WHERE run_id=?", run.ID); err == nil {
			meta = loaded
		}
		if meta.ContextPending {
			current, err := store.Get[model.Run](a.ctx, tx, "SELECT data FROM runs WHERE id=?", run.ID)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			if err == nil && current.Status == "queued" {
				if builtContext != "" {
					current.ChannelContext = builtContext
				}
				if err := store.SaveRun(tx, current); err != nil {
					return err
				}
			}
		}
		_, err := tx.ExecContext(a.ctx, "UPDATE feishu_delivery_meta SET data=json_set(data,'$.contextPending',json('false')) WHERE run_id=?", run.ID)
		return err
	})
	if err == nil {
		err = a.advanceQueueLocked(run.SessionID)
	}
	if err != nil && a.ctx.Err() == nil {
		slog.Warn("could not finish Feishu channel context", "run", run.ID, "error", err)
	}
}

func isFeishuSelfSender(cfg feishuBotConfig, d larkbot.MessageDetail) bool {
	if cfg.AppID != "" && d.SenderID == cfg.AppID {
		return true
	}
	if cfg.BotOpenID != "" && (d.SenderID == cfg.BotOpenID || d.OpenBotID == cfg.BotOpenID) {
		return true
	}
	return false
}

func parseFeishuTimestamp(raw string) int64 {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || n <= 0 {
		return 0
	}
	return n
}

func clipFeishuContextRunes(s string, maxRunes int) string {
	s = strings.TrimSpace(s)
	if s == "" || maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	count := 0
	for i := range s {
		if count == maxRunes {
			return strings.TrimSpace(s[:i]) + "…"
		}
		count++
	}
	return s
}

func clipFeishuContextBytes(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	end := maxBytes
	for end > 0 && !utf8.RuneStart(s[end]) {
		end--
	}
	return strings.TrimSpace(s[:end]) + "…"
}
