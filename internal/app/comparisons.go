package app

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"

	"lever/internal/analytics"
	"lever/internal/model"
	"lever/internal/store"
	"lever/internal/workspace"
)

type preparedComparisonSlot struct {
	owner     worktreeOwner
	group     model.DirectoryGroup
	checkouts []model.CopyCheckout
	sessionID string
	runID     string
}

func normalizeComparisonContenders(input model.ComparisonInput) ([]model.ComparisonContender, string, error) {
	mode := strings.ToLower(strings.TrimSpace(input.Mode))
	if mode == "" {
		mode = model.ComparisonModeChat
	}
	if mode != model.ComparisonModeChat && mode != model.ComparisonModeWorktree {
		return nil, "", invalid("Comparison mode must be chat or worktree")
	}
	maxSlots := model.MaxComparisonAgents
	if mode == model.ComparisonModeWorktree {
		maxSlots = model.MaxIsolatedComparisonContenders
	}

	if len(input.Contenders) > 0 {
		if len(input.Contenders) < 2 || len(input.Contenders) > maxSlots {
			return nil, "", invalid(fmt.Sprintf("Choose between 2 and %d contenders to compare", maxSlots))
		}
		out := make([]model.ComparisonContender, len(input.Contenders))
		for i, c := range input.Contenders {
			if strings.TrimSpace(c.AgentID) == "" {
				return nil, "", invalid("Choose an Agent for each comparison contender")
			}
			if strings.TrimSpace(c.Selection.Provider) == "" {
				return nil, "", invalid("Choose a runtime for each comparison contender")
			}
			out[i] = c
		}
		return out, mode, nil
	}

	if len(input.AgentIDs) < 2 || len(input.AgentIDs) > maxSlots {
		return nil, "", invalid(fmt.Sprintf("Choose between 2 and %d Agents to compare", maxSlots))
	}
	seen := map[string]bool{}
	for _, id := range input.AgentIDs {
		if id == "" || seen[id] {
			return nil, "", invalid("Choose distinct Agents to compare")
		}
		seen[id] = true
		if input.Selections != nil && input.Selections[id].Provider == "" {
			return nil, "", invalid("Choose a runtime for each comparison Agent")
		}
	}
	if input.Selections != nil && len(input.Selections) != len(input.AgentIDs) {
		return nil, "", invalid("Runtime selections must belong to the comparison Agents")
	}
	out := make([]model.ComparisonContender, len(input.AgentIDs))
	for i, id := range input.AgentIDs {
		out[i] = model.ComparisonContender{
			AgentID:   id,
			Selection: input.Selections[id],
		}
	}
	return out, mode, nil
}

func comparisonSlotLabel(index int, sel model.ComparisonSelection, agentName string) string {
	label := strings.TrimSpace(sel.ModelName)
	if label == "" || strings.EqualFold(label, "default") {
		label = strings.TrimSpace(sel.Model)
	}
	if label == "" || strings.EqualFold(label, "default") {
		label = strings.TrimSpace(sel.Provider)
	}
	if label == "" {
		label = strings.TrimSpace(agentName)
	}
	if label == "" {
		label = fmt.Sprintf("slot-%d", index+1)
	}
	return truncateRunes(fmt.Sprintf("Compare #%d · %s", index+1, label), 100)
}

