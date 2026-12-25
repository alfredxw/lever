package app

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"log/slog"
	"math/big"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"lever/internal/channelcore"
	"lever/internal/model"
	"lever/internal/plugin"
	larkbot "lever/internal/plugin/builtin/lark-bot"
	"lever/internal/store"
)

// All mutable channel state is guarded by App.mu. The socket and outbound
// requests run outside the lock; each worker belongs to one bot connection.
type feishuChannel struct {
	bots               []feishuBotConfig
	enabled            bool
	started            bool
	runtimes           map[string]*channelRuntime
	pairs              map[string]channelPair
	registration       *feishuRegistration
	userCache          map[string]map[string]feishuCachedUser
	contactCache       map[string]feishuContactDirCache
	accessRequests     map[string][]feishuAccessReqRecord
	hydrating          map[string]map[string]time.Time
	hydrateQueue       []feishuHydrateTask
	hydrateWorkers     int
	hydrateGetUser     func(ctx context.Context, r *channelRuntime, openID string) (model.FeishuContact, error)
	msgCache           map[string]*feishuBotMsgCache
	chatMembersFetched map[string]map[string]time.Time
}

type channelRuntime struct {
	botID        string
	appID        string
	secretID     string
	brand        string
	bot          *larkbot.Bot
	streams      *feishuStreamManager
	supervisor   *channelcore.Supervisor
	ctx          context.Context
	cancel       context.CancelFunc
	state        string
	lastInfoSync time.Time
}

type storedFeishuBotConfig struct {
	feishuBotConfig
	LegacyChatMap   map[string]string `json:"chatMap,omitempty"`
	LegacyThreadMap map[string]string `json:"threadMap,omitempty"`
}

type feishuStoreConfig struct {
	// Legacy single-bot fields; migrated into Bots[0] on load.
	AppID    string         `json:"AppID,omitempty"`
	BotName  string         `json:"BotName,omitempty"`
	SecretID string         `json:"SecretID,omitempty"`
	Brand    string         `json:"Brand,omitempty"`
	Binding  channelBinding `json:"Binding,omitempty"`

	// Multi-bot format.
	Bots []storedFeishuBotConfig `json:"Bots,omitempty"`
}

type feishuSaveConfig struct {
	Bots []feishuBotConfig `json:"Bots,omitempty"`
}

// feishuBotConfig holds only low-frequency static bot settings and DM binding
// metadata (no mutable routing maps). All chat/session routing lives in the
// channel_routes SQLite table.
type feishuBotConfig struct {
	ID            string                  `json:"id"`
	AppID         string                  `json:"appId"`
	BotName       string                  `json:"botName,omitempty"`
	BotOpenID     string                  `json:"botOpenId,omitempty"`
	SecretID      string                  `json:"secretId"`
	Brand         string                  `json:"brand,omitempty"`
	Enabled       bool                    `json:"enabled"`
	Binding       channelBinding          `json:"binding"`
	Settings      model.FeishuBotSettings `json:"settings"`
	MissingScopes []string                `json:"missingScopes,omitempty"`
}

func (b feishuBotConfig) brand() string {
	if b.Brand == "" {
		return larkbot.Feishu
	}
	return b.Brand
}

func (b feishuBotConfig) effectiveAgentID() string {
	if b.Settings.AgentID != "" {
		return b.Settings.AgentID
	}
	return b.Binding.AgentID
}

func (b feishuBotConfig) displayTitle() string {
	if name := strings.TrimSpace(b.Settings.DisplayName); name != "" {
		return name
	}
	if name := strings.TrimSpace(b.BotName); name != "" {
		return name
	}
	return b.AppID
}

type channelBinding struct {
	ID, Name, UserID, ChatID, Tenant string
	AgentID, LeverChatID             string
	Paused                           bool
	LastMessageAt                    string
}

type channelPair struct {
	code      string
	expires   time.Time
	candidate plugin.ChannelMessage
	rejected  map[string]bool
}

type channelInput struct {
	BindingID, MessageID, Text string
}

type feishuDeliveryMeta struct {
	BotID           string `json:"botId"`
	RemoteChatID    string `json:"remoteChatId,omitempty"`
	RemoteUserID    string `json:"remoteUserId,omitempty"`
	ChatType        string `json:"chatType,omitempty"`
	ReplyStyle      string `json:"replyStyle,omitempty"`   // "card" | "text"
	ShowThinking    bool   `json:"showThinking,omitempty"` // Show collapsible thinking/process panel in card replies.
	ReplyTarget     string `json:"replyTarget,omitempty"`  // "topic" | "main" | "quote" | "dm_first"
	RouteMode       string `json:"routeMode,omitempty"`    // "per_group" | "per_thread" | "pinned"
	InThread        bool   `json:"inThread,omitempty"`     // True when the triggering Feishu message arrived inside a Feishu thread.
	ReplyMention    string `json:"replyMention,omitempty"` // "none" | "requester" | "members"
	HideLocal       bool   `json:"hideLocal,omitempty"`
	ApprovalMode    string `json:"approvalMode,omitempty"` // "lever" | "feishu_card"
	ReactionAck     bool   `json:"reactionAck,omitempty"`
	ReactionEmoji   string `json:"reactionEmoji,omitempty"`
	ReactionDone    string `json:"reactionDone,omitempty"`
	ReactionID      string `json:"reactionId,omitempty"`
	ContextPending  bool   `json:"contextPending,omitempty"`
	StreamCardID    string `json:"streamCardId,omitempty"`
	StreamMessageID string `json:"streamMessageId,omitempty"`
	StreamRootID    string `json:"streamRootId,omitempty"`
	StreamThreadID  string `json:"streamThreadId,omitempty"`
}

func defaultFeishuSettings() model.FeishuBotSettings {
	return model.FeishuBotSettings{
		DMMode:              "continuous",
		ReplyStyle:          "card",
		Reaction:            "OnIt",
		ReactionDone:        "DONE",
		GroupEnabled:        false,
		GroupSessionMode:    "per_group",
		GroupIdleResetHours: 0,
		GroupMention:        "thread_free",
		GroupReplyTarget:    "quote",
		DMAccess:            "admin",
		DMWhitelist:         []string{},
		GroupAccess:         "whitelist",
		ReplyMention:        "requester",
		Admins:              []string{},
		ChatOverrides:       []model.FeishuChatOverride{},
		Advanced: model.FeishuBotAdvanced{
			ReactionAck:        true,
			SenderTag:          true,
			HideLocalAddresses: true,
			HistoryLimit:       20,
			TrustSameOwnerBots: false,
			SessionMapping:     "single_chat_topics",
			ApprovalMode:       "lever",
			BlockedUsers:       []string{},
		},
	}
}

func legacyFeishuSettings(agentID, _ string) model.FeishuBotSettings {
	s := defaultFeishuSettings()
	s.AgentID = agentID
	s.ReplyStyle = "text"
	s.Reaction = ""
	s.ReactionDone = ""
	s.GroupEnabled = false
	s.DMAccess = "admin"
	s.ReplyMention = "none"
	s.Advanced.ReactionAck = false
	s.Advanced.SenderTag = false
	s.Advanced.HideLocalAddresses = false
	s.Advanced.HistoryLimit = 0
	return s
}

func applyFeishuPreset(s *model.FeishuBotSettings, preset string) {
	switch preset {
	case "personal":
		s.DMMode = "continuous"
		s.ReplyStyle = "card"
		s.GroupEnabled = false
		s.GroupSessionMode = "per_group"
		s.GroupMention = "at_only"
		s.GroupReplyTarget = "quote"
		s.DMAccess = "admin"
		s.GroupAccess = "whitelist"
		s.ReplyMention = "none"
	case "dev":
		s.DMMode = "continuous"
		s.ReplyStyle = "card"
		s.GroupEnabled = true
		s.GroupSessionMode = "per_thread"
		s.GroupMention = "thread_free"
		s.GroupReplyTarget = "topic"
		s.DMAccess = "all"
		s.GroupAccess = "whitelist"
		s.ReplyMention = "requester"
	case "oncall":
		s.DMMode = "topic"
		s.ReplyStyle = "text"
		s.GroupEnabled = true
		s.GroupSessionMode = "per_group"
		s.GroupMention = "yield"
		s.GroupReplyTarget = "main"
		s.DMAccess = "whitelist"
		s.GroupAccess = "whitelist"
		s.ReplyMention = "members"
	}
}

func hasExplicitFeishuAdvanced(a model.FeishuBotAdvanced) bool {
	return a.ReactionAck ||
		a.SenderTag ||
		a.HideLocalAddresses ||
		a.HistoryLimit != 0 ||
		a.TrustSameOwnerBots ||
		a.SessionMapping != "" ||
		a.ApprovalMode != "" ||
		len(a.BlockedUsers) > 0
}

func resolveFeishuCreateSettings(override *model.FeishuBotSettings, preset, displayName, agentID, fallbackBotName string) model.FeishuBotSettings {
	settings := defaultFeishuSettings()
	if override != nil {
		defaultAdvanced := settings.Advanced
		settings = *override
		if !hasExplicitFeishuAdvanced(override.Advanced) {
			settings.Advanced = defaultAdvanced
		}
	}
	applyFeishuPreset(&settings, preset)
	if name := strings.TrimSpace(displayName); name != "" && name != strings.TrimSpace(fallbackBotName) {
		settings.DisplayName = name
	} else if settings.DisplayName == strings.TrimSpace(fallbackBotName) {
		settings.DisplayName = ""
	}
	if agentID != "" {
		settings.AgentID = agentID
	}
	normalizeFeishuSettings(&settings)
	return settings
}

