package app

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"lever/internal/model"
	"lever/internal/provider"
	"lever/internal/store"
	"lever/internal/workspace"
)

const (
	maxCreatedTopicsPerRun  = 10
	maxConcurrentAutoTopics = 3
	maxTopicTitleRunes      = 120
	maxTopicBriefBytes      = 32 << 10
	maxTopicRequestKeyBytes = 100
)

type TopicCreateItem struct {
	ChatID        string `json:"chatId,omitempty"`
	Title         string `json:"title"`
	Brief         string `json:"brief,omitempty"`
	RequestKey    string `json:"requestKey,omitempty"`
	CarryContext  bool   `json:"carryContext,omitempty"`
	AutoRun       bool   `json:"autoRun,omitempty"`
	WorkingCopyID string `json:"workingCopyId,omitempty"`
}

type TopicCreateResult struct {
	SessionID   string `json:"sessionId"`
	ChatID      string `json:"chatId"`
	Title       string `json:"title"`
	Created     bool   `json:"created"`
	AutoStarted bool   `json:"autoStarted,omitempty"`
	StartError  string `json:"startError,omitempty"`
}

type autoTopicDispatch struct {
	index     int
	chatID    string
	sessionID string
	brief     string
	selection model.Selection
	work      *topicWork
}

type ListTopicsCLIInput struct {
	ChatID string `json:"chatId,omitempty"`
	Limit  int    `json:"limit,omitempty"`
}

func normalizeTopicCreateItem(item TopicCreateItem) (TopicCreateItem, error) {
	item.ChatID = strings.TrimSpace(item.ChatID)
	item.Title = strings.TrimSpace(item.Title)
	item.Brief = strings.TrimSpace(item.Brief)
	item.RequestKey = strings.TrimSpace(item.RequestKey)
	item.WorkingCopyID = strings.TrimSpace(item.WorkingCopyID)
	if item.Title == "" || utf8.RuneCountInString(item.Title) > maxTopicTitleRunes || strings.ContainsAny(item.Title, "\r\n\x00") {
		return item, invalid(fmt.Sprintf("Enter a single-line title of up to %d characters", maxTopicTitleRunes))
	}
	if len(item.Brief) > maxTopicBriefBytes || strings.ContainsRune(item.Brief, 0) {
		return item, invalid("Enter a brief up to 32 KiB")
	}
	if len(item.RequestKey) > maxTopicRequestKeyBytes || strings.ContainsAny(item.RequestKey, "\r\n\x00") {
		return item, invalid(fmt.Sprintf("Use a request key up to %d bytes", maxTopicRequestKeyBytes))
	}
	if item.AutoRun && item.Brief == "" {
		return item, invalid("A non-empty brief is required when autoRun is enabled")
	}
	return item, nil
}

func (a *App) ListTopicsCLI(ctx context.Context, authHeader string, in ListTopicsCLIInput) ([]model.TopicSummary, error) {
	limit := in.Limit
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		return nil, invalid("limit must be between 1 and 100")
	}
	chatID := strings.TrimSpace(in.ChatID)
	if authHeader != "" {
		owner := a.activeExecutionByToken(authHeader)
		if owner == nil {
			return nil, &Error{Status: http.StatusUnauthorized, Message: "Invalid or expired execution capability"}
		}
		if chatID != "" {
			if !a.hasOperatorCLICrossTargetAccess(ctx, owner) {
				return nil, invalid("Cannot combine chatId with an execution capability")
			}
			if err := a.checkChatExists(ctx, chatID); err != nil {
				return nil, err
			}
		} else {
			isolated := a.isExecutionContextIsolated(ctx, owner)
			owner.mu.Lock()
			chatID = owner.run.ChatID
			owner.mu.Unlock()
			if isolated {
				return []model.TopicSummary{}, nil
			}
		}
	} else {
		if chatID == "" {
			return nil, invalid("A Chat ID is required")
		}
		if err := a.checkChatExists(ctx, chatID); err != nil {
			return nil, err
		}
	}
	topics, err := a.Store.ChatTopics(ctx, chatID, limit)
	if err != nil {
		return nil, err
	}
	if topics == nil {
		return []model.TopicSummary{}, nil
	}
	return topics, nil
}