func (a *App) SendComparison(ctx context.Context, input model.ComparisonInput) (model.Comparison, error) {
	var comparison model.Comparison
	if err := validateMessage(input.CommandID, input.Text, input.AttachmentIDs, input.References, input.Quote); err != nil {
		return comparison, err
	}
	if (input.ChatID == "") == (input.AgentID == "") {
		return comparison, invalid("Choose a Chat or the Agent for a new Chat")
	}
	contenders, mode, err := normalizeComparisonContenders(input)
	if err != nil {
		return comparison, err
	}

	// Pre-inspect Git repositories outside a.mu.Lock() for isolated worktree mode.
	var (
		wtOwner      worktreeOwner
		wtBaseScope  model.Scope
		wtBaseRepos  []model.CheckoutOptions
		wtBaseCommit map[string]string
		wtDataDir    string
	)
	if mode == model.ComparisonModeWorktree {
		wtOwner, wtBaseScope, wtBaseRepos, wtBaseCommit, wtDataDir, err = a.inspectComparisonWorktreeBase(ctx, input.ChatID, input.AgentID)
		if err != nil {
			return comparison, err
		}
	}

	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return comparison, conflict("Backend is shutting down")
	}
	digest := hash(input)
	fresh := false
	var preparedSlots []preparedComparisonSlot
	noteErr := a.validateNoteReferences(ctx, input.References)
	err = a.Store.Write(ctx, func(tx *sql.Tx) error {
		var savedID, savedDigest string
		err := tx.QueryRowContext(ctx, "SELECT id,input_hash FROM comparisons WHERE command_id=?", input.CommandID).Scan(&savedID, &savedDigest)
		if err == nil {
			if savedDigest != digest {
				return errCommandConflict
			}
			comparison, err = store.Get[model.Comparison](ctx, tx, "SELECT data FROM comparisons WHERE id=?", savedID)
			return err
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if noteErr != nil {
			return noteErr
		}

		var chat model.Chat
		creatingChat := false
		if input.ChatID != "" {
			chat, err = store.Get[model.Chat](ctx, tx, "SELECT data FROM chats WHERE id=?", input.ChatID)
			if err != nil {
				return err
			}
		} else {
			chat, err = canonicalAgentMainChat(ctx, tx, input.AgentID)
			if err != nil {
				return err
			}
			if chat.ID == "" {
				chat = model.Chat{ID: ID(), AgentID: input.AgentID, Title: "New chat", Source: "user", CreatedAt: now()}
				creatingChat = true
			}
		}
		if err := a.checkDesktopChat(ctx, tx, chat); err != nil {
			return err
		}
		owner, err := store.Get[model.Agent](ctx, tx, "SELECT data FROM agents WHERE id=?", chat.AgentID)
		if err != nil {
			return err
		}
		if owner.Archived {
			return conflict("Agent is archived")
		}
		sourceSession := model.Session{ProjectID: owner.Profile.ProjectID, Scope: owner.Profile.Scope}
		if (input.SharedScope || mode == model.ComparisonModeWorktree) && !creatingChat {
			main, err := store.Get[model.Session](ctx, tx, "SELECT data FROM sessions WHERE chat_id=? AND kind='main'", chat.ID)
			if err == nil {
				sourceSession = main
			} else if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
		}
		if mode == model.ComparisonModeWorktree {
			if wtBaseScope.PrimaryRootID != sourceSession.Scope.PrimaryRootID || !slices.Equal(wtBaseScope.Roots, sourceSession.Scope.Roots) {
				return conflict("The workspace Scope changed; retry sending the comparison")
			}
		}

		chat.UpdatedAt = now()
		if creatingChat {
			if _, err := tx.Exec("INSERT INTO chats(id,agent_id,data) VALUES(?,?,?)", chat.ID, chat.AgentID, store.JSON(chat)); err != nil {
				return err
			}
		}
		quote, err := resolveQuote(ctx, tx, input.Quote, nil)
		if err != nil {
			return err
		}
		if quote != nil && len(input.Text)+len(quote.Text) > 1<<20 {
			return invalid("Reply and quoted message must total at most 1 MiB")
		}
		files, err := a.messageAttachments(ctx, tx, chat.ID, chat.AgentID, input.AttachmentIDs)
		if err != nil {
			return err
		}

		comparison = model.Comparison{
			ID:     ID(),
			ChatID: chat.ID,
			Mode:   mode,
		}
		if mode == model.ComparisonModeWorktree {
			comparison.BaseCommits = wtBaseCommit
		}
		for slotIdx, contender := range contenders {
			agent, err := store.Get[model.Agent](ctx, tx, "SELECT data FROM agents WHERE id=?", contender.AgentID)
			if err != nil {
				return err
			}
			if agent.Archived {
				return conflict(agent.Name + " is archived")
			}
			var slotWorktree *preparedComparisonSlot
			var isolatedScope model.Scope
			if mode == model.ComparisonModeWorktree {
				groupID := ID()
				groupName := comparisonSlotLabel(slotIdx, contender.Selection, agent.Name)
				group := model.DirectoryGroup{
					ID:           groupID,
					Name:         groupName,
					ComparisonID: comparison.ID,
				}
				if wtOwner.project {
					group.ProjectID = wtOwner.id
				} else {
					group.AgentID = wtOwner.id
				}
				checkouts := make([]model.CopyCheckout, 0, len(wtBaseRepos))
				for repoIdx, repo := range wtBaseRepos {
					repoSlot := repoIdx + 1
					baseSHA := wtBaseCommit[repo.GitDir]
					branchName := workspace.ManagedWorktreeBranch(
						fmt.Sprintf("cmp-%d-%s", slotIdx+1, contender.Selection.Provider),
						groupID,
						repoSlot,
					)
					wtPath := filepath.Join(wtDataDir, "worktrees", groupID, fmt.Sprintf("%d-%s", repoSlot, filepath.Base(repo.Source)))
					if workspace.Contains(repo.Source, wtPath) {
						return invalid("The Lever data directory must be outside the repository to create comparison worktrees")
					}
					checkout := model.CopyCheckout{
						ID:     ID(),
						Source: repo.Source,
						GitDir: repo.GitDir,
						Path:   wtPath,
						Branch: branchName,
						Base:   baseSHA,
						Name:   groupName,
						Ready:  false,
					}
					saved, err := reserveCheckoutForOwner(ctx, tx, wtOwner, checkout)
					if err != nil {
						return err
					}
					checkouts = append(checkouts, saved)
					group.WorktreeIDs = append(group.WorktreeIDs, saved.ID)
				}
				isolatedScope, err = resolveGroupScope(wtBaseScope, wtBaseRepos, checkouts)
				if err != nil {
					return err
				}
				if err := saveGroupForOwner(ctx, tx, wtOwner, group); err != nil {
					return err
				}
				slotWorktree = &preparedComparisonSlot{
					owner:     wtOwner,
					group:     group,
					checkouts: checkouts,
				}
			}

			run, err := a.addComparisonTopic(ctx, tx, comparison.ID, slotIdx, mode, chat, sourceSession, owner.Profile, agent, contender.Selection, isolatedScope, slotWorktree, input, files, quote)
			if err != nil {
				var e *Error
				if errors.As(err, &e) {
					return &Error{e.Status, fmt.Sprintf("%s: %s", agent.Name, e.Message)}
				}
				return err
			}
			if slotWorktree != nil {
				slotWorktree.sessionID = run.SessionID
				slotWorktree.runID = run.ID
				preparedSlots = append(preparedSlots, *slotWorktree)
			}
			comparison.SessionIDs = append(comparison.SessionIDs, run.SessionID)
			if comparison.Sequence == 0 {
				comparison.Sequence = run.Sequence
				comparison.Message = *run.UserMessage()
				comparison.Message.References = input.References
				if err := store.SeedChatTitle(tx, &chat, run, model.Run{}); err != nil {
					return err
				}
			}
		}
		if _, err := tx.Exec("INSERT INTO comparisons(id,chat_id,position,command_id,input_hash,data) VALUES(?,?,?,?,?,?)", comparison.ID, chat.ID, comparison.Sequence, input.CommandID, digest, store.JSON(comparison)); err != nil {
			return err
		}
		if _, err := tx.Exec("UPDATE chats SET data=? WHERE id=?", store.JSON(chat), chat.ID); err != nil {
			return err
		}
		if mode == model.ComparisonModeWorktree {
			if err := emitWorktreesEvent(tx); err != nil {
				return err
			}
		}
		fresh = true
		return store.Event(tx, model.Event{Type: "comparison", ChatID: chat.ID})
	})
	if err != nil {
		a.mu.Unlock()
		return model.Comparison{}, err
	}
	if fresh {
		a.analytics.ActionCompleted(analytics.ActionComparisonStarted)
		if mode == model.ComparisonModeWorktree {
			a.launchComparisonWorktreePrepLocked(comparison.ID, comparison.ChatID, preparedSlots)
			a.mu.Unlock()
			return comparison, nil
		}
		for _, sessionID := range comparison.SessionIDs {
			if err := a.advanceQueueLocked(sessionID); err != nil {
				slog.Error("start accepted comparison Topic", "session", sessionID, "error", err)
				if err := a.pauseQueueLocked(a.ctx, sessionID); err != nil {
					slog.Error("pause comparison Topic queue", "session", sessionID, "error", err)
				}
			}
		}
	}
	a.mu.Unlock()
	return comparison, nil
}

