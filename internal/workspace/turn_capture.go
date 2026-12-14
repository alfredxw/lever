package workspace

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"lever/internal/model"
)

const (
	maxCaptureUntrackedFiles      = 2000
	maxCaptureUntrackedFileBytes  = 2 << 20
	maxCaptureUntrackedTotalBytes = 32 << 20
	maxTurnPatchFileBytes         = 1 << 20
	maxTurnPatchTotalBytes        = 8 << 20
	turnDiffEncodingGzip          = "gzip"
)

// TurnCapture holds an ephemeral, isolated snapshot context for one root during
// a single Agent turn. It never writes refs or objects into the user's .git.
type TurnCapture struct {
	Root             model.Root
	Repo             string
	Rel              string
	GitDir           string
	QuarantineParent string
	Quarantine       string
	ObjDir           string
	IndexFile        string
	BeforeTree       string
	CleanBase        bool
	Truncated        bool
	Error            string
}

// Close deletes any temporary quarantine directory created for this capture.
func (c *TurnCapture) Close() {
	if c == nil || c.Quarantine == "" {
		return
	}
	_ = os.RemoveAll(c.Quarantine)
	c.Quarantine = ""
	c.ObjDir = ""
	c.IndexFile = ""
}

func (c *TurnCapture) ensureQuarantine() error {
	if c.Quarantine != "" {
		return nil
	}
	parent := c.QuarantineParent
	if parent != "" {
		if err := os.MkdirAll(parent, 0700); err != nil {
			return err
		}
	}
	dir, err := os.MkdirTemp(parent, "turn-cap-")
	if err != nil {
		return err
	}
	objDir := filepath.Join(dir, "objects")
	if err := os.Mkdir(objDir, 0700); err != nil {
		_ = os.RemoveAll(dir)
		return err
	}
	c.Quarantine = dir
	c.ObjDir = objDir
	c.IndexFile = filepath.Join(dir, "index")
	return nil
}

func (c *TurnCapture) isolatedEnv() []string {
	return []string{
		"GIT_INDEX_FILE=" + c.IndexFile,
		"GIT_OBJECT_DIRECTORY=" + c.ObjDir,
		"GIT_QUARANTINE_PATH=" + c.ObjDir,
		"GIT_ALTERNATE_OBJECT_DIRECTORIES=" + quoteGitAlternatePath(filepath.Join(c.GitDir, "objects")),
		"GIT_OPTIONAL_LOCKS=0",
	}
}

// resolveCleanHeadTree returns HEAD^{tree} when rel has no staged, unstaged, or
// untracked changes, avoiding any index copy or object creation on clean repos.
func resolveCleanHeadTree(ctx context.Context, repo, rel string) (string, bool) {
	if repoMayHaveCloudOnlyFiles(repo) {
		return "", false
	}
	b, err := gitReadOnly(ctx, repo, "status", "--porcelain=v2", "--branch", "--untracked-files=normal", "--ignore-submodules=none", "--", rel)
	if err != nil {
		return "", false
	}
	var headOID string
	for _, line := range strings.Split(string(b), "\n") {
		if line == "" {
			continue
		}
		if !strings.HasPrefix(line, "# ") {
			return "", false
		}
		if oid, ok := strings.CutPrefix(line, "# branch.oid "); ok && oid != "(initial)" {
			headOID = strings.TrimSpace(oid)
		}
	}
	if headOID == "" {
		return "", false
	}
	tree, err := gitReadOnly(ctx, repo, "rev-parse", "--verify", headOID+"^{tree}")
	if err != nil {
		return "", false
	}
	return strings.TrimSpace(string(tree)), true
}

func isUnbornNestedRepo(ctx context.Context, fullPath string) bool {
	if _, err := os.Stat(filepath.Join(fullPath, ".git")); err != nil {
		return false
	}
	_, err := gitReadOnly(ctx, fullPath, "rev-parse", "--verify", "--quiet", "HEAD")
	return err != nil
}

