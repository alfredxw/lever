package app

import (
	"context"
	"errors"
	"io/fs"
	"iter"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"lever/internal/model"
	"lever/internal/provider"
	"lever/internal/store"
	"lever/internal/workspace"
)

type skillDirectory struct {
	path                                string
	root                                model.Root
	managed, subscription, claudeNative bool
	packageOnly, runtimeNative          bool
	providers                           []string
	removed                             removedSkillPaths
}

func (a *App) skillDirectoriesForScope(ctx context.Context, q store.Queryer, scope model.Scope, config model.Provider) ([]skillDirectory, error) {
	managed, err := a.skillsDir()
	if err != nil {
		return nil, err
	}
	owned := []skillDirectory{{path: managed, managed: true}}
	ids, err := store.List[string](ctx, q, "SELECT json_quote(id) FROM skill_subscriptions ORDER BY id")
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		dir, err := a.skillSubscriptionDir(id)
		if err != nil {
			return nil, err
		}
		owned = append(owned, skillDirectory{path: dir, subscription: true})
	}
	dirs, err := a.collectSkillDirectories(ctx, scope, owned, config)
	if err != nil {
		return nil, err
	}
	removed, err := loadRemovedSkillPaths(ctx, q)
	if err != nil {
		return nil, err
	}
	for i := range dirs {
		dirs[i].removed = removed
	}
	return dirs, nil
}

// Scope contributes its configured directories. Only Skill collection
// directories are searched, regardless of the size of the workspace.
func (a *App) collectSkillDirectories(ctx context.Context, scope model.Scope, owned []skillDirectory, configs ...model.Provider) ([]skillDirectory, error) {
	var sources []skillDirectory
	index := map[string]int{}
	add := func(dir skillDirectory) {
		if dir.path == "" {
			return
		}
		path, err := workspace.Canonical(dir.path)
		if err != nil || (dir.subscription && path != dir.path) {
			return
		}
		if i, ok := index[path]; ok {
			sources[i].claudeNative = sources[i].claudeNative || dir.claudeNative
			sources[i].runtimeNative = sources[i].runtimeNative || dir.runtimeNative
			sources[i].packageOnly = sources[i].packageOnly && dir.packageOnly
			return
		}
		index[path] = len(sources)
		dir.path = path
		sources = append(sources, dir)
	}
	for _, dir := range owned {
		add(dir)
	}
	if home, err := os.UserHomeDir(); err == nil {
		add(skillDirectory{path: filepath.Join(home, ".agents", "skills")})
	}
	collections := []string{".agents/skills", ".codex/skills", ".claude/skills", "skills"}
	agyManifests := map[string]bool{}
	nativeCollections := map[string]bool{}
	addNative := func(dir skillDirectory) { dir.runtimeNative = true; add(dir) }
	for _, config := range configs {
		add(skillDirectory{path: provider.UserSkillDirectory(config, "codex")})
		add(skillDirectory{path: provider.UserSkillDirectory(config, "claude"), claudeNative: true})
		userDirs, projectDir, manifest := provider.SkillReferenceDirectories(config, workspace.CWD(scope), a.Store.Dir)
		for _, path := range userDirs {
			addNative(skillDirectory{path: path})
		}
		if projectDir == ".trae/skills" || config.Type == "antigravity" {
			nativeCollections[projectDir], nativeCollections[".agents/skills"] = true, true
		}
		if projectDir == ".trae/skills" {
			if home, err := os.UserHomeDir(); err == nil {
				addNative(skillDirectory{path: filepath.Join(home, ".agents", "skills")})
			}
		}
		if projectDir != "" && !slices.Contains(collections, projectDir) {
			collections = append(collections, projectDir)
		}
		if manifest != "" && !agyManifests[manifest] {
			agyManifests[manifest] = true
			real, err := filepath.EvalSymlinks(manifest)
			if err != nil {
				continue
			}
			var boundary model.Root
			for _, root := range scope.Roots {
				if root.Path != "" && (workspace.Contains(root.Path, manifest) || workspace.Contains(root.Path, real)) {
					boundary = root
					break
				}
			}
			if err := addManifestSkills(ctx, manifest, filepath.Dir(manifest), boundary, addNative); err != nil {
				return nil, err
			}
		}
	}
	for _, root := range scope.Roots {
		if strings.TrimSpace(root.Path) == "" {
			continue
		}
		path, err := workspace.Canonical(root.Path)
		if err != nil {
			continue
		}
		root.Path = path
		for _, relative := range collections {
			add(skillDirectory{path: filepath.Join(path, relative), root: root, claudeNative: relative == ".claude/skills", runtimeNative: nativeCollections[relative] && (root.ID == scope.PrimaryRootID || len(agyManifests) > 0)})
		}
		if len(agyManifests) != 0 {
			add(skillDirectory{path: filepath.Join(path, ".gemini", "skills"), root: root})
			for _, dir := range []string{".agents", ".agent"} {
				if err := addManifestSkills(ctx, filepath.Join(path, dir, "skills.json"), path, root, addNative); err != nil {
					return nil, err
				}
			}
		}
	}
	return sources, nil
}

