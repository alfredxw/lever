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
	digest           string
	quote            *model.MessageQuote
	items            []resolvedNotificationActItem
	updatedSourceRun *model.Run
}

type resolvedNotificationActItem struct {
	noticeID   string
	actionID   string
	label      string
	editedText string
	note       string
	muted      bool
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
		updated[idx].Acted = &model.NotificationActionReceipt{
			ActionID:   item.actionID,
			Label:      item.label,
			EditedText: item.editedText,
			Note:       item.note,
			RunID:      createdRun.ID,
			ActedAt:    ts,
			Muted:      item.muted,
		}
	}
	source.Notifications = updated
	if err := store.SaveRunSnapshot(tx, &source); err != nil {
		return err
	}
	h.updatedSourceRun = &source
	return readRunTx(ctx, tx, source.ID)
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
	var msgLines []string
	var quoteParts []string

	for idx, raw := range input.Items {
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
			if notice.Inline && notice.Acted == nil && notice.Payload != nil && chosen.ID == notice.Actions[0].ID && editedText == "" {
				return model.NotificationActResult{}, invalid("Draft text is required for this action")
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
		quoteParts = append(quoteParts, clipNotificationSnippet(heading, 90))

		if chosen != nil {
			resolvedItems = append(resolvedItems, resolvedNotificationActItem{
				noticeID:   noticeID,
				actionID:   chosen.ID,
				label:      chosen.Label,
				editedText: editedText,
				note:       itemNote,
				muted:      chosen.Style == "subtle",
			})
			replyText := strings.TrimSpace(chosen.Reply)
			if len(input.Items) == 1 {
				primaryLine := replyText
				if primaryLine == "" {
					primaryLine = chosen.Label
				}
				var sb strings.Builder
				sb.WriteString(primaryLine)
				if editedText != "" && (payloadModified || (notice.Payload != nil && chosen.ID == notice.Actions[0].ID)) {
					sb.WriteString("\n\n")
					if notice.Payload != nil && strings.TrimSpace(notice.Payload.Label) != "" {
						sb.WriteString(strings.TrimSpace(notice.Payload.Label))
						sb.WriteString("：\n")
					}
					sb.WriteString(editedText)
				}
				if itemNote != "" {
					sb.WriteString("\n\n")
					sb.WriteString(itemNote)
				}
				msgLines = append(msgLines, sb.String())
			} else {
				var sb strings.Builder
				fmt.Fprintf(&sb, "%d. %s → %s", idx+1, heading, chosen.Label)
				if replyText != "" && replyText != chosen.Label {
					sb.WriteString("\n   ")
					sb.WriteString(replyText)
				}
				if editedText != "" && (payloadModified || (notice.Payload != nil && chosen.ID == notice.Actions[0].ID)) {
					sb.WriteString("\n   ")
					if notice.Payload != nil && strings.TrimSpace(notice.Payload.Label) != "" {
						sb.WriteString(strings.TrimSpace(notice.Payload.Label))
						sb.WriteString("：")
					}
					sb.WriteString(editedText)
				}
				if itemNote != "" {
					sb.WriteString("\n   ")
					sb.WriteString(itemNote)
				}
				msgLines = append(msgLines, sb.String())
			}
		} else {
			resolvedItems = append(resolvedItems, resolvedNotificationActItem{
				noticeID:   noticeID,
				actionID:   "reply",
				label:      "",
				editedText: editedText,
				note:       itemNote,
			})
			content := itemNote
			if content == "" {
				content = editedText
			} else if editedText != "" {
				content = editedText + "\n\n" + itemNote
			}
			if len(input.Items) == 1 {
				msgLines = append(msgLines, content)
			} else {
				msgLines = append(msgLines, fmt.Sprintf("%d. %s → %s", idx+1, heading, content))
			}
		}
	}

	if globalNote != "" {
		msgLines = append(msgLines, globalNote)
	}

	messageText := strings.Join(msgLines, "\n")
	if len(input.Items) == 1 && globalNote != "" {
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
		quote: quote,
		items: resolvedItems,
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
		if activeExec != nil {
			actedByID := make(map[string]*model.NotificationActionReceipt, len(updatedSource.Notifications))
			for _, n := range updatedSource.Notifications {
				if n.Acted != nil {
					cp := *n.Acted
					actedByID[n.ID] = &cp
				}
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
