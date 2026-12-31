package workspace

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"lever/internal/model"
)

const (
	WorktreeTrashDirName      = ".trash"
	maxUniqueIgnoredEnvReport = 10
	maxEnvCompareBytes        = 1 << 20 // 1 MiB
	maxSyncedEnvFiles         = 64
	maxSyncedEnvTotalBytes    = 8 << 20 // 8 MiB
)

var (
	ErrCheckoutDirty  = errors.New("worktree has uncommitted changes")
	trashEntryPattern = regexp.MustCompile(`^wt-\d+-[0-9a-f]{8}$`)
)

func CheckoutRoot(ctx context.Context, dir string) (string, error) {
	root, _, err := repository(ctx, dir)
	if err != nil {
		return "", err
	}
	return Canonical(root)
}

func GitDir(ctx context.Context, dir string) (string, error) {
	value, err := git(ctx, dir, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return "", err
	}
	return Canonical(strings.TrimSuffix(string(value), "\n"))
}

// ManagedWorktreeBranch builds a human-readable, Git-valid managed branch name
// (e.g. "lever/billing-split-9a3f8c") while staying collision-free via the
// request ID prefix and multi-repo slot index.
func ManagedWorktreeBranch(name, requestID string, slot int) string {
	var slug strings.Builder
	lastDash := false
	for _, r := range strings.ToLower(strings.TrimSpace(name)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			slug.WriteRune(r)
			lastDash = false
		} else if !lastDash && slug.Len() > 0 {
			slug.WriteByte('-')
			lastDash = true
		}
		if slug.Len() >= 32 {
			break
		}
	}
	label := strings.Trim(slug.String(), "-")
	if label == "" {
		label = "worktree"
	}
	cleanID := strings.ReplaceAll(strings.ToLower(strings.TrimSpace(requestID)), "-", "")
	shortID := cleanID
	if len(shortID) > 6 {
		shortID = shortID[:6]
	}
	if shortID == "" {
		shortID = "wt"
	}
	branch := "lever/" + label + "-" + shortID
	if slot > 1 {
		branch += "-" + strconv.Itoa(slot)
	}
	return branch
}

func CheckoutOptions(ctx context.Context, dir string) (string, []model.GitCommit, []model.GitCheckout, error) {
	head, err := revision(ctx, dir, "HEAD")
	if err != nil {
		head = ""
	}
	bases := []model.GitCommit{}
	seenSubjects := map[string]bool{}
	if head != "" {
		bases = append(bases, model.GitCommit{Hash: head, Subject: "HEAD"})
		seenSubjects["HEAD"] = true
	}
	appendRefs := func(prefix string) error {
		refs, err := gitReadOnly(ctx, dir, "for-each-ref", "--format=%(objectname)%00%(refname:lstrip=2)%00%(symref)", prefix)
		if err != nil {
			return err
		}
		for line := range strings.SplitSeq(strings.TrimSuffix(string(refs), "\n"), "\n") {
			if line == "" {
				continue
			}
			parts := strings.SplitN(line, "\x00", 3)
			if len(parts) < 2 {
				continue
			}
			sha, name := parts[0], parts[1]
			symref := ""
			if len(parts) == 3 {
				symref = parts[2]
			}
			// Skip symbolic aliases like origin/HEAD.
			if symref != "" || sha == "" || name == "" || seenSubjects[name] {
				continue
			}
			seenSubjects[name] = true
			bases = append(bases, model.GitCommit{Hash: sha, Subject: name})
		}
		return nil
	}
	if err := appendRefs("refs/heads"); err != nil {
		return "", nil, nil, err
	}
	_ = appendRefs("refs/remotes")

	checkouts, err := worktrees(ctx, dir)
	if err != nil {
		return "", nil, nil, err
	}
	existing := []model.GitCheckout{}
	for _, item := range checkouts {
		if path, err := Canonical(item.Path); err == nil && !item.unavailable {
			existing = append(existing, model.GitCheckout{Path: path, Branch: item.Branch})
		}
	}
	return head, bases, existing, nil
}