func captureExclusions(ctx context.Context, repo, rel string, env []string) ([]string, bool, error) {
	seen := make(map[string]struct{})
	var excluded []string
	addExcluded := func(p string) {
		p = strings.TrimSuffix(p, "/")
		if p == "" {
			return
		}
		if _, dup := seen[p]; dup {
			return
		}
		seen[p] = struct{}{}
		excluded = append(excluded, p)
	}

	cloud, err := cloudOnlyPaths(ctx, repo, rel, env)
	if err != nil {
		return nil, false, err
	}
	for _, p := range cloud {
		addExcluded(p)
	}

	out, err := gitEnv(ctx, repo, readOnlyEnv(env), "ls-files", "--others", "--exclude-standard", "-z", "--", rel)
	if err != nil {
		return nil, false, err
	}
	rawUntracked := strings.Split(string(out), "\x00")
	for _, p := range rawUntracked {
		if strings.HasSuffix(p, "/") {
			dirPath := filepath.Join(repo, filepath.FromSlash(strings.TrimSuffix(p, "/")))
			if Contains(repo, dirPath) && isUnbornNestedRepo(ctx, dirPath) {
				addExcluded(p)
			}
		}
	}
	_, overBudget, truncated := selectUntrackedPaths(
		repo,
		rawUntracked,
		nil,
		maxCaptureUntrackedFiles,
		maxCaptureUntrackedFileBytes,
		maxCaptureUntrackedTotalBytes,
		"",
	)
	for _, p := range overBudget {
		addExcluded(p)
	}
	return excluded, truncated, nil
}

func stageIsolatedTree(ctx context.Context, cap *TurnCapture) (string, bool, error) {
	if err := cap.ensureQuarantine(); err != nil {
		return "", false, err
	}
	// Reset the scratch index from the user's current index so .gitignore
	// updates or branch switches during the turn never retain stale entries.
	_ = os.Remove(cap.IndexFile)
	if err := copyUserIndex(ctx, cap.Repo, cap.IndexFile); err != nil {
		return "", false, fmt.Errorf("capture workspace: %w", err)
	}
	env := cap.isolatedEnv()
	excluded, truncated, err := captureExclusions(ctx, cap.Repo, cap.Rel, env)
	if err != nil {
		return "", truncated, fmt.Errorf("capture workspace: %w", err)
	}

	runAdd := func(ignoreErrors bool) error {
		args := []string{"-c", "core.safecrlf=false", "-c", "core.longpaths=true"}
		if len(excluded) == 0 {
			args = append(args, "add")
			if ignoreErrors {
				args = append(args, "--ignore-errors")
			}
			args = append(args, "-A", "--", cap.Rel)
			_, err := gitEnv(ctx, cap.Repo, env, args...)
			return err
		}
		var spec bytes.Buffer
		spec.WriteString(":(literal)")
		spec.WriteString(cap.Rel)
		spec.WriteByte(0)
		for _, p := range excluded {
			spec.WriteString(":(exclude,literal)")
			spec.WriteString(p)
			spec.WriteByte(0)
		}
		args = append([]string{"--no-literal-pathspecs"}, args...)
		args = append(args, "add")
		if ignoreErrors {
			args = append(args, "--ignore-errors")
		}
		args = append(args, "-A", "--pathspec-from-file=-", "--pathspec-file-nul")
		_, err := gitEnvInput(ctx, cap.Repo, env, &spec, args...)
		return err
	}

	if err := runAdd(false); err != nil {
		// Retry with --ignore-errors so a single unreadable or transient file
		// does not break capture for the entire turn.
		retryErr := runAdd(true)
		var exitErr *exec.ExitError
		if retryErr != nil && (!errors.As(retryErr, &exitErr) || exitErr.ExitCode() != 1) {
			return "", truncated, fmt.Errorf("capture workspace: %w", err)
		}
	}
	b, err := gitEnv(ctx, cap.Repo, env, "write-tree")
	if err != nil {
		return "", truncated, fmt.Errorf("capture tree: %w", err)
	}
	return strings.TrimSpace(string(b)), truncated, nil
}

// BeginTurnCapture snapshots root before a turn without writing anything to the
// user's .git/refs or .git/objects directories.
func BeginTurnCapture(ctx context.Context, root model.Root, quarantineParent string) (*TurnCapture, error) {
	repo, rel, err := repository(ctx, root.Path)
	if err != nil {
		return nil, err
	}
	gitDir, err := GitDir(ctx, repo)
	if err != nil {
		return &TurnCapture{Root: root, Error: err.Error()}, err
	}
	cap := &TurnCapture{
		Root:             root,
		Repo:             repo,
		Rel:              rel,
		GitDir:           gitDir,
		QuarantineParent: quarantineParent,
	}
	if tree, clean := resolveCleanHeadTree(ctx, repo, rel); clean {
		cap.BeforeTree = tree
		cap.CleanBase = true
		return cap, nil
	}
	before, truncated, err := stageIsolatedTree(ctx, cap)
	if err != nil {
		cap.Close()
		cap.Error = err.Error()
		return cap, err
	}
	cap.BeforeTree = before
	cap.Truncated = truncated
	return cap, nil
}

