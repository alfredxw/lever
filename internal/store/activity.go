package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
	"unicode"

	"lever/internal/model"
)

// Fixed precision keeps timestamps sortable, including records restored from
// the variable-precision timestamps used by older versions.
const activityTime = "2006-01-02T15:04:05.000000000Z"

// Read the main Chat name, session creation time and comparison origin from
// their owners, including for activity saved by older versions and for
// incremental event delivery.
const ConversationQuery = `SELECT COALESCE(CASE
  WHEN s.activity IS NULL THEN NULL
  ELSE json_set(
    CASE
      WHEN COALESCE(json_extract(s.data,'$.workingCopyId'),'')<>'' THEN json_set(
        CASE
          WHEN s.kind='main' THEN json_set(s.activity,'$.title',json_extract(c.data,'$.title'))
          WHEN json_type(s.data,'$.comparison')='object' THEN json_set(s.activity,'$.comparison',json_extract(s.data,'$.comparison'))
          ELSE s.activity
        END,
        '$.workingCopyId', json_extract(s.data,'$.workingCopyId')
      )
      WHEN s.kind='main' THEN json_set(s.activity,'$.title',json_extract(c.data,'$.title'))
      WHEN json_type(s.data,'$.comparison')='object' THEN json_set(s.activity,'$.comparison',json_extract(s.data,'$.comparison'))
      ELSE s.activity
    END,
    '$.createdAt', COALESCE(NULLIF(json_extract(s.data,'$.createdAt'),''), CASE WHEN s.kind='main' THEN NULLIF(json_extract(c.data,'$.createdAt'),'') END, ''),
    '$.workingCopyName', CASE WHEN COALESCE(s.data->>'$.workingCopyId','')<>'' THEN NULLIF(s.data->>'$.workingCopyName','') END,
    '$.primaryRootId', s.data->>'$.primaryRootId',
    '$.usesAgentScope', json(CASE WHEN s.data->>'$.primaryRootId'=a.data->>'$.profile.primaryRootId'
      AND s.data->'$.roots'=a.data->'$.profile.roots' THEN 'true' ELSE 'false' END),
    '$.evidences', CASE WHEN json_type(s.data,'$.evidences')='array' AND json_array_length(s.data,'$.evidences')>0 THEN s.data->'$.evidences' END,
    '$.prBinding', CASE WHEN json_type(s.data,'$.prBinding')='object' THEN json_remove(s.data->'$.prBinding','$.checks','$.unresolvedComments') END,
    '$.channel', CASE WHEN json_type(s.data,'$.channel')='object' THEN s.data->'$.channel' END,
    '$.source', NULLIF(COALESCE(json_extract(s.data,'$.source'),''),''),
    '$.automationId', NULLIF(COALESCE(json_extract(s.data,'$.automationId'),''),''),
    '$.taskId', NULLIF(COALESCE(json_extract(s.data,'$.taskId'),''),''),
    '$.delegationSender', CASE WHEN json_type(s.data,'$.delegationSender')='object' THEN s.data->'$.delegationSender' END
  )
END,'null') FROM sessions s JOIN chats c ON c.id=s.chat_id LEFT JOIN agents a ON a.id=c.agent_id`

type sidebarMessage struct{ key, preview string }

func lastMessage(run model.Run) sidebarMessage {
	for i := len(run.Items) - 1; i >= 0; i-- {
		if item := run.Items[i]; item.Kind == "user" && item.Message != nil {
			message := lastMessage(model.Run{Input: item.Message.Input, Attachments: item.Message.Attachments, References: item.Message.References, Quote: item.Message.Quote})
			message.key = "user:" + item.ID
			return message
		}
		if item := run.Items[i]; item.Kind == "text" && strings.TrimSpace(item.Text) != "" {
			return sidebarMessage{"assistant:" + item.ID, messagePreview(item.Text)}
		}
	}
	text, _ := messageSource(run)
	return sidebarMessage{"user", messagePreview(text)}
}

