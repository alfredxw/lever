package remote

import (
	"context"
	"database/sql"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"lever/internal/app"
	"lever/internal/model"
	p "lever/internal/remoteproto"
	"lever/internal/store"
	"lever/internal/workspace"
)

type browseRoot struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Path string `json:"path,omitempty"`
}

func (h *Host) browseRoots(ctx context.Context) ([]browseRoot, error) {
	return store.List[browseRoot](ctx, h.App.Store.DB, `SELECT json_object('id',id,'name',name,'path',path) FROM remote_browse_roots ORDER BY name,id`)
}
func (h *Host) addBrowseRoot(ctx context.Context, path string) (any, error) {
	if !filepath.IsAbs(path) {
		return nil, errors.New("select an absolute directory")
	}
	root, err := workspace.Canonical(path)
	if err != nil {
		return nil, err
	}
	data, err := workspace.Canonical(h.App.Store.Dir)
	if err != nil {
		return nil, err
	}
	if !workspace.PeerAllowsRoot(root, data) {
		return nil, os.ErrPermission
	}
	err = h.App.Store.Write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, "INSERT INTO remote_browse_roots(id,name,path) VALUES(?,?,?) ON CONFLICT(path) DO NOTHING", p.NewID(), filepath.Base(root), root)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			return store.Event(tx, model.Event{Type: "peer-visibility"})
		}
		return nil
	})
	return true, err
}

func (q *peerRequest) adminExposedAgent(ctx context.Context, id string) (model.Agent, error) {
	return store.Get[model.Agent](ctx, q.host.App.Store.DB, `SELECT a.data FROM remote_memberships m JOIN agents a
		WHERE m.hub=?1 AND m.space=?2 AND a.id=?3
		AND NOT coalesce(json_extract(a.data,'$.localOnly'),0)
		AND (m.expose_all OR EXISTS(SELECT 1 FROM hub_exposed_agents e WHERE (e.hub,e.space,e.agent_id)=(m.hub,m.space,a.id)))`,
		q.actor.scope.HubID, q.actor.scope.SpaceID, id)
}

func (q *peerRequest) archivedAgents(_ http.ResponseWriter, r *http.Request) (any, error) {
	ctx := r.Context()
	items, err := store.List[model.Agent](ctx, q.host.App.Store.DB, `SELECT a.data FROM remote_memberships m JOIN agents a
		WHERE m.hub=?1 AND m.space=?2
		AND coalesce(json_extract(a.data,'$.archived'),0)=1
		AND NOT coalesce(json_extract(a.data,'$.localOnly'),0)
		AND (m.expose_all OR EXISTS(SELECT 1 FROM hub_exposed_agents e WHERE (e.hub,e.space,e.agent_id)=(m.hub,m.space,a.id)))
		ORDER BY json_extract(a.data,'$.updatedAt') DESC, a.id ASC`,
		q.actor.scope.HubID, q.actor.scope.SpaceID)
	if err != nil {
		return nil, err
	}
	for i := range items {
		sanitizePeerAgent(&items[i], p.AccessAdmin)
		items[i].NodeID = q.host.App.Store.DeviceID
	}
	if items == nil {
		items = []model.Agent{}
	}
	return items, nil
}

func (q *peerRequest) getAgentMemory(_ http.ResponseWriter, r *http.Request) (any, error) {
	ctx := r.Context()
	if _, err := q.adminExposedAgent(ctx, r.PathValue("id")); err != nil {
		return nil, err
	}
	mem, err := q.host.App.AgentMemory(ctx, r.PathValue("id"))
	if err != nil {
		return nil, err
	}
	mem.Path = ""
	return mem, nil
}

func (q *peerRequest) saveAgentMemory(w http.ResponseWriter, r *http.Request) (any, error) {
	if q.policy.readOnly {
		return nil, os.ErrPermission
	}
	ctx := r.Context()
	if _, err := q.adminExposedAgent(ctx, r.PathValue("id")); err != nil {
		return nil, err
	}
	var in model.AgentMemoryUpdate
	if err := peerBody(w, r, &in); err != nil {
		return nil, err
	}
	mem, err := q.host.App.SaveAgentMemory(ctx, r.PathValue("id"), in.Content)
	if err != nil {
		return nil, err
	}
	mem.Path = ""
	return mem, nil
}

