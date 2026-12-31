package workspace

import (
	"context"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	watchDebounceTrailing      = 150 * time.Millisecond
	watchDebounceMaxWait       = 500 * time.Millisecond
	watchFloodQuiet            = time.Second
	watchFloodPathCap          = 500
	watchTeardownGrace         = 10 * time.Second
	watchMaxDirsPerRoot        = 256
	watchMaxGlobalDirs         = 1024
	watchMaxKqueueFilesPerRoot = 2048
	watchMaxKqueueGlobalFiles  = 8192
)

var defaultWatchSkipDirs = map[string]bool{
	".git":         true,
	".svn":         true,
	".hg":          true,
	"node_modules": true,
	".venv":        true,
	"__pycache__":  true,
	".gradle":      true,
	".next":        true,
	".nuxt":        true,
	".turbo":       true,
	".cache":       true,
	"target":       true,
	"dist":         true,
	"build":        true,
	"out":          true,
	"vendor":       true,
	".idea":        true,
	".vscode-test": true,
}

// WorkspaceChangeEvent is a compact, ephemeral invalidation signal published
// when workspace files or Git metadata change on disk. All paths are relative
// forward-slash paths inside RootID so host filesystem roots are never leaked.
type WorkspaceChangeEvent struct {
	Type      string   `json:"type"`
	RootID    string   `json:"rootId,omitempty"`
	Overflow  bool     `json:"overflow,omitempty"`
	Degraded  bool     `json:"degraded,omitempty"`
	Dirs      []string `json:"dirs,omitempty"`
	Paths     []string `json:"paths,omitempty"`
	Removed   []string `json:"removed,omitempty"`
	GitStatus bool     `json:"gitStatus,omitempty"`
	GitRefs   bool     `json:"gitRefs,omitempty"`
}

// WatchOptions configures a single workspace root subscription.
type WatchOptions struct {
	RootID string
	// Filter optionally restricts which relative paths are visible to this
	// subscriber (for example, peer path allowlisting). Nil allows all paths.
	Filter func(relPath string) bool
}

type watchSub struct {
	id     uint64
	rootID string
	filter func(relPath string) bool
	emit   func(WorkspaceChangeEvent)
}

type manualPathNote struct {
	rel     string
	removed bool
}

// WatchManager multiplexes OS filesystem and targeted .git metadata watchers
// across active workspace subscribers with bounded directory caps, event
// coalescing, flood collapse, and grace-period teardown.
type WatchManager struct {
	mu             sync.Mutex
	wg             sync.WaitGroup
	nextSubID      uint64
	roots          map[string]*watchedRoot
	totalDirs      int
	totalFiles     int
	closed         bool
	trailing       time.Duration
	maxWait        time.Duration
	floodQuiet     time.Duration
	floodCap       int
	teardownGrace  time.Duration
	maxDirsRoot    int
	maxGlobalDirs  int
	maxFilesRoot   int
	maxGlobalFiles int
	newBackend     func(initialPaths []string) (osWatchBackend, error)
}

// DefaultWatcher is the process-wide workspace watcher shared across HTTP,
// realtime Centrifuge channels, and remote peer streams.
var DefaultWatcher = NewWatchManager()

// NewWatchManager constructs an isolated WatchManager with default limits.
func NewWatchManager() *WatchManager {
	return &WatchManager{
		roots:          make(map[string]*watchedRoot),
		trailing:       watchDebounceTrailing,
		maxWait:        watchDebounceMaxWait,
		floodQuiet:     watchFloodQuiet,
		floodCap:       watchFloodPathCap,
		teardownGrace:  watchTeardownGrace,
		maxDirsRoot:    watchMaxDirsPerRoot,
		maxGlobalDirs:  watchMaxGlobalDirs,
		maxFilesRoot:   watchMaxKqueueFilesPerRoot,
		maxGlobalFiles: watchMaxKqueueGlobalFiles,
		newBackend:     defaultNewOSWatchBackend,
	}
}

