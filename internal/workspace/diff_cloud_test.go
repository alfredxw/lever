package workspace

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"lever/internal/model"
)

func newTempRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		dir = resolved
	}
	runGit(t, dir, "init", "-q")
	return dir
}

func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %s: %v", args, out, err)
	}
	return strings.TrimSpace(string(out))
}

func stubCloudOnly(t *testing.T, cloudPaths ...string) {
	t.Helper()
	origInfo := isCloudOnlyInfo
	origRepo := repoMayHaveCloudOnlyFiles
	t.Cleanup(func() {
		isCloudOnlyInfo = origInfo
		repoMayHaveCloudOnlyFiles = origRepo
	})

	targets := make([]os.FileInfo, 0, len(cloudPaths))
	for _, p := range cloudPaths {
		info, err := os.Lstat(p)
		if err != nil {
			t.Fatalf("lstat %s: %v", p, err)
		}
		targets = append(targets, info)
	}
	repoMayHaveCloudOnlyFiles = func(string) bool { return true }
	isCloudOnlyInfo = func(info os.FileInfo) bool {
		if info == nil {
			return false
		}
		for _, target := range targets {
			if os.SameFile(info, target) {
				return true
			}
		}
		return false
	}
}

func makeUnreadable(t *testing.T, paths ...string) {
	t.Helper()
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		return
	}
	for _, p := range paths {
		if err := os.Chmod(p, 0); err != nil {
			t.Fatalf("chmod 0 %s: %v", p, err)
		}
		path := p
		t.Cleanup(func() { _ = os.Chmod(path, 0600) })
	}
}

