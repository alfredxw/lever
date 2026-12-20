package app

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"lever/internal/model"
	"lever/internal/notes"
	"lever/internal/store"
)

var taskIDPattern = notes.IDPattern

// The caller holds notesMu for note-backed tasks.
func (a *App) openTaskSource(ctx context.Context, q store.Queryer, record model.TaskRecord, id, noteID string) (model.TaskNote, error) {
	return a.readBoardSource(ctx, q, record, id, noteID, true)
}

func (a *App) readBoardSource(ctx context.Context, q store.Queryer, record model.TaskRecord, id, noteID string, requireOpen bool) (model.TaskNote, error) {
	switch record {
	case model.TaskRecordExternal, model.TaskRecordWorkItem, model.TaskRecordAutomation:
		if record == model.TaskRecordAutomation && requireOpen {
			return model.TaskNote{}, invalid("Run an automation from its plan")
		}
		var status string
		err := q.QueryRowContext(ctx, "SELECT status FROM issues WHERE id=?", id).Scan(&status)
		if errors.Is(err, sql.ErrNoRows) && record == model.TaskRecordAutomation {
			var arDone bool
			err = q.QueryRowContext(ctx, "SELECT done FROM automation_runs WHERE id=? AND work_item=1 AND run_id IS NOT NULL", id).Scan(&arDone)
			if err == nil && arDone {
				status = string(model.IssueStatusDone)
			}
		}
		if errors.Is(err, sql.ErrNoRows) || (requireOpen && status == string(model.IssueStatusDone)) {
			return model.TaskNote{}, conflict("The task must be present and open")
		}
		return model.TaskNote{}, err
	case model.TaskRecordNote:
		catalog, err := a.readNotes(ctx)
		if err != nil {
			return model.TaskNote{}, err
		}
		if err := catalog.conflicts[noteID]; err != nil {
			return model.TaskNote{}, err
		}
		task := catalog.tasks[id]
		if task.NoteID == "" || task.NoteID != noteID || (requireOpen && task.Done) || task.Deleted {
			if catalog.notes[noteID].ID == "" && catalog.unavailable != nil {
				return model.TaskNote{}, catalog.unavailable
			}
			return model.TaskNote{}, conflict("The task must be present and open")
		}
		return catalog.notes[noteID], nil
	}
	return model.TaskNote{}, invalid("Choose a task")
}

type taskDelivery struct {
	Images      []NoteAsset    `json:"images,omitempty"`
	Task        *model.RunTask `json:"completionTask,omitempty"`
	noteTitle   string
	sourceID    string
	sourceTitle string
	origin      *model.RunLocation
}

// A task owns one Topic (either directly via issues.session_id — which also
// supports unified multi-task batch Topics — or via legacy session/chat taskId).
const taskSessions = `
SELECT s.id AS session_id,s.chat_id,
  COALESCE(NULLIF(json_extract(s.data,'$.agentId'),''),c.agent_id) AS agent_id,
  i.id AS task_id,
  COALESCE(NULLIF(json_extract(s.data,'$.createdAt'),''),i.updated_at) AS dispatched_at,
  CASE WHEN s.kind='topic' THEN 1 ELSE 0 END AS topic
FROM issues i
JOIN sessions s ON s.id=i.session_id
JOIN chats c ON c.id=s.chat_id
WHERE i.deleted=0 AND i.source_kind<>'automation' AND i.session_id IS NOT NULL
UNION ALL
SELECT s.id AS session_id,s.chat_id,json_extract(s.data,'$.agentId') AS agent_id,
  json_extract(s.data,'$.taskId') AS task_id,json_extract(s.data,'$.createdAt') AS dispatched_at,1 AS topic
FROM sessions s WHERE s.kind='topic' AND json_type(s.data,'$.taskId')='text'
UNION ALL
SELECT s.id,c.id,c.agent_id,json_extract(c.data,'$.taskId'),json_extract(c.data,'$.createdAt'),0
FROM chats c JOIN sessions s ON s.chat_id=c.id AND s.kind='main' WHERE json_type(c.data,'$.taskId')='text'`

