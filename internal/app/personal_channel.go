package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"lever/internal/model"
	"lever/internal/plugin"
	"lever/internal/plugin/builtin/larkx"
	"lever/internal/store"
)

type personalConfig struct {
	model.PersonalChannelSettings
	Region, Account, Session string
	Listening                bool
}

var personalCommand = regexp.MustCompile(`^/[\p{L}\p{N}_-]{1,48}$`)
var personalReaction = regexp.MustCompile(`^[A-Za-z0-9_+-]{1,64}$`)
var personalID = regexp.MustCompile(`^[1-9][0-9]{0,30}$`)
var personalOpaqueID = regexp.MustCompile(`^[A-Za-z0-9._:@+-]{1,128}$`)
var personalRegionRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,31}$`)

func isValidPersonalID(builtinLarkx bool, id string) bool {
	if builtinLarkx {
		return personalID.MatchString(id)
	}
	return id != "" && id != "." && id != ".." && personalOpaqueID.MatchString(id)
}

const personalDefaultSignature = "AI · {agent}"

func isPersonalChannel(p model.Plugin) bool {
	channels := p.Manifest.Contributes.Channels
	return len(channels) == 1 && channels[0].Driver == plugin.PersonalChannelDriver
}

func isBuiltinLarkx(p model.Plugin) bool {
	return p.Builtin && p.Manifest.ID == larkx.PluginID
}

func unsupportedPersonalChannel(p model.Plugin) bool {
	return isBuiltinLarkx(p) && !larkx.Supported()
}

func (a *App) personalConfig(ctx context.Context, id string) (model.Plugin, personalConfig, error) {
	var config personalConfig
	p, err := store.Get[model.Plugin](ctx, a.Store.ReadDB(), "SELECT data FROM plugins WHERE id=?", id)
	if err != nil {
		return p, config, err
	}
	if !p.Installed || !isPersonalChannel(p) {
		return p, config, sql.ErrNoRows
	}
	config, err = store.Get[personalConfig](ctx, a.Store.ReadDB(), "SELECT data FROM channel_connections WHERE kind=?", id)
	if errors.Is(err, sql.ErrNoRows) {
		signature := personalDefaultSignature
		if isBuiltinLarkx(p) {
			signature = larkx.DefaultSignature
		}
		return p, personalConfig{Region: "feishu", PersonalChannelSettings: model.PersonalChannelSettings{
			ChatMode: model.PersonalChannelChatSingle, ReplyMode: model.PersonalChannelReplyThread, ThreadReply: true, ContextLimit: 20, Signature: signature, Routes: []model.PersonalChannelRoute{}, ChatIDs: []string{},
		}}, nil
	}
	if err == nil {
		if !config.ChatMode.Valid() {
			config.ChatMode = model.PersonalChannelChatSingle
		}
		config.ReplyMode = config.effectiveReplyMode()
		config.ThreadReply = config.ReplyMode == model.PersonalChannelReplyThread
	}
	return p, config, err
}

type effectivePersonalRoute struct {
	ReplyMode    model.PersonalChannelReplyMode
	ChatMode     model.PersonalChannelChatMode
	Reaction     string
	Signature    string
	Prompt       string
	ContextLimit int
}

func (config personalConfig) effectiveReplyMode() model.PersonalChannelReplyMode {
	if config.ReplyMode.Valid() {
		return config.ReplyMode
	}
	if config.ThreadReply {
		return model.PersonalChannelReplyThread
	}
	return model.PersonalChannelReplyQuote
}

func (config personalConfig) effectiveSendSignature() string {
	if config.SendSignature != nil {
		return *config.SendSignature
	}
	return config.Signature
}

func (config personalConfig) resolveRoute(route model.PersonalChannelRoute) effectivePersonalRoute {
	out := effectivePersonalRoute{
		ReplyMode:    config.effectiveReplyMode(),
		ChatMode:     config.ChatMode,
		Reaction:     config.Reaction,
		Signature:    config.Signature,
		Prompt:       config.Prompt,
		ContextLimit: config.ContextLimit,
	}
	if !out.ChatMode.Valid() {
		out.ChatMode = model.PersonalChannelChatSingle
	}
	if route.ReplyMode.Valid() {
		out.ReplyMode = route.ReplyMode
	}
	if route.ChatMode.Valid() {
		out.ChatMode = route.ChatMode
	}
	if route.Reaction != nil {
		out.Reaction = *route.Reaction
	}
	if route.Signature != nil {
		out.Signature = *route.Signature
	}
	if route.Prompt != nil {
		out.Prompt = *route.Prompt
	}
	if route.ContextLimit != nil {
		out.ContextLimit = *route.ContextLimit
	}
	return out
}

func validatePersonalPrompt(prompt string) error {
	if utf8.RuneCountInString(prompt) > 4000 || strings.ContainsRune(prompt, '\x00') {
		return invalid("Channel instructions must contain at most 4000 characters and no NUL characters")
	}
	return nil
}

func validatePersonalSignature(builtinLarkx bool, signature string) error {
	if builtinLarkx {
		if utf8.RuneCountInString(signature) > 4000 || strings.ContainsRune(signature, '\x00') {
			return invalid("Reply suffix must contain at most 4000 characters and no NUL characters")
		}
		return nil
	}
	if len(signature) > 240 || strings.ContainsAny(signature, "\r\n") {
		return invalid("Signature must fit on one line and contain at most 240 bytes")
	}
	return nil
}

func (a *App) savePersonal(ctx context.Context, id string, config personalConfig, cancelBinding string) error {
	return a.Store.Write(ctx, func(tx *sql.Tx) error {
		if err := cancelChannelDeliveries(ctx, tx, cancelBinding); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, "INSERT INTO channel_connections(kind,data) VALUES(?,?) ON CONFLICT(kind) DO UPDATE SET data=excluded.data", id, store.JSON(config))
		return err
	})
}

func (config personalConfig) effectiveArchiveSettings() model.PersonalChannelArchiveSettings {
	defaults := model.DefaultPersonalChannelArchiveSettings()
	if config.Archive == nil {
		return defaults
	}
	out := *config.Archive
	if out.RetentionDays <= 0 {
		out.RetentionDays = defaults.RetentionDays
	}
	if out.WatchedChats == nil {
		out.WatchedChats = []string{}
	}
	if out.ExcludedChats == nil {
		out.ExcludedChats = []string{}
	}
	return out
}

func normalizeArchiveSettings(in *model.PersonalChannelArchiveSettings) (*model.PersonalChannelArchiveSettings, error) {
	if in == nil {
		return nil, nil
	}
	out := *in
	if out.RetentionDays == 0 {
		out.RetentionDays = model.DefaultPersonalChannelArchiveSettings().RetentionDays
	}
	if out.RetentionDays < 1 || out.RetentionDays > 365 {
		return nil, invalid("Archive retention must be between 1 and 365 days")
	}
	if out.ContextBefore < 0 || out.ContextBefore > 50 || out.ContextAfter < 0 || out.ContextAfter > 50 {
		return nil, invalid("Archive context window must be between 0 and 50 messages")
	}
	if len(out.WatchedChats) > 256 || len(out.ExcludedChats) > 256 {
		return nil, invalid("Choose at most 256 watched or excluded conversation IDs")
	}
	cleanList := func(items []string) ([]string, error) {
		seen := map[string]bool{}
		clean := make([]string, 0, len(items))
		for _, id := range items {
			id = strings.TrimSpace(id)
			if id == "" {
				continue
			}
			if !personalID.MatchString(id) {
				return nil, invalid("Use numeric conversation IDs")
			}
			if !seen[id] {
				seen[id] = true
				clean = append(clean, id)
			}
		}
		return clean, nil
	}
	var err error
	if out.WatchedChats, err = cleanList(out.WatchedChats); err != nil {
		return nil, err
	}
	if out.ExcludedChats, err = cleanList(out.ExcludedChats); err != nil {
		return nil, err
	}
	return &out, nil
}

func (a *App) PersonalChannel(ctx context.Context, id string) (model.PersonalChannelView, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	p, config, err := a.personalConfig(ctx, id)
	if err != nil {
		return model.PersonalChannelView{}, err
	}
	view := model.PersonalChannelView{Settings: config.PersonalChannelSettings, State: "signedOut", Region: config.Region, Account: config.Account}
	if isBuiltinLarkx(p) {
		archiveCfg := config.effectiveArchiveSettings()
		view.Settings.Archive = &archiveCfg
		archiveDir := ""
		if config.Session != "" {
			archiveDir = a.personalArchiveDir(id, config.Session)
		}
		stats := larkx.ReadArchiveStats(ctx, archiveDir, archiveCfg.Enabled)
		view.ArchiveStats = &stats
	}
	if !p.Enabled {
		view.State = "disabled"
	} else if unsupportedPersonalChannel(p) {
		view.State = "unsupported"
	} else if worker := a.personal[id]; worker != nil {
		view.State, view.QR = worker.state, worker.qr
	} else if config.Account != "" {
		view.State = "paused"
	}
	if config.Account != "" {
		var last model.PersonalChannelReceipt
		var selection []byte
		err = a.Store.DB.QueryRowContext(ctx, `SELECT t.command,r.chat_id,r.session_id,r.id,s.kind='topic',t.chat_name,c.agent_id,
