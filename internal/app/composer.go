package app

import (
	"cmp"
	"context"
	"os"
	"path/filepath"
	"slices"
	"time"

	"lever/internal/model"
	"lever/internal/provider"
	"lever/internal/store"
	"lever/internal/workspace"
)

func (a *App) resolveSuggestionContext(ctx context.Context, chatID, agentID, sessionID, copyID, runtime string) (model.Agent, model.Scope, model.Provider, error) {
	if chatID != "" {
		chat, err := store.Get[model.Chat](ctx, a.Store.ReadDB(), "SELECT data FROM chats WHERE id=?", chatID)
		if err != nil {
			return model.Agent{}, model.Scope{}, model.Provider{}, err
		}
		agentID = chat.AgentID
	}
	agent, err := store.Get[model.Agent](ctx, a.Store.ReadDB(), "SELECT data FROM agents WHERE id=?", agentID)
	if err != nil {
		return model.Agent{}, model.Scope{}, model.Provider{}, err
	}
	scope := agent.Profile.Scope
	if sessionID != "" {
		session, err := store.Get[model.Session](ctx, a.Store.ReadDB(), "SELECT data FROM sessions WHERE id=?", sessionID)
		if err != nil {
			return model.Agent{}, model.Scope{}, model.Provider{}, err
		}
		if session.ChatID != chatID {
			return model.Agent{}, model.Scope{}, model.Provider{}, invalid("Session must belong to this Chat")
		}
		scope = session.Scope
	} else if copyID != "" {
		copy, err := a.selectGroup(ctx, a.Store.ReadDB(), agent, copyID)
		if err != nil {
			return model.Agent{}, model.Scope{}, model.Provider{}, err
		}
		scope = copy.Scope
	}
	config, err := configuredProvider(ctx, a.Store.ReadDB(), runtime)
	if err != nil {
		return model.Agent{}, model.Scope{}, model.Provider{}, err
	}
	return agent, scope, config, nil
}

// FastSkillSuggestions resolves available skills and already-cached slash
// commands directly from the Host SkillIndex without spawning any provider CLI.
func (a *App) FastSkillSuggestions(ctx context.Context, chatID, agentID, sessionID, copyID, kind, runtime string) ([]model.Reference, error) {
	if kind != "skill" && kind != "slash" {
		return nil, invalid("Unsupported suggestions")
	}
	agent, scope, config, err := a.resolveSuggestionContext(ctx, chatID, agentID, sessionID, copyID, runtime)
	if err != nil {
		return nil, err
	}
	return a.fastSkillSuggestionsFor(ctx, scope, config, agent.Profile, kind)
}

func (a *App) fastSkillSuggestionsFor(ctx context.Context, scope model.Scope, config model.Provider, profile model.Profile, kind string) ([]model.Reference, error) {
	refs, err := a.directorySkillReferences(ctx, scope, config, profile)
	if err != nil {
		return nil, err
	}
	if kind == "slash" {
		refs = append(refs, a.cachedCatalogCommandRefs(config, workspace.CWD(scope))...)
	}
	return dedupeSuggestionRefs(refs, kind), nil
}

func (a *App) cachedCatalogCommands(key catalogKey) []model.NativeCommand {
	a.mu.Lock()
	defer a.mu.Unlock()
	entry := a.catalogs[key]
	if entry == nil && key.cwd != "" {
		key.cwd = ""
		entry = a.catalogs[key]
	}
	// Initial discovery installs a loading entry before it has a catalog.
	if entry == nil || entry.value == nil {
		return nil
	}
	return slices.Clone(entry.value.Commands)
}

func (a *App) cachedCatalogCommandRefs(config model.Provider, cwd string) []model.Reference {
	cmds := a.cachedCatalogCommands(catalogKey{config.ID, provider.ConfigurationDirectory(config), cwd})
	if len(cmds) == 0 {
		return nil
	}
	refs := make([]model.Reference, 0, len(cmds))
	for _, cmd := range cmds {
		if cmd.Name == "" {
			continue
		}
		refs = append(refs, model.Reference{
			Kind:         "command",
			Provider:     config.ID,
			Name:         cmd.Name,
			Description:  cmd.Description,
			ArgumentHint: cmd.ArgumentHint,
		})
	}
	return refs
}

func dedupeSuggestionRefs(skills []model.Reference, kind string) []model.Reference {
	seen := map[string]bool{}
	out := make([]model.Reference, 0, len(skills))
	for _, item := range skills {
		if kind == "skill" && item.Kind != "skill" {
			continue
		}
		key := item.Path
		if key == "" {
			key = item.Kind + ":" + item.Name
		}
		if !seen[key] {
			seen[key] = true
			out = append(out, item)
		}
	}
	return out
}