func (q *peerRequest) resolveAgentMemorySuggestion(w http.ResponseWriter, r *http.Request) (any, error) {
	if q.policy.readOnly {
		return nil, os.ErrPermission
	}
	ctx := r.Context()
	if _, err := q.adminExposedAgent(ctx, r.PathValue("id")); err != nil {
		return nil, err
	}
	var in model.MemorySuggestionAction
	if err := peerBody(w, r, &in); err != nil {
		return nil, err
	}
	mem, err := q.host.App.ResolveAgentMemorySuggestion(ctx, r.PathValue("id"), r.PathValue("suggestionId"), in)
	if err != nil {
		return nil, err
	}
	mem.Path = ""
	return mem, nil
}

func (q *peerRequest) removeAgentMemoryIgnored(w http.ResponseWriter, r *http.Request) (any, error) {
	if q.policy.readOnly {
		return nil, os.ErrPermission
	}
	ctx := r.Context()
	if _, err := q.adminExposedAgent(ctx, r.PathValue("id")); err != nil {
		return nil, err
	}
	var in model.MemoryIgnoredRemove
	if err := peerBody(w, r, &in); err != nil {
		return nil, err
	}
	mem, err := q.host.App.RemoveAgentMemoryIgnored(ctx, r.PathValue("id"), in.Text)
	if err != nil {
		return nil, err
	}
	mem.Path = ""
	return mem, nil
}

func (q *peerRequest) actOnAgentMemoryAutoUpdate(w http.ResponseWriter, r *http.Request) (any, error) {
	if q.policy.readOnly {
		return nil, os.ErrPermission
	}
	ctx := r.Context()
	if _, err := q.adminExposedAgent(ctx, r.PathValue("id")); err != nil {
		return nil, err
	}
	var in model.MemoryAutoUpdateAction
	if err := peerBody(w, r, &in); err != nil {
		return nil, err
	}
	mem, err := q.host.App.ActOnAgentMemoryAutoUpdate(ctx, r.PathValue("id"), in)
	if err != nil {
		return nil, err
	}
	mem.Path = ""
	return mem, nil
}

func (q *peerRequest) openAvatar(w http.ResponseWriter, r *http.Request) (any, error) {
	file, mediaType, err := q.host.App.OpenAvatarImage(r.PathValue("id"))
	if err != nil {
		return nil, err
	}
	defer file.Close()
	w.Header().Set("Content-Type", mediaType)
	w.Header().Set("Content-Disposition", "inline")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'")
	w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
	http.ServeContent(w, r, "", time.Time{}, file)
	return nil, nil
}

func (q *peerRequest) uploadAvatar(w http.ResponseWriter, r *http.Request) (any, error) {
	if q.policy.readOnly {
		return nil, os.ErrPermission
	}
	if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/") {
		r.Body = http.MaxBytesReader(w, r.Body, app.MaxAvatarBytes+(64<<10))
		reader, err := r.MultipartReader()
		if err != nil {
			return nil, &app.Error{Status: 400, Message: "Expected a file upload"}
		}
		part, err := reader.NextPart()
		if err != nil || part.FormName() != "file" || part.FileName() == "" {
			return nil, &app.Error{Status: 400, Message: "Expected one image"}
		}
		data, err := io.ReadAll(io.LimitReader(part, app.MaxAvatarBytes+1))
		if err != nil || len(data) > app.MaxAvatarBytes {
			return nil, &app.Error{Status: 400, Message: "Avatar images are limited to 5 MiB"}
		}
		if _, err := reader.NextPart(); !errors.Is(err, io.EOF) {
			return nil, &app.Error{Status: 400, Message: "Upload one image at a time"}
		}
		return q.host.App.SaveAvatarImage(data)
	}
	var in struct {
		Data string `json:"data"`
	}
	if err := peerBody(w, r, &in); err != nil {
		return nil, err
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(in.Data))
	if err != nil || len(raw) == 0 {
		return nil, &app.Error{Status: 400, Message: "Expected base64 image data"}
	}
	return q.host.App.SaveAvatarImage(raw)
}