COALESCE(d.status, CASE WHEN t.reply_mode='lever' THEN 'local' ELSE '' END),r.status,t.context_ready,t.reaction,t.reaction_status,
json_extract(r.data,'$.selection') FROM personal_channel_turns t
JOIN runs r ON r.id=t.run_id JOIN sessions s ON s.id=r.session_id JOIN chats c ON c.id=r.chat_id LEFT JOIN channel_deliveries d ON d.run_id=r.id AND d.part='answer'
WHERE t.binding=? AND (d.run_id IS NOT NULL OR t.reply_mode='lever') ORDER BY t.rowid DESC LIMIT 1`, personalBinding(id, config)).Scan(&last.Command, &last.ChatID, &last.SessionID, &last.RunID, &last.Topic, &last.ChatName, &last.AgentID,
			&last.Status, &last.RunStatus, &last.ContextReady, &last.Reaction, &last.ReactionStatus, &selection)
		if err == nil {
			if err := json.Unmarshal(selection, &last.Selection); err != nil {
				return view, err
			}
			view.Last = &last
		} else if !errors.Is(err, sql.ErrNoRows) {
			return view, err
		}
	}
	return view, nil
}

func (a *App) ConfigurePersonal(ctx context.Context, id string, settings model.PersonalChannelSettings) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	p, config, err := a.personalConfig(ctx, id)
	if err != nil {
		return err
	}
	if settings.ChatMode == "" {
		settings.ChatMode = config.ChatMode
	}
	if !settings.ChatMode.Valid() {
		return invalid("Choose a valid conversation mode")
	}
	prevReplyMode := config.effectiveReplyMode()
	prevThreadReply := prevReplyMode == model.PersonalChannelReplyThread
	if settings.ReplyMode == "" {
		if settings.ThreadReply {
			settings.ReplyMode = model.PersonalChannelReplyThread
		} else {
			settings.ReplyMode = model.PersonalChannelReplyQuote
		}
	} else if !settings.ReplyMode.Valid() {
		return invalid("Choose a valid reply mode")
	} else if settings.ReplyMode == prevReplyMode && settings.ThreadReply != prevThreadReply {
		if settings.ThreadReply {
			settings.ReplyMode = model.PersonalChannelReplyThread
		} else {
			settings.ReplyMode = model.PersonalChannelReplyQuote
		}
	}
	settings.ThreadReply = settings.ReplyMode == model.PersonalChannelReplyThread
	settings.Prompt = strings.TrimSpace(settings.Prompt)
	if err := validatePersonalPrompt(settings.Prompt); err != nil {
		return err
	}
	if err := validatePersonalSignature(isBuiltinLarkx(p), settings.Signature); err != nil {
		return err
	}
	if settings.SendSignature != nil {
		if err := validatePersonalSignature(isBuiltinLarkx(p), *settings.SendSignature); err != nil {
			return err
		}
	}
	if settings.ContextLimit < 0 || settings.ContextLimit > 50 || settings.Reaction != "" && !personalReaction.MatchString(settings.Reaction) ||
		len(settings.Routes) > 64 || len(settings.ChatIDs) > 256 {
		return invalid("Invalid channel settings, reaction or context limit (0–50)")
	}
	for _, chat := range settings.ChatIDs {
		if !isValidPersonalID(isBuiltinLarkx(p), chat) {
			if isBuiltinLarkx(p) {
				return invalid("Use numeric conversation IDs")
			}
			return invalid("Invalid conversation ID")
		}
	}
	commands := map[string]bool{}
	for i := range settings.Routes {
		route := &settings.Routes[i]
		if len(route.Commands) == 0 || len(route.Commands) > 24 {
			return invalid("Each route needs 1–24 unique commands")
		}
		if route.ReplyMode != "" && !route.ReplyMode.Valid() {
			return invalid("Choose a valid reply mode")
		}
		if route.ChatMode != "" && !route.ChatMode.Valid() {
			return invalid("Choose a valid conversation mode")
		}
		if route.Reaction != nil && *route.Reaction != "" && !personalReaction.MatchString(*route.Reaction) {
			return invalid("Invalid channel settings, reaction or context limit (0–50)")
		}
		if route.Signature != nil {
			if err := validatePersonalSignature(isBuiltinLarkx(p), *route.Signature); err != nil {
				return err
			}
		}
		if route.Prompt != nil {
			trimmed := strings.TrimSpace(*route.Prompt)
			if err := validatePersonalPrompt(trimmed); err != nil {
				return err
			}
			*route.Prompt = trimmed
		}
		if route.ContextLimit != nil && (*route.ContextLimit < 0 || *route.ContextLimit > 50) {
			return invalid("Invalid channel settings, reaction or context limit (0–50)")
		}
		agent, err := store.Get[model.Agent](ctx, a.Store.DB, "SELECT data FROM agents WHERE id=?", route.AgentID)
		if err != nil || agent.Archived && route.Enabled {
			return invalid("Choose an active Agent or disable its route")
		}
		if choice := route.Selection; choice != nil {
			if choice.Provider == "" || len(choice.Provider) > 256 || len(choice.Model) > 4096 || len(choice.Effort) > 200 ||
				choice.Permission != "" || choice.PendingPermission != (model.PendingPermission{}) || strings.ContainsAny(choice.Provider+choice.Model+choice.Effort, "\x00\r\n") {
				return invalid("Choose a channel runtime and model. Permissions come from the Agent.")
			}
			if _, ok := model.NormalizeSpeed(choice.Speed); !ok {
				return invalid("Unsupported speed mode")
			}
			choice.SyncSpeed()
			if route.Enabled {
				if _, err := a.personalSelection(ctx, *route, agent.Profile); err != nil {
					return err
				}
			}
		}
		for _, command := range route.Commands {
			key := strings.ToLower(command)
			if !personalCommand.MatchString(command) || commands[key] {
				return invalid("Commands must be unique /names using letters, numbers, hyphens or underscores")
			}
			commands[key] = true
		}
	}
	if settings.Archive != nil {
		normalized, err := normalizeArchiveSettings(settings.Archive)
		if err != nil {
			return err
		}
		settings.Archive = normalized
	} else {
		settings.Archive = config.Archive
	}
	config.PersonalChannelSettings = settings
	if err := a.savePersonal(ctx, id, config, ""); err != nil {
		return err
	}
	if isBuiltinLarkx(p) && config.Session != "" {
		archiveCfg := config.effectiveArchiveSettings()
		archiveDir := a.personalArchiveDir(id, config.Session)
		_ = larkx.WriteArchiveConfig(archiveDir, archiveCfg)
		if worker := a.personal[id]; worker != nil {
			go func(w *personalWorker, cfg model.PersonalChannelArchiveSettings) {
				_ = w.call(personalRequest{Method: "configure_archive", Archive: &cfg})
			}(worker, archiveCfg)
		}
	}
	return nil
}

// Resolve every command from its route and current Agent, even in an existing thread.
// The desktop session's last choice and earlier channel overrides are not defaults.
func (a *App) personalSelection(ctx context.Context, route model.PersonalChannelRoute, profile model.Profile) (model.Selection, error) {
	var choice model.Selection
	if route.Selection != nil {
		choice = *route.Selection
	}
	selection, _, err := resolveSelection(ctx, a.Store.DB, choice, profileRuntimeSelection(profile), profile.Permission, profile.Scope, "")
	return selection, err
}

func personalBinding(install string, config personalConfig) string {
	return hash([3]string{install, config.Region, config.Account})
}

func (a *App) personalHome(install, session string) string {
	return filepath.Join(a.Store.Dir, "personal-channels", install, session)
}

// personalArchiveDir stores collected messages separately from LEVER_CHANNEL_HOME
// so archive readers never share a directory with login credentials.
func (a *App) personalArchiveDir(install, session string) string {
	return filepath.Join(a.Store.Dir, "channel-archives", install, session)
}

func (a *App) ClearPersonalArchive(ctx context.Context, id string) error {
	a.mu.Lock()
	p, config, err := a.personalConfig(ctx, id)
	if err != nil {
		a.mu.Unlock()
		return err
	}
	worker := a.personal[id]
	archiveDir := ""
	if config.Session != "" {
		archiveDir = a.personalArchiveDir(id, config.Session)
	}
	isLarkx := isBuiltinLarkx(p)
	a.mu.Unlock()
	if !isLarkx {
		return invalid("This channel plugin does not manage a message archive")
	}
	if worker != nil {
		res := worker.call(personalRequest{Method: "clear_archive"})
		if res.Status == "ok" {
			return nil
		}
	}
	return larkx.ClearArchiveFiles(archiveDir)
}

func (a *App) PersonalAction(ctx context.Context, id, action, region string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	p, config, err := a.personalConfig(ctx, id)
	if err != nil {
		return err
	}
	if a.closed || !p.Enabled && action != "logout" {
		return conflict("Enable the channel plugin first")
	}
	if (action == "login" || action == "connect") && unsupportedPersonalChannel(p) {
		return invalid("Larkx requires a macOS or Linux host with an arm64 or x86_64 processor")
	}
	login := false
	oldSession := config.Session
	cancelBinding := ""
	switch action {
	case "login":
		if config.Account != "" {
			return invalid("Sign out before pairing an account")
		}
		if isBuiltinLarkx(p) {
			if region != "feishu" && region != "lark" {
				return invalid("Sign out before pairing an account and choose Feishu or Lark")
			}
		} else {
			region = strings.TrimSpace(region)
			if region == "" {
				region = "default"
			}
			if !personalRegionRe.MatchString(region) {
				return invalid("Choose a valid channel region")
			}
		}
		login = true
		config.Region, config.Session, config.Listening = region, ID(), false
	case "connect":
		if config.Account == "" || config.Session == "" {
			return conflict("Pair your account first")
		}
		config.Listening = true
	case "pause":
		config.Listening = false
	case "logout":
		if config.Account != "" {
			cancelBinding = personalBinding(id, config)
		}
		config.Account, config.Session, config.Listening = "", "", false
	default:
		return invalid("Unknown channel action")
	}
	if err := a.savePersonal(ctx, id, config, cancelBinding); err != nil {
		return err
	}
	a.stopPersonalLocked(id)
	if oldSession != "" && oldSession != config.Session {
		if err := os.RemoveAll(a.personalHome(id, oldSession)); err != nil {
			return err
		}
		if err := os.RemoveAll(a.personalArchiveDir(id, oldSession)); err != nil {
			return err
		}
	}
	if login || config.Listening {
		a.startPersonalLocked(p, config, login)
	}
	return nil
}

func (a *App) resumePersonalLocked(id string) {
	if a.closed || !a.feishu.started {
		return
	}
	if id != "" {
		if a.personal[id] == nil {
			p, config, err := a.personalConfig(a.ctx, id)
			if err == nil && p.Enabled && !unsupportedPersonalChannel(p) && config.Account != "" && config.Listening {
				a.startPersonalLocked(p, config, false)
			}
		}
		return
	}
	plugins, err := a.Plugins(a.ctx)
	if err == nil {
		for _, p := range plugins {
			if isPersonalChannel(p) {
				a.resumePersonalLocked(p.ID)
			}
		}
	}
}

func (a *App) stopPersonalLocked(id string) {
	if worker := a.personal[id]; worker != nil {
		worker.cancel()
		worker.terminateProcess()
		delete(a.personal, id)
	}
}

type personalMessage struct {
	ID, Chat, ChatName, Sender, Text, Kind, Thread, Parent string
	Created                                                int64
	HasImages                                              bool
}

func sanitizePersonalChatName(name string) string {
	name = strings.ReplaceAll(name, "\x00", "")
	name = strings.Join(strings.Fields(name), " ")
	runes := []rune(name)
	if len(runes) > 80 {
		return string(runes[:80])
	}
	return name
}

func clipPersonalRunes(text string, limit int) string {
	text = strings.Join(strings.Fields(text), " ")
	runes := []rune(text)
	if len(runes) > limit {
		return string(runes[:limit]) + "…"
	}
	return text
}

func composePersonalPrompt(builtinLarkx bool, channelName, region, kind string, replyInThread bool, replyMode model.PersonalChannelReplyMode, command, custom string) string {
	platform := "飞书"
	switch {
	case builtinLarkx && region == "lark":
		platform = "Lark"
	case !builtinLarkx:
		if name := sanitizePersonalChatName(channelName); name != "" {
			platform = name
		} else {
			platform = "外部渠道"
		}
	}
	scope := "私聊"
	if kind == "group" {
		scope = "群聊"
	}
	var base string
	if replyMode == model.PersonalChannelReplyLever {
		base = fmt.Sprintf(
			"本轮由%s%s中的 %s 指令触发，仅在 Lever 内处理，不会自动回复到原%s。请直接在这里输出分析、结论或回复草稿供我查看；除非我明确要求，不要调用发消息工具向原会话发送消息。",
			platform, scope, command, scope,
		)
	} else {
		target := scope
		if replyInThread {
			target += "话题"
		}
		base = fmt.Sprintf(
			"本轮由%s%s中的 %s 指令触发。你的最终回复（最后一次工具调用之后的可见文本）会由 Lever 自动以当前用户账号直接发送到该%s，会话内成员均可直接看到。请直接输出要发送的正文，不要添加代拟引导语或收尾说明（如“可以直接按下面这样回复：”“你可以这样回复：”“需要我调整语气吗？”），不要将其包装成待复制草稿，也不要再调用发消息工具重复发送本轮回复。",
			platform, scope, command, target,
		)
	}
	if custom = strings.TrimSpace(custom); custom != "" {
		return base + "\n\n" + custom
	}
	return base
}

func (config personalConfig) match(message personalMessage) (model.PersonalChannelRoute, string, string, bool) {
	return config.matchFor(true, message)
}

func (config personalConfig) matchFor(builtinLarkx bool, message personalMessage) (model.PersonalChannelRoute, string, string, bool) {
	if !config.Listening || config.Account == "" || message.Sender != config.Account || len(message.Text) > 128<<10 ||
		!isValidPersonalID(builtinLarkx, message.ID) || !isValidPersonalID(builtinLarkx, message.Chat) ||
		message.Kind != "dm" && message.Kind != "group" || message.Thread != "" && !isValidPersonalID(builtinLarkx, message.Thread) ||
		message.Parent != "" && !isValidPersonalID(builtinLarkx, message.Parent) ||
		len(config.ChatIDs) != 0 && !slices.Contains(config.ChatIDs, message.Chat) {
		return model.PersonalChannelRoute{}, "", "", false
	}
	text := strings.TrimSpace(message.Text)
	fields := strings.Fields(text)
	if len(fields) != 0 {
		for _, route := range config.Routes {
			if route.Enabled && slices.ContainsFunc(route.Commands, func(command string) bool { return strings.EqualFold(command, fields[0]) }) {
				return route, fields[0], strings.TrimSpace(text[len(fields[0]):]), true
			}
		}
	}
	return model.PersonalChannelRoute{}, "", "", false
}

type personalTurn struct {
	install, binding, channelName, remoteChat, chatName, kind string
	conversation, thread, parent, command, signature          string
	prompt, reaction, rawBody                                 string
	chatMode                                                  model.PersonalChannelChatMode
	replyMode                                                 model.PersonalChannelReplyMode
	needsContext                                              bool
}

func (turn *personalTurn) deliversToChannel() bool {
	return turn.replyMode != model.PersonalChannelReplyLever
}

type personalDestination struct {
	chat          model.Chat
	sessionID     string
	operation     string
	title         string
	sessionTitle  string
	registerScope string
}

func (turn *personalTurn) sourceLabel() string {
	if turn.chatName != "" {
		return turn.chatName
	}
	return turn.remoteChat
}

func (turn *personalTurn) topicTitle(includeSource bool) string {
	if turn.conversation == "dm" || turn.conversation == "chat" {
		return turn.sourceLabel()
	}
	body := clipPersonalRunes(turn.rawBody, 48)
	if includeSource && turn.chatName != "" {
		if body != "" {
			return turn.chatName + " · " + body
		}
		return turn.chatName + " · " + turn.command
	}
	if body == "" {
		return turn.command
	}
	return ""
}

func (turn *personalTurn) channelOrigin() *model.ChannelOrigin {
	return &model.ChannelOrigin{
		Channel:  turn.install,
		ChatID:   turn.remoteChat,
		ChatName: turn.chatName,
		Kind:     turn.kind,
		Command:  turn.command,
	}
}

func (turn *personalTurn) scopedChat(ctx context.Context, tx *sql.Tx, agent, scope string) (model.Chat, error) {
	chat, err := store.Get[model.Chat](ctx, tx, `SELECT c.data FROM personal_channel_chats p
