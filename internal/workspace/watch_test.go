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

	// Wait briefly for initial watcher registration.
	time.Sleep(80 * time.Millisecond)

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

	mgr := newFastWatchManager()
	defer mgr.Close()

	events := make(chan WorkspaceChangeEvent, 32)
	unsub := mgr.Subscribe(root, WatchOptions{RootID: "git-root"}, func(ev WorkspaceChangeEvent) {
		events <- ev
	})
	defer unsub()
	time.Sleep(120 * time.Millisecond)

	// Switching branches rewrites .git/HEAD -> must emit GitRefs + GitStatus.
	runGit("checkout", "-b", "feat/watch-test")
	waitWatchEvent(t, events, func(e WorkspaceChangeEvent) bool {
		return e.GitRefs && e.GitStatus
	})

	// Removing .git/HEAD.lock (as in git reset --soft) must also trigger GitRefs.
	lockPath := filepath.Join(root, ".git", "HEAD.lock")
	if err := os.WriteFile(lockPath, []byte("lock"), 0600); err != nil {
		t.Fatal(err)
	}
	time.Sleep(30 * time.Millisecond)
	if err := os.Remove(lockPath); err != nil {
		t.Fatal(err)
	}
	waitWatchEvent(t, events, func(e WorkspaceChangeEvent) bool {
		return e.GitRefs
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
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if mgr.IsCleanlyWatched(fullRoot) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !mgr.IsCleanlyWatched(fullRoot) {
		t.Fatal("expected small watched root to report IsCleanlyWatched=true")
	}

	// Ensure context-based GitSummary invalidation does not panic on non-git dirs.
	InvalidateGitSummaryCache(fullRoot)
	_, _ = GitSummary(context.Background(), struct {
		ID   string `json:"id"`
		Path string `json:"path"`
	}{ID: "r2", Path: fullRoot})
}