type checkoutEntry struct {
	model.GitCheckout
	head        string
	unavailable bool
	locked      bool
}

func worktrees(ctx context.Context, dir string) ([]checkoutEntry, error) {
	b, err := gitReadOnly(ctx, dir, "worktree", "list", "--porcelain", "-z")
	if err != nil {
		return nil, err
	}
	var result []checkoutEntry
	for record := range strings.SplitSeq(strings.TrimSuffix(string(b), "\x00\x00"), "\x00\x00") {
		var entry checkoutEntry
		for line := range strings.SplitSeq(record, "\x00") {
			key, value, _ := strings.Cut(line, " ")
			switch key {
			case "worktree":
				cleaned := filepath.Clean(value)
				if canonical, err := Canonical(cleaned); err == nil {
					entry.Path = canonical
				} else {
					entry.Path = cleaned
				}
			case "HEAD":
				entry.head = value
			case "branch":
				entry.Branch = strings.TrimPrefix(value, "refs/heads/")
			case "detached":
				entry.Branch = "HEAD"
			case "locked":
				entry.locked = true
			case "prunable", "bare":
				entry.unavailable = true
			}
		}
		if entry.Path != "" {
			result = append(result, entry)
		}
	}
	return result, nil
}

func sameWorktreePath(a, b string) bool {
	if a == b {
		return true
	}
	ca, errA := Canonical(a)
	cb, errB := Canonical(b)
	if errA == nil && errB == nil {
		return ca == cb
	}
	return filepath.Clean(a) == filepath.Clean(b)
}

func registeredCheckout(ctx context.Context, copy model.CopyCheckout) (*checkoutEntry, []checkoutEntry, error) {
	entries, err := worktrees(ctx, copy.GitDir)
	if err != nil {
		return nil, nil, err
	}
	for i := range entries {
		if sameWorktreePath(entries[i].Path, copy.Path) {
			return &entries[i], entries, nil
		}
	}
	return nil, entries, nil
}

func PrepareCheckout(ctx context.Context, copy model.CopyCheckout) error {
	entry, _, err := registeredCheckout(ctx, copy)
	if err != nil {
		return err
	}
	if entry != nil && !entry.unavailable {
		if copy.Base != "" && entry.Branch != copy.Branch {
			return errors.New("the planned worktree is on a different branch")
		}
		return ValidateCheckout(ctx, copy)
	}
	if copy.Base == "" {
		return errors.New("selected checkout is unavailable")
	}
	if entry != nil {
		// Self-heal prunable records left behind after a directory was removed
		// externally, rather than forcing the user to run `git worktree prune`.
		_, _ = git(ctx, copy.GitDir, "worktree", "prune")
		entry, _, err = registeredCheckout(ctx, copy)
		if err != nil {
			return err
		}
		if entry != nil {
			return errors.New("Git still lists a missing checkout; repair it with Git before retrying")
		}
	}
	if err := os.MkdirAll(filepath.Dir(copy.Path), 0700); err != nil {
		return err
	}
	args := []string{"worktree", "add", "-b", copy.Branch, "--", copy.Path, copy.Base}
	if branch, err := revision(ctx, copy.GitDir, "refs/heads/"+copy.Branch); err == nil {
		if branch != copy.Base {
			return errors.New("the planned branch already points to another commit")
		}
		args = []string{"worktree", "add", "--", copy.Path, copy.Branch}
	}
	if _, err := git(ctx, copy.GitDir, args...); err != nil {
		return err
	}
	return ValidateCheckout(ctx, copy)
}

func ValidateCheckout(ctx context.Context, copy model.CopyCheckout) error {
	path, err := Canonical(copy.Path)
	if err != nil || path != copy.Path {
		return fmt.Errorf("checkout is unavailable: %s", copy.Path)
	}
	root, err := CheckoutRoot(ctx, path)
	if err != nil || root != path {
		return fmt.Errorf("checkout was replaced: %s", copy.Path)
	}
	dir, err := GitDir(ctx, path)
	if err != nil || dir != copy.GitDir {
		return fmt.Errorf("checkout belongs to a different repository: %s", copy.Path)
	}
	return nil
}

