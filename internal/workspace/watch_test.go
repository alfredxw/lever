package workspace

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func newFastWatchManager() *WatchManager {
	m := NewWatchManager()
	m.trailing = 30 * time.Millisecond
	m.maxWait = 120 * time.Millisecond
	m.floodQuiet = 80 * time.Millisecond
	m.teardownGrace = 50 * time.Millisecond
	return m
}

func waitWatchReady(t *testing.T, mgr *WatchManager, root string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if mgr.IsCleanlyWatched(root) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("workspace watcher did not become ready")
}

func waitWatchEvent(t *testing.T, ch <-chan WorkspaceChangeEvent, match func(WorkspaceChangeEvent) bool) WorkspaceChangeEvent {
	t.Helper()
	deadline := time.After(4 * time.Second)
	for {
		select {
		case ev := <-ch:
			if match(ev) {
				return ev
			}
		case <-deadline:
			t.Fatal("timed out waiting for matching workspace change event")
		}
	}
}

func TestWatchManagerFileEventsIgnoreAndSubdir(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "node_modules", "pkg"), 0755); err != nil {
		t.Fatal(err)
	}
	mgr := newFastWatchManager()
	defer mgr.Close()

	events := make(chan WorkspaceChangeEvent, 32)
	unsub := mgr.Subscribe(root, WatchOptions{RootID: "r1"}, func(ev WorkspaceChangeEvent) {
		events <- ev
	})
	defer unsub()

	waitWatchReady(t, mgr, root)

	// Ignored temp file and node_modules file must not emit paths.
	if err := os.WriteFile(filepath.Join(root, ".lever-save-abc123"), []byte("tmp"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "node_modules", "pkg", "index.js"), []byte("ignored"), 0644); err != nil {
		t.Fatal(err)
	}

	// Normal file in root triggers Paths + Dirs + GitStatus.
	if err := os.WriteFile(filepath.Join(root, "hello.txt"), []byte("v1"), 0644); err != nil {
		t.Fatal(err)
	}
	ev := waitWatchEvent(t, events, func(e WorkspaceChangeEvent) bool {
		return slices.Contains(e.Paths, "hello.txt")
	})
	if ev.RootID != "r1" || !slices.Contains(ev.Dirs, ".") || !ev.GitStatus {
		t.Fatalf("unexpected root file event: %+v", ev)
	}
	for _, p := range ev.Paths {
		if strings.HasPrefix(p, ".lever-save-") || strings.Contains(p, "node_modules") {
			t.Fatalf("ignored path leaked into event: %q", p)
		}
	}

	// Creating a new subdirectory and writing inside it is dynamically watched.
	subDir := filepath.Join(root, "src")
	if err := os.MkdirAll(subDir, 0755); err != nil {
		t.Fatal(err)
	}
	waitWatchEvent(t, events, func(e WorkspaceChangeEvent) bool {
		return slices.Contains(e.Paths, "src")
	})
	if err := os.WriteFile(filepath.Join(subDir, "main.go"), []byte("package main\n"), 0644); err != nil {
		t.Fatal(err)
	}
	subEv := waitWatchEvent(t, events, func(e WorkspaceChangeEvent) bool {
		return slices.Contains(e.Paths, "src/main.go")
	})
	if !slices.Contains(subEv.Dirs, "src") {
		t.Fatalf("expected parent dir 'src' in %+v", subEv)
	}

	// Removing a file reports Removed.
	if err := os.Remove(filepath.Join(root, "hello.txt")); err != nil {
		t.Fatal(err)
	}
	waitWatchEvent(t, events, func(e WorkspaceChangeEvent) bool {
		return slices.Contains(e.Removed, "hello.txt")
	})
}