func (a *App) CreateTopicsCLI(ctx context.Context, authHeader string, rawItems []TopicCreateItem) ([]TopicCreateResult, error) {
	if len(rawItems) == 0 {
		return nil, invalid("Provide at least one topic to create")
	}
	if len(rawItems) > maxCreatedTopicsPerRun {
		return nil, invalid(fmt.Sprintf("At most %d topics can be created at once", maxCreatedTopicsPerRun))
	}
	items := make([]TopicCreateItem, len(rawItems))
	for i, raw := range rawItems {
		norm, err := normalizeTopicCreateItem(raw)
		if err != nil {
			return nil, err
		}
		items[i] = norm
	}
	if authHeader != "" {
		hasExplicitChat := false
		for _, item := range items {
			if item.ChatID != "" {
				hasExplicitChat = true
				break
			}
		}
		if hasExplicitChat {
			if err := a.AuthorizeOperatorCLIWrite(ctx, authHeader, CLIAccessAction{
				Title:  "Create Lever topics",
				Detail: fmt.Sprintf("Create %d topic(s) in an explicit Chat", len(items)),
			}); err != nil {
				return nil, err
			}
			return a.createTopicsAsOperator(ctx, items)
		}
		return a.createTopicsFromExecution(ctx, authHeader, items)
	}
	return a.createTopicsAsOperator(ctx, items)
}

func (e *execution) canCreateTopicsLocked() bool {
	return !e.run.DisableWriteTools && !e.run.LocalDelegation && e.acceptsPermissionChanges() &&
		e.permissionChange == nil &&
		e.run.Selection.Permission != "read_only" &&
		!e.run.Quiet &&
		e.session.ParentRunID == "" &&
		e.session.DelegatedFrom == nil &&
		(e.session.Channel == nil || (e.session.Channel.BotID == "" && e.session.Channel.Command != "")) &&
		e.run.Channel == nil &&
		e.run.ChannelPrompt == ""
}

