package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"lever/internal/device"
	"lever/internal/model"
	"lever/internal/store"
	"lever/internal/workspace"
)

const comparisonSetupTimeout = 15 * time.Minute

func (a *App) inspectComparisonWorktreeBase(ctx context.Context, chatID, agentID string) (worktreeOwner, model.Scope, []model.CheckoutOptions, map[string]string, string, error) {
	db := a.Store.ReadDB()
	ownerAgentID := agentID
	var baseScope model.Scope
	if chatID != "" {
		chat, err := store.Get[model.Chat](ctx, db, "SELECT data FROM chats WHERE id=?", chatID)
		if err != nil {
			return worktreeOwner{}, model.Scope{}, nil, nil, "", err
		}
		ownerAgentID = chat.AgentID
		if main, err := store.Get[model.Session](ctx, db, "SELECT data FROM sessions WHERE chat_id=? AND kind='main'", chatID); err == nil {
			baseScope = main.Scope
		} else if !errors.Is(err, sql.ErrNoRows) {
			return worktreeOwner{}, model.Scope{}, nil, nil, "", err
		}
	}
	owner, err := a.agentWorktreeOwner(ctx, db, ownerAgentID)
	if err != nil {
		return worktreeOwner{}, model.Scope{}, nil, nil, "", err
	}
	if len(baseScope.Roots) == 0 {
		baseScope = owner.scope
	}
	repositories, err := scopeRepositories(ctx, baseScope)
	if err != nil {
		return worktreeOwner{}, model.Scope{}, nil, nil, "", err
	}
	if len(repositories) == 0 {
		return worktreeOwner{}, model.Scope{}, nil, nil, "", invalid("Isolated worktree comparison requires at least one Git repository in Scope")
	}
	baseCommits := make(map[string]string, len(repositories))
	for _, repo := range repositories {
		info, err := workspace.InspectComparisonRepo(ctx, repo.Source)
		if err != nil {
			return worktreeOwner{}, model.Scope{}, nil, nil, "", conflict(fmt.Sprintf("%s: %s", repo.Source, err.Error()))
		}
		baseCommits[repo.GitDir] = info.HeadSHA
	}
	dataDir, err := workspace.Canonical(a.Store.Dir)
	if err != nil {
		return worktreeOwner{}, model.Scope{}, nil, nil, "", err
	}
	return owner, baseScope, repositories, baseCommits, dataDir, nil
}

// ComparisonScopeInfo inspects whether an Agent/Chat scope has Git repositories
// eligible for isolated worktree comparison, whether any repository is dirty,
// and whether a WorktreeSetup script is configured.
func (a *App) ComparisonScopeInfo(ctx context.Context, agentID, chatID string) (model.ComparisonScopeInfo, error) {
	db := a.Store.ReadDB()
	ownerAgentID := strings.TrimSpace(agentID)
	var baseScope model.Scope
	if strings.TrimSpace(chatID) != "" {
		chat, err := store.Get[model.Chat](ctx, db, "SELECT data FROM chats WHERE id=?", chatID)
		if err != nil {
			return model.ComparisonScopeInfo{}, err
		}
		ownerAgentID = chat.AgentID
		if main, err := store.Get[model.Session](ctx, db, "SELECT data FROM sessions WHERE chat_id=? AND kind='main'", chatID); err == nil {
			baseScope = main.Scope
		} else if !errors.Is(err, sql.ErrNoRows) {
			return model.ComparisonScopeInfo{}, err
		}
	}
	if ownerAgentID == "" {
		return model.ComparisonScopeInfo{}, invalid("An agent ID or chat ID is required")
	}
	owner, err := a.agentWorktreeOwner(ctx, db, ownerAgentID)
	if err != nil {
		return model.ComparisonScopeInfo{}, err
	}
	if len(baseScope.Roots) == 0 {
		baseScope = owner.scope
	}
	repositories, err := scopeRepositories(ctx, baseScope)
	if err != nil || len(repositories) == 0 {
		return model.ComparisonScopeInfo{HasGitRepo: false}, nil
	}
	out := model.ComparisonScopeInfo{HasGitRepo: true}
	for _, repo := range repositories {
		if strings.TrimSpace(owner.worktreeSetup[repo.GitDir]) != "" {
			out.HasSetup = true
		}
		info, err := workspace.InspectComparisonRepo(ctx, repo.Source)
		if err != nil {
			return model.ComparisonScopeInfo{HasGitRepo: false}, nil
		}
		if out.HeadShort == "" {
			out.HeadShort = info.HeadShort
		}
		if info.Dirty {
			out.Dirty = true
		}
	}
	return out, nil
}