func (q *peerRequest) adminInfo(w http.ResponseWriter, r *http.Request) (any, error) {
	ctx := r.Context()
	a := q.host.App
	switch r.Pattern {
	case "GET /peer/v1/providers":
		items, err := a.Providers(ctx, false)
		if err != nil {
			return nil, err
		}
		type choice struct {
			ID           string                     `json:"id"`
			Name         string                     `json:"name"`
			Type         string                     `json:"type"`
			Available    bool                       `json:"available"`
			Capabilities model.ProviderCapabilities `json:"capabilities"`
		}
		out := []choice{}
		for _, v := range items {
			out = append(out, choice{v.ID, v.Name, v.Type, v.Available && v.Enabled, v.Capabilities})
		}
		return out, nil
	case "GET /peer/v1/providers/{id}/models":
		refreshParam := r.URL.Query().Get("refresh")
		refresh := refreshParam == "true" || refreshParam == "1"
		var (
			c   *model.Catalog
			err error
		)
		if refresh {
			_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})
			c, err = a.RefreshCatalog(ctx, r.PathValue("id"), "")
			if err != nil {
				prov, _ := store.Get[model.Provider](ctx, a.Store.ReadDB(), "SELECT data FROM providers WHERE id=?", r.PathValue("id"))
				if prov.ID == "" {
					prov = model.Provider{ID: r.PathValue("id")}
				}
				return nil, peerCatalogRefreshError(prov, err)
			}
		} else {
			c, err = a.Catalog(ctx, r.PathValue("id"), "", false)
			if err != nil {
				return nil, err
			}
		}
		if c == nil {
			return []model.ModelInfo{}, nil
		}
		return c.Models, nil
	case "GET /peer/v1/mcp-servers":
		return a.MCPServers(ctx)
	case "GET /peer/v1/automation/environment":
		return a.AutomationEnvironment(ctx), nil
	case "GET /peer/v1/text-generators":
		return a.TextGenerators(ctx)
	case "GET /peer/v1/skills":
		agentID := r.URL.Query().Get("agent")
		var agentObj *model.Agent
		if agentID != "" {
			loaded, err := q.adminExposedAgent(ctx, agentID)
			if err != nil {
				return nil, err
			}
			agentObj = &loaded
		}
		items, err := a.Skills(ctx)
		if err != nil {
			return nil, err
		}
		type choice struct {
			ID                     string                  `json:"id"`
			Name                   string                  `json:"name"`
			Title                  string                  `json:"title,omitempty"`
			Description            string                  `json:"description"`
			Path                   string                  `json:"path,omitempty"`
			Selected               bool                    `json:"selected,omitempty"`
			Disabled               bool                    `json:"disabled,omitempty"`
			AutoLoaded             bool                    `json:"autoLoaded,omitempty"`
			Source                 string                  `json:"source,omitempty"`
			OriginKind             string                  `json:"originKind,omitempty"`
			DisableModelInvocation bool                    `json:"disableModelInvocation,omitempty"`
			Diagnostics            []model.SkillDiagnostic `json:"diagnostics,omitempty"`
		}
		out := []choice{}
		seenIDs := map[string]bool{}
		isDisabled := func(s model.Skill) bool {
			if agentObj == nil {
				return false
			}
			return model.SkillMatchesDisabled(agentObj.Profile.DisabledSkills, s.Name, filepath.Base(s.Path), s.Path)
		}
		for _, s := range items {
			if !s.Available {
				continue
			}
			seenIDs[s.ID] = true
			// Managed skills (<dataDir>/skills), subscribed packs, and user/scope
			// discovery roots are all auto-loaded by skillDirectoriesForScope.
			auto := s.Managed || s.SubscriptionID != "" || s.Origin != nil
			originKind, src := "external", ""
			switch {
			case s.Managed:
				originKind, src = "managed", "Lever"
			case s.SubscriptionID != "":
				originKind = "subscribed"
				src = s.SubscriptionName
				if src == "" && s.Origin != nil {
					src = filepath.Base(s.Origin.Directory)
				}
			case s.Origin != nil && s.Origin.ScopePath != "":
				originKind, src = "scope", filepath.Base(s.Origin.ScopePath)
			case s.Origin != nil:
				originKind, src = "user", filepath.Base(s.Origin.Directory)
			default:
				src = filepath.Base(filepath.Dir(s.Path))
			}
			selected := slices.Contains(s.AgentIDs, agentID)
			if agentObj != nil && slices.Contains(agentObj.Profile.Skills, s.Path) {
				selected = true
			}
			out = append(out, choice{
				ID:                     s.ID,
				Name:                   s.Name,
				Title:                  s.Title,
				Description:            s.Description,
				Path:                   s.Path,
				Selected:               selected,
				Disabled:               isDisabled(s),
				AutoLoaded:             auto,
				Source:                 src,
				OriginKind:             originKind,
				DisableModelInvocation: s.DisableModelInvocation,
				Diagnostics:            s.Diagnostics,
			})
		}
		if agentObj != nil && len(agentObj.Profile.Roots) > 0 {
			if sources, sErr := a.SkillSources(ctx, agentObj.Profile.Scope, agentObj.Profile.Provider); sErr == nil {
				for _, group := range sources {
					label := filepath.Base(group.Path)
					originKind := "user"
					if group.ScopeRootID != "" {
						originKind = "scope"
					}
					for _, s := range group.Skills {
						if !s.Available || seenIDs[s.ID] {
							continue
						}
						seenIDs[s.ID] = true
						out = append(out, choice{
							ID:                     s.ID,
							Name:                   s.Name,
							Title:                  s.Title,
							Description:            s.Description,
							Path:                   s.Path,
							Selected:               false,
							Disabled:               isDisabled(s),
							AutoLoaded:             true,
							Source:                 label,
							OriginKind:             originKind,
							DisableModelInvocation: s.DisableModelInvocation,
							Diagnostics:            s.Diagnostics,
						})
					}
				}
			}
		}
		return out, nil
	case "GET /peer/v1/projects":
		dataDir, err := workspace.Canonical(a.Store.Dir)
		if err != nil {
			return nil, err
		}
		projects, err := store.List[model.Project](ctx, a.Store.DB, `SELECT data FROM projects ORDER BY json_extract(data,'$.name'), id`)
		if err != nil {
			return nil, err
		}
		type projectChoice struct {
			ID            string       `json:"id"`
			Name          string       `json:"name"`
			Roots         []model.Root `json:"roots,omitempty"`
			PrimaryRootID string       `json:"primaryRootId,omitempty"`
		}
		out := []projectChoice{}
		for _, proj := range projects {
			allowed := true
			for _, root := range proj.Roots {
				if !workspace.PeerAllowsRoot(root.Path, dataDir) {
					allowed = false
					break
				}
			}
			if allowed {
				out = append(out, projectChoice{
					ID:            proj.ID,
					Name:          proj.Name,
					Roots:         proj.Roots,
					PrimaryRootID: proj.PrimaryRootID,
				})
			}
		}
		return out, nil
	default:
		roots, err := q.host.browseRoots(ctx)
		if err != nil {
			return nil, err
		}
		if r.URL.Query().Get("root") == "" {
			return roots, nil
		}
		dataDir, err := workspace.Canonical(a.Store.Dir)
		if err != nil {
			return nil, err
		}
		for _, root := range roots {
			if root.ID == r.URL.Query().Get("root") {
				return workspace.PeerList(ctx, root.Path, r.URL.Query().Get("path"), dataDir)
			}
		}
		return nil, os.ErrPermission
	}
}