func TestCaptureTreeSkipsCloudOnlyFiles(t *testing.T) {
	repo := newTempRepo(t)
	write := func(rel, content string) string {
		t.Helper()
		full := filepath.Join(repo, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		return full
	}

	cloudTracked := write("cloud-tracked.pdf", "initial cloud tracked\n")
	write("local.txt", "before\n")
	write("deleted.txt", "bye\n")
	cloudGlob := write("a*[b]?:c.txt", "glob tracked\n")
	sibling := write("a1b:c.txt", "sibling before\n")
	nestedCloud := write("nested/cloud.bin", "nested initial\n")
	write("nested/note.md", "nested before\n")
	runGit(t, repo, "add", ".")
	runGit(t, repo, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-qm", "init")

	// Modify stat metadata on cloud-tracked files so Git would have to open them if not excluded.
	future := time.Now().Add(2 * time.Second)
	for _, p := range []string{cloudTracked, cloudGlob, nestedCloud} {
		if err := os.WriteFile(p, []byte("different size content\n"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, future, future); err != nil {
			t.Fatal(err)
		}
	}
	untrackedCloud := write("untracked-cloud.pdf", "untracked cloud payload\n")
	nestedUntrackedCloud := write("nested/untracked-cloud.png", "nested untracked cloud\n")

	stubCloudOnly(t, cloudTracked, cloudGlob, untrackedCloud, nestedCloud, nestedUntrackedCloud)
	makeUnreadable(t, cloudTracked, cloudGlob, untrackedCloud, nestedCloud, nestedUntrackedCloud)

	ctx := context.Background()
	root := model.Root{ID: "r1", Path: repo}
	cap1, err := BeginTurnCapture(ctx, root, t.TempDir())
	if err != nil {
		t.Fatalf("BeginTurnCapture failed: %v", err)
	}

	write("local.txt", "after\n")
	if err := os.WriteFile(sibling, []byte("sibling after\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(repo, "deleted.txt")); err != nil {
		t.Fatal(err)
	}
	write("new 中文.txt", "created\n")

	change, compressed, err := FinishTurnCapture(ctx, cap1)
	if err != nil || change.Error != "" {
		t.Fatalf("FinishTurnCapture failed: err=%v change=%+v", err, change)
	}
	if !change.Available || len(compressed) == 0 {
		t.Fatalf("expected materialized patch, got available=%v len=%d", change.Available, len(compressed))
	}
	got := map[string]string{}
	for _, f := range change.Files {
		got[f.Path] = f.Status
	}
	want := map[string]string{
		"local.txt":   "M",
		"a1b:c.txt":   "M",
		"deleted.txt": "D",
		"new 中文.txt":  "A",
	}
	if len(got) != len(want) {
		t.Fatalf("unexpected diff files: got %+v, want %+v", got, want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Fatalf("file %q status = %q, want %q", k, got[k], v)
		}
	}

	// Subdirectory root also excludes its cloud-only entries without opening them.
	nestedRoot := model.Root{ID: "r2", Path: filepath.Join(repo, "nested")}
	nestedCap, err := BeginTurnCapture(ctx, nestedRoot, t.TempDir())
	if err != nil {
		t.Fatalf("BeginTurnCapture nested failed: %v", err)
	}
	write("nested/note.md", "nested after\n")
	nestedChange, nestedCompressed, err := FinishTurnCapture(ctx, nestedCap)
	if err != nil || nestedChange.Error != "" {
		t.Fatalf("FinishTurnCapture nested failed: err=%v change=%+v", err, nestedChange)
	}
	if !nestedChange.Available || len(nestedCompressed) == 0 || len(nestedChange.Files) != 1 || nestedChange.Files[0].Path != "note.md" {
		t.Fatalf("unexpected nested diff files: %+v", nestedChange)
	}
}

func TestCaptureTreeUnbornAllCloudOnly(t *testing.T) {
	repo := newTempRepo(t)
	cloudFile := filepath.Join(repo, "only.pdf")
	if err := os.WriteFile(cloudFile, []byte("cloud\n"), 0600); err != nil {
		t.Fatal(err)
	}
	stubCloudOnly(t, cloudFile)
	makeUnreadable(t, cloudFile)

	cap, err := BeginTurnCapture(context.Background(), model.Root{ID: "r", Path: repo}, t.TempDir())
	if err != nil {
		t.Fatalf("BeginTurnCapture on unborn repo failed: %v", err)
	}
	defer cap.Close()
	empty, err := readOnlyEmptyTree(context.Background(), repo)
	if err != nil {
		t.Fatal(err)
	}
	if cap.BeforeTree != empty {
		t.Fatalf("tree = %s, want empty tree %s", cap.BeforeTree, empty)
	}
}

func TestCaptureTreeRejectsCloudOnlyIndex(t *testing.T) {
	repo := newTempRepo(t)
	if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("a\n"), 0600); err != nil {
		t.Fatal(err)
	}
	runGit(t, repo, "add", ".")
	indexPath := runGit(t, repo, "rev-parse", "--path-format=absolute", "--git-path", "index")

	stubCloudOnly(t, indexPath)
	makeUnreadable(t, indexPath)

	cap, err := BeginTurnCapture(context.Background(), model.Root{ID: "r", Path: repo}, t.TempDir())
	cap.Close()
	if !errors.Is(err, ErrCloudOnlyIndex) {
		t.Fatalf("expected ErrCloudOnlyIndex, got %v", err)
	}
}

func TestTurnCaptureAndWorkingDiffZeroGitPollution(t *testing.T) {
	repo := newTempRepo(t)
	if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("hello\n"), 0600); err != nil {
		t.Fatal(err)
	}
	runGit(t, repo, "add", ".")
	runGit(t, repo, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-qm", "init")

	listGitObjects := func() map[string]struct{} {
		t.Helper()
		out := map[string]struct{}{}
		objRoot := filepath.Join(repo, ".git", "objects")
		_ = filepath.WalkDir(objRoot, func(p string, d os.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				rel, _ := filepath.Rel(objRoot, p)
				out[rel] = struct{}{}
			}
			return nil
		})
		return out
	}
	beforeObjs := listGitObjects()

	// Add a dirty tracked edit, a small untracked file, an oversized untracked binary,
	// and an unborn nested git repository.
	if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("dirty\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "small.txt"), []byte("small\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "huge.bin"), make([]byte, maxCaptureUntrackedFileBytes+64), 0600); err != nil {
		t.Fatal(err)
	}
	nestedRepo := filepath.Join(repo, "unborn-nested")
	if err := os.MkdirAll(nestedRepo, 0700); err != nil {
		t.Fatal(err)
	}
	runGit(t, nestedRepo, "init", "-q")

	// Read-only working diff must write zero objects to .git/objects.
	ctx := context.Background()
	working, err := Diff(ctx, repo, "working", "", "", DiffOptions{})
	if err != nil {
		t.Fatalf("working diff failed: %v", err)
	}
	if len(working.Files) != 2 {
		t.Fatalf("expected 2 working files (a.txt + small.txt, skipping huge.bin), got %+v", working.Files)
	}
	single, err := Diff(ctx, repo, "working", "", "", DiffOptions{Path: "small.txt"})
	if err != nil || !strings.Contains(single.Patch, "+small") {
		t.Fatalf("single-file working diff failed: err=%v res=%+v", err, single)
	}

	// Turn capture must write zero refs and zero objects into user .git.
	tempParent := t.TempDir()
	cap, err := BeginTurnCapture(ctx, model.Root{ID: "root", Path: repo}, tempParent)
	if err != nil {
		t.Fatalf("BeginTurnCapture failed: %v", err)
	}
	if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("after turn\n"), 0600); err != nil {
		t.Fatal(err)
	}
	change, compressed, err := FinishTurnCapture(ctx, cap)
	if err != nil || change.Error != "" {
		t.Fatalf("FinishTurnCapture failed: err=%v change=%+v", err, change)
	}
	if !change.Available || !change.Truncated || len(change.Files) != 1 || change.Files[0].Path != "a.txt" {
		t.Fatalf("unexpected turn capture change: %+v", change)
	}
	patch, err := DecompressPatch(compressed, turnDiffEncodingGzip)
	if err != nil || !strings.Contains(patch, "-dirty") || !strings.Contains(patch, "+after turn") {
		t.Fatalf("unexpected decompressed patch: err=%v patch=%s", err, patch)
	}
	stored, err := StoredTurnDiff(patch, change.Files, change.Truncated, "")
	if err != nil || len(stored.Files) != 1 || stored.Patch != patch {
		t.Fatalf("StoredTurnDiff failed: err=%v res=%+v", err, stored)
	}
	if _, err := StoredTurnDiff(patch, change.Files, change.Truncated, "missing.txt"); err == nil {
		t.Fatal("expected error for missing file")
	}

	// Verify zero refs/lever/* and zero new objects in .git/objects, and quarantine cleaned up.
	if refs := runGit(t, repo, "for-each-ref", "refs/lever/"); refs != "" {
		t.Fatalf("expected zero refs/lever/*, got %q", refs)
	}
	afterObjs := listGitObjects()
	for obj := range afterObjs {
		if _, existed := beforeObjs[obj]; !existed {
			t.Fatalf("leaked object into user .git/objects: %s", obj)
		}
	}
	if entries, err := os.ReadDir(tempParent); err != nil || len(entries) != 0 {
		t.Fatalf("expected quarantine temp dir empty after finish, got %v (%v)", entries, err)
	}

	// Verify PruneLegacyTurnRefs removes ONLY refs/lever/turns/* and leaves user refs intact.
	headTree := runGit(t, repo, "rev-parse", "HEAD^{tree}")
	runGit(t, repo, "update-ref", "refs/lever/turns/run-1/abc/before", headTree)
	runGit(t, repo, "update-ref", "refs/lever/turns/run-1/abc/after", headTree)
	runGit(t, repo, "update-ref", "refs/tags/keep-me", runGit(t, repo, "rev-parse", "HEAD"))
	removed, err := PruneLegacyTurnRefs(ctx, repo)
	if err != nil || removed != 2 {
		t.Fatalf("PruneLegacyTurnRefs = (%d, %v), want (2, nil)", removed, err)
	}
	if refs := runGit(t, repo, "for-each-ref", "refs/lever/turns/"); refs != "" {
		t.Fatalf("expected legacy refs removed, got %q", refs)
	}
	if tag := runGit(t, repo, "for-each-ref", "refs/tags/keep-me"); tag == "" {
		t.Fatal("user tag ref was unexpectedly removed")
	}
}

