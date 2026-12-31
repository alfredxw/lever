package app

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"log/slog"
	"math/big"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"lever/internal/channelcore"
	"lever/internal/model"
	"lever/internal/plugin"
	larkbot "lever/internal/plugin/builtin/lark-bot"
	"lever/internal/store"
)

// botChannelManager owns runtime state for all built-in Go and external
// bot-stdio-v1 channel plugins under its own mutex—isolated from App.mu.
type botChannelManager struct {
	mu             sync.Mutex
	syncMu         sync.Mutex
	started        bool
	drivers        map[string]plugin.BotChannelDriver
	setupGuides    map[string]string
	icons          map[string]string
	runtimes       map[string]*botChannelRuntime // keyed by bot.ID
	pairs          map[string]botChannelPair     // keyed by bot.ID
	accessRequests map[string][]model.BotAccessRequest
	gate           *channelcore.RateGate
}

type botChannelStoreConfig struct {
	Bots []botChannelConfig `json:"bots,omitempty"`
}

type botChannelConfig struct {
	ID               string                    `json:"id"`
	PluginID         string                    `json:"pluginId"`
	SecretID         string                    `json:"secretId"`
	BotID            string                    `json:"botId,omitempty"`
	BotName          string                    `json:"botName,omitempty"`
	BotUsername      string                    `json:"botUsername,omitempty"`
	Enabled          bool                      `json:"enabled"`
	Binding          botChannelBinding         `json:"binding"`
	ConfiguredFields map[string]string         `json:"configuredFields,omitempty"` // non-secret text fields for UI display
	Settings         model.BotInstanceSettings `json:"settings"`
}

type botChannelBinding struct {
	ID            string `json:"id,omitempty"`
	Name          string `json:"name,omitempty"`
	UserID        string `json:"userId,omitempty"`
	ChatID        string `json:"chatId,omitempty"`
	AgentID       string `json:"agentId,omitempty"`
	LeverChatID   string `json:"leverChatId,omitempty"`
	LastMessageAt string `json:"lastMessageAt,omitempty"`
}

type botChannelPair struct {
	code      string
	expires   time.Time
	candidate plugin.BotInboundMessage
	rejected  map[string]bool
}

type botChannelRuntime struct {
	pluginID     string
	channelID    string
	channelName  string
	botID        string
	secretID     string
	capabilities model.ChannelCapabilities
	instance     plugin.BotChannelInstance
	streams      *botStreamManager
	supervisor   *channelcore.Supervisor
	ctx          context.Context
	cancel       context.CancelFunc
	done         chan struct{}
	state        string
	lastErr      string
}

type botDeliveryMeta struct {
	PluginID        string `json:"pluginId"`
	BotID           string `json:"botId"`
	RemoteChatID    string `json:"remoteChatId,omitempty"`
	RemoteUserID    string `json:"remoteUserId,omitempty"`
	ChatType        string `json:"chatType,omitempty"` // "dm" | "group"
	ReplyTarget     string `json:"replyTarget,omitempty"`
	ThreadID        string `json:"threadId,omitempty"`
	Streaming       bool   `json:"streaming,omitempty"`
	HideLocal       bool   `json:"hideLocal,omitempty"`
	Reaction        string `json:"reaction,omitempty"`
	ReactionDone    string `json:"reactionDone,omitempty"`
	ContextPending  bool   `json:"contextPending,omitempty"`
	StreamMessageID string `json:"streamMessageId,omitempty"`
	StreamThreadID  string `json:"streamThreadId,omitempty"`
	DeliveredChunks int    `json:"deliveredChunks,omitempty"`
	MaxMessageChars int    `json:"maxMessageChars,omitempty"`
}

func newBotChannelManager() *botChannelManager {
	return &botChannelManager{
		drivers:        make(map[string]plugin.BotChannelDriver),
		setupGuides:    make(map[string]string),
		icons:          make(map[string]string),
		runtimes:       make(map[string]*botChannelRuntime),
		pairs:          make(map[string]botChannelPair),
		accessRequests: make(map[string][]model.BotAccessRequest),
		gate: channelcore.NewRateGate(channelcore.RateGateConfig{
			QPS:              12,
			Burst:            12,
			FailureThreshold: 5,
			FailureWindow:    30 * time.Second,
			ProbeInterval:    30 * time.Second,
		}),
	}
}

func isBotChannelPlugin(p model.Plugin) bool {
	channels := p.Manifest.Contributes.Channels
	return len(channels) == 1 && channels[0].Driver == plugin.BotChannelStdioDriver
}

func defaultBotInstanceSettings(caps model.ChannelCapabilities) model.BotInstanceSettings {
	return model.BotInstanceSettings{
		DMMode:              "continuous",
		Streaming:           caps.EditMessage,
		GroupEnabled:        false,
		GroupSessionMode:    "per_group",
		GroupIdleResetHours: 0,
		GroupMention:        "at_only",
		GroupReplyTarget:    "quote",
		DMAccess:            "admin",
		DMWhitelist:         []string{},
		GroupAccess:         "whitelist",
		Admins:              []string{},
		BlockedUsers:        []string{},
		HideLocalAddresses:  true,
		ChatOverrides:       []model.BotChatOverride{},
	}
}

func applyBotPreset(s *model.BotInstanceSettings, preset string) {
	switch preset {
	case "personal":
		s.DMMode = "continuous"
		s.GroupEnabled = false
		s.GroupSessionMode = "per_group"
		s.GroupMention = "at_only"
		s.GroupReplyTarget = "quote"
		s.DMAccess = "admin"
		s.GroupAccess = "whitelist"
	case "dev":
		s.DMMode = "continuous"
		s.GroupEnabled = true
		s.GroupSessionMode = "per_thread"
		s.GroupMention = "thread_free"
		s.GroupReplyTarget = "topic"
		s.DMAccess = "all"
		s.GroupAccess = "whitelist"
	case "oncall":
		s.DMMode = "topic"
		s.GroupEnabled = true
		s.GroupSessionMode = "per_group"
		s.GroupMention = "yield"
		s.GroupReplyTarget = "main"
		s.DMAccess = "whitelist"
		s.GroupAccess = "whitelist"
	}
}

func normalizeBotSettings(s *model.BotInstanceSettings) {
	if s.DMMode != "continuous" && s.DMMode != "topic" {
		s.DMMode = "continuous"
	}
	if s.GroupSessionMode != "per_group" && s.GroupSessionMode != "per_thread" {
		s.GroupSessionMode = "per_group"
	}
	if s.GroupIdleResetHours < 0 {
		s.GroupIdleResetHours = 0
	}
	if s.GroupIdleResetHours > 24*30 {
		s.GroupIdleResetHours = 24 * 30
	}
	switch s.GroupMention {
	case "at_only", "thread_free", "yield", "free":
	default:
		s.GroupMention = "at_only"
	}
	switch s.GroupReplyTarget {
	case "topic", "quote", "main":
	default:
		s.GroupReplyTarget = "quote"
	}
	switch s.DMAccess {
	case "admin", "whitelist", "all":
	default:
		s.DMAccess = "admin"
	}
	if s.GroupAccess != "whitelist" && s.GroupAccess != "any" {
		s.GroupAccess = "whitelist"
	}
	if s.DMWhitelist == nil {
		s.DMWhitelist = []string{}
	}
	if s.Admins == nil {
		s.Admins = []string{}
	}
	if s.BlockedUsers == nil {
		s.BlockedUsers = []string{}
	}
	if s.ChatOverrides == nil {
		s.ChatOverrides = []model.BotChatOverride{}
	}
}