func (q *peerRequest) createProject(w http.ResponseWriter, r *http.Request) (any, error) {
	q.host.configMu.Lock()
	defer q.host.configMu.Unlock()
	ctx := r.Context()
	a := q.host.App
	policy, err := q.host.peerPolicy(ctx, q.actor)
	if err != nil || !policy.level.Allows(p.AccessAdmin) || policy.readOnly {
		return nil, os.ErrPermission
	}
	var in struct {
		Name          string       `json:"name"`
		Roots         []model.Root `json:"roots"`
		PrimaryRootID string       `json:"primaryRootId,omitempty"`
	}
	if err := peerBody(w, r, &in); err != nil {
		return nil, err
	}
	if len(in.Roots) == 0 {
		return nil, &app.Error{Status: http.StatusBadRequest, Message: "Select an allowed directory"}
	}
	dataDir, err := workspace.Canonical(a.Store.Dir)
	if err != nil {
		return nil, err
	}
	browseRoots, err := q.host.browseRoots(ctx)
	if err != nil {
		return nil, err
	}
	allowedBases := make([]string, 0, len(browseRoots))
	for _, br := range browseRoots {
		if canon, cErr := workspace.Canonical(br.Path); cErr == nil && workspace.PeerAllowsRoot(canon, dataDir) {
			allowedBases = append(allowedBases, canon)
		}
	}
	resolved := make([]model.Root, 0, len(in.Roots))
	for idx, item := range in.Roots {
		raw := strings.TrimSpace(item.Path)
		nativePath := filepath.FromSlash(raw)
		if raw == "" || !filepath.IsAbs(nativePath) {
			return nil, &app.Error{Status: http.StatusBadRequest, Message: "Invalid directory selection"}
		}
		canon, cErr := workspace.Canonical(nativePath)
		if cErr != nil || !workspace.PeerAllowsRoot(canon, dataDir) {
			return nil, os.ErrPermission
		}
		allowed := false
		for _, base := range allowedBases {
			if workspace.Contains(base, canon) {
				allowed = true
				break
			}
		}
		if !allowed {
			return nil, os.ErrPermission
		}
		rid := strings.TrimSpace(item.ID)
		if rid == "" {
			if idx == 0 {
				rid = "root"
			} else {
				rid = p.NewID()
			}
		}
		resolved = append(resolved, model.Root{ID: rid, Path: canon})
	}
	primary := resolved[0].ID
	if in.PrimaryRootID != "" {
		for _, rt := range resolved {
			if rt.ID == in.PrimaryRootID {
				primary = rt.ID
				break
			}
		}
	}
	return a.SaveProject(ctx, model.Project{
		Name: strings.TrimSpace(in.Name),
		Scope: model.Scope{
			Roots:         resolved,
			PrimaryRootID: primary,
		},
	})
}

