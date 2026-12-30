package remote

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"

	"lever/internal/app"
	"lever/internal/model"
	p "lever/internal/remoteproto"
	"lever/internal/workspace"
)

func matchSingleSegment(path, prefix string) (string, bool) {
	rest, ok := strings.CutPrefix(path, prefix)
	if !ok || rest == "" || strings.Contains(rest, "/") {
		return "", false
	}
	return rest, true
}

func matchSegmentSuffix(path, prefix, suffix string) (string, bool) {
	rest, ok := strings.CutPrefix(path, prefix)
	if !ok {
		return "", false
	}
	id, ok := strings.CutSuffix(rest, suffix)
	if !ok || id == "" || strings.Contains(id, "/") {
		return "", false
	}
	return id, true
}

func matchTwoSegments(path, prefix, mid string) (string, string, bool) {
	rest, ok := strings.CutPrefix(path, prefix)
	if !ok {
		return "", "", false
	}
	first, second, ok := strings.Cut(rest, mid)
	if !ok || first == "" || second == "" || strings.Contains(first, "/") || strings.Contains(second, "/") {
		return "", "", false
	}
	return first, second, true
}

// worksAccess is the explicit default-deny allowlist for paired-device Works
// and Automations routes. Unknown routes are denied fail-closed.
//
// Notes, host-mutating admin settings, external sources, and automation
// mutations require a writable grant (writesFiles=true). Issue mutations that
// write host Note Markdown files, mutate automation_runs, or create Git
// worktrees / run worktreeSetup hooks are additionally guarded in works().
func worksAccess(method, path string) (level p.AccessLevel, writesFiles, allowed bool) {
	switch {
	// Snapshot, board issues, views, organization, references, locate.
	case path == "/tasks/snapshot" && method == http.MethodGet:
		return p.AccessWorkspace, false, true
	case path == "/tasks/issues" && (method == http.MethodGet || method == http.MethodPost):
		return p.AccessWorkspace, false, true
	case path == "/tasks/issues/batch" && method == http.MethodPost:
		return p.AccessWorkspace, false, true
	case path == "/tasks/issues/batch-dispatch" && method == http.MethodPost:
		return p.AccessWorkspace, false, true
	case path == "/tasks/board/references" && method == http.MethodGet:
		return p.AccessWorkspace, false, true
	case path == "/tasks/views" && method == http.MethodGet:
		return p.AccessWorkspace, false, true
	case path == "/tasks/organization" && (method == http.MethodGet || method == http.MethodPut):
		return p.AccessWorkspace, false, true
	case matchSingleSegmentOK(path, "/tasks/views/") && (method == http.MethodPut || method == http.MethodDelete):
		return p.AccessWorkspace, false, true
	case matchSingleSegmentOK(path, "/tasks/locate/") && method == http.MethodGet:
		return p.AccessWorkspace, false, true
	case matchSegmentSuffixOK(path, "/tasks/issues/", "/dispatch") && method == http.MethodPost:
		return p.AccessWorkspace, false, true
	case matchSegmentSuffixOK(path, "/tasks/issues/", "/remind-snooze") && method == http.MethodPost:
		return p.AccessWorkspace, false, true
	case matchSingleSegmentOK(path, "/tasks/issues/") &&
		(method == http.MethodGet || method == http.MethodPatch || method == http.MethodDelete):
		return p.AccessWorkspace, false, true

	// Notes & note assets.
	case path == "/tasks/notes-directory" && method == http.MethodGet:
		return p.AccessWorkspace, false, true
	case path == "/tasks/notes" && method == http.MethodGet:
		return p.AccessWorkspace, false, true
	case path == "/tasks/notes" && method == http.MethodPost:
		return p.AccessWorkspace, true, true
	case path == "/tasks/notes/references" && method == http.MethodGet:
		return p.AccessWorkspace, false, true
	case (path == "/tasks/notes/bookmark" || path == "/tasks/notes/draft") && method == http.MethodGet:
		return p.AccessWorkspace, false, true
	case (path == "/tasks/notes/bookmark" || path == "/tasks/notes/draft") && method == http.MethodPut:
		return p.AccessWorkspace, true, true
	case matchSegmentSuffixOK(path, "/tasks/notes/", "/handover") && method == http.MethodGet:
		return p.AccessWorkspace, false, true
	case matchSegmentSuffixOK(path, "/tasks/notes/", "/handover") && method == http.MethodPut:
		return p.AccessWorkspace, true, true
	case matchSegmentSuffixOK(path, "/tasks/notes/", "/assets") && method == http.MethodPost:
		return p.AccessWorkspace, true, true
	case matchTwoSegmentsOK(path, "/tasks/notes/", "/tasks/") && method == http.MethodPatch:
		return p.AccessWorkspace, true, true
	case matchSingleSegmentOK(path, "/tasks/notes/") && method == http.MethodGet:
		return p.AccessWorkspace, false, true
	case matchSingleSegmentOK(path, "/tasks/notes/") && (method == http.MethodPut || method == http.MethodPatch):
		return p.AccessWorkspace, true, true
	case path == "/tasks/note-assets" && method == http.MethodPost:
		return p.AccessWorkspace, true, true
	case matchSingleSegmentOK(path, "/tasks/note-assets/") && method == http.MethodGet:
		return p.AccessWorkspace, false, true

	// AI Triage.
	case (path == "/tasks/triage/capabilities" || path == "/tasks/triage/latest") && method == http.MethodGet:
		return p.AccessWorkspace, false, true
	case path == "/tasks/triage" && method == http.MethodPost:
		return p.AccessWorkspace, false, true
	case path == "/tasks/triage/latest" && method == http.MethodDelete:
		return p.AccessWorkspace, false, true

	// External Task Sources.
	case path == "/tasks/sources" && method == http.MethodGet:
		return p.AccessWorkspace, false, true
	case path == "/tasks/sources/lark-preview" && method == http.MethodGet:
		return p.AccessAdmin, false, true
	case (path == "/tasks/sources" || path == "/tasks/sources/inspect" || path == "/tasks/sources/preview") && method == http.MethodPost:
		return p.AccessAdmin, true, true
	case matchSegmentSuffixOK(path, "/tasks/sources/", "/sync") && method == http.MethodPost:
		return p.AccessAdmin, true, true
	case matchSingleSegmentOK(path, "/tasks/sources/") && (method == http.MethodPut || method == http.MethodDelete):
		return p.AccessAdmin, true, true

	// Automations & Automation Runs.
	case (path == "/tasks/automations" || path == "/tasks/automation-snapshot" || path == "/tasks/automation-runs") && method == http.MethodGet:
		return p.AccessWorkspace, false, true
	case path == "/tasks/automations" && method == http.MethodPost:
		return p.AccessAdmin, true, true
	case (matchSegmentSuffixOK(path, "/tasks/automations/", "/memory") || matchSegmentSuffixOK(path, "/tasks/automations/", "/history")) && method == http.MethodGet:
		return p.AccessWorkspace, false, true
	case matchSegmentSuffixOK(path, "/tasks/automations/", "/memory") && method == http.MethodPut:
		return p.AccessAdmin, true, true
	case matchSegmentSuffixOK(path, "/tasks/automations/", "/run") && method == http.MethodPost:
		return p.AccessAdmin, true, true
	case matchSingleSegmentOK(path, "/tasks/automations/") &&
		(method == http.MethodPut || method == http.MethodPatch || method == http.MethodDelete):
		return p.AccessAdmin, true, true
	case matchSegmentSuffixOK(path, "/tasks/automation-runs/", "/read") && method == http.MethodPost:
		return p.AccessWorkspace, false, true
	case path == "/tasks/automation-runs/batch" && method == http.MethodPost:
		return p.AccessWorkspace, true, true
	case matchSingleSegmentOK(path, "/tasks/automation-runs/") && method == http.MethodPatch:
		return p.AccessWorkspace, true, true

	// Task settings.
	case path == "/settings/task-reminders" && (method == http.MethodGet || method == http.MethodPut):
		return p.AccessWorkspace, false, true
	case path == "/settings/task-dispatch" && method == http.MethodGet:
		return p.AccessWorkspace, false, true
	case path == "/settings/task-dispatch" && method == http.MethodPut:
		return p.AccessAdmin, true, true
	}
	return p.AccessNone, false, false
}