func messagePreview(text string) string {
	var b strings.Builder
	b.Grow(min(len(text), 256))
	count := 0
	inSpace := false
	for _, r := range text {
		if unicode.IsSpace(r) {
			if count > 0 {
				inSpace = true
			}
			continue
		}
		if inSpace {
			if count == 160 {
				b.WriteRune('…')
				return b.String()
			}
			b.WriteByte(' ')
			count++
			inSpace = false
		}
		if count == 160 {
			b.WriteRune('…')
			return b.String()
		}
		b.WriteRune(r)
		count++
	}
	return b.String()
}

func saveActivity(tx *sql.Tx, activity model.Conversation) error {
	_, err := tx.Exec("UPDATE sessions SET activity=? WHERE id=?", JSON(activity), activity.ID)
	return err
}

func updateActivity(tx *sql.Tx, previous, run model.Run) error {
	if run.Quiet && previous.Sequence == 0 {
		// Keep the session discoverable from its Chat and history without replacing
		// an existing conversation's preview, recency or unread cursor.
		_, err := tx.Exec(`UPDATE sessions SET activity=json_object(
  'id',id,'agentId',?,'chatId',chat_id,'kind',kind,'title',COALESCE(json_extract(data,'$.title'),''),
  'backgroundOnly',json('true'),'unreadSequence',0,'messageAt','')
WHERE id=? AND activity IS NULL`, run.AgentID, run.SessionID)
		if err != nil {
			return err
		}
	}
	if run.Quiet {
		switch run.Status {
		case "unknown":
			// Always surface unknown runs for manual inspection.
		case "failed":
			if run.QuietFailure {
				return nil
			}
		case "waiting_user":
			if run.LocalDelegation {
				return nil
			}
		default:
			return nil
		}
	}
	if run.Superseded || run.Status == "steering" || run.Status == "steered" {
		return nil
	}
	if run.Status == "cancelled" {
		var hasRuns bool
		if err := tx.QueryRow(`SELECT EXISTS(
  SELECT 1 FROM runs WHERE session_id=? AND status NOT IN ('steering','steered','cancelled')
)`, run.SessionID).Scan(&hasRuns); err != nil {
			return err
		}
		if hasRuns {
			return nil
		}
		session, err := Get[model.Session](context.Background(), tx, "SELECT data FROM sessions WHERE id=? AND activity IS NOT NULL", run.SessionID)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if session.Opening != nil || session.SourceRunID != "" || session.HandoffFrom != nil {
			preview := ""
			if session.Opening != nil {
				preview = messagePreview(session.Opening.Brief)
			} else if session.SourceRunID != "" {
				if source, srcErr := ReadTopicSource(context.Background(), tx, session); srcErr == nil {
					preview = lastMessage(model.Run{
						Input: source.Message.Input, Attachments: source.Message.Attachments,
						References: source.Message.References, Quote: source.Message.Quote,
						Items: source.Items,
					}).preview
				}
			} else if session.HandoffFrom != nil && session.HandoffFrom.UpToRunID != "" {
				if upTo, runErr := Get[model.Run](context.Background(), tx, "SELECT data FROM runs WHERE id=?", session.HandoffFrom.UpToRunID); runErr == nil {
					preview = lastMessage(upTo).preview
				}
			}
			_, err := tx.Exec(`UPDATE sessions
SET activity=json_set(activity,'$.title',COALESCE(NULLIF(?,''),json_extract(activity,'$.title'),''),'$.preview',?), title_run_id=''
WHERE id=?`, session.Title, preview, run.SessionID)
			return err
		}
		_, err = tx.Exec("UPDATE sessions SET activity=NULL, title_run_id=NULL WHERE id=?", run.SessionID)
		return err
	}
	if run.Status == "queued" {
		if len(run.AfterRunIDs) == 0 {
			return nil
		}
		return updateWaitingActivity(tx, run)
	}
	message := lastMessage(run)
	messageChanged := previous.Sequence == 0 || previous.Status == "queued" || message != lastMessage(previous)
	promoted := previous.Quiet && !run.Quiet
	finished := run.Status != previous.Status && (!model.Active(run.Status) || run.Status == "unknown")
	if finished && run.Error != "" && (run.Quiet || (run.Status == "failed" && !strings.HasPrefix(message.key, "assistant:"))) {
		messageChanged = true
		message.preview = messagePreview(run.Error)
	} else if run.Quiet && finished {
		messageChanged = true
	}
	if !messageChanged && !finished && !promoted {
		return nil
	}
	activity, err := Get[model.Conversation](context.Background(), tx, "SELECT COALESCE(activity,'null') FROM sessions WHERE id=?", run.SessionID)
	if err != nil {
		return err
	}
	if activity.ID == "" {
		var kind, title string
		if err := tx.QueryRow("SELECT kind,COALESCE(json_extract(data,'$.title'),'') FROM sessions WHERE id=?", run.SessionID).Scan(&kind, &title); err != nil {
			return err
		}
		activity = model.Conversation{ID: run.SessionID, ChatID: run.ChatID, AgentID: run.AgentID, Kind: kind, Title: title}
	}
	if activity.Title == "" {
		activity.Title = messagePreview(promptTitle(run))
		if activity.Kind == "topic" {
			if _, err := tx.Exec("UPDATE sessions SET title_run_id=? WHERE id=?", run.ID, run.SessionID); err != nil {
				return err
			}
		}
	}
	if messageChanged || activity.BackgroundOnly {
		activity.Preview = message.preview
		activity.MessageAt = time.Now().UTC().Format(activityTime)
	}
	activity.BackgroundOnly = false
	if finished {
		if !model.Active(run.Status) {
			activity.FinishedAt = run.FinishedAt
		}
		previousUnread := activity.UnreadSequence
		if err := tx.QueryRow("SELECT MAX(sequence) FROM events").Scan(&activity.UnreadSequence); err != nil {
			return err
		}
		if _, err := tx.Exec("UPDATE runs SET data=json_set(data,'$.unreadSequence',?,'$.previousUnreadSequence',?) WHERE id=?", activity.UnreadSequence, previousUnread, run.ID); err != nil {
			return err
		}
	}
	return saveActivity(tx, activity)
}

