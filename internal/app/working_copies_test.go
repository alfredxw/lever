package app

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"lever/internal/model"
	"lever/internal/store"
	"lever/internal/workspace"
)

func TestMigrateDirectoryGroupsKeepsSharedCheckoutAndSessionScope(t *testing.T) {
	ctx := context.Background()
	root, err := workspace.Canonical(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	source, target := filepath.Join(root, "repo"), filepath.Join(root, "checkout")
	oldNotes, newNotes := filepath.Join(root, "old-notes"), filepath.Join(root, "new-notes")
	for _, dir := range []string{source, oldNotes, newNotes} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", source}, args...)...)
		output, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, output)
		}
		return strings.TrimSpace(string(output))
	}
	git("init", "-q")
	git("-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "--allow-empty", "-qm", "Initial")
	git("worktree", "add", "-qb", "legacy", target)
	common, err := workspace.GitDir(ctx, source)
	if err != nil {
		t.Fatal(err)
	}

	dir := filepath.Join(root, "data")
	s, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	open := true
	t.Cleanup(func() {
		if open {
			_ = s.Close()
		}
	})
	agent := model.Agent{ID: ID(), Name: "Migrated Agent", Profile: model.Profile{Scope: model.Scope{
		Roots: []model.Root{{ID: "repo", Path: source}, {ID: "notes", Path: newNotes}}, PrimaryRootID: "repo",
	}}}
	chat := model.Chat{ID: ID(), AgentID: agent.ID}
	ownerID, borrowerID := ID(), ID()
	session := model.Session{
		ID: ID(), ChatID: chat.ID, AgentID: agent.ID, Kind: "topic", WorkingCopyID: ownerID,
		Scope: model.Scope{Roots: []model.Root{{ID: "repo", Path: target}, {ID: "notes", Path: oldNotes}}, PrimaryRootID: "repo"},
	}
	execSQL := func(query string, args ...any) {
		t.Helper()
		if _, err := s.DB.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	execSQL("INSERT INTO agents(id,data) VALUES(?,?)", agent.ID, store.JSON(agent))
	execSQL("INSERT INTO chats(id,agent_id,data) VALUES(?,?,?)", chat.ID, agent.ID, store.JSON(chat))
	execSQL("INSERT INTO sessions(id,chat_id,kind,data) VALUES(?,?,?,?)", session.ID, chat.ID, session.Kind, store.JSON(session))
	checkout := model.CopyCheckout{Source: source, Path: target, GitDir: common, Branch: "legacy", Ready: true}
	for _, id := range []string{borrowerID, ownerID} {
		name := "Borrowed"
		if id == ownerID {
			checkout.Base = git("rev-parse", "HEAD")
			name = "Original group"
		}
		data := map[string]any{
			"id": id, "agentId": agent.ID, "name": name, "state": "ready",
			"checkouts": []model.CopyCheckout{checkout}, "roots": session.Roots, "primaryRootId": session.PrimaryRootID,
		}
		execSQL("INSERT INTO working_copies(id,agent_id,data) VALUES(?,?,?)", id, agent.ID, store.JSON(data))
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	open = false

	a, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	copies, err := a.WorkingCopies(ctx, agent.ID)
	if err != nil || len(copies) != 2 {
		t.Fatalf("groups: %+v, %v", copies, err)
	}
	if !slices.Equal(copies[0].WorktreeIDs, copies[1].WorktreeIDs) || len(copies[0].WorktreeIDs) != 1 {
		t.Fatalf("expected one shared checkout: %+v", copies)
	}
	checkouts, err := a.Worktrees(ctx, agent.ID)
	if err != nil || len(checkouts) != 1 || checkouts[0].Base == "" || checkouts[0].Path != target {
		t.Fatalf("expected an owned checkout at the original path: %+v, %v", checkouts, err)
	}
	future, err := a.selectGroup(ctx, a.Store.DB, agent, ownerID)
	if err != nil || future.Roots[0].Path != target || future.Roots[1].Path != newNotes {
		t.Fatalf("expected the current default notes in a new topic: %+v, %v", future.Scope, err)
	}
	if err := a.DeleteWorkingCopy(ctx, agent.ID, ownerID); err != nil {
		t.Fatal(err)
	}
	saved, err := store.Get[model.Session](ctx, a.Store.DB, "SELECT data FROM sessions WHERE id=?", session.ID)
	if err != nil || saved.WorkingCopyID != ownerID || saved.WorkingCopyName != "Original group" {
		t.Fatalf("historical binding: %+v, %v", saved, err)
	}
	scope, _, err := a.UseScope(ctx, agent.ID, session.ID, "", false)
	if err != nil || !slices.Equal(scope.Roots, session.Roots) {
		t.Fatalf("historical scope: %+v, %v", scope, err)
	}
	if err := a.DeleteWorktree(ctx, agent.ID, checkouts[0].ID); err == nil || !strings.Contains(err.Error(), "Borrowed") {
		t.Fatalf("expected the other group's reference to protect the checkout, got %v", err)
	}
}

func TestWorktreeLifecycleCleanupIgnoredForceAndBranch(t *testing.T) {
	ctx := context.Background()
	root, err := workspace.Canonical(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repo := filepath.Join(root, "billing-repo")
	if err := os.Mkdir(repo, 0o700); err != nil {
		t.Fatal(err)
	}
	runGit := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		output, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, output)
		}
		return strings.TrimSpace(string(output))
	}
	runGit(repo, "init", "-q")
	if err := os.WriteFile(filepath.Join(repo, ".gitignore"), []byte("node_modules/\n.env*\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "main.txt"), []byte("v1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".env.local"), []byte("SAME=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGit(repo, "add", ".gitignore", "main.txt")
	runGit(repo, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "-qm", "Initial")
	headSHA := runGit(repo, "rev-parse", "HEAD")

	dataDir := filepath.Join(root, "data")
	a, err := Open(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()

	agent := model.Agent{
		ID:   ID(),
		Name: "Billing Agent",
		Profile: model.Profile{
			Scope: model.Scope{
				Roots:         []model.Root{{ID: "r1", Path: repo}},
				PrimaryRootID: "r1",
			},
		},
	}
	if _, err := a.Store.DB.ExecContext(ctx, "INSERT INTO agents(id,data) VALUES(?,?)", agent.ID, store.JSON(agent)); err != nil {
		t.Fatal(err)
	}

	// 1. Create a managed worktree, populate ignored node_modules + unique .env.extra,
	// verify removal succeeds without --force and auto-deletes empty managed branch.
	reqID1 := ID()
	wt1, err := a.CreateWorktree(ctx, agent.ID, model.CreateWorktree{
		ID:     reqID1,
		Name:   "Billing Split",
		Choice: model.CopyChoice{Source: repo, Base: headSHA},
	})
	if err != nil || !wt1.Ready {
		t.Fatalf("CreateWorktree wt1: %+v, err=%v", wt1, err)
	}
	if !strings.HasPrefix(wt1.Branch, "lever/billing-split-") {
		t.Fatalf("expected readable managed branch name, got %q", wt1.Branch)
	}
	if err := os.MkdirAll(filepath.Join(wt1.Path, "node_modules", "pkg"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt1.Path, "node_modules", "pkg", "index.js"), []byte("module.exports = 1;\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt1.Path, ".env.local"), []byte("SAME=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt1.Path, ".env.extra"), []byte("SECRET=2\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	check1, err := a.InspectWorktreeRemoval(ctx, agent.ID, wt1.ID)
	if err != nil {
		t.Fatalf("InspectWorktreeRemoval wt1: %v", err)
	}
	if !check1.CanRemove || check1.RequiresForce || check1.DirtyFiles != 0 {
		t.Fatalf("expected ignored node_modules/.env to be removable without force, got %+v", check1)
	}
	if !slices.Equal(check1.UniqueIgnoredConfigs, []string{".env.extra"}) {
		t.Fatalf("expected unique ignored env [.env.extra], got %v", check1.UniqueIgnoredConfigs)
	}

	res1, err := a.DeleteWorktreeOptions(ctx, agent.ID, wt1.ID, false)
	if err != nil {
		t.Fatalf("DeleteWorktreeOptions wt1 (with node_modules): %v", err)
	}
	if res1.DeletedBranch != wt1.Branch || res1.PreservedBranch != "" {
		t.Fatalf("expected empty branch %q to be deleted, got %+v", wt1.Branch, res1)
	}
	if _, statErr := os.Lstat(wt1.Path); !os.IsNotExist(statErr) {
		t.Fatalf("expected wt1 path %q to be moved away immediately, statErr=%v", wt1.Path, statErr)
	}
	if out := runGit(repo, "branch", "--list", wt1.Branch); out != "" {
		t.Fatalf("expected deleted branch to be gone from git branch, got %q", out)
	}

	// 2. Create a second worktree, make an unmerged commit AND leave uncommitted edits:
	// normal delete must fail; force delete must succeed while preserving the unmerged branch.
	reqID2 := ID()
	wt2, err := a.CreateWorktree(ctx, agent.ID, model.CreateWorktree{
		ID:     reqID2,
		Name:   "Keep Unmerged",
		Choice: model.CopyChoice{Source: repo, Base: headSHA},
	})
	if err != nil || !wt2.Ready {
		t.Fatalf("CreateWorktree wt2: %+v, err=%v", wt2, err)
	}
	if err := os.WriteFile(filepath.Join(wt2.Path, "feature.txt"), []byte("committed work\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGit(wt2.Path, "add", "feature.txt")
	runGit(wt2.Path, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "-qm", "Feature commit")
	if err := os.WriteFile(filepath.Join(wt2.Path, "wip.txt"), []byte("uncommitted\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	check2, err := a.InspectWorktreeRemoval(ctx, agent.ID, wt2.ID)
	if err != nil {
		t.Fatalf("InspectWorktreeRemoval wt2: %v", err)
	}
	if !check2.CanRemove || !check2.RequiresForce || check2.DirtyFiles != 1 || check2.UnmergedCommits != 1 {
		t.Fatalf("expected dirty=1 unmerged=1 requiresForce=true, got %+v", check2)
	}
	if _, err := a.DeleteWorktreeOptions(ctx, agent.ID, wt2.ID, false); err == nil {
		t.Fatal("expected non-force delete on dirty worktree to fail")
	}
	res2, err := a.DeleteWorktreeOptions(ctx, agent.ID, wt2.ID, true)
	if err != nil {
		t.Fatalf("DeleteWorktreeOptions wt2 force=true: %v", err)
	}
	if res2.PreservedBranch != wt2.Branch || res2.DeletedBranch != "" {
		t.Fatalf("expected unmerged branch %q to be preserved, got %+v", wt2.Branch, res2)
	}
	if out := runGit(repo, "branch", "--list", wt2.Branch); out == "" {
		t.Fatalf("expected preserved unmerged branch %q to still exist", wt2.Branch)
	}

	// 3. Verify a "worktrees" event was persisted through Store.Write.
	var wtEvents int
	if err := a.Store.ReadDB().QueryRowContext(ctx, "SELECT COUNT(*) FROM events WHERE json_extract(data,'$.type')='worktrees'").Scan(&wtEvents); err != nil {
		t.Fatal(err)
	}
	if wtEvents == 0 {
		t.Fatal("expected worktrees events to be emitted on Store.Write")
	}
}