func (q *peerRequest) saveAgent(w http.ResponseWriter, r *http.Request) (any, error) {
	q.host.configMu.Lock()
	defer q.host.configMu.Unlock()
	ctx := r.Context()
	a := q.host.App
	policy, err := q.host.peerPolicy(ctx, q.actor)
	if err != nil || !policy.level.Allows(p.AccessAdmin) || policy.readOnly {
		return nil, os.ErrPermission
	}
	creating := r.Method == http.MethodPost
	var saved, next model.Agent
	if !creating {
		saved, err = q.adminExposedAgent(ctx, r.PathValue("id"))
		if err != nil {
			return nil, err
		}
		if r.Method == http.MethodPatch {
			next = saved
			if saved.Profile.BackgroundTopicModel != nil {
				target := *saved.Profile.BackgroundTopicModel
				next.Profile.BackgroundTopicModel = &target
			}
			if saved.Profile.SubagentModel != nil {
				sub := *saved.Profile.SubagentModel
				next.Profile.SubagentModel = &sub
			}
			next.Profile.Roots = slices.Clone(saved.Profile.Roots)
			next.Profile.Skills = slices.Clone(saved.Profile.Skills)
			next.Profile.DisabledSkills = slices.Clone(saved.Profile.DisabledSkills)
			next.Profile.MCPServers = slices.Clone(saved.Profile.MCPServers)
			next.Profile.Delegations = slices.Clone(saved.Profile.Delegations)
			next.Profile.ChangeActions = slices.Clone(saved.Profile.ChangeActions)
			next.Profile.WorktreeSetup = nil
			next.Profile.WorktreeSyncLocalEnv = nil
			if saved.Avatar != nil {
				av := *saved.Avatar
				if saved.Avatar.Source != nil {
					src := *saved.Avatar.Source
					av.Source = &src
				}
				next.Avatar = &av
			}
			next.UpdatedAt = ""
		}
	}
	if err := peerBody(w, r, &next); err != nil {
		return nil, err
	}
	if !creating {
		if next.UpdatedAt == "" || next.UpdatedAt != saved.UpdatedAt {
			return nil, &app.Error{Status: 409, Message: "Agent configuration changed"}
		}
		next.ID = saved.ID
		next.CreatedAt = saved.CreatedAt
	} else {
		next.ID = ""
		next.CreatedAt = ""
		next.UpdatedAt = ""
	}
	if next.Avatar != nil && next.Avatar.Kind == "" {
		next.Avatar = nil
	}
	dataDir, err := workspace.Canonical(a.Store.Dir)
	if err != nil {
		return nil, err
	}
	if err := q.validatePeerAgentScope(ctx, dataDir, creating, &saved, &next); err != nil {
		return nil, err
	}
	if err := q.validatePeerAgentSkills(ctx, &saved, &next); err != nil {
		return nil, err
	}
	if next.Profile.Speed != saved.Profile.Speed {
		next.Profile.Fast = next.Profile.Speed == "fast"
	}
	saved, err = a.SavePeerAgent(ctx, next, q.actor.scope)
	if err != nil {
		return nil, err
	}
	sanitizePeerAgent(&saved, p.AccessAdmin)
	saved.NodeID = a.Store.DeviceID
	return saved, nil
}

