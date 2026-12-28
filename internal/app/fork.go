package app

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"lever/internal/model"
	"lever/internal/provider"
	"lever/internal/store"
	"lever/internal/workspace"
)

type pendingFork struct {
	topicID         string
	sourceSessionID string
	upToRunID       string
	providerID      string
	tipOnly         bool
	cancel          context.CancelFunc
	done            chan struct{}

	mu          sync.Mutex
	invalidated bool
}

func (p *pendingFork) invalidate() {
	p.mu.Lock()
	p.invalidated = true
	cancel := p.cancel
	p.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (p *pendingFork) isInvalidated() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.invalidated
}

func (a *App) getPendingFork(topicID string) *pendingFork {
	if topicID == "" {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.pendingForks[topicID]
}

func (a *App) invalidateTipForksLocked(sourceSessionID string) {
	if sourceSessionID == "" {
		return
	}
	for _, pf := range a.pendingForks {
		if pf.tipOnly && pf.sourceSessionID == sourceSessionID {
			pf.invalidate()
		}
	}
}

func catalogSupportsFork(ctx context.Context, q store.Queryer, cfg model.Provider, cwd string) (known bool, supported bool) {
	if cfg.ID == "" || (cfg.Type != "acp" && cfg.Type != "antigravity") {
		return false, false
	}
	var raw int
	err := q.QueryRowContext(ctx,
		`SELECT coalesce(json_extract(data,'$.capabilities.fork'), -1)
FROM provider_catalogs WHERE provider_id=? AND config_dir=? AND cwd=?`,
		cfg.ID, provider.ConfigurationDirectory(cfg), cwd,
	).Scan(&raw)
	if err != nil || raw < 0 {
		return false, false
	}
	return true, raw != 0
}

func (a *App) hasActiveSession(sessionID string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.hasActiveSessionLocked(sessionID)
}

func isLatestSessionRun(ctx context.Context, q store.Queryer, sessionID, runID string) (bool, error) {
	if runID == "" {
		return true, nil
	}
	var latestID string
	err := q.QueryRowContext(ctx, `SELECT id FROM runs
WHERE session_id=? AND position IS NOT NULL AND status NOT IN ('queued','steering','steered','cancelled')
ORDER BY position DESC LIMIT 1`, sessionID).Scan(&latestID)
	if errors.Is(err, sql.ErrNoRows) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	return latestID == runID, nil
}

// ForkSession creates a new Topic session in the same Chat that inherits
// conversation context up to input.UpToRunID (or the latest settled run).
// Fast local native forks (Pi, Claude) run inline; subprocess RPC native forks
// (Codex, Antigravity, custom ACP) run asynchronously on App.Context() so
// topic creation returns immediately and is not cancelled by client reloads.
func (a *App) ForkSession(ctx context.Context, sourceSessionID string, input model.ForkSessionInput) (model.SessionView, error) {
	if sourceSessionID == "" {
		return model.SessionView{}, invalid("A source session ID is required")
	}

	var (
		sourceSession        model.Session
		chat                 model.Chat
		agent                model.Agent
		targetRun            model.Run
		hasTargetRun         bool
		selection            model.Selection
		providerConfig       model.Provider
		targetScope          model.Scope
		targetWCID           string
		targetWCName         string
		turnCount            int
		isTip                bool
		catalogForkKnown     bool
		catalogForkSupported bool
	)

	readTx, err := a.Store.ReadDB().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return model.SessionView{}, err
	}
	err = func() error {
		defer readTx.Rollback()
		var err error
		sourceSession, err = store.Get[model.Session](ctx, readTx, "SELECT data FROM sessions WHERE id=?", sourceSessionID)
		if err != nil {
			return err
		}
		chat, err = store.Get[model.Chat](ctx, readTx, "SELECT data FROM chats WHERE id=?", sourceSession.ChatID)
		if err != nil {
			return err
		}
		if err := a.checkDesktopChat(ctx, readTx, chat); err != nil {
			return err
		}
		agent, err = store.Get[model.Agent](ctx, readTx, "SELECT data FROM agents WHERE id=?", chat.AgentID)
		if err != nil {
			return err
		}
		if agent.Archived {
			return conflict("Agent is archived")
		}
		if input.UpToRunID != "" {
			targetRun, err = store.Get[model.Run](ctx, readTx, "SELECT data FROM runs WHERE id=? AND session_id=?", input.UpToRunID, sourceSession.ID)
			if err != nil {
				return err
			}
			if targetRun.Status != "completed" || targetRun.Superseded {
				return conflict("Only completed turns can be forked")
			}
			hasTargetRun = true
		} else {
			targetRun, err = store.Get[model.Run](ctx, readTx, `SELECT data FROM runs
WHERE session_id=? AND position IS NOT NULL AND status NOT IN ('queued','steering','steered','cancelled','starting','running','waiting_user','cancelling')
ORDER BY position DESC LIMIT 1`, sourceSession.ID)
			if errors.Is(err, sql.ErrNoRows) {
				if sourceSession.SourceRunID == "" &&
					sourceSession.HandoffFrom == nil &&
					(sourceSession.Opening == nil || strings.TrimSpace(sourceSession.Opening.Brief) == "") {
					return conflict("This conversation has no history to fork yet")
				}
			} else if err != nil {
				return err
			} else {
				hasTargetRun = true
			}
		}

		latest, err := isLatestSessionRun(ctx, readTx, sourceSession.ID, targetRun.ID)
		if err != nil {
			return err
		}
		isTip = latest && !a.hasActiveSession(sourceSession.ID)

		turnCount, err = store.CountInheritedTurns(ctx, readTx, sourceSession, targetRun.Sequence)
		if err != nil {
			return err
		}

		selection = sourceSession.Selection
		if selection.Provider == "" {
			selection, err = agentDefaultSelection(ctx, readTx, agent)
			if err != nil {
				return err
			}
		}
		if selection.Provider != "" {
			if cfg, pErr := store.Get[model.Provider](ctx, readTx, "SELECT data FROM providers WHERE id=?", selection.Provider); pErr == nil {
				providerConfig = cfg
			}
		}

		targetScope = cloneScope(sourceSession.Scope)
		targetWCID = sourceSession.WorkingCopyID
		targetWCName = sourceSession.WorkingCopyName
		if input.WorkingCopyID != "" {
			group, gErr := a.selectGroupForTarget(ctx, readTx, agent, sourceSession.ProjectID, input.WorkingCopyID)
			if gErr != nil {
				return gErr
			}
			targetScope = group.Scope
			targetWCID = group.ID
			targetWCName = group.Name
		}
		catalogForkKnown, catalogForkSupported = catalogSupportsFork(ctx, readTx, providerConfig, workspace.CWD(targetScope))
		return readTx.Commit()
	}()
	if err != nil {
		return model.SessionView{}, err
	}

	topicID := ID()
	targetAssets := filepath.Join(a.Store.Dir, "sessions", topicID)

	handoffMode := "handoff"
	var forkedNativeID string
	var forkedRuntime *model.SessionRuntime
	var scheduleAsyncFork bool
	var tipOnly bool
	nativeTurnID := ""
	if hasTargetRun && targetRun.NativeTurnID != nil {
		nativeTurnID = *targetRun.NativeTurnID
	}
	forkInput := provider.ForkInput{
		Provider:           providerConfig,
		Scope:              targetScope,
		Selection:          selection,
		SourceNativeID:     sourceSession.NativeID,
		SourceNativeTurnID: nativeTurnID,
		IsTip:              isTip,
		TargetAssets:       targetAssets,
	}
	eligibleProvider := sourceSession.NativeID != "" &&
		providerConfig.ID != "" &&
		providerConfig.Enabled &&
		(sourceSession.Selection.Provider == "" || sourceSession.Selection.Provider == providerConfig.ID)
	if eligibleProvider {
		mode := provider.NativeForkMode(providerConfig.Type, isTip, sourceSession.NativeID, nativeTurnID)
		if mode == provider.ForkModeAsync && catalogForkKnown && !catalogForkSupported {
			mode = provider.ForkModeNone
		}
		switch mode {
		case provider.ForkModeInline:
			forkRes, forkErr := provider.Fork(provider.WithStateDir(ctx, a.Store.Dir), forkInput)
			if forkErr == nil {
				if forkRes.NativeID != "" {
					forkedNativeID = forkRes.NativeID
					handoffMode = "native"
					if forkRes.PromptedAt {
						forkedRuntime = &model.SessionRuntime{PromptedAt: now()}
					}
				} else if forkRes.Deferred {
					handoffMode = "native"
				}
			} else if ctx.Err() != nil {
				_ = os.RemoveAll(targetAssets)
				return model.SessionView{}, ctx.Err()
			} else if !errors.Is(forkErr, provider.ErrForkUnsupported) {
				slog.Warn("native session fork failed; falling back to portable handoff",
					"session", sourceSession.ID, "provider", providerConfig.Type, "error", forkErr)
			}
		case provider.ForkModeAsync:
			handoffMode = "native"
			scheduleAsyncFork = true
			tipOnly = providerConfig.Type != "codex" || nativeTurnID == ""
		}
	}

	title := strings.TrimSpace(sourceSession.Title)
	if title == "" {
		title = strings.TrimSpace(chat.Title)
	}
	if title == "" && hasTargetRun {
		title = store.ChatTitle(targetRun)
	}

	session := model.Session{
		ID:              topicID,
		ChatID:          chat.ID,
		AgentID:         agent.ID,
		Kind:            "topic",
		Title:           title,
		ProjectID:       sourceSession.ProjectID,
		Scope:           targetScope,
		WorkingCopyID:   targetWCID,
		WorkingCopyName: targetWCName,
		NativeID:        forkedNativeID,
		Runtime:         forkedRuntime,
		Selection:       selection,
		CreatedAt:       now(),
		HandoffFrom: &model.SessionHandoff{
			SessionID:    sourceSession.ID,
			Kind:         sourceSession.Kind,
			UpToSequence: targetRun.Sequence,
			UpToRunID:    targetRun.ID,
			Mode:         handoffMode,
			TurnCount:    turnCount,
		},
	}

	err = a.Store.Write(ctx, func(tx *sql.Tx) error {
		curChat, err := store.Get[model.Chat](ctx, tx, "SELECT data FROM chats WHERE id=?", chat.ID)
		if err != nil {
			return err
		}
		if err := a.checkDesktopChat(ctx, tx, curChat); err != nil {
			return err
		}
		curAgent, err := store.Get[model.Agent](ctx, tx, "SELECT data FROM agents WHERE id=?", curChat.AgentID)
		if err != nil {
			return err
		}
		if curAgent.Archived {
			return conflict("Agent is archived")
		}
		if err := a.checkSessionScope(session); err != nil {
			return err
		}
		if scheduleAsyncFork && tipOnly {
			curSource, sErr := store.Get[model.Session](ctx, tx, "SELECT data FROM sessions WHERE id=?", sourceSession.ID)
			latest, lErr := isLatestSessionRun(ctx, tx, sourceSession.ID, targetRun.ID)
			if sErr != nil || lErr != nil || curSource.NativeID != sourceSession.NativeID || !latest {
				session.HandoffFrom.Mode = "handoff"
				scheduleAsyncFork = false
			}
		}
		if hasTargetRun {
			return store.InsertTopicFromRun(tx, session, targetRun)
		}
		return store.InsertTopic(tx, session, title)
	})
	if err != nil {
		_ = os.RemoveAll(targetAssets)
		return model.SessionView{}, err
	}
	if scheduleAsyncFork {
		a.startAsyncFork(topicID, sourceSession.ID, targetRun.ID, providerConfig.ID, tipOnly, forkInput)
	}
	return a.Store.SessionView(ctx, topicID)
}

