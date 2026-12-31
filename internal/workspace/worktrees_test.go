package workspace

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"lever/internal/model"
)

func TestSyncIgnoredEnvFilesSafetyAndRemovalParity(t *testing.T) {
	ctx := context.Background()
	root, err := Canonical(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(root, "repo")
	wtPath := filepath.Join(root, "wt")
	outsideSecret := filepath.Join(root, "outside-secret.txt")
	if err := os.MkdirAll(source, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(outsideSecret, []byte("TOP_SECRET=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	runGit := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}

	runGit(source, "init", "-q")
	if err := os.WriteFile(filepath.Join(source, ".gitignore"), []byte(".env\n.env.*\n!.env.example\nnode_modules/\ndist/\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, ".env.example"), []byte("PORT=3000\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(source, "apps", "web"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, "apps", "web", "README.md"), []byte("ok\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(source, "add", ".")
	runGit(source, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-qm", "init")
	baseSHA := runGit(source, "rev-parse", "HEAD")

	// Ignored local env files to be copied.
	if err := os.WriteFile(filepath.Join(source, ".env"), []byte("API_KEY=local-dev\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, "apps", "web", ".env.local"), []byte("NEXT_PUBLIC_PORT=3000\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	// Excluded directory env file must be ignored.
	if err := os.MkdirAll(filepath.Join(source, "node_modules", "pkg"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, "node_modules", "pkg", ".env"), []byte("NOPE=1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Oversized file (> 1 MiB) must be ignored.
	if err := os.WriteFile(filepath.Join(source, ".env.huge"), bytes.Repeat([]byte("a"), maxEnvCompareBytes+10), 0o600); err != nil {
		t.Fatal(err)
	}
	// Symlink escaping repository must be ignored.
	if runtime.GOOS != "windows" {
		if err := os.Symlink(outsideSecret, filepath.Join(source, ".env.symlink")); err != nil {
			t.Fatal(err)
		}
	}

	listed := ListIgnoredEnvFiles(ctx, source)
	want := []string{".env", "apps/web/.env.local"}
	if !slices.Equal(listed, want) {
		t.Fatalf("ListIgnoredEnvFiles = %v, want %v", listed, want)
	}

	commonDir, err := GitDir(ctx, source)
	if err != nil {
		t.Fatal(err)
	}
	copy := model.CopyCheckout{
		Source: source,
		GitDir: commonDir,
		Path:   wtPath,
		Branch: "lever/test-env",
		Base:   baseSHA,
	}
	if err := PrepareCheckout(ctx, copy); err != nil {
		t.Fatalf("PrepareCheckout: %v", err)
	}

	synced, err := SyncIgnoredEnvFiles(ctx, source, wtPath)
	if err != nil {
		t.Fatalf("SyncIgnoredEnvFiles: %v", err)
	}
	if !slices.Equal(synced, want) {
		t.Fatalf("synced = %v, want %v", synced, want)
	}

	// Verify content and permissions.
	gotEnv, err := os.ReadFile(filepath.Join(wtPath, ".env"))
	if err != nil || string(gotEnv) != "API_KEY=local-dev\n" {
		t.Fatalf("copied .env mismatch: %q (%v)", gotEnv, err)
	}
	if runtime.GOOS != "windows" {
		st, err := os.Stat(filepath.Join(wtPath, ".env"))
		if err != nil {
			t.Fatal(err)
		}
		if st.Mode().Perm() != 0o600 {
			t.Fatalf("expected .env mode 0600, got %o", st.Mode().Perm())
		}
	}
	if _, err := os.Lstat(filepath.Join(wtPath, ".env.symlink")); !os.IsNotExist(err) {
		t.Fatalf("symlink .env.symlink should not have been copied")
	}
	if _, err := os.Lstat(filepath.Join(wtPath, ".env.huge")); !os.IsNotExist(err) {
		t.Fatalf("oversized .env.huge should not have been copied")
	}
	if _, err := os.Lstat(filepath.Join(wtPath, "node_modules", "pkg", ".env")); !os.IsNotExist(err) {
		t.Fatalf("node_modules .env should not have been copied")
	}

	// Idempotent second run must not overwrite or report already-present files.
	syncedAgain, err := SyncIgnoredEnvFiles(ctx, source, wtPath)
	if err != nil {
		t.Fatalf("second SyncIgnoredEnvFiles: %v", err)
	}
	if len(syncedAgain) != 0 {
		t.Fatalf("expected idempotent sync to skip existing files, got %v", syncedAgain)
	}

	// Unmodified copied .env files should not trigger unique-env removal warning.
	check, err := InspectCheckoutRemoval(ctx, copy)
	if err != nil {
		t.Fatalf("InspectCheckoutRemoval: %v", err)
	}
	if len(check.UniqueIgnoredConfigs) != 0 {
		t.Fatalf("expected no unique env warning for unmodified copies, got %v", check.UniqueIgnoredConfigs)
	}

	// Once edited in the worktree, removal check must flag the modified .env file.
	if err := os.WriteFile(filepath.Join(wtPath, ".env"), []byte("API_KEY=changed-in-wt\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	check, err = InspectCheckoutRemoval(ctx, copy)
	if err != nil {
		t.Fatalf("InspectCheckoutRemoval after edit: %v", err)
	}
	if !slices.Equal(check.UniqueIgnoredConfigs, []string{".env"}) {
		t.Fatalf("expected modified .env in unique env warning, got %v", check.UniqueIgnoredConfigs)
	}
}

func newCleanupRepo(t *testing.T) string {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	repo := newTempRepo(t)
	runGit(t, repo, "config", "user.name", "Test")
	runGit(t, repo, "config", "user.email", "test@example.invalid")
	return repo
}

func TestCleanupManagedBranchPreservesUniqueMergeResolution(t *testing.T) {
	repo := newCleanupRepo(t)
	git := func(args ...string) string { return runGit(t, repo, args...) }
	git("commit", "--allow-empty", "-qm", "base")
	base := git("rev-parse", "HEAD")
	write := func(name string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(repo, name), []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
		git("add", name)
	}
	write("shared")
	git("commit", "-qm", "main patch")
	side := git("commit-tree", "HEAD^{tree}", "-p", base, "-m", "equivalent patch")
	copy := model.CopyCheckout{GitDir: repo, Base: base, Branch: "lever/test"}
	git("branch", copy.Branch, side)
	if result := cleanupManagedBranch(context.Background(), copy); result.DeletedBranch != copy.Branch {
		t.Fatalf("equivalent patch should still be cleaned up: %+v", result)
	}

	// Both parents' changes are on main, but the merge itself adds a file.
	other := git("commit-tree", "HEAD^{tree}", "-p", base, "-m", "another equivalent patch")
	write("resolution")
	merge := git("commit-tree", git("write-tree"), "-p", side, "-p", other, "-m", "merge with resolution")
	git("branch", copy.Branch, merge)
	if result := cleanupManagedBranch(context.Background(), copy); result.PreservedBranch != copy.Branch {
		t.Fatalf("lost merge-only work: %+v", result)
	}
	if got := git("rev-parse", copy.Branch); got != merge {
		t.Fatalf("branch moved to %s, want %s", got, merge)
	}
}

func TestCleanupManagedBranchDistinguishesIndentation(t *testing.T) {
	repo := newCleanupRepo(t)
	git := func(args ...string) string { return runGit(t, repo, args...) }
	write := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(repo, name), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
		git("add", name)
	}
	const start = "def run(ok):\n    if ok:\n        prepare()\n"
	const end = "    return 0\n"
	// A driver that silently prefers our side must not decide branch deletion.
	git("config", "merge.keep-target.driver", "true")
	write(".gitattributes", "worker.py merge=keep-target\n")
	write("worker.py", start+end)
	git("commit", "-qm", "base")
	base := git("rev-parse", "HEAD")
	write("worker.py", start+"        publish()\n"+end)
	guarded := git("commit-tree", git("write-tree"), "-p", base, "-m", "only publish when ok")
	write("worker.py", start+"    publish()\n"+end)
	git("commit", "-qm", "always publish")
	equivalent := git("commit-tree", "HEAD^{tree}", "-p", base, "-m", "same patch")
	write("README", "unrelated change\n")
	git("commit", "-qm", "advance main")

	ctx := context.Background()
	copy := model.CopyCheckout{GitDir: git("rev-parse", "--absolute-git-dir"), Base: base, Branch: "lever/test", Source: repo}
	git("update-ref", "refs/remotes/origin/trunk", base)
	git("symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/trunk")
	if got := branchCleanupTargets(ctx, copy.GitDir); !slices.Equal(got, []string{git("rev-parse", "HEAD"), base}) {
		t.Fatalf("expected local and symbolic remote targets once each, got %v", got)
	}
	objects := git("count-objects", "-v")
	git("branch", copy.Branch, equivalent)
	t.Run("equivalent patch after main advances", func(t *testing.T) {
		for _, key := range []string{"GIT_DIR", "GIT_COMMON_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_OBJECT_DIRECTORY"} {
			t.Setenv(key, filepath.Join(repo, "nonexistent"))
		}
		if result := cleanupManagedBranch(ctx, copy); result.DeletedBranch != copy.Branch {
			t.Fatalf("equivalent patch should still be cleaned up: %+v", result)
		}
	})
	git("branch", copy.Branch, guarded)
	if result := cleanupManagedBranch(ctx, copy); result.PreservedBranch != copy.Branch {
		t.Fatalf("lost indentation-sensitive change: %+v", result)
	}
	if got := git("count-objects", "-v"); got != objects {
		t.Fatalf("merge check changed source objects: before %s, after %s", objects, got)
	}
	copy.Path = filepath.Join(filepath.Dir(repo), "checkout")
	git("worktree", "add", "-q", copy.Path, copy.Branch)
	draft := filepath.Join(copy.Path, "worker.py")
	if err := os.WriteFile(draft, []byte("uncommitted edits\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := RemoveCheckout(ctx, copy, "", false); err != ErrCheckoutDirty {
		t.Fatalf("expected dirty worktree protection, got %v", err)
	}
	if data, err := os.ReadFile(draft); err != nil || string(data) != "uncommitted edits\n" {
		t.Fatalf("lost uncommitted edits: %q, %v", data, err)
	}
	if got := git("rev-parse", copy.Branch); got != guarded {
		t.Fatalf("branch moved to %s, want %s", got, guarded)
	}
}