func checkTaskUnlinked(ctx context.Context, q store.Queryer, id string) error {
	var returned bool
	_ = q.QueryRowContext(ctx, `SELECT EXISTS(
  SELECT 1 FROM issues WHERE id=? AND deleted=0 AND archived=0 AND status='todo' AND session_id IS NULL
)`, id).Scan(&returned)
	if returned {
		if running, rErr := taskHasUnfinishedRuns(ctx, q, id); rErr == nil && !running {
			return nil
		}
	}
	var linked bool
	if err := q.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM (`+taskSessions+`) WHERE task_id=?)`, id).Scan(&linked); err != nil {
		return err
	}
	if linked {
		return conflict("This task already has a conversation")
	}
	return nil
}

func prepareTaskHandoff(ctx context.Context, tx *sql.Tx, id string) error {
	var returned bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(
  SELECT 1 FROM issues i WHERE i.id=? AND i.deleted=0 AND i.archived=0 AND i.status='todo' AND i.session_id IS NULL
    AND EXISTS(SELECT 1 FROM (`+taskSessions+`) ts WHERE ts.task_id=i.id)
)`, id).Scan(&returned); err != nil {
		return err
	}
	if !returned {
		var linked bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM (`+taskSessions+`) WHERE task_id=?)`, id).Scan(&linked); err != nil {
			return err
		}
		if linked {
			return conflict("This task already has a conversation")
		}
		return nil
	}
	if running, err := taskHasUnfinishedRuns(ctx, tx, id); err != nil {
		return err
	} else if running {
		return conflict("Stop the previous execution or wait for it to finish before dispatching again")
	}
	if _, err := tx.ExecContext(ctx, "UPDATE sessions SET data=json_remove(data,'$.taskId') WHERE kind='topic' AND data->>'taskId'=?", id); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, "UPDATE chats SET data=json_remove(data,'$.taskId') WHERE data->>'taskId'=?", id)
	return err
}

func checkTaskNotClosed(ctx context.Context, q store.Queryer, id string) error {
	var closed bool
	if err := q.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM issues WHERE id=? AND archived=1 AND deleted=0)", id).Scan(&closed); err != nil {
		return err
	}
	if closed {
		return conflict("Reopen this task first")
	}
	return nil
}

func checkTaskInBoard(ctx context.Context, q store.Queryer, id string) error {
	var removed bool
	if err := q.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM issues WHERE id=? AND deleted=1)", id).Scan(&removed); err != nil {
		return err
	}
	if removed {
		return sql.ErrNoRows
	}
	return nil
}

func markTaskAccepted(ctx context.Context, tx *sql.Tx, id string) error {
	_, err := tx.ExecContext(ctx, `
UPDATE issues SET
  accepted = 1,
  status = CASE WHEN status='triage' THEN 'todo' ELSE status END,
  snoozed_until = 0,
  updated_at = ?