func ValidateOwnedCheckout(ctx context.Context, copy model.CopyCheckout) error {
	entry, _, err := registeredCheckout(ctx, copy)
	if err != nil {
		return err
	}
	if entry == nil || entry.unavailable || entry.Branch != copy.Branch {
		return fmt.Errorf("expected worktree %s on branch %s", copy.Path, copy.Branch)
	}
	return ValidateCheckout(ctx, copy)
}

func isDangerousRemovalPath(worktreePath, repoSource string, entries []checkoutEntry) string {
	cleanTarget := filepath.Clean(worktreePath)
	if cleanTarget == "" || cleanTarget == "." {
		return "refusing to delete an empty worktree path"
	}
	if sameWorktreePath(cleanTarget, repoSource) {
		return "refusing to delete the primary repository checkout"
	}
	if filepath.Dir(cleanTarget) == cleanTarget {
		return "refusing to delete a filesystem root directory"
	}
	if Contains(cleanTarget, repoSource) {
		return "refusing to delete a directory containing the primary repository"
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		if canonicalHome, err := Canonical(home); err == nil {
			home = canonicalHome
		}
		if Contains(cleanTarget, home) {
			return "refusing to delete a directory containing the home directory"
		}
	}
	for _, entry := range entries {
		if sameWorktreePath(entry.Path, cleanTarget) {
			continue
		}
		if Contains(cleanTarget, entry.Path) {
			return fmt.Sprintf("worktree contains another registered worktree: %s", entry.Path)
		}
	}
	return ""
}

func countPorcelainStatusEntries(raw []byte) int {
	if len(raw) == 0 {
		return 0
	}
	parts := bytes.Split(raw, []byte{0})
	count := 0
	for i := 0; i < len(parts); i++ {
		entry := parts[i]
		if len(entry) < 3 {
			continue
		}
		count++
		// Rename/copy entries in `status --porcelain -z` emit a second NUL-terminated path.
		if entry[0] == 'R' || entry[0] == 'C' || entry[1] == 'R' || entry[1] == 'C' {
			i++
		}
	}
	return count
}

func isIgnoredEnvCandidate(rel string) bool {
	slash := filepath.ToSlash(rel)
	for seg := range strings.SplitSeq(slash, "/") {
		switch seg {
		case ".git", "node_modules", "vendor", "target", "dist", "build", ".next", ".venv", "__pycache__":
			return false
		}
	}
	base := filepath.Base(rel)
	return base == ".env" || strings.HasPrefix(base, ".env.")
}

func regularFilesEqual(a, b string) bool {
	stA, err := os.Lstat(a)
	if err != nil || !stA.Mode().IsRegular() || stA.Size() > maxEnvCompareBytes {
		return false
	}
	stB, err := os.Lstat(b)
	if err != nil || !stB.Mode().IsRegular() || stB.Size() != stA.Size() {
		return false
	}
	dataA, okA := readBoundedRegularFile(a, maxEnvCompareBytes)
	if !okA {
		return false
	}
	dataB, okB := readBoundedRegularFile(b, maxEnvCompareBytes)
	if !okB {
		return false
	}
	return bytes.Equal(dataA, dataB)
}

func readBoundedRegularFile(path string, maxBytes int64) ([]byte, bool) {
	f, err := os.Open(path)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil || int64(len(data)) > maxBytes {
		return nil, false
	}
	return data, true
}

func hasSymlinkSegment(root, rel string) bool {
	if !filepath.IsLocal(rel) {
		return true
	}
	cur := root
	for seg := range strings.SplitSeq(filepath.ToSlash(rel), "/") {
		if seg == "" || seg == "." {
			continue
		}
		cur = filepath.Join(cur, seg)
		info, err := os.Lstat(cur)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return false
			}
			return true
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return true
		}
	}
	return false
}

