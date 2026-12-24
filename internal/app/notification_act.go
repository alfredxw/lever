package app

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"lever/internal/model"
	"lever/internal/store"
)

const maxNotificationNoteRunes = 2000

type notificationActHook struct {
	sourceRunID      string
	commandID        string
	digest           string
	quote            *model.MessageQuote
	items            []resolvedNotificationActItem
	linkSilentToRun  bool
	updatedSourceRun *model.Run
}

type resolvedNotificationActItem struct {
	noticeID        string
	actionID        string
	label           string
	reply           string
	editedText      string
	note            string
	muted           bool
	silent          bool
	heading         string
	payloadLabel    string
	includePayload  bool
	hasChosenAction bool
}

func isSilentDismissNotificationItem(chosen *model.NotificationAction, payloadModified bool, itemNote string) bool {
	return chosen != nil && chosen.Style == "subtle" && !payloadModified && itemNote == ""
}

func allNotificationsActed(notifications []model.ScriptNotification) bool {
	if len(notifications) == 0 {
		return false
	}
	for _, n := range notifications {
		if n.Acted == nil {
			return false
		}
	}
	return true
}

func shouldReadSourceRunAfterDismiss(notifications []model.ScriptNotification, items []resolvedNotificationActItem) bool {
	for _, n := range notifications {
		if n.Acted == nil && (len(n.Actions) > 0 || n.Severity == "error") {
			return false
		}
	}
	allAck := len(items) > 0
	for _, item := range items {
		if item.actionID != "ack" {
			allAck = false
			break
		}
	}
	if allAck {
		return allNotificationsActed(notifications)
	}
	return true
}

func syncActiveRunNotifications(activeExec *execution, notifications []model.ScriptNotification) {
	if activeExec == nil {
		return
	}
	actedByID := make(map[string]*model.NotificationActionReceipt, len(notifications))
	for _, n := range notifications {
		if n.Acted != nil {
			cp := *n.Acted
			actedByID[n.ID] = &cp
		}
	}
	if len(actedByID) == 0 {
		return
	}
	activeExec.mu.Lock()
	if len(activeExec.run.Notifications) > 0 {
		next := append([]model.ScriptNotification(nil), activeExec.run.Notifications...)
		for i := range next {
			if next[i].Acted == nil {
				if acted, ok := actedByID[next[i].ID]; ok {
					next[i].Acted = acted
				}
			}
		}
		activeExec.run.Notifications = next
	}
	activeExec.mu.Unlock()
}

func (h *notificationActHook) apply(ctx context.Context, tx *sql.Tx, createdRun model.Run) error {
	source, err := store.Get[model.Run](ctx, tx, "SELECT data FROM runs WHERE id=?", h.sourceRunID)
	if errors.Is(err, sql.ErrNoRows) {
		return notFound("Notification run not found")
	}
	if err != nil {
		return err
	}
	if source.Superseded {
		return conflict("This run has already been replaced")
	}
	for _, n := range source.Notifications {
		if n.Acted != nil && h.commandID != "" && n.Acted.CommandID == h.commandID {
			return errCommandConflict
		}
	}
	byID := make(map[string]int, len(source.Notifications))
	for i, n := range source.Notifications {
		byID[n.ID] = i
	}
	ts := now()
	updated := append([]model.ScriptNotification(nil), source.Notifications...)
	for _, item := range h.items {
		idx, ok := byID[item.noticeID]
		if !ok {
			return notFound("Notification not found")
		}
		if updated[idx].Acted != nil {
			return conflict("This notification action has already been executed")
		}
		if source.AutomationID != "" {
			if _, err := tx.ExecContext(ctx, "DELETE FROM automation_followups WHERE run_id=? AND data->>'$.noticeId'=?", source.ID, item.noticeID); err != nil {
				return err
			}
		}
		runID := createdRun.ID
		editedText := item.editedText
		if item.silent {
			editedText = ""
			if !h.linkSilentToRun {
				runID = ""
			}
		}
		updated[idx].Acted = &model.NotificationActionReceipt{
			ActionID:   item.actionID,
			Label:      item.label,
			EditedText: editedText,
			Note:       item.note,
			RunID:      runID,
			CommandID:  h.commandID,
			ActedAt:    ts,
			Muted:      item.muted,
		}
	}
	source.Notifications = updated
	if err := store.SaveRunSnapshot(tx, &source); err != nil {
		return err
	}
	h.updatedSourceRun = &source
	if err := readRunTx(ctx, tx, source.ID); err != nil {
		return err
	}
	return emitLinkedWorkEventsTx(ctx, tx, source)
}

