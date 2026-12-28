package workspace

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"lever/internal/model"
)

const maxComparisonPatchBytes = 64 << 20 // 64 MiB safety cap

// ComparisonRepoInfo summarizes a Git repository's current HEAD and dirtiness
// for isolated comparison pre-checks without mutating repository state.
type ComparisonRepoInfo struct {
	HeadSHA   string
	HeadShort string
	Dirty     bool
}

// ExportedWorktreePatch captures all changes in a comparison worktree relative
// to its base commit (including committed, staged, unstaged, and untracked
// non-ignored files) without writing refs or objects into the user's .git.
type ExportedWorktreePatch struct {
	Patch        []byte
	FilesChanged int
	FastForward  bool
	WinnerHead   string
}

// ComparisonApplyCheck reports whether an exported patch can be cleanly applied
// back to the base checkout without conflicts or clobbering uncommitted edits.
type ComparisonApplyCheck struct {
	CanApply    bool
	Blocker     string
	HasChanges  bool
	FastForward bool
}

// InspectComparisonRepo reads HEAD and working-tree dirtiness strictly read-only.
func InspectComparisonRepo(ctx context.Context, sourceRoot string) (ComparisonRepoInfo, error) {
	headBytes, err := gitReadOnly(ctx, sourceRoot, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return ComparisonRepoInfo{}, fmt.Errorf("repository has no commits yet (HEAD is unborn)")
	}
	headSHA := strings.TrimSpace(string(headBytes))
	shortBytes, err := gitReadOnly(ctx, sourceRoot, "rev-parse", "--short", "HEAD")
	headShort := ""
	if err == nil {
		headShort = strings.TrimSpace(string(shortBytes))
	} else if len(headSHA) >= 7 {
		headShort = headSHA[:7]
	}
	statusBytes, err := gitReadOnly(ctx, sourceRoot, "status", "--porcelain", "--untracked-files=normal")
	if err != nil {
		return ComparisonRepoInfo{}, err
	}
	return ComparisonRepoInfo{
		HeadSHA:   headSHA,
		HeadShort: headShort,
		Dirty:     len(bytes.TrimSpace(statusBytes)) > 0,
	}, nil
}

// ExportWorktreePatch exports a lossless binary-safe unified diff of checkout
// relative to copy.Base using a quarantined temporary index and object dir.
func ExportWorktreePatch(ctx context.Context, copy model.CopyCheckout) (ExportedWorktreePatch, error) {
	if copy.Base == "" {
		return ExportedWorktreePatch{}, errors.New("comparison worktree is missing its base commit")
	}
	if err := ValidateCheckout(ctx, copy); err != nil {
		return ExportedWorktreePatch{}, err
	}

	// Check whether the worktree consists strictly of clean fast-forwardable commits ahead of copy.Base.
	var fastForward bool
	var winnerHead string
	if headBytes, err := gitReadOnly(ctx, copy.Path, "rev-parse", "--verify", "HEAD"); err == nil {
		winnerHead = strings.TrimSpace(string(headBytes))
	}
	wtStatus, err := gitReadOnly(ctx, copy.Path, "status", "--porcelain", "--untracked-files=normal")
	if err != nil {
		return ExportedWorktreePatch{}, err
	}
	wtClean := len(bytes.TrimSpace(wtStatus)) == 0
	if wtClean && winnerHead != "" && winnerHead != copy.Base {
		if _, err := gitReadOnly(ctx, copy.Path, "merge-base", "--is-ancestor", copy.Base, winnerHead); err == nil {
			fastForward = true
		}
	}

	// Fast path: clean worktree at the exact base commit -> zero changes.
	if wtClean && winnerHead == copy.Base {
		return ExportedWorktreePatch{}, nil
	}

	quarantine, err := os.MkdirTemp("", "lever-cmp-patch-")
	if err != nil {
		return ExportedWorktreePatch{}, err
	}
	defer os.RemoveAll(quarantine)

	objDir := filepath.Join(quarantine, "objects")
	if err := os.Mkdir(objDir, 0700); err != nil {
		return ExportedWorktreePatch{}, err
	}
	indexFile := filepath.Join(quarantine, "index")
	env := []string{
		"GIT_INDEX_FILE=" + indexFile,
		"GIT_OBJECT_DIRECTORY=" + objDir,
		"GIT_QUARANTINE_PATH=" + objDir,
		"GIT_ALTERNATE_OBJECT_DIRECTORIES=" + quoteGitAlternatePath(filepath.Join(copy.GitDir, "objects")),
		"GIT_OPTIONAL_LOCKS=0",
	}

	if _, err := gitEnv(ctx, copy.Path, env, "read-tree", copy.Base); err != nil {
		return ExportedWorktreePatch{}, fmt.Errorf("read base tree: %w", err)
	}
	if _, err := gitEnv(ctx, copy.Path, env, "add", "-A"); err != nil {
		return ExportedWorktreePatch{}, fmt.Errorf("stage worktree snapshot: %w", err)
	}
	nameBytes, err := gitEnv(ctx, copy.Path, env, "diff", "--cached", "--name-only", "-z", copy.Base)
	if err != nil {
		return ExportedWorktreePatch{}, fmt.Errorf("list worktree changes: %w", err)
	}
	filesChanged := 0
	for _, entry := range bytes.Split(nameBytes, []byte{0}) {
		if len(entry) > 0 {
			filesChanged++
		}
	}
	if filesChanged == 0 {
		return ExportedWorktreePatch{FastForward: fastForward, WinnerHead: winnerHead}, nil
	}

	patchBytes, err := gitEnv(ctx, copy.Path, env, "diff", "--cached", "--binary", "--full-index", copy.Base)
	if err != nil {
		return ExportedWorktreePatch{}, fmt.Errorf("export worktree patch: %w", err)
	}
	if len(patchBytes) > maxComparisonPatchBytes {
		return ExportedWorktreePatch{}, fmt.Errorf("worktree diff exceeds %d MiB limit; keep the worktree instead", maxComparisonPatchBytes>>20)
	}
	return ExportedWorktreePatch{
		Patch:        patchBytes,
		FilesChanged: filesChanged,
		FastForward:  fastForward,
		WinnerHead:   winnerHead,
	}, nil
}