// ListIgnoredEnvFiles returns sorted repo-relative paths of gitignored local
// .env / .env.* regular files eligible to be copied into a newly created
// worktree. Large dependency/build directories, symlinks, and oversized files
// are excluded.
func ListIgnoredEnvFiles(ctx context.Context, repoRoot string) []string {
	out, err := gitReadOnly(ctx, repoRoot, "ls-files", "--others", "--ignored", "--exclude-standard", "-z")
	if err != nil || len(out) == 0 {
		return nil
	}
	var files []string
	var totalBytes int64
	for raw := range bytes.SplitSeq(out, []byte{0}) {
		if len(raw) == 0 {
			continue
		}
		rel := string(raw)
		if !filepath.IsLocal(rel) || !isIgnoredEnvCandidate(rel) {
			continue
		}
		if hasSymlinkSegment(repoRoot, rel) {
			continue
		}
		srcFile := filepath.Join(repoRoot, filepath.FromSlash(rel))
		info, err := os.Lstat(srcFile)
		if err != nil || !info.Mode().IsRegular() || info.Size() > maxEnvCompareBytes {
			continue
		}
		if len(files) >= maxSyncedEnvFiles || totalBytes+info.Size() > maxSyncedEnvTotalBytes {
			break
		}
		totalBytes += info.Size()
		files = append(files, filepath.ToSlash(rel))
	}
	slices.Sort(files)
	return files
}