func (a *App) startAsyncFork(topicID, sourceSessionID, upToRunID, providerID string, tipOnly bool, in provider.ForkInput) {
	a.mu.Lock()
	if a.closed || (tipOnly && a.hasActiveSessionLocked(sourceSessionID)) {
		a.mu.Unlock()
		a.downgradePendingFork(&pendingFork{topicID: topicID, providerID: providerID})
		return
	}
	forkCtx, cancel := context.WithCancel(a.ctx)
	pf := &pendingFork{
		topicID:         topicID,
		sourceSessionID: sourceSessionID,
		upToRunID:       upToRunID,
		providerID:      providerID,
		tipOnly:         tipOnly,
		cancel:          cancel,
		done:            make(chan struct{}),
	}
	if a.pendingForks == nil {
		a.pendingForks = map[string]*pendingFork{}
	}
	a.pendingForks[topicID] = pf
	a.wg.Add(1)
	a.mu.Unlock()
	go a.runPendingFork(forkCtx, pf, in)
}

func downgradeForkTx(tx *sql.Tx, cur model.Session) error {
	if cur.NativeID != "" || cur.HandoffFrom == nil || cur.HandoffFrom.Mode == "handoff" {
		return nil
	}
	if _, err := tx.Exec("UPDATE sessions SET data=json_set(data,'$.handoffFrom.mode','handoff') WHERE id=?", cur.ID); err != nil {
		return err
	}
	return store.Event(tx, model.Event{
		Type:      "session-runtime",
		AgentID:   cur.AgentID,
		ChatID:    cur.ChatID,
		SessionID: cur.ID,
	})
}