func (a *App) findWorkingCopyOwnerAndGroup(ctx context.Context, q store.Queryer, groupID string) (worktreeOwner, model.DirectoryGroup, bool, error) {
	if groupID == "" {
		return worktreeOwner{}, model.DirectoryGroup{}, false, nil
	}
	var projectID, raw string
	err := q.QueryRowContext(ctx, "SELECT project_id, data FROM project_working_copies WHERE id=?", groupID).Scan(&projectID, &raw)
	if err == nil {
		var group model.DirectoryGroup
		if uerr := json.Unmarshal([]byte(raw), &group); uerr != nil {
			return worktreeOwner{}, model.DirectoryGroup{}, false, uerr
		}
		return worktreeOwner{project: true, id: projectID}, group, true, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return worktreeOwner{}, model.DirectoryGroup{}, false, err
	}
	var agentID string
	err = q.QueryRowContext(ctx, "SELECT agent_id, data FROM working_copies WHERE id=?", groupID).Scan(&agentID, &raw)
	if err == nil {
		var group model.DirectoryGroup
		if uerr := json.Unmarshal([]byte(raw), &group); uerr != nil {
			return worktreeOwner{}, model.DirectoryGroup{}, false, uerr
		}
		return worktreeOwner{project: false, id: agentID}, group, true, nil
	}
	if errors.Is(err, sql.ErrNoRows) {
		return worktreeOwner{}, model.DirectoryGroup{}, false, nil
	}
	return worktreeOwner{}, model.DirectoryGroup{}, false, err
}

func (a *App) isComparisonWorkingCopyPreparing(ctx context.Context, q store.Queryer, groupID string) (bool, error) {
	owner, group, ok, err := a.findWorkingCopyOwnerAndGroup(ctx, q, groupID)
	if err != nil || !ok || group.ComparisonID == "" {
		return false, err
	}
	for _, wtID := range group.WorktreeIDs {
		checkout, err := getCheckoutForOwner(ctx, q, owner, wtID)
		if err != nil {
			return false, nil
		}
		if !checkout.Ready && checkout.Error == "" {
			return true, nil
		}
	}
	return false, nil
}

// ComparisonResultsLazy returns comparison results enriched with derived
// isolated worktree preparation status when the comparison runs in worktree mode.
func (a *App) ComparisonResultsLazy(ctx context.Context, id string, lazyToolOutputs bool) ([]model.ComparisonResult, error) {
	results, err := a.Store.ComparisonResultsLazy(ctx, id, lazyToolOutputs)
	if err != nil {
		return nil, err
	}
	db := a.Store.ReadDB()
	comp, cerr := store.Get[model.Comparison](ctx, db, "SELECT data FROM comparisons WHERE id=?", id)
	if cerr != nil || comp.Mode != model.ComparisonModeWorktree {
		return results, nil
	}
	for i := range results {
		groupID := results[i].Session.WorkingCopyID
		if groupID == "" {
			continue
		}
		owner, group, ok, gerr := a.findWorkingCopyOwnerAndGroup(ctx, db, groupID)
		if gerr != nil || !ok {
			results[i].WorkingCopyState = "removed"
			continue
		}
		state := "ready"
		var errMsg string
		for _, wtID := range group.WorktreeIDs {
			checkout, werr := getCheckoutForOwner(ctx, db, owner, wtID)
			if werr != nil {
				state = "removed"
				break
			}
			if checkout.Error != "" {
				state = "error"
				errMsg = checkout.Error
				break
			}
			if !checkout.Ready {
				state = "preparing"
			}
		}
		results[i].WorkingCopyState = state
		results[i].WorkingCopyError = errMsg
	}
	return results, nil
}

