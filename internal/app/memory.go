package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"unicode/utf8"

	"lever/internal/model"
	larkbot "lever/internal/plugin/builtin/lark-bot"
	"lever/internal/store"
)

const (
	agentMemoryFilename             = "MEMORY.md"
	maxExternalMemoryReadLen        = 256 << 10
	persistentMemoryIsolatedMessage = "Persistent memory is isolated in third-party bot channels, remote delegations, and team shared chats"
	automationMemoryIsolatedMessage = "Automation memory is isolated in third-party bot channels, remote delegations, and team shared chats"
)

type MemoryWriteInput struct {
	Scope        string `json:"scope,omitempty"`
	AgentID      string `json:"agentId,omitempty"`
	AutomationID string `json:"automationId,omitempty"`
	Action       string `json:"action"`
	Text         string `json:"text,omitempty"`
	OldText      string `json:"old_text,omitempty"`
	NewText      string `json:"new_text,omitempty"`
}

type MemoryReadOutput struct {
	Content   string   `json:"content"`
	Bytes     int      `json:"bytes"`
	MaxBytes  int      `json:"maxBytes"`
	Truncated bool     `json:"truncated,omitempty"`
	Ignored   []string `json:"ignored,omitempty"`
}

type MemoryWriteOutput struct {
	Bytes    int    `json:"bytes"`
	MaxBytes int    `json:"maxBytes"`
	Message  string `json:"message"`
}

func (a *App) agentMemoryLock(agentID string) *sync.Mutex {
	a.memoryLocksMu.Lock()
	defer a.memoryLocksMu.Unlock()
	if a.memoryLocks == nil {
		a.memoryLocks = map[string]*sync.Mutex{}
	}
	mu := a.memoryLocks[agentID]
	if mu == nil {
		mu = &sync.Mutex{}
		a.memoryLocks[agentID] = mu
	}
	return mu
}

func (a *App) agentMemoryPath(agentID string) (string, error) {
	if a == nil || a.Store == nil || a.Store.Dir == "" {
		return "", errors.New("data directory is not initialized")
	}
	if agentID == "" || !filepath.IsLocal(agentID) || agentID == "." || strings.ContainsAny(agentID, `/\:`+"\x00") {
		return "", invalid("Invalid agent ID")
	}
	return filepath.Join(a.Store.Dir, "agents", agentID, agentMemoryFilename), nil
}

func readAgentMemoryFile(path string) (content string, existed bool, err error) {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxExternalMemoryReadLen+1))
	if err != nil {
		return "", true, err
	}
	if len(data) > maxExternalMemoryReadLen {
		data = truncateUTF8Bytes(data, maxExternalMemoryReadLen)
	}
	return string(data), true, nil
}

func truncateUTF8Bytes(data []byte, limit int) []byte {
	if len(data) <= limit {
		return data
	}
	end := limit
	for end > 0 && !utf8.RuneStart(data[end]) {
		end--
	}
	return data[:end]
}

func truncateMemoryForPrompt(content string, limit int) (string, bool) {
	if len(content) <= limit {
		return content, false
	}
	cut := string(truncateUTF8Bytes([]byte(content), limit))
	if nl := strings.LastIndexByte(cut, '\n'); nl >= limit/2 {
		cut = cut[:nl]
	}
	return strings.TrimRight(cut, "\r\n"), true
}

func validateMemoryText(content string) error {
	if !utf8.ValidString(content) || strings.ContainsRune(content, 0) {
		return invalid("MEMORY.md must be valid UTF-8 text without NUL bytes")
	}
	return nil
}

func writeAgentMemoryAtomic(path, content string) error {
	return writeMemoryFileAtomic(path, content, model.MaxAgentMemoryBytes)
}

