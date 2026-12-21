package app

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"lever/internal/model"
)

func initCaptureTestRepo(t *testing.T, initial string) string {
	t.Helper()
	dir := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		dir = resolved
	}
	run := func(args ...string) {
		t.Helper()
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s: %v", args, out, err)
		}
	}
	run("init", "-q")
	if err := os.WriteFile(filepath.Join(dir, "file.txt"), []byte(initial), 0600); err != nil {
		t.Fatal(err)
	}
	run("add", ".")
	run("-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-qm", "init")
	return dir
}

func TestCaptureChangesHonorsPreTurnCancelAndPreservesPostTurnOnCancel(t *testing.T) {
	repoA := initCaptureTestRepo(t, "a0\n")
	plain := t.TempDir()
	repoB := initCaptureTestRepo(t, "b0\n")

	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	skipped := &execution{
		ctx: canceled,
		run: model.Run{ID: "run-canceled"},
		session: model.Session{
			Scope: model.Scope{
				Roots: []model.Root{{ID: "a", Path: repoA}},
			},
		},
	}
	skipped.captureChanges(false)
	if len(skipped.run.Changes) != 0 {
		t.Fatalf("expected pre-turn capture to skip when canceled, got %+v", skipped.run.Changes)
	}

	ctx, stop := context.WithCancel(context.Background())
	execRun := &execution{
		ctx: ctx,
		run: model.Run{ID: "run-multi"},
		session: model.Session{
			Scope: model.Scope{
				Roots: []model.Root{
					{ID: "a", Path: repoA},
					{ID: "plain", Path: plain},
					{ID: "b", Path: repoB},
				},
			},
		},
	}
	execRun.captureChanges(false)
	if len(execRun.run.Changes) != 2 || execRun.run.Changes[0].Root.ID != "a" || execRun.run.Changes[1].Root.ID != "b" {
		t.Fatalf("unexpected multi-root order/filter: %+v", execRun.run.Changes)
	}
	if err := os.WriteFile(filepath.Join(repoB, "file.txt"), []byte("b1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	// Post-turn capture still records partial edits after the run is stopped.
	stop()
	execRun.captureChanges(true)
	if execRun.run.Changes[0].Error != "" || len(execRun.run.Changes[0].Files) != 0 {
		t.Fatalf("expected repoA unchanged, got %+v", execRun.run.Changes[0])
	}
	if execRun.run.Changes[1].Error != "" || len(execRun.run.Changes[1].Files) != 1 || execRun.run.Changes[1].Files[0].Path != "file.txt" {
		t.Fatalf("expected repoB change captured after cancel, got %+v", execRun.run.Changes[1])
	}
}

func TestCaptureChangesTracksEvidenceGoroutineOnShutdown(t *testing.T) {
	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repo := initCaptureTestRepo(t, "v0\n")

	execRun := &execution{
		app: a,
		ctx: a.ctx,
		run: model.Run{ID: "run-ev-shutdown"},
		session: model.Session{
			ID: "sess-ev-shutdown",
			Scope: model.Scope{
				PrimaryRootID: "r1",
				Roots:         []model.Root{{ID: "r1", Path: repo}},
			},
		},
	}
	execRun.captureChanges(false)
	if err := os.WriteFile(filepath.Join(repo, "file.txt"), []byte("v1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	// Run captureChanges(true) and immediately Close() concurrently; a.wg must track
	// the background stale-evidence goroutine so Close waits cleanly with no race.
	done := make(chan struct{})
	go func() {
		defer close(done)
		execRun.captureChanges(true)
	}()
	<-done
	if err := a.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// Calling captureChanges(true) after Close must not spawn or panic.
	execClosed := &execution{
		app: a,
		ctx: context.Background(),
		run: model.Run{ID: "run-after-close"},
		session: model.Session{
			ID: "sess-after-close",
			Scope: model.Scope{
				PrimaryRootID: "r1",
				Roots:         []model.Root{{ID: "r1", Path: repo}},
			},
		},
	}
	execClosed.captureChanges(false)
	execClosed.captureChanges(true)
}