func (a *App) launchComparisonWorktreePrep(comparisonID, chatID string, slots []preparedComparisonSlot) {
	if len(slots) == 0 {
		return
	}
	prepCtx, cancel := context.WithCancel(a.ctx)
	a.comparisonCancels.Store(comparisonID, cancel)

	a.wg.Add(1)
	go func() {
		defer a.wg.Done()
		defer func() {
			cancel()
			a.comparisonCancels.Delete(comparisonID)
		}()
		var wg sync.WaitGroup
		for _, slot := range slots {
			s := slot
			wg.Add(1)
			go func() {
				defer wg.Done()
				a.prepareComparisonSlot(prepCtx, comparisonID, chatID, s)
			}()
		}
		wg.Wait()
	}()
}

func (a *App) cancelComparisonPrep(comparisonID string) {
	if raw, ok := a.comparisonCancels.LoadAndDelete(comparisonID); ok {
		if cancel, ok := raw.(context.CancelFunc); ok {
			cancel()
		}
	}
}

func (a *App) prepareComparisonSlot(ctx context.Context, comparisonID, chatID string, slot preparedComparisonSlot) {
	// Step 1: Create each repository's Git worktree, serialized per gitDir.
	for i, checkout := range slot.checkouts {
		if ctx.Err() != nil {
			return
		}
		unlock := a.lockWorktreeKeys(checkout.GitDir)
		saved, err := a.prepareCheckoutForOwner(ctx, slot.owner, checkout)
		unlock()
		if err != nil {
			a.failComparisonSlot(comparisonID, chatID, slot, fmt.Sprintf("Worktree setup failed: %v", err))
			return
		}
		slot.checkouts[i] = saved
		if !saved.Ready {
			msg := saved.Error
			if msg == "" {
				msg = "Failed to prepare comparison worktree"
			}
			a.failComparisonSlot(comparisonID, chatID, slot, msg)
			return
		}
	}

	// Step 2: Run configured worktree setup scripts in parallel across contenders.
	for _, checkout := range slot.checkouts {
		if ctx.Err() != nil {
			return
		}
		setupCmd := strings.TrimSpace(slot.owner.worktreeSetup[checkout.GitDir])
		if setupCmd == "" {
			continue
		}
		if err := a.runComparisonWorktreeSetup(ctx, checkout.Path, setupCmd); err != nil {
			if ctx.Err() != nil {
				return
			}
			checkout.Error = err.Error()
			_ = a.Store.Write(context.WithoutCancel(ctx), func(tx *sql.Tx) error {
				_ = updateCheckoutForOwner(context.WithoutCancel(ctx), tx, slot.owner, checkout)
				return emitWorktreesEvent(tx)
			})
			a.failComparisonSlot(comparisonID, chatID, slot, err.Error())
			return
		}
	}

	if ctx.Err() != nil {
		return
	}
	// Do not launch if the user already adopted or discarded this comparison.
	if comp, err := store.Get[model.Comparison](ctx, a.Store.ReadDB(), "SELECT data FROM comparisons WHERE id=?", comparisonID); err == nil && comp.Decision != nil {
		return
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed || ctx.Err() != nil {
		return
	}
	if err := a.advanceQueueLocked(slot.sessionID); err != nil {
		slog.Error("start prepared comparison Topic", "comparison", comparisonID, "session", slot.sessionID, "error", err)
		if perr := a.pauseQueueLocked(a.ctx, slot.sessionID); perr != nil {
			slog.Error("pause comparison Topic queue", "session", slot.sessionID, "error", perr)
		}
	}
}

func (a *App) runComparisonWorktreeSetup(ctx context.Context, checkoutPath, command string) error {
	scope := model.Scope{Roots: []model.Root{{Path: checkoutPath}}}
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return context.Canceled
	}
	if a.initializing == nil {
		a.initializing = make(map[string]bool)
	}
	a.initializing[checkoutPath] = true
	releaseScope := a.holdScope(scope)
	a.mu.Unlock()

	defer func() {
		a.mu.Lock()
		delete(a.initializing, checkoutPath)
		a.mu.Unlock()
		releaseScope()
	}()

	setupCtx, cancel := context.WithTimeout(ctx, comparisonSetupTimeout)
	defer cancel()

	var cmdPath string
	var args []string
	if runtime.GOOS == "windows" {
		cmdPath = os.Getenv("COMSPEC")
		if cmdPath == "" {
			cmdPath = "cmd.exe"
		}
		args = []string{"/C", command}
	} else {
		cmdPath = "/bin/sh"
		args = []string{"-lc", command}
	}
	cmd := device.Command(cmdPath, args...)
	cmd.Dir = checkoutPath
	cmd.Env = device.StripControlPlaneEnv(device.Environment())
	out, err := device.OutputCommand(setupCtx, cmd)
	if err != nil {
		excerpt := strings.TrimSpace(string(out))
		if len(excerpt) > 400 {
			excerpt = excerpt[len(excerpt)-400:]
		}
		if excerpt != "" {
			return fmt.Errorf("Worktree setup command failed: %s", excerpt)
		}
		return fmt.Errorf("Worktree setup command failed: %w", err)
	}
	return nil
}

