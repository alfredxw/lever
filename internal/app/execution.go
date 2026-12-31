package app

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"lever/internal/analytics"
	"lever/internal/footprint"
	"lever/internal/model"
	"lever/internal/provider"
	"lever/internal/secretstore"
	"lever/internal/sqlitedb"
	"lever/internal/store"
	"lever/internal/workspace"
)

const (
	checkpointInterval    = 2 * time.Second
	executionPollInterval = 50 * time.Millisecond
	minItemWakeInterval   = 16 * time.Millisecond
)

var (
	durableWriteTimeout = 30 * time.Second
	finishWriteTimeout  = 5 * time.Second
	finishRetryInterval = time.Second
)

type itemCheckpoint struct {
	model.Item
	seq int64
}

type execution struct {
	app                *App
	ctx                context.Context
	cancel             context.CancelFunc
	runtimeCtx         context.Context
	interrupt          context.CancelCauseFunc
	mu                 sync.Mutex
	commitMu           sync.Mutex
	stateEpoch         atomic.Uint64
	run                model.Run
	session            model.Session
	profile            model.Profile
	profileUpdatedAt   string
	mainAgent          bool
	managedSubagent     *model.ModelTarget
	nativeSubagentModel string
	delegationPolicy   model.DelegationPolicy
	delegationMaxDepth int
	delegationWaitMode model.DelegationWaitMode
	provider           model.Provider
	recovery           *provider.Recovery
	skills             provider.SkillPlan
	requests           map[string]chan model.Answer
	setPermission      func(context.Context, string) error
	finishWaiting      func() error
	modelQueueUntil     time.Time
	permissionChange   chan struct{}
	token              string
	contextToken       string
	done               chan struct{}
	persisted          chan struct{}
	steers             chan struct{}
	itemWake           chan struct{}
	finished           bool
	suspendForRestart  bool
	dirty               bool
	itemsChanged        bool
	itemsGen            uint64
	runtimeDirty        bool
	runtimeGen          atomic.Uint64
	runtimeEventPending bool
	runtimeDirtyAt      time.Time
	checkpointAt        time.Time
	checkpointSeq       int64
	titleGenActive      bool
	deferredNativeTitle string
	deferTitleAfterTurn bool
	checkpoints        map[string]itemCheckpoint
	delegationMu       sync.Mutex
	cliApprovalMu      sync.Mutex
	historyMu          sync.Mutex
	historyBytes       int
	unattended         bool
	inheritedIsolated  bool
	notifyCalled       bool
	silenceRequested   bool
	guardrail          runGuardrail
	analyticsRun       analytics.Run
	turnCaptures       []*workspace.TurnCapture
	deferredMCPServers []string
	activeSecrets      secretstore.Scrubber
}

func isTransientStoreError(err error) bool {
	return sqlitedb.IsTransientError(err)
}

func writeWithRetry(ctx context.Context, s *store.Store, fn func(*sql.Tx) error) error {
	for {
		err := s.Write(ctx, fn)
		if !isTransientStoreError(err) {
			return err
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("%w: %w", ctx.Err(), err)
		case <-time.After(executionPollInterval):
		}
	}
}

func (e *execution) write(ctx context.Context, fn func(*sql.Tx) error) error {
	return writeWithRetry(ctx, e.app.Store, fn)
}

func (e *execution) durableWrite(fn func(*sql.Tx) error) error {
	ctx, cancel := context.WithTimeout(context.Background(), durableWriteTimeout)
	defer cancel()
	return e.write(ctx, fn)
}

func (e *execution) syncCheckpointsFromLocked(now time.Time, items []model.Item) {
	if e.checkpoints == nil {
		e.checkpoints = make(map[string]itemCheckpoint, len(items))
	}
	e.checkpointSeq++
	seq := e.checkpointSeq
	seen := make(map[string]struct{}, len(items))
	for _, item := range items {
		seen[item.ID] = struct{}{}
		itemSeq := int64(0)
		if item.StreamsText() {
			itemSeq = seq
		}
		e.checkpoints[item.ID] = itemCheckpoint{Item: item, seq: itemSeq}
		e.app.Store.LiveText.Checkpoint(e.run.ID, item, itemSeq)
	}
	for id := range e.checkpoints {
		if _, ok := seen[id]; !ok {
			delete(e.checkpoints, id)
			e.app.Store.LiveText.Checkpoint(e.run.ID, model.Item{ID: id}, 0)
		}
	}
	e.checkpointAt = now
}

func (e *execution) syncCheckpointsLocked(now time.Time) {
	e.stateEpoch.Add(1)
	e.itemsGen++
	e.syncCheckpointsFromLocked(now, e.run.Items)
	e.dirty = false
	e.itemsChanged = false
}

// saveRunSnapshotTx persists a direct run snapshot from a caller holding e.mu
// and invalidates any concurrent commitItems snapshot so stale items cannot
// overwrite newer DB or in-memory state.
func (e *execution) saveRunSnapshotTx(tx *sql.Tx, run *model.Run) error {
	e.stateEpoch.Add(1)
	if err := store.SaveRunSnapshot(tx, run); err != nil {
		e.dirty = true
		return err
	}
	return nil
}

func (e *execution) signalItemWake() {
	if e.itemWake == nil {
		return
	}
	select {
	case e.itemWake <- struct{}{}:
	default:
	}
}

func (e *execution) providerInput(run model.Run) provider.Input {
	wsInfo := e.app.WorktreeEnvForScope(e.ctx, e.session.Scope)
	input := provider.Input{
		Provider: e.provider, Session: e.session, Profile: e.profile, ProfileUpdatedAt: e.profileUpdatedAt,
		Skills: e.skills, RunID: run.ID, Text: runPrompt(run),
		Assets: filepath.Join(e.app.Store.Dir, "sessions", e.session.ID), Selection: run.Selection,
		References: run.References, Steers: e.steers, Recovery: e.recovery, ChannelPrompt: run.ChannelPrompt,
		DisableWriteTools: run.DisableWriteTools, MaxPermissionMode: run.MaxPermissionMode,
		LeverDataDir: e.app.Store.Dir, WorkspaceEnv: wsInfo.Env,
	}
	var directives []string
	if wsPrompt := WorktreePromptDirective(wsInfo); wsPrompt != "" {
		directives = append(directives, wsPrompt)
	}
	if prompt := e.mainAgentPrompt(false); prompt != "" {
		directives = append(directives, prompt)
	} else if run.LocalDelegation && e.session.Opening != nil && e.session.Opening.AutoCreated {
		directives = append(directives, "Execute this background Topic here. Do not redispatch the assignment to another Topic. Report results, checks and blockers concisely to the main chat.")
	}
	if e.session.Subagent {
		directives = append(directives, "Complete this subtask directly without spawning other agents. Return a short report with conclusions, evidence, changed files, checks and blockers. Omit raw logs.")
	} else if e.managedSubagent != nil {
		input.ManagedSubagents = true
		directives = append(directives, "For subagents use only Lever subagent_start, never native spawn tools. If unavailable or unsuccessful, report the limitation instead of switching models. Use delegate_start only for named collaborators.")
	} else {
		input.NativeSubagentModel = e.nativeSubagentModel
	}
	if run.Task != nil && !e.app.isReadOnlyRun(e.ctx, e.provider, e.session.Scope, run) {
		directives = append(directives, "This turn is assigned a Lever task. Run `lever task complete` when you have delivered the original assigned task. Leave it open for progress updates, unrelated follow-ups, outstanding input or work, or a review requested by the user.")
	}
	if run.AutomationID != "" && run.MemoryReview == "" {
		if plan, err := store.Get[model.AutomationInput](e.ctx, e.app.Store.ReadDB(), "SELECT data FROM automations WHERE id=?", run.AutomationID); err == nil {
			if plan.PreRunHook != nil && plan.PreRunHook.EffectiveKind() == "larkx_assistant" {
				directives = append(directives, messageFollowInstructions)
			}
			if run.Quiet {
				switch plan.EffectiveNotifyPolicy() {
				case "actionable":
					directives = append(directives, "This automation runs in actionable-only mode and stays quiet in the background unless promoted. When you find actionable items or outputs that deserve the user's attention, run `lever run notify` (bare command to surface this session, or with `--title`/`--body` for an immediate alert; creating a work item also promotes it automatically). If nothing needs the user's attention, finish without a public alert. Follow-up list, wait and resolve do not promote a quiet run.")
				case "silent":
					directives = append(directives, "This automation runs in silent (errors-only) mode and must stay quiet on normal completions. Do not call `lever run notify` for normal results, routine updates, or status summaries—write your summary directly in the response and finish quietly. Only call `lever run notify --error` if an actual failure or unrecoverable error requires the user's attention.")
				}
			}
		}
	}
	if len(directives) > 0 {
		input.TaskPrompt = strings.Join(directives, "\n")
	}
	for _, file := range run.Attachments {
		input.Attachments = append(input.Attachments, provider.Attachment{Attachment: file, Path: e.app.AttachmentPath(file)})
	}
	if !run.DisableWriteTools && hasSecretReferences(run.References) {
		paths, values := e.app.resolveSessionSecretFiles(e.session.ID, run.References)
		input.SecretFiles = paths
		for _, v := range values {
			e.activeSecrets.Add(v)
		}
	}
	return input
}

