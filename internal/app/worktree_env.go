package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"maps"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"lever/internal/model"
	"lever/internal/store"
	"lever/internal/workspace"
)

// WorktreePortOffsetStep is multiplied by a worktree's 1-based slot index to
// derive LEVER_PORT_OFFSET (slot 1 -> +100, slot 2 -> +200, ...).
const WorktreePortOffsetStep = 100

// WorktreeEnvInfo bundles the matched Lever-managed worktree checkout and its
// derived non-secret environment variables.
type WorktreeEnvInfo struct {
	Checkout model.CopyCheckout
	Env      map[string]string
}

func cloneBoolPtr(v *bool) *bool {
	if v == nil {
		return nil
	}
	b := *v
	return &b
}

// WorktreeEnvForCheckout builds the deterministic non-secret workspace
// environment variables for a Git worktree checkout. Returns nil for non-worktree
// or primary-repo paths.
func WorktreeEnvForCheckout(checkout model.CopyCheckout) map[string]string {
	if checkout.Source == "" || checkout.Path == "" || checkout.Path == checkout.Source {
		return nil
	}
	env := map[string]string{
		"LEVER_SOURCE_ROOT": checkout.Source,
	}
	if checkout.Branch != "" {
		env["LEVER_WORKTREE_BRANCH"] = checkout.Branch
	}
	if checkout.Name != "" {
		env["LEVER_WORKTREE_NAME"] = checkout.Name
	}
	if checkout.Slot > 0 {
		env["LEVER_WORKTREE_SLOT"] = strconv.Itoa(checkout.Slot)
		env["LEVER_PORT_OFFSET"] = strconv.Itoa(checkout.Slot * WorktreePortOffsetStep)
	}
	return env
}

// WorktreeEnvSlice formats an env map as sorted "KEY=VALUE" entries.
func WorktreeEnvSlice(env map[string]string) []string {
	if len(env) == 0 {
		return nil
	}
	out := make([]string, 0, len(env))
	for _, k := range slices.Sorted(maps.Keys(env)) {
		out = append(out, k+"="+env[k])
	}
	return out
}

func mergeEnvSlice(base []string, extra map[string]string) []string {
	if len(extra) == 0 {
		return base
	}
	sameKey := func(a, b string) bool {
		if runtime.GOOS == "windows" {
			return strings.EqualFold(a, b)
		}
		return a == b
	}
	keys := slices.Sorted(maps.Keys(extra))
	out := make([]string, 0, len(base)+len(extra))
	for _, entry := range base {
		k, _, _ := strings.Cut(entry, "=")
		if slices.ContainsFunc(keys, func(target string) bool { return sameKey(k, target) }) {
			continue
		}
		out = append(out, entry)
	}
	for _, k := range keys {
		out = append(out, k+"="+extra[k])
	}
	return out
}