func normalizeFeishuSettings(s *model.FeishuBotSettings) {
	if s.DMMode != "continuous" && s.DMMode != "topic" {
		s.DMMode = "continuous"
	}
	if s.ReplyStyle != "card" && s.ReplyStyle != "text" {
		s.ReplyStyle = "card"
	}
	if s.GroupMention != "at_only" && s.GroupMention != "thread_free" && s.GroupMention != "yield" && s.GroupMention != "free" {
		s.GroupMention = "thread_free"
	}
	if s.GroupReplyTarget != "topic" && s.GroupReplyTarget != "main" && s.GroupReplyTarget != "quote" {
		s.GroupReplyTarget = "quote"
	}
	if s.GroupSessionMode != "per_group" && s.GroupSessionMode != "per_thread" {
		if s.GroupReplyTarget == "main" {
			s.GroupSessionMode = "per_group"
		} else {
			s.GroupSessionMode = "per_thread"
		}
	}
	if s.GroupIdleResetHours < 0 {
		s.GroupIdleResetHours = 0
	}
	if s.GroupIdleResetHours > 8760 {
		s.GroupIdleResetHours = 8760
	}
	if s.DMAccess != "admin" && s.DMAccess != "whitelist" && s.DMAccess != "all" {
		s.DMAccess = "admin"
	}
	if s.GroupAccess != "whitelist" && s.GroupAccess != "any" {
		s.GroupAccess = "whitelist"
	}
	if s.ReplyMention != "none" && s.ReplyMention != "requester" && s.ReplyMention != "members" {
		s.ReplyMention = "requester"
	}
	s.DisplayName = strings.TrimSpace(s.DisplayName)
	s.DefaultPrompt = strings.TrimSpace(s.DefaultPrompt)
	s.Reaction = strings.TrimSpace(s.Reaction)
	s.ReactionDone = strings.TrimSpace(s.ReactionDone)
	if s.Reaction == "" && s.Advanced.ReactionAck {
		s.Reaction = "OnIt"
		if s.ReactionDone == "" {
			s.ReactionDone = "DONE"
		}
	}
	if s.Reaction == "" {
		s.ReactionDone = ""
		s.Advanced.ReactionAck = false
	} else {
		s.Advanced.ReactionAck = true
	}
	s.DMWhitelist = cleanStringList(s.DMWhitelist)
	s.Admins = cleanStringList(s.Admins)
	s.Advanced.BlockedUsers = cleanStringList(s.Advanced.BlockedUsers)
	if s.Advanced.HistoryLimit < 0 {
		s.Advanced.HistoryLimit = 0
	}
	if s.Advanced.HistoryLimit > 50 {
		s.Advanced.HistoryLimit = 50
	}
	if s.Advanced.SessionMapping != "single_chat_topics" && s.Advanced.SessionMapping != "per_feishu_chat" {
		s.Advanced.SessionMapping = "single_chat_topics"
	}
	if s.Advanced.ApprovalMode != "lever" && s.Advanced.ApprovalMode != "feishu_card" {
		s.Advanced.ApprovalMode = "lever"
	}
	if s.ChatOverrides == nil {
		s.ChatOverrides = []model.FeishuChatOverride{}
	}
	for i := range s.ChatOverrides {
		o := &s.ChatOverrides[i]
		if o.ID == "" {
			o.ID = ID()
		}
		o.ChatID = strings.TrimSpace(o.ChatID)
		o.ChatName = strings.TrimSpace(o.ChatName)
		o.Prompt = strings.TrimSpace(o.Prompt)
		o.TargetChatID = strings.TrimSpace(o.TargetChatID)
		o.TargetSessionID = strings.TrimSpace(o.TargetSessionID)
		o.TargetTitle = strings.TrimSpace(o.TargetTitle)
		if o.SessionMode != "" && o.SessionMode != "per_group" && o.SessionMode != "per_thread" && o.SessionMode != "pinned" {
			o.SessionMode = ""
		}
		if o.SessionMode != "pinned" {
			o.TargetChatID = ""
			o.TargetSessionID = ""
			o.TargetTitle = ""
		}
		if o.IdleResetHours != nil {
			v := *o.IdleResetHours
			if v < 0 {
				v = 0
			} else if v > 8760 {
				v = 8760
			}
			o.IdleResetHours = &v
		}
		if o.HistoryLimit != nil {
			v := *o.HistoryLimit
			if v < 0 {
				v = 0
			} else if v > 50 {
				v = 50
			}
			o.HistoryLimit = &v
		}
		if o.PromptMode != "append" && o.PromptMode != "replace" {
			o.PromptMode = "append"
		}
		if o.GroupMention != "" && o.GroupMention != "at_only" && o.GroupMention != "thread_free" && o.GroupMention != "yield" && o.GroupMention != "free" {
			o.GroupMention = ""
		}
		if o.GroupReplyTarget != "" && o.GroupReplyTarget != "topic" && o.GroupReplyTarget != "main" && o.GroupReplyTarget != "quote" && o.GroupReplyTarget != "dm_first" {
			o.GroupReplyTarget = ""
		}
		if o.ReplyStyle != "" && o.ReplyStyle != "card" && o.ReplyStyle != "text" {
			o.ReplyStyle = ""
		}
	}
}

func validateFeishuSettings(s model.FeishuBotSettings) error {
	if utf8.RuneCountInString(s.DisplayName) > 80 {
		return invalid("Bot display name must be at most 80 characters")
	}
	if utf8.RuneCountInString(s.DefaultPrompt) > 4000 || strings.ContainsRune(s.DefaultPrompt, '\x00') {
		return invalid("Bot instructions must be at most 4000 characters and contain no NUL characters")
	}
	if err := validateSelection(s.Selection); err != nil {
		return err
	}
	if s.Reaction != "" && !personalReaction.MatchString(s.Reaction) {
		return invalid("Invalid Feishu reaction emoji key")
	}
	if s.ReactionDone != "" && !personalReaction.MatchString(s.ReactionDone) {
		return invalid("Invalid Feishu completion reaction emoji key")
	}
	if len(s.DMWhitelist) > 256 || len(s.Admins) > 64 || len(s.Advanced.BlockedUsers) > 256 || len(s.ChatOverrides) > 128 {
		return invalid("Too many entries in bot access or group rules")
	}
	seenChats := make(map[string]bool, len(s.ChatOverrides))
	for _, o := range s.ChatOverrides {
		if o.ChatID == "" || len(o.ChatID) > 128 {
			return invalid("Every group rule must specify a valid Feishu chat ID")
		}
		if seenChats[o.ChatID] {
			return invalid("Duplicate group rule for chat " + o.ChatID)
		}
		seenChats[o.ChatID] = true
		if utf8.RuneCountInString(o.Prompt) > 4000 || strings.ContainsRune(o.Prompt, '\x00') {
			return invalid("Group instructions must be at most 4000 characters")
		}
		if err := validateSelection(o.Selection); err != nil {
			return err
		}
	}
	return nil
}

func cleanStringList(items []string) []string {
	out := make([]string, 0, len(items))
	seen := make(map[string]bool, len(items))
	for _, raw := range items {
		item := strings.TrimSpace(raw)
		if item == "" || len(item) > 128 || seen[item] {
			continue
		}
		seen[item] = true
		out = append(out, item)
	}
	return out
}