func (q *peerRequest) validatePeerAgentScope(ctx context.Context, dataDir string, creating bool, saved, next *model.Agent) error {
	a := q.host.App
	if next.Profile.ProjectID != "" {
		project, err := store.Get[model.Project](ctx, a.Store.DB, "SELECT data FROM projects WHERE id=?", next.Profile.ProjectID)
		if err != nil {
			return err
		}
		for _, root := range project.Roots {
			if !workspace.PeerAllowsRoot(root.Path, dataDir) {
				return os.ErrPermission
			}
		}
		primary := project.PrimaryRootID
		if next.Profile.PrimaryRootID != "" {
			for _, rt := range project.Roots {
				if rt.ID == next.Profile.PrimaryRootID {
					primary = rt.ID
					break
				}
			}
		}
		next.Profile.Scope = model.Scope{Roots: project.Roots, PrimaryRootID: primary}
	} else {
		if len(next.Profile.Roots) == 0 {
			return &app.Error{Status: 400, Message: "Select an existing project or an allowed directory"}
		}
		existingPaths := map[string]bool{}
		for _, existing := range saved.Profile.Roots {
			if canon, cErr := workspace.Canonical(existing.Path); cErr == nil && workspace.PeerAllowsRoot(canon, dataDir) {
				existingPaths[canon] = true
			}
		}
		browseRoots, err := q.host.browseRoots(ctx)
		if err != nil {
			return err
		}
		allowedBases := make([]string, 0, len(browseRoots))
		for _, br := range browseRoots {
			if canon, cErr := workspace.Canonical(br.Path); cErr == nil && workspace.PeerAllowsRoot(canon, dataDir) {
				allowedBases = append(allowedBases, canon)
			}
		}
		resolved := make([]model.Root, 0, len(next.Profile.Roots))
		for idx, item := range next.Profile.Roots {
			raw := strings.TrimSpace(item.Path)
			nativePath := filepath.FromSlash(raw)
			if raw == "" || !filepath.IsAbs(nativePath) {
				return &app.Error{Status: 400, Message: "Invalid directory selection"}
			}
			canon, cErr := workspace.Canonical(nativePath)
			if cErr != nil || !workspace.PeerAllowsRoot(canon, dataDir) {
				return os.ErrPermission
			}
			allowed := existingPaths[canon]
			if !allowed {
				for _, base := range allowedBases {
					if workspace.Contains(base, canon) {
						allowed = true
						break
					}
				}
			}
			if !allowed {
				return os.ErrPermission
			}
			rid := strings.TrimSpace(item.ID)
			if rid == "" {
				if idx == 0 {
					rid = "root"
				} else {
					rid = p.NewID()
				}
			}
			resolved = append(resolved, model.Root{ID: rid, Path: canon})
		}
		primary := resolved[0].ID
		if next.Profile.PrimaryRootID != "" {
			for _, rt := range resolved {
				if rt.ID == next.Profile.PrimaryRootID {
					primary = rt.ID
					break
				}
			}
		}
		next.Profile.Scope = model.Scope{Roots: resolved, PrimaryRootID: primary}
	}
	if !creating && slices.Equal(saved.Profile.Roots, next.Profile.Roots) {
		next.Profile.WorktreeSetup = saved.Profile.WorktreeSetup
		next.Profile.WorktreeSyncLocalEnv = saved.Profile.WorktreeSyncLocalEnv
	} else {
		next.Profile.WorktreeSetup = nil
		next.Profile.WorktreeSyncLocalEnv = nil
	}
	return nil
}