// Subscribe attaches a listener to rootPath and starts OS watching on demand.
// Calling the returned function unsubscribes idempotently and releases OS
// resources after a short grace period once the last subscriber leaves.
func (m *WatchManager) Subscribe(rootPath string, opts WatchOptions, emit func(WorkspaceChangeEvent)) func() {
	if m == nil || emit == nil || strings.TrimSpace(rootPath) == "" {
		return func() {}
	}
	if isUNCPath(rootPath) {
		emitAsync(emit, WorkspaceChangeEvent{Type: "workspace-changed", RootID: opts.RootID, Degraded: true})
		return func() {}
	}
	if info, err := os.Lstat(rootPath); err == nil && isCloudOnlyInfo(info) {
		emitAsync(emit, WorkspaceChangeEvent{Type: "workspace-changed", RootID: opts.RootID, Degraded: true})
		return func() {}
	}
	canonical, err := Canonical(rootPath)
	if err != nil {
		emitAsync(emit, WorkspaceChangeEvent{Type: "workspace-changed", RootID: opts.RootID, Degraded: true})
		return func() {}
	}

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return func() {}
	}
	m.nextSubID++
	sub := &watchSub{
		id:     m.nextSubID,
		rootID: opts.RootID,
		filter: opts.Filter,
		emit:   emit,
	}
	wr, exists := m.roots[canonical]
	if !exists {
		wr = newWatchedRoot(m, canonical)
		m.roots[canonical] = wr
		m.wg.Add(1)
	}
	if wr.stopTimer != nil {
		wr.stopTimer.Stop()
		wr.stopTimer = nil
	}
	wr.subs[sub.id] = sub
	alreadyReady := wr.ready
	alreadyDegraded := wr.degraded || wr.partial
	m.mu.Unlock()

	if !exists {
		go wr.run()
	} else if alreadyReady && alreadyDegraded {
		emitAsync(emit, WorkspaceChangeEvent{Type: "workspace-changed", RootID: opts.RootID, Degraded: true})
	}

	var once sync.Once
	return func() {
		once.Do(func() {
			m.unsubscribe(canonical, wr, sub.id)
		})
	}
}

func (m *WatchManager) unsubscribe(canonical string, wr *watchedRoot, subID uint64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.roots[canonical] != wr {
		return
	}
	delete(wr.subs, subID)
	if len(wr.subs) > 0 {
		return
	}
	if m.closed || m.teardownGrace <= 0 {
		m.removeRootLocked(canonical, wr)
		return
	}
	if wr.stopTimer != nil {
		wr.stopTimer.Stop()
	}
	wr.stopTimer = time.AfterFunc(m.teardownGrace, func() {
		m.teardownIfIdle(canonical, wr)
	})
}

func (m *WatchManager) teardownIfIdle(canonical string, wr *watchedRoot) {
	m.mu.Lock()
	if m.roots[canonical] != wr || len(wr.subs) > 0 {
		m.mu.Unlock()
		return
	}
	m.removeRootLocked(canonical, wr)
	m.mu.Unlock()
}

func (m *WatchManager) removeRootLocked(canonical string, wr *watchedRoot) {
	if wr.stopTimer != nil {
		wr.stopTimer.Stop()
		wr.stopTimer = nil
	}
	delete(m.roots, canonical)
	wr.stop()
}

// Close tears down all active watchers immediately.
func (m *WatchManager) Close() {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.closed = true
	roots := make([]*watchedRoot, 0, len(m.roots))
	for canonical, wr := range m.roots {
		if wr.stopTimer != nil {
			wr.stopTimer.Stop()
			wr.stopTimer = nil
		}
		delete(m.roots, canonical)
		roots = append(roots, wr)
	}
	m.mu.Unlock()
	for _, wr := range roots {
		wr.stop()
	}
	m.wg.Wait()
}

// HintDir requests watching a specific browsed/opened relative directory under
// rootPath when that root is actively watched, ensuring deeply nested folders
// in large repositories still receive instant notifications within the FD cap.
func (m *WatchManager) HintDir(rootPath, relDir string) {
	if m == nil || strings.TrimSpace(rootPath) == "" {
		return
	}
	canonical := canonicalFast(rootPath)
	if canonical == "" {
		return
	}
	cleanRel := cleanRelativePath(relDir)
	if cleanRel == "" || cleanRel == "." || shouldIgnoreWatchRelPath(cleanRel) {
		return
	}
	m.mu.Lock()
	wr := m.roots[canonical]
	m.mu.Unlock()
	if wr == nil {
		return
	}
	select {
	case wr.hintCh <- cleanRel:
	default:
	}
}