func validateBotSettings(s *model.BotInstanceSettings) error {
	normalizeBotSettings(s)
	if utf8.RuneCountInString(s.DisplayName) > 80 {
		return invalid("Display name can be up to 80 characters")
	}
	if utf8.RuneCountInString(s.DefaultPrompt) > 4000 || strings.ContainsRune(s.DefaultPrompt, '\x00') {
		return invalid("Default prompt can be up to 4000 characters without NUL")
	}
	if len(s.Admins) > 64 || len(s.DMWhitelist) > 256 || len(s.BlockedUsers) > 256 || len(s.ChatOverrides) > 128 {
		return invalid("Too many allowlist, admin, or group override entries")
	}
	seenChats := make(map[string]bool, len(s.ChatOverrides))
	for i := range s.ChatOverrides {
		o := &s.ChatOverrides[i]
		o.ChatID = strings.TrimSpace(o.ChatID)
		if o.ChatID == "" || len(o.ChatID) > 128 || strings.ContainsAny(o.ChatID, "\x00\r\n") {
			return invalid("Group override requires a valid chat ID")
		}
		if seenChats[o.ChatID] {
			return invalid("Duplicate group override for chat " + o.ChatID)
		}
		seenChats[o.ChatID] = true
		if o.ID == "" {
			o.ID = ID()
		}
		if utf8.RuneCountInString(o.Prompt) > 4000 || strings.ContainsRune(o.Prompt, '\x00') {
			return invalid("Group prompt can be up to 4000 characters without NUL")
		}
	}
	return nil
}

func (b botChannelConfig) effectiveAgentID() string {
	if b.Settings.AgentID != "" {
		return b.Settings.AgentID
	}
	return b.Binding.AgentID
}

func (b botChannelConfig) displayTitle() string {
	if name := strings.TrimSpace(b.Settings.DisplayName); name != "" {
		return name
	}
	if name := strings.TrimSpace(b.BotName); name != "" {
		return name
	}
	if name := strings.TrimSpace(b.BotUsername); name != "" {
		return "@" + name
	}
	return b.ID[:min(8, len(b.ID))]
}

func (a *App) botChannelPlugin(ctx context.Context, pluginID string) (model.Plugin, model.ChannelContribution, error) {
	p, err := store.Get[model.Plugin](ctx, a.Store.ReadDB(), "SELECT data FROM plugins WHERE id=?", pluginID)
	if errors.Is(err, sql.ErrNoRows) {
		return model.Plugin{}, model.ChannelContribution{}, notFound("Channel plugin is not installed")
	}
	if err != nil {
		return model.Plugin{}, model.ChannelContribution{}, err
	}
	if !p.Installed || !isBotChannelPlugin(p) {
		return model.Plugin{}, model.ChannelContribution{}, notFound("Plugin does not provide a bot channel")
	}
	return p, p.Manifest.Contributes.Channels[0], nil
}

func (a *App) botChannelDriver(p model.Plugin, contrib model.ChannelContribution) (plugin.BotChannelDriver, error) {
	a.botChannels.mu.Lock()
	drv := a.botChannels.drivers[p.ID]
	a.botChannels.mu.Unlock()
	if drv != nil {
		return drv, nil
	}
	if p.Directory == "" || contrib.Command == "" {
		return nil, invalid("Channel plugin has no executable driver")
	}
	return plugin.StdioBotDriver{
		Directory: p.Directory,
		Command:   contrib.Command,
		DataDir:   filepath.Join(a.Store.Dir, "bot-channels", p.ID),
	}, nil
}

func (a *App) loadBotChannelBots(ctx context.Context, q store.Queryer, pluginID string) ([]botChannelConfig, error) {
	cfg, err := store.Get[botChannelStoreConfig](ctx, q, "SELECT data FROM channel_connections WHERE kind=?", pluginID)
	if errors.Is(err, sql.ErrNoRows) {
		return []botChannelConfig{}, nil
	}
	if err != nil {
		return nil, err
	}
	if cfg.Bots == nil {
		return []botChannelConfig{}, nil
	}
	return cfg.Bots, nil
}

func saveBotChannelBotsTx(ctx context.Context, tx *sql.Tx, pluginID string, bots []botChannelConfig) error {
	_, err := tx.ExecContext(ctx,
		"INSERT INTO channel_connections(kind,data) VALUES(?,?) ON CONFLICT(kind) DO UPDATE SET data=excluded.data",
		pluginID, store.JSON(botChannelStoreConfig{Bots: bots}))
	return err
}

func (a *App) writeBotCredentials(secretID string, creds map[string]string) error {
	return a.Store.Secrets.SetJSON(secretNamespaceChannels, botChannelSecretKey(secretID), creds)
}

func (a *App) readBotCredentials(secretID string) (map[string]string, error) {
	if secretID == "" {
		return nil, os.ErrNotExist
	}
	var creds map[string]string
	ok, err := a.Store.Secrets.GetJSON(secretNamespaceChannels, botChannelSecretKey(secretID), &creds)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, os.ErrNotExist
	}
	return creds, nil
}

func (a *App) removeBotCredentials(secretID string) {
	if secretID == "" || a.Store.Secrets == nil {
		return
	}
	_ = a.Store.Secrets.Delete(secretNamespaceChannels, botChannelSecretKey(secretID))
}

func (a *App) startBotChannels() {
	a.botChannels.mu.Lock()
	if a.botChannels.started || a.ctx.Err() != nil {
		a.botChannels.mu.Unlock()
		return
	}
	a.botChannels.started = true
	a.botChannels.mu.Unlock()

	plugins, err := a.Plugins(a.ctx)
	if err != nil {
		return
	}
	for _, p := range plugins {
		if isBotChannelPlugin(p) {
			a.syncBotChannelPlugin(p.ID)
		}
	}
}

func (a *App) stopAllBotChannels() {
	a.botChannels.syncMu.Lock()
	defer a.botChannels.syncMu.Unlock()
	a.botChannels.mu.Lock()
	a.botChannels.started = false
	for id, rt := range a.botChannels.runtimes {
		rt.cancel()
		delete(a.botChannels.runtimes, id)
	}
	a.botChannels.mu.Unlock()
}

func (a *App) stopBotChannelPlugin(pluginID string) {
	a.botChannels.syncMu.Lock()
	defer a.botChannels.syncMu.Unlock()
	a.stopBotChannelPluginLocked(pluginID)
}

func (a *App) stopBotChannelPluginLocked(pluginID string) {
	a.botChannels.mu.Lock()
	for id, rt := range a.botChannels.runtimes {
		if rt.pluginID == pluginID {
			rt.cancel()
			delete(a.botChannels.runtimes, id)
			a.botChannels.gate.Reset(id)
		}
	}
	a.botChannels.mu.Unlock()
}

func (a *App) syncBotChannelPlugin(pluginID string) {
	a.botChannels.syncMu.Lock()
	defer a.botChannels.syncMu.Unlock()
	if a.ctx.Err() != nil {
		return
	}
	p, contrib, err := a.botChannelPlugin(a.ctx, pluginID)
	if err != nil || !p.Enabled {
		a.stopBotChannelPluginLocked(pluginID)
		return
	}
	bots, err := a.loadBotChannelBots(a.ctx, a.Store.ReadDB(), pluginID)
	if err != nil {
		slog.Warn("load bot channel configs", "plugin", pluginID, "error", err)
		return
	}

	a.botChannels.mu.Lock()
	if !a.botChannels.started {
		a.botChannels.mu.Unlock()
		return
	}
	active := make(map[string]bool, len(bots))
	var toStart []botChannelConfig
	for _, bot := range bots {
		if !bot.Enabled || bot.SecretID == "" {
			continue
		}
		active[bot.ID] = true
		existing := a.botChannels.runtimes[bot.ID]
		if existing != nil && existing.secretID == bot.SecretID && existing.pluginID == pluginID {
			continue
		}
		toStart = append(toStart, bot)
	}
	for id, rt := range a.botChannels.runtimes {
		if rt.pluginID == pluginID && !active[id] {
			rt.cancel()
			delete(a.botChannels.runtimes, id)
			a.botChannels.gate.Reset(id)
		}
	}
	a.botChannels.mu.Unlock()

	for _, bot := range toStart {
		a.startBotInstanceRuntime(p, contrib, bot)
	}
}