// FinishTurnCapture computes the post-turn diff in the isolated quarantine
// directory, returns the summary + gzipped unified patch, and deletes all
// temporary capture files immediately.
func FinishTurnCapture(ctx context.Context, cap *TurnCapture) (model.RunChanges, []byte, error) {
	if cap == nil {
		return model.RunChanges{}, nil, nil
	}
	defer cap.Close()
	if cap.Error != "" {
		return model.RunChanges{Root: cap.Root, Error: cap.Error, Files: []model.DiffFile{}}, nil, nil
	}
	if cap.CleanBase {
		if afterTree, clean := resolveCleanHeadTree(ctx, cap.Repo, cap.Rel); clean && afterTree == cap.BeforeTree {
			return model.RunChanges{Root: cap.Root, Available: true, Files: []model.DiffFile{}}, nil, nil
		}
	}
	afterTree, afterTruncated, err := stageIsolatedTree(ctx, cap)
	if err != nil {
		return model.RunChanges{Root: cap.Root, Error: err.Error(), Files: []model.DiffFile{}}, nil, err
	}
	truncated := cap.Truncated || afterTruncated
	if afterTree == cap.BeforeTree {
		return model.RunChanges{Root: cap.Root, Available: true, Truncated: truncated, Files: []model.DiffFile{}}, nil, nil
	}
	env := cap.isolatedEnv()
	refs := []string{cap.BeforeTree, afterTree}
	files, err := diffFilesAtEnv(ctx, cap.Repo, cap.Rel, refs, DiffOptions{}, env)
	if err != nil {
		return model.RunChanges{Root: cap.Root, Error: err.Error(), Files: []model.DiffFile{}}, nil, err
	}
	if len(files) == 0 {
		return model.RunChanges{Root: cap.Root, Available: true, Truncated: truncated, Files: []model.DiffFile{}}, nil, nil
	}
	rawPatch, patchTruncated, err := materializeTurnPatch(ctx, cap.Repo, cap.Rel, refs, files, env)
	if err != nil {
		return model.RunChanges{Root: cap.Root, Error: err.Error(), Files: files}, nil, err
	}
	compressed, err := CompressPatch(rawPatch)
	if err != nil {
		return model.RunChanges{Root: cap.Root, Error: err.Error(), Files: files}, nil, err
	}
	return model.RunChanges{
		Root:      cap.Root,
		Available: true,
		Truncated: truncated || patchTruncated,
		Files:     files,
	}, compressed, nil
}

func materializeTurnPatch(ctx context.Context, repo, rel string, refs []string, files []model.DiffFile, env []string) (string, bool, error) {
	estLines := 0
	for _, f := range files {
		estLines += f.Additions + f.Deletions
	}
	runEnv := readOnlyEnv(env)
	if len(files) <= 200 && estLines <= 50_000 {
		args := diffArgs(rel, refs, DiffOptions{})
		b, err := gitEnv(ctx, repo, runEnv, append(args, "--patch", "--", rel)...)
		if err != nil {
			return "", false, err
		}
		if len(b) <= maxTurnPatchTotalBytes {
			return string(b), false, nil
		}
	}
	// Oversized turns fall back to per-file bounded materialization so one huge
	// generated file never prevents smaller edited files from being reviewable.
	var out strings.Builder
	truncated := false
	for _, f := range files {
		fullPath := filepath.ToSlash(filepath.Join(rel, f.Path))
		paths := []string{":(literal)" + fullPath, ":(exclude,literal)" + fullPath + "/"}
		args := append([]string{"--no-literal-pathspecs"}, diffArgs(rel, refs, DiffOptions{})...)
		b, err := gitEnv(ctx, repo, runEnv, append(append(args, "--patch", "--"), paths...)...)
		if err != nil {
			truncated = true
			continue
		}
		if len(b) == 0 {
			continue
		}
		if len(b) > maxTurnPatchFileBytes || out.Len()+len(b) > maxTurnPatchTotalBytes {
			truncated = true
			continue
		}
		out.Write(b)
		if !strings.HasSuffix(out.String(), "\n") {
			out.WriteByte('\n')
		}
	}
	return out.String(), truncated, nil
}

