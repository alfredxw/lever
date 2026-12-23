package app

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"lever/internal/model"
	"lever/internal/provider"
	"lever/internal/store"
)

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
// It attempts native provider forking first and falls back transparently to
// Lever's portable HandoffFrom transcript when native fork is unavailable.
func (a *App) ForkSession(ctx context.Context, sourceSessionID string, input model.ForkSessionInput) (model.SessionView, error) {
	if sourceSessionID == "" {
		return model.SessionView{}, invalid("A source session ID is required")
	}

	var (
		sourceSession  model.Session
		chat           model.Chat
		agent          model.Agent
		targetRun      model.Run
		hasTargetRun   bool
		selection      model.Selection
		providerConfig model.Provider
		targetScope    model.Scope
		targetWCID     string
		targetWCName   string
		turnCount      int
		isTip          bool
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
	if sourceSession.NativeID != "" && providerConfig.ID != "" && providerConfig.Enabled &&
		(sourceSession.Selection.Provider == "" || sourceSession.Selection.Provider == providerConfig.ID) {
		nativeTurnID := ""
		if hasTargetRun && targetRun.NativeTurnID != nil {
			nativeTurnID = *targetRun.NativeTurnID
		}
		forkRes, forkErr := provider.Fork(provider.WithStateDir(ctx, a.Store.Dir), provider.ForkInput{
			Provider:           providerConfig,
			Scope:              targetScope,
			Selection:          selection,
			SourceNativeID:     sourceSession.NativeID,
			SourceNativeTurnID: nativeTurnID,
			IsTip:              isTip,
			TargetAssets:       targetAssets,
		})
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
		} else if !errors.Is(forkErr, provider.ErrForkUnsupported) {
			slog.Warn("native session fork failed; falling back to portable handoff",
				"session", sourceSession.ID, "provider", providerConfig.Type, "error", forkErr)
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
		if hasTargetRun {
			return store.InsertTopicFromRun(tx, session, targetRun)
		}
		return store.InsertTopic(tx, session, title)
	})
	if err != nil {
		_ = os.RemoveAll(targetAssets)
		return model.SessionView{}, err
	}
	return a.Store.SessionView(ctx, topicID)
}

// tryNativeFork attempts to upgrade a fresh HandoffFrom session to a native
// provider fork on its first turn (used for Claude's deferred --fork-session
// and for /side topics created directly via Send). Returns true when native
// fork succeeded and HistoryContext should be skipped.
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