// Callers hold syncMu until all goroutines are registered. Shutdown cancels
// a.ctx and takes syncMu in stopAllBotChannels before waiting on a.wg.
// Never take a.mu here: plugin replacement holds it while stopping bots.
func (a *App) startBotInstanceRuntime(p model.Plugin, contrib model.ChannelContribution, cfg botChannelConfig) {
	if a.ctx.Err() != nil {
		return
	}
	drv, err := a.botChannelDriver(p, contrib)
	if err != nil {
		slog.Warn("bot channel driver unavailable", "plugin", p.ID, "bot", cfg.ID, "error", err)
		return
	}
	creds, err := a.readBotCredentials(cfg.SecretID)
	if err != nil {
		a.botChannels.mu.Lock()
		if prev := a.botChannels.runtimes[cfg.ID]; prev != nil {
			prev.cancel()
		}
		ctx, cancel := context.WithCancel(a.ctx)
		a.botChannels.runtimes[cfg.ID] = &botChannelRuntime{
			pluginID: p.ID, channelID: contrib.ID, channelName: contrib.Name,
			botID: cfg.ID, secretID: cfg.SecretID, ctx: ctx, cancel: cancel,
			state: "credentials_missing", lastErr: "Credentials file missing",
		}
		a.botChannels.mu.Unlock()
		return
	}
	inst, err := drv.NewInstance(creds)
	if err != nil {
		slog.Warn("create bot channel instance", "plugin", p.ID, "bot", cfg.ID, "error", err)
		return
	}
	caps := model.ChannelCapabilities{DM: true, Group: true}
	if contrib.Capabilities != nil {
		caps = *contrib.Capabilities
	}

	ctx, cancel := context.WithCancel(a.ctx)
	done := make(chan struct{})
	rt := &botChannelRuntime{
		pluginID:     p.ID,
		channelID:    contrib.ID,
		channelName:  contrib.Name,
		botID:        cfg.ID,
		secretID:     cfg.SecretID,
		capabilities: caps,
		instance:     inst,
		streams:      newBotStreamManager(),
		ctx:          ctx,
		cancel:       cancel,
		done:         done,
		state:        "connecting",
	}

	setState := func(state string, err error, identity *plugin.BotIdentity) {
		a.botChannels.mu.Lock()
		if a.botChannels.runtimes[rt.botID] == rt && ctx.Err() == nil {
			if state != "" {
				rt.state = state
			}
			if err != nil {
				rt.lastErr = err.Error()
			} else if state == "online" {
				rt.lastErr = ""
			}
		}
		a.botChannels.mu.Unlock()
		if identity != nil && (identity.ID != "" || identity.Name != "" || identity.Username != "") {
			a.syncBotChannelIdentity(rt.pluginID, rt.botID, *identity)
		}
	}

	rt.supervisor = channelcore.NewSupervisor(func(state string, err error) {
		setState(state, err, nil)
	})

	a.botChannels.mu.Lock()
	if !a.botChannels.started {
		a.botChannels.mu.Unlock()
		cancel()
		close(done)
		return
	}
	prev := a.botChannels.runtimes[cfg.ID]
	if prev != nil {
		prev.cancel()
	}
	a.botChannels.runtimes[cfg.ID] = rt
	a.botChannels.mu.Unlock()

	if prev != nil && prev.done != nil {
		waitTimer := time.NewTimer(3 * time.Second)
		select {
		case <-prev.done:
		case <-waitTimer.C:
		case <-ctx.Done():
		}
		waitTimer.Stop()
	}

	if ctx.Err() != nil {
		a.botChannels.mu.Lock()
		if a.botChannels.runtimes[cfg.ID] == rt {
			delete(a.botChannels.runtimes, cfg.ID)
		}
		a.botChannels.mu.Unlock()
		cancel()
		close(done)
		return
	}
	a.wg.Add(4)
	go func() {
		defer a.wg.Done()
		channelcore.WatchSleepJump(ctx, 5*time.Second, 20*time.Second, rt.supervisor.Wake)
	}()
	go func() {
		defer a.wg.Done()
		defer close(done)
		err := rt.supervisor.Run(ctx, func(genCtx context.Context, markHealthy func()) error {
			return rt.instance.Listen(genCtx, func(state string, id *plugin.BotIdentity) {
				if state == "online" {
					markHealthy()
				}
				setState(state, nil, id)
			}, func(msgCtx context.Context, msg plugin.BotInboundMessage) error {
				return a.receiveBotChannelMessage(msgCtx, rt, msg)
			})
		})
		if err != nil && ctx.Err() == nil {
			var term *channelcore.TerminalError
			state := "error"
			if errors.As(err, &term) && term.State != "" {
				state = term.State
			}
			setState(state, err, nil)
			cancel()
		}
	}()
	go func() {
		defer a.wg.Done()
		a.runBotChannelDeliveries(rt)
	}()
	go func() {
		defer a.wg.Done()
		a.runBotChannelStreams(rt)
	}()
}

func (a *App) syncBotChannelIdentity(pluginID, botID string, id plugin.BotIdentity) {
	ctx, cancel := context.WithTimeout(a.ctx, 5*time.Second)
	defer cancel()
	_ = a.Store.Write(ctx, func(tx *sql.Tx) error {
		bots, err := a.loadBotChannelBots(ctx, tx, pluginID)
		if err != nil {
			return err
		}
		changed := false
		for i := range bots {
			if bots[i].ID != botID {
				continue
			}
			if id.ID != "" && bots[i].BotID != id.ID {
				bots[i].BotID = id.ID
				changed = true
			}
			if id.Name != "" && bots[i].BotName != id.Name {
				bots[i].BotName = id.Name
				changed = true
			}
			if id.Username != "" && bots[i].BotUsername != id.Username {
				bots[i].BotUsername = id.Username
				changed = true
			}
			break
		}
		if !changed {
			return nil
		}
		return saveBotChannelBotsTx(ctx, tx, pluginID, bots)
	})
}

func (a *App) hasActiveBotChannelBinding(ctx context.Context, pluginID, bindingID string) bool {
	if pluginID == "" || bindingID == "" {
		return false
	}
	p, _, err := a.botChannelPlugin(ctx, pluginID)
	if err != nil || !p.Enabled {
		return false
	}
	bots, err := a.loadBotChannelBots(ctx, a.Store.ReadDB(), pluginID)
	if err != nil {
		return false
	}
	for _, b := range bots {
		if b.ID == bindingID && b.Enabled {
			return true
		}
	}
	return false
}

func (a *App) isReadOnlyBotChannel(ctx context.Context, q store.Queryer, channel string) bool {
	if channel == larkbot.ChannelID {
		return true
	}
	if channel == "" {
		return false
	}
	if q == nil {
		q = a.Store.ReadDB()
	}
	p, err := store.Get[model.Plugin](ctx, q, "SELECT data FROM plugins WHERE id=? AND json_extract(data,'$.installed')=1", channel)
	if err != nil {
		return false
	}
	return isBotChannelPlugin(p)
}