JOIN chats c ON c.id=p.chat_id
WHERE p.binding=? AND p.agent_id=? AND p.scope=?`, turn.binding, agent, scope)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return chat, err
}

func (turn *personalTurn) resolve(ctx context.Context, tx *sql.Tx, agent string) (personalDestination, error) {
	if turn.thread != "" || turn.parent != "" {
		var sessionID, sessionKind, chatData string
		err := tx.QueryRowContext(ctx, `SELECT s.id, s.kind, c.data FROM personal_channel_turns t
JOIN runs r ON r.id=t.run_id JOIN sessions s ON s.id=r.session_id JOIN chats c ON c.id=r.chat_id
WHERE t.binding=? AND t.chat=? AND c.agent_id=? AND ((?<>'' AND t.conversation=?) OR (?<>'' AND t.answer_id=?))
ORDER BY (?<>'' AND t.conversation=?) DESC, t.rowid DESC LIMIT 1`,
			turn.binding, turn.remoteChat, agent,
			turn.thread, turn.thread,
			turn.parent, turn.parent,
			turn.thread, turn.thread,
		).Scan(&sessionID, &sessionKind, &chatData)
		if err == nil {
			var chat model.Chat
			if err := json.Unmarshal([]byte(chatData), &chat); err != nil {
				return personalDestination{}, err
			}
			if sessionKind == "topic" {
				return personalDestination{chat: chat, sessionID: sessionID, operation: "reply"}, nil
			}
			return personalDestination{chat: chat, operation: "main"}, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return personalDestination{}, err
		}
	}
	switch turn.chatMode {
	case model.PersonalChannelChatByChat:
		scope := "chat:" + turn.remoteChat
		chat, err := turn.scopedChat(ctx, tx, agent, scope)
		if err != nil {
			return personalDestination{}, err
		}
		operation, sessionTitle := "topic", turn.topicTitle(false)
		if turn.thread == "" {
			operation, sessionTitle = "main", ""
		}
		registerScope := ""
		if chat.ID == "" {
			registerScope = scope
		}
		return personalDestination{
			chat:          chat,
			operation:     operation,
			title:         turn.channelName + " · " + turn.sourceLabel(),
			sessionTitle:  sessionTitle,
			registerScope: registerScope,
		}, nil
	default:
		scope := "agent"
		chat, err := turn.scopedChat(ctx, tx, agent, scope)
		if err != nil {
			return personalDestination{}, err
		}
		if chat.ID != "" && turn.thread == "" {
			var sessionID string
			err := tx.QueryRowContext(ctx, `SELECT s.id FROM personal_channel_turns t