func (a *App) dismissRunNotifications(ctx context.Context, sourceRunID, commandID string, items []resolvedNotificationActItem) (model.NotificationActResult, error) {
	var updatedSource model.Run
	var replayed bool

	a.mu.Lock()
	err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		var existingRunID string
		if err := tx.QueryRowContext(ctx, "SELECT id FROM runs WHERE command_id=?", commandID).Scan(&existingRunID); err == nil {
			return errCommandConflict
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}

		source, err := store.Get[model.Run](ctx, tx, "SELECT data FROM runs WHERE id=?", sourceRunID)
		if errors.Is(err, sql.ErrNoRows) {
			return notFound("Notification run not found")
		}
		if err != nil {
			return err
		}
		if source.Superseded {
			return conflict("This run has already been replaced")
		}

		matchedByCmd := make(map[string]*model.NotificationActionReceipt)
		for i := range source.Notifications {
			n := &source.Notifications[i]
			if n.Acted != nil && n.Acted.CommandID == commandID {
				matchedByCmd[n.ID] = n.Acted
			}
		}
		if len(matchedByCmd) > 0 {
			if len(matchedByCmd) != len(items) {
				return errCommandConflict
			}
			for _, item := range items {
				rec, ok := matchedByCmd[item.noticeID]
				if !ok || rec.RunID != "" || rec.ActionID != item.actionID || rec.Label != item.label || rec.EditedText != "" || rec.Note != "" || rec.Muted != item.muted {
					return errCommandConflict
				}
			}
			updatedSource = source
			replayed = true
			return nil
		}

		byID := make(map[string]int, len(source.Notifications))
		for i, n := range source.Notifications {
			byID[n.ID] = i
		}
		ts := now()
		updated := append([]model.ScriptNotification(nil), source.Notifications...)
		for _, item := range items {
			idx, ok := byID[item.noticeID]
			if !ok {
				return notFound("Notification not found")
			}
			if updated[idx].Acted != nil {
				return conflict("This notification action has already been executed")
			}
			if source.AutomationID != "" {
				if _, err := tx.ExecContext(ctx, "DELETE FROM automation_followups WHERE run_id=? AND data->>'$.noticeId'=?", source.ID, item.noticeID); err != nil {
					return err
				}
			}
			updated[idx].Acted = &model.NotificationActionReceipt{
				ActionID:  item.actionID,
				Label:     item.label,
				RunID:     "",
				CommandID: commandID,
				ActedAt:   ts,
				Muted:     item.muted,
			}
		}
		source.Notifications = updated
		if err := store.SaveRunSnapshot(tx, &source); err != nil {
			return err
		}
		if shouldReadSourceRunAfterDismiss(source.Notifications, items) {
			if err := readRunTx(ctx, tx, source.ID); err != nil {
				return err
			}
		}
		if err := emitLinkedWorkEventsTx(ctx, tx, source); err != nil {
			return err
		}
		updatedSource = source
		return nil
	})
	activeExec := a.active[sourceRunID]
	a.mu.Unlock()
	if err != nil {
		return model.NotificationActResult{}, err
	}
	if !replayed {
		syncActiveRunNotifications(activeExec, updatedSource.Notifications)
	}
	return model.NotificationActResult{
		Run:       updatedSource,
		SourceRun: updatedSource,
		Dismissed: true,
	}, nil
}

func formatNotificationHeading(n model.ScriptNotification) string {
	title := strings.TrimSpace(n.Title)
	badge := strings.TrimSpace(n.Badge)
	if badge != "" && title != "" {
		return "[" + badge + "] " + title
	}
	if title != "" {
		return title
	}
	return badge
}

