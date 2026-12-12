package app

import (
	"context"
	"net/http"
	"strings"

	"lever/internal/model"
	"lever/internal/provider"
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

func (a *App) HasActiveExecution(authHeader string) bool {
	return a.activeExecutionByToken(authHeader) != nil
}

func (a *App) IsFullAccessExecution(ctx context.Context, authHeader string) bool {
	owner := a.activeExecutionByToken(authHeader)
	if owner == nil {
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
// endpoints. Aligned with AuthorizeOperatorCLIRead, any active run outside
// automated memory review may inspect Lever workspace state across targets.
func (a *App) hasOperatorCLICrossTargetAccess(_ context.Context, owner *execution) bool {
	if owner == nil {
		return false
	}
	owner.mu.Lock()
	changing := owner.permissionChange != nil
	memoryReview := owner.run.MemoryReview != ""
	owner.mu.Unlock()
	return !changing && !memoryReview
}

// AuthorizeOperatorCLIRead authorizes read-only operator CLI queries for any
// live execution token (all permission modes may inspect Lever workspace state).
func (a *App) AuthorizeOperatorCLIRead(_ context.Context, authHeader string) error {
	if a.activeExecutionByToken(authHeader) == nil {
		return &Error{Status: http.StatusUnauthorized, Message: "Invalid or expired execution capability"}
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

	owner.mu.Lock()
	changing := owner.permissionChange != nil
	accepts := owner.acceptsPermissionChanges()
	run, prov, scope, sessionID, unattended := owner.run, owner.provider, owner.session.Scope, owner.session.ID, owner.unattended
	owner.mu.Unlock()

	if changing {
		return conflict("Permissions are changing; retry once the update finishes")
	}
	if run.MemoryReview != "" || a.isReadOnlyRun(ctx, prov, scope, run) {
		return &Error{Status: http.StatusForbidden, Message: "This Lever CLI write operation is disabled in read-only mode"}
	}
	if a.isFullAccessRun(ctx, prov, scope, run) {
		return nil
	}
	if unattended || !accepts {
		return &Error{Status: http.StatusForbidden, Message: "This Lever CLI write operation requires full_access permission in unattended runs or interactive user approval"}
	}
	if a.hasCLISessionGrant(sessionID) {
		return nil
	}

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
		RunID:     run.ID,
		ChatID:    run.ChatID,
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
