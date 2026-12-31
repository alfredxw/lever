package app

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"lever/internal/model"
	"lever/internal/store"
	"lever/internal/workspace"
)

func expandHostFilePath(raw string) (string, bool) {
	if raw == "" || len(raw) > 4096 || strings.ContainsRune(raw, 0) {
		return "", false
	}
	if isNetworkHostPath(raw) {
		return "", false
	}
	path := raw
	if path == "~" || strings.HasPrefix(path, "~/") || strings.HasPrefix(path, `~\`) {
		home, err := os.UserHomeDir()
		if err != nil || !filepath.IsAbs(home) {
			return "", false
		}
		if path == "~" {
			path = home
		} else {
			path = filepath.Join(home, filepath.FromSlash(strings.ReplaceAll(path[2:], "\\", "/")))
		}
	} else {
		path = filepath.FromSlash(path)
	}
	if !filepath.IsAbs(path) || isNetworkHostPath(path) {
		return "", false
	}
	return path, true
}

// ResolveHostFile validates and canonicalizes an absolute or home-relative host
// file path for read-only preview. Lever's own internal state/secret files and
// dangerous host paths are rejected as not found.
func (a *App) ResolveHostFile(raw string) (string, error) {
	path, ok := expandHostFilePath(raw)
	if !ok {
		return "", os.ErrNotExist
	}
	canonical, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", err
	}
	canonical, err = filepath.Abs(canonical)
	if err != nil || isNetworkHostPath(canonical) {
		return "", os.ErrNotExist
	}
	if a.IsBlockedHostPath(canonical) {
		return "", os.ErrNotExist
	}
	return canonical, nil
}

// ResolvePeerHostFile validates and canonicalizes a host path for read-only
// remote peer preview, applying both local host blocks and remote sensitive-path
// and provider-credential blocks. Blocked paths return os.ErrNotExist.
func (a *App) ResolvePeerHostFile(ctx context.Context, raw string) (string, error) {
	expanded, ok := expandHostFilePath(raw)
	cleaned := filepath.Clean(expanded)
	if !ok || !workspace.PeerHostPathAllowed(cleaned) || a.isBlockedAgentCredential(ctx, cleaned) {
		return "", os.ErrNotExist
	}
	canonical, err := a.ResolveHostFile(raw)
	if err != nil {
		return "", err
	}
	if a.IsBlockedPeerHostPath(ctx, canonical) {
		return "", os.ErrNotExist
	}
	return canonical, nil
}

// IsBlockedPeerHostPath reports whether canonical must not be read or listed by
// a remote peer.
func (a *App) IsBlockedPeerHostPath(ctx context.Context, canonical string) bool {
	return a.IsBlockedHostPath(canonical) ||
		!workspace.PeerHostPathAllowed(canonical) ||
		a.isBlockedAgentCredential(ctx, canonical)
}

func isNetworkHostPath(path string) bool {
	return strings.HasPrefix(path, "//") || strings.HasPrefix(path, `\\`)
}

// IsBlockedHostPath reports whether canonical points to a host or Lever-internal
// location that must never be listed or previewed.
func (a *App) IsBlockedHostPath(canonical string) bool {
	if runtime.GOOS != "windows" {
		for _, blocked := range []string{"/dev/fd", "/proc/self/fd"} {
			if _, ok := hostPathWithin(blocked, canonical); ok {
				return true
			}
		}
	}
	if a.Store == nil || a.Store.Dir == "" {
		return false
	}
	storeDir, err := filepath.EvalSymlinks(a.Store.Dir)
	if err != nil {
		storeDir, err = filepath.Abs(a.Store.Dir)
		if err != nil {
			return true
		}
	}
	rel, ok := hostPathWithin(storeDir, canonical)
	if !ok {
		return false
	}
	return !isAllowedStoreArtifactPath(rel)
}

func hostPathWithin(root, target string) (string, bool) {
	if runtime.GOOS == "windows" {
		rel, err := filepath.Rel(strings.ToLower(root), strings.ToLower(target))
		if err != nil || (rel != "." && !filepath.IsLocal(rel)) {
			return "", false
		}
		// Recover original casing for relative path segments.
		orig, err := filepath.Rel(root, target)
		if err == nil && (orig == "." || filepath.IsLocal(orig)) {
			return filepath.ToSlash(orig), true
		}
		return filepath.ToSlash(rel), true
	}
	rel, err := filepath.Rel(root, target)
	if err != nil || (rel != "." && !filepath.IsLocal(rel)) {
		return "", false
	}
	return filepath.ToSlash(rel), true
}

// Inside Lever's own Store.Dir, deny by default so lever.db, channel/automation
// secrets, session MCP relays, and provider credentials/API keys are never exposed.
// Allow only explicit user note and managed provider artifact subtrees.
func isAllowedStoreArtifactPath(rel string) bool {
	if rel == "" || rel == "." {
		return false
	}
	parts := strings.Split(rel, "/")
	switch {
	case len(parts) >= 2 && parts[0] == "notes":
		return true
	case len(parts) >= 6 && parts[0] == "providers" && parts[1] == "antigravity" && parts[2] != "" && (parts[3] == "antigravity-acp" || parts[3] == "antigravity-cli") && parts[4] == "brain" && parts[5] != "":
		return true
	case len(parts) >= 5 && parts[0] == "providers" && parts[1] == "codex" && parts[2] != "" && (parts[3] == "visualizations" || parts[3] == "generated_images"):
		return true
	case len(parts) == 5 && parts[0] == "sessions" && parts[1] != "" && parts[2] == "generated-images" && parts[3] != "" && parts[4] != "":
		return true
	default:
		return false
	}
}

var (
	homeClaudeSecretFiles = []string{".claude.json", ".claude-custom-oauth.json"}
	claudeSecretFiles     = []string{".credentials.json", "settings.json", "settings.local.json"}
	codexSecretFiles      = []string{"auth.json"}
	antigravitySecretFile = []string{"antigravity-oauth-token", "settings.json"}
)

func (a *App) isBlockedAgentCredential(ctx context.Context, canonical string) bool {
	base := strings.ToLower(filepath.Base(canonical))
	isHomeClaude := slices.Contains(homeClaudeSecretFiles, base)
	isClaude := slices.Contains(claudeSecretFiles, base)
	isCodex := slices.Contains(codexSecretFiles, base)
	isAntigravity := slices.Contains(antigravitySecretFile, base)
	if !isHomeClaude && !isClaude && !isCodex && !isAntigravity {
		return false
	}
	dir := foldHostDir(filepath.Dir(canonical))
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		home = ""
	}
	if isHomeClaude && home != "" && matchesHostDir(dir, []string{home}) {
		return true
	}
	claudeDirs, codexDirs, agyDirs, err := a.knownAgentConfigDirs(ctx, home)
	if err != nil {
		return true
	}
	return (isClaude && matchesHostDir(dir, claudeDirs)) ||
		(isCodex && matchesHostDir(dir, codexDirs)) ||
		(isAntigravity && matchesHostDir(dir, agyDirs))
}

func (a *App) knownAgentConfigDirs(ctx context.Context, home string) (claude, codex, agy []string, err error) {
	add := func(list *[]string, raw string) {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			return
		}
		expanded, ok := expandHostFilePath(raw)
		if !ok {
			return
		}
		cleaned := filepath.Clean(expanded)
		if !slices.Contains(*list, cleaned) {
			*list = append(*list, cleaned)
		}
	}
	addGemini := func(raw string) {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			return
		}
		add(&agy, filepath.Join(raw, "antigravity-cli"))
		add(&agy, filepath.Join(raw, "antigravity-acp"))
	}
	if home != "" {
		add(&claude, filepath.Join(home, ".claude"))
		add(&codex, filepath.Join(home, ".codex"))
		addGemini(filepath.Join(home, ".gemini"))
	}
	add(&claude, os.Getenv("CLAUDE_CONFIG_DIR"))
	add(&codex, os.Getenv("CODEX_HOME"))
	add(&agy, os.Getenv("ANTIGRAVITY_CLI_CONFIG_DIR"))
	addGemini(os.Getenv("GEMINI_HOME"))

	if a != nil && a.Store != nil && a.Store.ReadDB() != nil {
		if ctx == nil {
			ctx = context.Background()
		}
		providers, qerr := store.List[model.Provider](ctx, a.Store.ReadDB(), "SELECT data FROM providers")
		if qerr != nil {
			return nil, nil, nil, qerr
		}
		for _, cfg := range providers {
			switch cfg.Type {
			case "claude":
				add(&claude, cfg.ConfigDir)
				add(&claude, cfg.Env["CLAUDE_CONFIG_DIR"])
			case "codex":
				add(&codex, cfg.ConfigDir)
				add(&codex, cfg.Env["CODEX_HOME"])
			case "antigravity":
				add(&agy, cfg.ConfigDir)
				addGemini(cfg.ConfigDir)
				add(&agy, cfg.Env["ANTIGRAVITY_CLI_CONFIG_DIR"])
				addGemini(cfg.Env["GEMINI_HOME"])
			}
		}
	}
	return claude, codex, agy, nil
}

func foldHostDir(dir string) string {
	return strings.ToLower(filepath.ToSlash(filepath.Clean(dir)))
}

func matchesHostDir(targetFolded string, candidates []string) bool {
	for _, candidate := range candidates {
		if foldHostDir(candidate) == targetFolded {
			return true
		}
		if resolved, err := filepath.EvalSymlinks(candidate); err == nil && foldHostDir(resolved) == targetFolded {
			return true
		}
	}
	return false
}