// SyncIgnoredEnvFiles copies gitignored local .env / .env.* files from
// sourceRoot into worktreePath without overwriting existing files or following
// symlinks. It returns the sorted repo-relative paths that were newly copied.
func SyncIgnoredEnvFiles(ctx context.Context, sourceRoot, worktreePath string) ([]string, error) {
	if sourceRoot == "" || worktreePath == "" || sameWorktreePath(sourceRoot, worktreePath) {
		return nil, nil
	}
	candidates := ListIgnoredEnvFiles(ctx, sourceRoot)
	if len(candidates) == 0 {
		return nil, nil
	}
	var synced []string
	var firstErr error
	for _, rel := range candidates {
		if ctx.Err() != nil {
			return synced, ctx.Err()
		}
		if hasSymlinkSegment(sourceRoot, rel) || hasSymlinkSegment(worktreePath, rel) {
			continue
		}
		srcFile := filepath.Join(sourceRoot, filepath.FromSlash(rel))
		dstFile := filepath.Join(worktreePath, filepath.FromSlash(rel))
		if _, err := os.Lstat(dstFile); err == nil {
			// Never overwrite tracked or already-present files in the worktree.
			continue
		} else if !errors.Is(err, os.ErrNotExist) {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		info, err := os.Lstat(srcFile)
		if err != nil || !info.Mode().IsRegular() || info.Size() > maxEnvCompareBytes {
			continue
		}
		data, ok := readBoundedRegularFile(srcFile, maxEnvCompareBytes)
		if !ok {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(dstFile), 0o755); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		if hasSymlinkSegment(worktreePath, rel) {
			continue
		}
		mode := info.Mode().Perm() & 0o666
		if mode&0o600 == 0 {
			mode = 0o600
		}
		f, err := os.OpenFile(dstFile, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
		if err != nil {
			if errors.Is(err, os.ErrExist) {
				continue
			}
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		_, writeErr := f.Write(data)
		closeErr := f.Close()
		if writeErr != nil || closeErr != nil {
			_ = os.Remove(dstFile)
			if firstErr == nil {
				if writeErr != nil {
					firstErr = writeErr
				} else {
					firstErr = closeErr
				}
			}
			continue
		}
		// Preserve tight permissions (e.g. 0600) independent of process umask.
		_ = os.Chmod(dstFile, mode)
		synced = append(synced, rel)
	}
	return synced, firstErr
}

func findUniqueIgnoredEnvFiles(ctx context.Context, sourceRoot, worktreePath string) []string {
	out, err := gitReadOnly(ctx, worktreePath, "ls-files", "--others", "--ignored", "--exclude-standard", "-z")
	if err != nil || len(out) == 0 {
		return nil
	}
	var unique []string
	for raw := range bytes.SplitSeq(out, []byte{0}) {
		if len(raw) == 0 {
			continue
		}
		rel := string(raw)
		if !filepath.IsLocal(rel) || !isIgnoredEnvCandidate(rel) {
			continue
		}
		wtFile := filepath.Join(worktreePath, filepath.FromSlash(rel))
		info, err := os.Lstat(wtFile)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		srcFile := filepath.Join(sourceRoot, filepath.FromSlash(rel))
		if !regularFilesEqual(srcFile, wtFile) {
			unique = append(unique, filepath.ToSlash(rel))
			if len(unique) >= maxUniqueIgnoredEnvReport {
				break
			}
		}
	}
	return unique
}

func branchCleanupTargets(ctx context.Context, gitDir string) []string {
	refs := []string{"HEAD"}
	if sym, err := gitReadOnly(ctx, gitDir, "symbolic-ref", "--quiet", "refs/remotes/origin/HEAD"); err == nil {
		refs = append(refs, strings.TrimSpace(string(sym)))
	}
	refs = append(refs, "refs/heads/main", "refs/heads/master", "refs/remotes/origin/main", "refs/remotes/origin/master")
	// Resolve all candidates in one process. Missing refs yield a "missing" line.
	var input bytes.Buffer
	for _, ref := range refs {
		fmt.Fprintln(&input, ref+"^{commit}")
	}
	out, err := gitEnvInput(ctx, gitDir, []string{"GIT_OPTIONAL_LOCKS=0"}, &input,
		"cat-file", "--batch-check=%(objectname) %(objecttype)")
	if err != nil {
		return nil
	}
	var targets []string
	for line := range strings.SplitSeq(string(out), "\n") {
		if sha, ok := strings.CutSuffix(line, " commit"); ok && !slices.Contains(targets, sha) {
			targets = append(targets, sha)
		}
	}
	return targets
}

// Patch IDs ignore whitespace, including meaningful indentation. Require a clean
// three-way merge that leaves the target tree unchanged. A temporary bare repo
// isolates generated objects and avoids running the user's custom merge drivers.
func mergeLeavesTargetUnchanged(ctx context.Context, target, branchHead, targetTree, objects, format string) bool {
	dir, err := os.MkdirTemp("", "lever-merge-")
	if err != nil {
		return false
	}
	defer os.RemoveAll(dir)
	env := []string{"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull}
	if _, err := gitEnv(ctx, dir, env, "init", "--bare", "--quiet", "--template=", "--object-format="+format); err != nil {
		return false
	}
	env = append(env, "GIT_ALTERNATE_OBJECT_DIRECTORIES="+quoteGitAlternatePath(objects))
	out, err := gitEnv(ctx, dir, env, "merge-tree", "--write-tree", target, branchHead)
	return err == nil && strings.TrimSpace(string(out)) == targetTree
}

// branchProvenMerged reports whether branchHead has zero unmerged work relative
// to copy.Base or any primary target ref (including identical trees and
// patch-equivalent squash/rebase merges) without modifying the repository.
func branchProvenMerged(ctx context.Context, gitDir, branchHead, baseSHA string) bool {
	if branchHead == "" {
		return true
	}
	if baseSHA != "" && branchHead == baseSHA {
		return true
	}
	targets := branchCleanupTargets(ctx, gitDir)
	for _, target := range targets {
		if _, err := gitReadOnly(ctx, gitDir, "merge-base", "--is-ancestor", branchHead, target); err == nil {
			return true
		}
		info, err := gitReadOnly(ctx, gitDir, "rev-parse", "--path-format=absolute",
			"--git-path", "objects", "--show-object-format", target+"^{tree}", branchHead+"^{tree}")
		parts := strings.Split(strings.TrimSuffix(string(info), "\n"), "\n")
		if err != nil || len(parts) != 4 {
			continue
		}
		objects, format, targetTree, branchTree := parts[0], parts[1], parts[2], parts[3]
		if targetTree == branchTree {
			return true
		}
		// Unlike git cherry, include merge commits: conflict resolutions can
		// contain unique work even when every ordinary patch was applied.
		out, err := gitReadOnly(ctx, gitDir, "rev-list", "--right-only", "--cherry-pick", "--max-count=1", target+"..."+branchHead)
		if err == nil && len(bytes.TrimSpace(out)) == 0 && mergeLeavesTargetUnchanged(ctx, target, branchHead, targetTree, objects, format) {
			return true
		}
	}
	return false
}

func countUnmergedCommits(ctx context.Context, gitDir, commitSHA, baseSHA string) int {
	if commitSHA == "" || branchProvenMerged(ctx, gitDir, commitSHA, baseSHA) {
		return 0
	}
	targets := branchCleanupTargets(ctx, gitDir)
	if baseSHA != "" {
		targets = append(targets, baseSHA)
	}
	best := -1
	for _, target := range targets {
		out, err := gitReadOnly(ctx, gitDir, "rev-list", "--count", target+".."+commitSHA)
		if err != nil {
			continue
		}
		n, err := strconv.Atoi(strings.TrimSpace(string(out)))
		if err == nil && (best < 0 || n < best) {
			best = n
		}
	}
	if best < 0 {
		return 0
	}
	return best
}

// InspectCheckoutRemoval inspects local changes, ignored `.env*` differences,
// and unmerged commits on a Lever-managed worktree without mutating Git state.
func InspectCheckoutRemoval(ctx context.Context, copy model.CopyCheckout) (model.WorktreeRemovalCheck, error) {
	entry, entries, err := registeredCheckout(ctx, copy)
	if err != nil {
		return model.WorktreeRemovalCheck{}, err
	}
	if entry == nil || entry.unavailable {
		if _, statErr := os.Lstat(copy.Path); os.IsNotExist(statErr) {
			return model.WorktreeRemovalCheck{
				Branch:    copy.Branch,
				Missing:   true,
				CanRemove: true,
			}, nil
		}
		return model.WorktreeRemovalCheck{
			Branch:    copy.Branch,
			CanRemove: false,
			Blocker:   "path exists without a usable Git worktree",
		}, nil
	}
	if err := ValidateCheckout(ctx, copy); err != nil {
		return model.WorktreeRemovalCheck{
			Branch:    entry.Branch,
			CanRemove: false,
			Blocker:   err.Error(),
		}, nil
	}
	if danger := isDangerousRemovalPath(copy.Path, copy.Source, entries); danger != "" {
		return model.WorktreeRemovalCheck{
			Branch:    entry.Branch,
			CanRemove: false,
			Blocker:   danger,
		}, nil
	}
	if entry.locked {
		return model.WorktreeRemovalCheck{
			Branch:    entry.Branch,
			Locked:    true,
			CanRemove: false,
			Blocker:   "Git worktree is locked",
		}, nil
	}

	// Check tracked modifications and untracked source files ONLY (do NOT pass
	// --ignored so dependency/build outputs like node_modules never block removal).
	statusOut, err := gitReadOnly(ctx, copy.Path, "status", "--porcelain", "-z", "--untracked-files=all", "--ignore-submodules=none")
	if err != nil {
		return model.WorktreeRemovalCheck{}, err
	}
	dirtyFiles := countPorcelainStatusEntries(statusOut)
	uniqueEnvs := findUniqueIgnoredEnvFiles(ctx, copy.Source, copy.Path)

	unmerged := 0
	if copy.Base != "" {
		if entry.Branch == "HEAD" && entry.head != "" {
			// Detached HEAD commits would become unreachable if deleted blindly.
			unmerged = countUnmergedCommits(ctx, copy.GitDir, entry.head, copy.Base)
		} else if copy.Branch != "" && copy.Branch != "HEAD" {
			if branchHead, err := revision(ctx, copy.GitDir, "refs/heads/"+copy.Branch); err == nil {
				unmerged = countUnmergedCommits(ctx, copy.GitDir, branchHead, copy.Base)
			}
		}
	}

	requiresForce := dirtyFiles > 0 || (entry.Branch == "HEAD" && unmerged > 0)
	return model.WorktreeRemovalCheck{
		DirtyFiles:           dirtyFiles,
		UnmergedCommits:      unmerged,
		UniqueIgnoredConfigs: uniqueEnvs,
		Branch:               entry.Branch,
		CanRemove:            true,
		RequiresForce:        requiresForce,
	}, nil
}

func randomHex4() string {
	var b [4]byte
	if _, err := rand.Read(b[:]); err == nil {
		return hex.EncodeToString(b[:])
	}
	return fmt.Sprintf("%08x", uint32(time.Now().UnixNano()))
}

func renameWithRetry(src, dst string) error {
	maxAttempts := 1
	if runtime.GOOS == "windows" {
		maxAttempts = 4
	}
	var err error
	for attempt := 0; attempt < maxAttempts; attempt++ {
		err = os.Rename(src, dst)
		if err == nil {
			return nil
		}
		if attempt+1 < maxAttempts {
			time.Sleep(time.Duration(150*(1<<attempt)) * time.Millisecond)
		}
	}
	return err
}

func moveCheckoutToTrash(worktreePath, trashRoot string) (string, error) {
	if trashRoot == "" {
		return "", errors.New("trash root unavailable")
	}
	if err := os.MkdirAll(trashRoot, 0o700); err != nil {
		return "", err
	}
	info, err := os.Lstat(trashRoot)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("invalid worktree trash root: %s", trashRoot)
	}
	trashPath := filepath.Join(trashRoot, fmt.Sprintf("wt-%d-%s", time.Now().UnixMilli(), randomHex4()))
	if err := renameWithRetry(worktreePath, trashPath); err != nil {
		return "", err
	}
	return trashPath, nil
}

func isBranchCheckedOut(ctx context.Context, gitDir, branch string) bool {
	entries, err := worktrees(ctx, gitDir)
	if err != nil {
		return true // Fail safe: avoid deleting a branch if we cannot verify occupancy.
	}
	for _, entry := range entries {
		if !entry.unavailable && entry.Branch == branch {
			return true
		}
	}
	return false
}

func cleanupManagedBranch(ctx context.Context, copy model.CopyCheckout) model.RemoveWorktreeResult {
	if copy.Base == "" || copy.Branch == "" || copy.Branch == "HEAD" {
		return model.RemoveWorktreeResult{}
	}
	branchRef := "refs/heads/" + copy.Branch
	branchHead, err := revision(ctx, copy.GitDir, branchRef)
	if err != nil || branchHead == "" {
		return model.RemoveWorktreeResult{}
	}
	if isBranchCheckedOut(ctx, copy.GitDir, copy.Branch) {
		return model.RemoveWorktreeResult{}
	}
	if _, err := git(ctx, copy.GitDir, "branch", "-d", "--", copy.Branch); err == nil {
		return model.RemoveWorktreeResult{DeletedBranch: copy.Branch}
	}
	if !branchProvenMerged(ctx, copy.GitDir, branchHead, copy.Base) {
		return model.RemoveWorktreeResult{PreservedBranch: copy.Branch}
	}
	if isBranchCheckedOut(ctx, copy.GitDir, copy.Branch) {
		return model.RemoveWorktreeResult{}
	}
	// CAS delete ensures a concurrent commit on the branch is never discarded.
	if _, err := git(ctx, copy.GitDir, "update-ref", "-d", branchRef, branchHead); err != nil {
		return model.RemoveWorktreeResult{PreservedBranch: copy.Branch}
	}
	_, _ = git(ctx, copy.GitDir, "config", "--remove-section", "branch."+copy.Branch)
	return model.RemoveWorktreeResult{DeletedBranch: copy.Branch}
}

func deregisterMissingWorktree(ctx context.Context, copy model.CopyCheckout) error {
	if _, err := git(ctx, copy.GitDir, "worktree", "remove", "--force", "--", copy.Path); err == nil {
		return nil
	}
	if _, err := git(ctx, copy.GitDir, "worktree", "prune"); err != nil {
		return err
	}
	entry, _, err := registeredCheckout(ctx, copy)
	if err != nil {
		return err
	}
	if entry != nil && !entry.unavailable {
		return fmt.Errorf("Git still lists worktree registration for %s", copy.Path)
	}
	return nil
}

// RemoveCheckout safely removes a Lever-managed checkout. When trashRoot is on
// the same volume, it atomically renames the checkout aside and returns its
// trashPath for deferred background deletion after Git deregistration succeeds.
func RemoveCheckout(ctx context.Context, copy model.CopyCheckout, trashRoot string, force bool) (model.RemoveWorktreeResult, string, error) {
	check, err := InspectCheckoutRemoval(ctx, copy)
	if err != nil {
		return model.RemoveWorktreeResult{}, "", err
	}
	if check.Missing {
		_, _ = git(ctx, copy.GitDir, "worktree", "prune")
		return cleanupManagedBranch(ctx, copy), "", nil
	}
	if !check.CanRemove {
		return model.RemoveWorktreeResult{}, "", errors.New(check.Blocker)
	}
	if check.RequiresForce && !force {
		return model.RemoveWorktreeResult{}, "", ErrCheckoutDirty
	}

	var trashPath string
	movedToTrash := false
	if trashRoot != "" {
		if tp, moveErr := moveCheckoutToTrash(copy.Path, trashRoot); moveErr == nil {
			trashPath = tp
			movedToTrash = true
		}
	}

	if movedToTrash {
		if err := deregisterMissingWorktree(ctx, copy); err != nil {
			// Roll back the directory move so Git registration and disk stay consistent.
			_ = renameWithRetry(trashPath, copy.Path)
			return model.RemoveWorktreeResult{}, "", err
		}
		// Clean up the now-empty request container (<dataDir>/worktrees/<id>) when safe.
		parent := filepath.Dir(copy.Path)
		if filepath.Dir(parent) == filepath.Dir(trashRoot) {
			_ = os.Remove(parent)
		}
	} else {
		if _, err := git(ctx, copy.GitDir, "worktree", "remove", "--force", "--", copy.Path); err != nil {
			return model.RemoveWorktreeResult{}, "", err
		}
		// On Windows, `git worktree remove` can leave NTFS junctions behind.
		if _, statErr := os.Lstat(copy.Path); statErr == nil {
			if rmErr := os.RemoveAll(copy.Path); rmErr != nil {
				return model.RemoveWorktreeResult{}, "", rmErr
			}
			_, _ = git(ctx, copy.GitDir, "worktree", "prune")
		}
	}

	return cleanupManagedBranch(ctx, copy), trashPath, nil
}

// SweepWorktreeTrash removes any trashed worktree directories left behind by an
// earlier process exit or crash. Only entries matching the generated name format
// inside a real directory trashRoot are touched.
func SweepWorktreeTrash(ctx context.Context, trashRoot string) {
	if trashRoot == "" {
		return
	}
	info, err := os.Lstat(trashRoot)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return
	}
	entries, err := os.ReadDir(trashRoot)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if ctx.Err() != nil {
			return
		}
		name := entry.Name()
		if !trashEntryPattern.MatchString(name) {
			continue
		}
		target := filepath.Join(trashRoot, name)
		st, err := os.Lstat(target)
		if err != nil || st.Mode()&os.ModeSymlink != 0 {
			continue
		}
		_ = os.RemoveAll(target)
	}
}
