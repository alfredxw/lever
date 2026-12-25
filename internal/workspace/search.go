package workspace

import (
	"cmp"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"
	"lever/internal/model"
)

const (
	pathCacheTTL             = 15 * time.Second
	pathCacheStaleRecheckAge = 2 * time.Second
	pathCacheMaxRoots        = 32
	maxInventoryFiles        = 100_000
)

var defaultNonGitSkipDirs = map[string]bool{
	".git":          true,
	"node_modules":  true,
	".venv":         true,
	"__pycache__":   true,
	".gradle":       true,
	".next":         true,
	".nuxt":         true,
	".turbo":        true,
	".cache":        true,
}

type rootInventory struct {
	canonical  string
	paths      []string
	gitRepo    bool
	truncated  bool
	createdAt  time.Time
	dirModTime time.Time
}

type pathInventoryCache struct {
	mu      sync.Mutex
	entries map[string]*rootInventory
	order   []string
	group   singleflight.Group
}

var defaultPathCache = &pathInventoryCache{
	entries: map[string]*rootInventory{},
}

// InvalidatePathCache evicts cached file inventories affected by a filesystem
// mutation under dir (including ancestor or descendant roots).
func InvalidatePathCache(dir string) {
	if strings.TrimSpace(dir) == "" {
		return
	}
	clean := filepath.Clean(dir)
	targets := []string{clean}
	if resolved, err := filepath.EvalSymlinks(clean); err == nil && resolved != clean {
		targets = append(targets, filepath.Clean(resolved))
	}
	defaultPathCache.mu.Lock()
	defer defaultPathCache.mu.Unlock()
	for key := range defaultPathCache.entries {
		for _, target := range targets {
			if key == target || Contains(key, target) || Contains(target, key) {
				delete(defaultPathCache.entries, key)
				break
			}
		}
	}
	defaultPathCache.order = slices.DeleteFunc(defaultPathCache.order, func(k string) bool {
		_, ok := defaultPathCache.entries[k]
		return !ok
	})
}

// InvalidateScopePathCache evicts cached file inventories for every root in scope.
func InvalidateScopePathCache(scope model.Scope) {
	for _, root := range scope.Roots {
		InvalidatePathCache(root.Path)
	}
}

func (c *pathInventoryCache) get(ctx context.Context, rootPath string, forceFresh bool) (*rootInventory, error) {
	info, err := os.Lstat(rootPath)
	if err != nil {
		return nil, err
	}
	if isCloudOnlyInfo(info) {
		return nil, ErrCloudOnly
	}
	canonical := filepath.Clean(rootPath)
	if resolved, err := filepath.EvalSymlinks(canonical); err == nil {
		canonical = filepath.Clean(resolved)
	}
	st, err := os.Stat(canonical)
	if err != nil {
		return nil, err
	}
	curMod := st.ModTime()

	if !forceFresh {
		c.mu.Lock()
		if entry, ok := c.entries[canonical]; ok {
			if time.Since(entry.createdAt) < pathCacheTTL && entry.dirModTime.Equal(curMod) {
				c.touchLocked(canonical)
				c.mu.Unlock()
				return entry, nil
			}
			delete(c.entries, canonical)
			c.order = slices.DeleteFunc(c.order, func(k string) bool { return k == canonical })
		}
		c.mu.Unlock()
	} else {
		c.mu.Lock()
		delete(c.entries, canonical)
		c.order = slices.DeleteFunc(c.order, func(k string) bool { return k == canonical })
		c.mu.Unlock()
	}

	if err := ctx.Err(); err != nil {
		return nil, err
	}

	// Share one cold scan across concurrent keystrokes without allowing a
	// single canceled caller to abort the shared work for sibling callers.
	ch := c.group.DoChan(canonical, func() (any, error) {
		scanCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		inv, err := collectRootInventory(scanCtx, canonical, curMod)
		if err != nil {
			return nil, err
		}
		c.mu.Lock()
		c.entries[canonical] = inv
		c.touchLocked(canonical)
		for len(c.order) > pathCacheMaxRoots {
			oldest := c.order[0]
			c.order = c.order[1:]
			delete(c.entries, oldest)
		}
		c.mu.Unlock()
		return inv, nil
	})
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case res := <-ch:
		if res.Err != nil {
			return nil, res.Err
		}
		return res.Val.(*rootInventory), nil
	}
}

func (c *pathInventoryCache) touchLocked(key string) {
	c.order = slices.DeleteFunc(c.order, func(k string) bool { return k == key })
	c.order = append(c.order, key)
}