func (e *execution) Bind(id string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.session.NativeID != "" && e.session.NativeID != id {
		name, _ := provider.Command(runPrompt(e.run), len(e.run.Attachments) != 0, len(e.run.References) != 0)
		if name != "clear" {
			return errors.New("runtime attempted to replace a bound session")
		}
	}
	e.session.NativeID = id
	return e.write(e.ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec("UPDATE sessions SET data=json_set(data,'$.nativeId',?) WHERE id=?", id, e.session.ID)
		return err
	})
}

func (e *execution) BindTurn(id string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	run := e.run
	// Codex reports one aggregate patch per native turn. Once a goal moves
	// into another turn, the execution's before/after snapshot covers both.
	multipleTurns := run.NativeTurnID != nil && *run.NativeTurnID != "" && *run.NativeTurnID != id
	if multipleTurns {
		run.TurnDiff = nil
	}
	run.NativeTurnID = &id
	run.CanPause = id != "" && (!run.Quiet || run.AutomationID != "" || run.LocalDelegation) && e.providerInput(run).CanPauseTurn()
	if id != "" && run.Status == "starting" {
		run.Status = "running"
	}
	if err := e.write(e.ctx, func(tx *sql.Tx) error {
		if multipleTurns {
			if _, err := tx.Exec("DELETE FROM run_turn_diffs WHERE run_id=?", run.ID); err != nil {
				return err
			}
		}
		return e.saveRunSnapshotTx(tx, &run)
	}); err != nil {
		e.dirty = true
		return err
	}
	e.run.NativeTurnID, e.run.Status, e.run.TurnDiff = run.NativeTurnID, run.Status, run.TurnDiff
	e.run.CanPause, e.run.Items = run.CanPause, run.Items
	e.syncCheckpointsLocked(time.Now())
	return nil
}

func (e *execution) stop(ctx context.Context, pause bool) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.run.Status == "cancelling" {
		return nil
	}
	if e.recovery != nil && !e.recovery.ResumeFailed && e.run.Status == "starting" {
		return conflict("Checking whether the previous execution has stopped")
	}
	if pause && !e.run.CanPause {
		return conflict("This reply cannot be paused")
	}
	run := e.run
	run.Status = "cancelling"
	run.PauseRequested = pause
	if err := e.write(ctx, func(tx *sql.Tx) error {
		if pause {
			if err := requireLocalTurn(ctx, tx, run.ID, "Channel messages cannot be paused in Lever"); err != nil {
				return err
			}
		}
		if !pause {
			if err := pauseQueue(tx, run.SessionID); err != nil {
				return err
			}
		}
		return e.saveRunSnapshotTx(tx, &run)
	}); err != nil {
		e.dirty = true
		return err
	}
	e.run.Status, e.run.PauseRequested, e.run.Items = run.Status, pause, run.Items
	e.run.Guardrail = nil
	e.guardrail.tripped = nil
	e.syncCheckpointsLocked(time.Now())
	if pause {
		e.interrupt(provider.ErrPauseRequested)
	} else {
		e.cancel()
	}
	return nil
}

func (e *execution) canSuspendLocked() error {
	if e.recovery != nil && !e.recovery.ResumeFailed && e.run.Status == "starting" {
		return conflict("Checking whether the previous execution has stopped")
	}
	return nil
}

func (e *execution) suspend(ctx context.Context) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	// A stop or pause that predates the update must retain the user's intent.
	// Only an interruption initiated here is eligible for automatic resume.
	if e.finished || e.suspendForRestart || e.run.Status == "cancelling" {
		return nil
	}
	if err := e.canSuspendLocked(); err != nil {
		return err
	}
	e.suspendForRestart = true
	pause := e.run.CanPause
	run := e.run
	run.Status = "cancelling"
	run.PauseRequested = pause
	if err := e.write(ctx, func(tx *sql.Tx) error {
		return e.saveRunSnapshotTx(tx, &run)
	}); err != nil {
		e.suspendForRestart = false
		e.dirty = true
		return err
	}
	e.run.Status, e.run.PauseRequested, e.run.Items = run.Status, pause, run.Items
	e.run.Guardrail = nil
	e.guardrail.tripped = nil
	e.syncCheckpointsLocked(time.Now())
	if pause {
		e.interrupt(provider.ErrPauseRequested)
	} else {
		e.cancel()
	}
	return nil
}

func (e *execution) Item(item model.Item) error {
	if err := e.ctx.Err(); err != nil {
		return err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.itemLocked(item)
	return nil
}

// ACP reports position changes, not periodic heartbeats. Allow a stationary
// queue 45 minutes, then resume the usual 15-minute silence check.
const modelQueueGrace = 45 * time.Minute

func (e *execution) SetModelQueue(position *int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.finished || e.run.Status == "cancelling" {
		return
	}
	now := time.Now()
	if position != nil {
		e.modelQueueUntil = now.Add(modelQueueGrace)
	}
	e.guardrail.noteActivity(now)
	if !reflect.DeepEqual(e.run.ModelQueuePosition, position) {
		e.run.ModelQueuePosition = position
		e.dirty = true
	}
}

func (e *execution) SetIdleExempt(exempt bool) {
	e.mu.Lock()
	e.guardrail.setIdleExempt(exempt, time.Now())
	e.mu.Unlock()
}

func (e *execution) SetFinishWaiting(fn func() error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.finishWaiting = fn
	enabled := fn != nil
	if e.run.CanFinishWaiting != enabled {
		e.run.CanFinishWaiting = enabled
		e.dirty = true
		select {
		case e.itemWake <- struct{}{}:
		default:
		}
	}
}

func (e *execution) SetBackgroundTasks(tasks []model.BackgroundTask) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.finished {
		return
	}
	next := slices.Clone(tasks)
	if len(next) == 0 {
		next = nil
	}
	if reflect.DeepEqual(e.run.BackgroundTasks, next) {
		return
	}
	e.run.BackgroundTasks = next
	e.dirty = true
	select {
	case e.itemWake <- struct{}{}:
	default:
	}
}

func (e *execution) SetBackgroundOutcome(outcome string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.finished || e.run.BackgroundOutcome == outcome {
		return
	}
	e.run.BackgroundOutcome = outcome
	e.dirty = true
	select {
	case e.itemWake <- struct{}{}:
	default:
	}
}

func (e *execution) HasPendingRequest() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.requests) > 0
}

func (e *execution) guardrailPausedLocked(now time.Time) bool {
	if e.run.ModelQueuePosition != nil {
		if now.Before(e.modelQueueUntil) {
			return true
		}
		e.run.ModelQueuePosition = nil
		e.dirty = true
	}
	if (e.run.Status != "running" && e.run.Status != "starting") || len(e.requests) > 0 {
		return true
	}
	if e.session.Runtime != nil && e.session.Runtime.Goal != nil && e.session.Runtime.Goal.Status == "active" {
		return true
	}
	for _, item := range e.run.Items {
		if (item.Kind == "tool" || item.Kind == "subagent") && item.Status == "running" {
			return true
		}
	}
	for _, bt := range e.run.BackgroundTasks {
		if bt.Status == "running" || bt.Status == "quiet" {
			return true
		}
	}
	return false
}

func (e *execution) tripGuardrailLocked(tripped *model.RunGuardrail) {
	if tripped == nil || e.finished || e.suspendForRestart || e.run.Status == "cancelling" {
		return
	}
	cp := *tripped
	e.run.Guardrail = &cp
	e.dirty = true
	if cp.Kind == "loop" && !e.unattended && e.run.CanPause {
		e.run.PauseRequested = true
		e.interrupt(provider.ErrPauseRequested)
		return
	}
	e.cancel()
}

func (e *execution) itemLocked(item model.Item) {
	rawInput := item.ToolInput
	item.ToolInput = ""
	if !e.activeSecrets.Empty() {
		if item.Text != "" {
			item.Text = e.activeSecrets.Scrub(item.Text)
		}
		if item.Title != "" {
			item.Title = e.activeSecrets.Scrub(item.Title)
		}
	}
	e.itemsChanged = true
	e.itemsGen++
	prevTerminal := false
	changed := true
	found := false
	for i := range e.run.Items {
		if e.run.Items[i].ID == item.ID {
			prev := e.run.Items[i]
			prevTerminal = prev.Status == "completed" || prev.Status == "failed"
			changed = !sameItem(prev, item) || (!prevTerminal && rawInput != "")
			e.run.Items[i] = item
			found = true
			break
		}
	}
	if !found {
		e.run.Items = append(e.run.Items, item)
	}
	if changed {
		if tripped := e.guardrail.observeItem(item, rawInput, prevTerminal, time.Now()); tripped != nil {
			e.tripGuardrailLocked(tripped)
		}
		e.signalItemWake()
	}
}

