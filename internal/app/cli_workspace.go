package app

import (
	"context"
	"net/http"
	"slices"
	"strings"

	"lever/internal/model"
	"lever/internal/store"
)

// CLIIdentity describes the current grant without prompting or exposing its token.
type CLIIdentity struct {
	Role       string `json:"role"`
	AgentID    string `json:"agentId,omitempty"`
	ChatID     string `json:"chatId,omitempty"`
	SessionID  string `json:"sessionId,omitempty"`
	RunID      string `json:"runId,omitempty"`
	Provider   string `json:"provider,omitempty"`
	Permission string `json:"permission,omitempty"`
	Unattended bool   `json:"unattended,omitempty"`
	Writes     string `json:"writes"`
}

func (a *App) CLIIdentity(ctx context.Context, auth string) (CLIIdentity, error) {
	if auth == "" {
		return CLIIdentity{Role: "operator", Writes: "allowed"}, nil
	}
	owner := a.activeExecutionByToken(auth)
	if owner == nil {
		return CLIIdentity{}, &Error{Status: http.StatusUnauthorized, Message: "Expired execution capability"}
	}
	identity, err := a.cliWritePolicy(ctx, owner)
	if identity.Role == "" {
		return identity, err
	}
	return identity, nil
}

// cliWritePolicy returns a populated identity for read-only callers too.
// Authorization uses the error, discovery uses the reported write mode.
func (a *App) cliWritePolicy(ctx context.Context, owner *execution) (CLIIdentity, error) {
	owner.mu.Lock()
	run, prov, session, unattended := owner.run, owner.provider, owner.session, owner.unattended
	changing, accepts := owner.permissionChange != nil, owner.acceptsPermissionChanges()
	owner.mu.Unlock()
	if changing {
		return CLIIdentity{}, conflict("Permissions are changing; retry once the update finishes")
	}
	if run.MemoryReview != "" {
		return CLIIdentity{}, &Error{Status: 403, Message: "Workspace operations are unavailable during memory review"}
	}
	id := CLIIdentity{
		Role: "agent", AgentID: run.AgentID, ChatID: run.ChatID, SessionID: session.ID,
		RunID: run.ID, Provider: run.Selection.Provider, Permission: run.Selection.Permission,
		Unattended: unattended, Writes: "denied",
	}
	switch {
	case a.isReadOnlyRun(ctx, prov, session.Scope, run):
		return id, &Error{Status: 403, Message: "This Lever CLI write operation is disabled in read-only mode"}
	case a.isFullAccessRun(ctx, prov, session.Scope, run):
		id.Writes = "allowed"
	case unattended || !accepts:
		return id, &Error{Status: 403, Message: "This Lever CLI write operation requires full_access permission in unattended runs or interactive user approval"}
	case a.hasCLISessionGrant(session.ID):
		id.Writes = "allowed"
	default:
		id.Writes = "approval"
	}
	return id, nil
}

func (a *App) SetProviderEnabled(ctx context.Context, id string, enabled bool) (model.Provider, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	p, err := store.Get[model.Provider](ctx, a.Store.ReadDB(), "SELECT data FROM providers WHERE id=?", id)
	if err != nil {
		return p, err
	}
	p.Enabled = enabled
	return a.saveProviderLocked(ctx, ProviderInput{Provider: p}, false)
}

func (a *App) SetCLISkill(ctx context.Context, agentID, action, name, path string) (model.Agent, error) {
	agent, err := store.Get[model.Agent](ctx, a.Store.ReadDB(), "SELECT data FROM agents WHERE id=?", agentID)
	if err != nil {
		return agent, err
	}
	switch action {
	case "attach":
		return a.SaveAgentSkillPreferences(ctx, agentID, agent.UpdatedAt, nil, path, "")
	case "detach":
		return a.SaveAgentSkillPreferences(ctx, agentID, agent.UpdatedAt, nil, "", path)
	}
	disabled := slices.DeleteFunc(agent.Profile.DisabledSkills, func(v string) bool { return v == name })
	if action == "disable" {
		disabled = append(disabled, name)
	}
	return a.SaveAgentSkillPreferences(ctx, agentID, agent.UpdatedAt, &disabled, "", "")
}

func (a *App) SearchNotes(ctx context.Context, query string) ([]model.TaskNoteSummary, error) {
	a.notesMu.Lock()
	defer a.notesMu.Unlock()
	catalog, err := a.readNotes(ctx)
	if err != nil {
		return nil, err
	}
	if len(catalog.changedNoteIDs) > 0 || len(catalog.removedNoteIDs) > 0 {
		a.reconcileCatalogNoteIssuesLocked(ctx, catalog)
	}
	if len(catalog.summaries) == 0 && catalog.unavailable != nil {
		return nil, catalog.unavailable
	}
	result := []model.TaskNoteSummary{}
	query = strings.ToLower(query)
	for _, n := range catalog.summaries {
		if strings.Contains(strings.ToLower(n.Title+"\n"+catalog.notes[n.ID].Markdown), query) {
			result = append(result, n)
		}
	}
	return result, nil
}

// ResolveCLIReferences expands shorthand selectors using the same records as the composer.
func (a *App) ResolveCLIReferences(ctx context.Context, refs []model.Reference) error {
	var notes, board []model.Reference
	for i, ref := range refs {
		if ref.ID == "" || ref.Name != ref.ID {
			continue
		}
		var candidates []model.Reference
		var err error
		switch ref.Kind {
		case "session":
			resolved, err := conversationReference(ctx, a.Store.ReadDB(), ref.ID)
			if err != nil {
				return err
			}
			if resolved == nil {
				return invalid("Unknown session reference")
			}
			refs[i] = *resolved
			continue
		case "note", "noteTask":
			if notes == nil {
				notes, err = a.NoteReferences(ctx)
			}
			candidates = notes
		case "issue":
			if board == nil {
				board, err = a.BoardReferences(ctx)
			}
			candidates = board
		default:
			continue
		}
		if err != nil {
			return err
		}
		index := slices.IndexFunc(candidates, func(item model.Reference) bool {
			return item.ID == ref.ID && (ref.Kind == "issue" || item.Kind == ref.Kind)
		})
		if index < 0 {
			return invalid("Unknown reference: " + ref.Kind + ":" + ref.ID)
		}
		refs[i] = candidates[index]
	}
	return nil
}
