package app

import (
	"context"
	"os"
	"sort"
	"strings"
	"time"

	"lever/internal/model"
)

// RemoteHostSummaryInput passes already-cached remote peer state from the remote
// host manager into AttentionSummary without triggering any additional network
// requests to peers.
type RemoteHostSummaryInput struct {
	HostID           string
	Name             string
	Online           bool
	CanControl       bool
	LastSyncedAt     string
	LastSeenAt       string
	DisconnectStage  string
	DisconnectReason string
	Agents           []model.Agent
	Chats            []model.Chat
	Conversations    []model.Conversation
	Runs             []model.Run
	Requests         []model.Request
}

func isActiveAttentionRunStatus(status string) bool {
	switch status {
	case "starting", "running", "waiting_user", "cancelling", "unknown":
		return true
	default:
		return false
	}
}

func attentionConvTitle(conv *model.Conversation, chat *model.Chat, fallback string) string {
	if conv != nil {
		if t := strings.TrimSpace(conv.Title); t != "" {
			return t
		}
	}
	if chat != nil {
		if t := strings.TrimSpace(chat.Title); t != "" {
			return t
		}
	}
	if conv != nil {
		if p := strings.TrimSpace(conv.Preview); p != "" {
			return p
		}
	}
	return fallback
}

// AttentionSummary returns a unified, lightweight cross-host summary of pending
// attention items, running tasks, and offline host statuses using local SQLite
// plus already-cached remote node views (never triggering extra multi-host polling).
func (a *App) AttentionSummary(ctx context.Context, remotes []RemoteHostSummaryInput) (model.AttentionSummary, error) {
	local, err := a.OverviewLazy(ctx, true)
	if err != nil {
		return model.AttentionSummary{}, err
	}
	localName, _ := os.Hostname()
	if strings.TrimSpace(localName) == "" {
		localName = "Local"
	}
	nowTime := time.Now().UTC()
	nowMs := nowTime.UnixMilli()
	deadlineSoonMs := (24 * time.Hour).Milliseconds()

	summary := model.AttentionSummary{
		UpdatedAt:    nowTime.Format(time.RFC3339),
		OfflineHosts: []model.AttentionOfflineHost{},
		Pending:      []model.AttentionSummaryItem{},
		Running:      []model.AttentionRunningItem{},
	}

	agentByID := make(map[string]model.Agent, len(local.Agents))
	for _, ag := range local.Agents {
		agentByID[ag.ID] = ag
	}
	chatByID := make(map[string]model.Chat, len(local.Chats))
	for _, ch := range local.Chats {
		chatByID[ch.ID] = ch
	}
	convByID := make(map[string]model.Conversation, len(local.Conversations))
	for _, cv := range local.Conversations {
		convByID[cv.ID] = cv
	}
	runByID := make(map[string]model.Run, len(local.Runs))
	for _, rn := range local.Runs {
		runByID[rn.ID] = rn
	}

	pendingRunIDs := make(map[string]struct{})
	// 1. Local pending agent requests (approvals / questions).
	for _, req := range local.Requests {
		if req.Status != "pending" {
			continue
		}
		pendingRunIDs[req.RunID] = struct{}{}
		var conv *model.Conversation
		if c, ok := convByID[req.SessionID]; ok {
			conv = &c
		}
		var chat *model.Chat
		if c, ok := chatByID[req.ChatID]; ok {
			chat = &c
		}
		run := runByID[req.RunID]
		agentID := run.AgentID
		if agentID == "" && conv != nil {
			agentID = conv.AgentID
		}
		if agentID == "" && chat != nil {
			agentID = chat.AgentID
		}
		ag := agentByID[agentID]
		kind := req.Kind
		if kind != "question" {
			kind = "approval"
		}
		topicID := ""
		if conv != nil && conv.Kind == "topic" {
			topicID = conv.ID
		}
		createdAt := run.StartedAt
		if createdAt == "" {
			createdAt = run.CreatedAt
		}
		summary.Pending = append(summary.Pending, model.AttentionSummaryItem{
			ID:           "local:req:" + req.ID,
			HostID:       "local",
			HostName:     localName,
			IsRemote:     false,
			Online:       true,
			CanControl:   true,
			Domain:       "agent",
			Kind:         kind,
			Blocking:     true,
			Cleanable:    false,
			Title:        attentionConvTitle(conv, chat, firstNonEmpty(req.Title, "Approval required")),
			Subtitle:     strings.TrimSpace(req.Title),
			Detail:       strings.TrimSpace(req.Detail),
			AgentID:      agentID,
			AgentName:    ag.Name,
			ChatID:       req.ChatID,
			SessionID:    req.SessionID,
			TopicID:      topicID,
			RunID:        req.RunID,
			RequestID:    req.ID,
			HasQuestions: len(req.Questions) > 0,
			AllowOnce:    req.AllowOnce,
			Options:      req.Options,
			CreatedAt:    createdAt,
		})
	}

	// 2. Local pending script confirmations.
	if decisions, err := a.ListScriptDecisions(ctx, "pending"); err == nil {
		for _, dec := range decisions {
			if dec.Status != "pending" {
				continue
			}
			summary.Pending = append(summary.Pending, model.AttentionSummaryItem{
				ID:               "local:script:" + dec.ID,
				HostID:           "local",
				HostName:         localName,
				IsRemote:         false,
				Online:           true,
				CanControl:       true,
				Domain:           "agent",
				Kind:             "script",
				Blocking:         true,
				Cleanable:        false,
				Title:            firstNonEmpty(strings.TrimSpace(dec.Title), "Script confirmation"),
				Subtitle:         firstNonEmpty(strings.TrimSpace(dec.Source), strings.TrimSpace(dec.Ref), "Script"),
				Detail:           strings.TrimSpace(dec.Body),
				ScriptDecisionID: dec.ID,
				CreatedAt:        dec.CreatedAt,
			})
		}
	}

	// 3. Local open PR/MR Watch alerts (deduplicated CI failures, review comments, merge conflicts, paused watch).
	if prAlerts, err := a.ListOpenPRAlerts(ctx); err == nil {
		for _, alert := range prAlerts {
			var conv *model.Conversation
			if c, ok := convByID[alert.SessionID]; ok {
				conv = &c
			}
			topicID := ""
			if conv != nil && conv.Kind == "topic" {
				topicID = conv.ID
			}
			summary.Pending = append(summary.Pending, model.AttentionSummaryItem{
				ID:          "local:pr:" + alert.ID,
				HostID:      "local",
				HostName:    localName,
				IsRemote:    false,
				Online:      true,
				CanControl:  true,
				Domain:      "agent",
				Kind:        "pr_watch",
				Blocking:    true,
				Cleanable:   false,
				Title:       alert.Title,
				Subtitle:    alert.Summary,
				Detail:      alert.LogExcerpt,
				AgentID:     alert.AgentID,
				AgentName:   agentByID[alert.AgentID].Name,
				ChatID:      alert.ChatID,
				SessionID:   alert.SessionID,
				TopicID:     topicID,
				PRAlertID:   alert.ID,
				PRAlertKind: alert.Kind,
				URL:         alert.URL,
				CreatedAt:   alert.UpdatedAt,
			})
		}
	}

	// 4. Local pending automation runs (excluding done / quiet-only / already covered by pending request).
	coveredIssueIDs := make(map[string]struct{})
	if autoRuns, err := a.AllAutomationRuns(ctx, 100); err == nil {
		for _, ar := range autoRuns {
			if ar.Done {
				continue
			}
			effStatus := ar.LatestStatus
			if effStatus == "" {
				effStatus = ar.Status
			}
			if effStatus == "skipped" || effStatus == "running" || effStatus == "starting" || effStatus == "queued" {
				continue
			}
			if ar.Execution != nil && ar.Execution.RunID != "" {
				if _, hasReq := pendingRunIDs[ar.Execution.RunID]; hasReq {
					continue
				}
				if ar.Execution.SessionRead || ar.Execution.SessionCleared {
					continue
				}
			}
			notifState := ar.LatestNotificationState
			if notifState == "" {
				notifState = ar.NotificationState
			}
			isDecision := ar.PendingNotificationRunID != "" || effStatus == "waiting_user"
			isFailed := effStatus == "failed" || strings.TrimSpace(ar.LatestError) != "" || strings.TrimSpace(ar.Error) != ""
			if notifState == "quiet" && !isDecision && !isFailed && len(ar.WorkItemIDs) == 0 {
				continue
			}
			if notifState == "handled" && !isDecision && !isFailed {
				continue
			}
			// Snoozed automation runs wake early when blocked/failed; otherwise stay snoozed.
			if ar.SnoozedUntil > nowMs && !isDecision && !isFailed {
				continue
			}
			for _, id := range ar.WorkItemIDs {
				coveredIssueIDs[id] = struct{}{}
			}
			blocking := isDecision || isFailed
			cleanable := !blocking
			chatID, sessionID, topicID, runID := "", "", "", ""
			var resultSequence int64
			if ar.Execution != nil {
				chatID = ar.Execution.ChatID
				sessionID = ar.Execution.SessionID
				runID = ar.Execution.RunID
				resultSequence = ar.Execution.ResultSequence
				if ar.Execution.Topic {
					topicID = ar.Execution.SessionID
				}
			}
			summary.Pending = append(summary.Pending, model.AttentionSummaryItem{
				ID:                    "local:auto:" + ar.ID,
				HostID:                "local",
				HostName:              localName,
				IsRemote:              false,
				Online:                true,
				CanControl:            true,
				Domain:                "automation",
				Kind:                  "automation_run",
				Blocking:              blocking,
				Cleanable:             cleanable,
				Title:                 firstNonEmpty(strings.TrimSpace(ar.Name), "Automation"),
				Subtitle:              firstNonEmpty(strings.TrimSpace(ar.LatestSummary), strings.TrimSpace(ar.Summary), strings.TrimSpace(ar.LatestError), strings.TrimSpace(ar.Error)),
				AgentID:               ar.AgentID,
				AgentName:             agentByID[ar.AgentID].Name,
				ChatID:                chatID,
				SessionID:             sessionID,
				TopicID:               topicID,
				RunID:                 runID,
				AutomationID:          ar.AutomationID,
				AutomationRunID:       ar.ID,
				AutomationRunSequence: resultSequence,
				HasLinkedIssues:       len(ar.WorkItemIDs) > 0,
				CreatedAt:             firstNonEmpty(ar.LatestActivityAt, ar.FinishedAt, ar.CreatedAt),
			})
		}
	}

	// 5. Local pending work items (triage, review, attention, deadline-soon, snooze-ended).
	if issues, err := a.Issues(ctx); err == nil {
		for _, iss := range issues {
			if iss.Done || iss.Archived || iss.Status == model.IssueStatusDone || iss.Status == model.IssueStatusCancelled {
				continue
			}
			if _, covered := coveredIssueIDs[iss.ID]; covered {
				continue
			}
			if iss.Execution != nil && iss.Execution.RunID != "" {
				if _, hasReq := pendingRunIDs[iss.Execution.RunID]; hasReq {
					continue
				}
			}
			isAttention := iss.BoardStatus == model.IssueBoardStatusAttention
			deadlineSoon := iss.DueAt > 0 && iss.DueAt <= nowMs+deadlineSoonMs
			// Snoozed issues wake early on attention/deadline; otherwise stay snoozed.
			if iss.SnoozedUntil > nowMs && !isAttention && !deadlineSoon {
				continue
			}
			workReason := ""
			switch {
			case isAttention:
				workReason = "attention"
			case deadlineSoon:
				workReason = "deadline"
			case iss.SnoozedUntil > 0 && iss.SnoozedUntil <= nowMs:
				workReason = "snoozed_ended"
			case iss.BoardStatus == model.IssueBoardStatusReview || iss.Status == model.IssueStatusInReview:
				workReason = "review"
			case iss.BoardStatus == model.IssueBoardStatusTriage || iss.Status == model.IssueStatusTriage:
				workReason = "triage"
			}
			if workReason == "" {
				continue
			}
			chatID, sessionID, topicID, runID := "", "", "", ""
			if iss.Execution != nil {
				chatID = iss.Execution.ChatID
				sessionID = iss.Execution.SessionID
				runID = iss.Execution.RunID
				if iss.Execution.Topic {
					topicID = iss.Execution.SessionID
				}
			}
			summary.Pending = append(summary.Pending, model.AttentionSummaryItem{
				ID:         "local:work:" + iss.ID,
				HostID:     "local",
				HostName:   localName,
				IsRemote:   false,
				Online:     true,
				CanControl: true,
				Domain:     "works",
				Kind:       "work_item",
				Blocking:   false,
				Cleanable:  true,
				Title:      iss.Title,
				Subtitle:   string(iss.BoardStatus),
				AgentID:    iss.AssigneeAgentID,
				AgentName:  agentByID[iss.AssigneeAgentID].Name,
				ChatID:     chatID,
				SessionID:  sessionID,
				TopicID:    topicID,
				RunID:      runID,
				IssueID:    iss.ID,
				WorkReason: workReason,
				URL:        iss.ExternalURL,
				CreatedAt:  firstNonEmpty(iss.UpdatedAt, iss.CreatedAt),
			})
		}
	}

	// 6. Local active runs (deduplicated per session).
	showDelegations := local.DelegationSettings.Visibility == "running"
	localRunningBySession := make(map[string]model.AttentionRunningItem)
	for _, rn := range local.Runs {
		if !isActiveAttentionRunStatus(rn.Status) {
			continue
		}
		if rn.Quiet && rn.Status != "waiting_user" && rn.Status != "unknown" {
			if !(showDelegations && rn.LocalDelegation) {
				continue
			}
		}
		key := rn.SessionID
		if key == "" {
			key = rn.ID
		}
		var conv *model.Conversation
		if c, ok := convByID[rn.SessionID]; ok {
			conv = &c
		}
		var chat *model.Chat
		if c, ok := chatByID[rn.ChatID]; ok {
			chat = &c
		}
		topicID := ""
		if conv != nil && conv.Kind == "topic" {
			topicID = conv.ID
		}
		ag := agentByID[rn.AgentID]
		started := firstNonEmpty(rn.StartedAt, rn.CreatedAt)
		if existing, ok := localRunningBySession[key]; ok && existing.StartedAt >= started {
			continue
		}
		localRunningBySession[key] = model.AttentionRunningItem{
			ID:        "local:" + rn.ID,
			HostID:    "local",
			HostName:  localName,
			IsRemote:  false,
			SessionID: key,
			ChatID:    rn.ChatID,
			TopicID:   topicID,
			AgentID:   rn.AgentID,
			AgentName: ag.Name,
			Title:     attentionConvTitle(conv, chat, firstNonEmpty(strings.TrimSpace(rn.Input), "Topic")),
			Status:    rn.Status,
			StartedAt: started,
		}
	}
	for _, item := range localRunningBySession {
		summary.Running = append(summary.Running, item)
	}

	// 7. Remote hosts from already-maintained in-memory peer cache (ZERO extra network calls).
	for _, rem := range remotes {
		remAgents := make(map[string]model.Agent, len(rem.Agents))
		for _, ag := range rem.Agents {
			remAgents[ag.ID] = ag
		}
		remChats := make(map[string]model.Chat, len(rem.Chats))
		for _, ch := range rem.Chats {
			remChats[ch.ID] = ch
		}
		remConvs := make(map[string]model.Conversation, len(rem.Conversations))
		for _, cv := range rem.Conversations {
			remConvs[cv.ID] = cv
		}
		remRuns := make(map[string]model.Run, len(rem.Runs))
		for _, rn := range rem.Runs {
			remRuns[rn.ID] = rn
		}

		cachedPendingCount := 0
		for _, req := range rem.Requests {
			if req.Status != "pending" {
				continue
			}
			cachedPendingCount++
			var conv *model.Conversation
			if c, ok := remConvs[req.SessionID]; ok {
				conv = &c
			}
			var chat *model.Chat
			if c, ok := remChats[req.ChatID]; ok {
				chat = &c
			}
			run := remRuns[req.RunID]
			agentID := run.AgentID
			if agentID == "" && conv != nil {
				agentID = conv.AgentID
			}
			kind := req.Kind
			if kind != "question" {
				kind = "approval"
			}
			topicID := ""
			if conv != nil && conv.Kind == "topic" {
				topicID = conv.ID
			}
			summary.Pending = append(summary.Pending, model.AttentionSummaryItem{
				ID:           rem.HostID + ":req:" + req.ID,
				HostID:       rem.HostID,
				HostName:     firstNonEmpty(rem.Name, rem.HostID),
				IsRemote:     true,
				Online:       rem.Online,
				CanControl:   rem.Online && rem.CanControl,
				Domain:       "agent",
				Kind:         kind,
				Blocking:     true,
				Cleanable:    false,
				Title:        attentionConvTitle(conv, chat, firstNonEmpty(req.Title, "Approval required")),
				Subtitle:     strings.TrimSpace(req.Title),
				Detail:       strings.TrimSpace(req.Detail),
				AgentID:      agentID,
				AgentName:    remAgents[agentID].Name,
				ChatID:       req.ChatID,
				SessionID:    req.SessionID,
				TopicID:      topicID,
				RunID:        req.RunID,
				RequestID:    req.ID,
				HasQuestions: len(req.Questions) > 0,
				AllowOnce:    req.AllowOnce,
				Options:      req.Options,
				CreatedAt:    firstNonEmpty(run.StartedAt, run.CreatedAt),
			})
		}

		if !rem.Online {
			summary.OfflineHosts = append(summary.OfflineHosts, model.AttentionOfflineHost{
				HostID:             rem.HostID,
				Name:               firstNonEmpty(rem.Name, rem.HostID),
				LastSyncedAt:       rem.LastSyncedAt,
				LastSeenAt:         rem.LastSeenAt,
				DisconnectStage:    rem.DisconnectStage,
				DisconnectReason:   rem.DisconnectReason,
				CachedPendingCount: cachedPendingCount,
			})
			continue
		}

		remRunningBySession := make(map[string]model.AttentionRunningItem)
		for _, rn := range rem.Runs {
			if !isActiveAttentionRunStatus(rn.Status) {
				continue
			}
			if rn.Quiet && rn.Status != "waiting_user" && rn.Status != "unknown" {
				continue
			}
			key := rn.SessionID
			if key == "" {
				key = rn.ID
			}
			var conv *model.Conversation
			if c, ok := remConvs[rn.SessionID]; ok {
				conv = &c
			}
			var chat *model.Chat
			if c, ok := remChats[rn.ChatID]; ok {
				chat = &c
			}
			topicID := ""
			if conv != nil && conv.Kind == "topic" {
				topicID = conv.ID
			}
			started := firstNonEmpty(rn.StartedAt, rn.CreatedAt)
			if existing, ok := remRunningBySession[key]; ok && existing.StartedAt >= started {
				continue
			}
			remRunningBySession[key] = model.AttentionRunningItem{
				ID:        rem.HostID + ":" + rn.ID,
				HostID:    rem.HostID,
				HostName:  firstNonEmpty(rem.Name, rem.HostID),
				IsRemote:  true,
				SessionID: key,
				ChatID:    rn.ChatID,
				TopicID:   topicID,
				AgentID:   rn.AgentID,
				AgentName: remAgents[rn.AgentID].Name,
				Title:     attentionConvTitle(conv, chat, firstNonEmpty(strings.TrimSpace(rn.Input), "Topic")),
				Status:    rn.Status,
				StartedAt: started,
			}
		}
		for _, item := range remRunningBySession {
			summary.Running = append(summary.Running, item)
		}
	}

	// Deterministic ordering: blocking items first, then newest first.
	sort.SliceStable(summary.Pending, func(i, j int) bool {
		if summary.Pending[i].Blocking != summary.Pending[j].Blocking {
			return summary.Pending[i].Blocking
		}
		return summary.Pending[i].CreatedAt > summary.Pending[j].CreatedAt
	})
	sort.SliceStable(summary.Running, func(i, j int) bool {
		return summary.Running[i].StartedAt > summary.Running[j].StartedAt
	})

	for _, it := range summary.Pending {
		summary.Counts.TotalPending++
		if it.Online {
			summary.Counts.OnlinePending++
			if it.Blocking {
				summary.Counts.BlockerCount++
			}
			if it.Cleanable {
				summary.Counts.CleanableCount++
			}
		} else {
			summary.Counts.OfflineCachedPending++
		}
	}
	summary.Counts.RunningCount = len(summary.Running)
	summary.Counts.OfflineHostCount = len(summary.OfflineHosts)

	if len(summary.Pending) > 60 {
		summary.Pending = summary.Pending[:60]
	}
	if len(summary.Running) > 24 {
		summary.Running = summary.Running[:24]
	}
	return summary, nil
}