func cloneSessionRuntime(src *model.SessionRuntime) model.SessionRuntime {
	if src == nil {
		return model.SessionRuntime{}
	}
	out := *src
	if src.Goal != nil {
		goal := *src.Goal
		out.Goal = &goal
	}
	if src.Context != nil {
		ctxUsage := *src.Context
		out.Context = &ctxUsage
	}
	if src.Commands != nil {
		cmds := slices.Clone(*src.Commands)
		out.Commands = &cmds
	}
	return out
}

func persistSessionRuntimeTx(tx *sql.Tx, sessionID, agentID, chatID string, state model.SessionRuntime, emitEvent bool) error {
	if _, err := tx.Exec("UPDATE sessions SET data=json_set(data,'$.runtime',json(?)) WHERE id=?", store.JSON(state), sessionID); err != nil {
		return err
	}
	if !emitEvent {
		return nil
	}
	return store.Event(tx, model.Event{
		Type:      "session-runtime",
		AgentID:   agentID,
		ChatID:    chatID,
		SessionID: sessionID,
	})
}

func (e *execution) UpdateRuntime(update func(*model.SessionRuntime)) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	prev := cloneSessionRuntime(e.session.Runtime)
	next := cloneSessionRuntime(e.session.Runtime)
	update(&next)
	if reflect.DeepEqual(e.session.Runtime, &next) || (e.session.Runtime == nil && next == (model.SessionRuntime{})) {
		return nil
	}
	uiChanged := !reflect.DeepEqual(prev.Goal, next.Goal) ||
		!reflect.DeepEqual(prev.Context, next.Context) ||
		!reflect.DeepEqual(prev.Commands, next.Commands)
	urgentUIChanged := !reflect.DeepEqual(prev.Goal, next.Goal) ||
		!reflect.DeepEqual(prev.Commands, next.Commands)
	internalChanged := prev.PromptedAt != next.PromptedAt || prev.MemoryInjected != next.MemoryInjected

	// Context-only telemetry updates (2-4x per LLM step) update in-memory state
	// and coalesce into the next 2s checkpoint / item commit or terminal outcome
	// transaction instead of contending for the single SQLite writer connection
	// on every provider stream frame.
	if !urgentUIChanged && !internalChanged {
		e.session.Runtime = &next
		e.runtimeDirty = true
		e.runtimeGen.Add(1)
		if uiChanged {
			e.runtimeEventPending = true
		}
		if e.runtimeDirtyAt.IsZero() {
			e.runtimeDirtyAt = time.Now()
		}
		return nil
	}
	emitEvent := uiChanged || e.runtimeEventPending
	stateCopy := cloneSessionRuntime(&next)
	e.runtimeGen.Add(1)
	// A native pause acknowledgement may arrive after Stop cancels the turn.
	err := e.durableWrite(func(tx *sql.Tx) error {
		return persistSessionRuntimeTx(tx, e.session.ID, e.session.AgentID, e.run.ChatID, stateCopy, emitEvent)
	})
	if err == nil {
		e.session.Runtime = &next
		e.runtimeDirty = false
		e.runtimeDirtyAt = time.Time{}
		if emitEvent {
			e.runtimeEventPending = false
		}
	} else {
		e.runtimeDirty = true
	}
	return err
}

func (e *execution) Usage(windows []model.UsageWindow) error {
	e.app.recordProviderUsage(e.provider, windows)
	return nil
}

func (e *execution) Title(title string) error {
	e.mu.Lock()
	run, providerConfig := e.run, e.provider
	if e.titleGenActive {
		if trimmed := strings.TrimSpace(title); trimmed != "" {
			e.deferredNativeTitle = trimmed
		}
		e.mu.Unlock()
		return nil
	}
	e.mu.Unlock()
	ctx, cancel := context.WithTimeout(e.app.ctx, 2*time.Second)
	defer cancel()
	if settings, err := loadTextGenerationSettings(ctx, e.app.Store.ReadDB()); err == nil {
		if settings.EffectiveTitleRoute().Mode == "off" {
			return nil
		}
	}
	if current, err := store.Get[model.Provider](ctx, e.app.Store.ReadDB(), "SELECT data FROM providers WHERE id=?", providerConfig.ID); err == nil {
		providerConfig = current
	}
	if !providerConfig.UsesNativeTitles() {
		return nil
	}
	if err := e.app.Store.SaveSessionTitle(ctx, run, title); err != nil && e.app.ctx.Err() == nil {
		slog.Debug("conversation title unavailable", "session", run.SessionID, "provider", providerConfig.ID, "error", err)
	}
	return nil
}

// Persist the payload and its lightweight chat summary together. Codex may
// publish the same aggregate more than once, including at turn completion.
func (e *execution) TurnDiff(patch string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	run := e.run
	if run.TurnDiff == nil {
		return nil
	}
	var updated bool
	err := e.write(e.ctx, func(tx *sql.Tx) error {
		row, err := tx.Exec(`INSERT INTO run_turn_diffs(run_id,patch) VALUES(?,?)
			ON CONFLICT(run_id) DO UPDATE SET patch=excluded.patch WHERE patch<>excluded.patch`, run.ID, patch)
		if err != nil {
			return err
		}
		changed, err := row.RowsAffected()
		if err != nil || changed == 0 {
			return err
		}
		updated = true
		result, parseErr := workspace.CodexTurnDiff(patch, "")
		summary := &model.TurnPatch{Root: run.TurnDiff.Root, Reported: true, Files: result.Files}
		if parseErr != nil {
			summary.Error = parseErr.Error()
		}
		run.TurnDiff = summary
		return e.saveRunSnapshotTx(tx, &run)
	})
	if err != nil && updated {
		e.dirty = true
	}
	if err == nil && updated {
		e.run.TurnDiff, e.run.Items = run.TurnDiff, run.Items
		e.syncCheckpointsLocked(time.Now())
	}
	return err
}

func (e *execution) flush() error {
	return e.commitItems(time.Now(), true)
}

func (e *execution) commitItems(now time.Time, durable bool) error {
	e.commitMu.Lock()
	defer e.commitMu.Unlock()

	e.mu.Lock()
	hasItems := e.dirty || e.itemsChanged
	hasRuntime := e.runtimeDirty && e.session.Runtime != nil
	if !hasItems && !hasRuntime {
		e.mu.Unlock()
		return nil
	}
	epoch := e.stateEpoch.Load()
	itemsGen := e.itemsGen
	wasDirty := e.dirty
	wasItemsChanged := e.itemsChanged
	snapshot := e.run
	snapshot.Items = slices.Clone(e.run.Items)
	snapshot.BackgroundTasks = slices.Clone(e.run.BackgroundTasks)
	var runtimeCopy model.SessionRuntime
	emitRuntimeEvent := false
	runtimeGen := e.runtimeGen.Load()
	if hasRuntime {
		runtimeCopy = cloneSessionRuntime(e.session.Runtime)
		emitRuntimeEvent = e.runtimeEventPending
	}
	e.dirty = false
	e.itemsChanged = false
	e.mu.Unlock()

	itemsSkipped := false
	save := func(tx *sql.Tx) error {
		if hasItems {
			if e.stateEpoch.Load() != epoch {
				itemsSkipped = true
			} else if err := store.SaveRunSnapshot(tx, &snapshot); err != nil {
				return err
			}
		}
		if hasRuntime && e.runtimeGen.Load() == runtimeGen {
			if err := persistSessionRuntimeTx(tx, e.session.ID, e.session.AgentID, snapshot.ChatID, runtimeCopy, emitRuntimeEvent); err != nil {
				return err
			}
		}
		return nil
	}
	var err error
	if durable {
		err = e.durableWrite(save)
	} else {
		err = e.app.Store.Write(context.Background(), save)
	}

	e.mu.Lock()
	defer e.mu.Unlock()
	if err != nil {
		if wasDirty {
			e.dirty = true
		}
		if wasItemsChanged {
			e.itemsChanged = true
		}
		return err
	}
	if hasItems && !itemsSkipped && e.stateEpoch.Load() == epoch {
		if !e.finished && e.itemsGen == itemsGen && !e.itemsChanged && !e.dirty {
			e.run.Items = snapshot.Items
		}
		e.syncCheckpointsFromLocked(now, snapshot.Items)
	}
	if hasRuntime && e.runtimeGen.Load() == runtimeGen {
		e.runtimeDirty = false
		e.runtimeDirtyAt = time.Time{}
		if emitRuntimeEvent {
			e.runtimeEventPending = false
		}
	}
	return nil
}