func matchSingleSegmentOK(path, prefix string) bool {
	_, ok := matchSingleSegment(path, prefix)
	return ok
}

func matchSegmentSuffixOK(path, prefix, suffix string) bool {
	_, ok := matchSegmentSuffix(path, prefix, suffix)
	return ok
}

func matchTwoSegmentsOK(path, prefix, mid string) bool {
	_, _, ok := matchTwoSegments(path, prefix, mid)
	return ok
}

// startsWork reports routes that start Agent turns.
func startsWork(method, path string) bool {
	return method == http.MethodPost && (path == "/tasks/issues/batch-dispatch" ||
		path == "/tasks/triage" ||
		strings.HasSuffix(path, "/dispatch") || strings.HasSuffix(path, "/run"))
}

func automationInputTargetAgentIDs(input model.AutomationInput) []string {
	seen := make(map[string]bool, len(input.Targets)+1)
	var ids []string
	add := func(id string) {
		id = strings.TrimSpace(id)
		if id != "" && !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	for _, target := range input.Targets {
		add(target.AgentID)
	}
	add(input.Destination.AgentID)
	return ids
}

func (q *peerRequest) allowedAgentSet(ctx context.Context) (map[string]bool, error) {
	rows, err := q.host.App.Store.ReadDB().QueryContext(ctx,
		"SELECT agent_id FROM peer_agents WHERE hub=? AND space=?",
		q.actor.scope.HubID, q.actor.scope.SpaceID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}

func (q *peerRequest) allowedChatSet(ctx context.Context) (map[string]bool, error) {
	rows, err := q.host.App.Store.ReadDB().QueryContext(ctx,
		"SELECT chat_id FROM peer_chats WHERE hub=? AND space=?",
		q.actor.scope.HubID, q.actor.scope.SpaceID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}

type peerWorksScope struct {
	agents      map[string]bool
	chats       map[string]bool
	automations map[string]bool
}

func (q *peerRequest) loadWorksScope(ctx context.Context, withAutomations bool) (peerWorksScope, error) {
	agents, err := q.allowedAgentSet(ctx)
	if err != nil {
		return peerWorksScope{}, err
	}
	chats, err := q.allowedChatSet(ctx)
	if err != nil {
		return peerWorksScope{}, err
	}
	var automations map[string]bool
	if withAutomations {
		plans, err := q.host.App.Automations(ctx)
		if err != nil {
			return peerWorksScope{}, err
		}
		_, automations = q.filterAutomations(ctx, plans, false)
	}
	return peerWorksScope{agents: agents, chats: chats, automations: automations}, nil
}

func (q *peerRequest) projectIssue(ctx context.Context, iss model.Issue, sc peerWorksScope) (model.Issue, bool) {
	if iss.SourceKind == model.IssueSourceAutomation || iss.AutomationID != "" {
		if sc.automations != nil && iss.AutomationID != "" {
			if !sc.automations[iss.AutomationID] {
				return model.Issue{}, false
			}
		} else if err := q.checkAutomationRunAccess(ctx, iss.ID); err != nil {
			return model.Issue{}, false
		}
	}
	if iss.AssigneeAgentID != "" && !sc.agents[iss.AssigneeAgentID] {
		return model.Issue{}, false
	}
	if iss.CreatedByAgentID != "" && !sc.agents[iss.CreatedByAgentID] {
		return model.Issue{}, false
	}
	if iss.Origin != nil && iss.Origin.ChatID != "" && !sc.chats[iss.Origin.ChatID] {
		return model.Issue{}, false
	}
	if iss.Execution != nil {
		if iss.Execution.AgentID != "" && !sc.agents[iss.Execution.AgentID] {
			return model.Issue{}, false
		}
		if iss.Execution.ChatID != "" && !sc.chats[iss.Execution.ChatID] {
			return model.Issue{}, false
		}
	}
	if iss.DefaultAgentID != "" && !sc.agents[iss.DefaultAgentID] {
		iss.DefaultAgentID = ""
	}
	return iss, true
}

func (q *peerRequest) filterIssues(ctx context.Context, issues []model.Issue, sc peerWorksScope) ([]model.Issue, map[string]bool, map[string]bool) {
	filtered := make([]model.Issue, 0, len(issues))
	visibleIDs := make(map[string]bool, len(issues))
	hiddenIDs := map[string]bool{}
	for _, iss := range issues {
		if projected, ok := q.projectIssue(ctx, iss, sc); ok {
			filtered = append(filtered, projected)
			visibleIDs[projected.ID] = true
		} else {
			hiddenIDs[iss.ID] = true
		}
	}
	return filtered, visibleIDs, hiddenIDs
}

func filterSourcesForScope(sources []model.TaskSource, agents map[string]bool) []model.TaskSource {
	if len(sources) == 0 {
		return sources
	}
	out := make([]model.TaskSource, len(sources))
	copy(out, sources)
	for i := range out {
		if out[i].DefaultAgentID != "" && !agents[out[i].DefaultAgentID] {
			out[i].DefaultAgentID = ""
		}
	}
	return out
}

func (q *peerRequest) filterTriageSnapshot(ctx context.Context, snap *model.TaskTriageSnapshot, sc peerWorksScope, hiddenIssueIDs map[string]bool) *model.TaskTriageSnapshot {
	if snap == nil {
		return nil
	}
	if snap.AgentID == "" || !sc.agents[snap.AgentID] {
		return nil
	}
	if snap.ChatID != "" && !sc.chats[snap.ChatID] {
		return nil
	}
	cp := *snap
	if len(cp.TaskIDs) > 0 {
		taskIDs := make([]string, 0, len(cp.TaskIDs))
		for _, id := range cp.TaskIDs {
			if hiddenIssueIDs[id] {
				continue
			}
			taskIDs = append(taskIDs, id)
		}
		cp.TaskIDs = taskIDs
	}
	if len(cp.UnclassifiedIDs) > 0 {
		unclassified := make([]string, 0, len(cp.UnclassifiedIDs))
		for _, id := range cp.UnclassifiedIDs {
			if hiddenIssueIDs[id] {
				continue
			}
			unclassified = append(unclassified, id)
		}
		cp.UnclassifiedIDs = unclassified
	}
	if len(cp.Items) > 0 {
		items := make([]model.TaskTriageItem, 0, len(cp.Items))
		for _, item := range cp.Items {
			if hiddenIssueIDs[item.TaskID] {
				continue
			}
			if item.RecommendedAgentID != "" && !sc.agents[item.RecommendedAgentID] {
				item.RecommendedAgentID = ""
			}
			if item.DuplicateOf != "" && hiddenIssueIDs[item.DuplicateOf] {
				item.DuplicateOf = ""
			}
			items = append(items, item)
		}
		cp.Items = items
	}
	return &cp
}

func (q *peerRequest) checkIssueAllowed(ctx context.Context, iss model.Issue, sc *peerWorksScope) error {
	if iss.SourceKind == model.IssueSourceAutomation || iss.AutomationID != "" {
		if sc != nil && sc.automations != nil && iss.AutomationID != "" {
			if !sc.automations[iss.AutomationID] {
				return sql.ErrNoRows
			}
		} else if err := q.checkAutomationRunAccess(ctx, iss.ID); err != nil {
			return sql.ErrNoRows
		}
	}
	checkAgent := func(id string) error {
		if id == "" {
			return nil
		}
		if sc != nil {
			if !sc.agents[id] {
				return sql.ErrNoRows
			}
			return nil
		}
		_, err := q.target(ctx, "agent", id)
		return err
	}
	checkChat := func(id string) error {
		if id == "" {
			return nil
		}
		if sc != nil {
			if !sc.chats[id] {
				return sql.ErrNoRows
			}
			return nil
		}
		_, err := q.target(ctx, "chat", id)
		return err
	}
	if err := checkAgent(iss.AssigneeAgentID); err != nil {
		return err
	}
	if err := checkAgent(iss.CreatedByAgentID); err != nil {
		return err
	}
	if iss.Origin != nil {
		if err := checkChat(iss.Origin.ChatID); err != nil {
			return err
		}
	}
	if iss.Execution != nil {
		if err := checkAgent(iss.Execution.AgentID); err != nil {
			return err
		}
		if err := checkChat(iss.Execution.ChatID); err != nil {
			return err
		}
	}
	return nil
}

func (q *peerRequest) checkIssueAccess(ctx context.Context, id string, sc *peerWorksScope) (model.Issue, error) {
	iss, err := q.host.App.Issue(ctx, id)
	if err != nil {
		return model.Issue{}, err
	}
	if err := q.checkIssueAllowed(ctx, iss, sc); err != nil {
		return model.Issue{}, sql.ErrNoRows
	}
	return iss, nil
}

func issueUpdateResultStatus(current model.Issue, patch model.IssueUpdate) model.IssueStatus {
	status := current.Status
	switch patch.Action {
	case "accept":
		if status == model.IssueStatusTriage {
			status = model.IssueStatusTodo
		}
	case "unaccept":
		status = model.IssueStatusTodo
	case "return_to_todo", "reopen":
		status = model.IssueStatusTodo
	case "cancel", "duplicate":
		status = model.IssueStatusCancelled
	}
	if patch.Status != nil {
		status = *patch.Status
	}
	if patch.Done != nil {
		if *patch.Done && status != model.IssueStatusDone {
			status = model.IssueStatusDone
		} else if !*patch.Done && status == model.IssueStatusDone {
			status = model.IssueStatusTodo
		}
	}
	return status
}

func issueUpdateMutatesCompletion(current model.Issue, patch model.IssueUpdate) bool {
	if patch.Action == "return_to_todo" {
		return true
	}
	next := issueUpdateResultStatus(current, patch)
	return (next == model.IssueStatusDone) != current.Done
}

func issueUpdateMutatesAutomationState(current model.Issue, patch model.IssueUpdate) bool {
	return issueUpdateMutatesCompletion(current, patch) ||
		patch.Status != nil ||
		patch.Done != nil ||
		patch.Archived != nil ||
		patch.Action != ""
}

func batchActionToIssuePatch(action string) (patch model.IssueUpdate, isDelete bool) {
	switch action {
	case "accept", "unaccept", "return_to_todo", "cancel", "reopen":
		return model.IssueUpdate{Action: action}, false
	case "todo":
		st := model.IssueStatusTodo
		ar := false
		return model.IssueUpdate{Status: &st, Archived: &ar}, false
	case "done":
		d := true
		return model.IssueUpdate{Done: &d}, false
	case "archive":
		ar := true
		return model.IssueUpdate{Archived: &ar}, false
	case "unarchive":
		ar := false
		return model.IssueUpdate{Archived: &ar}, false
	case "delete":
		return model.IssueUpdate{}, true
	default:
		return model.IssueUpdate{}, false
	}
}

func (q *peerRequest) checkIssuePatchSideEffects(current model.Issue, patch model.IssueUpdate) error {
	if current.SourceKind == model.IssueSourceNote && q.policy.readOnly && issueUpdateMutatesCompletion(current, patch) {
		return os.ErrPermission
	}
	if current.SourceKind == model.IssueSourceAutomation && (q.policy.readOnly || q.actor.draining) && issueUpdateMutatesAutomationState(current, patch) {
		return os.ErrPermission
	}
	return nil
}

func patchJSONFields(body []byte, overrides map[string]any) ([]byte, error) {
	var raw map[string]any
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, err
	}
	if raw == nil {
		raw = map[string]any{}
	}
	for k, v := range overrides {
		raw[k] = v
	}
	return json.Marshal(raw)
}

func (q *peerRequest) automationAllowed(ctx context.Context, plan model.Automation) bool {
	checkedAny := false
	for _, agentID := range automationInputTargetAgentIDs(plan.AutomationInput) {
		checkedAny = true
		if _, err := q.target(ctx, "agent", agentID); err != nil {
			return false
		}
	}
	for _, target := range plan.Targets {
		if chatID := strings.TrimSpace(target.ChatID); chatID != "" {
			checkedAny = true
			if _, err := q.target(ctx, "chat", chatID); err != nil {
				return false
			}
		}
	}
	if chatID := strings.TrimSpace(plan.Destination.ChatID); chatID != "" {
		checkedAny = true
		if _, err := q.target(ctx, "chat", chatID); err != nil {
			return false
		}
	}
	if sessionID := strings.TrimSpace(plan.Destination.SessionID); sessionID != "" {
		checkedAny = true
		if _, err := q.target(ctx, "session", sessionID); err != nil {
			return false
		}
	}
	if chatID := strings.TrimSpace(plan.BoundChatID); chatID != "" {
		checkedAny = true
		if _, err := q.target(ctx, "chat", chatID); err != nil {
			return false
		}
	}
	for _, chatID := range plan.BoundChats {
		if chatID = strings.TrimSpace(chatID); chatID != "" {
			checkedAny = true
			if _, err := q.target(ctx, "chat", chatID); err != nil {
				return false
			}
		}
	}
	return checkedAny
}

func (q *peerRequest) checkAutomationRunAccess(ctx context.Context, runID string) error {
	runID = strings.TrimSpace(runID)
	if runID == "" || strings.Contains(runID, "/") {
		return os.ErrNotExist
	}
	var automationID, agentID string
	err := q.host.App.Store.ReadDB().QueryRowContext(ctx,
		"SELECT COALESCE(automation_id,''), COALESCE(agent_id,'') FROM automation_runs WHERE id=?",
		runID,
	).Scan(&automationID, &agentID)
	if err != nil {
		return err
	}
	if automationID == "" {
		return sql.ErrNoRows
	}
	if err := q.checkAutomationAccess(ctx, automationID); err != nil {
		return err
	}
	if agentID != "" {
		if _, err := q.target(ctx, "agent", agentID); err != nil {
			return sql.ErrNoRows
		}
	}
	return nil
}

func automationRunPathID(path string) (id string, suffix string, ok bool) {
	rest, found := strings.CutPrefix(path, "/tasks/automation-runs/")
	if !found || rest == "" {
		return "", "", false
	}
	id, suffix, hasSlash := strings.Cut(rest, "/")
	if id == "" || (hasSlash && strings.Contains(suffix, "/")) {
		return "", "", false
	}
	return id, suffix, true
}

func (q *peerRequest) checkAutomationAccess(ctx context.Context, id string) error {
	if id == "" || strings.Contains(id, "/") {
		return os.ErrNotExist
	}
	plan, err := q.host.App.Automation(ctx, id)
	if err != nil {
		return err
	}
	if !q.automationAllowed(ctx, plan) {
		return sql.ErrNoRows
	}
	return nil
}

func (q *peerRequest) filterAutomations(ctx context.Context, plans []model.Automation, redactSecrets bool) ([]model.Automation, map[string]bool) {
	allowedIDs := make(map[string]bool, len(plans))
	filtered := make([]model.Automation, 0, len(plans))
	for _, plan := range plans {
		if !q.automationAllowed(ctx, plan) {
			continue
		}
		if redactSecrets {
			plan.EventToken, plan.EventURL = "", ""
		}
		allowedIDs[plan.ID] = true
		filtered = append(filtered, plan)
	}
	return filtered, allowedIDs
}

func (q *peerRequest) filterAutomationRuns(ctx context.Context, runs []model.AutomationRun, allowedIDs map[string]bool) []model.AutomationRun {
	filtered := make([]model.AutomationRun, 0, len(runs))
	for _, run := range runs {
		if !allowedIDs[run.AutomationID] {
			continue
		}
		if run.AgentID != "" {
			if _, err := q.target(ctx, "agent", run.AgentID); err != nil {
				continue
			}
		}
		filtered = append(filtered, run)
	}
	return filtered
}

func automationPathID(path string) (id string, suffix string, ok bool) {
	rest, found := strings.CutPrefix(path, "/tasks/automations/")
	if !found || rest == "" {
		return "", "", false
	}
	id, suffix, hasSlash := strings.Cut(rest, "/")
	if id == "" || (hasSlash && strings.Contains(suffix, "/")) {
		return "", "", false
	}
	return id, suffix, true
}

func (q *peerRequest) recordLocalWorksGET(r *http.Request, path string) *httptest.ResponseRecorder {
	local := r.Clone(r.Context())
	local.URL.Path = "/api" + path
	local.URL.RawPath = ""
	rec := httptest.NewRecorder()
	q.host.works.ServeHTTP(rec, local)
	return rec
}

func (q *peerRequest) checkTaskSourceOwnerAccess(ctx context.Context, sourceID string) error {
	var defaultAgentID string
	err := q.host.App.Store.ReadDB().QueryRowContext(ctx,
		"SELECT COALESCE(default_agent_id,'') FROM task_sources WHERE id=?",
		sourceID,
	).Scan(&defaultAgentID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return err
	}
	if defaultAgentID != "" {
		if _, err := q.target(ctx, "agent", defaultAgentID); err != nil {
			return sql.ErrNoRows
		}
	}
	return nil
}

// works forwards a paired device's request to the local Works API after
// applying its access level, read-only guards, and exposed-agent visibility.
func (q *peerRequest) works(w http.ResponseWriter, r *http.Request) (any, error) {
	if q.host.works == nil {
		return nil, os.ErrNotExist
	}
	ctx := r.Context()
	path := strings.TrimPrefix(r.URL.Path, "/peer/v1")
	level, writesFiles, allowed := worksAccess(r.Method, path)
	if !allowed || !q.policy.level.Allows(level) || writesFiles && q.policy.readOnly {
		return nil, os.ErrPermission
	}
	if startsWork(r.Method, path) && q.actor.draining {
		return nil, &app.Error{Status: 409, Message: "device is draining"}
	}
	if q.actor.draining && ((r.Method == http.MethodPatch && strings.HasPrefix(path, "/tasks/automation-runs/")) ||
		(r.Method == http.MethodPost && path == "/tasks/automation-runs/batch")) {
		return nil, os.ErrPermission
	}
	if runID, suffix, ok := automationRunPathID(path); ok {
		if (suffix == "" && r.Method == http.MethodPatch) || (suffix == "read" && r.Method == http.MethodPost) {
			if err := q.checkAutomationRunAccess(ctx, runID); err != nil {
				return nil, err
			}
		}
	}
	if r.Method == http.MethodGet && path == "/tasks/triage/capabilities" {
		caps, err := q.host.App.TaskTriageCapabilities(ctx)
		if err != nil {
			return nil, err
		}
		filtered := make([]model.TaskTriageAgentCapability, 0, len(caps))
		for _, cap := range caps {
			if _, err := q.target(ctx, "agent", cap.AgentID); err == nil {
				filtered = append(filtered, cap)
			}
		}
		return filtered, nil
	}
	if r.Method == http.MethodGet && path == "/tasks/triage/latest" {
		snap, err := q.host.App.LatestTaskTriage(ctx)
		if err != nil || snap == nil {
			return snap, err
		}
		sc, err := q.loadWorksScope(ctx, true)
		if err != nil {
			return nil, err
		}
		issues, err := q.host.App.Issues(ctx)
		if err != nil {
			return nil, err
		}
		_, _, hiddenIDs := q.filterIssues(ctx, issues, sc)
		return q.filterTriageSnapshot(ctx, snap, sc, hiddenIDs), nil
	}
	if r.Method == http.MethodDelete && path == "/tasks/triage/latest" {
		snap, err := q.host.App.LatestTaskTriage(ctx)
		if err != nil {
			return nil, err
		}
		if snap != nil {
			if _, err := q.target(ctx, "agent", snap.AgentID); err != nil {
				return nil, sql.ErrNoRows
			}
			if snap.ChatID != "" {
				if _, err := q.target(ctx, "chat", snap.ChatID); err != nil {
					return nil, sql.ErrNoRows
				}
			}
		}
	}
	if id, suffix, ok := automationPathID(path); ok {
		switch {
		case suffix == "memory" && (r.Method == http.MethodGet || r.Method == http.MethodPut):
			if err := q.checkAutomationAccess(ctx, id); err != nil {
				return nil, err
			}
			if r.Method == http.MethodGet {
				mem, err := q.host.App.AutomationMemory(ctx, id)
				if err != nil {
					return nil, err
				}
				mem.Path = ""
				return mem, nil
			}
			var in model.AutomationMemoryUpdate
			if err := peerBody(w, r, &in); err != nil {
				return nil, err
			}
			mem, err := q.host.App.SaveAutomationMemory(ctx, id, in.Content)
			if err != nil {
				return nil, err
			}
			mem.Path = ""
			return mem, nil

		case suffix == "history" && r.Method == http.MethodGet:
			if err := q.checkAutomationAccess(ctx, id); err != nil {
				return nil, err
			}
			runs, err := q.host.App.AutomationRuns(ctx, id)
			if err != nil {
				return nil, err
			}
			return q.filterAutomationRuns(ctx, runs, map[string]bool{id: true}), nil

		case (suffix == "" && (r.Method == http.MethodPut || r.Method == http.MethodPatch || r.Method == http.MethodDelete)) ||
			(suffix == "run" && r.Method == http.MethodPost):
			if err := q.checkAutomationAccess(ctx, id); err != nil {
				return nil, err
			}
		}
	}
	if r.Method == http.MethodGet {
		if noteID, ok := matchSegmentSuffix(path, "/tasks/notes/", "/handover"); ok {
			handover, err := q.host.App.NoteHandover(ctx, noteID)
			if err != nil {
				return nil, err
			}
			if handover.AgentID != "" {
				if _, err := q.target(ctx, "agent", handover.AgentID); err != nil {
					return model.NoteHandover{}, nil
				}
			}
			return handover, nil
		}
		if issueID, ok := matchSingleSegment(path, "/tasks/issues/"); ok {
			sc, err := q.loadWorksScope(ctx, true)
			if err != nil {
				return nil, err
			}
			iss, err := q.host.App.Issue(ctx, issueID)
			if err != nil {
				return nil, err
			}
			projected, ok := q.projectIssue(ctx, iss, sc)
			if !ok {
				return nil, sql.ErrNoRows
			}
			return projected, nil
		}
		if taskID, ok := matchSingleSegment(path, "/tasks/locate/"); ok {
			if iss, err := q.host.App.Issue(ctx, taskID); err == nil {
				if err := q.checkIssueAllowed(ctx, iss, nil); err != nil {
					return nil, sql.ErrNoRows
				}
			} else if errors.Is(err, sql.ErrNoRows) {
				var autoExists bool
				if q.host.App.Store.ReadDB().QueryRowContext(ctx,
					"SELECT EXISTS(SELECT 1 FROM automation_runs WHERE id=? AND run_id IS NOT NULL AND work_item=1)",
					taskID,
				).Scan(&autoExists) == nil && autoExists {
					if err := q.checkAutomationRunAccess(ctx, taskID); err != nil {
						return nil, sql.ErrNoRows
					}
				}
			} else {
				return nil, err
			}
			return q.host.App.LocateTask(ctx, taskID)
		}
		redact := !q.policy.level.Allows(p.AccessAdmin)
		switch path {
		case "/tasks/snapshot":
			snap, err := q.host.App.WorksSnapshot(ctx)
			if err != nil {
				return nil, err
			}
			sc, err := q.loadWorksScope(ctx, true)
			if err != nil {
				return nil, err
			}
			if len(snap.Projects) > 0 {
				dataDir, cErr := workspace.Canonical(q.host.App.Store.Dir)
				if cErr != nil {
					snap.Projects = nil
				} else {
					allowed := make([]model.Project, 0, len(snap.Projects))
					for _, proj := range snap.Projects {
						ok := true
						for _, root := range proj.Roots {
							if !workspace.PeerAllowsRoot(root.Path, dataDir) {
								ok = false
								break
							}
						}
						if ok {
							allowed = append(allowed, proj)
						}
					}
					snap.Projects = allowed
				}
			}
			var hiddenIDs map[string]bool
			snap.Issues, _, hiddenIDs = q.filterIssues(ctx, snap.Issues, sc)
			snap.Sources = filterSourcesForScope(snap.Sources, sc.agents)
			snap.TriageSnapshot = q.filterTriageSnapshot(ctx, snap.TriageSnapshot, sc, hiddenIDs)
			return snap, nil

		case "/tasks/issues":
			issues, err := q.host.App.Issues(ctx)
			if err != nil {
				return nil, err
			}
			sc, err := q.loadWorksScope(ctx, true)
			if err != nil {
				return nil, err
			}
			filtered, _, _ := q.filterIssues(ctx, issues, sc)
			return filtered, nil

		case "/tasks/board/references":
			refs, err := q.host.App.BoardReferences(ctx)
			if err != nil {
				return nil, err
			}
			sc, err := q.loadWorksScope(ctx, true)
			if err != nil {
				return nil, err
			}
			issues, err := q.host.App.Issues(ctx)
			if err != nil {
				return nil, err
			}
			_, visibleIDs, _ := q.filterIssues(ctx, issues, sc)
			filtered := make([]model.Reference, 0, len(refs))
			for _, ref := range refs {
				switch ref.Kind {
				case "automationTask":
					if q.checkAutomationRunAccess(ctx, ref.ID) == nil {
						filtered = append(filtered, ref)
					}
				case "workItem", "externalTask":
					if visibleIDs[ref.ID] {
						filtered = append(filtered, ref)
					}
				default:
					filtered = append(filtered, ref)
				}
			}
			return filtered, nil

		case "/tasks/sources":
			sources, err := q.host.App.TaskSources(ctx)
			if err != nil {
				return nil, err
			}
			agents, err := q.allowedAgentSet(ctx)
			if err != nil {
				return nil, err
			}
			return filterSourcesForScope(sources, agents), nil

		case "/tasks/automation-snapshot":
			var snap model.AutomationSnapshot
			if !redact {
				rec := q.recordLocalWorksGET(r, path)
				if rec.Code == http.StatusOK && json.Unmarshal(rec.Body.Bytes(), &snap) == nil {
					filtered, allowedIDs := q.filterAutomations(ctx, snap.Automations, false)
					snap.Automations = filtered
					snap.Runs = q.filterAutomationRuns(ctx, snap.Runs, allowedIDs)
					return snap, nil
				}
			}
			var err error
			snap, err = q.host.App.AutomationSnapshot(ctx)
			if err != nil {
				return nil, err
			}
			filtered, allowedIDs := q.filterAutomations(ctx, snap.Automations, redact)
			snap.Automations = filtered
			snap.Runs = q.filterAutomationRuns(ctx, snap.Runs, allowedIDs)
			return snap, nil

		case "/tasks/automations":
			var plans []model.Automation
			if !redact {
				rec := q.recordLocalWorksGET(r, path)
				if rec.Code == http.StatusOK && json.Unmarshal(rec.Body.Bytes(), &plans) == nil {
					filtered, _ := q.filterAutomations(ctx, plans, false)
					return filtered, nil
				}
			}
			var err error
			plans, err = q.host.App.Automations(ctx)
			if err != nil {
				return nil, err
			}
			filtered, _ := q.filterAutomations(ctx, plans, redact)
			return filtered, nil

		case "/tasks/automation-runs":
			plans, err := q.host.App.Automations(ctx)
			if err != nil {
				return nil, err
			}
			_, allowedIDs := q.filterAutomations(ctx, plans, redact)
			runs, err := q.host.App.AllAutomationRuns(ctx, 120)
			if err != nil {
				return nil, err
			}
			return q.filterAutomationRuns(ctx, runs, allowedIDs), nil
		}
	}
	if r.Method != http.MethodGet {
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, p.MaxPeerBody))
		if err != nil {
			return nil, &app.Error{Status: 400, Message: "request body too large"}
		}
		if path == "/tasks/triage" && r.Method == http.MethodPost {
			return q.startScopedTriage(ctx, body)
		}
		rewritten, err := q.checkWorkMutation(r, path, body)
		if err != nil {
			return nil, err
		}
		r.Body = io.NopCloser(bytes.NewReader(rewritten))
	}
	local := r.Clone(ctx)
	local.URL.Path = "/api" + path
	local.URL.RawPath = ""
	q.host.works.ServeHTTP(w, local)
	return nil, nil
}