// Suggestions use current Agent skills and the conversation's working scope.
func (a *App) Suggestions(ctx context.Context, chatID, agentID, sessionID, copyID, kind, runtime, query string) ([]model.Reference, error) {
	if kind == "file" {
		if chatID != "" {
			chat, err := store.Get[model.Chat](ctx, a.Store.ReadDB(), "SELECT data FROM chats WHERE id=?", chatID)
			if err != nil {
				return nil, err
			}
			agentID = chat.AgentID
		}
		agent, err := store.Get[model.Agent](ctx, a.Store.ReadDB(), "SELECT data FROM agents WHERE id=?", agentID)
		if err != nil {
			return nil, err
		}
		scope := agent.Profile.Scope
		if sessionID != "" {
			session, err := store.Get[model.Session](ctx, a.Store.ReadDB(), "SELECT data FROM sessions WHERE id=?", sessionID)
			if err != nil {
				return nil, err
			}
			if session.ChatID != chatID {
				return nil, invalid("Session must belong to this Chat")
			}
			scope = session.Scope
		} else if copyID != "" {
			copy, err := a.selectGroup(ctx, a.Store.ReadDB(), agent, copyID)
			if err != nil {
				return nil, err
			}
			scope = copy.Scope
		}
		return workspace.Search(ctx, scope, query)
	}
	if kind != "skill" && kind != "slash" {
		return nil, invalid("Unsupported suggestions")
	}
	agent, scope, config, err := a.resolveSuggestionContext(ctx, chatID, agentID, sessionID, copyID, runtime)
	if err != nil {
		return nil, err
	}
	// Non-native-skill runtimes and Pi serve skills directly from Host SkillIndex
	// plus cached catalog commands without spawning any subprocess.
	if !provider.Capabilities(config.Type).Skills || config.Type == "pi" {
		return a.fastSkillSuggestionsFor(ctx, scope, config, agent.Profile, kind)
	}

	dirs, err := a.skillDirectoriesForScope(ctx, a.Store.ReadDB(), scope, config)
	if err != nil {
		return nil, err
	}
	var allDirs []string
	for _, d := range dirs {
		for p := range d.packages(ctx) {
			allDirs = append(allDirs, p)
		}
	}
	fp := skillSnapshotFingerprint(allDirs, agent.Profile.Skills, agent.Profile.DisabledSkills)
	cacheKey := hash([]any{
		config.ID,
		config.Type,
		provider.ConfigurationDirectory(config),
		config.Command,
		config.Args,
		workspace.CWD(scope),
		scope.Roots,
		agent.Profile.Skills,
		agent.Profile.DisabledSkills,
		fp,
	})
	idx := a.skillIdx()
	if cached, ok := idx.getSuggestions(cacheKey); ok {
		return dedupeSuggestionRefs(cached, kind), nil
	}

	// Deduplicate concurrent suggestion probes for the same runtime/scope snapshot.
	ch := idx.suggestGroup.DoChan(cacheKey, func() (any, error) {
		baseCtx := a.ctx
		if baseCtx == nil {
			baseCtx = context.Background()
		}
		probeCtx, cancel := context.WithTimeout(baseCtx, 15*time.Second)
		defer cancel()
		assets, err := os.MkdirTemp("", "lever-skills-")
		if err != nil {
			return nil, err
		}
		defer os.RemoveAll(assets)
		assets, err = filepath.EvalSymlinks(assets)
		if err != nil {
			return nil, err
		}
		plan, cleanup, err := a.prepareSkillPlan(probeCtx, scope, agent.Profile, config, assets, builtinSkillsNone)
		defer cleanup()
		if err != nil {
			return nil, err
		}
		skills, err := provider.Skills(probeCtx, config, scope, plan)
		if err != nil {
			return nil, err
		}
		for i := range skills {
			for _, source := range plan.Bundled {
				if skills[i].Path == filepath.Join(assets, "skills", filepath.Base(source), model.SkillEntry) {
					skills[i].Path = filepath.Join(source, model.SkillEntry)
				}
			}
		}
		idx.setSuggestions(cacheKey, skills)
		return skills, nil
	})
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case res := <-ch:
		if res.Err != nil {
			return nil, res.Err
		}
		skills, _ := res.Val.([]model.Reference)
		return dedupeSuggestionRefs(skills, kind), nil
	}
}

func (a *App) directorySkillReferences(ctx context.Context, scope model.Scope, config model.Provider, profile model.Profile) ([]model.Reference, error) {
	paths, err := a.skillReferencePaths(ctx, a.Store.ReadDB(), scope, config)
	if err != nil {
		return nil, err
	}
	for _, path := range profile.Skills {
		paths[path] = true
	}
	refs := []model.Reference{}
	for path := range paths {
		skill := a.describeSkillCached(skillAt(path, false))
		ref := model.Reference{Kind: "skill", Provider: config.ID, Name: skill.Name, Path: filepath.Join(path, model.SkillEntry), Description: skill.Description}
		if skill.Available && !skillReferenceDisabled(ref, profile.DisabledSkills) {
			refs = append(refs, ref)
		}
	}
	slices.SortFunc(refs, func(a, b model.Reference) int {
		return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.Path, b.Path))
	})
	return refs, ctx.Err()
}