func (a *App) ChannelPluginIconSVG(ctx context.Context, pluginID string) (string, error) {
	a.botChannels.mu.Lock()
	builtinSVG := a.botChannels.icons[pluginID]
	a.botChannels.mu.Unlock()
	if builtinSVG != "" {
		return builtinSVG, nil
	}
	p, err := store.Get[model.Plugin](ctx, a.Store.ReadDB(), "SELECT data FROM plugins WHERE id=?", pluginID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", notFound("Plugin is not installed")
	}
	if err != nil {
		return "", err
	}
	if len(p.Manifest.Contributes.Channels) == 0 {
		return "", notFound("Plugin does not provide a channel icon")
	}
	icon := p.Manifest.Contributes.Channels[0].Icon
	isFile, err := plugin.ValidateViewIcon(icon)
	if err != nil || !isFile {
		return "", notFound("Channel does not declare a custom SVG icon")
	}
	return plugin.ReadViewIconSVG(p.Directory, icon)
}

func (a *App) BotChannelView(ctx context.Context, pluginID string) (model.BotChannelView, error) {
	p, contrib, err := a.botChannelPlugin(ctx, pluginID)
	if err != nil {
		return model.BotChannelView{}, err
	}
	bots, err := a.loadBotChannelBots(ctx, a.Store.ReadDB(), pluginID)
	if err != nil {
		return model.BotChannelView{}, err
	}
	caps := model.ChannelCapabilities{DM: true, Group: true}
	if contrib.Capabilities != nil {
		caps = *contrib.Capabilities
	}
	guide := ""
	a.botChannels.mu.Lock()
	guide = a.botChannels.setupGuides[p.ID]
	a.botChannels.mu.Unlock()
	if guide == "" && contrib.SetupGuide != "" && p.Directory != "" {
		guide, _ = plugin.ReadChannelSetupGuide(p.Directory, contrib.SetupGuide)
	}
	fields := contrib.Fields
	if fields == nil {
		fields = []model.EventSourceField{}
	}
	view := model.BotChannelView{
		PluginID:     p.ID,
		ChannelID:    contrib.ID,
		Name:         contrib.Name,
		Enabled:      p.Enabled,
		Configured:   len(bots) > 0,
		Connection:   "offline",
		Fields:       fields,
		Capabilities: caps,
		SetupGuide:   guide,
		Bots:         make([]model.BotInstanceView, 0, len(bots)),
	}
	nowTime := time.Now()
	anyOnline, anyConnecting, anyError := false, false, false
	type botSnapshot struct {
		conn       string
		lastErr    string
		pairCode   string
		pairCand   string
		pairLocked bool
		reqs       []model.BotAccessRequest
	}
	snaps := make([]botSnapshot, len(bots))
	a.botChannels.mu.Lock()
	for i, b := range bots {
		conn := "offline"
		lastErr := ""
		if !p.Enabled || !b.Enabled {
			conn = "paused"
		} else if b.SecretID == "" {
			conn = "credentials_missing"
		} else {
			if rt := a.botChannels.runtimes[b.ID]; rt != nil {
				conn = rt.state
				lastErr = rt.lastErr
			}
		}
		pairCode, pairCand := "", ""
		pairLocked := false
		if pr, ok := a.botChannels.pairs[b.ID]; ok && nowTime.Before(pr.expires) {
			pairCode = pr.code
			pairCand = pr.candidate.UserID
			pairLocked = len(pr.rejected) >= 5
		}
		reqs := append([]model.BotAccessRequest(nil), a.botChannels.accessRequests[b.ID]...)
		if reqs == nil {
			reqs = []model.BotAccessRequest{}
		}
		snaps[i] = botSnapshot{
			conn:       conn,
			lastErr:    lastErr,
			pairCode:   pairCode,
			pairCand:   pairCand,
			pairLocked: pairLocked,
			reqs:       reqs,
		}
	}
	a.botChannels.mu.Unlock()

	for i, b := range bots {
		snap := snaps[i]
		switch snap.conn {
		case "online":
			anyOnline = true
		case "connecting", "reconnecting":
			anyConnecting = true
		case "error", "auth_failed", "conflict", "credentials_missing":
			anyError = true
		}
		s := b.Settings
		normalizeBotSettings(&s)
		var lastMsgAt string
		_ = a.Store.ReadDB().QueryRowContext(ctx,
			"SELECT COALESCE(MAX(updated_at),'') FROM channel_routes WHERE channel=? AND bot_id=? AND route_kind='session'",
			p.ID, b.ID).Scan(&lastMsgAt)
		if lastMsgAt == "" {
			lastMsgAt = b.Binding.LastMessageAt
		}
		var routeChat string
		_ = a.Store.ReadDB().QueryRowContext(ctx,
			`SELECT r.chat_id FROM channel_routes r JOIN chats c ON c.id=r.chat_id
WHERE r.channel=? AND r.bot_id=? AND r.route_kind='chat' ORDER BY r.updated_at DESC LIMIT 1`,
			p.ID, b.ID).Scan(&routeChat)
		hasRoute := b.Binding.ID != "" || b.Binding.LeverChatID != "" || lastMsgAt != "" || routeChat != ""
		var primaryChat string
		if hasRoute {
			if effAgent := b.effectiveAgentID(); effAgent != "" {
				if canonical, cerr := canonicalAgentMainChat(ctx, a.Store.ReadDB(), effAgent); cerr == nil && canonical.ID != "" {
					primaryChat = canonical.ID
				}
			}
		}
		if primaryChat == "" {
			primaryChat = routeChat
		}
		if primaryChat == "" {
			primaryChat = b.Binding.LeverChatID
		}
		dmSessionID := ""
		if b.Binding.ChatID != "" {
			_ = a.Store.ReadDB().QueryRowContext(ctx,
				`SELECT r.session_id FROM channel_routes r JOIN sessions s ON s.id=r.session_id
WHERE r.channel=? AND r.bot_id=? AND r.route_kind='session' AND r.route_key=? AND s.kind='topic'
  AND (?='' OR s.chat_id=?)
ORDER BY r.updated_at DESC LIMIT 1`,
				p.ID, b.ID, b.Binding.ChatID+":dm", primaryChat, primaryChat).Scan(&dmSessionID)
		}
		if dmSessionID == "" {
			_ = a.Store.ReadDB().QueryRowContext(ctx,
				`SELECT r.session_id FROM channel_routes r JOIN sessions s ON s.id=r.session_id
WHERE r.channel=? AND r.bot_id=? AND r.route_kind='session' AND r.route_key LIKE '%:dm' AND s.kind='topic'
  AND (?='' OR s.chat_id=?)
ORDER BY r.updated_at DESC LIMIT 1`,
				p.ID, b.ID, primaryChat, primaryChat).Scan(&dmSessionID)
		}
		view.Bots = append(view.Bots, model.BotInstanceView{
			ID:               b.ID,
			BotID:            b.BotID,
			BotName:          b.BotName,
			BotUsername:      b.BotUsername,
			Enabled:          b.Enabled,
			Connection:       snap.conn,
			Error:            snap.lastErr,
			OwnerName:        b.Binding.Name,
			ChatID:           primaryChat,
			DMSessionID:      dmSessionID,
			Paired:           b.Binding.ID != "",
			PairCode:         snap.pairCode,
			PairCandidate:    snap.pairCand,
			PairLocked:       snap.pairLocked,
			LastMessageAt:    lastMsgAt,
			ConfiguredFields: b.ConfiguredFields,
			PendingRequests:  snap.reqs,
			Settings:         s,
		})
	}
	if p.Enabled && len(bots) > 0 {
		switch {
		case anyOnline:
			view.Connection = "online"
		case anyConnecting:
			view.Connection = "connecting"
		case anyError:
			view.Connection = "error"
		}
	}
	return view, nil
}