func (s skillDirectory) packages(ctx context.Context) iter.Seq[string] {
	return func(yield func(string) bool) {
		if s.packageOnly {
			if ctx.Err() == nil && !s.removed[s.path] && skillDirectoryAvailable(s.path) {
				yield(s.path)
			}
			return
		}
		for _, dir := range walkSkillPackages(ctx, s.path, s.removed) {
			if !yield(dir) {
				return
			}
		}
	}
}

func (s skillDirectory) scan(ctx context.Context, idx *skillIndex) []model.Skill {
	skills := []model.Skill{}
	seen := map[string]bool{}
	for dir := range s.packages(ctx) {
		if seen[dir] {
			continue
		}
		seen[dir] = true
		skill := skillAt(dir, s.managed && filepath.Dir(dir) == s.path)
		skill.Available = skillDirectoryAvailable(skill.Path)
		if skill.Available {
			skill = applySkillDoc(skill, readSkillDoc(skill.Path, idx))
			skill.FileCount = countSkillFiles(skill.Path)
		}
		skills = append(skills, skill)
	}
	return skills
}

func (a *App) skillReferencePaths(ctx context.Context, q store.Queryer, scope model.Scope, config model.Provider) (map[string]bool, error) {
	dirs, err := a.skillDirectoriesForScope(ctx, q, scope, config)
	if err != nil {
		return nil, err
	}
	paths := map[string]bool{}
	for _, dir := range dirs {
		for path := range dir.packages(ctx) {
			paths[path] = true
		}
	}
	return paths, ctx.Err()
}

func (a *App) runtimeNativeSkillNames(ctx context.Context, cwd string, config model.Provider) []string {
	if !provider.ConfiguredCapabilities(config).SkillContext {
		return nil
	}
	var scope model.Scope
	if config.Type != "antigravity" && cwd != "" {
		scope = model.Scope{Roots: []model.Root{{ID: "root", Path: cwd}}, PrimaryRootID: "root"}
	}
	dirs, err := a.collectSkillDirectories(ctx, scope, nil, config)
	if err != nil {
		return nil
	}
	var names []string
	seen := map[string]bool{}
	for _, dir := range dirs {
		if !dir.runtimeNative {
			continue
		}
		for path := range dir.packages(ctx) {
			if config.Type == "antigravity" && !dir.packageOnly && filepath.Dir(path) != dir.path {
				continue
			}
			skill := withSkillMetadata(skillAt(path, false))
			if skill.Name != "" && !seen[skill.Name] {
				seen[skill.Name] = true
				names = append(names, skill.Name)
			}
		}
	}
	return names
}

func (a *App) SkillSources(ctx context.Context, scope model.Scope, runtime string) ([]model.SkillSource, error) {
	config, err := configuredProvider(ctx, a.Store.DB, runtime)
	if err != nil {
		return nil, err
	}
	return a.skillSources(ctx, a.Store.DB, scope, config)
}

func (a *App) skillSources(ctx context.Context, q store.Queryer, scope model.Scope, config model.Provider) ([]model.SkillSource, error) {
	results := []model.SkillSource{}
	if !provider.ConfiguredCapabilities(config).Skills {
		return results, nil
	}
	dirs, err := a.skillDirectoriesForScope(ctx, q, scope, config)
	if err != nil {
		return nil, err
	}
	for _, dir := range dirs {
		results = append(results, model.SkillSource{Path: dir.path, ScopeRootID: dir.root.ID, Skills: dir.scan(ctx, a.skillIdx())})
	}
	return results, ctx.Err()
}

func skillDirPriority(dir skillDirectory) int {
	switch {
	case dir.root.ID != "":
		return 0 // Project/Scope overrides all
	case dir.managed:
		return 2
	case dir.subscription:
		return 3
	default:
		return 4 // User/Global
	}
}