func (e *execution) pollItems(now time.Time) error {
	type progressUpdate struct {
		id     string
		seq    int64
		append string
	}
	var updates []progressUpdate
	var runSnap model.Run

	e.mu.Lock()
	if tripped := e.guardrail.tick(now, e.guardrailPausedLocked(now)); tripped != nil {
		e.tripGuardrailLocked(tripped)
	}
	if !e.dirty && !e.itemsChanged && !e.runtimeDirty {
		e.mu.Unlock()
		return nil
	}
	checkpointDue := (!e.checkpointAt.IsZero() && now.Sub(e.checkpointAt) >= checkpointInterval) ||
		(e.runtimeDirty && !e.runtimeDirtyAt.IsZero() && now.Sub(e.runtimeDirtyAt) >= checkpointInterval)
	if e.dirty || checkpointDue {
		e.mu.Unlock()
		return e.commitItems(now, false)
	}
	if !e.itemsChanged {
		e.mu.Unlock()
		return nil
	}
	needCheckpoint := len(e.run.Items) != len(e.checkpoints)
	if !needCheckpoint {
		for _, item := range e.run.Items {
			base, ok := e.checkpoints[item.ID]
			if !ok {
				needCheckpoint = true
				break
			}
			if !sameItemExceptText(base.Item, item) {
				needCheckpoint = true
				break
			}
			if item.Text == base.Text {
				continue
			}
			if !item.StreamsText() || base.seq == 0 {
				needCheckpoint = true
				break
			}
			suffix, extends := strings.CutPrefix(item.Text, base.Text)
			if !extends {
				needCheckpoint = true
				break
			}
			if suffix != "" {
				updates = append(updates, progressUpdate{id: item.ID, seq: base.seq, append: suffix})
			}
		}
	}
	if needCheckpoint {
		e.mu.Unlock()
		return e.commitItems(now, false)
	}
	shouldPublish := e.ctx.Err() == nil && e.run.Status == "running" && len(updates) > 0
	if shouldPublish {
		runSnap = e.run
	}
	e.itemsChanged = false
	e.mu.Unlock()

	// Publish outside e.mu so external LiveText hook subscribers never block
	// execution item ingestion, cancellation, or periodic checkpoints.
	if shouldPublish {
		for _, u := range updates {
			e.app.Store.LiveText.Publish(runSnap, u.id, u.seq, u.append)
		}
	}
	return nil
}

func sameItem(a, b model.Item) bool {
	return a.Text == b.Text && sameItemExceptText(a, b)
}

// sameItemExceptText compares all fields of model.Item except Text without
// reflection on the common streaming path (where only Text grows).
func sameItemExceptText(a, b model.Item) bool {
	if a.ID != b.ID ||
		a.Kind != b.Kind ||
		a.Phase != b.Phase ||
		a.Title != b.Title ||
		a.Status != b.Status ||
		a.ToolAction != b.ToolAction ||
		a.ToolInput != b.ToolInput {
		return false
	}
	if a.ExitCode != b.ExitCode && (a.ExitCode == nil || b.ExitCode == nil || *a.ExitCode != *b.ExitCode) {
		return false
	}
	if a.Subagent != b.Subagent && (a.Subagent == nil || b.Subagent == nil || *a.Subagent != *b.Subagent) {
		return false
	}
	if !slices.Equal(a.ImageFiles, b.ImageFiles) || !slices.Equal(a.DetailIDs, b.DetailIDs) {
		return false
	}
	if (len(a.Citations) != 0 || len(b.Citations) != 0) && !reflect.DeepEqual(a.Citations, b.Citations) {
		return false
	}
	if a.Message != b.Message && !reflect.DeepEqual(a.Message, b.Message) {
		return false
	}
	return true
}

func appendTimelineQuestionItem(items []model.Item, r model.Request) []model.Item {
	if r.Kind != "question" || len(r.Questions) == 0 || r.DelegationAgentID != "" {
		return items
	}
	for _, item := range items {
		if item.Kind == "question" && item.ID == r.ID {
			return items
		}
	}
	return append(slices.Clone(items), model.Item{
		ID:     r.ID,
		Kind:   "question",
		Status: "completed",
	})
}