// Updates to an active Topic reuse its slot. A follow-up to an idle one
// needs a free slot just like a new background task.
func checkAutoTopicCapacity(ctx context.Context, tx *sql.Tx, chatID, updating string, count int) error {
	if count == 0 {
		return nil
	}
	var active int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(DISTINCT s.id) FROM sessions s
JOIN runs r ON r.session_id=s.id
WHERE s.chat_id=? AND s.kind='topic' AND s.id<>?
  AND coalesce(json_extract(s.data,'$.opening.autoCreated'), 0)=1
  AND r.status IN ('queued','starting','running','waiting_user','unknown','steering','cancelling')`, chatID, updating).Scan(&active); err != nil {
		return err
	}
	if active+count > maxConcurrentAutoTopics {
		return conflict(fmt.Sprintf("At most %d auto-running topics can run concurrently in a Chat", maxConcurrentAutoTopics))
	}
	return nil
}

// Model discovery may launch a runtime. Keep it outside the admission lock,
// and skip previously accepted requests even if their model is now offline.
func (a *App) checkBackgroundTopicModel(ctx context.Context, owner *execution, items []TopicCreateItem) error {
	target := owner.profile.BackgroundTopicModel
	if target == nil {
		return nil
	}
	owner.mu.Lock()
	allowed := owner.canCreateTopicsLocked()
	created := slices.Clone(owner.run.CreatedTopics)
	owner.mu.Unlock()
	if !allowed {
		return conflict("Topic creation requires an active interactive run with write or plan permissions")
	}
	checked := make(map[string]bool)
	for _, item := range items {
		if !item.AutoRun || checked[item.WorkingCopyID] || slices.ContainsFunc(created, func(c model.CreatedTopic) bool { return c.RequestKey == item.RequestKey }) {
			continue
		}
		scope := owner.session.Scope
		if item.WorkingCopyID != "" {
			agent := model.Agent{ID: owner.session.AgentID, Profile: owner.profile}
			group, err := a.selectGroupForTarget(ctx, a.Store.ReadDB(), agent, owner.session.ProjectID, item.WorkingCopyID)
			if err != nil {
				return err
			}
			scope = group.Scope
		}
		catalog, _, err := a.runtimeCatalog(ctx, target.Provider, workspace.CWD(scope), false)
		if err != nil {
			return fmt.Errorf("background Topic model %s unavailable: %w", target.Model, err)
		}
		if !provider.HasSelectableModel(catalog, target.Model) {
			return invalid("Background Topic model unavailable: " + target.Provider + " / " + target.Model)
		}
		checked[item.WorkingCopyID] = true
	}
	return nil
}

func backgroundTopicSelection(ctx context.Context, tx *sql.Tx, owner *execution, session model.Session) (model.Selection, error) {
	target := owner.profile.BackgroundTopicModel
	base := session.Selection
	if target == nil || (target.Provider == base.Provider && target.Model == base.Model) {
		return base, nil
	}
	// Reasoning effort and speed can be specific to the original model.
	sel := model.Selection{Provider: target.Provider, Model: target.Model}
	if target.Provider == base.Provider {
		sel.Permission = owner.run.Selection.Permission
		return sel, nil
	}
	limit, err := delegationPermissionLimit(ctx, tx, owner, owner.run.Selection.Permission)
	if err != nil {
		return sel, err
	}
	// This is the same Agent continuing work. Match the active conversation's
	// permission, even when the Profile default differs from that conversation.
	config, err := configuredProvider(ctx, tx, target.Provider)
	if err != nil {
		return sel, err
	}
	catalog, err := cachedCatalogForProvider(ctx, tx, config, session.Scope)
	if err != nil {
		return sel, err
	}
	permission, ok := provider.CapPermission(config, catalog, "", limit)
	if !ok {
		return sel, invalid("The background runtime has no permission mode within the current conversation's limit")
	}
	sel.Permission = permission
	return sel, nil
}

func (a *App) createTopicsFromExecution(ctx context.Context, authHeader string, items []TopicCreateItem) ([]TopicCreateResult, error) {
	owner := a.activeExecutionByToken(authHeader)
	if owner == nil {
		return nil, &Error{Status: http.StatusUnauthorized, Message: "Invalid or expired execution capability"}
	}
	digests := make([]string, len(items))
	for i, item := range items {
		if item.ChatID != "" {
			return nil, invalid("Cannot combine chatId with an execution capability")
		}
		if item.RequestKey == "" {
			return nil, invalid("A requestKey is required inside an active Lever execution")
		}
		digests[i] = hash(item)
	}
	if err := a.checkBackgroundTopicModel(ctx, owner, items); err != nil {
		return nil, err
	}

	a.mu.Lock()
	owner.mu.Lock()
	if a.closed || a.active[owner.run.ID] != owner || !owner.canCreateTopicsLocked() {
		owner.mu.Unlock()
		a.mu.Unlock()
		return nil, conflict("Topic creation requires an active interactive run with write or plan permissions")
	}

	existingByKey := make(map[string]model.CreatedTopic, len(owner.run.CreatedTopics))
	for _, prev := range owner.run.CreatedTopics {
		existingByKey[prev.RequestKey] = prev
	}
	batchHashByKey := make(map[string]string, len(items))
	newCount := 0
	newAutoCount := 0
	for i, item := range items {
		if prev, ok := existingByKey[item.RequestKey]; ok {
			if prev.InputHash != digests[i] {
				owner.mu.Unlock()
				a.mu.Unlock()
				return nil, conflict("This request key already belongs to a different Topic creation")
			}
			continue
		}
		if prevHash, ok := batchHashByKey[item.RequestKey]; ok {
			if prevHash != digests[i] {
				owner.mu.Unlock()
				a.mu.Unlock()
				return nil, conflict("This request key already belongs to a different Topic creation")
			}
			continue
		}
		batchHashByKey[item.RequestKey] = digests[i]
		newCount++
		if item.AutoRun {
			newAutoCount++
		}
	}
	if len(owner.run.CreatedTopics)+newCount > maxCreatedTopicsPerRun {
		owner.mu.Unlock()
		a.mu.Unlock()
		return nil, conflict(fmt.Sprintf("A single run can create at most %d topics", maxCreatedTopicsPerRun))
	}

	results := make([]TopicCreateResult, len(items))
	next := owner.run
	next.CreatedTopics = append([]model.CreatedTopic(nil), owner.run.CreatedTopics...)
	createdInBatch := make(map[string]model.CreatedTopic, newCount)
	var dispatches []autoTopicDispatch
	err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		chat, err := store.Get[model.Chat](ctx, tx, "SELECT data FROM chats WHERE id=?", owner.run.ChatID)
		if err != nil {
			return err
		}
		if err := a.checkDesktopChat(ctx, tx, chat); err != nil {
			return err
		}
		if err := checkAutoTopicCapacity(ctx, tx, chat.ID, "", newAutoCount); err != nil {
			return err
		}
		agent, err := store.Get[model.Agent](ctx, tx, "SELECT data FROM agents WHERE id=?", chat.AgentID)
		if err != nil {
			return err
		}
		if agent.Archived {
			return conflict("Agent is archived")
		}
		baseSelection := owner.session.Selection
		if baseSelection.Provider == "" {
			baseSelection, err = agentDefaultSelection(ctx, tx, agent)
			if err != nil {
				return err
			}
		}
		for i, item := range items {
			if prev, ok := existingByKey[item.RequestKey]; ok {
				results[i] = TopicCreateResult{SessionID: prev.SessionID, ChatID: prev.ChatID, Title: prev.Title}
				if item.AutoRun {
					if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM runs WHERE command_id=? AND session_id=?)", "auto-topic-"+prev.SessionID, prev.SessionID).Scan(&results[i].AutoStarted); err != nil {
						return err
					}
				}
				continue
			}
			if prev, ok := createdInBatch[item.RequestKey]; ok {
				results[i] = TopicCreateResult{SessionID: prev.SessionID, ChatID: prev.ChatID, Title: prev.Title, Created: false}
				continue
			}
			session := model.Session{
				ID:              ID(),
				ChatID:          chat.ID,
				AgentID:         agent.ID,
				Kind:            "topic",
				Title:           item.Title,
				ProjectID:       owner.session.ProjectID,
				Scope:           cloneScope(owner.session.Scope),
				WorkingCopyID:   owner.session.WorkingCopyID,
				WorkingCopyName: owner.session.WorkingCopyName,
				Selection:       baseSelection,
				CreatedAt:       now(),
				Opening: &model.TopicOpening{
					Brief:           item.Brief,
					OriginRunID:     owner.run.ID,
					OriginSessionID: owner.session.ID,
					OriginTopic:     owner.session.Kind == "topic",
					AutoCreated:     item.AutoRun,
				},
			}
			if item.CarryContext {
				session.HandoffFrom = &model.SessionHandoff{
					SessionID:    owner.session.ID,
					Kind:         owner.session.Kind,
					UpToSequence: owner.run.Sequence,
					UpToRunID:    owner.run.ID,
				}
			}
			if item.WorkingCopyID != "" {
				group, err := a.selectGroupForTarget(ctx, tx, agent, session.ProjectID, item.WorkingCopyID)
				if err != nil {
					return err
				}
				session.WorkingCopyID = group.ID
				session.WorkingCopyName = group.Name
				session.Scope = group.Scope
			}
			if err := a.checkSessionScope(session); err != nil {
				return err
			}
			if item.AutoRun {
				session.Selection, err = backgroundTopicSelection(ctx, tx, owner, session)
				if err != nil {
					return err
				}
			}
			if err := store.InsertTopic(tx, session, item.Brief); err != nil {
				return err
			}
			receipt := model.CreatedTopic{
				SessionID:  session.ID,
				ChatID:     session.ChatID,
				Title:      session.Title,
				RequestKey: item.RequestKey,
				InputHash:  digests[i],
			}
			createdInBatch[item.RequestKey] = receipt
			next.CreatedTopics = append(next.CreatedTopics, receipt)
			results[i] = TopicCreateResult{SessionID: session.ID, ChatID: session.ChatID, Title: session.Title, Created: true}
			if item.AutoRun {
				dispatch := autoTopicDispatch{index: i, chatID: session.ChatID, sessionID: session.ID, brief: item.Brief, selection: session.Selection}
				if owner.mainAgent {
					dispatch.work = &topicWork{key: "topic:" + session.ID, delegation: model.Delegation{
						ID: session.ID, ParentSessionID: owner.session.ID, ParentRunID: owner.run.ID,
						AgentID: agent.ID, AgentName: agent.Name, ChatID: chat.ID, SessionID: session.ID,
						WorkingCopyID: session.WorkingCopyID, WorkingCopyName: session.WorkingCopyName, AutoWake: true,
					}}
				}
				dispatches = append(dispatches, dispatch)
			}
		}
		if newCount == 0 {
			return nil
		}
		return owner.saveRunSnapshotTx(tx, &next)
	})
	if err != nil {
		owner.dirty = true
		owner.mu.Unlock()
		a.mu.Unlock()
		return nil, err
	}
	owner.run.CreatedTopics, owner.run.Items = next.CreatedTopics, next.Items
	owner.syncCheckpointsLocked(time.Now())
	owner.mu.Unlock()
	defer a.mu.Unlock()

	// Hold the app lock through acceptance, so parallel creates observe the
	// running slots and the parent cannot finish before the links are saved.
	for _, d := range dispatches {
		origin := sendOrigin{}
		if d.work != nil {
			origin = sendOrigin{
				parentRunID:     d.work.delegation.ParentRunID,
				localDelegation: true,
				autoWakeReceipt: d.work.delegation.AutoWake,
				topicWork:       d.work,
			}
		}
		_, err := a.sendLocked(ctx, model.SendInput{
			CommandID: "auto-topic-" + d.sessionID,
			ChatID:    d.chatID,
			SessionID: d.sessionID,
			Operation: "reply",
			Text:      d.brief,
			Selection: &d.selection,
		}, origin)
		for i := range results {
			if results[i].SessionID == d.sessionID {
				results[i].AutoStarted = err == nil
				if err != nil {
					results[i].StartError = err.Error()
				}
			}
		}
	}
	return results, nil
}

func (a *App) createTopicsAsOperator(ctx context.Context, items []TopicCreateItem) ([]TopicCreateResult, error) {
	for _, item := range items {
		if item.ChatID == "" {
			return nil, invalid("A Chat ID is required")
		}
	}
	results := make([]TopicCreateResult, len(items))
	var dispatches []autoTopicDispatch
	err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		for i, item := range items {
			chat, err := store.Get[model.Chat](ctx, tx, "SELECT data FROM chats WHERE id=?", item.ChatID)
			if err != nil {
				return err
			}
			if err := a.checkDesktopChat(ctx, tx, chat); err != nil {
				return err
			}
			agent, err := store.Get[model.Agent](ctx, tx, "SELECT data FROM agents WHERE id=?", chat.AgentID)
			if err != nil {
				return err
			}
			if agent.Archived {
				return conflict("Agent is archived")
			}
			defaultSel, err := agentDefaultSelection(ctx, tx, agent)
			if err != nil {
				return err
			}
			session := model.Session{
				ID:        ID(),
				ChatID:    chat.ID,
				AgentID:   agent.ID,
				Kind:      "topic",
				Title:     item.Title,
				ProjectID: agent.Profile.ProjectID,
				Scope:     cloneScope(agent.Profile.Scope),
				Selection: defaultSel,
				CreatedAt: now(),
			}
			if item.Brief != "" {
				session.Opening = &model.TopicOpening{Brief: item.Brief, AutoCreated: item.AutoRun}
			}
			if main, mainErr := store.Get[model.Session](ctx, tx, "SELECT data FROM sessions WHERE chat_id=? AND kind='main'", chat.ID); mainErr == nil {
				session.ProjectID = main.ProjectID
				session.Scope = cloneScope(main.Scope)
				session.WorkingCopyID = main.WorkingCopyID
				session.WorkingCopyName = main.WorkingCopyName
				if main.Selection.Provider != "" {
					session.Selection = main.Selection
				}
				if item.CarryContext {
					var upTo int64
					var upToRunID string
					qErr := tx.QueryRowContext(ctx, `SELECT id, position FROM runs
WHERE session_id=? AND position IS NOT NULL AND status NOT IN ('queued','steering','steered','cancelled','starting','running','waiting_user','cancelling')
ORDER BY position DESC LIMIT 1`, main.ID).Scan(&upToRunID, &upTo)
					if qErr == nil {
						session.HandoffFrom = &model.SessionHandoff{
							SessionID:    main.ID,
							Kind:         main.Kind,
							UpToSequence: upTo,
							UpToRunID:    upToRunID,
						}
					} else if !errors.Is(qErr, sql.ErrNoRows) {
						return qErr
					}
				}
			} else if !errors.Is(mainErr, sql.ErrNoRows) {
				return mainErr
			}
			if item.WorkingCopyID != "" {
				group, err := a.selectGroupForTarget(ctx, tx, agent, session.ProjectID, item.WorkingCopyID)
				if err != nil {
					return err
				}
				session.WorkingCopyID = group.ID
				session.WorkingCopyName = group.Name
				session.Scope = group.Scope
			}
			if err := a.checkSessionScope(session); err != nil {
				return err
			}
			if err := store.InsertTopic(tx, session, item.Brief); err != nil {
				return err
			}
			results[i] = TopicCreateResult{SessionID: session.ID, ChatID: session.ChatID, Title: session.Title, Created: true}
			if item.AutoRun {
				dispatches = append(dispatches, autoTopicDispatch{
					index:     i,
					chatID:    session.ChatID,
					sessionID: session.ID,
					brief:     item.Brief,
					selection: session.Selection,
				})
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	for _, d := range dispatches {
		sel := d.selection
		if _, err := a.Send(ctx, model.SendInput{
			CommandID: "auto-topic-" + d.sessionID,
			ChatID:    d.chatID,
			SessionID: d.sessionID,
			Operation: "reply",
			Text:      d.brief,
			Selection: &sel,
		}); err == nil {
			results[d.index].AutoStarted = true
		}
	}
	return results, nil
}

func (a *App) CreateTopicFromRun(ctx context.Context, chatID, sourceRunID string) (model.SessionView, error) {
	if sourceRunID == "" {
		return model.SessionView{}, invalid("Choose a message to start the Topic")
	}
	var topicID string
	err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		err := tx.QueryRowContext(ctx, `SELECT id FROM sessions
WHERE chat_id=? AND kind='topic' AND json_extract(data,'$.sourceRunId')=?`, chatID, sourceRunID).Scan(&topicID)
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		source, err := store.Get[model.Run](ctx, tx, `SELECT r.data FROM runs r JOIN sessions s ON s.id=r.session_id
WHERE r.id=? AND r.chat_id=? AND s.kind='main'`, sourceRunID, chatID)
		if err != nil {
			return err
		}
		if source.Status != "completed" || source.Superseded {
			return conflict("Only completed turns in the current Chat history can start a Topic")
		}
		chat, err := store.Get[model.Chat](ctx, tx, "SELECT data FROM chats WHERE id=?", chatID)
		if err != nil {
			return err
		}
		if err := a.checkDesktopChat(ctx, tx, chat); err != nil {
			return err
		}
		agent, err := store.Get[model.Agent](ctx, tx, "SELECT data FROM agents WHERE id=?", chat.AgentID)
		if err != nil {
			return err
		}
		if agent.Archived {
			return conflict("Agent is archived")
		}
		main, err := store.Get[model.Session](ctx, tx, "SELECT data FROM sessions WHERE id=?", source.SessionID)
		if err != nil {
			return err
		}
		topicID = ID()
		defaultSel, err := agentDefaultSelection(ctx, tx, agent)
		if err != nil {
			return err
		}
		session := model.Session{
			ID: topicID, ChatID: chat.ID, AgentID: agent.ID, Kind: "topic", CreatedAt: now(),
			Title: store.ChatTitle(source), SourceRunID: source.ID, ProjectID: main.ProjectID, Scope: main.Scope,
			WorkingCopyID: main.WorkingCopyID, WorkingCopyName: main.WorkingCopyName,
			Selection: defaultSel,
		}
		return store.InsertTopicFromRun(tx, session, source)
	})
	if err != nil {
		return model.SessionView{}, err
	}
	return a.Store.SessionView(ctx, topicID)
}