// NotifyPath invalidates workspace caches for rootPath and feeds an explicit
// mutation notification (e.g., from Lever's own HTTP file write/delete API) to
// any active subscribers immediately, even when OS watching is degraded.
func (m *WatchManager) NotifyPath(rootPath, relPath string, removed bool) {
	if strings.TrimSpace(rootPath) == "" {
		return
	}
	InvalidatePathCache(rootPath)
	InvalidateGitSummaryCache(rootPath)
	if m == nil {
		return
	}
	canonical := canonicalFast(rootPath)
	if canonical == "" {
		return
	}
	cleanRel := cleanRelativePath(relPath)
	m.mu.Lock()
	wr := m.roots[canonical]
	m.mu.Unlock()
	if wr == nil {
		return
	}
	select {
	case wr.manualCh <- manualPathNote{rel: cleanRel, removed: removed}:
	default:
	}
}

// IsCleanlyWatched reports whether repoPath is currently covered by an active,
// non-degraded watcher so callers can safely reuse short-lived status caches.
func (m *WatchManager) IsCleanlyWatched(repoPath string) bool {
	if m == nil || strings.TrimSpace(repoPath) == "" {
		return false
	}
	canonical := canonicalFast(repoPath)
	if canonical == "" {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for root, wr := range m.roots {
		if !wr.ready || wr.degraded || wr.partial || len(wr.subs) == 0 {
			continue
		}
		if root == canonical || Contains(root, canonical) {
			return true
		}
	}
	return false
}

type watchedRoot struct {
	mgr       *WatchManager
	canonical string

	// Guarded by mgr.mu:
	subs      map[uint64]*watchSub
	stopTimer *time.Timer
	ready     bool
	degraded  bool
	partial   bool

	// Owned exclusively by run():
	backend      osWatchBackend
	watchedDirs  map[string]int // dir -> kqueue FD cost (0 on non-kqueue/recursive)
	rootFiles    int
	dirOrder     []string
	gitDir       string
	gitCommonDir string
	reftableDirs map[string]struct{}

	stopOnce sync.Once
	stopCh   chan struct{}
	done     chan struct{}
	hintCh   chan string
	manualCh chan manualPathNote
}

func newWatchedRoot(mgr *WatchManager, canonical string) *watchedRoot {
	return &watchedRoot{
		mgr:          mgr,
		canonical:    canonical,
		subs:         make(map[uint64]*watchSub),
		watchedDirs:  make(map[string]int),
		reftableDirs: make(map[string]struct{}),
		stopCh:       make(chan struct{}),
		done:         make(chan struct{}),
		hintCh:       make(chan string, 32),
		manualCh:     make(chan manualPathNote, 64),
	}
}

func (wr *watchedRoot) stop() {
	wr.stopOnce.Do(func() {
		close(wr.stopCh)
	})
}

func (wr *watchedRoot) run() {
	defer wr.mgr.wg.Done()
	defer close(wr.done)
	defer wr.releaseAllDirs()

	gitDir, gitCommonDir := wr.resolveGitDirs()
	initialPaths := []string{wr.canonical}
	if gitDir != "" && gitDir != wr.canonical && !Contains(wr.canonical, gitDir) {
		initialPaths = append(initialPaths, gitDir)
	}
	if gitCommonDir != "" && gitCommonDir != wr.canonical && !Contains(wr.canonical, gitCommonDir) &&
		(gitDir == "" || (gitCommonDir != gitDir && !Contains(gitDir, gitCommonDir))) {
		initialPaths = append(initialPaths, gitCommonDir)
	}

	newBackend := wr.mgr.newBackend
	if newBackend == nil {
		newBackend = defaultNewOSWatchBackend
	}
	backend, err := newBackend(initialPaths)
	if err != nil {
		wr.markDegraded(true)
		wr.runDegradedLoop()
		return
	}
	wr.backend = backend
	defer func() {
		if wr.backend != nil {
			_ = wr.backend.Close()
			wr.backend = nil
		}
	}()

	wr.registerGitDirs(gitDir, gitCommonDir)
	if !wr.backend.Recursive() {
		if !wr.addInitialWorkspaceDirs() {
			wr.markDegraded(true)
			_ = wr.backend.Close()
			wr.backend = nil
			wr.runDegradedLoop()
			return
		}
	}

	wr.mgr.mu.Lock()
	wr.ready = true
	degraded := wr.degraded || wr.partial
	subs := wr.snapshotSubsLocked()
	wr.mgr.mu.Unlock()
	if degraded {
		for _, sub := range subs {
			emitAsync(sub.emit, WorkspaceChangeEvent{Type: "workspace-changed", RootID: sub.rootID, Degraded: true})
		}
	}

	pendingDirs := make(map[string]struct{})
	pendingPaths := make(map[string]struct{})
	pendingRemoved := make(map[string]struct{})
	var pendingOverflow, pendingGitStatus, pendingGitRefs, pendingDegraded bool
	var floodMode bool

	var trailingTimer *time.Timer
	var maxWaitTimer *time.Timer
	var trailingCh <-chan time.Time
	var maxWaitCh <-chan time.Time

	stopTimers := func() {
		if trailingTimer != nil {
			trailingTimer.Stop()
			trailingTimer = nil
			trailingCh = nil
		}
		if maxWaitTimer != nil {
			maxWaitTimer.Stop()
			maxWaitTimer = nil
			maxWaitCh = nil
		}
	}
	defer stopTimers()

	scheduleFlush := func() {
		delay := wr.mgr.trailing
		if floodMode {
			delay = wr.mgr.floodQuiet
		}
		if trailingTimer == nil {
			trailingTimer = time.NewTimer(delay)
			trailingCh = trailingTimer.C
		} else {
			if !trailingTimer.Stop() {
				select {
				case <-trailingTimer.C:
				default:
				}
			}
			trailingTimer.Reset(delay)
			trailingCh = trailingTimer.C
		}
		if maxWaitTimer == nil {
			maxDelay := wr.mgr.maxWait
			if floodMode && wr.mgr.floodQuiet > maxDelay {
				maxDelay = wr.mgr.floodQuiet * 2
			}
			maxWaitTimer = time.NewTimer(maxDelay)
			maxWaitCh = maxWaitTimer.C
		}
	}

	enterFlood := func() {
		clear(pendingDirs)
		clear(pendingPaths)
		clear(pendingRemoved)
		pendingOverflow = true
		pendingGitStatus = true
		floodMode = true
	}

	flush := func() {
		stopTimers()
		if !pendingOverflow && !pendingGitStatus && !pendingGitRefs && !pendingDegraded &&
			len(pendingDirs) == 0 && len(pendingPaths) == 0 && len(pendingRemoved) == 0 {
			floodMode = false
			return
		}
		dirs := mapKeysSorted(pendingDirs)
		paths := mapKeysSorted(pendingPaths)
		removed := mapKeysSorted(pendingRemoved)
		ev := WorkspaceChangeEvent{
			Type:      "workspace-changed",
			Overflow:  pendingOverflow,
			Degraded:  pendingDegraded,
			Dirs:      dirs,
			Paths:     paths,
			Removed:   removed,
			GitStatus: pendingGitStatus,
			GitRefs:   pendingGitRefs,
		}
		clear(pendingDirs)
		clear(pendingPaths)
		clear(pendingRemoved)
		pendingOverflow = false
		pendingGitStatus = false
		pendingGitRefs = false
		pendingDegraded = false
		floodMode = false

		if ev.Overflow || len(ev.Dirs) > 0 || len(ev.Paths) > 0 || len(ev.Removed) > 0 {
			InvalidatePathCache(wr.canonical)
		}
		if ev.Overflow || ev.GitStatus || ev.GitRefs {
			InvalidateGitSummaryCache(wr.canonical)
		}
		wr.emitEvent(ev)
	}

	recordRel := func(rel string, removed bool) {
		if rel == "" || rel == "." {
			pendingDirs["."] = struct{}{}
			pendingGitStatus = true
			scheduleFlush()
			return
		}
		if floodMode {
			scheduleFlush()
			return
		}
		parent := path.Dir(rel)
		if parent == "" {
			parent = "."
		}
		pendingDirs[parent] = struct{}{}
		if removed {
			delete(pendingPaths, rel)
			pendingRemoved[rel] = struct{}{}
		} else {
			delete(pendingRemoved, rel)
			pendingPaths[rel] = struct{}{}
		}
		pendingGitStatus = true
		if len(pendingPaths)+len(pendingRemoved) >= wr.mgr.floodCap {
			enterFlood()
		}
		scheduleFlush()
	}

	for {
		var fsEvents <-chan osWatchEvent
		var fsErrors <-chan error
		if wr.backend != nil {
			fsEvents = wr.backend.Events()
			fsErrors = wr.backend.Errors()
		}
		select {
		case <-wr.stopCh:
			return
		case relDir := <-wr.hintCh:
			wr.handleHintDir(relDir)
		case note := <-wr.manualCh:
			if note.rel == "" {
				pendingOverflow = true
				pendingGitStatus = true
				scheduleFlush()
			} else {
				recordRel(note.rel, note.removed)
			}
		case ev, ok := <-fsEvents:
			if !ok {
				wr.backend = nil
				continue
			}
			if ev.overflow {
				if ev.path != "" {
					cleanOverflow := filepath.Clean(ev.path)
					_, isReftable := wr.reftableDirs[cleanOverflow]
					if !isReftable && cleanOverflow != wr.gitDir && cleanOverflow != wr.gitCommonDir {
						if relOS, err := filepath.Rel(wr.canonical, cleanOverflow); err == nil && filepath.IsLocal(relOS) {
							rel := filepath.ToSlash(relOS)
							if rel != "." && rel != ".git" && shouldIgnoreWatchRelPath(rel) {
								continue
							}
						}
					}
				}
				pendingOverflow = true
				pendingGitStatus = true
				pendingGitRefs = true
				scheduleFlush()
				continue
			}
			if !ev.create && !ev.write && !ev.remove && !ev.rename {
				continue
			}
			evPath := filepath.Clean(ev.path)
			parentDir := filepath.Dir(evPath)
			baseName := filepath.Base(evPath)

			// 1. Targeted .git metadata watching (zero recursion into .git/objects).
			if _, isReftable := wr.reftableDirs[parentDir]; isReftable {
				if baseName == "tables.list" && !ev.remove {
					pendingGitRefs = true
					pendingGitStatus = true
					scheduleFlush()
				}
				continue
			}
			if (wr.gitDir != "" && parentDir == wr.gitDir) || (wr.gitCommonDir != "" && parentDir == wr.gitCommonDir) {
				switch baseName {
				case "HEAD", "packed-refs":
					pendingGitRefs = true
					pendingGitStatus = true
					scheduleFlush()
				case "HEAD.lock":
					// Only react on lock removal (e.g. git reset --soft) to avoid firing while lock is held.
					if ev.remove {
						pendingGitRefs = true
						pendingGitStatus = true
						scheduleFlush()
					}
				case "index", "config", "config.worktree":
					pendingGitStatus = true
					scheduleFlush()
				}
				continue
			}

			// 2. Workspace directory/file event.
			relOS, err := filepath.Rel(wr.canonical, evPath)
			if err != nil || !filepath.IsLocal(relOS) {
				continue
			}
			rel := filepath.ToSlash(relOS)
			if rel == ".git" {
				if ev.create && wr.gitDir == "" {
					wr.attachGitWatches()
					pendingGitRefs = true
					pendingGitStatus = true
					scheduleFlush()
				}
				continue
			}
			if shouldIgnoreWatchRelPath(rel) {
				continue
			}

			if wr.backend != nil && !wr.backend.Recursive() {
				if ev.create {
					if info, lerr := os.Lstat(evPath); lerr == nil && info.IsDir() && info.Mode()&os.ModeSymlink == 0 && !isCloudOnlyInfo(info) {
						if !wr.addWorkspaceDir(evPath) {
							wr.markPartial()
							pendingDegraded = true
						}
					}
				} else if ev.remove || ev.rename {
					wr.removeWorkspaceDir(evPath)
				}
			}

			isRemoved := ev.remove || ev.rename
			if ev.create || ev.write {
				isRemoved = false
			}
			recordRel(rel, isRemoved)

		case _, ok := <-fsErrors:
			if !ok {
				wr.backend = nil
				continue
			}
			// Do not enter a retry storm on OS watch failure / queue overflow:
			// emit one degraded+overflow signal, close the broken OS watcher,
			// and keep serving explicit NotifyPath hints cleanly.
			wr.markDegraded(false)
			if wr.backend != nil {
				_ = wr.backend.Close()
				wr.backend = nil
			}
			wr.releaseAllDirs()
			pendingOverflow = true
			pendingDegraded = true
			pendingGitStatus = true
			pendingGitRefs = true
			flush()
			wr.runDegradedLoop()
			return
		case <-trailingCh:
			flush()
		case <-maxWaitCh:
			flush()
		}
	}
}

func (wr *watchedRoot) runDegradedLoop() {
	for {
		select {
		case <-wr.stopCh:
			return
		case <-wr.hintCh:
		case note := <-wr.manualCh:
			ev := WorkspaceChangeEvent{
				Type:      "workspace-changed",
				Degraded:  true,
				GitStatus: true,
			}
			if note.rel == "" {
				ev.Overflow = true
			} else {
				parent := path.Dir(note.rel)
				if parent == "" {
					parent = "."
				}
				ev.Dirs = []string{parent}
				if note.removed {
					ev.Removed = []string{note.rel}
				} else {
					ev.Paths = []string{note.rel}
				}
			}
			wr.emitEvent(ev)
		}
	}
}

func (wr *watchedRoot) markDegraded(notifyNow bool) {
	wr.mgr.mu.Lock()
	wr.ready = true
	wr.degraded = true
	subs := wr.snapshotSubsLocked()
	wr.mgr.mu.Unlock()
	if notifyNow {
		for _, sub := range subs {
			emitAsync(sub.emit, WorkspaceChangeEvent{Type: "workspace-changed", RootID: sub.rootID, Degraded: true})
		}
	}
}

func (wr *watchedRoot) markPartial() {
	wr.mgr.mu.Lock()
	wr.partial = true
	wr.mgr.mu.Unlock()
}

func (wr *watchedRoot) snapshotSubsLocked() []*watchSub {
	subs := make([]*watchSub, 0, len(wr.subs))
	for _, sub := range wr.subs {
		subs = append(subs, sub)
	}
	return subs
}

func (wr *watchedRoot) emitEvent(base WorkspaceChangeEvent) {
	wr.mgr.mu.Lock()
	subs := wr.snapshotSubsLocked()
	wr.mgr.mu.Unlock()
	for _, sub := range subs {
		ev, ok := filterEventForSubscriber(base, sub)
		if !ok {
			continue
		}
		sub.emit(ev)
	}
}

func filterEventForSubscriber(base WorkspaceChangeEvent, sub *watchSub) (WorkspaceChangeEvent, bool) {
	ev := base
	ev.RootID = sub.rootID
	if sub.filter == nil {
		return ev, true
	}
	if len(base.Paths) > 0 {
		filtered := make([]string, 0, len(base.Paths))
		for _, p := range base.Paths {
			if sub.filter(p) {
				filtered = append(filtered, p)
			}
		}
		ev.Paths = filtered
	}
	if len(base.Removed) > 0 {
		filtered := make([]string, 0, len(base.Removed))
		for _, p := range base.Removed {
			if sub.filter(p) {
				filtered = append(filtered, p)
			}
		}
		ev.Removed = filtered
	}
	if len(base.Dirs) > 0 {
		filtered := make([]string, 0, len(base.Dirs))
		for _, d := range base.Dirs {
			if d == "." || sub.filter(d) {
				filtered = append(filtered, d)
			}
		}
		ev.Dirs = filtered
	}
	if !ev.Overflow && !ev.Degraded && !ev.GitStatus && !ev.GitRefs &&
		len(ev.Dirs) == 0 && len(ev.Paths) == 0 && len(ev.Removed) == 0 {
		return WorkspaceChangeEvent{}, false
	}
	return ev, true
}

func (wr *watchedRoot) resolveGitDirs() (string, string) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	headOut, err := gitReadOnly(ctx, wr.canonical, "rev-parse", "--path-format=absolute", "--git-path", "HEAD")
	if err != nil {
		return "", ""
	}
	headPath := strings.TrimSpace(string(headOut))
	if headPath == "" {
		return "", ""
	}
	gitDir := filepath.Clean(filepath.Dir(headPath))
	if resolved, rerr := filepath.EvalSymlinks(gitDir); rerr == nil {
		gitDir = filepath.Clean(resolved)
	}
	commonOut, err := gitReadOnly(ctx, wr.canonical, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return gitDir, ""
	}
	commonDir := strings.TrimSpace(string(commonOut))
	if commonDir == "" {
		return gitDir, ""
	}
	if !filepath.IsAbs(commonDir) {
		commonDir = filepath.Join(wr.canonical, commonDir)
	}
	commonDir = filepath.Clean(commonDir)
	if resolved, rerr := filepath.EvalSymlinks(commonDir); rerr == nil {
		commonDir = filepath.Clean(resolved)
	}
	if commonDir == gitDir {
		commonDir = ""
	}
	return gitDir, commonDir
}