// loadFeishuBots loads static bot configs and performs idempotent one-time
// v0.2.0 migration: moves legacy ChatMap/ThreadMap into channel_routes,
// normalizes channel_deliveries.binding_id to stable bot.ID, and clears stale
// queuePaused flags on headless channel sessions.
func (a *App) loadFeishuBots(ctx context.Context) ([]feishuBotConfig, error) {
	var hasPausedChannel bool
	_ = a.Store.ReadDB().QueryRowContext(ctx, `SELECT EXISTS(
SELECT 1 FROM sessions s JOIN chats c ON c.id=s.chat_id
WHERE json_extract(s.data,'$.queuePaused')=1
  AND (json_type(s.data,'$.channel')='object' OR coalesce(json_extract(c.data,'$.source'),'')='channel'))`).Scan(&hasPausedChannel)

	stored, err := store.Get[feishuStoreConfig](ctx, a.Store.ReadDB(), "SELECT data FROM channel_connections WHERE kind=?", larkbot.ChannelID)
	if errors.Is(err, sql.ErrNoRows) {
		if hasPausedChannel {
			if err := a.unstickPausedChannelSessions(ctx); err != nil {
				return nil, err
			}
		}
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	needsConfigRewrite := false
	var rawBots []storedFeishuBotConfig
	if len(stored.Bots) == 0 && stored.SecretID != "" {
		botID := stored.Binding.ID
		if botID == "" {
			botID = "feishu-primary"
		}
		rawBots = []storedFeishuBotConfig{{
			feishuBotConfig: feishuBotConfig{
				ID:       botID,
				AppID:    stored.AppID,
				BotName:  stored.BotName,
				SecretID: stored.SecretID,
				Brand:    stored.Brand,
				Enabled:  !stored.Binding.Paused,
				Binding:  stored.Binding,
				Settings: legacyFeishuSettings(stored.Binding.AgentID, stored.BotName),
			},
		}}
		needsConfigRewrite = true
	} else {
		rawBots = stored.Bots
	}

	bots := make([]feishuBotConfig, len(rawBots))
	needsMigration := needsConfigRewrite || hasPausedChannel
	for i := range rawBots {
		b := rawBots[i].feishuBotConfig
		if b.ID == "" {
			b.ID = ID()
			needsConfigRewrite = true
			needsMigration = true
		}
		normalizeFeishuSettings(&b.Settings)
		if b.Settings.AgentID == "" && b.Binding.AgentID != "" {
			b.Settings.AgentID = b.Binding.AgentID
		}
		bots[i] = b
		if len(rawBots[i].LegacyChatMap) > 0 || len(rawBots[i].LegacyThreadMap) > 0 {
			needsConfigRewrite = true
			needsMigration = true
		}
		if b.Binding.ID != "" && b.Binding.ID != b.ID {
			var legacyDelivery bool
			_ = a.Store.ReadDB().QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM channel_deliveries WHERE binding_id=?)", b.Binding.ID).Scan(&legacyDelivery)
			if legacyDelivery {
				needsMigration = true
			}
		}
		if b.Binding.LeverChatID != "" {
			scopeKey := feishuChatScopeKey(b.ID, b.Settings, b.Binding.ChatID)
			if lookupFeishuChatRoute(ctx, a.Store.ReadDB(), b.ID, scopeKey, "") == "" {
				var chatExists bool
				_ = a.Store.ReadDB().QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM chats WHERE id=?)", b.Binding.LeverChatID).Scan(&chatExists)
				if chatExists {
					needsMigration = true
				}
			}
			if b.Binding.ChatID != "" && !hasFeishuSessionRoute(ctx, a.Store.ReadDB(), b.ID, b.Binding.ChatID+":dm") {
				var hasMain bool
				_ = a.Store.ReadDB().QueryRowContext(ctx, `SELECT EXISTS(
SELECT 1 FROM sessions s JOIN chats c ON c.id=s.chat_id
WHERE s.chat_id=? AND s.kind='main'
 AND (COALESCE(json_extract(c.data,'$.channel'),'')<>'' OR COALESCE(json_extract(c.data,'$.source'),'')='channel')
)`, b.Binding.LeverChatID).Scan(&hasMain)
				if hasMain {
					needsMigration = true
				}
			}
		}
	}

	if !needsMigration {
		return bots, nil
	}

	if err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		ts := now()
		for i := range rawBots {
			b := bots[i]
			for scopeKey, chatID := range rawBots[i].LegacyChatMap {
				if scopeKey == "" || chatID == "" {
					continue
				}
				var exists bool
				if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM chats WHERE id=?)", chatID).Scan(&exists); err != nil {
					return err
				}
				if exists {
					if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO channel_routes(channel,bot_id,route_kind,route_key,chat_id,session_id,updated_at)
VALUES(?,?,?,?,?,?,?)`, larkbot.ChannelID, b.ID, "chat", scopeKey, chatID, "", ts); err != nil {
						return err
					}
				}
			}
			for threadKey, sessionID := range rawBots[i].LegacyThreadMap {
				if threadKey == "" || sessionID == "" {
					continue
				}
				var chatID string
				err := tx.QueryRowContext(ctx, "SELECT chat_id FROM sessions WHERE id=?", sessionID).Scan(&chatID)
				if errors.Is(err, sql.ErrNoRows) {
					continue
				}
				if err != nil {
					return err
				}
				if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO channel_routes(channel,bot_id,route_kind,route_key,chat_id,session_id,updated_at)
VALUES(?,?,?,?,?,?,?)`, larkbot.ChannelID, b.ID, "session", threadKey, chatID, sessionID, ts); err != nil {
					return err
				}
			}
			if b.Binding.LeverChatID != "" {
				var exists bool
				if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM chats WHERE id=?)", b.Binding.LeverChatID).Scan(&exists); err != nil {
					return err
				}
				if exists {
					scopeKey := feishuChatScopeKey(b.ID, b.Settings, b.Binding.ChatID)
					if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO channel_routes(channel,bot_id,route_kind,route_key,chat_id,session_id,updated_at)
VALUES(?,?,?,?,?,?,?)`, larkbot.ChannelID, b.ID, "chat", scopeKey, b.Binding.LeverChatID, "", ts); err != nil {
						return err
					}
					if b.Binding.ChatID != "" {
						var mainSessID string
						err := tx.QueryRowContext(ctx, `SELECT s.id FROM sessions s JOIN chats c ON c.id=s.chat_id
WHERE s.chat_id=? AND s.kind='main'
 AND (COALESCE(json_extract(c.data,'$.channel'),'')<>'' OR COALESCE(json_extract(c.data,'$.source'),'')='channel')
LIMIT 1`, b.Binding.LeverChatID).Scan(&mainSessID)
						if err == nil && mainSessID != "" {
							updatedAt := b.Binding.LastMessageAt
							if updatedAt == "" {
								updatedAt = ts
							}
							if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO channel_routes(channel,bot_id,route_kind,route_key,chat_id,session_id,updated_at)
VALUES(?,?,?,?,?,?,?)`, larkbot.ChannelID, b.ID, "session", b.Binding.ChatID+":dm", b.Binding.LeverChatID, mainSessID, updatedAt); err != nil {
								return err
							}
						} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
							return err
						}
					}
				}
			}
			if b.Binding.ID != "" && b.Binding.ID != b.ID {
				if _, err := tx.ExecContext(ctx, "UPDATE channel_deliveries SET binding_id=? WHERE binding_id=?", b.ID, b.Binding.ID); err != nil {
					return err
				}
			}
		}
		if hasPausedChannel {
			if _, err := tx.ExecContext(ctx, `UPDATE sessions SET data=json_set(data,'$.queuePaused',json('false'))
WHERE json_extract(data,'$.queuePaused')=1
  AND (
    json_type(data,'$.channel')='object'
    OR chat_id IN (SELECT id FROM chats WHERE coalesce(json_extract(data,'$.source'),'')='channel')
  )`); err != nil {
				return err
			}
		}
		if needsConfigRewrite {
			if err := saveFeishuBots(ctx, tx, bots); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return nil, err
	}
	return bots, nil
}