// CheckApplyToBase verifies strictly read-only whether exported changes can be
// landed into copy.Source without clobbering uncommitted edits or conflicts.
func CheckApplyToBase(ctx context.Context, copy model.CopyCheckout, exported ExportedWorktreePatch) (ComparisonApplyCheck, error) {
	info, err := InspectComparisonRepo(ctx, copy.Source)
	if err != nil {
		return ComparisonApplyCheck{CanApply: false, Blocker: err.Error()}, nil
	}
	if info.Dirty {
		return ComparisonApplyCheck{
			CanApply:   false,
			Blocker:    "Base workspace has uncommitted changes",
			HasChanges: exported.FilesChanged > 0,
		}, nil
	}
	if exported.FilesChanged == 0 {
		return ComparisonApplyCheck{
			CanApply:    true,
			HasChanges:  false,
			FastForward: exported.FastForward && info.HeadSHA == copy.Base,
		}, nil
	}
	if exported.FastForward && info.HeadSHA == copy.Base && exported.WinnerHead != "" {
		return ComparisonApplyCheck{
			CanApply:    true,
			HasChanges:  true,
			FastForward: true,
		}, nil
	}
	if _, err := gitEnvInput(ctx, copy.Source, nil, bytes.NewReader(exported.Patch), "apply", "--check", "--binary"); err != nil {
		return ComparisonApplyCheck{
			CanApply:   false,
			Blocker:    "Changes conflict with the current base workspace; keep the winner worktree instead",
			HasChanges: true,
		}, nil
	}
	return ComparisonApplyCheck{
		CanApply:   true,
		HasChanges: true,
	}, nil
}

// ApplyToBase lands exported changes into copy.Source after re-checking that
// copy.Source is clean and conflict-free.
func ApplyToBase(ctx context.Context, copy model.CopyCheckout, exported ExportedWorktreePatch) error {
	check, err := CheckApplyToBase(ctx, copy, exported)
	if err != nil {
		return err
	}
	if !check.CanApply {
		if check.Blocker != "" {
			return errors.New(check.Blocker)
		}
		return errors.New("cannot apply changes cleanly to the base workspace")
	}
	if !check.HasChanges {
		return nil
	}
	if check.FastForward && exported.WinnerHead != "" {
		if _, err := git(ctx, copy.Source, "merge", "--ff-only", exported.WinnerHead); err != nil {
			return fmt.Errorf("fast-forward base branch: %w", err)
		}
		return nil
	}
	if _, err := gitEnvInput(ctx, copy.Source, nil, bytes.NewReader(exported.Patch), "apply", "--binary"); err != nil {
		return fmt.Errorf("apply winner patch: %w", err)
	}
	return nil
}

// ForceDeleteManagedBranch removes an ephemeral Lever-managed branch created
// for a comparison after its worktree has been removed and verified unused.
func ForceDeleteManagedBranch(ctx context.Context, copy model.CopyCheckout) {
	if copy.Base == "" || !strings.HasPrefix(copy.Branch, "lever/") {
		return
	}
	if isBranchCheckedOut(ctx, copy.GitDir, copy.Branch) {
		return
	}
	_, _ = git(ctx, copy.GitDir, "branch", "-D", "--", copy.Branch)
}