func TestWatchManagerGitMetadataEvents(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	root := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", root}, args...)...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Test",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Test",
			"GIT_COMMITTER_EMAIL=test@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, out)
		}
	}
	runGit("init", "-b", "main")
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("init\n"), 0644); err != nil {
		t.Fatal(err)
	}
	runGit("add", "README.md")
	runGit("commit", "-m", "initial")

	// kqueue must have registered the file before unlink. Include it in
	// the initial watch set instead of racing an asynchronous directory scan.
	lockPath := filepath.Join(root, ".git", "HEAD.lock")
	if err := os.WriteFile(lockPath, []byte("lock"), 0600); err != nil {
		t.Fatal(err)
	}

	mgr := newFastWatchManager()
	defer mgr.Close()

	events := make(chan WorkspaceChangeEvent, 32)
	unsub := mgr.Subscribe(root, WatchOptions{RootID: "git-root"}, func(ev WorkspaceChangeEvent) {
		events <- ev
	})
	defer unsub()
	waitWatchReady(t, mgr, root)

	// Removing .git/HEAD.lock (as in git reset --soft) must also trigger GitRefs.
	if err := os.Remove(lockPath); err != nil {
		t.Fatal(err)
	}
	waitWatchEvent(t, events, func(e WorkspaceChangeEvent) bool {
		return e.GitRefs
	})

	// Switching branches rewrites .git/HEAD -> must emit GitRefs + GitStatus.
	runGit("checkout", "-b", "feat/watch-test")
	waitWatchEvent(t, events, func(e WorkspaceChangeEvent) bool {
		return e.GitRefs && e.GitStatus
	})
}

func TestWatchManagerFloodCollapseAndFilter(t *testing.T) {
	root := t.TempDir()
	mgr := newFastWatchManager()
	mgr.floodCap = 8
	defer mgr.Close()

	filteredEvents := make(chan WorkspaceChangeEvent, 32)
	unsub := mgr.Subscribe(root, WatchOptions{
		RootID: "r1",
		Filter: func(rel string) bool {
			return filepath.Base(rel) != ".env"
		},
	}, func(ev WorkspaceChangeEvent) {
		filteredEvents <- ev
	})
	defer unsub()
	time.Sleep(80 * time.Millisecond)

	// Filter strips .env while allowing visible files.
	mgr.NotifyPath(root, ".env", false)
	mgr.NotifyPath(root, "visible.txt", false)
	ev := waitWatchEvent(t, filteredEvents, func(e WorkspaceChangeEvent) bool {
		return slices.Contains(e.Paths, "visible.txt")
	})
	if slices.Contains(ev.Paths, ".env") {
		t.Fatalf("filtered subscriber received blocked .env path: %+v", ev)
	}

	// Burst above floodCap collapses into a single overflow signal.
	for i := range 20 {
		mgr.NotifyPath(root, fmt.Sprintf("burst-%02d.txt", i), false)
	}
	overflowEv := waitWatchEvent(t, filteredEvents, func(e WorkspaceChangeEvent) bool {
		return e.Overflow
	})
	if len(overflowEv.Paths) != 0 || !overflowEv.GitStatus {
		t.Fatalf("expected clean overflow collapse, got %+v", overflowEv)
	}
}

func TestWatchManagerDirCapAndHintDir(t *testing.T) {
	root := t.TempDir()
	for _, d := range []string{"a", "b", "deep/nested"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0755); err != nil {
			t.Fatal(err)
		}
	}
	mgr := newFastWatchManager()
	// Exercise non-recursive directory-cap eviction and HintDir explicitly on
	// all platforms (macOS defaults to recursive FSEvents, which needs no cap).
	mgr.newBackend = newFSNotifyBackend
	mgr.maxDirsRoot = 2 // root + 1 subdir -> forces partial mode
	defer mgr.Close()

	events := make(chan WorkspaceChangeEvent, 32)
	unsub := mgr.Subscribe(root, WatchOptions{RootID: "r1"}, func(ev WorkspaceChangeEvent) {
		events <- ev
	})
	defer unsub()

	// Should report Degraded because maxDirsRoot was exceeded during initial BFS.
	waitWatchEvent(t, events, func(e WorkspaceChangeEvent) bool {
		return e.Degraded
	})

	// Hinting deep/nested evicts an older subdir and begins delivering events for it.
	mgr.HintDir(root, "deep/nested")
	time.Sleep(80 * time.Millisecond)

	if err := os.WriteFile(filepath.Join(root, "deep", "nested", "note.md"), []byte("hi"), 0644); err != nil {
		t.Fatal(err)
	}
	waitWatchEvent(t, events, func(e WorkspaceChangeEvent) bool {
		return slices.Contains(e.Paths, "deep/nested/note.md")
	})

	// Verify IsCleanlyWatched is false when partial, and true for a non-partial root.
	if mgr.IsCleanlyWatched(root) {
		t.Fatal("partial watched root must not report IsCleanlyWatched=true")
	}

	fullRoot := t.TempDir()
	unsubFull := mgr.Subscribe(fullRoot, WatchOptions{RootID: "r2"}, func(WorkspaceChangeEvent) {})
	defer unsubFull()
	waitWatchReady(t, mgr, fullRoot)

	// Ensure context-based GitSummary invalidation does not panic on non-git dirs.
	InvalidateGitSummaryCache(fullRoot)
	_, _ = GitSummary(context.Background(), struct {
		ID   string `json:"id"`
		Path string `json:"path"`
	}{ID: "r2", Path: fullRoot})
}