WHERE id = ?`, now(), id)
	return err
}

func clearTaskSnooze(ctx context.Context, tx *sql.Tx, id string) (bool, error) {
	result, err := tx.ExecContext(ctx, "UPDATE issues SET snoozed_until=0, updated_at=? WHERE id=? AND snoozed_until<>0", now(), id)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n > 0, err
}

const (
	worksChatTitle      = "Works"
	workItemsChatTitle  = "Work items"
	taskSourceChatTitle = "Task source"
)

func validateSelection(selection *model.Selection) error {
	if selection == nil {
		return nil
	}
	if len(selection.Model) > 4096 || strings.ContainsAny(selection.Model, "\x00\r\n") {
		return invalid("Invalid model")
	}
	if len(selection.Effort) > 200 || strings.ContainsAny(selection.Effort+selection.Permission, "\x00\r\n") || len(selection.Permission) > 200 {
		return invalid("Invalid runtime options")
	}
	if _, ok := model.NormalizeSpeed(selection.Speed); !ok {
		return invalid("Unsupported speed mode")
	}
	selection.SyncSpeed()
	return nil
}

func (a *App) acceptTask(ctx context.Context, tx *sql.Tx, record model.TaskRecord, input model.TaskDispatch) (taskDelivery, error) {
	note, err := a.openTaskSource(ctx, tx, record, input.TaskID, input.NoteID)
	if err != nil {
		return taskDelivery{}, err
	}
	if record == model.TaskRecordNote && note.ID != "" {
		if _, err := ensureNoteIssueTx(ctx, tx, note, input.TaskID); err != nil {
			return taskDelivery{}, err
		}
	}
	if err := prepareTaskHandoff(ctx, tx, input.TaskID); err != nil {
		return taskDelivery{}, err
	}
	if err := checkTaskNotClosed(ctx, tx, input.TaskID); err != nil {
		return taskDelivery{}, err
	}
	if note.ID != "" && note.Version != input.Version {
		return taskDelivery{}, conflict("The task note changed before dispatch")
	}
	if _, err := clearTaskSnooze(ctx, tx, input.TaskID); err != nil {
		return taskDelivery{}, err
	}
	if record == model.TaskRecordWorkItem {
		iss, err := getIssue(ctx, tx, input.TaskID, true)
		if err != nil {
			return taskDelivery{}, err
		}
		if _, err := tx.ExecContext(ctx, `
UPDATE issues SET assignee_agent_id=?, accepted=1, status='in_progress', snoozed_until=0, updated_at=?
WHERE id=?`, input.AgentID, now(), input.TaskID); err != nil {
			return taskDelivery{}, err
		}
		if err := store.Event(tx, model.Event{Type: "issues"}); err != nil {
			return taskDelivery{}, err
		}
		return taskDelivery{
			Task:   &model.RunTask{ID: input.TaskID, Record: record},
			origin: iss.Origin,
		}, nil
	}
	if record == model.TaskRecordExternal {
		var sourceID, sourceTitle string
		if err := tx.QueryRowContext(ctx, `
SELECT COALESCE(i.source_id,''), COALESCE(s.name,'')
FROM issues i LEFT JOIN task_sources s ON s.id=i.source_id
WHERE i.id=? AND i.source_kind='external'`, input.TaskID).Scan(&sourceID, &sourceTitle); err != nil {
			return taskDelivery{}, err
		}
		if _, err := tx.ExecContext(ctx, `
UPDATE issues SET
  assignee_agent_id = COALESCE(assignee_agent_id, ?),
  accepted = 1,
  status = 'in_progress',
  snoozed_until = 0,
  updated_at = ?
WHERE id = ?`, input.AgentID, now(), input.TaskID); err != nil {
			return taskDelivery{}, err
		}
		if err := store.Event(tx, model.Event{Type: "issues"}); err != nil {
			return taskDelivery{}, err
		}
		return taskDelivery{
			Task:        &model.RunTask{ID: input.TaskID, Record: record},
			sourceID:    sourceID,
			sourceTitle: strings.TrimSpace(sourceTitle),
		}, nil
	}
	if note.ID == "" {
		return taskDelivery{}, nil
	}
	delivery, err := noteDispatch(note, input.TaskID)
	if err != nil {
		return taskDelivery{}, err
	}
	delivery.noteTitle = note.Title
	if _, err := tx.ExecContext(ctx, `
UPDATE issues SET
  assignee_agent_id = COALESCE(assignee_agent_id, ?),
  status = 'in_progress',
  snoozed_until = 0,
  updated_at = ?