func validateBotCredentials(fields []model.EventSourceField, creds map[string]string, existing map[string]string) (map[string]string, map[string]string, error) {
	merged := make(map[string]string, len(fields))
	publicFields := make(map[string]string)
	for _, f := range fields {
		raw, provided := creds[f.ID]
		val := strings.TrimSpace(raw)
		if f.Kind == "secret" {
			if val == "" && existing != nil {
				val = strings.TrimSpace(existing[f.ID])
			}
		} else if !provided && existing != nil {
			val = strings.TrimSpace(existing[f.ID])
		}
		if val == "" && f.Default != "" {
			val = f.Default
		}
		if f.Required && val == "" {
			return nil, nil, invalid("Missing required field: " + f.Label)
		}
		if len(val) > 4096 || strings.ContainsAny(val, "\x00\r\n") {
			return nil, nil, invalid("Invalid value for field: " + f.Label)
		}
		if val != "" {
			merged[f.ID] = val
			if f.Kind == "text" {
				publicFields[f.ID] = val
			}
		}
	}
	return merged, publicFields, nil
}

func (a *App) CreateBotChannelBot(ctx context.Context, pluginID string, in model.BotCreateInput) (model.BotChannelView, error) {
	p, contrib, err := a.botChannelPlugin(ctx, pluginID)
	if err != nil {
		return model.BotChannelView{}, err
	}
	drv, err := a.botChannelDriver(p, contrib)
	if err != nil {
		return model.BotChannelView{}, err
	}
	creds, publicFields, err := validateBotCredentials(contrib.Fields, in.Credentials, nil)
	if err != nil {
		return model.BotChannelView{}, err
	}
	vctx, vcancel := context.WithTimeout(ctx, 15*time.Second)
	identity, err := drv.Verify(vctx, creds)
	vcancel()
	if err != nil {
		return model.BotChannelView{}, invalid("Credential verification failed: " + err.Error())
	}

	caps := model.ChannelCapabilities{DM: true, Group: true}
	if contrib.Capabilities != nil {
		caps = *contrib.Capabilities
	}
	settings := defaultBotInstanceSettings(caps)
	if in.Settings != nil {
		settings = *in.Settings
	}
	applyBotPreset(&settings, in.Preset)
	if in.DisplayName != "" {
		settings.DisplayName = strings.TrimSpace(in.DisplayName)
	}
	if in.AgentID != "" {
		settings.AgentID = strings.TrimSpace(in.AgentID)
	}
	if settings.AgentID != "" {
		if err := a.ensureActiveAgent(ctx, settings.AgentID); err != nil {
			return model.BotChannelView{}, err
		}
	}
	if err := validateBotSettings(&settings); err != nil {
		return model.BotChannelView{}, err
	}

	secretID := ID()
	if err := a.writeBotCredentials(secretID, creds); err != nil {
		return model.BotChannelView{}, err
	}

	bot := botChannelConfig{
		ID:               ID(),
		PluginID:         pluginID,
		SecretID:         secretID,
		BotID:            identity.ID,
		BotName:          identity.Name,
		BotUsername:      identity.Username,
		Enabled:          true,
		ConfiguredFields: publicFields,
		Settings:         settings,
	}

	err = a.Store.Write(ctx, func(tx *sql.Tx) error {
		bots, err := a.loadBotChannelBots(ctx, tx, pluginID)
		if err != nil {
			return err
		}
		if len(bots) >= 16 {
			return conflict("At most 16 bot instances per channel plugin")
		}
		bots = append(bots, bot)
		if err := saveBotChannelBotsTx(ctx, tx, pluginID, bots); err != nil {
			return err
		}
		// Auto-enable the plugin when the user adds their first bot instance.
		if !p.Enabled {
			p.Enabled = true
			if err := savePlugin(ctx, tx, p); err != nil {
				return err
			}
		}
		return store.Event(tx, model.Event{Type: "plugins"})
	})
	if err != nil {
		a.removeBotCredentials(secretID)
		return model.BotChannelView{}, err
	}
	a.syncBotChannelPlugin(pluginID)
	return a.BotChannelView(ctx, pluginID)
}

func (a *App) UpdateBotChannelCredentials(ctx context.Context, pluginID, botID string, in model.BotCredentialsInput) (model.BotChannelView, error) {
	p, contrib, err := a.botChannelPlugin(ctx, pluginID)
	if err != nil {
		return model.BotChannelView{}, err
	}
	drv, err := a.botChannelDriver(p, contrib)
	if err != nil {
		return model.BotChannelView{}, err
	}
	bots, err := a.loadBotChannelBots(ctx, a.Store.ReadDB(), pluginID)
	if err != nil {
		return model.BotChannelView{}, err
	}
	idx := slices.IndexFunc(bots, func(b botChannelConfig) bool { return b.ID == botID })
	if idx < 0 {
		return model.BotChannelView{}, notFound("Bot instance not found")
	}
	oldCreds, _ := a.readBotCredentials(bots[idx].SecretID)
	merged, publicFields, err := validateBotCredentials(contrib.Fields, in.Credentials, oldCreds)
	if err != nil {
		return model.BotChannelView{}, err
	}
	vctx, vcancel := context.WithTimeout(ctx, 15*time.Second)
	identity, err := drv.Verify(vctx, merged)
	vcancel()
	if err != nil {
		return model.BotChannelView{}, invalid("Credential verification failed: " + err.Error())
	}

	newSecretID := ID()
	if err := a.writeBotCredentials(newSecretID, merged); err != nil {
		return model.BotChannelView{}, err
	}
	oldSecretID := bots[idx].SecretID
	err = a.Store.Write(ctx, func(tx *sql.Tx) error {
		cur, err := a.loadBotChannelBots(ctx, tx, pluginID)
		if err != nil {
			return err
		}
		i := slices.IndexFunc(cur, func(b botChannelConfig) bool { return b.ID == botID })
		if i < 0 {
			return notFound("Bot instance not found")
		}
		cur[i].SecretID = newSecretID
		cur[i].ConfiguredFields = publicFields
		if identity.ID != "" {
			cur[i].BotID = identity.ID
		}
		if identity.Name != "" {
			cur[i].BotName = identity.Name
		}
		if identity.Username != "" {
			cur[i].BotUsername = identity.Username
		}
		if strings.TrimSpace(in.DisplayName) != "" {
			cur[i].Settings.DisplayName = strings.TrimSpace(in.DisplayName)
		}
		return saveBotChannelBotsTx(ctx, tx, pluginID, cur)
	})
	if err != nil {
		a.removeBotCredentials(newSecretID)
		return model.BotChannelView{}, err
	}
	if oldSecretID != "" && oldSecretID != newSecretID {
		a.removeBotCredentials(oldSecretID)
	}
	a.syncBotChannelPlugin(pluginID)
	return a.BotChannelView(ctx, pluginID)
}