func countOpenFDs(t *testing.T) (int, bool) {
	t.Helper()
	entries, err := os.ReadDir("/dev/fd")
	if err != nil {
		return 0, false
	}
	return len(entries), true
}

func TestWatchManagerNoFDLeakOnRecycle(t *testing.T) {
	baseline, ok := countOpenFDs(t)
	if !ok {
		t.Skip("/dev/fd unavailable on this platform")
	}

	root := t.TempDir()
	for d := range 10 {
		dir := filepath.Join(root, fmt.Sprintf("dir-%02d", d))
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
		for f := range 20 {
			p := filepath.Join(dir, fmt.Sprintf("file-%02d.txt", f))
			if err := os.WriteFile(p, []byte("hello"), 0644); err != nil {
				t.Fatal(err)
			}
		}
	}

	checkBackend := func(t *testing.T, name string, factory func([]string) (osWatchBackend, error), cycles int, expectLowActiveFDs bool) {
		t.Helper()
		before, _ := countOpenFDs(t)
		for range cycles {
			mgr := newFastWatchManager()
			mgr.teardownGrace = 0
			mgr.newBackend = factory
			unsub := mgr.Subscribe(root, WatchOptions{RootID: name}, func(WorkspaceChangeEvent) {})
			waitWatchReady(t, mgr, root)
			if expectLowActiveFDs {
				active, _ := countOpenFDs(t)
				// 200 files + 10 dirs: FSEvents must not open per-file FDs.
				if delta := active - before; delta > 16 {
					unsub()
					mgr.Close()
					t.Fatalf("%s opened too many active FDs: before=%d active=%d delta=%d", name, before, active, delta)
				}
			}
			unsub()
			mgr.Close()
		}
		after, _ := countOpenFDs(t)
		// Allow a tiny tolerance for incidental runtime FDs while strictly
		// catching any per-watcher/per-file FD leak (200+ FDs per cycle).
		if delta := after - before; delta > 10 {
			t.Fatalf("%s leaked FDs across %d recycle cycles: before=%d after=%d delta=%d (baseline=%d)", name, cycles, before, after, delta, baseline)
		}
	}

	t.Run("default", func(t *testing.T) {
		probe, err := defaultNewOSWatchBackend([]string{root})
		if err != nil {
			t.Fatal(err)
		}
		isRecursive := probe.Recursive()
		_ = probe.Close()
		checkBackend(t, "default", defaultNewOSWatchBackend, 10, isRecursive)
	})
	t.Run("fsnotify", func(t *testing.T) {
		checkBackend(t, "fsnotify", newFSNotifyBackend, 8, false)
	})
}