func (a *App) unstickPausedChannelSessions(ctx context.Context) error {
	return a.Store.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE sessions SET data=json_set(data,'$.queuePaused',json('false'))
WHERE json_extract(data,'$.queuePaused')=1
  AND (
    json_type(data,'$.channel')='object'
    OR chat_id IN (SELECT id FROM chats WHERE coalesce(json_extract(data,'$.source'),'')='channel')
  )`)
		return err
	})
}

func saveFeishuBots(ctx context.Context, tx *sql.Tx, bots []feishuBotConfig) error {
	payload := feishuSaveConfig{Bots: bots}
	_, err := tx.ExecContext(ctx, "INSERT INTO channel_connections(kind,data) VALUES(?,?) ON CONFLICT(kind) DO UPDATE SET data=excluded.data", larkbot.ChannelID, store.JSON(payload))
	return err
}

func deleteFeishuBotRoutes(ctx context.Context, tx *sql.Tx, botID string) error {
	if botID == "" {
		return nil
	}
	_, err := tx.ExecContext(ctx, "DELETE FROM channel_routes WHERE channel=? AND bot_id=?", larkbot.ChannelID, botID)
	return err
}

func (a *App) findFeishuBotLocked(id string) (int, *feishuBotConfig) {
	for i := range a.feishu.bots {
		if a.feishu.bots[i].ID == id {
			return i, &a.feishu.bots[i]
		}
	}
	return -1, nil
}

func (a *App) StartChannels() {
	a.mu.Lock()
	if a.closed || a.feishu.started {
		a.mu.Unlock()
		return
	}
	a.feishu.started = true
	a.resumePersonalLocked("")
	p, err := store.Get[model.Plugin](a.ctx, a.Store.DB, "SELECT data FROM plugins WHERE id=?", larkbot.PluginID)
	if err != nil {
		slog.Error("load Feishu plugin state", "error", err)
		a.mu.Unlock()
		a.startBotChannels()
		return
	}
	a.feishu.enabled = p.Installed && p.Enabled
	a.syncFeishuRuntimesLocked()
	a.mu.Unlock()
	a.startBotChannels()
}

func (a *App) syncFeishuRuntimesLocked() {
	f := &a.feishu
	if f.runtimes == nil {
		f.runtimes = make(map[string]*channelRuntime)
	}
	if a.closed || !f.started || !f.enabled {
		for id, rt := range f.runtimes {
			rt.cancel()
			delete(f.runtimes, id)
		}
		return
	}
	active := make(map[string]bool, len(f.bots))
	for _, b := range f.bots {
		if b.SecretID == "" {
			continue
		}
		active[b.ID] = true
		existing := f.runtimes[b.ID]
		if existing != nil && existing.secretID == b.SecretID && existing.appID == b.AppID && existing.brand == b.brand() {
			continue
		}
		a.startFeishuBotRuntimeLocked(b)
	}
	for id, rt := range f.runtimes {
		if !active[id] {
			rt.cancel()
			delete(f.runtimes, id)
		}
	}
}

func (a *App) startFeishuBotRuntimeLocked(cfg feishuBotConfig) {
	f := &a.feishu
	if f.runtimes == nil {
		f.runtimes = make(map[string]*channelRuntime)
	}
	if prev := f.runtimes[cfg.ID]; prev != nil {
		prev.cancel()
		delete(f.runtimes, cfg.ID)
	}
	if a.closed || !f.started || !f.enabled || cfg.SecretID == "" {
		return
	}
	ctx, cancel := context.WithCancel(a.ctx)
	r := &channelRuntime{
		botID:    cfg.ID,
		appID:    cfg.AppID,
		secretID: cfg.SecretID,
		brand:    cfg.brand(),
		ctx:      ctx,
		cancel:   cancel,
		state:    "connecting",
	}
	f.runtimes[cfg.ID] = r
	secret, err := a.readFeishuSecret(cfg.SecretID)
	if err != nil {
		r.state = "credentials_missing"
		return
	}
	bot := larkbot.New(cfg.AppID, secret, cfg.brand())
	r.bot = bot
	r.streams = newFeishuStreamManager()
	r.lastInfoSync = time.Now()
	setState := func(state string) {
		a.mu.Lock()
		defer a.mu.Unlock()
		if f.runtimes[r.botID] == r && ctx.Err() == nil {
			r.state = state
		}
	}
	r.supervisor = channelcore.NewSupervisor(func(state string, err error) {
		setState(state)
	})
	a.scheduleFeishuUserHydrationLocked(r, collectBotUserIDs(cfg))
	a.wg.Add(4)
	go func() {
		defer a.wg.Done()
		channelcore.WatchSleepJump(ctx, 5*time.Second, 20*time.Second, r.supervisor.Wake)
	}()
	go func() {
		defer a.wg.Done()
		a.refreshFeishuBotInfo(r, bot)
		err := r.supervisor.Run(ctx, func(genCtx context.Context, markHealthy func()) error {
			return r.bot.Listen(genCtx, func(state string) {
				if state == "online" {
					markHealthy()
				}
				setState(state)
			}, func(msgCtx context.Context, message plugin.ChannelMessage) error {
				return a.receiveChannelMessage(msgCtx, r, message)
			})
		})
		if err != nil && ctx.Err() == nil {
			setState("error")
			cancel()
		}
	}()
	go func() {
		defer a.wg.Done()
		a.runChannelDeliveries(r)
	}()
	go func() {
		defer a.wg.Done()
		a.runFeishuStreams(r)
	}()
}

func syncFeishuBotInfoUpdate(current feishuBotConfig, name, openID string) (feishuBotConfig, bool) {
	name = strings.TrimSpace(name)
	openID = strings.TrimSpace(openID)
	updated := current
	changed := false
	if name != "" {
		// If DisplayName was previously auto-copied from the old Feishu BotName,
		// clear it so Lever automatically stays in sync with Feishu's live bot name.
		if updated.Settings.DisplayName != "" && updated.Settings.DisplayName == strings.TrimSpace(current.BotName) {
			updated.Settings.DisplayName = ""
			changed = true
		}
		if name != updated.BotName {
			updated.BotName = name
			changed = true
		}
	}
	if openID != "" && openID != updated.BotOpenID {
		updated.BotOpenID = openID
		changed = true
	}
	return updated, changed
}

func feishuPlatformLabel(brand string) string {
	if brand == larkbot.Lark {
		return "Lark"
	}
	return "Feishu"
}

func syncFeishuBotChatTitlesTx(ctx context.Context, tx *sql.Tx, prev, next feishuBotConfig) error {
	oldTitle := strings.TrimSpace(prev.displayTitle())
	newTitle := strings.TrimSpace(next.displayTitle())
	if newTitle == "" || (oldTitle == newTitle && prev.brand() == next.brand()) {
		return nil
	}
	oldTitles := map[string]bool{}
	oldDMTitles := map[string]bool{}
	for _, label := range []string{oldTitle, strings.TrimSpace(prev.BotName)} {
		if label == "" {
			continue
		}
		for _, plat := range []string{"Feishu", "Lark"} {
			oldTitles[plat+" · "+label] = true
			oldDMTitles[plat+" · "+label+" DM"] = true
		}
	}

	chatIDs := map[string]bool{}
	if next.Binding.LeverChatID != "" {
		chatIDs[next.Binding.LeverChatID] = true
	}
	rows, err := tx.QueryContext(ctx,
		"SELECT DISTINCT chat_id FROM channel_routes WHERE channel=? AND bot_id=? AND route_kind='chat' AND chat_id!=''",
		larkbot.ChannelID, next.ID,
	)
	if err != nil {
		return err
	}
	for rows.Next() {
		var cid string
		if err := rows.Scan(&cid); err != nil {
			rows.Close()
			return err
		}
		if cid != "" {
			chatIDs[cid] = true
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()

	newPlat := feishuPlatformLabel(next.brand())
	for cid := range chatIDs {
		chat, err := store.Get[model.Chat](ctx, tx, "SELECT data FROM chats WHERE id=?", cid)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			return err
		}
		if chat.Source != "channel" || chat.Channel != larkbot.ChannelID {
			continue
		}
		var targetTitle string
		if oldTitles[chat.Title] {
			targetTitle = newPlat + " · " + newTitle
		} else if oldDMTitles[chat.Title] {
			targetTitle = newPlat + " · " + newTitle + " DM"
		} else {
			continue
		}
		if targetTitle == chat.Title {
			continue
		}
		chat.Title = targetTitle
		if _, err := tx.ExecContext(ctx, "UPDATE chats SET data=? WHERE id=?", store.JSON(chat), chat.ID); err != nil {
			return err
		}
		if err := store.Event(tx, model.Event{Type: "chats", ChatID: chat.ID}); err != nil {
			return err
		}
	}
	return nil
}

func (a *App) refreshFeishuBotInfo(r *channelRuntime, bot *larkbot.Bot) {
	verifyCtx, cancel := context.WithTimeout(r.ctx, 10*time.Second)
	defer cancel()
	name, openID, err := bot.VerifyInfo(verifyCtx)
	if err != nil || (name == "" && openID == "") {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.feishu.runtimes[r.botID] != r || r.ctx.Err() != nil {
		return
	}
	idx, current := a.findFeishuBotLocked(r.botID)
	if idx < 0 {
		return
	}
	prev := *current
	updated, changed := syncFeishuBotInfoUpdate(prev, name, openID)
	if !changed {
		return
	}
	bots := append([]feishuBotConfig(nil), a.feishu.bots...)
	bots[idx] = updated
	if err := a.Store.Write(r.ctx, func(tx *sql.Tx) error {
		if err := saveFeishuBots(r.ctx, tx, bots); err != nil {
			return err
		}
		return syncFeishuBotChatTitlesTx(r.ctx, tx, prev, updated)
	}); err != nil {
		slog.Warn("could not save Lark Bot info", "bot", r.botID, "error", err)
		return
	}
	a.feishu.bots = bots
}

func (a *App) FeishuChannel() model.ChannelView {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.closed && a.feishu.enabled {
		nowTime := time.Now()
		for _, rt := range a.feishu.runtimes {
			if rt == nil || rt.bot == nil || rt.state != "online" {
				continue
			}
			if nowTime.Sub(rt.lastInfoSync) < time.Minute {
				continue
			}
			rt.lastInfoSync = nowTime
			a.wg.Add(1)
			go func(r *channelRuntime, b *larkbot.Bot) {
				defer a.wg.Done()
				a.refreshFeishuBotInfo(r, b)
			}(rt, rt.bot)
		}
	}
	return a.feishuViewLocked()
}

func (a *App) feishuViewLocked() model.ChannelView {
	f := &a.feishu
	v := model.ChannelView{
		Enabled:    f.enabled,
		Connection: "offline",
	}
	if f.registration != nil {
		registration := f.registration.state
		v.Registration = &registration
	}
	if len(f.bots) > 0 {
		v.Bots = make([]model.FeishuBotView, 0, len(f.bots))
		for _, cfg := range f.bots {
			bv := a.botViewLocked(cfg)
			v.Bots = append(v.Bots, bv)
		}
		primary := v.Bots[0]
		v.Configured = true
		v.Connection = primary.Connection
		v.AppID = primary.AppID
		v.Brand = primary.Brand
		v.BotName = primary.BotName
		v.OwnerName = primary.OwnerName
		v.AgentID = primary.Settings.AgentID
		v.ChatID = primary.ChatID
		v.Paused = !primary.Enabled
		v.PairCode = primary.PairCode
		v.PairCandidate = primary.PairCandidate
		v.PairLocked = primary.PairLocked
		v.LastMessageAt = primary.LastMessageAt
	}
	return v
}

func (a *App) botViewLocked(cfg feishuBotConfig) model.FeishuBotView {
	settings := cfg.Settings
	normalizeFeishuSettings(&settings)
	if settings.AgentID == "" {
		settings.AgentID = cfg.Binding.AgentID
	}
	conn := "offline"
	if rt := a.feishu.runtimes[cfg.ID]; rt != nil {
		conn = rt.state
	}
	lastMessageAt := lookupFeishuLastMessageAt(a.ctx, a.Store.ReadDB(), cfg.ID)
	if lastMessageAt == "" {
		lastMessageAt = cfg.Binding.LastMessageAt
	}
	hasRoute := cfg.Binding.ID != "" || cfg.Binding.LeverChatID != "" || lastMessageAt != "" || lookupFeishuPrimaryChatID(a.ctx, a.Store.ReadDB(), cfg.ID) != ""
	chatID := ""
	if hasRoute && settings.AgentID != "" {
		if canonical, err := canonicalAgentMainChat(a.ctx, a.Store.ReadDB(), settings.AgentID); err == nil && canonical.ID != "" {
			chatID = canonical.ID
		}
	}
	if chatID == "" {
		chatID = cfg.Binding.LeverChatID
	}
	if chatID == "" {
		chatID = lookupFeishuPrimaryChatID(a.ctx, a.Store.ReadDB(), cfg.ID)
	}
	dmSessionID := ""
	if cfg.Binding.ChatID != "" {
		_ = a.Store.ReadDB().QueryRowContext(a.ctx, `SELECT r.session_id FROM channel_routes r
JOIN sessions s ON s.id=r.session_id
WHERE r.channel=? AND r.bot_id=? AND r.route_kind='session' AND r.route_key=? AND s.kind='topic'
  AND (?='' OR s.chat_id=?)
ORDER BY r.updated_at DESC LIMIT 1`,
			larkbot.ChannelID, cfg.ID, cfg.Binding.ChatID+":dm", chatID, chatID).Scan(&dmSessionID)
	}
	if dmSessionID == "" {
		_ = a.Store.ReadDB().QueryRowContext(a.ctx, `SELECT r.session_id FROM channel_routes r
JOIN sessions s ON s.id=r.session_id
WHERE r.channel=? AND r.bot_id=? AND r.route_kind='session' AND r.route_key LIKE '%:dm' AND s.kind='topic'
  AND (?='' OR s.chat_id=?)
ORDER BY r.updated_at DESC LIMIT 1`,
			larkbot.ChannelID, cfg.ID, chatID, chatID).Scan(&dmSessionID)
	}
	ownerName := cfg.Binding.Name
	if (ownerName == "" || ownerName == "DM") && cfg.Binding.UserID != "" {
		if cached := a.cachedFeishuUserNameLocked(cfg.ID, cfg.Binding.UserID); cached != "" {
			ownerName = cached
		}
	}
	bv := model.FeishuBotView{
		ID:              cfg.ID,
		AppID:           cfg.AppID,
		Brand:           cfg.brand(),
		BotName:         cfg.BotName,
		Enabled:         cfg.Enabled,
		Connection:      conn,
		OwnerName:       ownerName,
		ChatID:          chatID,
		DMSessionID:     dmSessionID,
		Paired:          cfg.Binding.ID != "",
		LastMessageAt:   lastMessageAt,
		MissingScopes:   filterFeishuMissingScopes(cfg.MissingScopes, settings),
		PendingRequests: a.pendingRequestsForBotLocked(cfg.ID),
		KnownUsers:      a.knownUsersForBotLocked(cfg, settings),
		Settings:        settings,
	}
	if p, ok := a.feishu.pairs[cfg.ID]; ok && time.Now().Before(p.expires) {
		bv.PairLocked = len(p.rejected) >= 5
		if p.candidate.UserID != "" {
			bv.PairCandidate = p.candidate.UserID
		} else if !bv.PairLocked {
			bv.PairCode = p.code
		}
	}
	return bv
}

type feishuScopeRequirements struct {
	groupRead bool // im:chat:read, im:message.group_at_msg:readonly
	groupMsg  bool // im:message.group_msg (non-@ group triggers or group history > 0)
	cardKit   bool // cardkit:card:write (Card 2.0 streaming)
	reactions bool // im:message.reactions:write_only
}

func feishuGroupRuleNeedsGroupMsg(mention string, historyLimit int) bool {
	return mention != "at_only" || historyLimit > 0
}

func feishuBotScopeRequirements(s model.FeishuBotSettings) feishuScopeRequirements {
	normalizeFeishuSettings(&s)
	req := feishuScopeRequirements{
		groupRead: s.GroupEnabled,
		cardKit:   s.ReplyStyle != "text",
		reactions: s.Reaction != "",
	}
	if s.GroupEnabled {
		hasEnabledOverride := false
		for _, o := range s.ChatOverrides {
			if !o.Enabled {
				continue
			}
			hasEnabledOverride = true
			mention := s.GroupMention
			if o.GroupMention != "" {
				mention = o.GroupMention
			}
			history := s.Advanced.HistoryLimit
			if o.HistoryLimit != nil {
				history = *o.HistoryLimit
			}
			if feishuGroupRuleNeedsGroupMsg(mention, history) {
				req.groupMsg = true
			}
			if o.ReplyStyle == "card" {
				req.cardKit = true
			}
		}
		if s.GroupAccess == "any" || !hasEnabledOverride {
			if feishuGroupRuleNeedsGroupMsg(s.GroupMention, s.Advanced.HistoryLimit) {
				req.groupMsg = true
			}
		}
	}
	return req
}

func feishuGroupMsgProbeChatID(s model.FeishuBotSettings) string {
	normalizeFeishuSettings(&s)
	fallback := ""
	for _, o := range s.ChatOverrides {
		if !o.Enabled || o.ChatID == "" {
			continue
		}
		if fallback == "" {
			fallback = o.ChatID
		}
		mention := s.GroupMention
		if o.GroupMention != "" {
			mention = o.GroupMention
		}
		history := s.Advanced.HistoryLimit
		if o.HistoryLimit != nil {
			history = *o.HistoryLimit
		}
		if feishuGroupRuleNeedsGroupMsg(mention, history) {
			return o.ChatID
		}
	}
	return fallback
}

func feishuScopeRequiredForSettings(s model.FeishuBotSettings, scope string) bool {
	req := feishuBotScopeRequirements(s)
	switch scope {
	case "im:message.group_msg":
		return req.groupMsg
	case "im:chat:read", "im:message.group_at_msg:readonly":
		return req.groupRead
	case "cardkit:card:write":
		return req.cardKit
	case "im:message.reactions:write_only":
		return req.reactions
	default:
		return true
	}
}

func normalizeFeishuMissingScopes(scopes []string) []string {
	if len(scopes) == 0 {
		return nil
	}
	out := make([]string, 0, len(scopes))
	seen := make(map[string]bool, len(scopes))
	for _, s := range scopes {
		s = strings.TrimSpace(s)
		if s == "im:chat:readonly" {
			s = "im:chat:read"
		}
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}

func filterFeishuMissingScopes(scopes []string, s model.FeishuBotSettings) []string {
	normalized := normalizeFeishuMissingScopes(scopes)
	if len(normalized) == 0 {
		return nil
	}
	out := make([]string, 0, len(normalized))
	for _, scope := range normalized {
		if feishuScopeRequiredForSettings(s, scope) {
			out = append(out, scope)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func (a *App) readFeishuSecret(secretID string) (string, error) {
	if secretID == "" {
		return "", os.ErrNotExist
	}
	raw, ok, err := a.Store.Secrets.Get(secretNamespaceChannels, feishuSecretKey(secretID))
	if err != nil {
		return "", err
	}
	if !ok {
		return "", os.ErrNotExist
	}
	secret := string(raw)
	clear(raw)
	return secret, nil
}

func (a *App) writeSecretFile(secretID, secret string) error {
	return a.Store.Secrets.Set(secretNamespaceChannels, feishuSecretKey(secretID), []byte(secret))
}

func (a *App) removeSecretFile(secretID string) {
	if secretID == "" {
		return
	}
	if err := a.Store.Secrets.Delete(secretNamespaceChannels, feishuSecretKey(secretID)); err != nil {
		slog.Warn("could not remove previous Feishu credentials", "error", err)
	}
}

// CreateFeishuBot adds a new bot with existing credentials, Agent binding, and preset.
func (a *App) CreateFeishuBot(ctx context.Context, input model.FeishuBotCreateInput) (model.ChannelView, error) {
	appID := strings.TrimSpace(input.AppID)
	secret := strings.TrimSpace(input.AppSecret)
	brand := strings.TrimSpace(input.Brand)
	if brand == "" {
		brand = larkbot.Feishu
	}
	if appID == "" || secret == "" || len(appID) > 128 || len(secret) > 512 {
		return model.ChannelView{}, invalid("Enter a valid App ID and App Secret")
	}
	if brand != larkbot.Feishu && brand != larkbot.Lark {
		return model.ChannelView{}, invalid("Choose Feishu or Lark")
	}

	botClient := larkbot.New(appID, secret, brand)
	verifyCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	botName, botOpenID, err := botClient.VerifyInfo(verifyCtx)
	if err != nil {
		return model.ChannelView{}, invalid(err.Error())
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed || !a.feishu.enabled {
		return model.ChannelView{}, conflict("Enable the Feishu plugin first")
	}
	for _, existing := range a.feishu.bots {
		if existing.AppID == appID && existing.brand() == brand {
			return model.ChannelView{}, conflict("This Feishu bot is already bound")
		}
	}

	settings := resolveFeishuCreateSettings(input.Settings, input.Preset, input.DisplayName, input.AgentID, botName)
	if err := validateFeishuSettings(settings); err != nil {
		return model.ChannelView{}, err
	}
	if settings.AgentID != "" {
		if err := a.ensureActiveAgent(ctx, settings.AgentID); err != nil {
			return model.ChannelView{}, err
		}
	}

	cfg := feishuBotConfig{
		ID:        ID(),
		AppID:     appID,
		BotName:   botName,
		BotOpenID: botOpenID,
		SecretID:  ID(),
		Brand:     brand,
		Enabled:   true,
		Settings:  settings,
	}
	if err := a.writeSecretFile(cfg.SecretID, secret); err != nil {
		return model.ChannelView{}, err
	}
	bots := append(append([]feishuBotConfig(nil), a.feishu.bots...), cfg)
	if err := a.Store.Write(ctx, func(tx *sql.Tx) error { return saveFeishuBots(ctx, tx, bots) }); err != nil {
		a.removeSecretFile(cfg.SecretID)
		return model.ChannelView{}, err
	}
	a.feishu.bots = bots
	a.startFeishuBotRuntimeLocked(cfg)
	return a.feishuViewLocked(), nil
}

func (a *App) upsertFeishuBotCredentialsLocked(ctx context.Context, idx int, next feishuBotConfig, secret string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	var previous feishuBotConfig
	hasPrev := idx >= 0 && idx < len(a.feishu.bots)
	identityChanged := false
	if hasPrev {
		previous = a.feishu.bots[idx]
		if next.AppID != previous.AppID || next.brand() != previous.brand() {
			next.Binding = channelBinding{}
			identityChanged = true
		}
	}
	newSecretID := previous.SecretID
	if secret != "" {
		newSecretID = ID()
		if err := a.writeSecretFile(newSecretID, secret); err != nil {
			return err
		}
	}
	next.SecretID = newSecretID
	bots := append([]feishuBotConfig(nil), a.feishu.bots...)
	if hasPrev {
		bots[idx] = next
	} else {
		bots = append(bots, next)
	}
	err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		if err := saveFeishuBots(ctx, tx, bots); err != nil {
			return err
		}
		if identityChanged {
			if err := deleteFeishuBotRoutes(ctx, tx, next.ID); err != nil {
				return err
			}
			return cancelChannelDeliveries(ctx, tx, next.ID)
		}
		if hasPrev {
			return syncFeishuBotChatTitlesTx(ctx, tx, previous, next)
		}
		return nil
	})
	if err != nil {
		if secret != "" {
			a.removeSecretFile(newSecretID)
		}
		return err
	}
	if secret != "" && previous.SecretID != "" && previous.SecretID != newSecretID {
		a.removeSecretFile(previous.SecretID)
	}
	a.feishu.bots = bots
	if identityChanged {
		a.clearFeishuBotCachesLocked(next.ID)
	}
	if a.feishu.pairs != nil {
		delete(a.feishu.pairs, next.ID)
	}
	a.startFeishuBotRuntimeLocked(next)
	return nil
}

func (a *App) UpdateFeishuBotCredentials(ctx context.Context, botID string, input model.FeishuBotCredentialsInput) (model.ChannelView, error) {
	appID := strings.TrimSpace(input.AppID)
	secret := strings.TrimSpace(input.AppSecret)
	displayName := strings.TrimSpace(input.DisplayName)
	brand := strings.TrimSpace(input.Brand)

	a.mu.Lock()
	if a.closed || !a.feishu.enabled {
		a.mu.Unlock()
		return model.ChannelView{}, conflict("Enable the Feishu plugin first")
	}
	idx, existing := a.findFeishuBotLocked(botID)
	if idx < 0 {
		a.mu.Unlock()
		return model.ChannelView{}, notFound("Bot not found")
	}
	current := *existing
	if appID == "" {
		appID = current.AppID
	}
	if brand == "" {
		brand = current.brand()
	}
	if brand != larkbot.Feishu && brand != larkbot.Lark {
		a.mu.Unlock()
		return model.ChannelView{}, invalid("Choose Feishu or Lark")
	}
	credsChanged := appID != current.AppID || brand != current.brand() || secret != ""
	secretToVerify := secret
	if secretToVerify == "" {
		raw, err := a.readFeishuSecret(current.SecretID)
		if err != nil {
			if credsChanged {
				a.mu.Unlock()
				return model.ChannelView{}, invalid("Enter the App Secret to update credentials")
			}
		} else {
			secretToVerify = raw
		}
	}
	a.mu.Unlock()

	botName, botOpenID := current.BotName, current.BotOpenID
	if secretToVerify != "" {
		client := larkbot.New(appID, secretToVerify, brand)
		timeout := 12 * time.Second
		if !credsChanged {
			timeout = 6 * time.Second
		}
		verifyCtx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		name, openID, err := client.VerifyInfo(verifyCtx)
		if err != nil {
			if credsChanged {
				return model.ChannelView{}, invalid(err.Error())
			}
		} else {
			if name != "" {
				botName = name
			}
			if openID != "" {
				botOpenID = openID
			}
		}
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	idx, existing = a.findFeishuBotLocked(botID)
	if idx < 0 {
		return model.ChannelView{}, notFound("Bot not found")
	}
	for i, other := range a.feishu.bots {
		if i != idx && other.AppID == appID && other.brand() == brand {
			return model.ChannelView{}, conflict("Another bot already uses this App ID")
		}
	}
	prev := *existing
	updated := prev
	updated.AppID = appID
	updated.Brand = brand
	updated.BotName = botName
	updated.BotOpenID = botOpenID
	if displayName == "" || displayName == strings.TrimSpace(botName) {
		updated.Settings.DisplayName = ""
	} else {
		updated.Settings.DisplayName = displayName
	}
	if rt := a.feishu.runtimes[botID]; rt != nil {
		rt.lastInfoSync = time.Now()
	}
	if credsChanged {
		if err := a.upsertFeishuBotCredentialsLocked(ctx, idx, updated, secret); err != nil {
			return model.ChannelView{}, err
		}
	} else {
		bots := append([]feishuBotConfig(nil), a.feishu.bots...)
		bots[idx] = updated
		if err := a.Store.Write(ctx, func(tx *sql.Tx) error {
			if err := saveFeishuBots(ctx, tx, bots); err != nil {
				return err
			}
			return syncFeishuBotChatTitlesTx(ctx, tx, prev, updated)
		}); err != nil {
			return model.ChannelView{}, err
		}
		a.feishu.bots = bots
	}
	return a.feishuViewLocked(), nil
}

func (a *App) UpdateFeishuBotSettings(ctx context.Context, botID string, settings model.FeishuBotSettings) (model.ChannelView, error) {
	normalizeFeishuSettings(&settings)
	if err := validateFeishuSettings(settings); err != nil {
		return model.ChannelView{}, err
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed || !a.feishu.enabled {
		return model.ChannelView{}, conflict("Enable the Feishu plugin first")
	}
	idx, existing := a.findFeishuBotLocked(botID)
	if idx < 0 {
		return model.ChannelView{}, notFound("Bot not found")
	}
	if settings.AgentID != "" {
		if err := a.ensureActiveAgent(ctx, settings.AgentID); err != nil {
			return model.ChannelView{}, err
		}
	}
	prev := *existing
	updated := prev
	prevAgent := updated.effectiveAgentID()
	prevOverrides := make(map[string]model.FeishuChatOverride, len(existing.Settings.ChatOverrides))
	for _, o := range existing.Settings.ChatOverrides {
		prevOverrides[o.ChatID] = o
	}
	if settings.DisplayName != "" && strings.TrimSpace(existing.BotName) != "" && settings.DisplayName == strings.TrimSpace(existing.BotName) {
		settings.DisplayName = ""
	}
	updated.Settings = settings
	updated.MissingScopes = filterFeishuMissingScopes(updated.MissingScopes, updated.Settings)
	agentChanged := settings.AgentID != "" && settings.AgentID != prevAgent
	effectiveAgent := updated.effectiveAgentID()

	if agentChanged {
		for i := range updated.Settings.ChatOverrides {
			o := &updated.Settings.ChatOverrides[i]
			if o.SessionMode == "pinned" {
				o.SessionMode = "per_group"
				o.TargetChatID = ""
				o.TargetSessionID = ""
				o.TargetTitle = ""
			}
		}
	} else {
		for i := range updated.Settings.ChatOverrides {
			o := &updated.Settings.ChatOverrides[i]
			if o.SessionMode != "pinned" || o.TargetSessionID == "" {
				continue
			}
			prev, hadPrev := prevOverrides[o.ChatID]
			changedTarget := !hadPrev || prev.SessionMode != "pinned" || prev.TargetSessionID != o.TargetSessionID
			if effectiveAgent == "" {
				if changedTarget {
					return model.ChannelView{}, invalid("Select a target agent before pinning a group to a Lever topic")
				}
				continue
			}
			chatID, title, ok, err := a.lookupFeishuLeverTarget(ctx, effectiveAgent, o.TargetSessionID)
			if err != nil {
				return model.ChannelView{}, err
			}
			if !ok {
				if changedTarget {
					return model.ChannelView{}, invalid("Pinned Lever topic must belong to the bot's active target agent")
				}
				continue
			}
			o.TargetChatID = chatID
			if title != "" {
				o.TargetTitle = title
			}
		}
	}

	bots := append([]feishuBotConfig(nil), a.feishu.bots...)
	err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		if agentChanged {
			if err := deleteFeishuBotRoutes(ctx, tx, updated.ID); err != nil {
				return err
			}
			if updated.Binding.ID != "" {
				if err := writeFeishuBotTarget(ctx, tx, &updated, settings.AgentID); err != nil {
					return err
				}
			}
		}
		bots[idx] = updated
		if err := saveFeishuBots(ctx, tx, bots); err != nil {
			return err
		}
		return syncFeishuBotChatTitlesTx(ctx, tx, prev, updated)
	})
	if err != nil {
		return model.ChannelView{}, err
	}
	a.feishu.bots = bots
	a.pruneFeishuAccessRequestsLocked(botID, settings.Admins...)
	a.pruneFeishuAccessRequestsLocked(botID, settings.DMWhitelist...)
	a.pruneFeishuAccessRequestsLocked(botID, settings.Advanced.BlockedUsers...)
	a.scheduleFeishuUserHydrationLocked(a.feishu.runtimes[botID], collectBotUserIDs(updated))
	return a.feishuViewLocked(), nil
}

func (a *App) SetFeishuBotEnabled(ctx context.Context, botID string, enabled bool) (model.ChannelView, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed || !a.feishu.enabled {
		return model.ChannelView{}, conflict("Enable the Feishu plugin first")
	}
	idx, existing := a.findFeishuBotLocked(botID)
	if idx < 0 {
		return model.ChannelView{}, notFound("Bot not found")
	}
	updated := *existing
	updated.Enabled = enabled
	updated.Binding.Paused = !enabled
	bots := append([]feishuBotConfig(nil), a.feishu.bots...)
	bots[idx] = updated
	if err := a.Store.Write(ctx, func(tx *sql.Tx) error { return saveFeishuBots(ctx, tx, bots) }); err != nil {
		return model.ChannelView{}, err
	}
	a.feishu.bots = bots
	return a.feishuViewLocked(), nil
}

func (a *App) DeleteFeishuBot(ctx context.Context, botID string) (model.ChannelView, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	idx, existing := a.findFeishuBotLocked(botID)
	if idx < 0 {
		return model.ChannelView{}, notFound("Bot not found")
	}
	removed := *existing
	bots := append(append([]feishuBotConfig(nil), a.feishu.bots[:idx]...), a.feishu.bots[idx+1:]...)
	err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		if err := saveFeishuBots(ctx, tx, bots); err != nil {
			return err
		}
		if err := deleteFeishuBotRoutes(ctx, tx, removed.ID); err != nil {
			return err
		}
		return cancelChannelDeliveries(ctx, tx, removed.ID)
	})
	if err != nil {
		return model.ChannelView{}, err
	}
	if rt := a.feishu.runtimes[botID]; rt != nil {
		rt.cancel()
		delete(a.feishu.runtimes, botID)
	}
	if a.feishu.pairs != nil {
		delete(a.feishu.pairs, botID)
	}
	a.clearFeishuBotCachesLocked(botID)
	a.feishu.bots = bots
	a.removeSecretFile(removed.SecretID)
	return a.feishuViewLocked(), nil
}

func (a *App) ReconnectFeishuBot(botID string) (model.ChannelView, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed || !a.feishu.enabled {
		return model.ChannelView{}, conflict("Enable Lark Bot first")
	}
	idx, existing := a.findFeishuBotLocked(botID)
	if idx < 0 {
		return model.ChannelView{}, notFound("Bot not found")
	}
	a.startFeishuBotRuntimeLocked(*existing)
	return a.feishuViewLocked(), nil
}

func (a *App) ListFeishuBotChats(ctx context.Context, botID string) ([]model.FeishuKnownChat, error) {
	a.mu.Lock()
	rt := a.feishu.runtimes[botID]
	if a.closed || rt == nil || rt.bot == nil {
		a.mu.Unlock()
		return []model.FeishuKnownChat{}, nil
	}
	bot := rt.bot
	a.mu.Unlock()

	callCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	chats, err := bot.ListChats(callCtx)
	if err != nil {
		return []model.FeishuKnownChat{}, nil
	}
	return chats, nil
}

func (a *App) ListFeishuBotTargets(ctx context.Context, botID, requestedAgentID string) ([]model.FeishuLeverTarget, error) {
	a.mu.Lock()
	idx, existing := a.findFeishuBotLocked(botID)
	if a.closed || idx < 0 {
		a.mu.Unlock()
		return []model.FeishuLeverTarget{}, nil
	}
	agentID := strings.TrimSpace(requestedAgentID)
	if agentID == "" {
		agentID = existing.effectiveAgentID()
	}
	a.mu.Unlock()
	if agentID == "" {
		return []model.FeishuLeverTarget{}, nil
	}

	rows, err := a.Store.ReadDB().QueryContext(ctx, `
SELECT
  c.id,
  COALESCE(NULLIF(trim(json_extract(c.data,'$.title')),''), ''),
  s.id,
  s.kind,
  substr(COALESCE(
    CASE WHEN s.kind='topic' THEN NULLIF(trim(json_extract(s.data,'$.title')),'') ELSE NULL END,
    NULLIF(trim(json_extract(first_run.data,'$.input')),''),
    NULLIF(trim(json_extract(first_run.data,'$.quote.text')),''),
    CASE WHEN s.kind='main' THEN NULLIF(trim(json_extract(c.data,'$.title')),'') ELSE NULL END,
    ''
  ), 1, 120),
  COALESCE(
    (SELECT json_extract(r.data,'$.createdAt') FROM runs r WHERE r.session_id=s.id ORDER BY r.sequence DESC LIMIT 1),
    json_extract(s.data,'$.createdAt'),
    json_extract(c.data,'$.createdAt'),
    ''
  ) AS updated_at
FROM sessions s
JOIN chats c ON c.id = s.chat_id
LEFT JOIN runs first_run ON first_run.id = (
  SELECT id FROM runs
  WHERE session_id=s.id AND position IS NOT NULL AND status NOT IN ('steering','steered','cancelled')
  ORDER BY position LIMIT 1
)
WHERE c.agent_id = ? AND s.kind = 'topic'
ORDER BY updated_at DESC, s.rowid DESC
LIMIT 120`, agentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	targets := []model.FeishuLeverTarget{}
	for rows.Next() {
		var t model.FeishuLeverTarget
		if err := rows.Scan(&t.ChatID, &t.ChatTitle, &t.SessionID, &t.Kind, &t.Title, &t.UpdatedAt); err != nil {
			return nil, err
		}
		targets = append(targets, t)
	}
	return targets, rows.Err()
}

func (a *App) lookupFeishuLeverTarget(ctx context.Context, agentID, sessionID string) (chatID, title string, ok bool, err error) {
	err = a.Store.ReadDB().QueryRowContext(ctx, `
SELECT
  c.id,
  substr(COALESCE(
    CASE WHEN s.kind='topic' THEN NULLIF(trim(json_extract(s.data,'$.title')),'') ELSE NULL END,
    NULLIF(trim(json_extract(first_run.data,'$.input')),''),
    NULLIF(trim(json_extract(c.data,'$.title')),''),
    ''
  ), 1, 120)
FROM sessions s
JOIN chats c ON c.id = s.chat_id
LEFT JOIN runs first_run ON first_run.id = (
  SELECT id FROM runs
  WHERE session_id=s.id AND position IS NOT NULL AND status NOT IN ('steering','steered','cancelled')
  ORDER BY position LIMIT 1
)
WHERE s.id = ? AND c.agent_id = ? AND s.kind = 'topic'`,
		sessionID, agentID).Scan(&chatID, &title)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", false, nil
	}
	if err != nil {
		return "", "", false, err
	}
	return chatID, strings.TrimSpace(title), true, nil
}

func (a *App) CheckFeishuBotScopes(ctx context.Context, botID string) (model.ChannelView, error) {
	a.mu.Lock()
	idx, existing := a.findFeishuBotLocked(botID)
	rt := a.feishu.runtimes[botID]
	if a.closed || idx < 0 || rt == nil || rt.bot == nil {
		a.mu.Unlock()
		return model.ChannelView{}, conflict("Wait for Lark Bot to connect")
	}
	bot := rt.bot
	req := feishuBotScopeRequirements(existing.Settings)
	probeChatID := feishuGroupMsgProbeChatID(existing.Settings)
	a.mu.Unlock()

	callCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	missing := bot.CheckScopes(callCtx, larkbot.ScopeCheckOptions{
		ProbeChatID:   probeChatID,
		NeedsChatRead: req.groupRead,
		NeedsGroupMsg: req.groupMsg,
		NeedsCardKit:  req.cardKit,
	})
	liveName, liveOpenID, _ := bot.VerifyInfo(callCtx)

	a.mu.Lock()
	defer a.mu.Unlock()
	idx, existing = a.findFeishuBotLocked(botID)
	if idx < 0 {
		return model.ChannelView{}, notFound("Bot not found")
	}
	prev := *existing
	updated, _ := syncFeishuBotInfoUpdate(prev, liveName, liveOpenID)
	updated.MissingScopes = filterFeishuMissingScopes(missing, updated.Settings)
	if rt := a.feishu.runtimes[botID]; rt != nil {
		rt.lastInfoSync = time.Now()
	}
	bots := append([]feishuBotConfig(nil), a.feishu.bots...)
	bots[idx] = updated
	if err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		if err := saveFeishuBots(ctx, tx, bots); err != nil {
			return err
		}
		return syncFeishuBotChatTitlesTx(ctx, tx, prev, updated)
	}); err != nil {
		return model.ChannelView{}, err
	}
	a.feishu.bots = bots
	return a.feishuViewLocked(), nil
}

func (a *App) PairFeishuBot(botID string) (model.ChannelView, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	f := &a.feishu
	idx, existing := a.findFeishuBotLocked(botID)
	if idx < 0 {
		return model.ChannelView{}, notFound("Bot not found")
	}
	rt := f.runtimes[botID]
	if a.closed || !f.enabled || rt == nil || rt.state != "online" {
		return model.ChannelView{}, conflict("Wait for Lark Bot to connect")
	}
	if existing.Binding.ID != "" {
		return model.ChannelView{}, conflict("Unbind the current Feishu private chat first")
	}
	pair, err := newChannelPair()
	if err != nil {
		return model.ChannelView{}, err
	}
	if f.pairs == nil {
		f.pairs = make(map[string]channelPair)
	}
	f.pairs[botID] = pair
	return a.feishuViewLocked(), nil
}

func newChannelPair() (channelPair, error) {
	// Nine digits, single candidate and explicit local confirmation.
	n, err := rand.Int(rand.Reader, big.NewInt(900_000_000))
	if err != nil {
		return channelPair{}, err
	}
	return channelPair{
		code: n.Add(n, big.NewInt(100_000_000)).String(), expires: time.Now().Add(5 * time.Minute),
		rejected: make(map[string]bool, 5),
	}, nil
}

func (a *App) ConfirmFeishuBotPair(ctx context.Context, botID string, input model.ChannelPairInput) (model.ChannelView, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	f := &a.feishu
	idx, existing := a.findFeishuBotLocked(botID)
	if idx < 0 {
		return model.ChannelView{}, notFound("Bot not found")
	}
	pair := f.pairs[botID]
	if a.closed || !f.enabled || existing.Binding.ID != "" || input.Candidate == "" || pair.candidate.UserID != input.Candidate || !time.Now().Before(pair.expires) {
		return model.ChannelView{}, conflict("Generate a new pairing code and send it to the bot")
	}
	if (input.AgentID == "" && input.NewAgent == nil) || (input.AgentID != "" && input.NewAgent != nil) {
		return model.ChannelView{}, invalid("Create an Agent or choose an existing one")
	}
	name := strings.TrimSpace(input.Name)
	if name == "" {
		name = "DM"
	}
	if len([]rune(name)) > 60 {
		return model.ChannelView{}, invalid("Use up to 60 characters for the private chat name")
	}
	m := pair.candidate
	updated := *existing
	updated.Binding = channelBinding{ID: ID(), Name: name, UserID: m.UserID, ChatID: m.ChatID, Tenant: m.Tenant, Paused: !updated.Enabled}
	bots := append([]feishuBotConfig(nil), f.bots...)
	if draft := input.NewAgent; draft != nil {
		agentName := strings.TrimSpace(updated.BotName)
		if agentName == "" || len(agentName) > 100 {
			agentName = "Lark Bot"
		}
		agent := model.Agent{Name: agentName, Profile: model.Profile{
			Provider: draft.Provider, Scope: model.Scope{Roots: []model.Root{{Path: draft.Directory}}},
			Skills: []string{}, Delegations: []model.DelegationRule{},
		}}
		if _, err := a.saveAgentLocked(ctx, agent, func(tx *sql.Tx, saved model.Agent) error {
			updated.Settings.AgentID = saved.ID
			if err := writeFeishuBotTarget(ctx, tx, &updated, saved.ID); err != nil {
				return err
			}
			bots[idx] = updated
			return saveFeishuBots(ctx, tx, bots)
		}); err != nil {
			return model.ChannelView{}, err
		}
	} else {
		err := a.Store.Write(ctx, func(tx *sql.Tx) error {
			agent, err := store.Get[model.Agent](ctx, tx, "SELECT data FROM agents WHERE id=?", input.AgentID)
			if errors.Is(err, sql.ErrNoRows) || err == nil && agent.Archived {
				return invalid("Choose an active Agent")
			}
			if err != nil {
				return err
			}
			updated.Settings.AgentID = input.AgentID
			if err := writeFeishuBotTarget(ctx, tx, &updated, input.AgentID); err != nil {
				return err
			}
			bots[idx] = updated
			return saveFeishuBots(ctx, tx, bots)
		})
		if err != nil {
			return model.ChannelView{}, err
		}
	}
	f.bots = bots
	delete(f.pairs, botID)
	return a.feishuViewLocked(), nil
}

func (a *App) ensureActiveAgent(ctx context.Context, agentID string) error {
	agent, err := store.Get[model.Agent](ctx, a.Store.DB, "SELECT data FROM agents WHERE id=?", agentID)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && agent.Archived) {
		return invalid("Choose an active Agent")
	}
	return err
}

func effectiveSessionChannel(chat model.Chat, session model.Session) string {
	if session.Channel != nil && session.Channel.Channel != "" {
		return session.Channel.Channel
	}
	return chat.Channel
}

func checkDesktopChat(chat model.Chat) error {
	if chat.Channel == larkbot.ChannelID {
		return conflict("Continue this conversation in its messaging channel")
	}
	return nil
}

func (a *App) checkDesktopChat(ctx context.Context, q store.Queryer, chat model.Chat) error {
	if a.isReadOnlyBotChannel(ctx, q, chat.Channel) {
		return conflict("Continue this conversation in its messaging channel")
	}
	return nil
}

func (a *App) checkDesktopSession(ctx context.Context, q store.Queryer, chat model.Chat, session model.Session) error {
	if a.isReadOnlyBotChannel(ctx, q, effectiveSessionChannel(chat, session)) {
		return conflict("Continue this conversation in its messaging channel")
	}
	return nil
}

func writeFeishuBotTarget(ctx context.Context, tx *sql.Tx, bot *feishuBotConfig, agentID string) error {
	canonical, err := canonicalAgentMainChat(ctx, tx, agentID)
	if err != nil {
		return err
	}
	createdAt := now()
	created := false
	if canonical.ID == "" {
		canonical = model.Chat{
			ID:        ID(),
			AgentID:   agentID,
			Title:     "New chat",
			Source:    "user",
			CreatedAt: createdAt,
			UpdatedAt: createdAt,
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO chats(id,agent_id,data) VALUES(?,?,?)", canonical.ID, agentID, store.JSON(canonical)); err != nil {
			return err
		}
		created = true
	}
	bot.Binding.AgentID = agentID
	bot.Binding.LeverChatID = canonical.ID
	scopeKey := feishuChatScopeKey(bot.ID, bot.Settings, bot.Binding.ChatID)
	if err := upsertFeishuRoute(ctx, tx, bot.ID, "chat", scopeKey, canonical.ID, "", createdAt); err != nil {
		return err
	}
	if created {
		return store.Event(tx, model.Event{Type: "chats", ChatID: canonical.ID})
	}
	return nil
}

func (a *App) UnbindFeishuBotDM(ctx context.Context, botID string) (model.ChannelView, error) {
	a.mu.Lock()
	f := &a.feishu
	idx, existing := a.findFeishuBotLocked(botID)
	if idx < 0 || a.closed || !f.enabled || existing.Binding.ID == "" {
		a.mu.Unlock()
		return model.ChannelView{}, conflict("Bind a Feishu private chat first")
	}
	oldBinding := existing.Binding
	updated := *existing
	updated.Binding = channelBinding{}
	bots := append([]feishuBotConfig(nil), f.bots...)
	bots[idx] = updated
	var cancelledRunIDs []string
	err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		cancelledRunIDs = cancelledRunIDs[:0]
		if err := saveFeishuBots(ctx, tx, bots); err != nil {
			return err
		}
		// Remove only DM session routes and orphaned DM chat routes so active
		// group conversations and in-flight group deliveries continue unaffected.
		if oldBinding.ChatID != "" {
			rows, err := tx.QueryContext(ctx, `SELECT run_id FROM channel_deliveries
WHERE binding_id=? AND status IN ('pending','failed')
  AND run_id IN (SELECT run_id FROM feishu_delivery_meta WHERE json_extract(data,'$.remoteChatId')=?)`,
				botID, oldBinding.ChatID)
			if err != nil {
				return err
			}
			for rows.Next() {
				var rid string
				if err := rows.Scan(&rid); err != nil {
					rows.Close()
					return err
				}
				if rid != "" {
					cancelledRunIDs = append(cancelledRunIDs, rid)
				}
			}
			if err := rows.Err(); err != nil {
				rows.Close()
				return err
			}
			rows.Close()
			if _, err := tx.ExecContext(ctx, `DELETE FROM channel_routes
WHERE channel=? AND bot_id=? AND route_kind='session' AND (route_key=? OR route_key LIKE ?)`,
				larkbot.ChannelID, botID, oldBinding.ChatID+":dm", oldBinding.ChatID+":%"); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `UPDATE channel_deliveries SET status='cancelled'
WHERE binding_id=? AND status IN ('pending','failed')
  AND run_id IN (SELECT run_id FROM feishu_delivery_meta WHERE json_extract(data,'$.remoteChatId')=?)`,
				botID, oldBinding.ChatID); err != nil {
				return err
			}
		}
		if oldBinding.LeverChatID != "" {
			if _, err := tx.ExecContext(ctx, `DELETE FROM channel_routes
WHERE channel=? AND bot_id=? AND route_kind='chat' AND chat_id=?
  AND NOT EXISTS (
    SELECT 1 FROM channel_routes s
    WHERE s.channel=? AND s.bot_id=? AND s.route_kind='session' AND s.chat_id=channel_routes.chat_id
  )`, larkbot.ChannelID, botID, oldBinding.LeverChatID, larkbot.ChannelID, botID); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		a.mu.Unlock()
		return model.ChannelView{}, err
	}
	f.bots = bots
	delete(f.pairs, botID)
	rt := f.runtimes[botID]
	oldChatID := oldBinding.ChatID
	view := a.feishuViewLocked()
	a.mu.Unlock()

	// Cancel live streams outside a.mu to preserve lock order (streams -> a.mu)
	// and avoid AB-BA deadlocks with active stream ticks.
	if rt != nil && rt.streams != nil {
		rt.streams.cancelRuns(cancelledRunIDs)
		if oldChatID != "" {
			rt.streams.cancelRemoteChat(oldChatID)
		}
	}
	return view, nil
}

func cancelChannelDeliveries(ctx context.Context, tx *sql.Tx, bindingID string) error {
	if bindingID == "" {
		return nil
	}
	_, err := tx.ExecContext(ctx, "UPDATE channel_deliveries SET status='cancelled' WHERE binding_id=? AND status IN ('pending','failed')", bindingID)
	return err
}

func (a *App) TestFeishuBot(ctx context.Context, botID string) error {
	a.mu.Lock()
	idx, existing := a.findFeishuBotLocked(botID)
	rt := a.feishu.runtimes[botID]
	if a.closed || idx < 0 || rt == nil || rt.bot == nil {
		a.mu.Unlock()
		return conflict("Bind a Feishu private chat first")
	}
	targetChat := existing.Binding.ChatID
	targetOpenID := ""
	if targetChat == "" {
		for _, admin := range existing.Settings.Admins {
			if strings.HasPrefix(admin, "ou_") {
				targetOpenID = admin
				break
			}
		}
	}
	if targetChat == "" && targetOpenID == "" {
		for _, o := range existing.Settings.ChatOverrides {
			if o.Enabled && o.ChatID != "" {
				targetChat = o.ChatID
				break
			}
		}
	}
	if targetChat == "" && targetOpenID == "" {
		a.mu.Unlock()
		return conflict("Send a message to the bot in Feishu, authorize an admin, or enable a group rule first")
	}
	a.mu.Unlock()

	callCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	stop := context.AfterFunc(rt.ctx, cancel)
	defer stop()
	if rt.ctx.Err() != nil {
		return conflict("The Feishu connection has changed")
	}
	text := "Lever · Lark Bot 连接测试 / Connection test"
	if targetOpenID != "" {
		return rt.bot.Deliver(callCtx, plugin.ChannelSendOptions{
			OpenID:     targetOpenID,
			DeliveryID: ID(),
			Text:       text,
		})
	}
	return rt.bot.Send(callCtx, targetChat, ID(), text)
}