func (q *peerRequest) startScopedTriage(ctx context.Context, body []byte) (any, error) {
	var input model.TaskTriageInput
	if json.Unmarshal(body, &input) != nil {
		return nil, &app.Error{Status: 400, Message: "invalid triage request"}
	}
	if _, err := q.target(ctx, "agent", strings.TrimSpace(input.AgentID)); err != nil {
		return nil, err
	}
	sc, err := q.loadWorksScope(ctx, true)
	if err != nil {
		return nil, err
	}
	for _, target := range input.Tasks {
		id := strings.TrimSpace(target.ID)
		if id == "" {
			continue
		}
		if iss, ierr := q.host.App.Issue(ctx, id); ierr == nil {
			if err := q.checkIssueAllowed(ctx, iss, &sc); err != nil {
				return nil, sql.ErrNoRows
			}
		} else if !errors.Is(ierr, sql.ErrNoRows) {
			return nil, ierr
		}
	}
	if q.policy.readOnly {
		// Never let a read-only peer opt into unverified non-read-only triage.
		input.ConfirmUnverified = false
	}
	return q.host.App.StartTaskTriageScoped(ctx, input, sc.agents)
}

// checkWorkMutation validates exposed-agent isolation and read-only / draining
// side-effect boundaries for non-GET Works requests. It may return a rewritten
// JSON body (e.g. enforcing readOnly=true on read-only peer dispatch).
func (q *peerRequest) checkWorkMutation(r *http.Request, path string, body []byte) ([]byte, error) {
	ctx := r.Context()
	var agents []string
	switch {
	case strings.HasPrefix(path, "/tasks/automations") && r.Method != http.MethodPatch && r.Method != http.MethodDelete && !strings.HasSuffix(path, "/run") && !strings.HasSuffix(path, "/memory"):
		var input model.AutomationInput
		if json.Unmarshal(body, &input) != nil {
			return nil, &app.Error{Status: 400, Message: "invalid automation"}
		}
		agents = append(agents, automationInputTargetAgentIDs(input)...)
		for _, target := range input.Targets {
			if chatID := strings.TrimSpace(target.ChatID); chatID != "" {
				if _, err := q.target(ctx, "chat", chatID); err != nil {
					return nil, err
				}
			}
		}
		if chatID := strings.TrimSpace(input.Destination.ChatID); chatID != "" {
			if _, err := q.target(ctx, "chat", chatID); err != nil {
				return nil, err
			}
		}
		if sessionID := strings.TrimSpace(input.Destination.SessionID); sessionID != "" {
			if _, err := q.target(ctx, "session", sessionID); err != nil {
				return nil, err
			}
		}

	case path == "/tasks/automation-runs/batch" && r.Method == http.MethodPost:
		var input model.AutomationRunBatchUpdate
		if json.Unmarshal(body, &input) != nil {
			return nil, &app.Error{Status: 400, Message: "invalid automation run batch update"}
		}
		for _, runID := range input.IDs {
			if err := q.checkAutomationRunAccess(ctx, runID); err != nil {
				return nil, err
			}
		}

	case path == "/tasks/issues" && r.Method == http.MethodPost:
		var input model.IssueCreate
		if json.Unmarshal(body, &input) != nil {
			return nil, &app.Error{Status: 400, Message: "invalid issue"}
		}
		if id := strings.TrimSpace(input.AssigneeAgentID); id != "" {
			agents = append(agents, id)
		}

	case path == "/tasks/issues/batch" && r.Method == http.MethodPost:
		var input model.IssueBatchUpdate
		if json.Unmarshal(body, &input) != nil {
			return nil, &app.Error{Status: 400, Message: "invalid issue batch update"}
		}
		if input.Action == "assign" {
			if id := strings.TrimSpace(input.AssigneeAgentID); id != "" {
				agents = append(agents, id)
			}
		}
		sc, err := q.loadWorksScope(ctx, true)
		if err != nil {
			return nil, err
		}
		eqPatch, isDelete := batchActionToIssuePatch(input.Action)
		for _, rawID := range input.IDs {
			id := strings.TrimSpace(rawID)
			if id == "" {
				continue
			}
			current, err := q.checkIssueAccess(ctx, id, &sc)
			if err != nil {
				return nil, err
			}
			if isDelete {
				if current.SourceKind == model.IssueSourceAutomation && (q.policy.readOnly || q.actor.draining) {
					return nil, os.ErrPermission
				}
				continue
			}
			if err := q.checkIssuePatchSideEffects(current, eqPatch); err != nil {
				return nil, err
			}
		}

	case path == "/tasks/issues/batch-dispatch" && r.Method == http.MethodPost:
		var input model.IssueBatchDispatchInput
		if json.Unmarshal(body, &input) != nil {
			return nil, &app.Error{Status: 400, Message: "invalid task dispatch"}
		}
		sc, err := q.loadWorksScope(ctx, true)
		if err != nil {
			return nil, err
		}
		for _, item := range input.Items {
			agents = append(agents, item.AgentID)
			tid := strings.TrimSpace(item.TaskID)
			if tid == "" {
				continue
			}
			if iss, ierr := q.host.App.Issue(ctx, tid); ierr == nil {
				if err := q.checkIssueAllowed(ctx, iss, &sc); err != nil {
					return nil, sql.ErrNoRows
				}
			} else if !errors.Is(ierr, sql.ErrNoRows) {
				return nil, ierr
			}
		}
		if q.policy.readOnly {
			var perr error
			body, perr = patchJSONFields(body, map[string]any{"readOnly": true})
			if perr != nil {
				return nil, &app.Error{Status: 400, Message: "invalid task dispatch"}
			}
		}

	case matchSegmentSuffixOK(path, "/tasks/issues/", "/dispatch") && r.Method == http.MethodPost:
		issueID, _ := matchSegmentSuffix(path, "/tasks/issues/", "/dispatch")
		var input model.IssueDispatchInput
		if json.Unmarshal(body, &input) != nil {
			return nil, &app.Error{Status: 400, Message: "invalid task dispatch"}
		}
		agents = append(agents, input.AgentID)
		if iss, ierr := q.host.App.Issue(ctx, issueID); ierr == nil {
			if err := q.checkIssueAllowed(ctx, iss, nil); err != nil {
				return nil, sql.ErrNoRows
			}
		} else if !errors.Is(ierr, sql.ErrNoRows) {
			return nil, ierr
		}
		if q.policy.readOnly {
			if input.CreateWorktree {
				return nil, os.ErrPermission
			}
			var perr error
			body, perr = patchJSONFields(body, map[string]any{
				"readOnly":       true,
				"createWorktree": false,
			})
			if perr != nil {
				return nil, &app.Error{Status: 400, Message: "invalid task dispatch"}
			}
		}

	case matchSegmentSuffixOK(path, "/tasks/issues/", "/remind-snooze") && r.Method == http.MethodPost:
		issueID, _ := matchSegmentSuffix(path, "/tasks/issues/", "/remind-snooze")
		if _, err := q.checkIssueAccess(ctx, issueID, nil); err != nil {
			return nil, err
		}

	case matchSingleSegmentOK(path, "/tasks/issues/") && r.Method == http.MethodPatch:
		issueID, _ := matchSingleSegment(path, "/tasks/issues/")
		var patch model.IssueUpdate
		if json.Unmarshal(body, &patch) != nil {
			return nil, &app.Error{Status: 400, Message: "invalid issue update"}
		}
		current, err := q.checkIssueAccess(ctx, issueID, nil)
		if err != nil {
			return nil, err
		}
		if err := q.checkIssuePatchSideEffects(current, patch); err != nil {
			return nil, err
		}
		if patch.AssigneeAgentID != nil {
			if id := strings.TrimSpace(*patch.AssigneeAgentID); id != "" {
				agents = append(agents, id)
			}
		}
		if patch.DuplicateOfIssueID != nil {
			if dupID := strings.TrimSpace(*patch.DuplicateOfIssueID); dupID != "" {
				if _, err := q.checkIssueAccess(ctx, dupID, nil); err != nil {
					return nil, err
				}
			}
		}

	case matchSingleSegmentOK(path, "/tasks/issues/") && r.Method == http.MethodDelete:
		issueID, _ := matchSingleSegment(path, "/tasks/issues/")
		current, err := q.checkIssueAccess(ctx, issueID, nil)
		if err != nil {
			return nil, err
		}
		if current.SourceKind == model.IssueSourceAutomation && (q.policy.readOnly || q.actor.draining) {
			return nil, os.ErrPermission
		}

	case matchSegmentSuffixOK(path, "/tasks/notes/", "/handover") && r.Method == http.MethodPut:
		noteID, _ := matchSegmentSuffix(path, "/tasks/notes/", "/handover")
		if existing, err := q.host.App.NoteHandover(ctx, noteID); err == nil && existing.AgentID != "" {
			if _, err := q.target(ctx, "agent", existing.AgentID); err != nil {
				return nil, sql.ErrNoRows
			}
		}
		var input model.NoteHandover
		if json.Unmarshal(body, &input) != nil {
			return nil, &app.Error{Status: 400, Message: "invalid note handover"}
		}
		if id := strings.TrimSpace(input.AgentID); id != "" {
			agents = append(agents, id)
		}

	case path == "/tasks/sources" && r.Method == http.MethodPost:
		var input struct {
			DefaultAgentID string `json:"defaultAgentId"`
		}
		if json.Unmarshal(body, &input) != nil {
			return nil, &app.Error{Status: 400, Message: "invalid task source"}
		}
		if id := strings.TrimSpace(input.DefaultAgentID); id != "" {
			agents = append(agents, id)
		}

	case matchSingleSegmentOK(path, "/tasks/sources/") && r.Method == http.MethodPut:
		sourceID, _ := matchSingleSegment(path, "/tasks/sources/")
		if err := q.checkTaskSourceOwnerAccess(ctx, sourceID); err != nil {
			return nil, err
		}
		var input struct {
			DefaultAgentID string `json:"defaultAgentId"`
		}
		if json.Unmarshal(body, &input) != nil {
			return nil, &app.Error{Status: 400, Message: "invalid task source"}
		}
		if id := strings.TrimSpace(input.DefaultAgentID); id != "" {
			agents = append(agents, id)
		}

	case matchSingleSegmentOK(path, "/tasks/sources/") && r.Method == http.MethodDelete:
		sourceID, _ := matchSingleSegment(path, "/tasks/sources/")
		if err := q.checkTaskSourceOwnerAccess(ctx, sourceID); err != nil {
			return nil, err
		}

	case matchSegmentSuffixOK(path, "/tasks/sources/", "/sync") && r.Method == http.MethodPost:
		sourceID, _ := matchSegmentSuffix(path, "/tasks/sources/", "/sync")
		if err := q.checkTaskSourceOwnerAccess(ctx, sourceID); err != nil {
			return nil, err
		}
	}
	for _, agent := range agents {
		if _, err := q.target(ctx, "agent", agent); err != nil {
			return nil, err
		}
	}
	return body, nil
}

// noteAsset accepts a note attachment as JSON, matching chat attachment
// uploads. Assets are content-addressed, so an offline client can reference
// one before it reaches the Owner.
func (q *peerRequest) noteAsset(w http.ResponseWriter, r *http.Request) (any, error) {
	if !q.policy.level.Allows(p.AccessWorkspace) || q.policy.readOnly {
		return nil, os.ErrPermission
	}
	var in struct {
		Name string `json:"name"`
		Data string `json:"data"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, app.MaxNoteAssetBytes*4/3+(64<<10))).Decode(&in); err != nil {
		return nil, &app.Error{Status: 400, Message: "invalid attachment"}
	}
	data, err := base64.StdEncoding.DecodeString(in.Data)
	if err != nil {
		return nil, &app.Error{Status: 400, Message: "invalid attachment data"}
	}
	a := q.host.App
	return a.ImportNoteAsset(a.TaskNotesDirectory().Path, in.Name, data)
}
