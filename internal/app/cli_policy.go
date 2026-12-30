package app

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"

	"lever/internal/model"
	larkbot "lever/internal/plugin/builtin/lark-bot"
	"lever/internal/provider"
	"lever/internal/store"
)

const (
	cliApproveOnce    = "allow_once"
	cliApproveSession = "allow_session"
	cliApproveDeny    = "deny"
)

// CLIAccessAction describes an operator-level Lever CLI write requested from an
// active Agent execution for interactive approval cards.
type CLIAccessAction struct {
	Title  string
	Detail string
}

// isFullAccessRun reports whether run has full_access (or normalized equivalent
// such as Antigravity turbo / ACP yolo / bypass_permissions) and is not locked
// down by DisableWriteTools or a memory review run.
func (a *App) isFullAccessRun(ctx context.Context, config model.Provider, scope model.Scope, run model.Run) bool {
	if run.DisableWriteTools || run.MemoryReview != "" {
		return false
	}
	if run.Selection.Permission == "full_access" {
		return true
	}
	var catalog *model.Catalog
	if a != nil && a.Store != nil {
		catalog, _ = cachedCatalogForProvider(ctx, a.Store.ReadDB(), config, scope)
	}
	if mode := provider.DelegationPermissionMode(config, catalog, run.Selection.Permission); mode != "" {
		return mode == "full_access"
	}
	return provider.NormalizedPermissionMode(run.Selection.Permission) == "full_access"
}

func (a *App) hasCLISessionGrant(sessionID string) bool {
	if sessionID == "" {
		return false
	}
	a.cliGrantsMu.Lock()
	defer a.cliGrantsMu.Unlock()
	return a.cliSessionGrants[sessionID]
}

func (a *App) setCLISessionGrant(sessionID string, allowed bool) {
	if sessionID == "" {
		return
	}
	a.cliGrantsMu.Lock()
	defer a.cliGrantsMu.Unlock()
	if !allowed {
		delete(a.cliSessionGrants, sessionID)
		return
	}
	if a.cliSessionGrants == nil {
		a.cliSessionGrants = make(map[string]bool)
	}
	a.cliSessionGrants[sessionID] = true
}

func (a *App) IsTeamSharedChat(ctx context.Context, chatID string) bool {
	return a.isTeamSharedChat(ctx, chatID)
}

func (a *App) isTeamSharedChat(ctx context.Context, chatID string) bool {
	if a == nil || a.Store == nil || chatID == "" {
		return false
	}
	chat, err := store.Get[model.Chat](ctx, a.Store.ReadDB(), "SELECT data FROM chats WHERE id=?", chatID)
	if errors.Is(err, sql.ErrNoRows) {
		return false
	}
	if err != nil {
		return true
	}
	if chat.SharedScope == nil {
		return false
	}
	var spaceKind string
	err = a.Store.ReadDB().QueryRowContext(
		ctx,
		"SELECT COALESCE(json_extract(credential,'$.spaceKind'),'') FROM remote_memberships WHERE hub=? AND space=?",
		chat.SharedScope.HubID, chat.SharedScope.SpaceID,
	).Scan(&spaceKind)
	return err != nil || spaceKind != "personal"
}

func (a *App) findFeishuBotForPolicy(ctx context.Context, botID string, muHeld bool) *feishuBotConfig {
	if botID == "" {
		return nil
	}
	if muHeld {
		if _, cfg := a.findFeishuBotLocked(botID); cfg != nil {
			copied := *cfg
			return &copied
		}
	} else {
		a.mu.Lock()
		_, cfg := a.findFeishuBotLocked(botID)
		var copied *feishuBotConfig
		if cfg != nil {
			c := *cfg
			copied = &c
		}
		a.mu.Unlock()
		if copied != nil {
			return copied
		}
	}
	if a.Store == nil {
		return nil
	}
	stored, err := store.Get[feishuStoreConfig](ctx, a.Store.ReadDB(), "SELECT data FROM channel_connections WHERE kind=?", larkbot.ChannelID)
	if err != nil {
		return nil
	}
	for i := range stored.Bots {
		if stored.Bots[i].ID == botID {
			c := stored.Bots[i].feishuBotConfig
			return &c
		}
	}
	return nil
}

// isRunOperatorIsolated reports whether a run originated from a third-party or
// cross-tenant boundary (non-admin messaging bot sender, remote delegation, or
// team shared space) and must not access host-wide operator CLI endpoints.
// Owner-triggered channels (personal Larkx /cmd, bot admin turns) and personal
// spaces stay unrestricted.
func (a *App) isRunOperatorIsolated(ctx context.Context, run model.Run, session model.Session, muHeld bool) bool {
	if session.DelegatedFrom != nil {
		return true
	}
	if a == nil || a.Store == nil {
		return false
	}
	if a.isTeamSharedChat(ctx, session.ChatID) {
		return true
	}
	if run.ID == "" {
		return false
	}
	if meta, err := store.Get[feishuDeliveryMeta](ctx, a.Store.ReadDB(), "SELECT data FROM feishu_delivery_meta WHERE run_id=?", run.ID); err == nil {
		cfg := a.findFeishuBotForPolicy(ctx, meta.BotID, muHeld)
		return cfg == nil || meta.RemoteUserID == "" || !isFeishuAdmin(*cfg, cfg.Settings, meta.RemoteUserID)
	} else if !errors.Is(err, sql.ErrNoRows) {
		return true
	}
	if meta, err := store.Get[botDeliveryMeta](ctx, a.Store.ReadDB(), "SELECT data FROM bot_channel_delivery_meta WHERE run_id=?", run.ID); err == nil {
		bots, bErr := a.loadBotChannelBots(ctx, a.Store.ReadDB(), meta.PluginID)
		if bErr != nil {
			return true
		}
		for _, cfg := range bots {
			if cfg.ID == meta.BotID {
				return meta.RemoteUserID == "" || !isBotAdmin(cfg, cfg.Settings, meta.RemoteUserID)
			}
		}
		return true
	} else if !errors.Is(err, sql.ErrNoRows) {
		return true
	}
	return false
}