func (a *App) failComparisonSlot(comparisonID, chatID string, slot preparedComparisonSlot, message string) {
	writeCtx := context.WithoutCancel(a.ctx)
	_ = a.Store.Write(writeCtx, func(tx *sql.Tx) error {
		run, err := store.Get[model.Run](writeCtx, tx, "SELECT data FROM runs WHERE id=?", slot.runID)
		if err != nil {
			return nil
		}
		if run.Status != "queued" {
			return nil
		}
		run.Status = "failed"
		run.Error = message
		run.FinishedAt = now()
		if err := store.SaveRun(tx, run); err != nil {
			return err
		}
		_ = store.Event(tx, model.Event{Type: "run", ChatID: run.ChatID, SessionID: run.SessionID, RunID: run.ID})
		return store.Event(tx, model.Event{Type: "comparison", ChatID: chatID})
	})
}

func (a *App) stopComparisonRunsAndWait(ctx context.Context, comparison model.Comparison, skipSessionID string) {
	var runIDs []string
	for _, sid := range comparison.SessionIDs {
		if sid == skipSessionID {
			continue
		}
		runs, err := store.List[model.Run](ctx, a.Store.ReadDB(),
			`SELECT data FROM runs WHERE session_id=? AND status IN ('queued','starting','running','waiting_user','cancelling','unknown')`,
			sid,
		)
		if err != nil {
			continue
		}
		for _, r := range runs {
			runIDs = append(runIDs, r.ID)
			_ = a.Stop(ctx, r.ID)
		}
	}
	if len(runIDs) == 0 {
		return
	}
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		a.mu.Lock()
		anyActive := false
		for _, id := range runIDs {
			if _, ok := a.active[id]; ok {
				anyActive = true
				break
			}
		}
		a.mu.Unlock()
		if !anyActive {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(50 * time.Millisecond):
		}
	}
}

func (a *App) loadComparisonCheckouts(ctx context.Context, session model.Session) (worktreeOwner, model.DirectoryGroup, []model.CopyCheckout, error) {
	if session.WorkingCopyID == "" {
		return worktreeOwner{}, model.DirectoryGroup{}, nil, conflict("Candidate does not have an isolated worktree")
	}
	db := a.Store.ReadDB()
	owner, group, ok, err := a.findWorkingCopyOwnerAndGroup(ctx, db, session.WorkingCopyID)
	if err != nil {
		return worktreeOwner{}, model.DirectoryGroup{}, nil, err
	}
	if !ok {
		return worktreeOwner{}, model.DirectoryGroup{}, nil, conflict("Candidate worktree was already removed")
	}
	checkouts := make([]model.CopyCheckout, 0, len(group.WorktreeIDs))
	for _, wtID := range group.WorktreeIDs {
		checkout, err := getCheckoutForOwner(ctx, db, owner, wtID)
		if err != nil {
			return worktreeOwner{}, model.DirectoryGroup{}, nil, conflict("Candidate worktree is no longer available")
		}
		checkouts = append(checkouts, checkout)
	}
	return owner, group, checkouts, nil
}