func (a *App) UpdateBotChannelSettings(ctx context.Context, pluginID, botID string, in model.BotInstanceSettings) (model.BotChannelView, error) {
	if _, _, err := a.botChannelPlugin(ctx, pluginID); err != nil {
		return model.BotChannelView{}, err
	}
	if err := validateBotSettings(&in); err != nil {
		return model.BotChannelView{}, err
	}
	if in.AgentID != "" {
		if err := a.ensureActiveAgent(ctx, in.AgentID); err != nil {
			return model.BotChannelView{}, err
		}
	}
	err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		bots, err := a.loadBotChannelBots(ctx, tx, pluginID)
		if err != nil {
			return err
		}
		idx := slices.IndexFunc(bots, func(b botChannelConfig) bool { return b.ID == botID })
		if idx < 0 {
			return notFound("Bot instance not found")
		}
		prevAgent := bots[idx].effectiveAgentID()
		effectiveAgent := in.AgentID
		if effectiveAgent == "" {
			effectiveAgent = bots[idx].Binding.AgentID
		}
		agentChanged := in.AgentID != "" && in.AgentID != prevAgent
		if agentChanged {
			for i := range in.ChatOverrides {
				if in.ChatOverrides[i].SessionMode == "pinned" {
					in.ChatOverrides[i].SessionMode = "per_group"
					in.ChatOverrides[i].TargetChatID = ""
					in.ChatOverrides[i].TargetSessionID = ""
					in.ChatOverrides[i].TargetTitle = ""
				}
			}
			if _, err := tx.ExecContext(ctx, "DELETE FROM channel_routes WHERE channel=? AND bot_id=?", pluginID, botID); err != nil {
				return err
			}
		} else {
			prevOverrides := make(map[string]model.BotChatOverride, len(bots[idx].Settings.ChatOverrides))
			for _, o := range bots[idx].Settings.ChatOverrides {
				prevOverrides[o.ChatID] = o
			}
			for i := range in.ChatOverrides {
				o := &in.ChatOverrides[i]
				if o.SessionMode != "pinned" || o.TargetSessionID == "" {
					continue
				}
				prev, hadPrev := prevOverrides[o.ChatID]
				changedTarget := !hadPrev || prev.SessionMode != "pinned" || prev.TargetSessionID != o.TargetSessionID
				if effectiveAgent == "" {
					if changedTarget {
						return invalid("Select a target agent before pinning a group to a Lever topic")
					}
					continue
				}
				var targetChatID string
				qErr := tx.QueryRowContext(ctx, `SELECT c.id FROM sessions s JOIN chats c ON c.id=s.chat_id
WHERE s.id=? AND c.agent_id=? AND s.kind='topic'`, o.TargetSessionID, effectiveAgent).Scan(&targetChatID)
				if errors.Is(qErr, sql.ErrNoRows) {
					if changedTarget {
						return invalid("Pinned Lever topic must be a Topic owned by the bot's active target agent")
					}
					continue
				}
				if qErr != nil {
					return qErr
				}
				o.TargetChatID = targetChatID
			}
		}
		bots[idx].Settings = in
		return saveBotChannelBotsTx(ctx, tx, pluginID, bots)
	})
	if err != nil {
		return model.BotChannelView{}, err
	}
	return a.BotChannelView(ctx, pluginID)
}

func (a *App) SetBotChannelBotEnabled(ctx context.Context, pluginID, botID string, enabled bool) (model.BotChannelView, error) {
	if _, _, err := a.botChannelPlugin(ctx, pluginID); err != nil {
		return model.BotChannelView{}, err
	}
	err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		bots, err := a.loadBotChannelBots(ctx, tx, pluginID)
		if err != nil {
			return err
		}
		idx := slices.IndexFunc(bots, func(b botChannelConfig) bool { return b.ID == botID })
		if idx < 0 {
			return notFound("Bot instance not found")
		}
		bots[idx].Enabled = enabled
		return saveBotChannelBotsTx(ctx, tx, pluginID, bots)
	})
	if err != nil {
		return model.BotChannelView{}, err
	}
	a.syncBotChannelPlugin(pluginID)
	return a.BotChannelView(ctx, pluginID)
}

func (a *App) DeleteBotChannelBot(ctx context.Context, pluginID, botID string) (model.BotChannelView, error) {
	if _, _, err := a.botChannelPlugin(ctx, pluginID); err != nil {
		return model.BotChannelView{}, err
	}
	var secretID string
	err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		bots, err := a.loadBotChannelBots(ctx, tx, pluginID)
		if err != nil {
			return err
		}
		idx := slices.IndexFunc(bots, func(b botChannelConfig) bool { return b.ID == botID })
		if idx < 0 {
			return notFound("Bot instance not found")
		}
		secretID = bots[idx].SecretID
		bots = append(bots[:idx], bots[idx+1:]...)
		if err := cancelChannelDeliveries(ctx, tx, botID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM channel_routes WHERE channel=? AND bot_id=?", pluginID, botID); err != nil {
			return err
		}
		return saveBotChannelBotsTx(ctx, tx, pluginID, bots)
	})
	if err != nil {
		return model.BotChannelView{}, err
	}
	a.botChannels.syncMu.Lock()
	a.botChannels.mu.Lock()
	if rt := a.botChannels.runtimes[botID]; rt != nil {
		rt.cancel()
		delete(a.botChannels.runtimes, botID)
	}
	delete(a.botChannels.pairs, botID)
	delete(a.botChannels.accessRequests, botID)
	a.botChannels.gate.Reset(botID)
	a.botChannels.mu.Unlock()
	a.botChannels.syncMu.Unlock()
	if secretID != "" {
		a.removeBotCredentials(secretID)
	}
	return a.BotChannelView(ctx, pluginID)
}

func (a *App) ReconnectBotChannelBot(ctx context.Context, pluginID, botID string) (model.BotChannelView, error) {
	a.botChannels.syncMu.Lock()
	p, contrib, err := a.botChannelPlugin(ctx, pluginID)
	if err != nil {
		a.botChannels.syncMu.Unlock()
		return model.BotChannelView{}, err
	}
	if !p.Enabled {
		a.botChannels.syncMu.Unlock()
		return model.BotChannelView{}, conflict("Enable the channel plugin first")
	}
	bots, err := a.loadBotChannelBots(ctx, a.Store.ReadDB(), pluginID)
	if err != nil {
		a.botChannels.syncMu.Unlock()
		return model.BotChannelView{}, err
	}
	idx := slices.IndexFunc(bots, func(b botChannelConfig) bool { return b.ID == botID })
	if idx < 0 {
		a.botChannels.syncMu.Unlock()
		return model.BotChannelView{}, notFound("Bot instance not found")
	}
	if bots[idx].Enabled {
		a.botChannels.gate.Reset(botID)
		a.startBotInstanceRuntime(p, contrib, bots[idx])
	}
	a.botChannels.syncMu.Unlock()
	return a.BotChannelView(ctx, pluginID)
}

func newBotPairCode() string {
	const digits = "0123456789"
	var b strings.Builder
	for i := 0; i < 9; i++ {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(digits))))
		if err != nil {
			b.WriteByte('0')
		} else {
			b.WriteByte(digits[n.Int64()])
		}
	}
	return b.String()
}

func (a *App) PairBotChannelBot(ctx context.Context, pluginID, botID string) (model.BotChannelView, error) {
	if _, _, err := a.botChannelPlugin(ctx, pluginID); err != nil {
		return model.BotChannelView{}, err
	}
	bots, err := a.loadBotChannelBots(ctx, a.Store.ReadDB(), pluginID)
	if err != nil {
		return model.BotChannelView{}, err
	}
	if !slices.ContainsFunc(bots, func(b botChannelConfig) bool { return b.ID == botID }) {
		return model.BotChannelView{}, notFound("Bot instance not found")
	}
	a.botChannels.mu.Lock()
	a.botChannels.pairs[botID] = botChannelPair{
		code:     newBotPairCode(),
		expires:  time.Now().Add(10 * time.Minute),
		rejected: map[string]bool{},
	}
	a.botChannels.mu.Unlock()
	return a.BotChannelView(ctx, pluginID)
}

