package remote

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strings"

	"lever/internal/app"
	"lever/internal/model"
	p "lever/internal/remoteproto"
	"lever/internal/workspace"
)

// worksAccess is the access a peer needs for a local Works or Automations
// route. Settings that change Agents, plugins or external accounts require
// admin; Notes writes also require a writable file grant.
func worksAccess(method, path string) (level p.AccessLevel, writesFiles, allowed bool) {
	read := method == http.MethodGet
	switch {
	case path == "/tasks/notes-directory":
		return p.AccessWorkspace, false, read
	case strings.HasPrefix(path, "/tasks/automations"):
		if read {
			return p.AccessWorkspace, false, true
		}
		return p.AccessAdmin, false, true
	case strings.HasPrefix(path, "/tasks/sources"):
		if read && path == "/tasks/sources" {
			return p.AccessWorkspace, false, true
		}
		return p.AccessAdmin, false, true
	case strings.HasPrefix(path, "/agents/"), path == "/settings/task-dispatch" && !read:
		return p.AccessAdmin, false, true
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

// works forwards a paired device's request to the local Works API after
// applying its access level. Both features share one implementation.
func (q *peerRequest) works(w http.ResponseWriter, r *http.Request) (any, error) {
	if q.host.works == nil {
		return nil, os.ErrNotExist
	}
	path := strings.TrimPrefix(r.URL.Path, "/peer/v1")
	level, writesFiles, allowed := worksAccess(r.Method, path)
	if !allowed || !q.policy.level.Allows(level) || writesFiles && q.policy.readOnly {
		return nil, os.ErrPermission
	}
	if startsWork(r.Method, path) && q.actor.draining {
		return nil, &app.Error{Status: 409, Message: "device is draining"}
	}
	if r.Method == http.MethodGet && path == "/tasks/triage/capabilities" {
		caps, err := q.host.App.TaskTriageCapabilities(r.Context())
		if err != nil {
			return nil, err
		}
		filtered := make([]model.TaskTriageAgentCapability, 0, len(caps))
		for _, cap := range caps {
			if _, err := q.target(r.Context(), "agent", cap.AgentID); err == nil {
				filtered = append(filtered, cap)
			}
		}
		return filtered, nil
	}
	if r.Method == http.MethodGet && path == "/tasks/triage/latest" {
		snap, err := q.host.App.LatestTaskTriage(r.Context())
		if err != nil || snap == nil {
			return snap, err
		}
		if _, err := q.target(r.Context(), "agent", snap.AgentID); err != nil {
			return nil, nil
		}
		return snap, nil
	}
	if strings.HasPrefix(path, "/tasks/automations/") && strings.HasSuffix(path, "/memory") {
		id := strings.TrimSuffix(strings.TrimPrefix(path, "/tasks/automations/"), "/memory")
		if id == "" || strings.Contains(id, "/") {
			return nil, os.ErrNotExist
		}
		switch r.Method {
		case http.MethodGet:
			mem, err := q.host.App.AutomationMemory(r.Context(), id)
			if err != nil {
				return nil, err
			}
			mem.Path = ""
			return mem, nil
		case http.MethodPut:
			var in model.AutomationMemoryUpdate
			if err := peerBody(w, r, &in); err != nil {
				return nil, err
			}
			mem, err := q.host.App.SaveAutomationMemory(r.Context(), id, in.Content)
			if err != nil {
				return nil, err
			}
			mem.Path = ""
			return mem, nil
		}
	}
	if r.Method == http.MethodGet && path == "/tasks/snapshot" {
		snap, err := q.host.App.WorksSnapshot(r.Context())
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
	if r.Method == http.MethodGet && !q.policy.level.Allows(p.AccessAdmin) {
		switch path {
		case "/tasks/automation-snapshot":
			snap, err := q.host.App.AutomationSnapshot(r.Context())
			for i := range snap.Automations {
				snap.Automations[i].EventToken, snap.Automations[i].EventURL = "", ""
			}
			return snap, err
		case "/tasks/automations":
			plans, err := q.host.App.Automations(r.Context())
			for i := range plans {
				plans[i].EventToken, plans[i].EventURL = "", ""
			}
			return plans, err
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
	local := r.Clone(r.Context())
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
		for _, target := range input.EffectiveTargets() {
			agents = append(agents, target.AgentID)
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