// PreflightAdoptComparison inspects read-only whether the selected candidate can
// be landed cleanly into the base workspace or should keep its isolated worktree.
func (a *App) PreflightAdoptComparison(ctx context.Context, comparisonID, sessionID string) (model.ComparisonAdoptPreflight, error) {
	comparisonID = strings.TrimSpace(comparisonID)
	sessionID = strings.TrimSpace(sessionID)
	if comparisonID == "" || sessionID == "" {
		return model.ComparisonAdoptPreflight{}, invalid("Comparison ID and session ID are required")
	}
	db := a.Store.ReadDB()
	comp, err := store.Get[model.Comparison](ctx, db, "SELECT data FROM comparisons WHERE id=?", comparisonID)
	if err != nil {
		return model.ComparisonAdoptPreflight{}, err
	}
	if !slices.Contains(comp.SessionIDs, sessionID) {
		return model.ComparisonAdoptPreflight{}, invalid("Session does not belong to this comparison")
	}
	out := model.ComparisonAdoptPreflight{
		ComparisonID: comparisonID,
		SessionID:    sessionID,
	}
	if comp.Mode != model.ComparisonModeWorktree {
		out.RecommendedAction = model.ComparisonAdoptTopic
		return out, nil
	}
	session, err := store.Get[model.Session](ctx, db, "SELECT data FROM sessions WHERE id=?", sessionID)
	if err != nil {
		return model.ComparisonAdoptPreflight{}, err
	}
	run, err := store.Get[model.Run](ctx, db, `SELECT data FROM runs WHERE session_id=? AND json_extract(data,'$.comparisonId')=? ORDER BY sequence DESC LIMIT 1`, sessionID, comparisonID)
	if err != nil {
		return model.ComparisonAdoptPreflight{}, err
	}
	if isComparisonRunBusy(run.Status) {
		out.KeepBlocker = "Wait for the selected candidate to finish before adopting"
		out.ApplyBlocker = out.KeepBlocker
		out.RecommendedAction = model.ComparisonAdoptKeepWorktree
		return out, nil
	}
	_, _, checkouts, err := a.loadComparisonCheckouts(ctx, session)
	if err != nil {
		out.KeepBlocker = err.Error()
		out.ApplyBlocker = err.Error()
		out.RecommendedAction = model.ComparisonAdoptKeepWorktree
		return out, nil
	}
	for _, checkout := range checkouts {
		if !checkout.Ready {
			msg := "Candidate worktree is not ready"
			if checkout.Error != "" {
				msg = checkout.Error
			}
			out.KeepBlocker = msg
			out.ApplyBlocker = msg
			out.RecommendedAction = model.ComparisonAdoptKeepWorktree
			return out, nil
		}
	}
	out.CanKeepWorktree = true

	// Inspect all repositories before recommending apply_to_base.
	canApply := true
	allFastForward := len(checkouts) > 0
	for _, checkout := range checkouts {
		a.mu.Lock()
		actErr := a.checkCheckoutActivity(ctx, checkout.Source)
		a.mu.Unlock()
		if actErr != nil {
			canApply = false
			if out.ApplyBlocker == "" {
				out.ApplyBlocker = "Base workspace has an active conversation or terminal running"
			}
		}
		exported, perr := workspace.ExportWorktreePatch(ctx, checkout)
		if perr != nil {
			canApply = false
			if out.ApplyBlocker == "" {
				out.ApplyBlocker = perr.Error()
			}
			continue
		}
		out.FilesChanged += exported.FilesChanged
		if exported.FilesChanged > 0 {
			out.HasChanges = true
		}
		check, cerr := workspace.CheckApplyToBase(ctx, checkout, exported)
		if cerr != nil {
			canApply = false
			if out.ApplyBlocker == "" {
				out.ApplyBlocker = cerr.Error()
			}
			continue
		}
		if !check.CanApply {
			canApply = false
			if out.ApplyBlocker == "" {
				out.ApplyBlocker = check.Blocker
			}
		}
		if !check.FastForward {
			allFastForward = false
		}
	}
	out.CanApplyToBase = canApply
	out.FastForward = canApply && out.HasChanges && allFastForward
	if canApply {
		out.RecommendedAction = model.ComparisonAdoptApplyToBase
	} else {
		out.RecommendedAction = model.ComparisonAdoptKeepWorktree
	}
	return out, nil
}

