package app

import (
	"context"
	"database/sql"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"lever/internal/model"
	"lever/internal/store"
	"lever/internal/workspace"
)

func initWorktreeEnvTestRepo(t *testing.T, dir string) (string, string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	run("init", "-q")
	if err := os.WriteFile(filepath.Join(dir, ".gitignore"), []byte(".env\n.env.*\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", ".")
	run("-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "-qm", "Initial")
	head := run("rev-parse", "HEAD")
	gitDir, err := workspace.GitDir(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	return head, gitDir
}

func TestWorktreeSlotAllocationSyncEnvAndReuse(t *testing.T) {
	ctx := context.Background()
	root, err := workspace.Canonical(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(root, "repo")
	head, _ := initWorktreeEnvTestRepo(t, source)
	if err := os.WriteFile(filepath.Join(source, ".env"), []byte("SECRET=dev\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, ".env.local"), []byte("PORT=3000\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	a := openProjectTestApp(t, filepath.Join(root, "data"))

	agent, err := a.SaveAgent(ctx, model.Agent{
		Name: "Worker",
		Profile: model.Profile{
			Provider: "claude",
			Scope:    model.Scope{Roots: []model.Root{{ID: "r1", Path: source}}, PrimaryRootID: "r1"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Options preview must report SyncLocalEnv=true and discovered .env* files.
	opts, err := a.WorkingCopyOptions(ctx, agent.ID, ID())
	if err != nil {
		t.Fatal(err)
	}
	if len(opts.Groups) != 1 || !opts.Groups[0].SyncLocalEnv {
		t.Fatalf("expected SyncLocalEnv=true in options, got %+v", opts.Groups)
	}
	if !slices.Equal(opts.Groups[0].LocalEnvFiles, []string{".env", ".env.local"}) {
		t.Fatalf("unexpected LocalEnvFiles: %v", opts.Groups[0].LocalEnvFiles)
	}

	// Create two worktrees: should get slots 1 and 2 and copy .env*.
	wt1, err := a.CreateWorktree(ctx, agent.ID, model.CreateWorktree{
		ID:     ID(),
		Name:   "Feature A",
		Choice: model.CopyChoice{Source: source, Base: head},
	})
	if err != nil || !wt1.Ready {
		t.Fatalf("wt1 failed: %+v, err=%v", wt1, err)
	}
	if wt1.Slot != 1 {
		t.Fatalf("wt1.Slot = %d, want 1", wt1.Slot)
	}
	if !slices.Equal(wt1.SyncedFiles, []string{".env", ".env.local"}) {
		t.Fatalf("wt1.SyncedFiles = %v", wt1.SyncedFiles)
	}
	if raw, err := os.ReadFile(filepath.Join(wt1.Path, ".env")); err != nil || string(raw) != "SECRET=dev\n" {
		t.Fatalf("wt1 .env missing or wrong: %q (%v)", raw, err)
	}

	wt2, err := a.CreateWorktree(ctx, agent.ID, model.CreateWorktree{
		ID:     ID(),
		Name:   "Feature B",
		Choice: model.CopyChoice{Source: source, Base: head},
	})
	if err != nil || !wt2.Ready {
		t.Fatalf("wt2 failed: %+v, err=%v", wt2, err)
	}
	if wt2.Slot != 2 {
		t.Fatalf("wt2.Slot = %d, want 2", wt2.Slot)
	}

	// Primary repo path must yield empty worktree env; worktree subpaths yield full env.
	if info := a.WorktreeEnvForPath(ctx, source); len(info.Env) != 0 {
		t.Fatalf("expected empty env for primary repo, got %+v", info.Env)
	}
	env2 := a.WorktreeEnvForPath(ctx, filepath.Join(wt2.Path, "nested"))
	if env2.Env["LEVER_WORKTREE_SLOT"] != "2" || env2.Env["LEVER_PORT_OFFSET"] != "200" || env2.Env["LEVER_SOURCE_ROOT"] != source {
		t.Fatalf("unexpected WorktreeEnvForPath for wt2: %+v", env2.Env)
	}
	if dir := WorktreePromptDirective(env2); !strings.Contains(dir, "LEVER_PORT_OFFSET=200") || !strings.Contains(dir, source) {
		t.Fatalf("unexpected WorktreePromptDirective: %q", dir)
	}

	// Deleting wt1 must release slot 1 for reuse by the next worktree.
	if err := a.DeleteWorktree(ctx, agent.ID, wt1.ID); err != nil {
		t.Fatalf("DeleteWorktree wt1: %v", err)
	}

	// Disable local env sync on the Agent and create wt3: should reuse slot 1 without copying .env*.
	disabled := false
	agent.Profile.WorktreeSyncLocalEnv = &disabled
	agent, err = a.SaveAgent(ctx, agent)
	if err != nil {
		t.Fatal(err)
	}
	wt3, err := a.CreateWorktree(ctx, agent.ID, model.CreateWorktree{
		ID:     ID(),
		Name:   "No Env Sync",
		Choice: model.CopyChoice{Source: source, Base: head},
	})
	if err != nil || !wt3.Ready {
		t.Fatalf("wt3 failed: %+v, err=%v", wt3, err)
	}
	if wt3.Slot != 1 {
		t.Fatalf("expected wt3 to reuse freed slot 1, got %d", wt3.Slot)
	}
	if len(wt3.SyncedFiles) != 0 {
		t.Fatalf("expected no SyncedFiles when disabled, got %v", wt3.SyncedFiles)
	}
	if _, err := os.Lstat(filepath.Join(wt3.Path, ".env")); !os.IsNotExist(err) {
		t.Fatalf("expected .env not copied when WorktreeSyncLocalEnv=false")
	}

	// Simulate a legacy worktree row with Slot=0 and verify lazy slot backfill on lookup.
	if err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		cur, err := getCheckoutForOwner(ctx, tx, worktreeOwner{id: agent.ID}, wt3.ID)
		if err != nil {
			return err
		}
		cur.Slot = 0
		return updateCheckoutForOwner(ctx, tx, worktreeOwner{id: agent.ID}, cur)
	}); err != nil {
		t.Fatal(err)
	}
	backfilled := a.WorktreeEnvForScope(ctx, model.Scope{
		Roots:         []model.Root{{ID: "r1", Path: wt3.Path}},
		PrimaryRootID: "r1",
	})
	if backfilled.Checkout.Slot != 1 || backfilled.Env["LEVER_PORT_OFFSET"] != "100" {
		t.Fatalf("expected lazy slot backfill to assign slot 1, got %+v", backfilled)
	}
}

func TestCreateIssueWorkingCopySyncsEnvAndRunsSetupWithVars(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script setup test uses POSIX syntax")
	}
	ctx := context.Background()
	root, err := workspace.Canonical(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(root, "repo")
	_, gitDir := initWorktreeEnvTestRepo(t, source)
	if err := os.WriteFile(filepath.Join(source, ".env"), []byte("DB=local\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	a := openProjectTestApp(t, filepath.Join(root, "data"))

	setupCmd := `printf '%s|%s|%s' "$LEVER_SOURCE_ROOT" "$LEVER_WORKTREE_SLOT" "$LEVER_PORT_OFFSET" > .setup-ran`
	agent, err := a.SaveAgent(ctx, model.Agent{
		Name: "Builder",
		Profile: model.Profile{
			Provider:      "claude",
			Scope:         model.Scope{Roots: []model.Root{{ID: "r1", Path: source}}, PrimaryRootID: "r1"},
			WorktreeSetup: map[string]string{gitDir: setupCmd},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Non-read-only issue dispatch must create worktree, sync .env, and run WorktreeSetup with env vars.
	wcID, err := a.createIssueWorkingCopy(ctx, agent.ID, "issue-12345678", "Fix login flow", false)
	if err != nil || wcID == "" {
		t.Fatalf("createIssueWorkingCopy (rw): id=%q err=%v", wcID, err)
	}
	copies, err := a.WorkingCopies(ctx, agent.ID)
	if err != nil || len(copies) != 1 || len(copies[0].Checkouts) != 1 {
		t.Fatalf("unexpected working copies: %+v (%v)", copies, err)
	}
	wt := copies[0].Checkouts[0]
	if raw, err := os.ReadFile(filepath.Join(wt.Path, ".env")); err != nil || string(raw) != "DB=local\n" {
		t.Fatalf("expected .env synced in issue worktree, got %q (%v)", raw, err)
	}
	marker, err := os.ReadFile(filepath.Join(wt.Path, ".setup-ran"))
	if err != nil {
		t.Fatalf("expected WorktreeSetup to run for issue worktree: %v", err)
	}
	wantMarker := source + "|1|100"
	if string(marker) != wantMarker {
		t.Fatalf("setup marker = %q, want %q", string(marker), wantMarker)
	}

	// Read-only issue dispatch must still create worktree & sync .env, but skip WorktreeSetup.
	roID, err := a.createIssueWorkingCopy(ctx, agent.ID, "issue-readonly", "Audit auth", true)
	if err != nil || roID == "" {
		t.Fatalf("createIssueWorkingCopy (ro): id=%q err=%v", roID, err)
	}
	roGroup, err := store.Get[model.DirectoryGroup](ctx, a.Store.ReadDB(), "SELECT data FROM working_copies WHERE id=?", roID)
	if err != nil || len(roGroup.WorktreeIDs) != 1 {
		t.Fatalf("load ro group: %+v (%v)", roGroup, err)
	}
	roCheckout, err := getCheckoutForOwner(ctx, a.Store.ReadDB(), worktreeOwner{id: agent.ID}, roGroup.WorktreeIDs[0])
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(roCheckout.Path, ".setup-ran")); !os.IsNotExist(err) {
		t.Fatalf("expected WorktreeSetup skipped for read-only issue dispatch")
	}
}
