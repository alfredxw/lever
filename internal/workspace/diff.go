package workspace

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"lever/internal/device"
	"lever/internal/model"
)

var (
	ErrNotRepository  = errors.New("scope is not a Git repository")
	ErrCloudOnlyIndex = errors.New("Git index is stored only in the cloud")
)

const (
	maxWorkingUntrackedFiles      = 2000
	maxWorkingUntrackedFileBytes  = 2 << 20
	maxWorkingUntrackedTotalBytes = 32 << 20
)

type DiffOptions struct {
	allowed          func(string) bool // Non-nil for a filtered remote review.
	Full             bool
	IgnoreWhitespace bool
	Path             string
}

func RecentCommits(ctx context.Context, root string) ([]model.GitCommit, error) {
	if _, _, err := repository(ctx, root); err != nil {
		return nil, err
	}
	commits := []model.GitCommit{}
	if _, err := revision(ctx, root, "HEAD"); err != nil {
		return commits, nil
	}
	b, err := gitReadOnly(ctx, root, "log", "-20", "-z", "--format=%H%x00%s%x00%cI", "--", ".")
	if err != nil {
		return nil, err
	}
	parts := strings.Split(string(b), "\x00")
	for i := 0; i+2 < len(parts); i += 3 {
		commits = append(commits, model.GitCommit{Hash: parts[i], Subject: parts[i+1], CommittedAt: parts[i+2]})
	}
	return commits, nil
}

func git(ctx context.Context, dir string, args ...string) ([]byte, error) {
	return gitEnv(ctx, dir, nil, args...)
}

func gitReadOnly(ctx context.Context, dir string, args ...string) ([]byte, error) {
	return gitEnv(ctx, dir, []string{"GIT_OPTIONAL_LOCKS=0"}, args...)
}

func gitCommonArgs(dir string, args ...string) []string {
	base := []string{
		"--literal-pathspecs",
		"-C", dir,
		"-c", "core.quotePath=false",
		"-c", "core.fsmonitor=false",
		"-c", "core.splitIndex=false",
		"-c", "splitIndex.sharedIndexExpire=never",
	}
	if isLocalDarwinVolume(dir) {
		base = append(base, "-c", "core.preloadIndex=false")
	}
	return append(base, args...)
}

func gitEnv(ctx context.Context, dir string, env []string, args ...string) ([]byte, error) {
	return gitEnvInput(ctx, dir, env, nil, args...)
}

func gitEnvInput(ctx context.Context, dir string, env []string, input io.Reader, args ...string) ([]byte, error) {
	path, err := device.Executable("git")
	if err != nil {
		return nil, err
	}
	cmd := device.Command(path, gitCommonArgs(dir, args...)...)
	cmd.Env = sanitizeGitEnv(cmd.Env, env)
	cmd.Stdin = input
	return device.OutputCommand(ctx, cmd)
}

func sanitizeGitEnv(base, extra []string) []string {
	out := make([]string, 0, len(base)+len(extra)+1)
	for _, entry := range base {
		key, _, _ := strings.Cut(entry, "=")
		switch strings.ToUpper(key) {
		case "GIT_DIR",
			"GIT_WORK_TREE",
			"GIT_INDEX_FILE",
			"GIT_COMMON_DIR",
			"GIT_OBJECT_DIRECTORY",
			"GIT_ALTERNATE_OBJECT_DIRECTORIES",
			"GIT_CONFIG",
			"GIT_CONFIG_COUNT",
			"GIT_CONFIG_PARAMETERS",
			"GIT_IMPLICIT_WORK_TREE",
			"GIT_PREFIX",
			"GIT_SHALLOW_FILE",
			"GIT_GRAFT_FILE",
			"GIT_NO_REPLACE_OBJECTS",
			"GIT_REPLACE_REF_BASE",
			"GIT_TERMINAL_PROMPT":
			continue
		}
		out = append(out, entry)
	}
	out = append(out, "GIT_TERMINAL_PROMPT=0")
	return append(out, extra...)
}

func quoteGitAlternatePath(path string) string {
	if !strings.ContainsAny(path, string(os.PathListSeparator)+"\"\\") {
		return path
	}
	var b strings.Builder
	b.Grow(len(path) + 2)
	b.WriteByte('"')
	for i := 0; i < len(path); i++ {
		if path[i] == '"' || path[i] == '\\' {
			b.WriteByte('\\')
		}
		b.WriteByte(path[i])
	}
	b.WriteByte('"')
	return b.String()
}