func TestGitSummarySkipsCloudOnlyFilesAndObjects(t *testing.T) {
	repo := newTempRepo(t)
	tracked := filepath.Join(repo, "tracked.txt")
	if err := os.WriteFile(tracked, []byte("one\ntwo\n"), 0600); err != nil {
		t.Fatal(err)
	}
	runGit(t, repo, "add", ".")
	runGit(t, repo, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-qm", "init")
	blobOID := runGit(t, repo, "rev-parse", "HEAD:tracked.txt")
	blobPath := filepath.Join(repo, ".git", "objects", blobOID[:2], blobOID[2:])

	// Untracked cloud-only file is counted without reading its contents.
	untrackedCloud := filepath.Join(repo, "cloud.txt")
	if err := os.WriteFile(untrackedCloud, []byte("line1\nline2\n"), 0600); err != nil {
		t.Fatal(err)
	}
	untrackedLocal := filepath.Join(repo, "local.txt")
	if err := os.WriteFile(untrackedLocal, []byte("a\nb\nc\n"), 0600); err != nil {
		t.Fatal(err)
	}
	stubCloudOnly(t, untrackedCloud)
	makeUnreadable(t, untrackedCloud)

	summary, err := GitSummary(context.Background(), model.Root{ID: "r", Path: repo})
	if err != nil {
		t.Fatalf("GitSummary failed with cloud-only untracked file: %v", err)
	}
	if summary.Files != 2 || summary.Additions != 3 || !summary.Truncated {
		t.Fatalf("unexpected untracked summary: %+v", summary)
	}

	// Deleted tracked file whose loose HEAD blob is cloud-only skips tracked numstat cleanly.
	if err := os.Remove(tracked); err != nil {
		t.Fatal(err)
	}
	stubCloudOnly(t, untrackedCloud, blobPath)
	makeUnreadable(t, blobPath)

	summary, err = GitSummary(context.Background(), model.Root{ID: "r", Path: repo})
	if err != nil {
		t.Fatalf("GitSummary failed with cloud-only blob: %v", err)
	}
	if summary.Files != 3 || summary.Additions != 3 || summary.Deletions != 0 || !summary.Truncated {
		t.Fatalf("unexpected tracked cloud-only summary: %+v", summary)
	}
}

func TestPlatformMayHaveCloudOnlyFiles(t *testing.T) {
	if runtime.GOOS != "darwin" {
		return
	}
	if platformMayHaveCloudOnlyFiles(t.TempDir()) {
		t.Fatal("expected local temp dir not to be flagged as cloud-synced")
	}
	for _, p := range []string{
		"/Users/<user>/Library/Mobile Documents/iCloud~md~obsidian/Documents/Notes",
		"/Users/<user>/Library/CloudStorage/OneDrive-Personal/Vault",
	} {
		if !platformMayHaveCloudOnlyFiles(p) {
			t.Fatalf("expected %q to be flagged as cloud-synced", p)
		}
	}
}