WHERE id = ?`, input.AgentID, now(), input.TaskID); err != nil {
		return taskDelivery{}, err
	}
	if err := store.Event(tx, model.Event{Type: "issues"}); err != nil {
		return taskDelivery{}, err
	}
	return delivery, nil
}

type taskDestination struct {
	chat         model.Chat
	operation    string
	source       string
	title        string
	noteID       string
	taskSourceID string
	taskID       string
}

func resolveTaskDestination(ctx context.Context, q store.Queryer, mode model.TaskChatMode, record model.TaskRecord, task model.TaskDispatch, delivery taskDelivery) (taskDestination, error) {
	if record == model.TaskRecordNote {
		chat, err := explicitNoteHandoverChat(ctx, q, task)
		if err != nil {
			return taskDestination{}, err
		}
		if chat.ID != "" {
			return taskDestination{chat: chat, operation: "topic"}, nil
		}
	}
	switch mode {
	case model.TaskChatModeNewChat:
		return taskDestination{
			operation: "main",
			source:    "task",
			title:     task.Title,
			taskID:    task.TaskID,
		}, nil
	case model.TaskChatModeBySource:
		switch record {
		case model.TaskRecordNote:
			chat, err := noteDedicatedChat(ctx, q, task.AgentID, task.NoteID)
			return taskDestination{
				chat:      chat,
				operation: "topic",
				source:    "note",
				title:     delivery.noteTitle,
				noteID:    task.NoteID,
			}, err
		case model.TaskRecordExternal:
			chat, err := store.Get[model.Chat](ctx, q, `SELECT data FROM chats
WHERE agent_id=? AND json_type(data,'$.taskSourceId')='text' AND json_extract(data,'$.taskSourceId')=?`, task.AgentID, delivery.sourceID)
			if errors.Is(err, sql.ErrNoRows) {
				err = nil
			}
			title := delivery.sourceTitle
			if title == "" {
				title = taskSourceChatTitle
			}
			return taskDestination{
				chat:         chat,
				operation:    "topic",
				source:       "taskSource",
				title:        title,
				taskSourceID: delivery.sourceID,
			}, err
		case model.TaskRecordWorkItem:
			chat, err := store.Get[model.Chat](ctx, q, `SELECT data FROM chats
WHERE agent_id=? AND json_extract(data,'$.source')='workItem'`, task.AgentID)
			if errors.Is(err, sql.ErrNoRows) {
				err = nil
			}
			return taskDestination{
				chat:      chat,
				operation: "topic",
				source:    "workItem",
				title:     workItemsChatTitle,
			}, err
		default:
			return taskDestination{
				operation: "main",
				source:    "task",
				title:     task.Title,
				taskID:    task.TaskID,
			}, nil
		}
	default:
		chat, err := store.Get[model.Chat](ctx, q, `SELECT data FROM chats
WHERE agent_id=? AND json_extract(data,'$.source')='works'`, task.AgentID)
		if errors.Is(err, sql.ErrNoRows) {
			err = nil
		}
		return taskDestination{
			chat:      chat,
			operation: "topic",
			source:    "works",
			title:     worksChatTitle,
		}, err
	}
}

func resolveBatchTaskDestination(ctx context.Context, q store.Queryer, agentID string) (taskDestination, error) {
	chat, err := store.Get[model.Chat](ctx, q, `SELECT data FROM chats
WHERE agent_id=? AND json_extract(data,'$.source')='works'`, agentID)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return taskDestination{
		chat:      chat,
		operation: "topic",
		source:    "works",
		title:     worksChatTitle,
	}, err
}

func originConversationReference(ctx context.Context, q store.Queryer, origin *model.RunLocation) (*model.Reference, error) {
	if origin == nil {
		return nil, nil
	}
	return conversationReference(ctx, q, origin.SessionID)
}

func conversationReference(ctx context.Context, q store.Queryer, sessionID string) (*model.Reference, error) {
	if !notes.IDPattern.MatchString(sessionID) {
		return nil, nil
	}
	var kind, sessionTitle, chatTitle string
	err := q.QueryRowContext(ctx, `SELECT s.kind,