func (q *peerRequest) validatePeerAgentSkills(ctx context.Context, saved, next *model.Agent) error {
	if slices.Equal(saved.Profile.Skills, next.Profile.Skills) {
		return nil
	}
	existing := make(map[string]bool, len(saved.Profile.Skills))
	for _, s := range saved.Profile.Skills {
		existing[s] = true
	}
	skills, err := q.host.App.Skills(ctx)
	if err != nil {
		return err
	}
	available := make(map[string]bool, len(skills))
	for _, s := range skills {
		if s.Available {
			available[s.Path] = true
		}
	}
	if len(next.Profile.Roots) > 0 && next.Profile.Provider != "" {
		if sources, sErr := q.host.App.SkillSources(ctx, next.Profile.Scope, next.Profile.Provider); sErr == nil {
			for _, group := range sources {
				for _, s := range group.Skills {
					if s.Available {
						available[s.Path] = true
					}
				}
			}
		}
	}
	for _, path := range next.Profile.Skills {
		if !existing[path] && !available[path] {
			return &app.Error{Status: 400, Message: "Select an installed skill"}
		}
	}
	return nil
}

func (q *peerRequest) setMCPServerEnabled(w http.ResponseWriter, r *http.Request) (any, error) {
	if q.policy.readOnly {
		return nil, os.ErrPermission
	}
	var in struct {
		Enabled *bool `json:"enabled"`
	}
	if err := peerBody(w, r, &in); err != nil {
		return nil, err
	}
	if in.Enabled == nil {
		return nil, &app.Error{Status: http.StatusBadRequest, Message: "enabled is required"}
	}
	return q.host.App.SetMCPServerEnabled(r.Context(), r.PathValue("id"), *in.Enabled)
}

func (q *peerRequest) setMCPServerScope(w http.ResponseWriter, r *http.Request) (any, error) {
	if q.policy.readOnly {
		return nil, os.ErrPermission
	}
	var in struct {
		AgentScope string `json:"agentScope"`
	}
	if err := peerBody(w, r, &in); err != nil {
		return nil, err
	}
	return q.host.App.SetMCPServerAgentScope(r.Context(), r.PathValue("id"), in.AgentScope)
}

func (q *peerRequest) setMCPServerToolLoading(w http.ResponseWriter, r *http.Request) (any, error) {
	if q.policy.readOnly {
		return nil, os.ErrPermission
	}
	var in struct {
		ToolLoading string `json:"toolLoading"`
	}
	if err := peerBody(w, r, &in); err != nil {
		return nil, err
	}
	return q.host.App.SetMCPServerToolLoading(r.Context(), r.PathValue("id"), in.ToolLoading)
}

func (q *peerRequest) setMCPServerDisabledTools(w http.ResponseWriter, r *http.Request) (any, error) {
	if q.policy.readOnly {
		return nil, os.ErrPermission
	}
	var in struct {
		DisabledTools []string `json:"disabledTools"`
	}
	if err := peerBody(w, r, &in); err != nil {
		return nil, err
	}
	return q.host.App.SetMCPServerDisabledTools(r.Context(), r.PathValue("id"), in.DisabledTools)
}

func (q *peerRequest) probeMCPServer(_ http.ResponseWriter, r *http.Request) (any, error) {
	return q.host.App.ProbeMCPServer(r.Context(), r.PathValue("id"))
}

func (q *peerRequest) reconnectMCPServer(_ http.ResponseWriter, r *http.Request) (any, error) {
	if q.policy.readOnly {
		return nil, os.ErrPermission
	}
	return q.host.App.ReconnectMCPServer(r.Context(), r.PathValue("id"))
}

func (q *peerRequest) logoutMCPOAuth(_ http.ResponseWriter, r *http.Request) (any, error) {
	if q.policy.readOnly {
		return nil, os.ErrPermission
	}
	return q.host.App.LogoutMCPOAuth(r.Context(), r.PathValue("id"))
}