func collectRootInventory(ctx context.Context, canonical string, dirModTime time.Time) (*rootInventory, error) {
	root, err := os.OpenRoot(canonical)
	if err != nil {
		return nil, err
	}
	defer root.Close()

	inv := &rootInventory{
		canonical:  canonical,
		createdAt:  time.Now(),
		dirModTime: dirModTime,
	}

	if data, gitErr := gitReadOnly(ctx, canonical, "ls-files", "--cached", "--others", "--exclude-standard", "-z"); gitErr == nil {
		inv.gitRepo = true
		for p := range strings.SplitSeq(string(data), "\x00") {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if p == "" || !filepath.IsLocal(p) {
				continue
			}
			info, err := root.Lstat(filepath.FromSlash(p))
			if err != nil || !info.Mode().IsRegular() {
				continue
			}
			if len(inv.paths) >= maxInventoryFiles {
				inv.truncated = true
				break
			}
			inv.paths = append(inv.paths, p)
		}
		return inv, ctx.Err()
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}

	scopes := map[string]*ignoreScope{
		".": loadIgnoreScope(root, ".", nil),
	}
	err = fs.WalkDir(root.FS(), ".", func(p string, entry fs.DirEntry, walkErr error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if errors.Is(walkErr, fs.ErrPermission) {
			if entry != nil && entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if walkErr != nil {
			return walkErr
		}
		if p == "." {
			return nil
		}
		parentDir := filepath.ToSlash(filepath.Dir(p))
		parentScope := scopes[parentDir]
		if entry.IsDir() {
			if defaultNonGitSkipDirs[entry.Name()] {
				return fs.SkipDir
			}
			if info, err := entry.Info(); err == nil && isCloudOnlyInfo(info) {
				return fs.SkipDir
			}
			if parentScope.ignored(p, true) {
				return fs.SkipDir
			}
			scopes[p] = loadIgnoreScope(root, p, parentScope)
			return nil
		}
		if !filepath.IsLocal(p) || parentScope.ignored(p, false) {
			return nil
		}
		info, err := root.Lstat(filepath.FromSlash(p))
		if err != nil || !info.Mode().IsRegular() {
			return nil
		}
		if len(inv.paths) >= maxInventoryFiles {
			inv.truncated = true
			return fs.SkipAll
		}
		inv.paths = append(inv.paths, p)
		return nil
	})
	if err != nil && !errors.Is(err, fs.SkipAll) {
		return nil, err
	}
	return inv, ctx.Err()
}

type rankedPathMatch struct {
	rootID    string
	path      string
	absPath   string
	scopePath string
	tier      int
	cost      int
	peerRoot  *os.Root
}

// Search ranks filenames and relative paths across all roots before limiting
// results. Shares the unified path inventory cache and ranking pipeline with
// workspace file filtering.
func Search(ctx context.Context, profile model.Scope, query string) ([]model.Reference, error) {
	items, _, _, err := searchRankedPaths(ctx, profile, query, 40, "", false)
	if err != nil {
		return nil, err
	}
	result := make([]model.Reference, len(items))
	for i, item := range items {
		result[i] = model.Reference{
			Kind:        "file",
			Name:        item.path,
			Path:        filepath.Join(item.scopePath, filepath.FromSlash(item.path)),
			Description: item.scopePath,
		}
	}
	return result, ctx.Err()
}

func searchRankedPaths(ctx context.Context, profile model.Scope, query string, limit int, dataDir string, forceFresh bool) ([]rankedPathMatch, bool, string, error) {
	if limit <= 0 {
		limit = defaultSearchLimit
	}
	normQuery := strings.TrimPrefix(strings.ToLower(strings.ReplaceAll(strings.TrimSpace(query), "\\", "/")), "./")

	run := func(fresh bool) ([]rankedPathMatch, bool, string, time.Duration, error) {
		var peerRoots []*os.Root
		defer func() {
			for _, pr := range peerRoots {
				_ = pr.Close()
			}
		}()

		seen := map[string]bool{}
		var candidates []rankedPathMatch
		var oldestAge time.Duration
		anyInvTruncated := false

		for _, scope := range profile.Roots {
			if err := ctx.Err(); err != nil {
				return nil, false, "", 0, err
			}
			var peerRoot *os.Root
			if dataDir != "" {
				var err error
				peerRoot, err = peerDirectory(scope.Path, ".", dataDir, false)
				if err != nil {
					return nil, false, "", 0, err
				}
				peerRoots = append(peerRoots, peerRoot)
			}
			inv, err := defaultPathCache.get(ctx, scope.Path, fresh)
			if err != nil {
				return nil, false, "", 0, err
			}
			if age := time.Since(inv.createdAt); age > oldestAge {
				oldestAge = age
			}
			if inv.truncated {
				anyInvTruncated = true
			}
			for _, p := range inv.paths {
				abs := filepath.Join(inv.canonical, filepath.FromSlash(p))
				if seen[abs] {
					continue
				}
				seen[abs] = true
				if dataDir != "" && !peerPathAllowed(filepath.Join(peerRoot.Name(), filepath.FromSlash(p)), dataDir, false) {
					continue
				}
				tier, cost := rankFile(p, normQuery)
				if tier < 0 {
					continue
				}
				candidates = append(candidates, rankedPathMatch{
					rootID:    scope.ID,
					path:      p,
					absPath:   abs,
					scopePath: scope.Path,
					tier:      tier,
					cost:      cost,
					peerRoot:  peerRoot,
				})
			}
		}

		slices.SortFunc(candidates, func(a, b rankedPathMatch) int {
			return cmp.Or(
				cmp.Compare(a.tier, b.tier),
				cmp.Compare(a.cost, b.cost),
				strings.Compare(a.path, b.path),
				strings.Compare(a.absPath, b.absPath),
			)
		})

		selected := make([]rankedPathMatch, 0, min(len(candidates), limit))
		truncated := false
		reason := ""
		for _, cand := range candidates {
			if err := ctx.Err(); err != nil {
				return nil, false, "", 0, err
			}
			if dataDir != "" && !peerRootEntryAllowed(cand.peerRoot, cand.path) {
				continue
			}
			if len(selected) >= limit {
				truncated = true
				reason = "limit"
				break
			}
			selected = append(selected, cand)
		}
		if !truncated && anyInvTruncated {
			truncated = true
			reason = "budget"
		}
		return selected, truncated, reason, oldestAge, ctx.Err()
	}

	selected, truncated, reason, oldestAge, err := run(forceFresh)
	if err != nil {
		return nil, false, "", err
	}
	// Stale-empty recheck: if a cached inventory yields zero hits and is older
	// than 2 seconds, rescan once so recently added external files appear immediately.
	if !forceFresh && normQuery != "" && len(selected) == 0 && oldestAge >= pathCacheStaleRecheckAge {
		selected, truncated, reason, _, err = run(true)
		if err != nil {
			return nil, false, "", err
		}
	}
	return selected, truncated, reason, nil
}

// peerRootEntryAllowed validates a relative file path against an already-opened
// peer workspace root without re-walking from the filesystem root.
func peerRootEntryAllowed(peerRoot *os.Root, relPath string) bool {
	if peerRoot == nil || validateEntryPath(relPath) != nil {
		return false
	}
	rel := filepath.FromSlash(relPath)
	info, err := peerRoot.Lstat(rel)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	if isCloudOnlyInfo(info) {
		return peerLstatSingleLink(info)
	}
	f, err := peerRoot.OpenFile(rel, hostOpenFlags, 0)
	if err != nil {
		return false
	}
	defer f.Close()
	opened, err := f.Stat()
	return err == nil && os.SameFile(info, opened) && peerSingleLink(f, opened)
}

func rankFile(path, query string) (tier, cost int) {
	path = strings.ToLower(path)
	name := path[strings.LastIndexByte(path, '/')+1:]
	penalty := len(path)
	switch {
	case query == "":
		return 0, strings.Count(path, "/")*100 + penalty
	case name == query || path == query:
		return 0, penalty
	case strings.HasPrefix(name, query):
		return 1, penalty
	case strings.Contains(name, query):
		return 2, strings.Index(name, query)*2 + penalty
	case strings.HasPrefix(path, query):
		return 3, penalty
	case strings.Contains(path, query):
		return 4, strings.Index(path, query)*2 + penalty
	}
	// Subsequence matches support abbreviations such as cmpin -> ComposerInput.
	letters := []rune(query)
	for i, value := range []string{name, path} {
		remaining := letters
		first, last := -1, 0
		for position, char := range []rune(value) {
			if char != remaining[0] {
				continue
			}
			if first == -1 {
				first = position
			}
			last = position
			remaining = remaining[1:]
			if len(remaining) == 0 {
				return 5 + i, first*2 + (last-first+1-len(letters))*3 + penalty
			}
		}
	}
	return -1, 0
}