func (a *App) downgradePendingFork(pf *pendingFork) {
	if a.ctx.Err() != nil {
		return
	}
	writeCtx, cancel := context.WithTimeout(a.ctx, 10*time.Second)
	defer cancel()
	_ = a.Store.Write(writeCtx, func(tx *sql.Tx) error {
		cur, err := store.Get[model.Session](writeCtx, tx, "SELECT data FROM sessions WHERE id=?", pf.topicID)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}
			return err
		}
		if pf.providerID != "" && cur.Selection.Provider != "" && cur.Selection.Provider != pf.providerID {
			return nil
		}
		return downgradeForkTx(tx, cur)
	})
}

func (a *App) runPendingFork(forkCtx context.Context, pf *pendingFork, in provider.ForkInput) {
	defer a.wg.Done()
	defer func() {
		pf.cancel()
		a.mu.Lock()
		if a.pendingForks[pf.topicID] == pf {
			delete(a.pendingForks, pf.topicID)
		}
		a.mu.Unlock()
		close(pf.done)
	}()

	res, err := provider.Fork(provider.WithStateDir(forkCtx, a.Store.Dir), in)
	if a.ctx.Err() != nil {
		return
	}
	if pf.isInvalidated() {
		a.downgradePendingFork(pf)
		return
	}
	if err != nil {
		if !errors.Is(err, provider.ErrForkUnsupported) && forkCtx.Err() == nil {
			slog.Warn("native session fork failed; falling back to portable handoff",
				"session", pf.sourceSessionID, "topic", pf.topicID, "provider", in.Provider.Type, "error", err)
		}
		a.downgradePendingFork(pf)
		return
	}
	if res.NativeID == "" {
		a.downgradePendingFork(pf)
		return
	}
	if pf.tipOnly && a.hasActiveSession(pf.sourceSessionID) {
		a.downgradePendingFork(pf)
		return
	}

	writeCtx, cancelWrite := context.WithTimeout(a.ctx, 10*time.Second)
	defer cancelWrite()
	err = a.Store.Write(writeCtx, func(tx *sql.Tx) error {
		cur, err := store.Get[model.Session](writeCtx, tx, "SELECT data FROM sessions WHERE id=?", pf.topicID)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if cur.NativeID != "" || cur.HandoffFrom == nil || cur.HandoffFrom.Mode != "native" ||
			(cur.Selection.Provider != "" && cur.Selection.Provider != pf.providerID) {
			return nil
		}
		if pf.tipOnly {
			if pf.isInvalidated() {
				return downgradeForkTx(tx, cur)
			}
			src, sErr := store.Get[model.Session](writeCtx, tx, "SELECT data FROM sessions WHERE id=?", pf.sourceSessionID)
			latest, lErr := isLatestSessionRun(writeCtx, tx, pf.sourceSessionID, pf.upToRunID)
			if sErr != nil || lErr != nil || src.NativeID != in.SourceNativeID || !latest {
				return downgradeForkTx(tx, cur)
			}
		}
		if res.PromptedAt {
			rt := cloneSessionRuntime(cur.Runtime)
			rt.PromptedAt = now()
			if _, err := tx.Exec(
				"UPDATE sessions SET data=json_set(data,'$.nativeId',?,'$.runtime',json(?)) WHERE id=?",
				res.NativeID, store.JSON(rt), cur.ID,
			); err != nil {
				return err
			}
		} else {
			if _, err := tx.Exec("UPDATE sessions SET data=json_set(data,'$.nativeId',?) WHERE id=?", res.NativeID, cur.ID); err != nil {
				return err
			}
		}
		return store.Event(tx, model.Event{
			Type:      "session-runtime",
			AgentID:   cur.AgentID,
			ChatID:    cur.ChatID,
			SessionID: cur.ID,
		})
	})
	if err != nil && a.ctx.Err() == nil {
		slog.Warn("commit native session fork failed; falling back to portable handoff",
			"session", pf.sourceSessionID, "topic", pf.topicID, "provider", in.Provider.Type, "error", err)
		a.downgradePendingFork(pf)
	}
}