JOIN runs r ON r.id=t.run_id JOIN sessions s ON s.id=r.session_id
WHERE t.binding=? AND t.chat=? AND r.chat_id=? AND s.kind='topic' AND t.conversation=?
ORDER BY t.rowid DESC LIMIT 1`, turn.binding, turn.remoteChat, chat.ID, turn.conversation).Scan(&sessionID)
			if err == nil {
				return personalDestination{chat: chat, sessionID: sessionID, operation: "reply"}, nil
			}
			if !errors.Is(err, sql.ErrNoRows) {
				return personalDestination{}, err
			}
		}
		registerScope := ""
		if chat.ID == "" {
			registerScope = scope
		}
		return personalDestination{
			chat:          chat,
			operation:     "topic",
			title:         turn.channelName,
			sessionTitle:  turn.topicTitle(true),
			registerScope: registerScope,
		}, nil
	}
}

func (turn *personalTurn) record(ctx context.Context, tx *sql.Tx, runID string) error {
	reactionStatus := "off"
	if turn.reaction != "" {
		reactionStatus = "pending"
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO personal_channel_turns(run_id,binding,chat,conversation,thread,command,signature,context_ready,reaction,reaction_status,chat_name,reply_mode)
VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`, runID, turn.binding, turn.remoteChat, turn.conversation, turn.thread, turn.command, turn.signature, !turn.needsContext, turn.reaction, reactionStatus, turn.chatName, string(turn.replyMode))
	return err
}