// AdoptComparison adopts the selected contender, optionally applying its changes
// cleanly into the base checkout and removing ephemeral comparison worktrees.
func (a *App) AdoptComparison(ctx context.Context, comparisonID string, in model.ComparisonAdoptInput) (model.Comparison, error) {
	comparisonID = strings.TrimSpace(comparisonID)
	sessionID := strings.TrimSpace(in.SessionID)
	strategy := strings.TrimSpace(in.Strategy)
	if comparisonID == "" || sessionID == "" {
		return model.Comparison{}, invalid("Comparison ID and session ID are required")
	}
	if strategy != "" && strategy != model.ComparisonAdoptApplyToBase && strategy != model.ComparisonAdoptKeepWorktree && strategy != model.ComparisonAdoptTopic {
		return model.Comparison{}, invalid("Invalid adopt strategy")
	}

	unlockCmp := a.lockWorktreeKeys("comparison:" + comparisonID)
	defer unlockCmp()

	db := a.Store.ReadDB()
	comp, err := store.Get[model.Comparison](ctx, db, "SELECT data FROM comparisons WHERE id=?", comparisonID)
	if err != nil {
		return model.Comparison{}, err
	}
	chat, err := store.Get[model.Chat](ctx, db, "SELECT data FROM chats WHERE id=?", comp.ChatID)
	if err != nil {
		return model.Comparison{}, err
	}
	if err := a.checkDesktopChat(ctx, db, chat); err != nil {
		return model.Comparison{}, err
	}
	if comp.Decision != nil {
		if comp.Decision.Status == model.ComparisonDecisionAdopted && comp.Decision.WinnerSessionID == sessionID && (strategy == "" || strategy == comp.Decision.Strategy) {
			return comp, nil
		}
		return model.Comparison{}, conflict("This comparison has already been decided")
	}
	if !slices.Contains(comp.SessionIDs, sessionID) {
		return model.Comparison{}, invalid("Session does not belong to this comparison")
	}
	winnerRun, err := store.Get[model.Run](ctx, db, `SELECT data FROM runs WHERE session_id=? AND json_extract(data,'$.comparisonId')=? ORDER BY sequence DESC LIMIT 1`, sessionID, comparisonID)
	if err != nil {
		return model.Comparison{}, err
	}
	if isComparisonRunBusy(winnerRun.Status) {
		return model.Comparison{}, conflict("Wait for the selected candidate to finish before adopting")
	}

	// Cancel any still-preparing loser setups and stop still-running loser runs.
	a.cancelComparisonPrep(comparisonID)
	a.stopComparisonRunsAndWait(ctx, comp, sessionID)

	if comp.Mode != model.ComparisonModeWorktree {
		decision := &model.ComparisonDecision{
			Status:          model.ComparisonDecisionAdopted,
			WinnerSessionID: sessionID,
			Strategy:        model.ComparisonAdoptTopic,
			DecidedAt:       now(),
		}
		return a.saveComparisonDecision(ctx, comp, decision)
	}

	winnerSession, err := store.Get[model.Session](ctx, db, "SELECT data FROM sessions WHERE id=?", sessionID)
	if err != nil {
		return model.Comparison{}, err
	}
	winnerOwner, winnerGroup, winnerCheckouts, err := a.loadComparisonCheckouts(ctx, winnerSession)
	if err != nil {
		return model.Comparison{}, err
	}
	for _, checkout := range winnerCheckouts {
		if !checkout.Ready {
			return model.Comparison{}, conflict("Candidate worktree is not ready yet")
		}
	}

	if strategy == "" {
		pf, err := a.PreflightAdoptComparison(ctx, comparisonID, sessionID)
		if err != nil {
			return model.Comparison{}, err
		}
		if pf.CanApplyToBase {
			strategy = model.ComparisonAdoptApplyToBase
		} else {
			strategy = model.ComparisonAdoptKeepWorktree
		}
	}

	var cleaned int
	switch strategy {
	case model.ComparisonAdoptApplyToBase:
		// Lock every involved repository before atomic check + apply.
		repoKeys := make([]string, 0, len(winnerCheckouts))
		for _, checkout := range winnerCheckouts {
			if checkout.GitDir != "" {
				repoKeys = append(repoKeys, checkout.GitDir)
			}
		}
		unlockRepos := a.lockWorktreeKeys(repoKeys...)

		// Validate ALL repositories atomically before touching any base checkout.
		type repoPlan struct {
			checkout model.CopyCheckout
			exported workspace.ExportedWorktreePatch
		}
		plans := make([]repoPlan, 0, len(winnerCheckouts))
		var applyErr error
		for _, checkout := range winnerCheckouts {
			a.mu.Lock()
			actErr := a.checkCheckoutActivity(ctx, checkout.Source)
			a.mu.Unlock()
			if actErr != nil {
				applyErr = conflict("Base workspace has an active conversation or terminal running; keep the winner worktree instead")
				break
			}
			exported, perr := workspace.ExportWorktreePatch(ctx, checkout)
			if perr != nil {
				applyErr = conflict(perr.Error())
				break
			}
			check, cerr := workspace.CheckApplyToBase(ctx, checkout, exported)
			if cerr != nil {
				applyErr = conflict(cerr.Error())
				break
			}
			if !check.CanApply {
				applyErr = conflict(check.Blocker)
				break
			}
			plans = append(plans, repoPlan{checkout: checkout, exported: exported})
		}
		if applyErr == nil {
			for _, plan := range plans {
				if err := workspace.ApplyToBase(ctx, plan.checkout, plan.exported); err != nil {
					applyErr = conflict(err.Error())
					break
				}
			}
		}
		unlockRepos()
		if applyErr != nil {
			return model.Comparison{}, applyErr
		}
		// Changes are safely in the base checkout -> clean up ALL ephemeral worktrees including winner's.
		cleaned = a.cleanupComparisonWorktrees(ctx, comp, "")

	case model.ComparisonAdoptKeepWorktree:
		// Promote winner's DirectoryGroup out of ephemeral comparison status so it stays manageable.
		writeCtx := context.WithoutCancel(ctx)
		if err := a.Store.Write(writeCtx, func(tx *sql.Tx) error {
			winnerGroup.ComparisonID = ""
			if err := saveGroupForOwner(writeCtx, tx, winnerOwner, winnerGroup); err != nil {
				return err
			}
			return emitWorktreesEvent(tx)
		}); err != nil {
			return model.Comparison{}, err
		}
		// Clean up N-1 loser worktrees and branches.
		cleaned = a.cleanupComparisonWorktrees(ctx, comp, sessionID)
	}

	decision := &model.ComparisonDecision{
		Status:           model.ComparisonDecisionAdopted,
		WinnerSessionID:  sessionID,
		Strategy:         strategy,
		DecidedAt:        now(),
		CleanedWorktrees: cleaned,
	}
	return a.saveComparisonDecision(ctx, comp, decision)
}