func updateWaitingActivity(tx *sql.Tx, run model.Run) error {
	activity, err := Get[model.Conversation](context.Background(), tx, "SELECT COALESCE(activity,'null') FROM sessions WHERE id=?", run.SessionID)
	if err != nil {
		return err
	}
	var kind, sessionTitle, titleRunID string
	if err := tx.QueryRow("SELECT kind,COALESCE(json_extract(data,'$.title'),''),COALESCE(title_run_id,'') FROM sessions WHERE id=?", run.SessionID).Scan(&kind, &sessionTitle, &titleRunID); err != nil {
		return err
	}
	if activity.ID == "" {
		activity = model.Conversation{
			ID:        run.SessionID,
			ChatID:    run.ChatID,
			AgentID:   run.AgentID,
			Kind:      kind,
			Title:     sessionTitle,
			Preview:   lastMessage(run).preview,
			MessageAt: time.Now().UTC().Format(activityTime),
		}
		if activity.Title == "" {
			activity.Title = messagePreview(promptTitle(run))
			if kind == "topic" {
				if _, err := tx.Exec("UPDATE sessions SET title_run_id=? WHERE id=?", run.ID, run.SessionID); err != nil {
					return err
				}
			}
		}
		return saveActivity(tx, activity)
	}
	if titleRunID == run.ID {
		if sessionTitle == "" {
			activity.Title = messagePreview(promptTitle(run))
		}
		activity.Preview = lastMessage(run).preview
		return saveActivity(tx, activity)
	}
	return nil
}

func (s *Store) backfillActivity() error {
	ctx := context.Background()
	return s.Write(ctx, func(tx *sql.Tx) error {
		return backfillActivityTx(ctx, tx)
	})
}