func (wr *watchedRoot) attachGitWatches() {
	if wr.backend == nil {
		return
	}
	gitDir, commonDir := wr.resolveGitDirs()
	wr.registerGitDirs(gitDir, commonDir)
}

func (wr *watchedRoot) registerGitDirs(gitDir, commonDir string) {
	if wr.backend == nil {
		return
	}
	if gitDir != "" {
		if err := wr.backend.AddPath(gitDir); err == nil {
			wr.gitDir = gitDir
			wr.tryWatchReftable(gitDir)
		}
	}
	if commonDir != "" && commonDir != wr.gitDir {
		if err := wr.backend.AddPath(commonDir); err == nil {
			wr.gitCommonDir = commonDir
			wr.tryWatchReftable(commonDir)
		}
	}
}

func (wr *watchedRoot) tryWatchReftable(base string) {
	if wr.backend == nil || base == "" {
		return
	}
	rt := filepath.Join(base, "reftable")
	if wr.backend.Recursive() {
		// Recursive backends already cover reftable if created now or later.
		wr.reftableDirs[rt] = struct{}{}
		return
	}
	info, err := os.Stat(rt)
	if err != nil || !info.IsDir() {
		return
	}
	if err := wr.backend.AddPath(rt); err == nil {
		wr.reftableDirs[rt] = struct{}{}
	}
}