func CompressPatch(patch string) ([]byte, error) {
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := io.WriteString(zw, patch); err != nil {
		_ = zw.Close()
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func DecompressPatch(data []byte, encoding string) (string, error) {
	if len(data) == 0 {
		return "", nil
	}
	switch encoding {
	case "", "plain":
		return string(data), nil
	case turnDiffEncodingGzip:
		zr, err := gzip.NewReader(bytes.NewReader(data))
		if err != nil {
			return "", err
		}
		defer zr.Close()
		// Bound decompression against unexpected corrupt payloads.
		raw, err := io.ReadAll(io.LimitReader(zr, (maxTurnPatchTotalBytes*2)+1))
		if err != nil {
			return "", err
		}
		if len(raw) > maxTurnPatchTotalBytes*2 {
			return "", errors.New("stored turn diff exceeds decompression limit")
		}
		return string(raw), nil
	default:
		return "", fmt.Errorf("unsupported turn diff encoding: %s", encoding)
	}
}

// StoredTurnDiff slices and summarizes a materialized unified diff patch
// persisted in Lever's database without consulting Git or the working tree.
func StoredTurnDiff(patch string, storedFiles []model.DiffFile, truncated bool, path string) (model.DiffResult, error) {
	result := model.DiffResult{Files: []model.DiffFile{}, Untracked: []string{}}
	var parsedFiles []model.DiffFile
	var selected string
	for rest := patch; rest != ""; {
		end := len(rest)
		if next := strings.Index(rest, "\ndiff --git "); next >= 0 {
			end = next + 1
		}
		section := rest[:end]
		file, err := codexPatchFile(section)
		if err != nil {
			return result, err
		}
		parsedFiles = append(parsedFiles, file)
		if path != "" && file.Path == path {
			selected = section
		}
		rest = rest[end:]
	}
	if len(storedFiles) > 0 {
		result.Files = slices.Clone(storedFiles)
	} else {
		result.Files = parsedFiles
	}
	if path != "" {
		if selected == "" {
			if truncated && slices.ContainsFunc(result.Files, func(f model.DiffFile) bool { return f.Path == path }) {
				return result, errors.New("file diff exceeded the turn snapshot size limit; inspect the file or Git history")
			}
			return result, fmt.Errorf("file is not in this turn diff: %w", fs.ErrNotExist)
		}
		return withPatch(result, selected, path)
	}
	if largeDiff(result.Files) {
		result.SingleFile = true
		return result, nil
	}
	return withPatch(result, patch, "")
}

const legacyTurnRefPrefix = "refs/lever/turns/"

// PruneLegacyTurnRefs safely removes legacy refs/lever/turns/* references left
// in user Git repositories by older Lever builds. No other refs are touched.
func PruneLegacyTurnRefs(ctx context.Context, dir string) (int, error) {
	repo, _, err := repository(ctx, dir)
	if err != nil {
		if errors.Is(err, ErrNotRepository) {
			return 0, nil
		}
		return 0, err
	}
	b, err := gitReadOnly(ctx, repo, "for-each-ref", "--format=%(refname)", legacyTurnRefPrefix)
	if err != nil {
		return 0, err
	}
	var refs []string
	for _, line := range strings.Split(string(b), "\n") {
		ref := strings.TrimSpace(line)
		if strings.HasPrefix(ref, legacyTurnRefPrefix) {
			refs = append(refs, ref)
		}
	}
	if len(refs) == 0 {
		return 0, nil
	}
	var stdin bytes.Buffer
	for _, ref := range refs {
		stdin.WriteString("delete ")
		stdin.WriteString(ref)
		stdin.WriteByte(0)
		stdin.WriteByte(0)
	}
	if _, err := gitEnvInput(ctx, repo, nil, &stdin, "update-ref", "--no-deref", "-z", "--stdin"); err != nil {
		return 0, err
	}
	return len(refs), nil
}
