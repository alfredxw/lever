package app

import (
	"context"
	"database/sql"
	"net/http"
	"strings"
	"time"

	"lever/internal/model"
)

type AgentCreateInput struct {
	Name         string `json:"name"`
	Instructions string `json:"instructions,omitempty"`
	RequestKey   string `json:"requestKey"`
}

type AgentCreateResult struct {
	AgentID string `json:"agentId"`
	Name    string `json:"name"`
}

func (e *execution) canCreateAgentLocked(ctx context.Context) bool {
	return e.acceptsPermissionChanges() && e.permissionChange == nil && !e.app.isReadOnlyExecutionLocked(ctx, e)
}

func (a *App) CreateAgentCLI(ctx context.Context, authHeader string, input AgentCreateInput) (AgentCreateResult, error) {
	owner := a.activeExecutionByToken(authHeader)
	if owner == nil {
		return AgentCreateResult{}, &Error{Status: http.StatusUnauthorized, Message: "Invalid or expired execution capability"}
	}
	created, err := a.createAgentFromRun(ctx, owner, input)
	if err != nil {
		return AgentCreateResult{}, err
	}
	return AgentCreateResult{AgentID: created.AgentID, Name: created.Name}, nil
}

func (a *App) createAgentFromRun(ctx context.Context, owner *execution, input AgentCreateInput) (model.CreatedAgent, error) {
	input.Name = strings.TrimSpace(input.Name)
	input.Instructions = strings.TrimSpace(input.Instructions)
	input.RequestKey = strings.TrimSpace(input.RequestKey)
	var created model.CreatedAgent
	if input.RequestKey == "" || len(input.RequestKey) > 100 || strings.ContainsAny(input.RequestKey, "\r\n\x00") {
		return created, invalid("A request key of up to 100 bytes is required")
	}
	digest := hash(input)

	// Stop and permission changes must not race the creation transaction.
	a.mu.Lock()
	defer a.mu.Unlock()
	owner.mu.Lock()
	defer owner.mu.Unlock()
	if a.closed || a.active[owner.run.ID] != owner || !owner.canCreateAgentLocked(ctx) {
		return created, conflict("Agent creation requires an active run with write permissions")
	}
	for _, previous := range owner.run.CreatedAgents {
		if previous.RequestKey == input.RequestKey {
			if previous.InputHash != digest {
				return created, conflict("This request key already belongs to a different Agent creation")
			}
			return previous, nil
		}
	}

	scope := model.Scope{Roots: make([]model.Root, 0, len(owner.session.Roots))}
	for _, root := range owner.session.Roots {
		id := ID()
		scope.Roots = append(scope.Roots, model.Root{ID: id, Path: root.Path})
		if root.ID == owner.session.PrimaryRootID {
			scope.PrimaryRootID = id
		}
	}
	ownerSpeed := owner.run.Selection.EffectiveSpeed()
	agent := model.Agent{Name: input.Name, Profile: model.Profile{
		Scope:        scope,
		Provider:     owner.run.Selection.Provider,
		Model:        owner.run.Selection.Model,
		Effort:       owner.run.Selection.Effort,
		Fast:         ownerSpeed == model.SpeedFast,
		Speed:        ownerSpeed,
		Instructions: input.Instructions,
		Skills:       []string{},
		Delegations:  []model.DelegationRule{},
	}}
	next := owner.run
	_, err := a.saveAgentLocked(ctx, agent, func(tx *sql.Tx, saved model.Agent) error {
		// Canonicalization must still resolve to the directories this Run owns.
		for i, root := range saved.Profile.Roots {
			if root.Path != owner.session.Roots[i].Path {
				return conflict("A working directory has changed: " + owner.session.Roots[i].Path)
			}
		}
		created = model.CreatedAgent{AgentID: saved.ID, Name: saved.Name, RequestKey: input.RequestKey, InputHash: digest}
		next.CreatedAgents = append(next.CreatedAgents, created)
		return owner.saveRunSnapshotTx(tx, &next)
	})
	if err != nil {
		owner.dirty = true
		return model.CreatedAgent{}, err
	}
	owner.run.CreatedAgents, owner.run.Items = next.CreatedAgents, next.Items
	owner.syncCheckpointsLocked(time.Now())
	return created, nil
}