func repository(ctx context.Context, root string) (string, string, error) {
	b, err := gitReadOnly(ctx, root, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", "", ErrNotRepository
	}
	repo := strings.TrimSpace(string(b))
	rel, err := filepath.Rel(repo, root)
	if err != nil || !Contains(repo, root) {
		return "", "", errors.New("repository is outside scope")
	}
	return repo, filepath.ToSlash(rel), nil
}

func copyUserIndex(ctx context.Context, repo, dst string) error {
	b, err := gitReadOnly(ctx, repo, "rev-parse", "--path-format=absolute", "--git-path", "index")
	if err != nil {
		return err
	}
	indexPath := strings.TrimSpace(string(b))
	info, err := os.Stat(indexPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if isCloudOnlyInfo(info) {
		return ErrCloudOnlyIndex
	}
	src, err := os.Open(indexPath)
	if err != nil {
		return err
	}
	defer src.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		return err
	}
	buf := make([]byte, 64<<10)
	if _, err := io.CopyBuffer(out, src, buf); err != nil {
		_ = out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	// Git uses the index timestamp to detect same-size edits made within
	// one filesystem clock tick. A fresh copy's mtime would hide those edits.
	return os.Chtimes(dst, info.ModTime(), info.ModTime())
}

func cloudOnlyPaths(ctx context.Context, repo, rel string, env []string) ([]string, error) {
	if !repoMayHaveCloudOnlyFiles(repo) {
		return nil, nil
	}
	lsEnv := append(slices.Clone(env), "GIT_OPTIONAL_LOCKS=0")
	b, err := gitEnv(ctx, repo, lsEnv, "ls-files", "--cached", "--others", "--exclude-standard", "-z", "--", rel)
	if err != nil {
		return nil, err
	}
	var excluded []string
	seen := make(map[string]struct{})
	for _, raw := range strings.Split(string(b), "\x00") {
		relPath := strings.TrimSuffix(raw, "/")
		if relPath == "" {
			continue
		}
		if _, dup := seen[relPath]; dup {
			continue
		}
		seen[relPath] = struct{}{}
		fullPath := filepath.Join(repo, filepath.FromSlash(relPath))
		if !Contains(repo, fullPath) {
			continue
		}
		info, err := os.Lstat(fullPath)
		if err != nil {
			continue
		}
		if isCloudOnlyInfo(info) {
			excluded = append(excluded, relPath)
		}
	}
	return excluded, nil
}

func revision(ctx context.Context, root, ref string) (string, error) {
	if strings.TrimSpace(ref) == "" {
		return "", errors.New("revision is required")
	}
	b, err := gitReadOnly(ctx, root, "rev-parse", "--verify", "--end-of-options", ref+"^{commit}")
	if err != nil {
		return "", fmt.Errorf("invalid revision: %s", ref)
	}
	return strings.TrimSpace(string(b)), nil
}

type sizedPath struct {
	path string
	size int64
}

func selectUntrackedPaths(repo string, rawPaths []string, stagedDeletions map[string]struct{}, maxFiles int, maxFileBytes, maxTotalBytes int64, singleTarget string) (included []string, excluded []string, truncated bool) {
	checkCloud := repoMayHaveCloudOnlyFiles(repo)
	var candidates []sizedPath
	for _, p := range rawPaths {
		if p == "" {
			continue
		}
		if singleTarget != "" && p != singleTarget {
			continue
		}
		if strings.HasSuffix(p, "/") {
			// Untracked directories with trailing "/" are nested Git repositories.
			continue
		}
		if _, deleted := stagedDeletions[p]; deleted {
			continue
		}
		fullPath := filepath.Join(repo, filepath.FromSlash(p))
		if !Contains(repo, fullPath) {
			continue
		}
		info, err := os.Lstat(fullPath)
		if err != nil {
			excluded = append(excluded, p)
			continue
		}
		if checkCloud && isCloudOnlyInfo(info) {
			excluded = append(excluded, p)
			continue
		}
		if info.Mode()&os.ModeSymlink != 0 {
			candidates = append(candidates, sizedPath{path: p, size: 0})
			continue
		}
		if !info.Mode().IsRegular() {
			excluded = append(excluded, p)
			continue
		}
		candidates = append(candidates, sizedPath{path: p, size: info.Size()})
	}
	if singleTarget != "" {
		for _, c := range candidates {
			included = append(included, c.path)
		}
		return included, excluded, false
	}
	// Pick smallest untracked files first so a single large artifact never hides source files.
	slices.SortFunc(candidates, func(a, b sizedPath) int {
		if a.size != b.size {
			if a.size < b.size {
				return -1
			}
			return 1
		}
		return strings.Compare(a.path, b.path)
	})
	var totalBytes int64
	for _, c := range candidates {
		if len(included) >= maxFiles || c.size > maxFileBytes || totalBytes+c.size > maxTotalBytes {
			excluded = append(excluded, c.path)
			truncated = true
			continue
		}
		included = append(included, c.path)
		totalBytes += c.size
	}
	return included, excluded, truncated
}

func stagedDeletionSet(ctx context.Context, repo, target string) map[string]struct{} {
	b, err := gitReadOnly(ctx, repo, "diff", "--cached", "--no-renames", "--name-only", "--diff-filter=D", "-z", "HEAD", "--", target)
	if err != nil || len(b) == 0 {
		return nil
	}
	out := make(map[string]struct{})
	for _, p := range strings.Split(string(b), "\x00") {
		if p != "" {
			out[p] = struct{}{}
		}
	}
	return out
}

// workingDiffEnv constructs a disposable index with intent-to-add (-N) entries
// backed by a temporary object directory so reading working-tree diffs never
// writes objects or locks into the user's .git directory.
func workingDiffEnv(ctx context.Context, repo, rel, onlyPath string, hasHead bool) ([]string, func(), error) {
	noop := func() {}
	target := rel
	singleTarget := ""
	if onlyPath != "" {
		singleTarget = filepath.ToSlash(filepath.Join(rel, onlyPath))
		target = singleTarget
	}
	b, err := gitReadOnly(ctx, repo, "ls-files", "--others", "--exclude-standard", "-z", "--", target)
	if err != nil {
		return nil, noop, err
	}
	rawPaths := strings.Split(string(b), "\x00")
	var stagedDeletions map[string]struct{}
	if hasHead && len(b) > 0 {
		stagedDeletions = stagedDeletionSet(ctx, repo, target)
	}
	included, _, _ := selectUntrackedPaths(
		repo,
		rawPaths,
		stagedDeletions,
		maxWorkingUntrackedFiles,
		maxWorkingUntrackedFileBytes,
		maxWorkingUntrackedTotalBytes,
		singleTarget,
	)
	if len(included) == 0 {
		return nil, noop, nil
	}
	commonDir, err := GitDir(ctx, repo)
	if err != nil {
		return nil, noop, err
	}
	dir, err := os.MkdirTemp("", "lever-diff-")
	if err != nil {
		return nil, noop, err
	}
	cleanup := func() { _ = os.RemoveAll(dir) }
	objDir := filepath.Join(dir, "objects")
	if err := os.Mkdir(objDir, 0700); err != nil {
		cleanup()
		return nil, noop, err
	}
	indexFile := filepath.Join(dir, "index")
	if err := copyUserIndex(ctx, repo, indexFile); err != nil {
		cleanup()
		return nil, noop, err
	}
	env := []string{
		"GIT_INDEX_FILE=" + indexFile,
		"GIT_OBJECT_DIRECTORY=" + objDir,
		"GIT_QUARANTINE_PATH=" + objDir,
		"GIT_ALTERNATE_OBJECT_DIRECTORIES=" + quoteGitAlternatePath(filepath.Join(commonDir, "objects")),
		"GIT_OPTIONAL_LOCKS=0",
	}
	var spec bytes.Buffer
	for _, p := range included {
		spec.WriteString(":(literal)")
		spec.WriteString(p)
		spec.WriteByte(0)
	}
	if _, err := gitEnvInput(ctx, repo, env, &spec,
		"--no-literal-pathspecs",
		"-c", "core.preloadIndex=false",
		"add", "--intent-to-add", "--pathspec-from-file=-", "--pathspec-file-nul",
	); err != nil {
		cleanup()
		return nil, noop, err
	}
	return env, cleanup, nil
}

func Diff(ctx context.Context, root, mode, base, head string, options ...DiffOptions) (model.DiffResult, error) {
	repo, rel, err := repository(ctx, root)
	if err != nil {
		return model.DiffResult{}, err
	}
	opts := DiffOptions{}
	if len(options) > 0 {
		opts = options[0]
	}
	var refs []string
	var env []string
	switch mode {
	case "staged":
		refs = []string{"--cached"}
	case "unstaged":
	case "", "working":
		before, headErr := revision(ctx, root, "HEAD")
		if headErr != nil {
			before, err = readOnlyEmptyTree(ctx, repo)
			if err != nil {
				return model.DiffResult{}, err
			}
		}
		var cleanup func()
		env, cleanup, err = workingDiffEnv(ctx, repo, rel, opts.Path, headErr == nil)
		if err != nil {
			return model.DiffResult{}, err
		}
		defer cleanup()
		refs = []string{before}
	case "committed":
		commit, err := revision(ctx, root, head)
		if err != nil {
			return model.DiffResult{}, err
		}
		parent, err := revision(ctx, root, commit+"^")
		if err != nil {
			parent, err = readOnlyEmptyTree(ctx, repo)
		}
		if err != nil {
			return model.DiffResult{}, err
		}
		refs = []string{parent, commit}
	case "compare", "branch":
		before, err := revision(ctx, root, base)
		if err != nil {
			return model.DiffResult{}, err
		}
		after, err := revision(ctx, root, head)
		if err != nil {
			return model.DiffResult{}, err
		}
		if mode == "branch" {
			b, err := gitReadOnly(ctx, root, "merge-base", before, after)
			if err != nil {
				return model.DiffResult{}, errors.New("branches have no common ancestor")
			}
			before = strings.TrimSpace(string(b))
		}
		refs = []string{before, after}
	default:
		return model.DiffResult{}, errors.New("invalid diff mode")
	}
	return diffAtEnv(ctx, repo, rel, refs, opts, env)
}

// TurnDiff reads a legacy Git tree snapshot recorded by pre-materialized builds.
func TurnDiff(ctx context.Context, change model.RunChanges, opts DiffOptions) (model.DiffResult, error) {
	if change.Error != "" {
		return model.DiffResult{}, errors.New(change.Error)
	}
	if change.Before == "" || change.After == "" {
		return model.DiffResult{}, errors.New("turn snapshot is not available")
	}
	refs := []string{change.Before, change.After}
	if change.GitDir != "" && change.Relative != "" {
		return diffAtEnv(ctx, change.GitDir, change.Relative, refs, opts, nil)
	}
	repo, rel, err := repository(ctx, change.Root.Path)
	if err != nil {
		return model.DiffResult{}, err
	}
	return diffAtEnv(ctx, repo, rel, refs, opts, nil)
}

func diffArgs(rel string, refs []string, opts DiffOptions) []string {
	args := []string{"diff", "--no-ext-diff", "--no-textconv", "--no-color", "--no-renames", "--src-prefix=a/", "--dst-prefix=b/"}
	if rel != "." {
		args = append(args, "--relative="+rel)
	}
	if opts.IgnoreWhitespace {
		args = append(args, "--ignore-all-space", "--ignore-blank-lines")
	}
	return append(args, refs...)
}

func readOnlyEnv(env []string) []string {
	if len(env) == 0 {
		return []string{"GIT_OPTIONAL_LOCKS=0"}
	}
	return append(slices.Clone(env), "GIT_OPTIONAL_LOCKS=0")
}

func diffFilesAtEnv(ctx context.Context, repo, rel string, refs []string, opts DiffOptions, env []string, pathspecs ...string) ([]model.DiffFile, error) {
	if len(refs) == 2 && refs[0] == refs[1] {
		return []model.DiffFile{}, nil
	}
	baseArgs := diffArgs(rel, refs, opts)
	targets := []string{rel}
	if len(pathspecs) > 0 {
		baseArgs = append([]string{"--no-literal-pathspecs"}, baseArgs...)
		targets = pathspecs
	}
	runEnv := readOnlyEnv(env)
	b, err := gitEnv(ctx, repo, runEnv, append(append(slices.Clone(baseArgs), "--numstat", "-z", "--"), targets...)...)
	if err != nil {
		return nil, err
	}
	files := []model.DiffFile{}
	for _, record := range strings.Split(string(b), "\x00") {
		if record == "" {
			continue
		}
		parts := strings.SplitN(record, "\t", 3)
		if len(parts) != 3 {
			return nil, errors.New("invalid Git diff statistics")
		}
		added, _ := strconv.Atoi(parts[0])
		removed, _ := strconv.Atoi(parts[1])
		files = append(files, model.DiffFile{Path: parts[2], Status: "M", Additions: added, Deletions: removed, Binary: parts[0] == "-"})
	}
	if len(files) == 0 {
		return files, nil
	}
	b, err = gitEnv(ctx, repo, runEnv, append(append(slices.Clone(baseArgs), "--name-status", "-z", "--"), targets...)...)
	if err != nil {
		return nil, err
	}
	names := strings.Split(string(b), "\x00")
	statuses := map[string]string{}
	for i := 0; i+1 < len(names); i += 2 {
		statuses[names[i+1]] = names[i]
	}
	for i := range files {
		if st := statuses[files[i].Path]; st != "" {
			files[i].Status = st
		}
	}
	return files, nil
}

func diffAt(ctx context.Context, repo, rel string, refs []string, opts DiffOptions) (model.DiffResult, error) {
	return diffAtEnv(ctx, repo, rel, refs, opts, nil)
}

func diffAtEnv(ctx context.Context, repo, rel string, refs []string, opts DiffOptions, env []string) (model.DiffResult, error) {
	result := model.DiffResult{Repository: repo, Untracked: []string{}}
	var paths []string
	if opts.Path != "" {
		if opts.allowed != nil && !opts.allowed(opts.Path) {
			return result, os.ErrPermission
		}
		path := filepath.ToSlash(filepath.Join(rel, opts.Path))
		// A literal file path also matches descendants if the file became a
		// directory. Exclude them so a file request always returns one patch.
		paths = []string{":(literal)" + path, ":(exclude,literal)" + path + "/"}
	}
	var err error
	if len(paths) > 0 {
		result.Files, err = diffFilesAtEnv(ctx, repo, rel, refs, opts, env, paths...)
	} else {
		result.Files, err = diffFilesAtEnv(ctx, repo, rel, refs, opts, env)
	}
	if err != nil {
		return result, err
	}
	if opts.allowed != nil {
		result.Files = slices.DeleteFunc(result.Files, func(f model.DiffFile) bool { return !opts.allowed(f.Path) })
		if opts.Path == "" {
			result.SingleFile = true
			return result, nil
		}
	}
	if opts.Path != "" {
		found := false
		for _, file := range result.Files {
			if file.Path == opts.Path {
				found = true
				break
			}
		}
		if !found {
			return result, errors.New("file is no longer in this diff; refresh the file list")
		}
	} else {
		paths = []string{rel}
		// Large reviews start with statistics only. Fetch patches one file at a
		// time instead of transferring and parsing the entire repository diff.
		if largeDiff(result.Files) {
			result.SingleFile = true
			return result, nil
		}
		if len(refs) == 2 && refs[0] == refs[1] {
			return result, nil
		}
	}
	args := diffArgs(rel, refs, opts)
	if opts.Path != "" {
		args = append([]string{"--no-literal-pathspecs"}, args...)
	}
	if opts.Full {
		args = append(args, "--unified=2147483647")
	}
	b, err := gitEnv(ctx, repo, readOnlyEnv(env), append(append(args, "--patch", "--"), paths...)...)
	if err != nil {
		return result, err
	}
	return withPatch(result, string(b), opts.Path)
}

func largeDiff(files []model.DiffFile) bool {
	lines := 0
	for _, file := range files {
		lines += file.Additions + file.Deletions
	}
	return len(files) > 50 || lines > 10_000
}

func withPatch(result model.DiffResult, patch, path string) (model.DiffResult, error) {
	if path == "" && len(patch) > 1<<20 {
		result.SingleFile = true
		return result, nil
	}
	if len(patch) > 8<<20 {
		return result, errors.New("file diff exceeds 8 MiB; disable full file context or open the file")
	}
	result.Patch = patch
	return result, nil
}