func (a *App) ConfirmBotChannelPair(ctx context.Context, pluginID, botID string, in model.ChannelPairInput) (model.BotChannelView, error) {
	if _, _, err := a.botChannelPlugin(ctx, pluginID); err != nil {
		return model.BotChannelView{}, err
	}
	a.botChannels.mu.Lock()
	pr, ok := a.botChannels.pairs[botID]
	a.botChannels.mu.Unlock()
	if !ok || time.Now().After(pr.expires) || pr.candidate.UserID == "" || pr.candidate.UserID != in.Candidate {
		return model.BotChannelView{}, conflict("Pair request expired or did not match")
	}
	agentID := strings.TrimSpace(in.AgentID)
	if agentID != "" {
		if err := a.ensureActiveAgent(ctx, agentID); err != nil {
			return model.BotChannelView{}, err
		}
	}
	err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		bots, err := a.loadBotChannelBots(ctx, tx, pluginID)
		if err != nil {
			return err
		}
		idx := slices.IndexFunc(bots, func(b botChannelConfig) bool { return b.ID == botID })
		if idx < 0 {
			return notFound("Bot instance not found")
		}
		ownerName := strings.TrimSpace(in.Name)
		if ownerName == "" {
			ownerName = strings.TrimSpace(pr.candidate.UserName)
		}
		if ownerName == "" {
			ownerName = pr.candidate.UserID
		}
		bots[idx].Binding = botChannelBinding{
			ID:      ID(),
			Name:    ownerName,
			UserID:  pr.candidate.UserID,
			ChatID:  pr.candidate.ChatID,
			AgentID: agentID,
		}
		if agentID != "" && bots[idx].Settings.AgentID == "" {
			bots[idx].Settings.AgentID = agentID
		}
		if !slices.Contains(bots[idx].Settings.Admins, pr.candidate.UserID) {
			bots[idx].Settings.Admins = append(bots[idx].Settings.Admins, pr.candidate.UserID)
		}
		return saveBotChannelBotsTx(ctx, tx, pluginID, bots)
	})
	if err != nil {
		return model.BotChannelView{}, err
	}
	a.botChannels.mu.Lock()
	delete(a.botChannels.pairs, botID)
	a.botChannels.mu.Unlock()
	return a.BotChannelView(ctx, pluginID)
}