COALESCE(NULLIF(json_extract(s.data,'$.title'),''), NULLIF(json_extract(s.activity,'$.title'),''), ''),
COALESCE(json_extract(c.data,'$.title'),'')
FROM sessions s JOIN chats c ON c.id=s.chat_id WHERE s.id=?`, sessionID).Scan(&kind, &sessionTitle, &chatTitle)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if kind == "topic" && strings.TrimSpace(sessionTitle) == "" {
		first, firstErr := store.Get[model.Run](ctx, q, `SELECT data FROM runs
WHERE session_id=? AND status NOT IN ('queued','steering','steered','cancelled')
ORDER BY sequence LIMIT 1`, sessionID)
		if firstErr == nil {
			sessionTitle = store.ChatTitle(first)
		} else if !errors.Is(firstErr, sql.ErrNoRows) {
			return nil, firstErr
		}
	}
	clip := func(s string) string {
		s = strings.Join(strings.Fields(s), " ")
		runes := []rune(s)
		if len(runes) > 120 {
			return string(runes[:120])
		}
		return s
	}
	ref := model.Reference{ID: sessionID}
	switch kind {
	case "topic":
		ref.Kind = "topic"
		ref.Name = clip(sessionTitle)
		if ref.Name == "" {
			ref.Name = clip(chatTitle)
		}
		if ref.Name == "" {
			ref.Name = "Origin topic"
		}
	case "main":
		ref.Kind = "chat"
		ref.Name = clip(chatTitle)
		if ref.Name == "" {
			ref.Name = "Origin chat"
		}
	default:
		return nil, nil
	}
	return &ref, nil
}

func taskMessage(text, note string) string {
	if note == "" {
		return text
	}
	return text + "\n\n" + note
}

func checkTaskCompletable(ctx context.Context, tx *sql.Tx, id string) error {
	if err := checkTaskNotClosed(ctx, tx, id); err != nil {
		return err
	}
	running, err := taskHasUnfinishedRuns(ctx, tx, id)
	if err == nil && running {
		return conflict("Wait for the task's Agent to finish before marking it complete")
	}
	return err
}

func taskHasUnfinishedRuns(ctx context.Context, q store.Queryer, id string) (bool, error) {
	var running bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS(
SELECT 1 FROM (`+taskSessions+`) s JOIN runs r USING(session_id)
WHERE s.task_id=?
AND r.status IN ('starting','running','waiting_user','cancelling','unknown','paused','queued','steering'))`, id).Scan(&running)
	return running, err
}

func (a *App) LocateTask(ctx context.Context, taskID string) (model.TaskLocation, error) {
	if err := checkTaskInBoard(ctx, a.Store.DB, taskID); err != nil {
		return model.TaskLocation{}, err
	}
	var sourceKind, noteID string
	err := a.Store.DB.QueryRowContext(ctx, "SELECT source_kind, note_id FROM issues WHERE id=? AND deleted=0", taskID).Scan(&sourceKind, &noteID)
	if err == nil && sourceKind != string(model.IssueSourceNote) {
		return model.TaskLocation{Record: issueRecordKind(model.IssueSourceKind(sourceKind))}, nil
	}
	if errors.Is(err, sql.ErrNoRows) {
		// Check unmigrated automation fire fallback.
		var autoExists bool
		if a.Store.DB.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM automation_runs WHERE id=? AND run_id IS NOT NULL AND work_item=1)", taskID).Scan(&autoExists) == nil && autoExists {
			return model.TaskLocation{Record: model.TaskRecordAutomation}, nil
		}
	} else if err != nil {
		return model.TaskLocation{}, err
	}
	a.notesMu.Lock()
	defer a.notesMu.Unlock()
	catalog, err := a.readNotes(ctx)
	if err != nil {
		return model.TaskLocation{}, err
	}
	if task, ok := catalog.tasks[taskID]; ok && !task.Deleted {
		if err := catalog.conflicts[task.NoteID]; err != nil {
			return model.TaskLocation{}, err
		}
		return model.TaskLocation{Record: model.TaskRecordNote, NoteID: task.NoteID}, nil
	}
	return model.TaskLocation{}, sql.ErrNoRows
}