// DiscardComparison stops all active contenders in a comparison, removes every
// ephemeral comparison worktree and branch, and records the comparison as discarded.
func (a *App) DiscardComparison(ctx context.Context, comparisonID string) (model.Comparison, error) {
	comparisonID = strings.TrimSpace(comparisonID)
	if comparisonID == "" {
		return model.Comparison{}, invalid("Comparison ID is required")
	}
	unlockCmp := a.lockWorktreeKeys("comparison:" + comparisonID)
	defer unlockCmp()

	db := a.Store.ReadDB()
	comp, err := store.Get[model.Comparison](ctx, db, "SELECT data FROM comparisons WHERE id=?", comparisonID)
	if err != nil {
		return model.Comparison{}, err
	}
	chat, err := store.Get[model.Chat](ctx, db, "SELECT data FROM chats WHERE id=?", comp.ChatID)
	if err != nil {
		return model.Comparison{}, err
	}
	if err := a.checkDesktopChat(ctx, db, chat); err != nil {
		return model.Comparison{}, err
	}
	if comp.Decision != nil {
		if comp.Decision.Status == model.ComparisonDecisionDiscarded {
			return comp, nil
		}
		return model.Comparison{}, conflict("This comparison has already been adopted")
	}

	a.cancelComparisonPrep(comparisonID)
	a.stopComparisonRunsAndWait(ctx, comp, "")

	cleaned := 0
	if comp.Mode == model.ComparisonModeWorktree {
		cleaned = a.cleanupComparisonWorktrees(ctx, comp, "")
	}
	decision := &model.ComparisonDecision{
		Status:           model.ComparisonDecisionDiscarded,
		DecidedAt:        now(),
		CleanedWorktrees: cleaned,
	}
	return a.saveComparisonDecision(ctx, comp, decision)
}