func (e *execution) Ask(ctx context.Context, r model.Request) (model.Answer, error) {
	r.ID = ID()
	r.RunID = e.run.ID
	r.ChatID = e.run.ChatID
	r.SessionID = e.run.SessionID
	r.Status = "pending"
	if r.Questions == nil {
		r.Questions = []model.Question{}
	}
	ch := make(chan model.Answer, 1)
	e.mu.Lock()
	if err := e.ctx.Err(); err != nil {
		e.mu.Unlock()
		return model.Answer{}, err
	}
	if e.run.AllowApprovals && r.Kind == "approval" && r.AllowOnce != nil {
		r.Status, r.Answer = "answered", r.AllowOnce
		err := e.write(ctx, func(tx *sql.Tx) error { return store.SaveRequest(tx, r) })
		e.mu.Unlock()
		return *r.Answer, err
	}
	if e.run.AutomationID != "" && r.Kind == "question" {
		r.NoTimeout = true
	}
	e.requests[r.ID] = ch
	next := e.run
	next.Status = "waiting_user"
	next.Items = appendTimelineQuestionItem(e.run.Items, r)
	var deadline time.Time
	var hasDeadline bool
	err := e.write(ctx, func(tx *sql.Tx) error {
		var err error
		deadline, hasDeadline, err = prepareQuestionDeadline(ctx, tx, &r)
		if err != nil {
			return err
		}
		if err := store.SaveRequest(tx, r); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE channel_deliveries SET status='pending', attempts=0, next_retry_at=0
WHERE run_id=? AND part='request' AND status NOT IN ('sending','cancelled')`, e.run.ID); err != nil {
			return err
		}
		if err := resurfaceSnoozedForRunTx(ctx, tx, next); err != nil {
			return err
		}
		return e.saveRunSnapshotTx(tx, &next)
	})
	if err != nil {
		delete(e.requests, r.ID)
		e.dirty = true
	} else {
		e.run.Status = next.Status
		e.run.Items = next.Items
		e.syncCheckpointsLocked(time.Now())
	}
	e.mu.Unlock()
	if err != nil {
		return model.Answer{}, err
	}
	if hasDeadline {
		e.app.scheduleQuestionTimeout(r.ID, deadline)
	}
	defer func() {
		e.mu.Lock()
		delete(e.requests, r.ID)
		if len(e.requests) == 0 && e.ctx.Err() == nil && e.run.Status == "waiting_user" {
			e.run.Status = "running"
			e.dirty = true
			e.wakeSteer()
		}
		e.mu.Unlock()
		e.app.cancelQuestionTimeout(r.ID)
	}()
	select {
	case answer := <-ch:
		if r.Kind == "approval" {
			e.app.footprints.Mark(e.run.ID, "approval", footprint.OutcomeOK)
		} else {
			e.app.footprints.Mark(e.run.ID, "question", footprint.OutcomeOK)
		}
		return answer, nil
	case <-ctx.Done():
		if r.Kind == "approval" {
			e.app.footprints.Mark(e.run.ID, "approval", footprint.OutcomeUnknown)
		} else {
			e.app.footprints.Mark(e.run.ID, "question", footprint.OutcomeUnknown)
		}
		e.mu.Lock()
		defer e.mu.Unlock()
		if e.ctx.Err() == nil && e.requests[r.ID] != nil {
			r.Status = "expired"
			err = e.write(e.ctx, func(tx *sql.Tx) error { return store.SaveRequest(tx, r) })
			if err != nil {
				return model.Answer{}, err
			}
		}
		return model.Answer{}, ctx.Err()
	case <-e.ctx.Done():
		return model.Answer{}, e.ctx.Err()
	}
}

// Cold ACP discovery can launch a process. Resolve it outside the admission
// lock, before a prompt is sent, and persist the native selection atomically.
func (e *execution) resolvePendingPermission() error {
	e.mu.Lock()
	selection := e.run.Selection
	e.mu.Unlock()
	if selection.PendingPermission == (model.PendingPermission{}) {
		return nil
	}
	catalog, _, err := e.app.runtimeCatalog(e.ctx, e.provider.ID, workspace.CWD(e.session.Scope), false)
	if err != nil {
		return err
	}
	if catalog == nil {
		return invalid("The selected runtime is unavailable")
	}
	if err := applyPendingPermission(&selection, e.provider, catalog); err != nil {
		return err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	err = e.write(e.ctx, func(tx *sql.Tx) error {
		data := store.JSON(selection)
		if _, err := tx.Exec("UPDATE runs SET data=json_set(data,'$.selection',json(?)) WHERE id=?", data, e.run.ID); err != nil {
			return err
		}
		_, err := tx.Exec("UPDATE sessions SET data=json_set(data,'$.selection',json(?)) WHERE id=?", data, e.session.ID)
		return err
	})
	if err == nil {
		e.run.Selection, e.session.Selection = selection, selection
	}
	return err
}

func (a *App) isExecutionContextIsolated(ctx context.Context, owner *execution) bool {
	if a.isOperatorIsolatedExecution(ctx, owner) {
		return true
	}
	owner.mu.Lock()
	run, session := owner.run, owner.session
	owner.mu.Unlock()
	if session.DelegatedFrom != nil {
		return true
	}
	q := a.Store.ReadDB()
	if session.Channel != nil {
		if isPersonalChannelOrigin(ctx, q, session.Channel) || a.isOwnerBotDMSession(ctx, q, session, false) {
			return false
		}
		return true
	}
	if run.Channel != nil || run.ChannelPrompt != "" {
		if a.isOwnerBotDMTurn(ctx, q, run.ID, session, false) {
			return false
		}
		return true
	}
	return false
}

// isExternalChannelSession reports whether this session is bound to a
// third-party or multi-user bot channel (as opposed to a local chat, a
// single-owner personal channel such as Larkx /ai, or an admin-only bot DM).
// Kept strictly session-scoped so builtin skill bundling does not flip
// mid-session or invalidate warm runtime caches.
func (e *execution) isExternalChannelSession() bool {
	q := e.app.Store.ReadDB()
	if e.session.Channel == nil {
		var channel string
		if err := q.QueryRowContext(e.ctx, "SELECT COALESCE(json_extract(data,'$.channel'),'') FROM chats WHERE id=?", e.session.ChatID).Scan(&channel); err != nil {
			return false
		}
		if channel == "" {
			return false
		}
		return !isPersonalChannelPluginID(e.ctx, q, channel)
	}
	if isPersonalChannelOrigin(e.ctx, q, e.session.Channel) {
		return false
	}
	if e.app.isOwnerBotDMSession(e.ctx, q, e.session, false) {
		return false
	}
	return true
}

func (e *execution) execute() error {
	defer e.closeTurnCaptures()
	defer e.activeSecrets.Wipe()
	initialWaypoints := []string{"turn", footprint.ProviderWaypoint(e.provider.Type)}
	if e.session.WorkingCopyID != "" {
		initialWaypoints = append(initialWaypoints, "worktree")
	}
	if e.session.ParentRunID != "" || e.run.LocalDelegation {
		initialWaypoints = append(initialWaypoints, "delegation")
	}
	e.app.footprints.Begin(e.run.ID, e.run.ID, initialWaypoints...)
	if err := e.resolvePendingPermission(); err != nil {
		return err
	}
	var baselineDone chan struct{}
	if e.recovery == nil {
		baselineDone = make(chan struct{})
		go func() {
			defer close(baselineDone)
			e.captureChanges(false)
		}()
		defer func() {
			if baselineDone != nil {
				<-baselineDone
			}
		}()
	}
	assets := filepath.Join(e.app.Store.Dir, "sessions", e.session.ID)
	// Keep builtin skill bundling strictly session-scoped so turn-level flags
	// (such as quiet beforeCacheExpires /compact runs or read_only toggles) do
	// not restart warm residents or invalidate prompt caches.
	builtinScope := builtinSkillsNone
	if e.session.ParentRunID == "" && e.session.DelegatedFrom == nil {
		if e.isExternalChannelSession() {
			builtinScope = builtinSkillsChannel
		} else {
			builtinScope = builtinSkillsFull
		}
	}
	profile := e.profile
	var servers []model.MCPServer
	var cuaHint, browserHint string
	if !e.run.DisableWriteTools && provider.ConfiguredCapabilities(e.provider).MCP {
		rows, err := e.app.MCPServers(e.ctx)
		if err != nil {
			return err
		}
		servers, cuaHint = e.prepareCuaCLI(rows, &profile, assets)
		if len(servers) > 0 {
			e.app.footprints.Mark(e.run.ID, "mcp", footprint.OutcomeOK)
		}
	}
	if !e.run.DisableWriteTools && e.run.Selection.Permission != "read_only" {
		path, hint, err := e.app.browserSkill(e.ctx, e.session, profile, e.provider)
		if err != nil {
			return err
		}
		if path != "" {
			profile.Skills = append(slices.Clone(profile.Skills), path)
		}
		browserHint = hint
	}
	plan, cleanup, err := e.app.prepareSkillPlan(e.ctx, e.session.Scope, profile, e.provider, assets, builtinScope)
	defer cleanup()
	if plan.Changed && e.session.ID != "" {
		e.app.evictRuntimeSessionsAsync(provider.EvictFilter{SessionID: e.session.ID})
	}
	task := e.run.Task
	if task != nil && task.Record == "" {
		task = e.app.followupTask(e.ctx, task.ID)
	}
	e.mu.Lock()
	if cancelErr := e.ctx.Err(); cancelErr != nil {
		e.mu.Unlock()
		return cancelErr
	}
	e.skills, e.run.Task = plan, task
	if e.provider.Type == "codex" && e.run.TurnDiff == nil && e.run.NativeTurnID == nil {
		e.run.TurnDiff = &model.TurnPatch{
			Root:  model.Root{ID: e.session.PrimaryRootID, Path: workspace.CWD(e.session.Scope)},
			Files: []model.DiffFile{},
		}
	}
	if err == nil && e.recovery == nil {
		err = validateSkillReferences(e.run.References, plan.Disabled)
	}
	if err != nil && e.recovery != nil && !e.recovery.ResumeFailed {
		err = errors.Join(provider.ErrUnconfirmed, err)
	}
	if e.recovery == nil || e.recovery.ResumeFailed {
		e.run.Status = "running"
	}
	e.dirty = true
	e.mu.Unlock()
	if flushErr := e.flush(); flushErr != nil {
		err = flushErr
	}
	if err == nil {
		if e.recovery == nil {
			if cancelErr := e.ctx.Err(); cancelErr != nil {
				return cancelErr
			}
		}
		e.mu.Lock()
		run := e.run
		input := e.providerInput(run)
		for _, hint := range []string{browserHint, cuaHint} {
			if hint != "" {
				input.TaskPrompt = strings.TrimSpace(input.TaskPrompt + "\n" + hint)
			}
		}
		e.mu.Unlock()
		if len(input.Attachments) > 0 {
			err = stageSessionAttachments(assets, input.Attachments)
		}
		if err == nil {
			input.MemoryContext, err = e.turnMemoryContext(e.ctx)
		}
		if err == nil && run.Handoff && e.recovery == nil {
			if !e.tryNativeFork(assets, &input) {
				input.HistoryContext, err = e.handoff(assets)
				input.History = filepath.Join(assets, "history-"+run.ID+".jsonl")
			}
		}
		sessionMCPToken := e.app.sessionMCPToken(e.session.ID)
		input.MCPURL = e.app.URL + "/mcp"
		input.MCPToken = sessionMCPToken
		input.StableMCPToken = true
		input.ContextToken = e.contextToken
		if err == nil && !run.DisableWriteTools {
			var deferredIDs []string
			input.MCPServers, deferredIDs = e.app.gatewayMCPServers(servers, e.profile.MCPServers, e.provider, workspace.CWD(e.session.Scope), e.app.URL, sessionMCPToken)
			e.mu.Lock()
			e.deferredMCPServers = deferredIDs
			e.mu.Unlock()
		}
		input.DelegationEnabled = e.canDelegate()
		input.DelegationAllowWait = e.allowsDelegationWait()
		input.RequireMCP = slices.ContainsFunc(run.References, model.Reference.RequiresMCP)
		if err == nil && (!run.Quiet || run.LocalDelegation) && (input.DelegationEnabled || e.mainAgent) {
			if cmdName, _ := provider.Command(run.Input, len(run.Attachments) != 0, len(run.References) != 0); cmdName == "" {
				input.DelegationContext = e.app.sessionDelegationSnapshot(e.ctx, e.session.ID, input.DelegationEnabled, input.DelegationAllowWait)
			}
		}
		if err == nil && input.Provider.Type == "antigravity" {
			err = e.app.prepareAntigravitySkillReferences(e.ctx, &input)
			if input.Skills.Changed && e.session.ID != "" {
				e.app.evictRuntimeSessionsAsync(provider.EvictFilter{SessionID: e.session.ID})
			}
		}
		if err == nil {
			if baselineDone != nil {
				<-baselineDone
				baselineDone = nil
				if cancelErr := e.ctx.Err(); cancelErr != nil {
					return cancelErr
				}
			}
			if !e.unattended && e.isExternalChannelSession() {
				e.mu.Lock()
				e.unattended = true
				e.mu.Unlock()
			}
			err = e.runEmbedded(input)
		}
	}
	e.mu.Lock()
	e.setPermission = nil
	e.finishWaiting = nil
	permissionChange := e.permissionChange
	e.mu.Unlock()
	if permissionChange != nil {
		<-permissionChange
	}
	if baselineDone != nil {
		<-baselineDone
		baselineDone = nil
	}
	e.captureChanges(true)
	e.app.footprints.Mark(e.run.ID, "snapshot", footprint.OutcomeOK)
	workspace.InvalidateScopePathCache(e.session.Scope)
	return err
}

func (e *execution) runEmbedded(input provider.Input) error {
	e.mu.Lock()
	startedAt := time.Now()
	e.guardrail.lastProgressAt = startedAt
	e.guardrail.lastTickAt = startedAt
	e.mu.Unlock()

	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(executionPollInterval)
		defer ticker.Stop()
		var lastPoll time.Time
		var coalesceTimer *time.Timer
		var coalesceC <-chan time.Time
		stopCoalesce := func() {
			if coalesceTimer != nil {
				coalesceTimer.Stop()
				coalesceTimer = nil
			}
			coalesceC = nil
		}
		defer stopCoalesce()
		doPoll := func(now time.Time) bool {
			stopCoalesce()
			lastPoll = now
			if err := e.pollItems(now); err != nil && !isTransientStoreError(err) {
				e.cancel()
				return false
			}
			return true
		}
		for {
			select {
			case <-stop:
				return
			case <-e.itemWake:
				now := time.Now()
				if lastPoll.IsZero() || now.Sub(lastPoll) >= minItemWakeInterval {
					if !doPoll(now) {
						return
					}
				} else if coalesceTimer == nil {
					coalesceTimer = time.NewTimer(minItemWakeInterval - now.Sub(lastPoll))
					coalesceC = coalesceTimer.C
				}
			case now := <-coalesceC:
				if !doPoll(now) {
					return
				}
			case now := <-ticker.C:
				if !doPoll(now) {
					return
				}
			}
		}
	}()
	err := provider.Run(e.runtimeCtx, input, e)
	close(stop)
	<-done
	e.mu.Lock()
	evict := e.run.Guardrail != nil && e.run.Guardrail.Kind == "stall"
	sessionID := e.session.ID
	e.mu.Unlock()
	if evict && sessionID != "" {
		e.app.evictRuntimeSessionsAsync(provider.EvictFilter{SessionID: sessionID})
	}
	return err
}

func (e *execution) isFinished() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.finished
}

func finalizeRunItems(run *model.Run) {
	run.CanPause, run.PauseRequested = false, false
	run.CanFinishWaiting = false
	run.ModelQueuePosition = nil
	run.PermissionMutable, run.CanSteer, run.SteerPending = false, false, false
	for i := range run.Items {
		if run.Items[i].Status == "running" {
			if run.Items[i].Kind == "subagent" {
				run.Items[i].Status = "unknown"
			} else {
				run.Items[i].Status = run.Status
			}
		}
	}
	hadActiveBackground := false
	for i := range run.BackgroundTasks {
		if run.BackgroundTasks[i].Status == "running" || run.BackgroundTasks[i].Status == "quiet" {
			hadActiveBackground = true
			switch run.BackgroundOutcome {
			case "stopped":
				run.BackgroundTasks[i].Status = "stopped"
			case "timed_out", "interrupted":
				run.BackgroundTasks[i].Status = "interrupted"
			case "completed":
				run.BackgroundTasks[i].Status = "completed"
			default:
				if run.Status == "completed" {
					run.BackgroundTasks[i].Status = "completed"
				} else if run.Status == "failed" {
					run.BackgroundTasks[i].Status = "failed"
				} else {
					run.BackgroundTasks[i].Status = "interrupted"
				}
			}
		}
		run.BackgroundTasks[i].CanStop = false
	}
	if hadActiveBackground && run.BackgroundOutcome == "" && run.Status != "completed" {
		run.BackgroundOutcome = "interrupted"
	}
}

func persistTerminalRun(ctx context.Context, tx *sql.Tx, run *model.Run, pauseSessionQueue bool) (bool, error) {
	released, err := releaseDeferredSteers(ctx, tx, run.ID)
	if err != nil {
		return false, err
	}
	pending, err := store.List[model.Run](ctx, tx, "SELECT data FROM runs WHERE status='steering' AND json_extract(data,'$.steerRunId')=?", run.ID)
	if err != nil {
		return false, err
	}
	for _, message := range pending {
		message.Status, message.FinishedAt = "steered", now()
		message.Error = "Delivery was not confirmed before the execution stopped; this input will not be replayed."
		if err := store.SaveRun(tx, message); err != nil {
			return false, err
		}
		for i := range run.Items {
			if run.Items[i].ID == message.ID {
				run.Items[i].Status = "unknown"
			}
		}
	}
	if pauseSessionQueue {
		if err := pauseQueue(tx, run.SessionID); err != nil {
			return false, err
		}
	}
	requests, err := store.List[model.Request](ctx, tx, "SELECT data FROM requests WHERE run_id=? AND status='pending'", run.ID)
	if err != nil {
		return false, err
	}
	for _, r := range requests {
		r.Status = "expired"
		if err = store.SaveRequest(tx, r); err != nil {
			return false, err
		}
	}
	if err := store.SaveRun(tx, *run); err != nil {
		return false, err
	}
	return len(requests) > 0 || len(pending) > 0 || released, nil
}

// The caller holds App.mu so reading App.closed and freezing the final status
// stay aligned with operations that admit or stop executions.
func (e *execution) finalizeOutcome(err error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.finished = true
	e.stateEpoch.Add(1)
	pauseRequested := e.run.PauseRequested
	e.run.CanPause, e.run.PauseRequested = false, false
	e.run.CanFinishWaiting = false
	e.run.ModelQueuePosition = nil
	e.run.ResumeAfterShutdown = false
	switch {
	case e.recovery != nil && !e.recovery.ResumeFailed && e.run.Status == "starting" && e.ctx.Err() != nil:
		e.run.Status = "unknown"
		e.run.ResumeAfterShutdown = (e.app.closed || e.suspendForRestart) && e.recovery.Continue
	case errors.Is(err, provider.ErrPaused):
		e.run.Status, e.run.FinishedAt = "paused", ""
		e.run.ResumeAfterShutdown = e.suspendForRestart
		err = nil
	case e.suspendForRestart && (e.ctx.Err() != nil || errors.Is(err, context.Canceled) || (pauseRequested && errors.Is(err, provider.ErrUnconfirmed))):
		e.run.Status = "interrupted"
		e.run.ResumeAfterShutdown = true
		err = nil
	case pauseRequested && errors.Is(err, provider.ErrUnconfirmed):
		e.run.Status = "unknown"
	case e.ctx.Err() != nil || errors.Is(err, context.Canceled):
		e.run.ResumeAfterShutdown = e.app.closed && e.ctx.Err() != nil && (e.provider.Type == "codex" || e.provider.Type == "claude") && e.run.Status == "running"
		e.run.Status = "interrupted"
	case errors.Is(err, provider.ErrUnconfirmed):
		e.run.Status = "unknown"
	case err != nil:
		e.run.Status = "failed"
	default:
		e.run.Status = "completed"
	}
	if err != nil {
		e.run.Error = err.Error()
	}
	if e.run.Guardrail != nil {
		switch {
		case e.suspendForRestart || (e.app.closed && e.ctx.Err() != nil) || e.run.Status == "completed":
			e.run.Guardrail = nil
		case e.run.Status == "paused":
			e.run.Error = guardrailMessage(*e.run.Guardrail, true)
		case e.run.Status == "interrupted" || e.run.Status == "unknown":
			if e.run.Guardrail.Kind == "stall" || e.unattended {
				e.run.Status = "failed"
			}
			e.run.Error = guardrailMessage(*e.run.Guardrail, false)
		default:
			// Permanent runtime errors outrank guardrail hints.
			e.run.Guardrail = nil
		}
	}
	if e.run.Status == "completed" && e.silenceRequested && !e.notifyCalled {
		e.run.Quiet = true
	}
	if e.run.Status != "paused" && e.run.FinishedAt == "" {
		e.run.FinishedAt = now()
	}
	finalizeRunItems(&e.run)
	e.cancel()
}

// The caller holds App.mu so the final status and release of the session have
// the same boundary for operations that admit new executions.
func (e *execution) persistOutcome(ctx context.Context) (bool, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	// The provider has closed its owned process tree before any terminal state is
	// committed, so accepting another turn cannot overlap a stopping runtime.
	var saved model.Run
	var completeNote bool
	flushRuntime := e.runtimeDirty && e.session.Runtime != nil
	emitRuntimeEvent := e.runtimeEventPending
	var runtimeCopy model.SessionRuntime
	if flushRuntime {
		runtimeCopy = cloneSessionRuntime(e.session.Runtime)
	}
	e.stateEpoch.Add(1)
	err := e.write(ctx, func(tx *sql.Tx) error {
		run := e.run
		run.Items = slices.Clone(e.run.Items)
		run.BackgroundTasks = slices.Clone(e.run.BackgroundTasks)
		completeNote = false
		pauseSessionQueue := run.Status != "completed" && run.Status != "paused" && !e.suspendForRestart
		hadInterruptions, err := persistTerminalRun(ctx, tx, &run, pauseSessionQueue)
		if err != nil {
			return err
		}
		saved = run
		if flushRuntime {
			if err := persistSessionRuntimeTx(tx, e.session.ID, e.session.AgentID, run.ChatID, runtimeCopy, emitRuntimeEvent); err != nil {
				return err
			}
		}
		if err := acknowledgeDelegationReceiptsTx(ctx, tx, run); err != nil {
			return err
		}
		if err := acknowledgeActedNotificationsTx(ctx, tx, run); err != nil {
			return err
		}
		if err := e.app.enqueueWatchChannelDeliveryTx(ctx, tx, run); err != nil {
			return err
		}
		if err := emitTaskTriageEventIfMatchesTx(ctx, tx, run); err != nil {
			return err
		}
		if err := emitLinkedWorkEventsTx(ctx, tx, run); err != nil {
			return err
		}
		if run.Status == "failed" || run.Status == "unknown" {
			if err := resurfaceSnoozedForRunTx(ctx, tx, run); err != nil {
				return err
			}
		}
		switch run.Status {
		case "completed":
			e.app.footprints.Finish(run.ID, footprint.OutcomeOK)
		case "failed":
			e.app.footprints.Finish(run.ID, footprint.OutcomeFail)
		default:
			e.app.footprints.Finish(run.ID, footprint.OutcomeUnknown)
		}
		task := run.Task
		delivered := run.TaskCompletionRequested && run.Status == "completed" && !hadInterruptions
		if run.Status == "completed" && !delivered {
			var moved bool
			if task != nil {
				if res, err := tx.ExecContext(ctx, `
UPDATE issues SET status='in_review', updated_at=?
WHERE id=? AND deleted=0 AND archived=0 AND status='in_progress'`, now(), task.ID); err == nil {
					if n, _ := res.RowsAffected(); n > 0 {
						moved = true
					}
				}
			}
			if run.SessionID != "" {
				if res, err := tx.ExecContext(ctx, `
UPDATE issues SET status='in_review', updated_at=?
WHERE session_id=? AND deleted=0 AND archived=0 AND status='in_progress'`, now(), run.SessionID); err == nil {
					if n, _ := res.RowsAffected(); n > 0 {
						moved = true
					}
				}
			}
			if moved {
				_ = store.Event(tx, model.Event{Type: "issues"})
			}
		}
		if !delivered || task == nil || e.app.isReadOnlyRun(ctx, e.provider, e.session.Scope, run) {
			return nil
		}
		var ownsAssignment bool
		if err := tx.QueryRowContext(ctx, `
WITH task_sess AS (`+taskSessions+`)
SELECT NOT EXISTS(
  SELECT 1 FROM issues i WHERE i.id=? AND (
    i.archived=1 OR i.deleted=1 OR (i.status='todo' AND i.session_id IS NULL AND EXISTS(SELECT 1 FROM task_sess ts WHERE ts.task_id=i.id))
  )
) AND (?='automation' OR EXISTS(SELECT 1 FROM task_sess WHERE task_id=? AND session_id=?))`,
			task.ID, task.Record, task.ID, run.SessionID).Scan(&ownsAssignment); err != nil {
			return err
		}
		if !ownsAssignment {
			return nil
		}
		switch task.Record {
		case model.TaskRecordAutomation:
			err = setAutomationRunDone(ctx, tx, task.ID, run.ID, true)
		case model.TaskRecordWorkItem, model.TaskRecordExternal:
			err = setIssueDoneTx(ctx, tx, task.ID, true)
		case model.TaskRecordNote:
			err = checkTaskCompletable(ctx, tx, task.ID)
			if err == nil {
				_, _ = tx.ExecContext(ctx, "UPDATE issues SET status='in_review', updated_at=? WHERE id=? AND deleted=0 AND archived=0 AND status='in_progress'", now(), task.ID)
				_ = store.Event(tx, model.Event{Type: "issues"})
			}
			completeNote = err == nil
		}
		var refusal *Error
		if errors.As(err, &refusal) || errors.Is(err, sql.ErrNoRows) {
			return nil // The task moved on. Keep the run's actual outcome.
		}
		return err
	})
	if err != nil {
		return false, err
	}
	if flushRuntime {
		e.runtimeDirty = false
		e.runtimeDirtyAt = time.Time{}
		if emitRuntimeEvent {
			e.runtimeEventPending = false
		}
	}
	e.run = saved
	e.app.Store.LiveText.Forget(e.run.ID)
	return completeNote, nil
}

const (
	captureBaselineTimeout = 5 * time.Second
	captureFinishTimeout   = 15 * time.Second
	captureConcurrency     = 4
)

func (e *execution) closeTurnCaptures() {
	e.mu.Lock()
	captures := e.turnCaptures
	e.turnCaptures = nil
	e.mu.Unlock()
	for _, cap := range captures {
		cap.Close()
	}
}

func (e *execution) takeTurnCaptures() []*workspace.TurnCapture {
	e.mu.Lock()
	captures := e.turnCaptures
	e.turnCaptures = nil
	e.mu.Unlock()
	return captures
}

func (e *execution) turnCaptureTempRoot() string {
	if e.app != nil && e.app.Store != nil && e.app.Store.Dir != "" {
		return filepath.Join(e.app.Store.Dir, "tmp", "turn-capture")
	}
	return ""
}

// Capture only at execution boundaries, never when a message is queued. A
// failed preview does not prevent the runtime from answering the user.
func (e *execution) captureChanges(after bool) {
	if !after {
		parent := context.Background()
		if e.ctx != nil {
			parent = e.ctx
			if parent.Err() != nil {
				return
			}
		}
		roots := e.session.Roots
		tempRoot := e.turnCaptureTempRoot()
		type captureResult struct {
			cap    *workspace.TurnCapture
			change model.RunChanges
			keep   bool
		}
		results := make([]captureResult, len(roots))
		runBounded(len(roots), captureConcurrency, func(idx int) {
			root := roots[idx]
			ctx, cancel := context.WithTimeout(parent, captureBaselineTimeout)
			defer cancel()
			cap, err := workspace.BeginTurnCapture(ctx, root, tempRoot)
			if errors.Is(err, workspace.ErrNotRepository) || parent.Err() != nil {
				cap.Close()
				return
			}
			change := model.RunChanges{Root: root, Files: []model.DiffFile{}}
			if err != nil {
				change.Error = err.Error()
			}
			results[idx] = captureResult{cap: cap, change: change, keep: true}
		})
		if parent.Err() != nil {
			for _, res := range results {
				res.cap.Close()
			}
			return
		}
		var captures []*workspace.TurnCapture
		var changes []model.RunChanges
		for _, res := range results {
			if res.keep {
				captures = append(captures, res.cap)
				changes = append(changes, res.change)
			}
		}
		e.mu.Lock()
		prev := e.turnCaptures
		e.turnCaptures = captures
		e.run.Changes = changes
		e.dirty = true
		e.mu.Unlock()
		for _, cap := range prev {
			cap.Close()
		}
		return
	}

	captures := e.takeTurnCaptures()
	if len(captures) == 0 {
		return
	}
	type finishedResult struct {
		change model.RunChanges
		patch  []byte
	}
	results := make([]finishedResult, len(captures))
	runBounded(len(captures), captureConcurrency, func(idx int) {
		ctx, cancel := context.WithTimeout(context.Background(), captureFinishTimeout)
		defer cancel()
		change, patch, _ := workspace.FinishTurnCapture(ctx, captures[idx])
		results[idx] = finishedResult{change: change, patch: patch}
	})
	changes := make([]model.RunChanges, len(results))
	var patches []struct {
		rootID string
		data   []byte
	}
	for i, res := range results {
		changes[i] = res.change
		if len(res.patch) > 0 && res.change.Error == "" {
			patches = append(patches, struct {
				rootID string
				data   []byte
			}{rootID: res.change.Root.ID, data: res.patch})
		}
	}
	if len(patches) > 0 && e.app != nil && e.app.Store != nil {
		runID := e.run.ID
		if err := e.durableWrite(func(tx *sql.Tx) error {
			for _, p := range patches {
				if err := store.SaveRunChangeDiff(tx, runID, p.rootID, "gzip", p.data); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			slog.Warn("save materialized turn diffs", "run", runID, "error", err)
			for i := range changes {
				if len(changes[i].Files) > 0 && changes[i].Error == "" {
					changes[i].Available = false
					changes[i].Error = "failed to store turn diff snapshot"
				}
			}
		}
	}
	e.mu.Lock()
	e.run.Changes = changes
	e.dirty = true
	e.mu.Unlock()

	// If HEAD advanced during this turn, immediately mark prior-SHA evidences stale
	// so old commit "passed" badges never display as valid for newer commits.
	if e.app != nil && e.session.ID != "" {
		if root, ok := sessionPrimaryRoot(e.session); ok {
			e.app.mu.Lock()
			if !e.app.closed && e.app.ctx != nil && e.app.ctx.Err() == nil {
				parentCtx := e.app.ctx
				e.app.wg.Add(1)
				e.app.mu.Unlock()
				go func(sessionID string, r model.Root) {
					defer e.app.wg.Done()
					sctx, cancel := context.WithTimeout(parentCtx, 5*time.Second)
					defer cancel()
					gs, gerr := workspace.GitSummary(sctx, r)
					if gerr == nil && gs.Error == "" && gs.Head != "" {
						repo := ""
						if info, err := workspace.GitRemoteRepo(sctx, r.Path); err == nil {
							repo = info.Repo
						}
						_ = e.app.MarkSessionRepoEvidencesStale(sctx, sessionID, repo, gs.Head)
					}
				}(e.session.ID, root)
			} else {
				e.app.mu.Unlock()
			}
		}
	}
}

func runBounded(count, limit int, fn func(int)) {
	if count <= 0 {
		return
	}
	if count == 1 || limit <= 1 {
		for i := range count {
			fn(i)
		}
		return
	}
	sem := make(chan struct{}, min(count, limit))
	var wg sync.WaitGroup
	for i := range count {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			fn(idx)
		}(i)
	}
	wg.Wait()
}

// stageSessionAttachments exposes this turn's attachments inside the session's
// own assets directory so runtimes like Claude Code keep a stable --add-dir
// set across turns instead of restarting whenever attachments appear or clear.
func stageSessionAttachments(assets string, attachments []provider.Attachment) error {
	for i, file := range attachments {
		if file.ID == "" || file.Name == "" || file.Path == "" {
			continue
		}
		dir := filepath.Join(assets, "attachments", file.ID)
		dst := filepath.Join(dir, file.Name)
		if info, err := os.Stat(dst); err == nil && info.Mode().IsRegular() {
			attachments[i].Path = dst
			continue
		}
		if err := os.MkdirAll(dir, 0700); err != nil {
			return err
		}
		if err := os.Link(file.Path, dst); err != nil && !errors.Is(err, os.ErrExist) {
			if symErr := os.Symlink(file.Path, dst); symErr != nil && !errors.Is(symErr, os.ErrExist) {
				if copyErr := copyAttachmentFile(file.Path, dst); copyErr != nil {
					return copyErr
				}
			}
		}
		attachments[i].Path = dst
	}
	return nil
}

func copyAttachmentFile(source, target string) error {
	in, err := os.Open(source)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp, err := os.CreateTemp(filepath.Dir(target), ".attach-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	if _, err := io.Copy(tmp, in); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, target); err != nil {
		if _, statErr := os.Stat(target); statErr == nil {
			return nil
		}
		return err
	}
	return nil
}

const skillBundlePluginName = "lever-session-skills"

// Each session executes serially. Refresh its native skill bundle before the
// next run; the active run and its steers keep using the same files. os.Root
// prevents symlinks inside a skill from escaping the selected bundle.
func prepareSkills(assets string, sources []string) (bool, error) {
	pluginDir := filepath.Join(assets, ".claude-plugin")
	pluginManifest := []byte(`{"name":"` + skillBundlePluginName + `","version":"1.0.0"}`)
	manifestPath := filepath.Join(pluginDir, "plugin.json")
	if existing, err := os.ReadFile(manifestPath); err != nil || !bytes.Equal(existing, pluginManifest) {
		if err := os.MkdirAll(pluginDir, 0700); err != nil {
			return false, err
		}
		if err := os.WriteFile(manifestPath, pluginManifest, 0600); err != nil {
			return false, err
		}
	}
	target := filepath.Join(assets, "skills")
	if skillPackagesMatch(target, sources) {
		return false, nil
	}
	tmp, err := os.MkdirTemp(assets, ".skills-")
	if err != nil {
		return false, err
	}
	defer os.RemoveAll(tmp)
	if err := copySkillPackages(tmp, sources); err != nil {
		return false, err
	}
	if err = os.RemoveAll(target); err != nil {
		return false, err
	}
	if err = os.Rename(tmp, target); err != nil {
		return false, err
	}
	return true, nil
}

type skillFileMeta struct {
	dir     bool
	size    int64
	exec    fs.FileMode
	modTime time.Time
}

func skillPackagesMatch(target string, sources []string) bool {
	info, err := os.Lstat(target)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return false
	}
	entries, err := os.ReadDir(target)
	if err != nil || len(entries) != len(sources) {
		return false
	}
	seen := make(map[string]bool, len(entries))
	for _, entry := range entries {
		if entry.Type()&os.ModeSymlink != 0 || !entry.IsDir() {
			return false
		}
		seen[entry.Name()] = true
	}
	var total int64
	for _, source := range sources {
		base := filepath.Base(source)
		if !seen[base] {
			return false
		}
		if !skillPackageMatch(source, filepath.Join(target, base), &total) {
			return false
		}
	}
	return true
}

func skillPackageMatch(source, target string, total *int64) bool {
	sourceCanon, err := workspace.Canonical(source)
	if err != nil {
		return false
	}
	srcRoot, err := os.OpenRoot(sourceCanon)
	if err != nil {
		return false
	}
	defer srcRoot.Close()
	expected := map[string]skillFileMeta{}
	err = fs.WalkDir(srcRoot.FS(), ".", func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			if d.Name() == ".git" {
				return fs.SkipDir
			}
			expected[path] = skillFileMeta{dir: true}
			return nil
		}
		_, info, skip, err := resolveSafeBundleEntry(sourceCanon, srcRoot, path, d)
		if err != nil {
			return err
		}
		if skip {
			return nil
		}
		*total += info.Size()
		if *total > 32<<20 {
			return errors.New("too large")
		}
		expected[path] = skillFileMeta{size: info.Size(), exec: info.Mode() & 0111, modTime: info.ModTime()}
		return nil
	})
	if err != nil {
		return false
	}
	dstRoot, err := os.OpenRoot(target)
	if err != nil {
		return false
	}
	defer dstRoot.Close()
	matched := 0
	err = fs.WalkDir(dstRoot.FS(), ".", func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.Type()&os.ModeSymlink != 0 {
			return errors.New("symlink")
		}
		want, ok := expected[path]
		if !ok {
			return errors.New("extra")
		}
		if d.IsDir() {
			if !want.dir {
				return errors.New("type mismatch")
			}
			matched++
			return nil
		}
		if want.dir {
			return errors.New("type mismatch")
		}
		info, err := d.Info()
		if err != nil || !info.Mode().IsRegular() || info.Size() != want.size ||
			info.Mode()&0111 != want.exec || !info.ModTime().Equal(want.modTime) {
			return errors.New("content mismatch")
		}
		matched++
		return nil
	})
	return err == nil && matched == len(expected)
}

func copySkillPackages(dir string, sources []string) error {
	var total int64
	for _, source := range sources {
		if err := copySkillPackage(source, filepath.Join(dir, filepath.Base(source)), &total); err != nil {
			return err
		}
	}
	return nil
}

func copySkillPackage(source, target string, total *int64) error {
	sourceCanon, err := workspace.Canonical(source)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(sourceCanon)
	if err != nil {
		return err
	}
	defer root.Close()
	return fs.WalkDir(root.FS(), ".", func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		dest := filepath.Join(target, filepath.FromSlash(path))
		if d.IsDir() {
			if d.Name() == ".git" {
				return fs.SkipDir
			}
			return os.MkdirAll(dest, 0700)
		}
		openPath, info, skip, err := resolveSafeBundleEntry(sourceCanon, root, path, d)
		if err != nil {
			return err
		}
		if skip {
			return nil
		}
		*total += info.Size()
		if *total > 32<<20 {
			return errors.New("selected skills exceed 32 MiB")
		}
		var in *os.File
		if d.Type()&os.ModeSymlink != 0 {
			in, err = os.Open(openPath)
		} else {
			in, err = root.Open(openPath)
		}
		if err != nil {
			return err
		}
		defer in.Close()
		out, err := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600|(info.Mode()&0111))
		if err != nil {
			return err
		}
		_, copyErr := io.Copy(out, in)
		closeErr := out.Close()
		if err := errors.Join(copyErr, closeErr); err != nil {
			return err
		}
		// Preserve source mtime so unchanged skills keep a stable runtime fingerprint.
		_ = os.Chtimes(dest, info.ModTime(), info.ModTime())
		return nil
	})
}
