package app

import (
	"bytes"
	"context"
	_ "embed"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/yuin/goldmark"
	goldmarkhtml "github.com/yuin/goldmark/renderer/html"
	"golang.org/x/net/html"

	"lever/internal/markdownpreview"

	"lever/internal/model"
	"lever/internal/provider"
	"lever/internal/store"
	"lever/internal/workspace"
)

//go:embed visualization_head.html
var VisualizationHead string

// PreviewRoot identifies an allowed root directory for path-based static HTML
// preview serving. Key is a stable, URL-safe segment such as "w0", "c0", "a0".
type PreviewRoot struct {
	Key string
	Dir string
}

func previewPathWithKey(path, cwd string, roots []PreviewRoot) (PreviewRoot, string, error) {
	if path == "" || len(path) > 4096 {
		return PreviewRoot{}, "", os.ErrNotExist
	}
	if strings.HasPrefix(path, "~/") || strings.HasPrefix(path, `~\`) {
		expanded, ok := expandHostFilePath(path)
		if !ok {
			return PreviewRoot{}, "", os.ErrNotExist
		}
		path = expanded
	}
	if !filepath.IsAbs(path) {
		if !filepath.IsAbs(cwd) || filepath.VolumeName(path) != "" {
			return PreviewRoot{}, "", os.ErrNotExist
		}
		path = filepath.Join(cwd, path)
	}
	// macOS, for example, may spell the same directory as /var or /private/var.
	dir, err := filepath.EvalSymlinks(filepath.Dir(path))
	if err != nil {
		return PreviewRoot{}, "", os.ErrNotExist
	}
	path = filepath.Join(dir, filepath.Base(path))
	for _, root := range roots {
		if !filepath.IsAbs(root.Dir) {
			continue
		}
		canonical, err := workspace.Canonical(root.Dir)
		if err != nil {
			continue
		}
		relative, err := filepath.Rel(canonical, path)
		if err == nil && relative != "." && filepath.IsLocal(relative) {
			return PreviewRoot{Key: root.Key, Dir: canonical}, filepath.ToSlash(relative), nil
		}
	}
	return PreviewRoot{}, "", os.ErrNotExist
}

func prefixedPreviewRoots(prefix string, dirs []string) []PreviewRoot {
	out := make([]PreviewRoot, 0, len(dirs))
	for i, dir := range dirs {
		out = append(out, PreviewRoot{Key: prefix + strconv.Itoa(i), Dir: dir})
	}
	return out
}

func findPreviewRootByKey(roots []PreviewRoot, key string) (string, error) {
	for _, root := range roots {
		if root.Key != key || !filepath.IsAbs(root.Dir) {
			continue
		}
		canonical, err := workspace.Canonical(root.Dir)
		if err == nil {
			return canonical, nil
		}
	}
	return "", os.ErrNotExist
}

func codexPreviewRoots(home string, image bool) []string {
	if !filepath.IsAbs(home) {
		return nil
	}
	roots := []string{filepath.Join(home, "visualizations")}
	if image {
		roots = append(roots, filepath.Join(home, "generated_images"))
	}
	return roots
}

func codexProviderPreviewRoots(config model.Provider, image bool) []string {
	shared := provider.SharedStore(config)
	roots := codexPreviewRoots(shared, image)
	if dir := provider.ConfigurationDirectory(config); dir != "" && dir != shared {
		roots = append(roots, codexPreviewRoots(dir, image)...)
	}
	return roots
}

// Render raw HTML for link extraction only. The renderer's output is never served.
var previewMarkdown = goldmark.New(goldmark.WithExtensions(markdownpreview.GFM), goldmark.WithRendererOptions(goldmarkhtml.WithUnsafe()))

func (a *App) matchesHostImagePath(candidate, path, canonical string) bool {
	if candidate == "" {
		return false
	}
	if candidate == path || filepath.ToSlash(candidate) == filepath.ToSlash(path) {
		return true
	}
	if canonical == "" {
		return false
	}
	resolved, err := a.ResolveHostFile(candidate)
	return err == nil && resolved == canonical
}

func (a *App) hasPreviewImageLink(markdown, path, canonical string) bool {
	var rendered bytes.Buffer
	if err := previewMarkdown.Convert([]byte(markdown), &rendered); err != nil {
		return false
	}
	tokens := html.NewTokenizer(&rendered)
	for kind := tokens.Next(); kind != html.ErrorToken; kind = tokens.Next() {
		if kind != html.StartTagToken && kind != html.SelfClosingTagToken {
			continue
		}
		token := tokens.Token()
		var key string
		switch token.Data {
		case "a":
			key = "href"
		case "img":
			key = "src"
		case "source":
			key = "srcset"
		default:
			continue
		}
		for _, attr := range token.Attr {
			if attr.Key == key && a.matchesHostImagePath(previewLinkPath(attr.Val, a.URL), path, canonical) {
				return true
			}
		}
	}
	return false
}

func previewLinkPath(href, origin string) string {
	href = strings.ReplaceAll(strings.TrimSpace(href), "\\", "/")
	if filepath.VolumeName(href) != "" && !strings.HasPrefix(href, "/") {
		href = "/" + href // Keep a Windows drive letter in the path, not the scheme.
	}
	link, err := url.Parse(href)
	if err != nil {
		return ""
	}
	switch link.Scheme {
	case "", "sandbox":
		if link.Host != "" {
			return ""
		}
	case "file":
		if link.Host != "" && !strings.EqualFold(link.Host, "localhost") {
			return ""
		}
	case "http", "https":
		if link.Scheme+"://"+link.Host != origin {
			return ""
		}
	default:
		return ""
	}
	path := strings.ReplaceAll(link.Path, "\\", "/")
	if drivePath := strings.TrimPrefix(path, "/"); filepath.VolumeName(drivePath) != "" {
		return drivePath
	}
	return path
}

// WorkspacePreviewRoots lists the workspace scope roots with stable keys ("w0", "w1", ...).
func WorkspacePreviewRoots(scope model.Scope) []PreviewRoot {
	roots := make([]PreviewRoot, 0, len(scope.Roots))
	for i, root := range scope.Roots {
		roots = append(roots, PreviewRoot{Key: "w" + strconv.Itoa(i), Dir: root.Path})
	}
	return roots
}

// WorkspacePreviewLocation resolves a Markdown link within the supplied scope roots.
func WorkspacePreviewLocation(path string, scope model.Scope) (PreviewRoot, string, error) {
	return previewPathWithKey(path, workspace.CWD(scope), WorkspacePreviewRoots(scope))
}

// WorkspacePreviewRootByKey resolves a workspace preview root key back to its canonical directory.
func WorkspacePreviewRootByKey(key string, scope model.Scope) (string, error) {
	return findPreviewRootByKey(WorkspacePreviewRoots(scope), key)
}

func (a *App) runProviderPreviewRoots(ctx context.Context, runID, sessionID string, image bool) []PreviewRoot {
	config, err := store.Get[model.Provider](ctx, a.Store.DB, `SELECT providers.data FROM providers
		JOIN runs ON providers.id=json_extract(runs.data,'$.selection.provider') WHERE runs.id=?`, runID)
	if err != nil {
		return nil
	}
	switch config.Type {
	case "codex":
		return prefixedPreviewRoots("c", codexProviderPreviewRoots(config, image))
	case "antigravity":
		var native string
		err := a.Store.DB.QueryRowContext(ctx, `SELECT json_extract(data,'$.nativeId') FROM sessions
			WHERE id=? AND json_extract(data,'$.selection.provider')=?`, sessionID, config.ID).Scan(&native)
		if err == nil {
			if dir := provider.AntigravityArtifactDir(provider.WithStateDir(ctx, a.Store.Dir), config, native); dir != "" {
				return []PreviewRoot{{Key: "a0", Dir: dir}}
			}
		}
	}
	return nil
}

// ResolveRunPreview resolves a run-scoped preview path and returns its root key,
// canonical directory, and root-relative slash path.
func (a *App) ResolveRunPreview(ctx context.Context, runID, path string, image bool) (PreviewRoot, string, error) {
	var agentID, sessionID string
	err := a.Store.DB.QueryRowContext(ctx, "SELECT agent_id, session_id FROM runs WHERE id=?", runID).Scan(&agentID, &sessionID)
	if err != nil {
		return PreviewRoot{}, "", err
	}
	scope, release, err := a.UseScope(ctx, agentID, sessionID, "", false)
	if err != nil {
		return PreviewRoot{}, "", err
	}
	defer release()
	if found, relative, err := WorkspacePreviewLocation(path, scope); err == nil {
		return found, relative, nil
	}
	if !filepath.IsAbs(path) && !strings.HasPrefix(path, "~/") && !strings.HasPrefix(path, `~\`) {
		return PreviewRoot{}, "", os.ErrNotExist
	}
	if image && a.Store != nil && a.Store.Dir != "" {
		generatedDir := filepath.Join(a.Store.Dir, "sessions", sessionID, "generated-images", runID)
		if found, relative, err := previewPathWithKey(path, "", []PreviewRoot{{Key: "g0", Dir: generatedDir}}); err == nil {
			return found, relative, nil
		}
	}
	if providerRoots := a.runProviderPreviewRoots(ctx, runID, sessionID, image); len(providerRoots) > 0 {
		if found, relative, err := previewPathWithKey(path, "", providerRoots); err == nil {
			return found, relative, nil
		}
	}
	if !image {
		return PreviewRoot{}, "", os.ErrNotExist
	}
	canonical, err := a.ResolveHostFile(path)
	if err != nil {
		return PreviewRoot{}, "", err
	}
	// A host image outside the workspace is available only when this run linked or emitted it.
	items, err := store.Get[[]model.Item](ctx, a.Store.DB, `SELECT json_extract(data,'$.items') FROM runs WHERE id=?`, runID)
	if err != nil {
		return PreviewRoot{}, "", err
	}
	for _, item := range items {
		for _, img := range item.ImageFiles {
			if a.matchesHostImagePath(img.Path, path, canonical) {
				return PreviewRoot{Dir: filepath.Dir(canonical)}, filepath.Base(canonical), nil
			}
		}
		if item.Kind == "text" && a.hasPreviewImageLink(item.Text, path, canonical) {
			return PreviewRoot{Dir: filepath.Dir(canonical)}, filepath.Base(canonical), nil
		}
	}
	return PreviewRoot{}, "", os.ErrNotExist
}

// RunPreviewRootByKey resolves a run preview root key ("w0", "c0", "a0", ...) back to its directory.
func (a *App) RunPreviewRootByKey(ctx context.Context, runID, key string) (string, error) {
	var agentID, sessionID string
	err := a.Store.DB.QueryRowContext(ctx, "SELECT agent_id, session_id FROM runs WHERE id=?", runID).Scan(&agentID, &sessionID)
	if err != nil {
		return "", err
	}
	scope, release, err := a.UseScope(ctx, agentID, sessionID, "", false)
	if err != nil {
		return "", err
	}
	defer release()
	if dir, err := WorkspacePreviewRootByKey(key, scope); err == nil {
		return dir, nil
	}
	return findPreviewRootByKey(a.runProviderPreviewRoots(ctx, runID, sessionID, false), key)
}

func (a *App) visualizationPreviewRoots(ctx context.Context) ([]PreviewRoot, error) {
	configs, err := a.sharedProviders(ctx)
	if err != nil {
		return nil, err
	}
	var dirs []string
	if home, err := os.UserHomeDir(); err == nil {
		dirs = append(dirs, codexPreviewRoots(filepath.Join(home, ".codex"), false)...)
	}
	dirs = append(dirs, codexPreviewRoots(os.Getenv("CODEX_HOME"), false)...)
	for _, config := range configs {
		if config.Type == "codex" {
			dirs = append(dirs, codexPreviewRoots(config.ConfigDir, false)...)
		}
	}
	return prefixedPreviewRoots("v", dirs), nil
}

// ResolveVisualizationArtifact resolves standalone visualization artifacts and returns their root key.
func (a *App) ResolveVisualizationArtifact(ctx context.Context, path string) (PreviewRoot, string, error) {
	roots, err := a.visualizationPreviewRoots(ctx)
	if err != nil {
		return PreviewRoot{}, "", err
	}
	return previewPathWithKey(path, "", roots)
}

// VisualizationRootByKey resolves a visualization root key ("v0", ...) back to its directory.
func (a *App) VisualizationRootByKey(ctx context.Context, key string) (string, error) {
	roots, err := a.visualizationPreviewRoots(ctx)
	if err != nil {
		return "", err
	}
	return findPreviewRootByKey(roots, key)
}

func (a *App) sharedPreviewRoots(ctx context.Context, providerID, id string, image bool) (string, []PreviewRoot, error) {
	config, managed, err := a.sharedProvider(ctx, providerID)
	if err != nil {
		return "", nil, err
	}
	cwd, err := provider.SharedWorkingDirectory(ctx, config, id, managed)
	if err != nil {
		return "", nil, err
	}
	roots := []PreviewRoot{{Key: "w0", Dir: cwd}}
	switch config.Type {
	case "codex":
		roots = append(roots, prefixedPreviewRoots("c", codexProviderPreviewRoots(config, image))...)
	case "antigravity":
		if dir := provider.AntigravityArtifactDir(provider.WithStateDir(ctx, a.Store.Dir), config, id); dir != "" {
			roots = append(roots, PreviewRoot{Key: "a0", Dir: dir})
		}
	}
	return cwd, roots, nil
}

// ResolveSharedPreview resolves a shared-conversation preview path and returns its root key.
func (a *App) ResolveSharedPreview(ctx context.Context, providerID, id, path string, image bool) (PreviewRoot, string, error) {
	cwd, roots, err := a.sharedPreviewRoots(ctx, providerID, id, image)
	if err != nil {
		return PreviewRoot{}, "", err
	}
	if found, relative, err := previewPathWithKey(path, cwd, roots); err == nil {
		return found, relative, nil
	}
	if !image {
		return PreviewRoot{}, "", os.ErrNotExist
	}
	config, managed, err := a.sharedProvider(ctx, providerID)
	if err != nil {
		return PreviewRoot{}, "", err
	}
	canonical, err := a.ResolveHostFile(path)
	if err != nil {
		return PreviewRoot{}, "", err
	}
	history, err := provider.ReadShared(ctx, config, id, sharedHistoryLimit, managed)
	if err != nil {
		return PreviewRoot{}, "", err
	}
	for _, message := range history.Messages {
		if message.Role == "assistant" && message.Kind != "reasoning" && message.Kind != "tool" &&
			a.hasPreviewImageLink(message.Text, path, canonical) {
			return PreviewRoot{Dir: filepath.Dir(canonical)}, filepath.Base(canonical), nil
		}
	}
	return PreviewRoot{}, "", os.ErrNotExist
}
