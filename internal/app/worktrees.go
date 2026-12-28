package app

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"

	"lever/internal/analytics"
	"lever/internal/model"
	"lever/internal/provider"
	"lever/internal/store"
	"lever/internal/workspace"
)

var copyID = regexp.MustCompile(`^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)

type worktreeStore interface {
	store.Queryer
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func emitWorktreesEvent(tx *sql.Tx) error {
	return store.Event(tx, model.Event{Type: "worktrees"})
}

// lockWorktreeKeys serializes Git worktree mutations per canonical repository
// gitDir (or owner key) instead of blocking unrelated repositories globally.
// Keys are deduplicated and acquired in sorted order to prevent deadlocks.
func (a *App) lockWorktreeKeys(keys ...string) func() {
	unique := make([]string, 0, len(keys))
	for _, key := range keys {
		key = strings.TrimSpace(key)
		if key == "" || slices.Contains(unique, key) {
			continue
		}
		unique = append(unique, key)
	}
	if len(unique) == 0 {
		return func() {}
	}
	slices.Sort(unique)
	locks := make([]*sync.Mutex, len(unique))
	a.worktreeLocksMu.Lock()
	if a.worktreeLocks == nil {
		a.worktreeLocks = make(map[string]*sync.Mutex)
	}
	for i, key := range unique {
		mu := a.worktreeLocks[key]
		if mu == nil {
			mu = &sync.Mutex{}
			a.worktreeLocks[key] = mu
		}
		locks[i] = mu
	}
	a.worktreeLocksMu.Unlock()
	for _, mu := range locks {
		mu.Lock()
	}
	return func() {
		for i := len(locks) - 1; i >= 0; i-- {
			locks[i].Unlock()
		}
	}
}

func (a *App) worktreeTrashRoot() string {
	if a == nil || a.Store == nil || a.Store.Dir == "" {
		return ""
	}
	dir := a.Store.Dir
	if canonical, err := workspace.Canonical(dir); err == nil {
		dir = canonical
	}
	return filepath.Join(dir, "worktrees", workspace.WorktreeTrashDirName)
}

func (a *App) runWorktreeTrashWorker() {
	defer a.wg.Done()
	for path := range a.trashQueue {
		if path != "" {
			_ = os.RemoveAll(path)
		}
	}
}

func (a *App) enqueueWorktreeTrash(trashPath string) {
	if trashPath == "" {
		return
	}
	a.trashQueueMu.Lock()
	if a.trashClosed || a.trashQueue == nil {
		a.trashQueueMu.Unlock()
		return
	}
	select {
	case a.trashQueue <- trashPath:
		a.trashQueueMu.Unlock()
		return
	default:
		// Queue full: fall back to direct cleanup in a bounded goroutine.
		a.trashQueueMu.Unlock()
		go func() { _ = os.RemoveAll(trashPath) }()
	}
}

func (a *App) closeWorktreeTrashQueue() {
	a.trashQueueMu.Lock()
	if !a.trashClosed && a.trashQueue != nil {
		a.trashClosed = true
		close(a.trashQueue)
	}
	a.trashQueueMu.Unlock()
}

func (a *App) sweepWorktreeTrash(ctx context.Context) {
	workspace.SweepWorktreeTrash(ctx, a.worktreeTrashRoot())
}

func getCheckoutForOwner(ctx context.Context, q store.Queryer, owner worktreeOwner, id string) (model.CopyCheckout, error) {
	return store.Get[model.CopyCheckout](ctx, q, "SELECT data FROM "+owner.worktreeTable()+" WHERE "+owner.ownerColumn()+"=? AND id=?", owner.id, id)
}

func listCheckoutsForOwner(ctx context.Context, q store.Queryer, owner worktreeOwner) ([]model.CopyCheckout, error) {
	return store.List[model.CopyCheckout](ctx, q, "SELECT data FROM "+owner.worktreeTable()+" WHERE "+owner.ownerColumn()+"=? ORDER BY rowid DESC", owner.id)
}

func worktreeCatalogueForOwner(ctx context.Context, q store.Queryer, owner worktreeOwner) (map[string]model.CopyCheckout, error) {
	checkouts, err := listCheckoutsForOwner(ctx, q, owner)
	catalogue := make(map[string]model.CopyCheckout, len(checkouts))
	for _, checkout := range checkouts {
		catalogue[checkout.ID] = checkout
	}
	return catalogue, err
}

func registerCheckoutForOwner(ctx context.Context, q worktreeStore, owner worktreeOwner, checkout model.CopyCheckout) (model.CopyCheckout, error) {
	table, col := owner.worktreeTable(), owner.ownerColumn()
	existing, err := store.Get[model.CopyCheckout](ctx, q, "SELECT data FROM "+table+" WHERE "+col+"=? AND source=? AND path=?", owner.id, checkout.Source, checkout.Path)
	if !errors.Is(err, sql.ErrNoRows) {
		return existing, err
	}
	if checkout.ID == "" {
		checkout.ID = ID()
	}
	_, err = q.ExecContext(ctx, "INSERT INTO "+table+"(id,"+col+",source,path,data) VALUES(?,?,?,?,?)",
		checkout.ID, owner.id, checkout.Source, checkout.Path, store.JSON(checkout))
	return checkout, err
}

func updateCheckoutForOwner(ctx context.Context, q worktreeStore, owner worktreeOwner, checkout model.CopyCheckout) error {
	_, err := q.ExecContext(ctx, "UPDATE "+owner.worktreeTable()+" SET data=? WHERE id=?", store.JSON(checkout), checkout.ID)
	return err
}

func reserveCheckoutForOwner(ctx context.Context, q worktreeStore, owner worktreeOwner, checkout model.CopyCheckout) (model.CopyCheckout, error) {
	if checkout.Base != "" {
		var reserved bool
		if owner.project {
			err := q.QueryRowContext(ctx, `SELECT EXISTS(
SELECT 1 FROM project_worktrees WHERE path=? AND (project_id!=? OR source!=? OR COALESCE(json_extract(data,'$.base'),'')!=?)
) OR EXISTS(SELECT 1 FROM worktrees WHERE path=?)`, checkout.Path, owner.id, checkout.Source, checkout.Base, checkout.Path).Scan(&reserved)
			if err != nil {
				return checkout, err
			}
		} else {
			err := q.QueryRowContext(ctx, `SELECT EXISTS(
SELECT 1 FROM worktrees WHERE path=? AND (agent_id!=? OR source!=? OR COALESCE(json_extract(data,'$.base'),'')!=?)
) OR EXISTS(SELECT 1 FROM project_worktrees WHERE path=?)`, checkout.Path, owner.id, checkout.Source, checkout.Base, checkout.Path).Scan(&reserved)
			if err != nil {
				return checkout, err
			}
		}
		if reserved {
			return checkout, conflict("The planned worktree path is already registered")
		}
		if checkout.Slot <= 0 {
			slot, err := allocateWorktreeSlotTx(ctx, q)
			if err != nil {
				return checkout, err
			}
			checkout.Slot = slot
		}
	}
	return registerCheckoutForOwner(ctx, q, owner, checkout)
}

func (a *App) worktreesForOwner(ctx context.Context, owner worktreeOwner) ([]model.CopyCheckout, error) {
	checkouts, err := listCheckoutsForOwner(ctx, a.Store.ReadDB(), owner)
	for i, checkout := range checkouts {
		if checkout.Ready {
			if path, err := workspace.Canonical(checkout.Path); err != nil || path != checkout.Path {
				checkouts[i].Error = "Worktree directory is unavailable: " + checkout.Path
			}
		}
	}
	return checkouts, err
}

func (a *App) Worktrees(ctx context.Context, agentID string) ([]model.CopyCheckout, error) {
	owner, err := a.agentWorktreeOwner(ctx, a.Store.ReadDB(), agentID)
	if err != nil {
		return nil, err
	}
	return a.worktreesForOwner(ctx, owner)
}

func (a *App) workingCopyOptionsForOwner(ctx context.Context, owner worktreeOwner, id string) (model.CopyOptions, error) {
	var options model.CopyOptions
	if !copyID.MatchString(id) {
		return options, invalid("A stable worktree request ID is required")
	}
	if owner.archived {
		return options, conflict("Agent is archived")
	}
	dir, err := workspace.Canonical(a.Store.Dir)
	if err != nil {
		return options, err
	}
	options.Scope = owner.scope
	repositories, err := scopeRepositories(ctx, options.Scope)
	if err != nil {
		return options, err
	}
	catalogue, err := listCheckoutsForOwner(ctx, a.Store.ReadDB(), owner)
	if err != nil {
		return options, err
	}
	options.Groups = make([]model.CheckoutOptions, 0, len(repositories))
	for i, repo := range repositories {
		head, bases, existing, err := workspace.CheckoutOptions(ctx, repo.Source)
		if err != nil {
			return options, err
		}
		existing = slices.DeleteFunc(existing, func(item model.GitCheckout) bool { return item.Path == repo.Source })
		for j, item := range existing {
			if index := slices.IndexFunc(catalogue, func(checkout model.CopyCheckout) bool {
				return checkout.Source == repo.Source && checkout.Path == item.Path
			}); index >= 0 {
				existing[j].Name = catalogue[index].Name
			}
		}
		slot := i + 1
		repo.Head, repo.Bases, repo.Existing = head, bases, existing
		repo.Setup = owner.worktreeSetup[repo.GitDir]
		repo.SyncLocalEnv = owner.syncLocalEnv
		if owner.syncLocalEnv {
			repo.LocalEnvFiles = workspace.ListIgnoredEnvFiles(ctx, repo.Source)
		}
		repo.NewPath = filepath.Join(dir, "worktrees", id, fmt.Sprintf("%d-%s", slot, filepath.Base(repo.Source)))
		repo.NewBranch = workspace.ManagedWorktreeBranch("", id, slot)
		options.Groups = append(options.Groups, repo)
	}
	return options, nil
}

func (a *App) WorkingCopyOptions(ctx context.Context, agentID, id string) (model.CopyOptions, error) {
	owner, err := a.agentWorktreeOwner(ctx, a.Store.ReadDB(), agentID)
	if err != nil {
		return model.CopyOptions{}, err
	}
	return a.workingCopyOptionsForOwner(ctx, owner, id)
}

func planCheckout(repositories []model.CheckoutOptions, choice model.CopyChoice, name, requestID string) (model.CopyCheckout, error) {
	index := slices.IndexFunc(repositories, func(repo model.CheckoutOptions) bool { return repo.Source == choice.Source })
	if index < 0 || (choice.Base == "") == (choice.Path == "") {
		return model.CopyCheckout{}, invalid("Select one checkout or starting commit for a Scope repository")
	}
	repo := repositories[index]
	checkout := model.CopyCheckout{Source: repo.Source, GitDir: repo.GitDir}
	if choice.Base != "" {
		if !slices.ContainsFunc(repo.Bases, func(base model.GitCommit) bool { return base.Hash == choice.Base }) {
			return checkout, conflict("The starting commit changed; refresh the checkout options")
		}
		if workspace.Contains(repo.Source, repo.NewPath) {
			return checkout, invalid("The Lever data directory must be outside the repository to create its worktree")
		}
		branch := repo.NewBranch
		if requestID != "" {
			branch = workspace.ManagedWorktreeBranch(name, requestID, index+1)
		}
		checkout.Path, checkout.Branch, checkout.Base, checkout.Name = repo.NewPath, branch, choice.Base, name
	} else {
		index := slices.IndexFunc(repo.Existing, func(item model.GitCheckout) bool { return item.Path == choice.Path })
		if index < 0 {
			return checkout, invalid("Select an existing checkout from the same Git repository")
		}
		checkout.Path, checkout.Branch, checkout.Name = choice.Path, repo.Existing[index].Branch, repo.Existing[index].Name
	}
	return checkout, nil
}

func (a *App) createWorktreeForOwner(ctx context.Context, owner worktreeOwner, in model.CreateWorktree) (model.CopyCheckout, error) {
	if !copyID.MatchString(in.ID) {
		return model.CopyCheckout{}, invalid("A stable worktree request ID is required")
	}
	name := strings.TrimSpace(in.Name)
	if len(name) > 100 || (in.Choice.Base != "" && name == "") {
		return model.CopyCheckout{}, invalid("Enter a worktree name (up to 100 characters)")
	}
	options, err := a.workingCopyOptionsForOwner(ctx, owner, in.ID)
	if err != nil {
		return model.CopyCheckout{}, err
	}
	lockKey := "owner:" + owner.id
	if idx := slices.IndexFunc(options.Groups, func(repo model.CheckoutOptions) bool { return repo.Source == in.Choice.Source }); idx >= 0 && options.Groups[idx].GitDir != "" {
		lockKey = options.Groups[idx].GitDir
	}
	unlock := a.lockWorktreeKeys(lockKey)
	defer unlock()

	existing, err := getCheckoutForOwner(ctx, a.Store.ReadDB(), owner, in.ID)
	if err == nil {
		if existing.Source != in.Choice.Source || existing.Base != in.Choice.Base ||
			(in.Choice.Base != "" && (in.Choice.Path != "" || existing.Name != name)) ||
			(in.Choice.Base == "" && existing.Path != in.Choice.Path) {
			return existing, conflict("This request ID already belongs to a different worktree")
		}
		if !slices.ContainsFunc(options.Groups, func(repo model.CheckoutOptions) bool {
			return repo.Source == existing.Source && repo.GitDir == existing.GitDir
		}) {
			return existing, conflict("The repository is no longer in the Agent Scope")
		}
		return a.prepareCheckoutForOwner(ctx, owner, existing)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return existing, err
	}
	checkout, err := planCheckout(options.Groups, in.Choice, name, in.ID)
	if err != nil {
		return checkout, err
	}
	checkout.ID = in.ID
	if err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		saved, err := reserveCheckoutForOwner(ctx, tx, owner, checkout)
		if err != nil {
			return err
		}
		checkout = saved
		return emitWorktreesEvent(tx)
	}); err != nil {
		return checkout, err
	}
	return a.prepareCheckoutForOwner(ctx, owner, checkout)
}

func (a *App) CreateWorktree(ctx context.Context, agentID string, in model.CreateWorktree) (model.CopyCheckout, error) {
	owner, err := a.agentWorktreeOwner(ctx, a.Store.ReadDB(), agentID)
	if err != nil {
		return model.CopyCheckout{}, err
	}
	checkout, err := a.createWorktreeForOwner(ctx, owner, in)
	if err == nil {
		a.RecordAnalyticsAction(analytics.ActionWorktreeCreated)
	}
	return checkout, err
}

func (a *App) prepareWorktreeForOwner(ctx context.Context, owner worktreeOwner, id string) (model.CopyCheckout, error) {
	checkout, err := getCheckoutForOwner(ctx, a.Store.ReadDB(), owner, id)
	if err != nil {
		return checkout, err
	}
	lockKey := checkout.GitDir
	if lockKey == "" {
		lockKey = "owner:" + owner.id
	}
	unlock := a.lockWorktreeKeys(lockKey)
	defer unlock()

	checkout, err = getCheckoutForOwner(ctx, a.Store.ReadDB(), owner, id)
	if err != nil {
		return checkout, err
	}
	if owner.archived {
		return checkout, conflict("Agent is archived")
	}
	repositories, err := scopeRepositories(ctx, owner.scope)
	if err != nil {
		return checkout, err
	}
	if !slices.ContainsFunc(repositories, func(repo model.CheckoutOptions) bool {
		return repo.Source == checkout.Source && repo.GitDir == checkout.GitDir
	}) {
		return checkout, conflict("The repository is no longer in the Agent Scope")
	}
	return a.prepareCheckoutForOwner(ctx, owner, checkout)
}

func (a *App) PrepareWorktree(ctx context.Context, agentID, id string) (model.CopyCheckout, error) {
	owner, err := a.agentWorktreeOwner(ctx, a.Store.ReadDB(), agentID)
	if err != nil {
		return model.CopyCheckout{}, err
	}
	return a.prepareWorktreeForOwner(ctx, owner, id)
}

func (a *App) prepareCheckoutForOwner(ctx context.Context, owner worktreeOwner, checkout model.CopyCheckout) (model.CopyCheckout, error) {
	if checkout.Ready {
		return checkout, nil
	}
	if err := workspace.PrepareCheckout(ctx, checkout); err != nil {
		checkout.Error = err.Error()
	} else {
		checkout.Ready, checkout.Error = true, ""
		if checkout.Base != "" && owner.syncLocalEnv {
			synced, syncErr := workspace.SyncIgnoredEnvFiles(ctx, checkout.Source, checkout.Path)
			if syncErr != nil {
				slog.Warn("sync local env files into worktree", "source", checkout.Source, "worktree", checkout.Path, "error", syncErr)
			}
			if len(synced) > 0 {
				checkout.SyncedFiles = synced
			}
		}
	}
	writeCtx := context.WithoutCancel(ctx)
	err := a.Store.Write(writeCtx, func(tx *sql.Tx) error {
		if checkout.Base != "" && checkout.Slot <= 0 {
			if slot, err := allocateWorktreeSlotTx(writeCtx, tx); err == nil {
				checkout.Slot = slot
			}
		}
		if err := updateCheckoutForOwner(writeCtx, tx, owner, checkout); err != nil {
			return err
		}
		return emitWorktreesEvent(tx)
	})
	return checkout, err
}

func (a *App) inspectWorktreeRemovalForOwner(ctx context.Context, owner worktreeOwner, id string) (model.WorktreeRemovalCheck, error) {
	checkout, err := getCheckoutForOwner(ctx, a.Store.ReadDB(), owner, id)
	if err != nil {
		return model.WorktreeRemovalCheck{}, err
	}
	if err := a.checkCheckoutRemovalConstraints(ctx, checkout); err != nil {
		return model.WorktreeRemovalCheck{
			Branch:    checkout.Branch,
			CanRemove: false,
			Blocker:   err.Error(),
		}, nil
	}
	if checkout.Base == "" {
		return model.WorktreeRemovalCheck{
			Branch:    checkout.Branch,
			CanRemove: true,
		}, nil
	}
	return workspace.InspectCheckoutRemoval(ctx, checkout)
}

func (a *App) InspectWorktreeRemoval(ctx context.Context, agentID, id string) (model.WorktreeRemovalCheck, error) {
	owner, err := a.agentWorktreeOwner(ctx, a.Store.ReadDB(), agentID)
	if err != nil {
		return model.WorktreeRemovalCheck{}, err
	}
	return a.inspectWorktreeRemovalForOwner(ctx, owner, id)
}

func (a *App) deleteWorktreeForOwner(ctx context.Context, owner worktreeOwner, id string, force bool) (model.RemoveWorktreeResult, error) {
	checkout, err := getCheckoutForOwner(ctx, a.Store.ReadDB(), owner, id)
	if err != nil {
		return model.RemoveWorktreeResult{}, err
	}
	lockKey := checkout.GitDir
	if lockKey == "" {
		lockKey = "owner:" + owner.id
	}
	unlock := a.lockWorktreeKeys(lockKey)
	defer unlock()

	checkout, err = getCheckoutForOwner(ctx, a.Store.ReadDB(), owner, id)
	if err != nil {
		return model.RemoveWorktreeResult{}, err
	}
	if err := a.reserveCheckoutRemoval(ctx, checkout); err != nil {
		return model.RemoveWorktreeResult{}, err
	}
	var result model.RemoveWorktreeResult
	var trashPath string
	if checkout.Base != "" {
		defer func() {
			a.mu.Lock()
			delete(a.removingCheckouts, checkout.Path)
			a.mu.Unlock()
		}()
		a.evictRuntimeSessions(provider.EvictFilter{PathPrefix: checkout.Path})
		result, trashPath, err = workspace.RemoveCheckout(ctx, checkout, a.worktreeTrashRoot(), force)
		if err != nil {
			return model.RemoveWorktreeResult{}, conflict(err.Error())
		}
	}
	writeCtx := context.WithoutCancel(ctx)
	err = a.Store.Write(writeCtx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(writeCtx, "DELETE FROM "+owner.worktreeTable()+" WHERE id=?", id); err != nil {
			return err
		}
		return emitWorktreesEvent(tx)
	})
	if trashPath != "" {
		a.enqueueWorktreeTrash(trashPath)
	}
	return result, err
}

func (a *App) DeleteWorktree(ctx context.Context, agentID, id string) error {
	_, err := a.DeleteWorktreeOptions(ctx, agentID, id, false)
	return err
}

func (a *App) DeleteWorktreeOptions(ctx context.Context, agentID, id string, force bool) (model.RemoveWorktreeResult, error) {
	owner, err := a.agentWorktreeOwner(ctx, a.Store.ReadDB(), agentID)
	if err != nil {
		return model.RemoveWorktreeResult{}, err
	}
	return a.deleteWorktreeForOwner(ctx, owner, id, force)
}

func (a *App) checkCheckoutRemovalConstraintsLocked(ctx context.Context, checkout model.CopyCheckout) error {
	db := a.Store.ReadDB()
	groups, err := store.List[model.DirectoryGroup](ctx, db, `
SELECT data FROM working_copies AS g WHERE EXISTS (
  SELECT 1 FROM json_each(g.data,'$.worktreeIds') AS choice
  JOIN worktrees AS w ON w.id=choice.value
  WHERE w.id=? OR (? AND w.path=?)
)
UNION ALL
SELECT data FROM project_working_copies AS g WHERE EXISTS (
  SELECT 1 FROM json_each(g.data,'$.worktreeIds') AS choice
  JOIN project_worktrees AS w ON w.id=choice.value
  WHERE w.id=? OR (? AND w.path=?)
)`, checkout.ID, checkout.Base != "", checkout.Path, checkout.ID, checkout.Base != "", checkout.Path)
	if err != nil {
		return err
	}
	if len(groups) > 0 {
		return conflict("A directory group uses this worktree: " + groups[0].Name)
	}
	if checkout.Base == "" {
		return nil
	}
	if _, active := a.removingCheckouts[checkout.Path]; active {
		return conflict("The worktree is being removed")
	}
	agents, err := store.List[model.Agent](ctx, db, "SELECT data FROM agents")
	if err != nil {
		return err
	}
	for _, agent := range agents {
		if slices.ContainsFunc(agent.Profile.Roots, func(root model.Root) bool { return workspace.Contains(checkout.Path, root.Path) }) {
			return conflict("An Agent Scope uses this worktree: " + agent.Name)
		}
	}
	projects, err := store.List[model.Project](ctx, db, "SELECT data FROM projects")
	if err != nil {
		return err
	}
	for _, project := range projects {
		if slices.ContainsFunc(project.Roots, func(root model.Root) bool { return workspace.Contains(checkout.Path, root.Path) }) {
			return conflict("A Project Scope uses this worktree: " + project.Name)
		}
	}
	return a.checkCheckoutActivity(ctx, checkout.Path)
}

func (a *App) checkCheckoutRemovalConstraints(ctx context.Context, checkout model.CopyCheckout) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.checkCheckoutRemovalConstraintsLocked(ctx, checkout)
}

func (a *App) reserveCheckoutRemoval(ctx context.Context, checkout model.CopyCheckout) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := a.checkCheckoutRemovalConstraintsLocked(ctx, checkout); err != nil {
		return err
	}
	if checkout.Base != "" {
		if a.removingCheckouts == nil {
			a.removingCheckouts = map[string]struct{}{}
		}
		a.removingCheckouts[checkout.Path] = struct{}{}
	}
	return nil
}

// The caller holds a.mu so a send cannot be accepted while leasing a checkout.
func (a *App) checkCheckoutActivity(ctx context.Context, path string) error {
	busy, err := store.List[model.Session](ctx, a.Store.ReadDB(), `SELECT s.data FROM sessions s WHERE EXISTS
(SELECT 1 FROM runs r WHERE r.session_id=s.id AND r.status IN ('queued','starting','running','waiting_user','cancelling','unknown'))`)
	if err != nil {
		return err
	}
	for _, session := range busy {
		if slices.ContainsFunc(session.Roots, func(root model.Root) bool { return overlap(root.Path, path) }) {
			return conflict("A conversation has active, queued or unconfirmed work in this worktree")
		}
	}
	for dir := range a.scopeUsers {
		if overlap(dir, path) {
			return conflict("A file write or terminal is using this worktree")
		}
	}
	return nil
}

func checkScope(scope model.Scope) error {
	for _, root := range scope.Roots {
		if path, err := workspace.Canonical(root.Path); err != nil || path != root.Path {
			return conflict("Working directory is unavailable: " + root.Path)
		}
	}
	return nil
}

func overlap(a, b string) bool { return workspace.Contains(a, b) || workspace.Contains(b, a) }

func (a *App) checkRemoval(scope model.Scope) error {
	for _, root := range scope.Roots {
		for removing := range a.removingCheckouts {
			if overlap(root.Path, removing) {
				return conflict("The worktree is being removed")
			}
		}
	}
	return nil
}

func (a *App) checkInitializing(scope model.Scope) error {
	for _, root := range scope.Roots {
		for checkout := range a.initializing {
			if overlap(root.Path, checkout) {
				return conflict("Worktree initialization is still running")
			}
		}
	}
	return nil
}

// UseScope resolves tool paths. Writes and terminals hold the scope until
// they finish so removal cannot race them; reads may observe a removal.
func (a *App) UseScope(ctx context.Context, agentID, sessionID, copyID string, hold bool) (model.Scope, func(), error) {
	if !hold {
		var scope model.Scope
		db := a.Store.ReadDB()
		if sessionID == "" {
			agent, err := store.Get[model.Agent](ctx, db, "SELECT data FROM agents WHERE id=?", agentID)
			if err != nil {
				return scope, nil, err
			}
			scope = agent.Profile.Scope
			if copyID != "" {
				copy, err := a.selectGroup(ctx, db, agent, copyID)
				if err != nil {
					return scope, nil, err
				}
				scope = copy.Scope
			}
		} else {
			session, err := store.Get[model.Session](ctx, db, "SELECT data FROM sessions WHERE id=?", sessionID)
			if err != nil {
				return scope, nil, err
			}
			if session.AgentID != agentID {
				return scope, nil, invalid("Session must belong to this Agent")
			}
			if err := checkScope(session.Scope); err != nil {
				return scope, nil, err
			}
			scope = session.Scope
		}
		a.mu.Lock()
		err := a.checkRemoval(scope)
		if err == nil && sessionID != "" {
			err = a.checkInitializing(scope)
		}
		a.mu.Unlock()
		if err != nil {
			return scope, nil, err
		}
		return scope, func() {}, nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	var scope model.Scope
	if sessionID == "" {
		agent, err := store.Get[model.Agent](ctx, a.Store.DB, "SELECT data FROM agents WHERE id=?", agentID)
		if err != nil {
			return scope, nil, err
		}
		scope = agent.Profile.Scope
		if copyID != "" {
			copy, err := a.selectGroup(ctx, a.Store.DB, agent, copyID)
			if err != nil {
				return scope, nil, err
			}
			scope = copy.Scope
		}
	} else {
		session, err := store.Get[model.Session](ctx, a.Store.DB, "SELECT data FROM sessions WHERE id=?", sessionID)
		if err != nil {
			return scope, nil, err
		}
		if session.AgentID != agentID {
			return scope, nil, invalid("Session must belong to this Agent")
		}
		if err := a.checkSessionScope(session); err != nil {
			return scope, nil, err
		}
		scope = session.Scope
	}
	if err := a.checkRemoval(scope); err != nil {
		return scope, nil, err
	}
	if !hold {
		return scope, func() {}, nil
	}
	if err := a.checkInitializing(scope); err != nil {
		return scope, nil, err
	}
	return scope, a.holdScope(scope), nil
}

// The caller holds a.mu and transfers the returned lease to its operation.
func (a *App) holdScope(scope model.Scope) func() {
	if a.scopeUsers == nil {
		a.scopeUsers = map[string]int{}
	}
	for _, root := range scope.Roots {
		a.scopeUsers[root.Path]++
	}
	return func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		for _, root := range scope.Roots {
			a.scopeUsers[root.Path]--
			if a.scopeUsers[root.Path] == 0 {
				delete(a.scopeUsers, root.Path)
			}
		}
	}
}

func (a *App) checkSessionScope(session model.Session) error {
	if err := a.checkRemoval(session.Scope); err != nil {
		return err
	}
	if err := a.checkInitializing(session.Scope); err != nil {
		return err
	}
	return checkScope(session.Scope)
}