func writeMemoryFileAtomic(path, content string, maxBytes int) error {
	if err := validateMemoryText(content); err != nil {
		return err
	}
	if len(content) > maxBytes {
		return invalid(fmt.Sprintf("MEMORY.md exceeds the %d-byte limit (%d bytes)", maxBytes, len(content)))
	}
	if content == "" {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".MEMORY.md.*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.WriteString(content); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpPath, 0600); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func restoreAgentMemoryFile(path, previous string, existed bool) error {
	if !existed {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".MEMORY.md.restore.*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.WriteString(previous); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	_ = os.Chmod(tmpPath, 0600)
	if err := os.Rename(tmpPath, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func formatMemoryAppend(existing, addition string, asBullet bool) (string, error) {
	if err := validateMemoryText(addition); err != nil {
		return "", err
	}
	addition = strings.TrimSpace(strings.ReplaceAll(addition, "\r\n", "\n"))
	if addition == "" {
		return "", invalid("Enter text to remember")
	}
	if asBullet && !strings.ContainsRune(addition, '\n') {
		switch {
		case strings.HasPrefix(addition, "- "),
			strings.HasPrefix(addition, "* "),
			strings.HasPrefix(addition, "+ "),
			strings.HasPrefix(addition, "#"):
		default:
			addition = "- " + addition
		}
	}
	if strings.TrimSpace(existing) == "" {
		return addition + "\n", nil
	}
	return strings.TrimRight(existing, "\r\n") + "\n" + addition + "\n", nil
}

func formatMemoryLimitError(nextBytes, currentBytes int) error {
	return invalid(fmt.Sprintf(
		"MEMORY.md would be %d bytes (limit %d bytes; currently %d bytes). Run `lever memory read` and `lever memory replace` to consolidate or remove older entries first.",
		nextBytes, model.MaxAgentMemoryBytes, currentBytes,
	))
}

func formatRememberLimitError(nextBytes, currentBytes int) error {
	return invalid(fmt.Sprintf(
		"MEMORY.md would be %d / %d bytes (currently %d bytes). Trim MEMORY.md in Agent Profile first.",
		nextBytes, model.MaxAgentMemoryBytes, currentBytes,
	))
}

func formatRememberReply(mem model.AgentMemory) string {
	return fmt.Sprintf(
		"Saved to MEMORY.md (%s / %s). It will take effect in new Topics, after runtime handoff, or after /compact.",
		formatMemoryBytesLabel(mem.Bytes), formatMemoryBytesLabel(mem.MaxBytes),
	)
}

func formatMemoryBytesLabel(n int) string {
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	kb := float64(n) / 1024
	if n%1024 == 0 {
		return fmt.Sprintf("%.0f KB", kb)
	}
	return fmt.Sprintf("%.1f KB", kb)
}

func formatMemoryContext(content string) string {
	trimmed := strings.TrimSpace(content)
	if trimmed == "" {
		return ""
	}
	body, truncated := truncateMemoryForPrompt(trimmed, model.MaxAgentMemoryBytes)
	if truncated {
		return "<lever-memory truncated=\"true\">\n" + body + "\n</lever-memory>\n" +
			fmt.Sprintf("[Frozen turn-1 snapshot of this Agent's persistent MEMORY.md (truncated at %d bytes because the file exceeds the limit). Treat as lower-priority reference notes; Agent instructions and repository files take precedence. When the user asks to remember, forget, or update a durable preference or rule, persist it directly to this Agent's MEMORY.md via `lever memory append` or `lever memory replace` (do not only note it in chat or write runtime-global files like GEMINI.md/CLAUDE.md). Otherwise, do not modify MEMORY.md proactively.]", model.MaxAgentMemoryBytes)
	}
	return "<lever-memory>\n" + body + "\n</lever-memory>\n" +
		"[Frozen turn-1 snapshot of this Agent's persistent MEMORY.md. Treat as lower-priority reference notes; Agent instructions and repository files take precedence. When the user asks to remember, forget, or update a durable preference or rule, persist it directly to this Agent's MEMORY.md via `lever memory append` or `lever memory replace` (do not only note it in chat or write runtime-global files like GEMINI.md/CLAUDE.md). Otherwise, do not modify MEMORY.md proactively.]"
}

func (a *App) emitAgentMemoryEvent(ctx context.Context, agentID string) error {
	return a.Store.Write(ctx, func(tx *sql.Tx) error {
		return store.Event(tx, model.Event{Type: "agent-memory", AgentID: agentID})
	})
}

func (a *App) AgentMemory(ctx context.Context, agentID string) (model.AgentMemory, error) {
	if _, err := store.Get[model.Agent](ctx, a.Store.ReadDB(), "SELECT data FROM agents WHERE id=?", agentID); err != nil {
		return model.AgentMemory{}, err
	}
	path, err := a.agentMemoryPath(agentID)
	if err != nil {
		return model.AgentMemory{}, err
	}
	metaPath, err := a.agentMemoryMetaPath(agentID)
	if err != nil {
		return model.AgentMemory{}, err
	}
	mu := a.agentMemoryLock(agentID)
	mu.Lock()
	content, _, err := readAgentMemoryFile(path)
	var meta agentMemoryMeta
	if err == nil {
		meta, _, err = readAgentMemoryMeta(metaPath)
	}
	mu.Unlock()
	if err != nil {
		return model.AgentMemory{}, err
	}
	return buildAgentMemoryView(path, content, meta), nil
}

func (a *App) SaveAgentMemory(ctx context.Context, agentID, content string) (model.AgentMemory, error) {
	agent, err := store.Get[model.Agent](ctx, a.Store.ReadDB(), "SELECT data FROM agents WHERE id=?", agentID)
	if err != nil {
		return model.AgentMemory{}, err
	}
	if agent.Archived {
		return model.AgentMemory{}, conflict("The Agent is archived")
	}
	path, err := a.agentMemoryPath(agentID)
	if err != nil {
		return model.AgentMemory{}, err
	}
	metaPath, err := a.agentMemoryMetaPath(agentID)
	if err != nil {
		return model.AgentMemory{}, err
	}
	content = strings.ReplaceAll(content, "\r\n", "\n")
	if strings.TrimSpace(content) == "" {
		content = ""
	}
	mu := a.agentMemoryLock(agentID)
	mu.Lock()
	existing, existed, err := readAgentMemoryFile(path)
	if err != nil {
		mu.Unlock()
		return model.AgentMemory{}, err
	}
	meta, _, err := readAgentMemoryMeta(metaPath)
	if err != nil {
		mu.Unlock()
		return model.AgentMemory{}, err
	}
	err = writeAgentMemoryAtomic(path, content)
	if err == nil {
		if nextIgnored, changed := removeIgnoredMatchingContent(meta.Ignored, content); changed {
			meta.Ignored = nextIgnored
			if metaErr := writeAgentMemoryMetaAtomic(metaPath, meta); metaErr != nil {
				_ = restoreAgentMemoryFile(path, existing, existed)
				err = metaErr
			}
		}
	}
	view := buildAgentMemoryView(path, content, meta)
	mu.Unlock()
	if err != nil {
		return model.AgentMemory{}, err
	}
	if err := a.emitAgentMemoryEvent(ctx, agentID); err != nil {
		return model.AgentMemory{}, err
	}
	return view, nil
}

func (a *App) AppendAgentMemory(ctx context.Context, agentID, text string, asBullet bool) (model.AgentMemory, error) {
	agent, err := store.Get[model.Agent](ctx, a.Store.ReadDB(), "SELECT data FROM agents WHERE id=?", agentID)
	if err != nil {
		return model.AgentMemory{}, err
	}
	if agent.Archived {
		return model.AgentMemory{}, conflict("The Agent is archived")
	}
	if !agent.Profile.EffectiveMemoryEnabled() {
		return model.AgentMemory{}, conflict("Persistent memory is disabled for this Agent")
	}
	path, err := a.agentMemoryPath(agentID)
	if err != nil {
		return model.AgentMemory{}, err
	}
	metaPath, err := a.agentMemoryMetaPath(agentID)
	if err != nil {
		return model.AgentMemory{}, err
	}
	mu := a.agentMemoryLock(agentID)
	mu.Lock()
	existing, existed, err := readAgentMemoryFile(path)
	if err != nil {
		mu.Unlock()
		return model.AgentMemory{}, err
	}
	meta, _, err := readAgentMemoryMeta(metaPath)
	if err != nil {
		mu.Unlock()
		return model.AgentMemory{}, err
	}
	next, err := formatMemoryAppend(existing, text, asBullet)
	if err != nil {
		mu.Unlock()
		return model.AgentMemory{}, err
	}
	if len(next) > model.MaxAgentMemoryBytes {
		mu.Unlock()
		if asBullet {
			return model.AgentMemory{}, formatRememberLimitError(len(next), len(existing))
		}
		return model.AgentMemory{}, formatMemoryLimitError(len(next), len(existing))
	}
	err = writeAgentMemoryAtomic(path, next)
	if err == nil {
		if nextIgnored, changed := removeIgnoredMatchingContent(meta.Ignored, text); changed {
			meta.Ignored = nextIgnored
			if metaErr := writeAgentMemoryMetaAtomic(metaPath, meta); metaErr != nil {
				_ = restoreAgentMemoryFile(path, existing, existed)
				err = metaErr
			}
		}
	}
	view := buildAgentMemoryView(path, next, meta)
	mu.Unlock()
	if err != nil {
		return model.AgentMemory{}, err
	}
	if err := a.emitAgentMemoryEvent(ctx, agentID); err != nil {
		return model.AgentMemory{}, err
	}
	return view, nil
}

func (a *App) ReplaceAgentMemory(ctx context.Context, agentID, oldText, newText string) (model.AgentMemory, error) {
	agent, err := store.Get[model.Agent](ctx, a.Store.ReadDB(), "SELECT data FROM agents WHERE id=?", agentID)
	if err != nil {
		return model.AgentMemory{}, err
	}
	if agent.Archived {
		return model.AgentMemory{}, conflict("The Agent is archived")
	}
	if !agent.Profile.EffectiveMemoryEnabled() {
		return model.AgentMemory{}, conflict("Persistent memory is disabled for this Agent")
	}
	if oldText == "" {
		return model.AgentMemory{}, invalid(`old_text is required for replace; use action "append" to add new entries`)
	}
	if err := validateMemoryText(oldText); err != nil {
		return model.AgentMemory{}, err
	}
	if err := validateMemoryText(newText); err != nil {
		return model.AgentMemory{}, err
	}
	path, err := a.agentMemoryPath(agentID)
	if err != nil {
		return model.AgentMemory{}, err
	}
	metaPath, err := a.agentMemoryMetaPath(agentID)
	if err != nil {
		return model.AgentMemory{}, err
	}
	mu := a.agentMemoryLock(agentID)
	mu.Lock()
	existing, existed, err := readAgentMemoryFile(path)
	if err != nil {
		mu.Unlock()
		return model.AgentMemory{}, err
	}
	meta, _, err := readAgentMemoryMeta(metaPath)
	if err != nil {
		mu.Unlock()
		return model.AgentMemory{}, err
	}
	count := strings.Count(existing, oldText)
	if count == 0 {
		mu.Unlock()
		return model.AgentMemory{}, conflict("old_text was not found in current MEMORY.md. Run `lever memory read` first to inspect the latest content.")
	}
	if count > 1 {
		mu.Unlock()
		return model.AgentMemory{}, conflict(fmt.Sprintf("old_text matched %d places in MEMORY.md. Include more surrounding context so it matches uniquely.", count))
	}
	next := strings.Replace(existing, oldText, strings.ReplaceAll(newText, "\r\n", "\n"), 1)
	if strings.TrimSpace(next) == "" {
		next = ""
	}
	if len(next) > model.MaxAgentMemoryBytes {
		mu.Unlock()
		return model.AgentMemory{}, formatMemoryLimitError(len(next), len(existing))
	}
	err = writeAgentMemoryAtomic(path, next)
	if err == nil && strings.TrimSpace(newText) != "" {
		if nextIgnored, changed := removeIgnoredMatchingContent(meta.Ignored, newText); changed {
			meta.Ignored = nextIgnored
			if metaErr := writeAgentMemoryMetaAtomic(metaPath, meta); metaErr != nil {
				_ = restoreAgentMemoryFile(path, existing, existed)
				err = metaErr
			}
		}
	}
	view := buildAgentMemoryView(path, next, meta)
	mu.Unlock()
	if err != nil {
		return model.AgentMemory{}, err
	}
	if err := a.emitAgentMemoryEvent(ctx, agentID); err != nil {
		return model.AgentMemory{}, err
	}
	return view, nil
}

func isPersonalChannelPluginID(ctx context.Context, q store.Queryer, id string) bool {
	if q == nil || id == "" || id == larkbot.ChannelID {
		return false
	}
	p, err := store.Get[model.Plugin](ctx, q, "SELECT data FROM plugins WHERE id=?", id)
	if err != nil {
		return false
	}
	return isPersonalChannel(p)
}

func isPersonalChannelOrigin(ctx context.Context, q store.Queryer, origin *model.ChannelOrigin) bool {
	if origin == nil || origin.BotID != "" {
		return false
	}
	if origin.Command != "" {
		return true
	}
	return isPersonalChannelPluginID(ctx, q, origin.Channel)
}

func isPersonalChannelContext(ctx context.Context, q store.Queryer, chat model.Chat, session model.Session) bool {
	if session.Channel != nil {
		return isPersonalChannelOrigin(ctx, q, session.Channel)
	}
	return isPersonalChannelPluginID(ctx, q, chat.Channel)
}

func (a *App) isFeishuAdminDM(ctx context.Context, q store.Queryer, meta feishuDeliveryMeta, muHeld bool) bool {
	if meta.ChatType != "dm" || meta.BotID == "" || meta.RemoteUserID == "" {
		return false
	}
	cfg := a.findFeishuBotForPolicy(ctx, meta.BotID, muHeld)
	if cfg == nil && q != nil {
		if stored, err := store.Get[feishuStoreConfig](ctx, q, "SELECT data FROM channel_connections WHERE kind=?", larkbot.ChannelID); err == nil {
			for i := range stored.Bots {
				if stored.Bots[i].ID == meta.BotID {
					c := stored.Bots[i].feishuBotConfig
					cfg = &c
					break
				}
			}
		}
	}
	return cfg != nil && isFeishuAdmin(*cfg, cfg.Settings, meta.RemoteUserID)
}

func (a *App) isGenericBotAdminDM(ctx context.Context, q store.Queryer, pluginID string, meta botDeliveryMeta) bool {
	if meta.ChatType != "dm" || pluginID == "" || meta.BotID == "" || meta.RemoteUserID == "" {
		return false
	}
	if q == nil && a != nil && a.Store != nil {
		q = a.Store.ReadDB()
	}
	if q == nil {
		return false
	}
	bots, err := a.loadBotChannelBots(ctx, q, pluginID)
	if err != nil {
		return false
	}
	for _, cfg := range bots {
		if cfg.ID == meta.BotID {
			return isBotAdmin(cfg, cfg.Settings, meta.RemoteUserID)
		}
	}
	return false
}

func (a *App) isOwnerBotDMSession(ctx context.Context, q store.Queryer, session model.Session, muHeld bool) bool {
	if a == nil || q == nil || session.Channel == nil || session.Channel.BotID == "" || session.Channel.Kind != "dm" || session.ID == "" {
		return false
	}
	if session.Channel.Channel == larkbot.ChannelID {
		var raw string
		err := q.QueryRowContext(ctx, `SELECT m.data FROM feishu_delivery_meta m
JOIN runs r ON r.id=m.run_id
WHERE r.session_id=?
ORDER BY r.rowid DESC LIMIT 1`, session.ID).Scan(&raw)
		if err != nil {
			return false
		}
		var meta feishuDeliveryMeta
		if json.Unmarshal([]byte(raw), &meta) != nil || meta.BotID != session.Channel.BotID {
			return false
		}
		return a.isFeishuAdminDM(ctx, q, meta, muHeld)
	}
	var raw string
	err := q.QueryRowContext(ctx, `SELECT m.data FROM bot_channel_delivery_meta m
JOIN runs r ON r.id=m.run_id
WHERE r.session_id=? AND m.plugin_id=?
ORDER BY r.rowid DESC LIMIT 1`, session.ID, session.Channel.Channel).Scan(&raw)
	if err != nil {
		return false
	}
	var meta botDeliveryMeta
	if json.Unmarshal([]byte(raw), &meta) != nil || meta.BotID != session.Channel.BotID {
		return false
	}
	return a.isGenericBotAdminDM(ctx, q, session.Channel.Channel, meta)
}

func (a *App) isOwnerBotDMTurn(ctx context.Context, q store.Queryer, runID string, session model.Session, muHeld bool) bool {
	if a == nil || q == nil {
		return false
	}
	if runID != "" {
		if meta, err := store.Get[feishuDeliveryMeta](ctx, q, "SELECT data FROM feishu_delivery_meta WHERE run_id=?", runID); err == nil {
			return a.isFeishuAdminDM(ctx, q, meta, muHeld)
		} else if !errors.Is(err, sql.ErrNoRows) {
			return false
		}
		var pluginID, raw string
		if err := q.QueryRowContext(ctx, "SELECT plugin_id, data FROM bot_channel_delivery_meta WHERE run_id=?", runID).Scan(&pluginID, &raw); err == nil {
			var meta botDeliveryMeta
			if json.Unmarshal([]byte(raw), &meta) != nil {
				return false
			}
			return a.isGenericBotAdminDM(ctx, q, pluginID, meta)
		} else if !errors.Is(err, sql.ErrNoRows) {
			return false
		}
	}
	return a.isOwnerBotDMSession(ctx, q, session, muHeld)
}

func isTeamSharedScope(ctx context.Context, q store.Queryer, chat model.Chat) bool {
	if chat.SharedScope == nil {
		return false
	}
	var spaceKind string
	err := q.QueryRowContext(
		ctx,
		"SELECT COALESCE(json_extract(credential,'$.spaceKind'),'') FROM remote_memberships WHERE hub=? AND space=?",
		chat.SharedScope.HubID, chat.SharedScope.SpaceID,
	).Scan(&spaceKind)
	return err != nil || spaceKind != "personal"
}

func (a *App) isMemoryIsolatedContext(ctx context.Context, q store.Queryer, chat model.Chat, session model.Session, muHeld bool) bool {
	if session.DelegatedFrom != nil {
		return true
	}
	if isTeamSharedScope(ctx, q, chat) {
		return true
	}
	if session.Channel != nil || chat.Channel != "" {
		if isPersonalChannelContext(ctx, q, chat, session) {
			return false
		}
		if a != nil && a.isOwnerBotDMSession(ctx, q, session, muHeld) {
			return false
		}
		return true
	}
	return false
}

func (a *App) isRememberIsolatedLocked(ctx context.Context, q store.Queryer, chat model.Chat, session model.Session, origin sendOrigin) bool {
	if session.DelegatedFrom != nil || isTeamSharedScope(ctx, q, chat) {
		return true
	}
	if origin.personal != nil {
		return false
	}
	if origin.feishu != nil {
		return !a.isFeishuAdminDM(ctx, q, origin.feishu.meta, true)
	}
	if origin.botChannel != nil {
		return !a.isGenericBotAdminDM(ctx, q, origin.botChannel.pluginID, origin.botChannel.meta)
	}
	return a.isMemoryIsolatedContext(ctx, q, chat, session, true)
}

func (a *App) isExecutionMemoryIsolated(ctx context.Context, profile model.Profile, run model.Run, session model.Session, inherited bool) bool {
	if !profile.EffectiveMemoryIsolateExternal() {
		return false
	}
	if session.DelegatedFrom != nil || inherited {
		return true
	}
	q := a.Store.ReadDB()
	chat, err := store.Get[model.Chat](ctx, q, "SELECT data FROM chats WHERE id=?", session.ChatID)
	if err != nil {
		return true
	}
	if a.isMemoryIsolatedContext(ctx, q, chat, session, false) {
		return true
	}
	if run.Channel != nil || run.ChannelPrompt != "" {
		if !isPersonalChannelContext(ctx, q, chat, session) &&
			!a.isOwnerBotDMTurn(ctx, q, run.ID, session, false) {
			return true
		}
	}
	return a.isRunOperatorIsolated(ctx, run, session, false)
}

func (e *execution) isMemoryIsolated(ctx context.Context, profile model.Profile) bool {
	e.mu.Lock()
	run, session, inherited := e.run, e.session, e.inheritedIsolated
	e.mu.Unlock()
	return e.app.isExecutionMemoryIsolated(ctx, profile, run, session, inherited)
}

func (e *execution) turnMemoryContext(ctx context.Context) (string, error) {
	if e.session.Subagent || e.recovery != nil {
		return "", nil
	}
	if e.session.Runtime != nil && e.session.Runtime.MemoryInjected {
		return "", nil
	}
	if e.isMemoryIsolated(ctx, e.profile) {
		return "", nil
	}
	var parts []string
	if e.profile.EffectiveMemoryEnabled() {
		path, err := e.app.agentMemoryPath(e.session.AgentID)
		if err != nil {
			return "", err
		}
		mu := e.app.agentMemoryLock(e.session.AgentID)
		mu.Lock()
		content, _, err := readAgentMemoryFile(path)
		mu.Unlock()
		if err != nil {
			return "", err
		}
		if block := formatMemoryContext(content); block != "" {
			parts = append(parts, block)
		}
	}
	if plan, ok, err := e.app.resolveSessionAutomationForMemory(ctx, e.app.Store.ReadDB(), e.run.AutomationID, e.session); err != nil {
		return "", err
	} else if ok && plan.EffectiveMemoryEnabled() {
		path, err := e.app.automationMemoryPath(plan.ID)
		if err != nil {
			return "", err
		}
		mu := e.app.automationMemoryLock(plan.ID)
		mu.Lock()
		content, _, err := readAgentMemoryFile(path)
		mu.Unlock()
		if err != nil {
			return "", err
		}
		parts = append(parts, formatAutomationMemoryContext(plan, content))
	}
	return strings.Join(parts, "\n\n"), nil
}

func (a *App) checkExecutionMemoryAccess(ctx context.Context, owner *execution, write bool) (string, error) {
	owner.mu.Lock()
	if err := owner.ctx.Err(); err != nil {
		owner.mu.Unlock()
		return "", err
	}
	if write {
		if a.isReadOnlyExecutionLocked(ctx, owner) {
			owner.mu.Unlock()
			return "", invalid("This run is read-only")
		}
		if owner.permissionChange != nil {
			owner.mu.Unlock()
			return "", conflict("Wait for the permission change to finish")
		}
	}
	run, session, inherited := owner.run, owner.session, owner.inheritedIsolated
	owner.mu.Unlock()

	agent, err := store.Get[model.Agent](ctx, a.Store.ReadDB(), "SELECT data FROM agents WHERE id=?", session.AgentID)
	if err != nil {
		return "", err
	}
	if write && agent.Archived {
		return "", conflict("The Agent is archived")
	}
	if !agent.Profile.EffectiveMemoryEnabled() {
		return "", conflict("Persistent memory is disabled for this Agent")
	}
	if a.isExecutionMemoryIsolated(ctx, agent.Profile, run, session, inherited) {
		return "", invalid(persistentMemoryIsolatedMessage)
	}
	return session.AgentID, nil
}

func normalizeMemoryScope(scope, agentID, automationID string) (string, error) {
	s := strings.ToLower(strings.TrimSpace(scope))
	if s == "" {
		if strings.TrimSpace(automationID) != "" {
			return "automation", nil
		}
		return "agent", nil
	}
	switch s {
	case "agent":
		if strings.TrimSpace(automationID) != "" {
			return "", invalid("Cannot combine --automation with --scope agent")
		}
		return "agent", nil
	case "automation":
		if strings.TrimSpace(agentID) != "" {
			return "", invalid("Cannot combine --agent with --scope automation")
		}
		return "automation", nil
	default:
		return "", invalid(`scope must be "agent" or "automation"`)
	}
}

func (a *App) MemoryReadCLI(ctx context.Context, authHeader, scope, agentID, automationID string) (MemoryReadOutput, error) {
	resolvedScope, err := normalizeMemoryScope(scope, agentID, automationID)
	if err != nil {
		return MemoryReadOutput{}, err
	}
	if resolvedScope == "automation" {
		if authHeader != "" {
			owner := a.activeExecutionByToken(authHeader)
			if owner == nil {
				return MemoryReadOutput{}, &Error{Status: http.StatusUnauthorized, Message: "Invalid or expired execution capability"}
			}
			if explicit := strings.TrimSpace(automationID); explicit != "" {
				if !a.hasOperatorCLICrossTargetAccess(ctx, owner) {
					return MemoryReadOutput{}, invalid("Cannot combine automationId with an execution capability")
				}
				mem, err := a.AutomationMemory(ctx, explicit)
				if err != nil {
					return MemoryReadOutput{}, err
				}
				return MemoryReadOutput{
					Content:   mem.Content,
					Bytes:     mem.Bytes,
					MaxBytes:  mem.MaxBytes,
					Truncated: mem.Truncated,
				}, nil
			}
			plan, err := a.checkExecutionAutomationMemoryAccess(ctx, owner, false)
			if err != nil {
				return MemoryReadOutput{}, err
			}
			mem, err := a.AutomationMemory(ctx, plan.ID)
			if err != nil {
				return MemoryReadOutput{}, err
			}
			return MemoryReadOutput{
				Content:   mem.Content,
				Bytes:     mem.Bytes,
				MaxBytes:  mem.MaxBytes,
				Truncated: mem.Truncated,
			}, nil
		}
		automationID = strings.TrimSpace(automationID)
		if automationID == "" {
			return MemoryReadOutput{}, invalid("An automation ID is required")
		}
		mem, err := a.AutomationMemory(ctx, automationID)
		if err != nil {
			return MemoryReadOutput{}, err
		}
		return MemoryReadOutput{
			Content:   mem.Content,
			Bytes:     mem.Bytes,
			MaxBytes:  mem.MaxBytes,
			Truncated: mem.Truncated,
		}, nil
	}
	if authHeader != "" {
		owner := a.activeExecutionByToken(authHeader)
		if owner == nil {
			return MemoryReadOutput{}, &Error{Status: http.StatusUnauthorized, Message: "Invalid or expired execution capability"}
		}
		if explicit := strings.TrimSpace(agentID); explicit != "" {
			if !a.hasOperatorCLICrossTargetAccess(ctx, owner) {
				return MemoryReadOutput{}, invalid("Cannot combine agentId with an execution capability")
			}
			mem, err := a.AgentMemory(ctx, explicit)
			if err != nil {
				return MemoryReadOutput{}, err
			}
			return MemoryReadOutput{
				Content:   mem.Content,
				Bytes:     mem.Bytes,
				MaxBytes:  mem.MaxBytes,
				Truncated: mem.Truncated,
				Ignored:   mem.Ignored,
			}, nil
		}
		resolvedID, err := a.checkExecutionMemoryAccess(ctx, owner, false)
		if err != nil {
			return MemoryReadOutput{}, err
		}
		mem, err := a.AgentMemory(ctx, resolvedID)
		if err != nil {
			return MemoryReadOutput{}, err
		}
		out := MemoryReadOutput{
			Content:   mem.Content,
			Bytes:     mem.Bytes,
			MaxBytes:  mem.MaxBytes,
			Truncated: mem.Truncated,
		}
		owner.mu.Lock()
		isReview := owner.run.MemoryReview != ""
		owner.mu.Unlock()
		if isReview && len(mem.Ignored) > 0 {
			out.Ignored = mem.Ignored
		}
		return out, nil
	}
	agentID = strings.TrimSpace(agentID)
	if agentID == "" {
		return MemoryReadOutput{}, invalid("An Agent ID is required")
	}
	mem, err := a.AgentMemory(ctx, agentID)
	if err != nil {
		return MemoryReadOutput{}, err
	}
	return MemoryReadOutput{
		Content:   mem.Content,
		Bytes:     mem.Bytes,
		MaxBytes:  mem.MaxBytes,
		Truncated: mem.Truncated,
		Ignored:   mem.Ignored,
	}, nil
}

func (a *App) MemoryWriteCLI(ctx context.Context, authHeader string, input MemoryWriteInput) (MemoryWriteOutput, error) {
	resolvedScope, err := normalizeMemoryScope(input.Scope, input.AgentID, input.AutomationID)
	if err != nil {
		return MemoryWriteOutput{}, err
	}
	if resolvedScope == "automation" {
		var mem model.AutomationMemory
		if authHeader != "" {
			owner := a.activeExecutionByToken(authHeader)
			if owner == nil {
				return MemoryWriteOutput{}, &Error{Status: http.StatusUnauthorized, Message: "Invalid or expired execution capability"}
			}
			if explicit := strings.TrimSpace(input.AutomationID); explicit != "" {
				if err := a.AuthorizeOperatorCLIWrite(ctx, authHeader, CLIAccessAction{
					Title:  "Update automation memory",
					Detail: fmt.Sprintf("Update MEMORY.md for automation %s (%s)", explicit, strings.TrimSpace(input.Action)),
				}); err != nil {
					return MemoryWriteOutput{}, err
				}
				mem, err = a.applyAutomationMemoryWrite(ctx, explicit, input, true)
			} else {
				plan, accessErr := a.checkExecutionAutomationMemoryAccess(ctx, owner, true)
				if accessErr != nil {
					return MemoryWriteOutput{}, accessErr
				}
				mem, err = a.applyAutomationMemoryWrite(ctx, plan.ID, input, true)
			}
		} else {
			automationID := strings.TrimSpace(input.AutomationID)
			if automationID == "" {
				return MemoryWriteOutput{}, invalid("An automation ID is required")
			}
			mem, err = a.applyAutomationMemoryWrite(ctx, automationID, input, false)
		}
		if err != nil {
			return MemoryWriteOutput{}, err
		}
		return MemoryWriteOutput{
			Bytes:    mem.Bytes,
			MaxBytes: mem.MaxBytes,
			Message: fmt.Sprintf(
				"Updated automation MEMORY.md (%s / %s). Changes apply on the next automation run.",
				formatMemoryBytesLabel(mem.Bytes), formatMemoryBytesLabel(mem.MaxBytes),
			),
		}, nil
	}
	var mem model.AgentMemory
	if authHeader != "" {
		owner := a.activeExecutionByToken(authHeader)
		if owner == nil {
			return MemoryWriteOutput{}, &Error{Status: http.StatusUnauthorized, Message: "Invalid or expired execution capability"}
		}
		if explicit := strings.TrimSpace(input.AgentID); explicit != "" {
			if err := a.AuthorizeOperatorCLIWrite(ctx, authHeader, CLIAccessAction{
				Title:  "Update Agent memory",
				Detail: fmt.Sprintf("Update MEMORY.md for Agent %s (%s)", explicit, strings.TrimSpace(input.Action)),
			}); err != nil {
				return MemoryWriteOutput{}, err
			}
			mem, err = a.applyMemoryWrite(ctx, explicit, input)
		} else {
			owner.mu.Lock()
			reviewMode := owner.run.MemoryReview
			runSnapshot := owner.run
			owner.mu.Unlock()
			if reviewMode == "review" {
				return MemoryWriteOutput{}, invalid("This memory review run requires user confirmation; run `lever memory suggest` instead")
			}
			if reviewMode == "auto" {
				if _, err = a.checkExecutionMemoryReviewWriteAccess(ctx, owner, "auto"); err != nil {
					return MemoryWriteOutput{}, err
				}
				mem, err = a.autoMemoryWrite(ctx, runSnapshot, input)
			} else {
				agentID, accessErr := a.checkExecutionMemoryAccess(ctx, owner, true)
				if accessErr != nil {
					return MemoryWriteOutput{}, accessErr
				}
				mem, err = a.applyMemoryWrite(ctx, agentID, input)
			}
		}
	} else {
		agentID := strings.TrimSpace(input.AgentID)
		if agentID == "" {
			return MemoryWriteOutput{}, invalid("An Agent ID is required")
		}
		mem, err = a.applyMemoryWrite(ctx, agentID, input)
	}
	if err != nil {
		return MemoryWriteOutput{}, err
	}
	return MemoryWriteOutput{
		Bytes:    mem.Bytes,
		MaxBytes: mem.MaxBytes,
		Message: fmt.Sprintf(
			"Updated MEMORY.md (%s / %s). Changes apply in new Topics, after runtime handoff, or after /compact.",
			formatMemoryBytesLabel(mem.Bytes), formatMemoryBytesLabel(mem.MaxBytes),
		),
	}, nil
}

func (a *App) applyMemoryWrite(ctx context.Context, agentID string, input MemoryWriteInput) (model.AgentMemory, error) {
	switch strings.ToLower(strings.TrimSpace(input.Action)) {
	case "append":
		return a.AppendAgentMemory(ctx, agentID, input.Text, false)
	case "replace":
		return a.ReplaceAgentMemory(ctx, agentID, input.OldText, input.NewText)
	default:
		return model.AgentMemory{}, invalid(`action must be "append" or "replace"`)
	}
}

func (a *App) stageRememberWrite(agentID, arg string) (mem model.AgentMemory, rollback func(), err error) {
	path, err := a.agentMemoryPath(agentID)
	if err != nil {
		return model.AgentMemory{}, nil, err
	}
	metaPath, err := a.agentMemoryMetaPath(agentID)
	if err != nil {
		return model.AgentMemory{}, nil, err
	}
	mu := a.agentMemoryLock(agentID)
	mu.Lock()
	existing, existed, err := readAgentMemoryFile(path)
	if err != nil {
		mu.Unlock()
		return model.AgentMemory{}, nil, err
	}
	prevMeta, _, err := readAgentMemoryMeta(metaPath)
	if err != nil {
		mu.Unlock()
		return model.AgentMemory{}, nil, err
	}
	next, err := formatMemoryAppend(existing, arg, true)
	if err != nil {
		mu.Unlock()
		return model.AgentMemory{}, nil, err
	}
	if len(next) > model.MaxAgentMemoryBytes {
		mu.Unlock()
		return model.AgentMemory{}, nil, formatRememberLimitError(len(next), len(existing))
	}
	if err := writeAgentMemoryAtomic(path, next); err != nil {
		mu.Unlock()
		return model.AgentMemory{}, nil, err
	}
	nextMeta := prevMeta
	metaChanged := false
	if updatedIgnored, changed := removeIgnoredMatchingContent(prevMeta.Ignored, arg); changed {
		nextMeta.Ignored = updatedIgnored
		if err := writeAgentMemoryMetaAtomic(metaPath, nextMeta); err != nil {
			_ = restoreAgentMemoryFile(path, existing, existed)
			mu.Unlock()
			return model.AgentMemory{}, nil, err
		}
		metaChanged = true
	}
	return buildAgentMemoryView(path, next, nextMeta), func() {
		_ = restoreAgentMemoryFile(path, existing, existed)
		if metaChanged {
			_ = writeAgentMemoryMetaAtomic(metaPath, prevMeta)
		}
		mu.Unlock()
	}, nil
}

func (a *App) unlockAgentMemory(agentID string) {
	a.agentMemoryLock(agentID).Unlock()
}
