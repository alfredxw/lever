package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"lever/internal/model"
	"lever/internal/store"
	"lever/internal/workspace"
)

const legacyTurnRefsPrunedKey = "legacy_turn_refs_pruned_v1"

var turnDiffPruneInterval = 6 * time.Hour

func (a *App) pruneTurnDiffs(ctx context.Context) {
	if a == nil || a.Store == nil {
		return
	}
	if _, err := a.Store.PruneRunChangeDiffs(ctx, store.DefaultTurnChangeDiffBudgetBytes); err != nil && ctx.Err() == nil {
		slog.Warn("prune run change diffs", "error", err)
	}
	if _, err := a.Store.PruneRunTurnDiffs(ctx, store.DefaultTurnDiffBudgetBytes); err != nil && ctx.Err() == nil {
		slog.Warn("prune run turn diffs", "error", err)
	}
}

func (a *App) runPeriodicTurnDiffPrune() {
	interval := turnDiffPruneInterval
	if interval <= 0 {
		interval = 6 * time.Hour
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-a.ctx.Done():
			return
		case <-ticker.C:
			a.pruneTurnDiffs(a.ctx)
		}
	}
}

// cleanupTurnCaptureTemp removes any leftover isolated quarantine directories
// left behind if the previous Host process exited unexpectedly mid-turn.
func (a *App) cleanupTurnCaptureTemp() {
	if a == nil || a.Store == nil || a.Store.Dir == "" {
		return
	}
	_ = os.RemoveAll(filepath.Join(a.Store.Dir, "tmp", "turn-capture"))
}

// PruneLegacyTurnRefsOnce runs a one-time safe cleanup removing legacy
// refs/lever/turns/* references created by older builds across known workspace
// repositories. No user branches, tags, or working tree files are modified.
func (a *App) PruneLegacyTurnRefsOnce(ctx context.Context) error {
	if a == nil || a.Store == nil {
		return nil
	}
	var done string
	err := a.Store.ReadDB().QueryRowContext(ctx, "SELECT value FROM settings WHERE key=?", legacyTurnRefsPrunedKey).Scan(&done)
	if err == nil && done == "1" {
		return nil
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}

	paths := a.collectKnownRepoPaths(ctx)
	seenGitDirs := make(map[string]struct{})
	totalPruned := 0
	for _, p := range paths {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if p == "" {
			continue
		}
		repoCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		gitDir, err := workspace.GitDir(repoCtx, p)
		if err != nil {
			cancel()
			continue
		}
		if _, seen := seenGitDirs[gitDir]; seen {
			cancel()
			continue
		}
		seenGitDirs[gitDir] = struct{}{}
		removed, err := workspace.PruneLegacyTurnRefs(repoCtx, p)
		cancel()
		if err != nil {
			slog.Warn("prune legacy turn refs", "path", p, "error", err)
			continue
		}
		totalPruned += removed
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if totalPruned > 0 {
		slog.Info("pruned legacy refs/lever/turns references", "repos", len(seenGitDirs), "refs", totalPruned)
	}
	return a.Store.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `
INSERT INTO settings(key,value) VALUES(?,?)
ON CONFLICT(key) DO UPDATE SET value=excluded.value`, legacyTurnRefsPrunedKey, "1")
		return err
	})
}

func (a *App) collectKnownRepoPaths(ctx context.Context) []string {
	var paths []string
	seen := make(map[string]struct{})
	add := func(p string) {
		if p == "" {
			return
		}
		if _, ok := seen[p]; ok {
			return
		}
		seen[p] = struct{}{}
		paths = append(paths, p)
	}

	if agents, err := store.List[model.Agent](ctx, a.Store.ReadDB(), "SELECT data FROM agents"); err == nil {
		for _, ag := range agents {
			for _, r := range ag.Profile.Roots {
				add(r.Path)
			}
		}
	}
	if rows, err := a.Store.ReadDB().QueryContext(ctx, "SELECT data FROM projects"); err == nil {
		for rows.Next() {
			var raw string
			if rows.Scan(&raw) == nil {
				var proj struct {
					Roots []model.Root `json:"roots"`
				}
				if json.Unmarshal([]byte(raw), &proj) == nil {
					for _, r := range proj.Roots {
						add(r.Path)
					}
				}
			}
		}
		_ = rows.Close()
	}
	for _, query := range []string{
		"SELECT source, path FROM worktrees",
		"SELECT source, path FROM project_worktrees",
	} {
		if rows, err := a.Store.ReadDB().QueryContext(ctx, query); err == nil {
			for rows.Next() {
				var src, p string
				if rows.Scan(&src, &p) == nil {
					add(src)
					add(p)
				}
			}
			_ = rows.Close()
		}
	}
	return paths
}