func (a *App) UnbindBotChannelDM(ctx context.Context, pluginID, botID string) (model.BotChannelView, error) {
	if _, _, err := a.botChannelPlugin(ctx, pluginID); err != nil {
		return model.BotChannelView{}, err
	}
	err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		bots, err := a.loadBotChannelBots(ctx, tx, pluginID)
		if err != nil {
			return err
		}
		idx := slices.IndexFunc(bots, func(b botChannelConfig) bool { return b.ID == botID })
		if idx < 0 {
			return notFound("Bot instance not found")
		}
		oldUserID := bots[idx].Binding.UserID
		bots[idx].Binding = botChannelBinding{}
		if oldUserID != "" {
			bots[idx].Settings.Admins = slices.DeleteFunc(bots[idx].Settings.Admins, func(id string) bool {
				return id == oldUserID
			})
		}
		if _, err := tx.ExecContext(ctx,
			"DELETE FROM channel_routes WHERE channel=? AND bot_id=? AND route_kind='session' AND route_key LIKE '%:dm'",
			pluginID, botID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE channel_deliveries SET status='cancelled', next_retry_at=0
WHERE binding_id=? AND status IN ('pending','failed')
  AND run_id IN (SELECT run_id FROM bot_channel_delivery_meta WHERE plugin_id=? AND json_extract(data,'$.chatType')='dm')`,
			botID, pluginID); err != nil {
			return err
		}
		return saveBotChannelBotsTx(ctx, tx, pluginID, bots)
	})
	if err != nil {
		return model.BotChannelView{}, err
	}
	a.botChannels.mu.Lock()
	delete(a.botChannels.pairs, botID)
	rt := a.botChannels.runtimes[botID]
	a.botChannels.mu.Unlock()
	if rt != nil && rt.streams != nil {
		rt.streams.cancelDM()
	}
	return a.BotChannelView(ctx, pluginID)
}

func (a *App) ResolveBotAccessRequest(ctx context.Context, pluginID, botID string, in model.BotAccessRequestInput) (model.BotChannelView, error) {
	if _, _, err := a.botChannelPlugin(ctx, pluginID); err != nil {
		return model.BotChannelView{}, err
	}
	uid := strings.TrimSpace(in.UserID)
	if uid == "" {
		return model.BotChannelView{}, invalid("User ID is required")
	}
	err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		bots, err := a.loadBotChannelBots(ctx, tx, pluginID)
		if err != nil {
			return err
		}
		idx := slices.IndexFunc(bots, func(b botChannelConfig) bool { return b.ID == botID })
		if idx < 0 {
			return notFound("Bot instance not found")
		}
		s := &bots[idx].Settings
		normalizeBotSettings(s)
		switch in.Action {
		case "allow_dm":
			if !slices.Contains(s.DMWhitelist, uid) {
				s.DMWhitelist = append(s.DMWhitelist, uid)
			}
			if s.DMAccess == "admin" {
				s.DMAccess = "whitelist"
			}
		case "grant_admin":
			if !slices.Contains(s.Admins, uid) {
				s.Admins = append(s.Admins, uid)
			}
		case "block":
			if !slices.Contains(s.BlockedUsers, uid) {
				s.BlockedUsers = append(s.BlockedUsers, uid)
			}
		case "dismiss":
		default:
			return invalid("Unsupported action")
		}
		return saveBotChannelBotsTx(ctx, tx, pluginID, bots)
	})
	if err != nil {
		return model.BotChannelView{}, err
	}
	a.botChannels.mu.Lock()
	a.botChannels.accessRequests[botID] = slices.DeleteFunc(a.botChannels.accessRequests[botID], func(r model.BotAccessRequest) bool {
		return r.UserID == uid
	})
	a.botChannels.mu.Unlock()
	return a.BotChannelView(ctx, pluginID)
}

func (a *App) TestBotChannelBot(ctx context.Context, pluginID, botID string) error {
	bots, err := a.loadBotChannelBots(ctx, a.Store.ReadDB(), pluginID)
	if err != nil {
		return err
	}
	idx := slices.IndexFunc(bots, func(b botChannelConfig) bool { return b.ID == botID })
	if idx < 0 {
		return notFound("Bot instance not found")
	}
	b := bots[idx]
	if b.Binding.ChatID == "" && b.Binding.UserID == "" {
		return conflict("Pair a DM conversation first")
	}
	a.botChannels.mu.Lock()
	rt := a.botChannels.runtimes[botID]
	a.botChannels.mu.Unlock()
	if rt == nil || rt.instance == nil {
		return conflict("Bot is offline")
	}
	tctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	_, err = rt.instance.Deliver(tctx, plugin.BotDeliverRequest{
		ChatID:     b.Binding.ChatID,
		UserID:     b.Binding.UserID,
		DeliveryID: "test-" + ID(),
		Text:       "Lever 连接测试成功 / Lever channel connection verified.",
	})
	return err
}

func (a *App) ListBotChannelChats(ctx context.Context, pluginID, botID string) ([]model.BotKnownChat, error) {
	a.botChannels.mu.Lock()
	rt := a.botChannels.runtimes[botID]
	a.botChannels.mu.Unlock()
	if rt == nil || rt.instance == nil || !rt.capabilities.ListChats {
		return []model.BotKnownChat{}, nil
	}
	dir, ok := rt.instance.(plugin.BotDirectoryInstance)
	if !ok {
		return []model.BotKnownChat{}, nil
	}
	lctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	chats, err := dir.ListChats(lctx)
	if err != nil {
		return []model.BotKnownChat{}, nil
	}
	return chats, nil
}

func (a *App) ListBotChannelTargets(ctx context.Context, pluginID, botID, agentID string) ([]model.FeishuLeverTarget, error) {
	if agentID == "" {
		bots, err := a.loadBotChannelBots(ctx, a.Store.ReadDB(), pluginID)
		if err == nil {
			if idx := slices.IndexFunc(bots, func(b botChannelConfig) bool { return b.ID == botID }); idx >= 0 {
				agentID = bots[idx].effectiveAgentID()
			}
		}
	}
	if agentID == "" {
		return []model.FeishuLeverTarget{}, nil
	}
	return a.listAgentLeverTargets(ctx, agentID)
}

func (a *App) listAgentLeverTargets(ctx context.Context, agentID string) ([]model.FeishuLeverTarget, error) {
	rows, err := a.Store.ReadDB().QueryContext(ctx, `
SELECT s.chat_id, COALESCE(json_extract(c.data,'$.title'),''), s.id, s.kind,
  CASE WHEN s.kind='main' THEN COALESCE(json_extract(c.data,'$.title'),'') ELSE COALESCE(json_extract(s.activity,'$.title'), json_extract(s.data,'$.title'), '') END,
  COALESCE(json_extract(s.activity,'$.messageAt'), json_extract(c.data,'$.updatedAt'), '')
FROM sessions s JOIN chats c ON c.id=s.chat_id
WHERE c.agent_id=? AND s.kind='topic' AND COALESCE(json_extract(c.data,'$.archived'),0)=0
ORDER BY COALESCE(json_extract(s.activity,'$.messageAt'), json_extract(c.data,'$.updatedAt'), '') DESC
LIMIT 100`, agentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.FeishuLeverTarget{}
	for rows.Next() {
		var t model.FeishuLeverTarget
		if err := rows.Scan(&t.ChatID, &t.ChatTitle, &t.SessionID, &t.Kind, &t.Title, &t.UpdatedAt); err != nil {
			continue
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// ChannelSummaries aggregates health, readOnly flags, and icon metadata for
// every built-in and installed messaging channel across Desktop, Hub, and Mobile.
func (a *App) ChannelSummaries(ctx context.Context) []model.ChannelSummary {
	plugins, err := a.Plugins(ctx)
	if err != nil {
		return []model.ChannelSummary{}
	}
	out := make([]model.ChannelSummary, 0, 6)
	for _, p := range plugins {
		switch {
		case p.ID == larkbot.PluginID:
			view := a.FeishuChannel()
			instances := make([]model.ChannelInstanceStatus, 0, len(view.Bots))
			online := 0
			for _, b := range view.Bots {
				if b.Connection == "online" {
					online++
				}
				instances = append(instances, model.ChannelInstanceStatus{
					BindingID:  b.ID,
					Name:       b.BotName,
					Enabled:    b.Enabled,
					Connection: b.Connection,
				})
			}
			out = append(out, model.ChannelSummary{
				Channel:     larkbot.ChannelID,
				PluginID:    p.ID,
				Name:        p.Manifest.Name,
				Mode:        "bot",
				ReadOnly:    true,
				Enabled:     view.Enabled,
				Configured:  view.Configured,
				Connection:  view.Connection,
				BuiltinIcon: "feishu",
				BotCount:    len(view.Bots),
				OnlineCount: online,
				Instances:   instances,
			})
		case isPersonalChannel(p):
			view, verr := a.PersonalChannel(ctx, p.ID)
			if verr != nil {
				continue
			}
			builtinIcon := ""
			if isBuiltinLarkx(p) {
				builtinIcon = "larkx"
			}
			online := 0
			if view.State == "online" {
				online = 1
			}
			out = append(out, model.ChannelSummary{
				Channel:     p.ID,
				PluginID:    p.ID,
				Name:        p.Manifest.Name,
				Mode:        "personal",
				ReadOnly:    false,
				Enabled:     p.Enabled,
				Configured:  view.Account != "",
				Connection:  view.State,
				BuiltinIcon: builtinIcon,
				HasIcon:     strings.HasSuffix(strings.ToLower(p.Manifest.Contributes.Channels[0].Icon), ".svg"),
				BotCount:    boolToInt(view.Account != ""),
				OnlineCount: online,
				Instances: []model.ChannelInstanceStatus{{
					BindingID:  p.ID,
					Name:       p.Manifest.Name,
					Enabled:    p.Enabled && view.Account != "",
					Connection: view.State,
				}},
			})
		case isBotChannelPlugin(p):
			view, verr := a.BotChannelView(ctx, p.ID)
			if verr != nil {
				continue
			}
			builtinIcon := ""
			switch p.ID {
			case "lever.telegram":
				builtinIcon = "telegram"
			case "lever.slack":
				builtinIcon = "slack"
			case "lever.discord":
				builtinIcon = "discord"
			}
			instances := make([]model.ChannelInstanceStatus, 0, len(view.Bots))
			online := 0
			firstErr := ""
			for _, b := range view.Bots {
				if b.Connection == "online" {
					online++
				}
				if firstErr == "" && b.Error != "" {
					firstErr = b.Error
				}
				name := b.Settings.DisplayName
				if name == "" {
					name = b.BotName
				}
				instances = append(instances, model.ChannelInstanceStatus{
					BindingID:  b.ID,
					Name:       name,
					Enabled:    b.Enabled,
					Connection: b.Connection,
					Error:      b.Error,
				})
			}
			a.botChannels.mu.Lock()
			hasBuiltinSVG := a.botChannels.icons[p.ID] != ""
			a.botChannels.mu.Unlock()
			out = append(out, model.ChannelSummary{
				Channel:     p.ID,
				PluginID:    p.ID,
				Name:        p.Manifest.Name,
				Mode:        "bot",
				ReadOnly:    true,
				Enabled:     view.Enabled,
				Configured:  view.Configured,
				Connection:  view.Connection,
				BuiltinIcon: builtinIcon,
				HasIcon:     hasBuiltinSVG || strings.HasSuffix(strings.ToLower(p.Manifest.Contributes.Channels[0].Icon), ".svg"),
				BotCount:    len(view.Bots),
				OnlineCount: online,
				Error:       firstErr,
				Instances:   instances,
			})
		}
	}
	return out
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// ReconnectChannelBinding reconnects a Feishu bot, Personal channel, or Bot
// channel instance by its binding/plugin ID (used by local and remote Admin UI).
func (a *App) ReconnectChannelBinding(ctx context.Context, bindingID string) error {
	bindingID = strings.TrimSpace(bindingID)
	if bindingID == "" {
		return invalid("Binding ID is required")
	}
	// 1. Feishu Bot
	if _, err := a.ReconnectFeishuBot(bindingID); err == nil {
		return nil
	}
	// 2. Personal channel plugin
	if p, cfg, err := a.personalConfig(ctx, bindingID); err == nil && p.Enabled && cfg.Account != "" {
		return a.PersonalAction(ctx, bindingID, "connect", cfg.Region)
	}
	// 3. Generic BotChannel instance
	plugins, err := a.Plugins(ctx)
	if err != nil {
		return err
	}
	for _, p := range plugins {
		if !isBotChannelPlugin(p) {
			continue
		}
		bots, berr := a.loadBotChannelBots(ctx, a.Store.ReadDB(), p.ID)
		if berr != nil {
			continue
		}
		if slices.ContainsFunc(bots, func(b botChannelConfig) bool { return b.ID == bindingID }) {
			_, rerr := a.ReconnectBotChannelBot(ctx, p.ID, bindingID)
			return rerr
		}
	}
	return notFound("Channel binding not found")
}