func isKqueuePlatform() bool {
	switch runtime.GOOS {
	case "darwin", "freebsd", "openbsd", "netbsd", "dragonfly":
		return true
	default:
		return false
	}
}

func estimateKqueueDirFDs(dir string) int {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 1
	}
	return 1 + len(entries)
}

func (wr *watchedRoot) addInitialWorkspaceDirs() bool {
	if !wr.addWorkspaceDir(wr.canonical) {
		return false
	}
	queue := []string{wr.canonical}
	for len(queue) > 0 {
		select {
		case <-wr.stopCh:
			return true
		default:
		}
		dir := queue[0]
		queue = queue[1:]
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			name := entry.Name()
			if defaultWatchSkipDirs[name] || strings.HasPrefix(name, ".lever-save-") {
				continue
			}
			if entry.Type()&fs.ModeSymlink != 0 {
				continue
			}
			child := filepath.Join(dir, name)
			if info, lerr := os.Lstat(child); lerr != nil || info.Mode()&os.ModeSymlink != 0 || isCloudOnlyInfo(info) {
				continue
			}
			if !wr.addWorkspaceDir(child) {
				wr.markPartial()
				return true
			}
			queue = append(queue, child)
		}
	}
	return true
}

func (wr *watchedRoot) addWorkspaceDir(dir string) bool {
	if wr.backend == nil || wr.backend.Recursive() {
		return false
	}
	clean := filepath.Clean(dir)
	if _, exists := wr.watchedDirs[clean]; exists {
		return true
	}
	fileCost := 0
	if isKqueuePlatform() {
		fileCost = estimateKqueueDirFDs(clean)
	}
	wr.mgr.mu.Lock()
	atCap := len(wr.watchedDirs) >= wr.mgr.maxDirsRoot || wr.mgr.totalDirs >= wr.mgr.maxGlobalDirs
	if !atCap && fileCost > 0 {
		if (wr.mgr.maxFilesRoot > 0 && wr.rootFiles+fileCost > wr.mgr.maxFilesRoot) ||
			(wr.mgr.maxGlobalFiles > 0 && wr.mgr.totalFiles+fileCost > wr.mgr.maxGlobalFiles) {
			atCap = true
		}
	}
	if !atCap {
		wr.mgr.totalDirs++
		wr.mgr.totalFiles += fileCost
	}
	wr.mgr.mu.Unlock()
	if atCap {
		return false
	}
	if err := wr.backend.AddPath(clean); err != nil {
		wr.mgr.mu.Lock()
		wr.mgr.totalDirs--
		wr.mgr.totalFiles -= fileCost
		if wr.mgr.totalFiles < 0 {
			wr.mgr.totalFiles = 0
		}
		wr.mgr.mu.Unlock()
		return false
	}
	wr.watchedDirs[clean] = fileCost
	wr.rootFiles += fileCost
	if clean != wr.canonical {
		wr.dirOrder = append(wr.dirOrder, clean)
	}
	return true
}