// backfillActivityTx populates sessions.activity for sessions predating the projection.
func backfillActivityTx(ctx context.Context, tx *sql.Tx) error {
	var hasActivity bool
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM pragma_table_info('sessions') WHERE name='activity'").Scan(&hasActivity); err != nil {
		return err
	}
	if !hasActivity {
		if _, err := tx.ExecContext(ctx, "ALTER TABLE sessions ADD COLUMN activity TEXT"); err != nil {
			return err
		}
	}
	sessions, err := List[model.Session](ctx, tx, "SELECT json_set(s.data,'$.id',s.id,'$.chatId',s.chat_id,'$.kind',s.kind,'$.agentId',c.agent_id) FROM sessions s JOIN chats c ON c.id=s.chat_id WHERE s.activity IS NULL")
	if err != nil {
		return err
	}
	var cursor int64
	if err := tx.QueryRowContext(ctx, "SELECT COALESCE(MAX(sequence),0) FROM events").Scan(&cursor); err != nil {
		return err
	}
	for _, session := range sessions {
		runs, err := List[model.Run](ctx, tx, "SELECT data FROM runs WHERE session_id=? AND position IS NOT NULL AND status NOT IN ('queued','steering','steered','cancelled') ORDER BY position", session.ID)
		if err != nil {
			return err
		}
		activity := model.Conversation{ID: session.ID, ChatID: session.ChatID, AgentID: session.AgentID, Kind: session.Kind, Title: session.Title}
		// The old Chat cursor is the best available historical read boundary.
		// Preserve it rather than making every old Topic newly unread.
		var legacyCursor int64
		if err := tx.QueryRowContext(ctx, "SELECT COALESCE(json_extract(data,'$.activity.finishedSequence'),?) FROM chats WHERE id=?", cursor, session.ChatID).Scan(&legacyCursor); err != nil {
			return err
		}
		for _, run := range runs {
			if activity.Title == "" {
				activity.Title = messagePreview(promptTitle(run))
			}
			stamp := run.CreatedAt
			message := lastMessage(run)
			failedWithoutReply := run.Status == "failed" && run.Error != "" && !strings.HasPrefix(message.key, "assistant:")
			if failedWithoutReply {
				message.preview = messagePreview(run.Error)
			}
			if (message.key != "user" || failedWithoutReply) && run.FinishedAt != "" {
				stamp = run.FinishedAt
			}
			parsed, err := time.Parse(time.RFC3339Nano, stamp)
			if err != nil {
				return err
			}
			stamp = parsed.UTC().Format(activityTime)
			if stamp >= activity.MessageAt {
				activity.Preview = message.preview
				activity.MessageAt = stamp
			}
			if !model.Active(run.Status) || run.Status == "unknown" {
				activity.UnreadSequence = legacyCursor
			}
			if !model.Active(run.Status) && run.FinishedAt != "" {
				activity.FinishedAt = run.FinishedAt
			}
		}
		if err := saveActivity(tx, activity); err != nil {
			return err
		}
	}
	return nil
}

func requestActivity(tx *sql.Tx, request model.Request) error {
	if request.Status != "pending" {
		return nil
	}
	var quietLocalDelegation bool
	if err := tx.QueryRow(`SELECT COALESCE(json_extract(data,'$.quiet'),0)=1 AND COALESCE(json_extract(data,'$.localDelegation'),0)=1
FROM runs WHERE id=?`, request.RunID).Scan(&quietLocalDelegation); err == nil && quietLocalDelegation {
		return nil
	}
	activity, err := Get[model.Conversation](context.Background(), tx, "SELECT activity FROM sessions WHERE id=?", request.SessionID)
	if err != nil {
		return err
	}
	activity.Preview = messagePreview(request.Title)
	activity.BackgroundOnly = false
	activity.MessageAt = time.Now().UTC().Format(activityTime)
	previousUnread := activity.UnreadSequence
	if err := tx.QueryRow("SELECT MAX(sequence) FROM events").Scan(&activity.UnreadSequence); err != nil {
		return err
	}
	if _, err := tx.Exec("UPDATE runs SET data=json_set(data,'$.unreadSequence',?,'$.previousUnreadSequence',?) WHERE id=?", activity.UnreadSequence, previousUnread, request.RunID); err != nil {
		return err
	}
	if _, err := tx.Exec("UPDATE requests SET data=json_set(data,'$.unreadSequence',?,'$.previousUnreadSequence',?) WHERE id=?", activity.UnreadSequence, previousUnread, request.ID); err != nil {
		return err
	}
	return saveActivity(tx, activity)
}