func (a *App) saveComparisonDecision(ctx context.Context, comp model.Comparison, decision *model.ComparisonDecision) (model.Comparison, error) {
	writeCtx := context.WithoutCancel(ctx)
	comp.Decision = decision
	err := a.Store.Write(writeCtx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(writeCtx, "UPDATE comparisons SET data=? WHERE id=?", store.JSON(comp), comp.ID); err != nil {
			return err
		}
		return store.Event(tx, model.Event{Type: "comparison", ChatID: comp.ChatID})
	})
	return comp, err
}

// cleanupComparisonWorktrees deletes ephemeral DirectoryGroups and force-removes
// their managed worktrees + lever/... branches for every contender except keepSessionID.
func (a *App) cleanupComparisonWorktrees(ctx context.Context, comp model.Comparison, keepSessionID string) int {
	db := a.Store.ReadDB()
	writeCtx := context.WithoutCancel(ctx)
	cleaned := 0
	for _, sid := range comp.SessionIDs {
		if sid == keepSessionID {
			continue
		}
		session, err := store.Get[model.Session](ctx, db, "SELECT data FROM sessions WHERE id=?", sid)
		if err != nil || session.WorkingCopyID == "" {
			continue
		}
		owner, group, ok, err := a.findWorkingCopyOwnerAndGroup(ctx, db, session.WorkingCopyID)
		if err != nil || !ok || group.ComparisonID != comp.ID {
			continue
		}
		checkouts := make([]model.CopyCheckout, 0, len(group.WorktreeIDs))
		for _, wtID := range group.WorktreeIDs {
			if co, cerr := getCheckoutForOwner(ctx, db, owner, wtID); cerr == nil {
				checkouts = append(checkouts, co)
			}
		}
		// Remove group reference first so deleteWorktreeForOwner constraints pass.
		if err := a.Store.Write(writeCtx, func(tx *sql.Tx) error {
			if _, err := tx.ExecContext(writeCtx, "DELETE FROM "+owner.copyTable()+" WHERE id=? AND "+owner.ownerColumn()+"=?", group.ID, owner.id); err != nil {
				return err
			}
			return emitWorktreesEvent(tx)
		}); err != nil {
			slog.Warn("delete comparison working copy group", "comparison", comp.ID, "group", group.ID, "error", err)
			continue
		}
		for _, co := range checkouts {
			if _, derr := a.deleteWorktreeForOwner(writeCtx, owner, co.ID, true); derr != nil {
				slog.Warn("cleanup comparison worktree", "comparison", comp.ID, "worktree", co.ID, "path", co.Path, "error", derr)
				continue
			}
			// Force-delete unmerged ephemeral lever/... branch after worktree deregistration.
			unlock := a.lockWorktreeKeys(co.GitDir)
			workspace.ForceDeleteManagedBranch(writeCtx, co)
			unlock()
			cleaned++
		}
	}
	return cleaned
}

func isComparisonRunBusy(status string) bool {
	switch status {
	case "queued", "starting", "running", "waiting_user", "cancelling", "unknown":
		return true
	default:
		return false
	}
}