func (wr *watchedRoot) handleHintDir(relDir string) {
	if wr.backend == nil || wr.backend.Recursive() {
		return
	}
	target := filepath.Clean(filepath.Join(wr.canonical, filepath.FromSlash(relDir)))
	if !Contains(wr.canonical, target) {
		return
	}
	if _, exists := wr.watchedDirs[target]; exists {
		return
	}
	info, err := os.Lstat(target)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || isCloudOnlyInfo(info) {
		return
	}
	if wr.addWorkspaceDir(target) {
		return
	}
	// Evict oldest non-root directory to stay strictly within FD caps.
	if len(wr.dirOrder) > 0 {
		oldest := wr.dirOrder[0]
		wr.removeWorkspaceDir(oldest)
		wr.addWorkspaceDir(target)
	}
}

func (wr *watchedRoot) removeWorkspaceDir(dir string) {
	clean := filepath.Clean(dir)
	fileCost, exists := wr.watchedDirs[clean]
	if !exists {
		return
	}
	if wr.backend != nil {
		_ = wr.backend.RemovePath(clean)
	}
	delete(wr.watchedDirs, clean)
	wr.rootFiles -= fileCost
	if wr.rootFiles < 0 {
		wr.rootFiles = 0
	}
	wr.dirOrder = slices.DeleteFunc(wr.dirOrder, func(item string) bool { return item == clean })
	wr.mgr.mu.Lock()
	if wr.mgr.totalDirs > 0 {
		wr.mgr.totalDirs--
	}
	wr.mgr.totalFiles -= fileCost
	if wr.mgr.totalFiles < 0 {
		wr.mgr.totalFiles = 0
	}
	wr.mgr.mu.Unlock()
}