// allocateWorktreeSlotTx picks the smallest unused positive slot across all
// Lever-managed worktrees on this host (both Agent-owned and Project-owned).
func allocateWorktreeSlotTx(ctx context.Context, q store.Queryer) (int, error) {
	rows, err := q.QueryContext(ctx, `
SELECT DISTINCT CAST(json_extract(data,'$.slot') AS INTEGER) AS slot
FROM (
  SELECT data FROM worktrees
  UNION ALL
  SELECT data FROM project_worktrees
)
WHERE COALESCE(json_extract(data,'$.base'),'') != ''
  AND CAST(COALESCE(json_extract(data,'$.slot'),0) AS INTEGER) > 0`)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	used := make(map[int]bool)
	for rows.Next() {
		var slot int
		if err := rows.Scan(&slot); err != nil {
			return 0, err
		}
		if slot > 0 {
			used[slot] = true
		}
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	for slot := 1; ; slot++ {
		if !used[slot] {
			return slot, nil
		}
	}
}

type worktreeRecord struct {
	project  bool
	ownerID  string
	checkout model.CopyCheckout
}

func (a *App) ensureWorktreeRecordSlot(ctx context.Context, rec worktreeRecord) model.CopyCheckout {
	if rec.checkout.Base == "" || rec.checkout.Slot > 0 || rec.checkout.ID == "" {
		return rec.checkout
	}
	owner := worktreeOwner{project: rec.project, id: rec.ownerID}
	updated := rec.checkout
	writeCtx := context.WithoutCancel(ctx)
	if err := a.Store.Write(writeCtx, func(tx *sql.Tx) error {
		cur, err := getCheckoutForOwner(writeCtx, tx, owner, rec.checkout.ID)
		if err != nil {
			return err
		}
		if cur.Base == "" || cur.Slot > 0 {
			updated = cur
			return nil
		}
		slot, err := allocateWorktreeSlotTx(writeCtx, tx)
		if err != nil {
			return err
		}
		cur.Slot = slot
		if err := updateCheckoutForOwner(writeCtx, tx, owner, cur); err != nil {
			return err
		}
		updated = cur
		return emitWorktreesEvent(tx)
	}); err != nil {
		return rec.checkout
	}
	return updated
}

func (a *App) ensureCheckoutSlot(ctx context.Context, owner worktreeOwner, checkout model.CopyCheckout) model.CopyCheckout {
	if checkout.Base == "" || checkout.Slot > 0 || checkout.ID == "" {
		return checkout
	}
	return a.ensureWorktreeRecordSlot(ctx, worktreeRecord{
		project:  owner.project,
		ownerID:  owner.id,
		checkout: checkout,
	})
}

func (a *App) findManagedWorktreeForPath(ctx context.Context, targetPath string) (worktreeRecord, bool) {
	if a == nil || a.Store == nil || strings.TrimSpace(targetPath) == "" {
		return worktreeRecord{}, false
	}
	canonical := targetPath
	if resolved, err := workspace.Canonical(targetPath); err == nil {
		canonical = resolved
	}
	rows, err := a.Store.ReadDB().QueryContext(ctx, `
SELECT 0 AS is_project, agent_id AS owner_id, data FROM worktrees
WHERE COALESCE(json_extract(data,'$.base'),'') != ''
UNION ALL
SELECT 1 AS is_project, project_id AS owner_id, data FROM project_worktrees
WHERE COALESCE(json_extract(data,'$.base'),'') != ''`)
	if err != nil {
		return worktreeRecord{}, false
	}
	defer rows.Close()

	var best worktreeRecord
	bestLen := -1
	for rows.Next() {
		var isProj int
		var ownerID, raw string
		if err := rows.Scan(&isProj, &ownerID, &raw); err != nil {
			continue
		}
		var checkout model.CopyCheckout
		if err := json.Unmarshal([]byte(raw), &checkout); err != nil {
			continue
		}
		if checkout.Path == "" || !checkout.Ready {
			continue
		}
		if workspace.Contains(checkout.Path, canonical) && len(checkout.Path) > bestLen {
			best = worktreeRecord{project: isProj == 1, ownerID: ownerID, checkout: checkout}
			bestLen = len(checkout.Path)
		}
	}
	return best, bestLen >= 0
}

// WorktreeEnvForPath resolves the Lever-managed worktree containing targetPath
// and returns its non-secret environment variables. Legacy worktrees without a
// slot are lazily assigned a persistent slot on first lookup.
func (a *App) WorktreeEnvForPath(ctx context.Context, targetPath string) WorktreeEnvInfo {
	rec, ok := a.findManagedWorktreeForPath(ctx, targetPath)
	if !ok {
		return WorktreeEnvInfo{}
	}
	checkout := a.ensureWorktreeRecordSlot(ctx, rec)
	return WorktreeEnvInfo{
		Checkout: checkout,
		Env:      WorktreeEnvForCheckout(checkout),
	}
}

// WorktreeEnvForScope resolves the Lever-managed worktree for a session Scope,
// preferring the primary root before falling back to other roots in the Scope.
func (a *App) WorktreeEnvForScope(ctx context.Context, scope model.Scope) WorktreeEnvInfo {
	if primary, err := workspace.Root(scope, scope.PrimaryRootID); err == nil && primary != "" {
		if info := a.WorktreeEnvForPath(ctx, primary); len(info.Env) > 0 {
			return info
		}
	}
	for _, root := range scope.Roots {
		if root.Path == "" {
			continue
		}
		if info := a.WorktreeEnvForPath(ctx, root.Path); len(info.Env) > 0 {
			return info
		}
	}
	return WorktreeEnvInfo{}
}

// WorktreePromptDirective builds a concise runtime-neutral context hint so any
// coding agent running inside a Lever-managed worktree knows its slot, port
// offset, and source repository path.
func WorktreePromptDirective(info WorktreeEnvInfo) string {
	slot := info.Checkout.Slot
	if slot <= 0 {
		return ""
	}
	offset := slot * WorktreePortOffsetStep
	var b strings.Builder
	fmt.Fprintf(&b, "This workspace runs in an isolated Git worktree (slot #%d", slot)
	if info.Checkout.Source != "" {
		fmt.Fprintf(&b, ", source repo: %s", info.Checkout.Source)
	}
	fmt.Fprintf(&b, "). Env vars LEVER_WORKTREE_SLOT=%d, LEVER_PORT_OFFSET=%d, and LEVER_SOURCE_ROOT are set; when launching local dev servers or tests, offset default ports by +%d (or pick an unused port) to avoid colliding with parallel worktrees.", slot, offset, offset)
	return b.String()
}
