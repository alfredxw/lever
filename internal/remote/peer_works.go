package remote

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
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

// worksAccess is the access a peer needs for a local Works or Automations
// route. Settings that change Agents, plugins or external accounts require
// admin; Notes and host-mutating admin writes also require a writable grant.
func worksAccess(method, path string) (level p.AccessLevel, writesFiles, allowed bool) {
	read := method == http.MethodGet
	switch {
	case path == "/tasks/notes-directory":
		return p.AccessWorkspace, false, read
	case strings.HasPrefix(path, "/tasks/automations"):
		if read {
			return p.AccessWorkspace, false, true
		}
		return p.AccessAdmin, true, true
	case strings.HasPrefix(path, "/tasks/automation-runs"):
		if read || (method == http.MethodPost && strings.HasSuffix(path, "/read")) {
			return p.AccessWorkspace, false, true
		}
		return p.AccessWorkspace, true, true
	case strings.HasPrefix(path, "/tasks/sources"):
		if read && path == "/tasks/sources" {
			return p.AccessWorkspace, false, true
		}
		return p.AccessAdmin, !read, true
	case strings.HasPrefix(path, "/agents/"), path == "/settings/task-dispatch" && !read:
		return p.AccessAdmin, !read, true
	case strings.HasPrefix(path, "/tasks/notes"), strings.HasPrefix(path, "/tasks/note-assets"):
		return p.AccessWorkspace, !read, true
	}
	return p.AccessWorkspace, false, true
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

// works forwards a paired device's request to the local Works API after
// applying its access level. Both features share one implementation.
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
		if _, err := q.target(ctx, "agent", snap.AgentID); err != nil {
			return nil, nil
		}
		return snap, nil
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
	if r.Method == http.MethodGet && path == "/tasks/snapshot" {
		snap, err := q.host.App.WorksSnapshot(ctx)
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
		return snap, nil
	}
	if r.Method == http.MethodGet {
		redact := !q.policy.level.Allows(p.AccessAdmin)
		switch path {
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
		if err := q.checkWorkAgents(r, path, body); err != nil {
			return nil, err
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
	}
	local := r.Clone(ctx)
	local.URL.Path = "/api" + path
	local.URL.RawPath = ""
	q.host.works.ServeHTTP(w, local)
	return nil, nil
}

// checkWorkAgents limits dispatches, queues and automation targets to the
// Agents this device exposes.
func (q *peerRequest) checkWorkAgents(r *http.Request, path string, body []byte) error {
	var agents []string
	switch {
	case strings.HasPrefix(path, "/agents/"):
		agents = append(agents, r.PathValue("id"))
	case strings.HasPrefix(path, "/tasks/automations") && r.Method != http.MethodPatch && r.Method != http.MethodDelete && !strings.HasSuffix(path, "/run") && !strings.HasSuffix(path, "/memory"):
		var input model.AutomationInput
		if json.Unmarshal(body, &input) != nil {
			return &app.Error{Status: 400, Message: "invalid automation"}
		}
		agents = append(agents, automationInputTargetAgentIDs(input)...)
		for _, target := range input.Targets {
			if chatID := strings.TrimSpace(target.ChatID); chatID != "" {
				if _, err := q.target(r.Context(), "chat", chatID); err != nil {
					return err
				}
			}
		}
		if chatID := strings.TrimSpace(input.Destination.ChatID); chatID != "" {
			if _, err := q.target(r.Context(), "chat", chatID); err != nil {
				return err
			}
		}
		if sessionID := strings.TrimSpace(input.Destination.SessionID); sessionID != "" {
			if _, err := q.target(r.Context(), "session", sessionID); err != nil {
				return err
			}
		}
	case path == "/tasks/automation-runs/batch" && r.Method == http.MethodPost:
		var input model.AutomationRunBatchUpdate
		if json.Unmarshal(body, &input) != nil {
			return &app.Error{Status: 400, Message: "invalid automation run batch update"}
		}
		for _, runID := range input.IDs {
			if err := q.checkAutomationRunAccess(r.Context(), runID); err != nil {
				return err
			}
		}
	case path == "/tasks/issues/batch-dispatch" && r.Method == http.MethodPost:
		var input struct {
			Items []struct {
				AgentID string `json:"agentId"`
			} `json:"items"`
		}
		if json.Unmarshal(body, &input) != nil {
			return &app.Error{Status: 400, Message: "invalid task dispatch"}
		}
		for _, item := range input.Items {
			agents = append(agents, item.AgentID)
		}
	case (path == "/tasks/sources" && r.Method == http.MethodPost) ||
		(strings.HasPrefix(path, "/tasks/sources/") && r.Method == http.MethodPut):
		var input struct {
			DefaultAgentID string `json:"defaultAgentId"`
		}
		if json.Unmarshal(body, &input) != nil {
			return &app.Error{Status: 400, Message: "invalid task source"}
		}
		if id := strings.TrimSpace(input.DefaultAgentID); id != "" {
			agents = append(agents, id)
		}
	case startsWork(r.Method, path) && !strings.HasSuffix(path, "/run"):
		var input struct {
			AgentID string `json:"agentId"`
		}
		if json.Unmarshal(body, &input) != nil {
			return &app.Error{Status: 400, Message: "invalid task dispatch"}
		}
		agents = append(agents, input.AgentID)
	}
	for _, agent := range agents {
		if _, err := q.target(r.Context(), "agent", agent); err != nil {
			return err
		}
	}
	return nil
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