func (a *App) isRunOperatorIsolatedLocked(ctx context.Context, run model.Run, session model.Session) bool {
	return a.isRunOperatorIsolated(ctx, run, session, true)
}

func (a *App) isOperatorIsolatedExecution(ctx context.Context, owner *execution) bool {
	if owner == nil {
		return true
	}
	owner.mu.Lock()
	run, session, inherited := owner.run, owner.session, owner.inheritedIsolated
	owner.mu.Unlock()
	if inherited {
		return true
	}
	return a.isRunOperatorIsolated(ctx, run, session, false)
}

func (a *App) HasActiveExecution(authHeader string) bool {
	return a.activeExecutionByToken(authHeader) != nil
}

func (a *App) IsFullAccessExecution(ctx context.Context, authHeader string) bool {
	owner := a.activeExecutionByToken(authHeader)
	if owner == nil || a.isOperatorIsolatedExecution(ctx, owner) {
		return false
	}
	owner.mu.Lock()
	changing := owner.permissionChange != nil
	run, prov, scope := owner.run, owner.provider, owner.session.Scope
	owner.mu.Unlock()
	if changing {
		return false
	}
	return a.isFullAccessRun(ctx, prov, scope, run)
}

// hasOperatorCLICrossTargetAccess reports whether an active execution can pass
// explicit cross-target selectors (--chat, --agent, --session) on read-only CLI
// endpoints. Isolated third-party/cross-tenant sessions and memory review runs
// remain strictly scoped to their own session.
func (a *App) hasOperatorCLICrossTargetAccess(ctx context.Context, owner *execution) bool {
	if owner == nil || a.isOperatorIsolatedExecution(ctx, owner) {
		return false
	}
	owner.mu.Lock()
	changing := owner.permissionChange != nil
	memoryReview := owner.run.MemoryReview != ""
	owner.mu.Unlock()
	return !changing && !memoryReview
}

// AuthorizeOperatorCLIRead authorizes read-only operator CLI queries for active
// non-isolated execution tokens.
func (a *App) AuthorizeOperatorCLIRead(ctx context.Context, authHeader string) error {
	owner := a.activeExecutionByToken(authHeader)
	if owner == nil {
		return &Error{Status: http.StatusUnauthorized, Message: "Invalid or expired execution capability"}
	}
	if a.isOperatorIsolatedExecution(ctx, owner) {
		return &Error{Status: http.StatusForbidden, Message: "This Lever CLI operation is unavailable in external or shared sessions"}
	}
	return nil
}

// AuthorizeOperatorCLIWrite enforces the unified allow / ask / deny policy for
// operator-level Lever CLI writes initiated from an active execution:
//   - read_only / DisableWriteTools / MemoryReview: deny (403)
//   - full_access (normalized across providers): allow immediately
//   - unattended non-full_access runs (automation / channel / delegation): deny (403)
//   - interactive ask / accept_edits / auto: prompt once via owner.Ask with
//     "Allow once", "Allow this session", and "Deny"
func (a *App) AuthorizeOperatorCLIWrite(ctx context.Context, authHeader string, action CLIAccessAction) error {
	owner := a.activeExecutionByToken(authHeader)
	if owner == nil {
		return &Error{Status: http.StatusUnauthorized, Message: "Invalid or expired execution capability"}
	}
	owner.cliApprovalMu.Lock()
	defer owner.cliApprovalMu.Unlock()

	identity, err := a.cliWritePolicy(ctx, owner)
	if err != nil {
		return err
	}
	if identity.Writes == "allowed" {
		return nil
	}
	sessionID := identity.SessionID

	title := strings.TrimSpace(action.Title)
	if title == "" {
		title = "Allow Lever CLI action"
	}
	detail := strings.TrimSpace(action.Detail)
	if detail == "" {
		detail = "Allow this Agent to modify Lever workspace state via the Lever CLI?"
	}
	ans, err := owner.Ask(ctx, model.Request{
		ID:        ID(),
		RunID:     identity.RunID,
		ChatID:    identity.ChatID,
		SessionID: sessionID,
		Kind:      "approval",
		Title:     title,
		Detail:    detail,
		Options: []model.RequestOption{
			{ID: cliApproveOnce, Name: "Allow once", Allow: true},
			{ID: cliApproveSession, Name: "Allow this session", Allow: true},
			{ID: cliApproveDeny, Name: "Deny", Allow: false},
		},
		AllowOnce: &model.Answer{Allow: true, OptionID: cliApproveOnce, Answers: map[string][]string{}},
		NoTimeout: true,
		Status:    "pending",
	})
	if err != nil {
		if ctx.Err() != nil {
			return &Error{Status: http.StatusRequestTimeout, Message: "Lever CLI approval request was cancelled"}
		}
		return err
	}
	if !ans.Allow {
		return &Error{Status: http.StatusForbidden, Message: "User declined the Lever CLI action"}
	}
	if ans.OptionID == cliApproveSession {
		a.setCLISessionGrant(sessionID, true)
	}
	return nil
}