func clipNotificationSnippet(s string, maxRunes int) string {
	runes := []rune(strings.TrimSpace(s))
	if len(runes) <= maxRunes {
		return string(runes)
	}
	if maxRunes <= 1 {
		return "…"
	}
	return string(runes[:maxRunes-1]) + "…"
}

// ActOnRunNotifications atomically records user action receipts on one or more
// notifications belonging to sourceRunID and queues a single follow-up message
// in the same session. Retries with the same commandId are idempotent.
func (a *App) ActOnRunNotifications(ctx context.Context, sourceRunID string, input model.NotificationActInput) (model.NotificationActResult, error) {
	sourceRunID = strings.TrimSpace(sourceRunID)
	if sourceRunID == "" {
		return model.NotificationActResult{}, invalid("Run ID is required")
	}
	commandID := strings.TrimSpace(input.CommandID)
	if commandID == "" {
		return model.NotificationActResult{}, invalid("commandId is required")
	}
	if len(input.Items) == 0 {
		return model.NotificationActResult{}, invalid("At least one notification action is required")
	}
	if len(input.Items) > maxRunNotifications {
		return model.NotificationActResult{}, invalid("Too many notification actions in one request")
	}
	globalNote := strings.TrimSpace(input.Note)
	if utf8.RuneCountInString(globalNote) > maxNotificationNoteRunes {
		return model.NotificationActResult{}, invalid("Note is too long")
	}

	source, err := store.Get[model.Run](ctx, a.Store.ReadDB(), "SELECT data FROM runs WHERE id=?", sourceRunID)
	if errors.Is(err, sql.ErrNoRows) {
		return model.NotificationActResult{}, notFound("Notification run not found")
	}
	if err != nil {
		return model.NotificationActResult{}, err
	}
	if source.Superseded {
		return model.NotificationActResult{}, conflict("This run has already been replaced")
	}

	session, err := store.Get[model.Session](ctx, a.Store.ReadDB(), "SELECT data FROM sessions WHERE id=?", source.SessionID)
	if errors.Is(err, sql.ErrNoRows) {
		return model.NotificationActResult{}, notFound("Session not found")
	}
	if err != nil {
		return model.NotificationActResult{}, err
	}

	agentName := "Agent"
	if agent, err := store.Get[model.Agent](ctx, a.Store.ReadDB(), "SELECT data FROM agents WHERE id=?", source.AgentID); err == nil && strings.TrimSpace(agent.Name) != "" {
		agentName = strings.TrimSpace(agent.Name)
	}

	noticeByID := make(map[string]model.ScriptNotification, len(source.Notifications))
	for _, n := range source.Notifications {
		noticeByID[n.ID] = n
	}

	seenNotice := make(map[string]bool, len(input.Items))
	normalizedItems := make([]model.NotificationActItem, 0, len(input.Items))
	resolvedItems := make([]resolvedNotificationActItem, 0, len(input.Items))

	for _, raw := range input.Items {
		noticeID := strings.TrimSpace(raw.NoticeID)
		if noticeID == "" {
			return model.NotificationActResult{}, invalid("noticeId is required")
		}
		if seenNotice[noticeID] {
			return model.NotificationActResult{}, invalid("Duplicate noticeId in request")
		}
		seenNotice[noticeID] = true

		notice, ok := noticeByID[noticeID]
		if !ok {
			return model.NotificationActResult{}, notFound("Notification not found")
		}
		actionID := strings.TrimSpace(raw.ActionID)
		editedText := strings.TrimSpace(raw.EditedText)
		itemNote := strings.TrimSpace(raw.Note)
		if utf8.RuneCountInString(editedText) > maxNotificationPayloadTextRunes {
			return model.NotificationActResult{}, invalid("Edited content is too long")
		}
		if utf8.RuneCountInString(itemNote) > maxNotificationNoteRunes {
			return model.NotificationActResult{}, invalid("Item note is too long")
		}
		if notice.Payload != nil && notice.Payload.Editable != nil && !*notice.Payload.Editable {
			if editedText != "" && editedText != strings.TrimSpace(notice.Payload.Text) {
				return model.NotificationActResult{}, invalid("This notification payload is read-only")
			}
		}

		var chosen *model.NotificationAction
		if len(notice.Actions) > 0 {
			if actionID == "" {
				return model.NotificationActResult{}, invalid("An action must be selected for this notification")
			}
			for i := range notice.Actions {
				if notice.Actions[i].ID == actionID {
					chosen = &notice.Actions[i]
					break
				}
			}
			if chosen == nil {
				return model.NotificationActResult{}, invalid("Unknown notification action")
			}
			// Inline clients send the current draft with the first action. Never
			// turn a cleared draft into an instruction to send unspecified text.
			if notice.Inline && notice.Acted == nil && notice.Payload != nil && chosen.ID == notice.Actions[0].ID && chosen.Style != "subtle" && editedText == "" {
				return model.NotificationActResult{}, invalid("Draft text is required for this action")
			}
		} else {
			if actionID == "ack" {
				if itemNote != "" || editedText != "" {
					return model.NotificationActResult{}, invalid("Acknowledge cannot include reply text or edited content")
				}
			} else {
				if actionID != "" && actionID != "reply" {
					return model.NotificationActResult{}, invalid("Unknown notification action")
				}
				if itemNote == "" && editedText == "" {
					return model.NotificationActResult{}, invalid("Reply text is required")
				}
				actionID = "reply"
			}
		}

		payloadModified := false
		if editedText != "" {
			if notice.Payload == nil || editedText != strings.TrimSpace(notice.Payload.Text) {
				payloadModified = true
			}
		}

		normalizedItems = append(normalizedItems, model.NotificationActItem{
			NoticeID:   noticeID,
			ActionID:   actionID,
			EditedText: editedText,
			Note:       itemNote,
		})

		heading := formatNotificationHeading(notice)
		payloadLabel := ""
		if notice.Payload != nil {
			payloadLabel = strings.TrimSpace(notice.Payload.Label)
		}

		if chosen != nil {
			silent := isSilentDismissNotificationItem(chosen, payloadModified, itemNote)
			includePayload := editedText != "" && (payloadModified || (notice.Payload != nil && chosen.ID == notice.Actions[0].ID && chosen.Style != "subtle"))
			resolvedItems = append(resolvedItems, resolvedNotificationActItem{
				noticeID:        noticeID,
				actionID:        chosen.ID,
				label:           chosen.Label,
				reply:           strings.TrimSpace(chosen.Reply),
				editedText:      editedText,
				note:            itemNote,
				muted:           chosen.Style == "subtle",
				silent:          silent,
				heading:         heading,
				payloadLabel:    payloadLabel,
				includePayload:  includePayload,
				hasChosenAction: true,
			})
		} else if actionID == "ack" {
			resolvedItems = append(resolvedItems, resolvedNotificationActItem{
				noticeID:     noticeID,
				actionID:     "ack",
				label:        "",
				muted:        true,
				silent:       true,
				heading:      heading,
				payloadLabel: payloadLabel,
			})
		} else {
			resolvedItems = append(resolvedItems, resolvedNotificationActItem{
				noticeID:       noticeID,
				actionID:       "reply",
				label:          "",
				editedText:     editedText,
				note:           itemNote,
				heading:        heading,
				payloadLabel:   payloadLabel,
				includePayload: editedText != "",
			})
		}
	}

	sentItems := make([]resolvedNotificationActItem, 0, len(resolvedItems))
	for _, item := range resolvedItems {
		if !item.silent {
			sentItems = append(sentItems, item)
		}
	}

	if len(sentItems) == 0 && globalNote == "" {
		return a.dismissRunNotifications(ctx, source.ID, commandID, resolvedItems)
	}

	var msgLines []string
	var quoteParts []string
	linkSilentToRun := false

	if len(sentItems) == 0 {
		linkSilentToRun = true
		for _, item := range resolvedItems {
			quoteParts = append(quoteParts, clipNotificationSnippet(item.heading, 90))
		}
	} else {
		for idx, item := range sentItems {
			quoteParts = append(quoteParts, clipNotificationSnippet(item.heading, 90))
			if item.hasChosenAction {
				if len(sentItems) == 1 {
					primaryLine := item.reply
					if primaryLine == "" {
						primaryLine = item.label
					}
					var sb strings.Builder
					sb.WriteString(primaryLine)
					if item.includePayload {
						sb.WriteString("\n\n")
						if item.payloadLabel != "" {
							sb.WriteString(item.payloadLabel)
							sb.WriteString("：\n")
						}
						sb.WriteString(item.editedText)
					}
					if item.note != "" {
						sb.WriteString("\n\n")
						sb.WriteString(item.note)
					}
					msgLines = append(msgLines, sb.String())
				} else {
					var sb strings.Builder
					fmt.Fprintf(&sb, "%d. %s → %s", idx+1, item.heading, item.label)
					if item.reply != "" && item.reply != item.label {
						sb.WriteString("\n   ")
						sb.WriteString(item.reply)
					}
					if item.includePayload {
						sb.WriteString("\n   ")
						if item.payloadLabel != "" {
							sb.WriteString(item.payloadLabel)
							sb.WriteString("：")
						}
						sb.WriteString(item.editedText)
					}
					if item.note != "" {
						sb.WriteString("\n   ")
						sb.WriteString(item.note)
					}
					msgLines = append(msgLines, sb.String())
				}
			} else {
				content := item.note
				if content == "" {
					content = item.editedText
				} else if item.editedText != "" {
					content = item.editedText + "\n\n" + item.note
				}
				if len(sentItems) == 1 {
					msgLines = append(msgLines, content)
				} else {
					msgLines = append(msgLines, fmt.Sprintf("%d. %s → %s", idx+1, item.heading, content))
				}
			}
		}
	}

	if globalNote != "" {
		msgLines = append(msgLines, globalNote)
	}

	messageText := strings.Join(msgLines, "\n")
	if len(sentItems) == 1 && globalNote != "" {
		messageText = strings.Join(msgLines, "\n\n")
	}

	quoteText := strings.Join(quoteParts, " · ")
	if len(quoteParts) > 1 {
		quoteText = clipNotificationSnippet(quoteText, 240)
	}
	quote := &model.MessageQuote{
		RunID:  source.ID,
		Role:   "assistant",
		Author: agentName,
		Text:   quoteText,
	}

	op := "main"
	targetSessionID := ""
	if session.Kind == "topic" {
		op = "reply"
		targetSessionID = session.ID
	}

	sendInput := model.SendInput{
		CommandID: commandID,
		ChatID:    source.ChatID,
		Operation: op,
		SessionID: targetSessionID,
		Text:      messageText,
		Quote:     quote,
		Delivery:  "queue",
	}

	hook := &notificationActHook{
		sourceRunID: source.ID,
		commandID:   commandID,
		digest: hash(struct {
			RunID string
			Input model.NotificationActInput
		}{
			RunID: source.ID,
			Input: model.NotificationActInput{
				CommandID: commandID,
				Items:     normalizedItems,
				Note:      globalNote,
			},
		}),
		quote:           quote,
		items:           resolvedItems,
		linkSilentToRun: linkSilentToRun,
	}

	a.mu.Lock()
	createdRun, err := a.sendLocked(ctx, sendInput, sendOrigin{notificationAct: hook})
	activeExec := a.active[source.ID]
	a.mu.Unlock()
	if err != nil {
		return model.NotificationActResult{}, err
	}

	var updatedSource model.Run
	if hook.updatedSourceRun != nil {
		updatedSource = *hook.updatedSourceRun
		syncActiveRunNotifications(activeExec, updatedSource.Notifications)
	} else {
		// Idempotent replay of an earlier commandId; return the persisted source run.
		updatedSource, err = a.Store.ReadRun(ctx, source.ID, false)
		if err != nil {
			return model.NotificationActResult{}, err
		}
	}

	return model.NotificationActResult{
		Run:       createdRun,
		SourceRun: updatedSource,
	}, nil
}