// tryNativeFork attempts to upgrade a fresh HandoffFrom session to a native
// provider fork on its first turn (awaiting any in-flight background native
// fork, handling Claude's deferred --fork-session, and recovering unbound
// native-mode forks after restart). Returns true when native fork succeeded
// and HistoryContext should be skipped.
func (e *execution) tryNativeFork(assets string, input *provider.Input) bool {
	e.mu.Lock()
	handoff := e.session.HandoffFrom
	nativeID := e.session.NativeID
	sessionID := e.session.ID
	chatID := e.session.ChatID
	scope := e.session.Scope
	selection := e.run.Selection
	cfg := e.provider
	e.mu.Unlock()

	if nativeID != "" || handoff == nil || handoff.SessionID == "" || handoff.Mode != "native" {
		return false
	}

	if pf := e.app.getPendingFork(sessionID); pf != nil {
		select {
		case <-pf.done:
		case <-e.ctx.Done():
			return false
		}
	}

	if cur, curErr := store.Get[model.Session](e.ctx, e.app.Store.ReadDB(), "SELECT data FROM sessions WHERE id=?", sessionID); curErr == nil {
		if cur.NativeID != "" && (cur.Selection.Provider == "" || cur.Selection.Provider == cfg.ID) {
			e.mu.Lock()
			e.session.NativeID = cur.NativeID
			if cur.Runtime != nil {
				e.session.Runtime = cur.Runtime
			}
			input.Session = e.session
			e.mu.Unlock()
			e.markRunNativeFork()
			return true
		}
		if cur.HandoffFrom == nil || cur.HandoffFrom.Mode != "native" {
			e.mu.Lock()
			e.session.HandoffFrom = cur.HandoffFrom
			e.mu.Unlock()
			return false
		}
	}

	var (
		sourceSession model.Session
		nativeTurnID  string
		isTip         bool
	)
	readTx, err := e.app.Store.ReadDB().BeginTx(e.ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return false
	}
	readErr := func() error {
		defer readTx.Rollback()
		var err error
		sourceSession, err = store.Get[model.Session](e.ctx, readTx, "SELECT data FROM sessions WHERE id=? AND chat_id=?", handoff.SessionID, chatID)
		if err != nil {
			return err
		}
		if handoff.UpToRunID != "" {
			if upTo, rErr := store.Get[model.Run](e.ctx, readTx, "SELECT data FROM runs WHERE id=? AND session_id=?", handoff.UpToRunID, sourceSession.ID); rErr == nil && upTo.NativeTurnID != nil {
				nativeTurnID = *upTo.NativeTurnID
			}
		}
		latest, err := isLatestSessionRun(e.ctx, readTx, sourceSession.ID, handoff.UpToRunID)
		if err != nil {
			return err
		}
		isTip = latest && !e.app.hasActiveSession(sourceSession.ID)
		return readTx.Commit()
	}()
	if readErr != nil || sourceSession.NativeID == "" || (sourceSession.Selection.Provider != "" && sourceSession.Selection.Provider != cfg.ID) {
		e.markHandoffMode(sessionID, "handoff")
		return false
	}

	res, err := provider.Fork(provider.WithStateDir(e.ctx, e.app.Store.Dir), provider.ForkInput{
		Provider:           cfg,
		Scope:              scope,
		Selection:          selection,
		SourceNativeID:     sourceSession.NativeID,
		SourceNativeTurnID: nativeTurnID,
		IsTip:              isTip,
		TargetAssets:       assets,
	})
	if err != nil {
		if !errors.Is(err, provider.ErrForkUnsupported) {
			slog.Warn("deferred native session fork failed; falling back to portable handoff",
				"session", sessionID, "source", sourceSession.ID, "provider", cfg.Type, "error", err)
		}
		e.markHandoffMode(sessionID, "handoff")
		return false
	}

	if res.Deferred {
		input.ForkSourceNativeID = sourceSession.NativeID
		e.markHandoffMode(sessionID, "native")
		e.markRunNativeFork()
		return true
	}
	if res.NativeID != "" {
		if err := e.Bind(res.NativeID); err != nil {
			e.markHandoffMode(sessionID, "handoff")
			return false
		}
		if res.PromptedAt {
			_ = e.UpdateRuntime(func(s *model.SessionRuntime) { s.PromptedAt = now() })
		}
		e.mu.Lock()
		input.Session = e.session
		e.mu.Unlock()
		e.markHandoffMode(sessionID, "native")
		e.markRunNativeFork()
		return true
	}
	e.markHandoffMode(sessionID, "handoff")
	return false
}

func (e *execution) markHandoffMode(sessionID, mode string) {
	e.mu.Lock()
	if e.session.HandoffFrom == nil || e.session.HandoffFrom.Mode == mode {
		e.mu.Unlock()
		return
	}
	e.session.HandoffFrom.Mode = mode
	e.mu.Unlock()
	_ = e.write(e.ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec("UPDATE sessions SET data=json_set(data,'$.handoffFrom.mode',?) WHERE id=?", mode, sessionID)
		return err
	})
}

func (e *execution) markRunNativeFork() {
	e.mu.Lock()
	e.run.Handoff = false
	e.dirty = true
	e.mu.Unlock()
	_ = e.flush()
}