func (a *App) prepareSkillPlan(ctx context.Context, scope model.Scope, profile model.Profile, config model.Provider, assets string, builtinScope builtinSkillScope) (provider.SkillPlan, func(), error) {
	plan := provider.SkillPlan{Assets: assets, Disabled: slices.Clone(profile.DisabledSkills)}
	if config.Type == "pi" {
		plan.EnabledPaths = []string{}
	}
	cleanup := func() {}
	if err := os.MkdirAll(assets, 0700); err != nil {
		return plan, cleanup, err
	}
	caps := provider.ConfiguredCapabilities(config)
	if !caps.Skills {
		return plan, cleanup, nil
	}
	dirs, err := a.skillDirectoriesForScope(ctx, a.Store.ReadDB(), scope, config)
	if err != nil {
		return plan, cleanup, err
	}
	// Native name selectors use the spelling the runtime sees. Include the
	// directory name too, since older skills can omit the name in frontmatter.
	// Path-scoped rules ("path:<dir>") only populate DisabledPaths so same-name
	// overrides in higher-priority scopes remain active.
	disabled := append([]string{}, profile.DisabledSkills...)
	var disabledPaths []string
	discovered := map[string]bool{}
	var allDiscoveredDirs []string
	type prioritizedCatalogEntry struct {
		priority int
		entry    skillCatalogEntry
	}
	catalogByName := map[string]prioritizedCatalogEntry{}
	addCatalog := func(priority int, entry skillCatalogEntry) {
		key := strings.ToLower(entry.Name)
		if key == "" {
			key = entry.Path
		}
		if existing, ok := catalogByName[key]; !ok || priority < existing.priority {
			catalogByName[key] = prioritizedCatalogEntry{priority: priority, entry: entry}
		}
	}
	filter := func(skill model.Skill) bool {
		base := filepath.Base(skill.Path)
		if !model.SkillMatchesDisabled(profile.DisabledSkills, skill.Name, base, skill.Path) {
			return false
		}
		nameDisabled := model.SkillDisabled(profile.DisabledSkills, skill.Name) || model.SkillDisabled(profile.DisabledSkills, base)
		if nameDisabled {
			for _, name := range []string{skill.Name, base} {
				if name != "" && !strings.ContainsAny(name, "\x00\r\n") && !slices.Contains(disabled, name) {
					disabled = append(disabled, name)
				}
			}
		} else {
			entryPath := filepath.Join(skill.Path, model.SkillEntry)
			if !slices.Contains(disabledPaths, entryPath) {
				disabledPaths = append(disabledPaths, entryPath)
			}
		}
		return true
	}
	for _, dir := range dirs {
		plan.Roots = append(plan.Roots, dir.path)
		prio := skillDirPriority(dir)
		for path := range dir.packages(ctx) {
			if discovered[path] {
				continue
			}
			discovered[path] = true
			allDiscoveredDirs = append(allDiscoveredDirs, path)
			skill := a.withSkillMetadataCached(skillAt(path, false))
			native := dir.runtimeNative && (config.Type != "antigravity" || dir.packageOnly || filepath.Dir(path) == dir.path)
			advertised := native || (config.Type == "antigravity" && filepath.Base(filepath.Dir(dir.path)) == ".gemini" && filepath.Dir(path) == dir.path)
			if caps.SkillContext && advertised && skill.Name != "" && !slices.Contains(plan.NativeSkills, skill.Name) {
				plan.NativeSkills = append(plan.NativeSkills, skill.Name)
			}
			if !filter(skill) {
				if config.Type == "pi" {
					plan.EnabledPaths = append(plan.EnabledPaths, filepath.Join(path, model.SkillEntry))
				}
				if caps.SkillContext && !native && !skill.DisableModelInvocation {
					addCatalog(prio, skillCatalogEntry{skill.Name, skill.Description, filepath.Join(path, model.SkillEntry)})
				}
			}
		}
	}
	type bundledSource struct {
		path    string
		builtin bool
	}
	bundledSources := make([]bundledSource, 0, len(profile.Skills)+len(builtinSkillNames))
	for _, path := range profile.Skills {
		bundledSources = append(bundledSources, bundledSource{path: path})
	}
	if builtinScope != builtinSkillsNone {
		if builtinPaths, bErr := a.ensureBuiltinSkillPaths(builtinScope); bErr == nil {
			for _, path := range builtinPaths {
				bundledSources = append(bundledSources, bundledSource{path: path, builtin: true})
			}
		}
		if builtinScope == builtinSkillsFull {
			if pluginPaths, pErr := a.ensurePluginSkillPaths(ctx); pErr == nil {
				for _, path := range pluginPaths {
					bundledSources = append(bundledSources, bundledSource{path: path, builtin: true})
				}
			}
		}
	}
	bundledBase := map[string]bool{}
	for _, src := range bundledSources {
		path := src.path
		base := filepath.Base(path)
		skill := a.withSkillMetadataCached(skillAt(path, false))
		if filter(skill) || discovered[path] || bundledBase[base] {
			continue
		}
		discovered[path] = true
		bundledBase[base] = true
		plan.Bundled = append(plan.Bundled, path)
		if config.Type == "pi" {
			plan.EnabledPaths = append(plan.EnabledPaths, filepath.Join(assets, "skills", base, model.SkillEntry))
		}
		if caps.SkillContext {
			if config.Type == "antigravity" && skill.Name != "" && !slices.Contains(plan.NativeSkills, skill.Name) {
				plan.NativeSkills = append(plan.NativeSkills, skill.Name)
			}
			// Antigravity natively discovers skills listed in .agents/skills.json
			// without appending inline supplemental skill text to the user prompt.
			if (config.Type != "antigravity" || !src.builtin) && !skill.DisableModelInvocation {
				prio := 1 // Attached skill
				if src.builtin {
					prio = 5
				}
				addCatalog(prio, skillCatalogEntry{skill.Name, skill.Description, filepath.Join(skillContextDirectory(assets), "skills", base, model.SkillEntry)})
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return plan, cleanup, err
	}
	plan.Disabled = disabled
	plan.DisabledPaths = disabledPaths
	if plan.EnabledPaths != nil {
		slices.Sort(plan.EnabledPaths)
	}
	plan.Fingerprint = skillSnapshotFingerprint(allDiscoveredDirs, plan.Bundled, disabled)
	if caps.SkillContext {
		var catalog []skillCatalogEntry
		for _, item := range catalogByName {
			catalog = append(catalog, item.entry)
		}
		err = prepareSkillContext(&plan, catalog, config.Type == "antigravity")
		return plan, cleanup, err
	}
	changed, err := prepareSkills(assets, plan.Bundled)
	if err != nil {
		return plan, cleanup, err
	}
	if changed {
		plan.Changed = true
	}
	if config.Type != "claude" {
		return plan, cleanup, ctx.Err()
	}
	var shared []skillDirectory
	for _, dir := range dirs {
		if !dir.claudeNative {
			shared = append(shared, dir)
		}
	}
	stage := filepath.Join(assets, "scope-skills")
	if len(shared) == 0 {
		_ = os.RemoveAll(stage)
		return plan, cleanup, ctx.Err()
	}
	if err := os.MkdirAll(stage, 0700); err != nil {
		return plan, cleanup, err
	}
	keep := make(map[string]bool, len(shared))
	for _, dir := range shared {
		name := "lever-" + hash(dir.path)[:12]
		keep[name] = true
		addDir := filepath.Join(stage, name)
		if err := syncClaudeSkillRoot(dir.path, addDir); err != nil {
			return plan, cleanup, err
		}
		plan.ClaudeDirectories = append(plan.ClaudeDirectories, addDir)
	}
	if entries, err := os.ReadDir(stage); err == nil {
		for _, entry := range entries {
			if !keep[entry.Name()] {
				_ = os.RemoveAll(filepath.Join(stage, entry.Name()))
			}
		}
	}
	return plan, cleanup, ctx.Err()
}

const claudeSyncSigFile = ".lever-sync-sig"

func syncClaudeSkillRoot(source, dir string) error {
	target := filepath.Join(dir, ".claude", "skills")
	if link, err := os.Readlink(target); err == nil && link == source {
		return nil
	}
	// When symlink creation fell back to a copy (e.g. Windows without developer
	// mode), compare the directory stat signature to avoid full re-copies on
	// every turn.
	sigPath := filepath.Join(dir, claudeSyncSigFile)
	if existingSig, err := os.ReadFile(sigPath); err == nil && len(existingSig) > 0 {
		if curSig, sigErr := skillDirStatSignature(source); sigErr == nil && string(existingSig) == source+"\n"+curSig {
			if info, statErr := os.Stat(target); statErr == nil && info.IsDir() {
				return nil
			}
		}
	}
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	return mountClaudeSkillRoot(source, dir)
}

func mountClaudeSkillRoot(source, dir string) error {
	config := filepath.Join(dir, ".claude")
	if err := os.MkdirAll(config, 0700); err != nil {
		return err
	}
	target := filepath.Join(config, "skills")
	if err := os.Symlink(source, target); err == nil {
		return nil
	} else if !errors.Is(err, fs.ErrPermission) {
		// Some systems report lack of symlink support as a platform error.
		if _, statErr := os.Lstat(target); !errors.Is(statErr, os.ErrNotExist) {
			return err
		}
	}
	root, err := os.OpenRoot(source)
	if err != nil {
		return err
	}
	defer root.Close()
	if err := os.CopyFS(target, root.FS()); err != nil {
		return err
	}
	if sig, err := skillDirStatSignature(source); err == nil {
		_ = os.WriteFile(filepath.Join(dir, claudeSyncSigFile), []byte(source+"\n"+sig), 0600)
	}
	return nil
}