func (wr *watchedRoot) releaseAllDirs() {
	n := len(wr.watchedDirs)
	files := wr.rootFiles
	if n == 0 && files == 0 {
		return
	}
	clear(wr.watchedDirs)
	wr.rootFiles = 0
	wr.dirOrder = nil
	wr.mgr.mu.Lock()
	wr.mgr.totalDirs -= n
	if wr.mgr.totalDirs < 0 {
		wr.mgr.totalDirs = 0
	}
	wr.mgr.totalFiles -= files
	if wr.mgr.totalFiles < 0 {
		wr.mgr.totalFiles = 0
	}
	wr.mgr.mu.Unlock()
}

func shouldIgnoreWatchRelPath(rel string) bool {
	if rel == "" || rel == "." {
		return false
	}
	for part := range strings.SplitSeq(rel, "/") {
		if defaultWatchSkipDirs[part] {
			return true
		}
		if strings.HasPrefix(part, ".lever-save-") {
			return true
		}
	}
	base := path.Base(rel)
	switch base {
	case ".DS_Store", "Thumbs.db":
		return true
	}
	if strings.HasSuffix(base, ".swp") || strings.HasSuffix(base, ".swx") || strings.HasSuffix(base, "~") {
		return true
	}
	return false
}

func cleanRelativePath(rel string) string {
	cleaned := strings.TrimSpace(strings.ReplaceAll(rel, "\\", "/"))
	if cleaned == "" || cleaned == "." {
		return "."
	}
	cleaned = path.Clean(cleaned)
	if cleaned == "." || strings.HasPrefix(cleaned, "../") || cleaned == ".." || strings.HasPrefix(cleaned, "/") {
		return ""
	}
	return cleaned
}

func canonicalFast(rootPath string) string {
	clean := filepath.Clean(rootPath)
	if resolved, err := filepath.EvalSymlinks(clean); err == nil {
		return filepath.Clean(resolved)
	}
	return clean
}

func isUNCPath(p string) bool {
	if runtime.GOOS != "windows" {
		return false
	}
	return strings.HasPrefix(p, `\\`) || strings.HasPrefix(p, "//")
}

func mapKeysSorted(m map[string]struct{}) []string {
	if len(m) == 0 {
		return nil
	}
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

func emitAsync(emit func(WorkspaceChangeEvent), ev WorkspaceChangeEvent) {
	go emit(ev)
}