func TestWatchManagerRecursiveAndSkippedAncestorPath(t *testing.T) {
	// Place the workspace inside an ancestor named "build" (which is in
	// defaultWatchSkipDirs) to verify pre-filtering only inspects paths
	// relative to the watched root.
	root := filepath.Join(t.TempDir(), "build", "project")
	deepDir := filepath.Join(root, "deep", "nested", "leaf")
	for _, d := range []string{"a", "b", "c", deepDir} {
		target := d
		if !filepath.IsAbs(target) {
			target = filepath.Join(root, d)
		}
		if err := os.MkdirAll(target, 0755); err != nil {
			t.Fatal(err)
		}
	}

	mgr := newFastWatchManager()
	// Set a small dir cap; recursive backends (macOS FSEvents) ignore it and
	// stay cleanly watched across arbitrarily deep directories.
	mgr.maxDirsRoot = 2
	defer mgr.Close()

	events := make(chan WorkspaceChangeEvent, 32)
	unsub := mgr.Subscribe(root, WatchOptions{RootID: "r1"}, func(ev WorkspaceChangeEvent) {
		events <- ev
	})
	defer unsub()

	probe, err := defaultNewOSWatchBackend([]string{root})
	if err != nil {
		t.Fatal(err)
	}
	isRecursive := probe.Recursive()
	_ = probe.Close()

	if isRecursive {
		waitWatchReady(t, mgr, root)
		if err := os.WriteFile(filepath.Join(deepDir, "note.txt"), []byte("deep"), 0644); err != nil {
			t.Fatal(err)
		}
		ev := waitWatchEvent(t, events, func(e WorkspaceChangeEvent) bool {
			return slices.Contains(e.Paths, "deep/nested/leaf/note.txt")
		})
		if ev.Degraded {
			t.Fatalf("recursive backend must not mark root degraded: %+v", ev)
		}
	} else {
		// Non-recursive fallback marks root partial once initial BFS finishes.
		waitWatchEvent(t, events, func(e WorkspaceChangeEvent) bool {
			return e.Degraded
		})
	}

	// Root-level file inside .../build/project must always be delivered.
	if err := os.WriteFile(filepath.Join(root, "top.txt"), []byte("ok"), 0644); err != nil {
		t.Fatal(err)
	}
	waitWatchEvent(t, events, func(e WorkspaceChangeEvent) bool {
		return slices.Contains(e.Paths, "top.txt")
	})
}

func TestWatchManagerRapidRenameAndDelete(t *testing.T) {
	root := t.TempDir()
	mgr := newFastWatchManager()
	defer mgr.Close()

	events := make(chan WorkspaceChangeEvent, 32)
	unsub := mgr.Subscribe(root, WatchOptions{RootID: "r1"}, func(ev WorkspaceChangeEvent) {
		events <- ev
	})
	defer unsub()
	waitWatchReady(t, mgr, root)

	src := filepath.Join(root, "alpha.txt")
	dst := filepath.Join(root, "beta.txt")
	if err := os.WriteFile(src, []byte("v1"), 0644); err != nil {
		t.Fatal(err)
	}
	waitWatchEvent(t, events, func(e WorkspaceChangeEvent) bool {
		return slices.Contains(e.Paths, "alpha.txt")
	})

	if err := os.Rename(src, dst); err != nil {
		t.Fatal(err)
	}
	var sawRemovedAlpha, sawAddedBeta bool
	deadline := time.After(4 * time.Second)
	for !(sawRemovedAlpha && sawAddedBeta) {
		select {
		case ev := <-events:
			if slices.Contains(ev.Removed, "alpha.txt") {
				sawRemovedAlpha = true
			}
			if slices.Contains(ev.Paths, "beta.txt") {
				sawAddedBeta = true
			}
		case <-deadline:
			t.Fatalf("timed out waiting for rename events (removedAlpha=%v addedBeta=%v)", sawRemovedAlpha, sawAddedBeta)
		}
	}

	// Rapid create + write + remove exercises FSEvents flag coalescing
	// (ItemCreated | ItemModified | ItemRemoved on the same path).
	ephemeral := filepath.Join(root, "ephemeral.txt")
	if err := os.WriteFile(ephemeral, []byte("v1"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ephemeral, []byte("v2"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(ephemeral); err != nil {
		t.Fatal(err)
	}
	waitWatchEvent(t, events, func(e WorkspaceChangeEvent) bool {
		return slices.Contains(e.Removed, "ephemeral.txt")
	})
}