func (a *App) addComparisonTopic(
	ctx context.Context,
	tx *sql.Tx,
	comparisonID string,
	slotIdx int,
	mode string,
	source model.Chat,
	sourceSession model.Session,
	ownerProfile model.Profile,
	agent model.Agent,
	choice model.ComparisonSelection,
	isolatedScope model.Scope,
	slotWorktree *preparedComparisonSlot,
	input model.ComparisonInput,
	files []model.Attachment,
	quote *model.MessageQuote,
) (model.Run, error) {
	var run model.Run
	profile := agent.Profile
	isolated := mode == model.ComparisonModeWorktree && slotWorktree != nil
	session := model.Session{
		ID:        ID(),
		ChatID:    source.ID,
		AgentID:   agent.ID,
		Kind:      "topic",
		Source:    "comparison",
		ProjectID: profile.ProjectID,
		Scope:     profile.Scope,
		CreatedAt: source.UpdatedAt,
		Comparison: &model.ComparisonOrigin{
			ID:        comparisonID,
			ChatID:    source.ID,
			ModelName: choice.ModelName,
			SlotIndex: slotIdx,
			Isolated:  isolated,
		},
	}
	if isolated {
		session.ProjectID = sourceSession.ProjectID
		session.Scope = isolatedScope
		session.WorkingCopyID = slotWorktree.group.ID
		session.WorkingCopyName = slotWorktree.group.Name
	} else if input.SharedScope {
		session.ProjectID = sourceSession.ProjectID
		session.Scope = sourceSession.Scope
		session.WorkingCopyID = sourceSession.WorkingCopyID
		session.WorkingCopyName = sourceSession.WorkingCopyName
	}
	// Resolve selection against the base scope while isolated worktree directories are not yet created.
	selectionScope := session.Scope
	if isolated {
		selectionScope = sourceSession.Scope
	}
	selection, config, err := resolveSelection(ctx, tx, choice.Selection, profileRuntimeSelection(profile), profile.Permission, selectionScope, "")
	if err != nil {
		return run, err
	}
	session.Selection = selection
	if isolated {
		if err := a.checkRemoval(session.Scope); err != nil {
			return run, err
		}
	} else {
		if err := a.checkSessionScope(session); err != nil {
			return run, err
		}
	}
	refSession := session
	if isolated {
		refSession.Scope = sourceSession.Scope
	}
	if err := a.validateReferences(ctx, tx, input.References, refSession, agent, config); err != nil {
		return run, err
	}
	refs, err := a.prepareSkillReferences(ctx, tx, input.References, ownerProfile, sourceSession.Scope, config, true)
	if err != nil {
		return run, err
	}
	if err := validateSkillReferences(refs, profile.DisabledSkills); err != nil {
		return run, err
	}
	createCanonical := false
	if agent.ID != source.AgentID {
		canonical, cErr := canonicalAgentMainChat(ctx, tx, agent.ID)
		if cErr != nil {
			return run, cErr
		}
		if canonical.ID != "" {
			session.ChatID = canonical.ID
		} else {
			session.ChatID = ID()
			createCanonical = true
		}
	}
	run = model.Run{
		ID:           ID(),
		SessionID:    session.ID,
		ChatID:       session.ChatID,
		AgentID:      agent.ID,
		ComparisonID: comparisonID,
		Input:        input.Text,
		Selection:    selection,
		Attachments:  files,
		References:   refs,
		Quote:        quote,
		Status:       "queued",
		Items:        []model.Item{},
		Operation:    "topic",
		CreatedAt:    session.CreatedAt,
	}
	if createCanonical {
		chat := model.Chat{ID: session.ChatID, AgentID: agent.ID, Title: "New chat", Source: "user", CreatedAt: session.CreatedAt, UpdatedAt: session.CreatedAt}
		if _, err := tx.Exec("INSERT INTO chats(id,agent_id,data) VALUES(?,?,?)", chat.ID, agent.ID, store.JSON(chat)); err != nil {
			return run, err
		}
	}
	if _, err := tx.Exec("INSERT INTO sessions(id,chat_id,kind,data) VALUES(?,?,?,?)", session.ID, session.ChatID, session.Kind, store.JSON(session)); err != nil {
		return run, err
	}
	if err := store.InsertRun(tx, &run, run.ID, hash(run)); err != nil {
		return run, err
	}
	return run, linkRunAttachments(tx, run)
}
