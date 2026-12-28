package app

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"lever/internal/model"
	"lever/internal/notes"
	"lever/internal/provider"
	"lever/internal/store"
)

const (
	maxIssueLocalNoteBytes = 16 << 10
	maxTaskWorkflowBatch   = 200
	maxTaskSnoozeWindow    = 366 * 24 * time.Hour
)

func validateTaskSnoozeUntil(snoozedUntil int64, now time.Time) error {
	nowMs := now.UnixMilli()
	maxMs := now.Add(maxTaskSnoozeWindow).UnixMilli()
	if snoozedUntil <= nowMs || snoozedUntil > maxMs {
		return invalid("Choose a future snooze time within a year")
	}
	return nil
}

var issueProjectionCTE = `
WITH task_sess AS (` + taskSessions + `),
non_auto_exec AS (
  SELECT ts.task_id,
    json_object(
      'taskId', ts.task_id,
      'noteId', i2.note_id,
      'record', CASE i2.source_kind WHEN 'manual' THEN 'workItem' WHEN 'external' THEN 'external' ELSE 'note' END,
      'chatId', ts.chat_id,
      'agentId', ts.agent_id,
      'sessionId', ts.session_id,
      'runId', COALESCE(r.id,''),
      'status', COALESCE(r.status,''),
      'dispatchedAt', ts.dispatched_at,
      'topic', json(IIF(ts.topic,'true','false')),
      'activityAt', COALESCE(NULLIF(json_extract(r.data,'$.finishedAt'),''),NULLIF(json_extract(r.data,'$.startedAt'),''),json_extract(r.data,'$.createdAt')),
      'replyCount', CASE WHEN ts.session_id <> '' THEN MAX(0, (
        SELECT COUNT(*) - 1 FROM runs sr
        WHERE sr.session_id = ts.session_id AND sr.position IS NOT NULL
          AND sr.status NOT IN ('queued','steering','steered','cancelled')
          AND NOT COALESCE(json_extract(sr.data,'$.superseded'),0)
      )) ELSE 0 END,
      ` + resultReadSQL("r.data") + `
      'sessionRead', ` + sessionReadSQL + `,
      'sessionCleared', ` + sessionClearedSQL + `,
      'done', json(CASE WHEN i2.status='done' THEN 'true' ELSE 'false' END)
    ) AS exec_json
  FROM task_sess ts
  JOIN issues i2 ON i2.id = ts.task_id AND i2.deleted = 0 AND i2.source_kind <> 'automation'
  LEFT JOIN sessions s ON s.id = ts.session_id
  LEFT JOIN runs r ON r.id = (
    SELECT id FROM runs WHERE session_id = ts.session_id AND position IS NOT NULL
      AND status NOT IN ('steering','steered','cancelled')
      AND json_extract(data,'$.automationId') IS NULL
    ORDER BY CASE WHEN status IN ('starting','running','waiting_user','cancelling','unknown') THEN 0 ELSE 1 END,
      position DESC LIMIT 1
  )
  GROUP BY ts.task_id
),
auto_exec AS (
  SELECT ar.id AS task_id, json_object(
    'automationId', ar.automation_id, 'title', ar.name, 'taskId', ar.id, 'record', 'automation',
    'topic', json(CASE WHEN s.kind='topic' THEN 'true' ELSE 'false' END),
    'chatId', COALESCE(lr.chat_id, r.chat_id),
    'sessionId', COALESCE(lr.session_id, r.session_id),
    'agentId', COALESCE(lr.agent_id, r.agent_id),
    'runId', COALESCE(lr.id, r.id),
    'status', COALESCE(lr.status, r.status),
    'dispatchedAt', ar.created_at,
    'activityAt', COALESCE(NULLIF(json_extract(COALESCE(lr.data, r.data),'$.finishedAt'),''),NULLIF(json_extract(COALESCE(lr.data, r.data),'$.startedAt'),''),ar.created_at),
    'notificationState',` + automationNotificationStateSQL("lr") + `,
    'explicitNotify',` + explicitNotifySQL("lr") + `,
    'replyCount',` + automationReplyCount + `,
    ` + resultReadSQL("lr.data") + `
    'sessionRead',` + sessionReadSQL + `,
    'sessionCleared',` + sessionClearedSQL + `,
    'done', json(CASE ar.done WHEN 1 THEN 'true' ELSE 'false' END)
  ) AS exec_json
  ` + automationCycleJoin + `
  WHERE r.id IS NOT NULL AND ar.work_item = 1
),
unique_project_agent AS (
  SELECT json_extract(a.data,'$.profile.projectId') AS project_id,
         lower(trim(json_extract(p.data,'$.name'))) AS project_name_norm,
         MIN(a.id) AS agent_id
  FROM agents a
  JOIN projects p ON p.id = json_extract(a.data,'$.profile.projectId')
  WHERE coalesce(json_extract(a.data,'$.archived'),0) = 0
    AND coalesce(json_extract(a.data,'$.profile.projectId'),'') <> ''
  GROUP BY project_id
  HAVING COUNT(*) = 1
)
`

const issueSelectColumns = `
  i.id, i.source_kind, COALESCE(i.source_id,''), COALESCE(s.name,''), COALESCE(s.plugin_id,''), COALESCE(s.contribution_id,''),
  COALESCE(NULLIF(s.default_agent_id,''), upa_src.agent_id, upa_proj.agent_id, ''), COALESCE(s.intake_mode,''),
  COALESCE(i.external_id,''), i.external_ref, i.external_url, i.external_kind, i.external_state, i.in_scope,
  i.note_id, i.note_task_id, i.automation_id, i.origin_json,
  i.title, i.body, i.summary, i.local_note, i.meta_json, i.project,
  i.status, COALESCE(i.resolution,''), COALESCE(i.decision_reason,''), COALESCE(i.duplicate_of_issue_id,''), COALESCE(i.resolved_at,''),
  i.priority, COALESCE(i.assignee_agent_id,''), i.created_by_agent_id,
  i.due_at, i.due_date, i.local_due_override, i.remind_offsets_json,
  i.snoozed_until, i.archived, i.created_at, i.updated_at,
  COALESCE(nae.exec_json, ae.exec_json, ''),
  CASE WHEN i.status = 'todo' AND i.archived = 0 AND i.session_id IS NULL AND COALESCE(nae.exec_json, ae.exec_json) IS NOT NULL THEN 1 ELSE 0 END
`

const issueFromJoins = `
FROM issues i
LEFT JOIN task_sources s ON s.id = i.source_id
LEFT JOIN unique_project_agent upa_src ON COALESCE(s.project_id,'') <> '' AND upa_src.project_id = s.project_id
LEFT JOIN unique_project_agent upa_proj ON i.project <> '' AND upa_proj.project_name_norm = lower(trim(i.project))
LEFT JOIN non_auto_exec nae ON nae.task_id = i.id AND i.source_kind <> 'automation'
LEFT JOIN auto_exec ae ON ae.task_id = i.id AND i.source_kind = 'automation'
`

const issueVisibleWhere = `
i.deleted = 0 AND (
  i.source_kind <> 'external'
  OR (s.id IS NOT NULL AND s.status <> 'removed' AND i.in_scope = 1 AND (s.sync_kind = 'both' OR s.sync_kind = i.external_kind))
  OR i.accepted = 1
  OR i.status IN ('in_progress','in_review','done','cancelled')
  OR i.archived = 1
  OR i.snoozed_until > 0
  OR i.local_note <> ''
  OR i.local_due_override = 1
  OR i.priority <> ''
  OR EXISTS(SELECT 1 FROM (` + taskSessions + `) ts WHERE ts.task_id = i.id)
)`

func computeIssueBoardStatus(iss model.Issue) model.IssueBoardStatus {
	if iss.Archived {
		return model.IssueBoardStatusArchived
	}
	if iss.Status == model.IssueStatusCancelled {
		return model.IssueBoardStatusCancelled
	}
	if iss.ReturnedTodo {
		if iss.Done {
			return model.IssueBoardStatusDone
		}
		return model.IssueBoardStatusTodo
	}
	if iss.Execution != nil {
		switch iss.Execution.Status {
		case "queued", "starting", "running", "cancelling":
			return model.IssueBoardStatusRunning
		case "waiting_user", "unknown":
			return model.IssueBoardStatusAttention
		}
	}
	if iss.Done {
		return model.IssueBoardStatusDone
	}
	if iss.Execution != nil {
		if iss.Execution.Status == "completed" {
			return model.IssueBoardStatusReview
		}
		return model.IssueBoardStatusAttention
	}
	if iss.Status == model.IssueStatusTriage {
		return model.IssueBoardStatusTriage
	}
	return model.IssueBoardStatusTodo
}

func scanIssueRow(scanner interface{ Scan(...any) error }, includeBody bool) (model.Issue, error) {
	var (
		iss          model.Issue
		sourceKind   string
		intakeMode   string
		inScope      int
		originRaw    string
		body         string
		metaRaw      string
		status       string
		priority     string
		localDue     int
		remindRaw    sql.NullString
		archived     int
		execRaw      string
		returnedTodo int
	)
	if err := scanner.Scan(
		&iss.ID, &sourceKind, &iss.SourceID, &iss.SourceName, &iss.PluginID, &iss.ContributionID,
		&iss.DefaultAgentID, &intakeMode,
		&iss.ExternalID, &iss.ExternalRef, &iss.ExternalURL, &iss.ExternalKind, &iss.ExternalState, &inScope,
		&iss.NoteID, &iss.NoteTaskID, &iss.AutomationID, &originRaw,
		&iss.Title, &body, &iss.Summary, &iss.LocalNote, &metaRaw, &iss.Project,
		&status, &iss.Resolution, &iss.DecisionReason, &iss.DuplicateOfIssueID, &iss.ResolvedAt,
		&priority, &iss.AssigneeAgentID, &iss.CreatedByAgentID,
		&iss.DueAt, &iss.DueDate, &localDue, &remindRaw,
		&iss.SnoozedUntil, &archived, &iss.CreatedAt, &iss.UpdatedAt,
		&execRaw, &returnedTodo,
	); err != nil {
		return iss, err
	}
	iss.SourceKind = model.IssueSourceKind(sourceKind)
	iss.Status = model.IssueStatus(status)
	iss.Priority = model.WorkItemPriority(priority)
	iss.LocalDueOverride = localDue != 0
	iss.Archived = archived != 0
	iss.Done = iss.Status == model.IssueStatusDone
	iss.ReturnedTodo = returnedTodo != 0
	if includeBody || iss.SourceKind != model.IssueSourceExternal {
		iss.Body = body
	}
	if iss.Summary == "" && body != "" {
		runes := []rune(body)
		if len(runes) > 512 {
			iss.Summary = string(runes[:512])
		} else {
			iss.Summary = body
		}
	}
	if originRaw != "" {
		var loc model.RunLocation
		if json.Unmarshal([]byte(originRaw), &loc) == nil && loc.RunID != "" {
			iss.Origin = &loc
		}
	}
	if metaRaw != "" && metaRaw != "[]" {
		_ = json.Unmarshal([]byte(metaRaw), &iss.Meta)
	}
	if remindRaw.Valid && strings.TrimSpace(remindRaw.String) != "" {
		var offsets []int
		if json.Unmarshal([]byte(remindRaw.String), &offsets) == nil {
			if offsets == nil {
				offsets = []int{}
			}
			iss.RemindOffsets = &offsets
		}
	}
	if execRaw != "" {
		var exec model.TaskExecution
		if json.Unmarshal([]byte(execRaw), &exec) == nil && exec.TaskID != "" {
			iss.Execution = &exec
		}
	}
	switch iss.SourceKind {
	case model.IssueSourceExternal:
		iss.Source = cmp.Or(iss.ContributionID, "external")
	case model.IssueSourceNote:
		iss.Source = "written"
	case model.IssueSourceAutomation:
		iss.Source = "automation"
	default:
		if iss.CreatedByAgentID != "" {
			iss.Source = "agent"
		} else {
			iss.Source = "workItem"
		}
	}
	iss.BoardStatus = computeIssueBoardStatus(iss)
	return iss, nil
}

func (a *App) Issues(ctx context.Context) ([]model.Issue, error) {
	a.reconcileNoteIssues(ctx)
	rows, err := a.Store.ReadDB().QueryContext(ctx,
		issueProjectionCTE+`SELECT `+issueSelectColumns+issueFromJoins+`WHERE `+issueVisibleWhere+` ORDER BY i.rowid DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.Issue{}
	for rows.Next() {
		iss, err := scanIssueRow(rows, true)
		if err != nil {
			return nil, err
		}
		out = append(out, iss)
	}
	return out, rows.Err()
}

func (a *App) Issue(ctx context.Context, id string) (model.Issue, error) {
	var sourceKind string
	if err := a.Store.ReadDB().QueryRowContext(ctx, "SELECT source_kind FROM issues WHERE id=? AND deleted=0", id).Scan(&sourceKind); err == nil && sourceKind == string(model.IssueSourceNote) {
		a.reconcileNoteIssues(ctx)
	}
	return getIssue(ctx, a.Store.ReadDB(), id, true)
}

func getIssue(ctx context.Context, q store.Queryer, id string, includeBody bool) (model.Issue, error) {
	row := q.QueryRowContext(ctx,
		issueProjectionCTE+`SELECT `+issueSelectColumns+issueFromJoins+`WHERE i.id = ? AND i.deleted = 0`, id)
	return scanIssueRow(row, includeBody)
}

func checkWorkItemAgent(ctx context.Context, q store.Queryer, agentID string) error {
	agent, err := store.Get[model.Agent](ctx, q, "SELECT data FROM agents WHERE id=?", agentID)
	if err != nil {
		return err
	}
	if agent.Archived {
		return conflict("The Agent is archived")
	}
	return nil
}

func validateWorkItemTitle(title string) error {
	if title == "" || utf8.RuneCountInString(title) > 80 || strings.ContainsAny(title, "\r\n\x00") {
		return invalid("Enter a single-line title up to 80 characters")
	}
	return nil
}

func validateWorkItemBody(body string) error {
	if len(body) > 32<<10 || strings.ContainsRune(body, 0) {
		return invalid("Enter a description up to 32 KiB")
	}
	return nil
}

func validateWorkItemPriority(priority model.WorkItemPriority) error {
	switch priority {
	case "", model.WorkItemPriorityUrgent, model.WorkItemPriorityHigh, model.WorkItemPriorityMedium, model.WorkItemPriorityLow:
		return nil
	default:
		return invalid("Choose a valid priority")
	}
}

func setIssueDoneTx(ctx context.Context, tx *sql.Tx, id string, done bool) error {
	var status string
	var snoozed int64
	if err := tx.QueryRowContext(ctx, "SELECT status, snoozed_until FROM issues WHERE id=? AND deleted=0", id).Scan(&status, &snoozed); err != nil {
		return err
	}
	current := status == string(model.IssueStatusDone)
	if current == done {
		return nil
	}
	if done {
		if err := checkTaskCompletable(ctx, tx, id); err != nil {
			return err
		}
	}
	nextStatus := model.IssueStatusTodo
	nextSnooze := snoozed
	if done {
		nextStatus = model.IssueStatusDone
		nextSnooze = 0
	}
	if _, err := tx.ExecContext(ctx, "UPDATE issues SET status=?, snoozed_until=?, updated_at=? WHERE id=?", nextStatus, nextSnooze, now(), id); err != nil {
		return err
	}
	return store.Event(tx, model.Event{Type: "issues"})
}

// migrateNoteIssuesOnce promotes only historical Note task blocks that were
// already referenced by sessions, triage, deadlines, or the task queue so
// existing active note tasks remain visible without scanning notes on load.
// Once complete, it drops the 5 superseded v0.3.x Works tables if present.
func (a *App) migrateNoteIssuesOnce(ctx context.Context) error {
	var done string
	err := a.Store.ReadDB().QueryRowContext(ctx, "SELECT value FROM settings WHERE key=?", store.WorksNoteIssuesMigratedKey).Scan(&done)
	if err == nil && done == "1" {
		// Only open a DDL write transaction when at least one legacy table
		// actually remains, avoiding 5x DROP TABLE IF EXISTS on every boot.
		for _, table := range []string{"task_triage", "task_deadlines", "task_queue", "work_items", "work_runs"} {
			exists, tErr := store.TableExists(a.Store.ReadDB(), table)
			if tErr != nil {
				return tErr
			}
			if exists {
				return a.Store.DropLegacyWorksTables(ctx)
			}
		}
		return nil
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	hasTriage, err := store.TableExists(a.Store.DB, "task_triage")
	if err != nil {
		return err
	}
	hasDeadlines, err := store.TableExists(a.Store.DB, "task_deadlines")
	if err != nil {
		return err
	}
	hasQueue, err := store.TableExists(a.Store.DB, "task_queue")
	if err != nil {
		return err
	}

	unions := []string{
		"SELECT json_extract(data,'$.taskId') AS task_id FROM sessions WHERE json_type(data,'$.taskId')='text'",
		"SELECT json_extract(data,'$.taskId') AS task_id FROM chats WHERE json_type(data,'$.taskId')='text'",
	}
	if hasTriage {
		unions = append(unions, "SELECT task_id FROM task_triage")
	}
	if hasDeadlines {
		unions = append(unions, "SELECT task_id FROM task_deadlines")
	}
	if hasQueue {
		unions = append(unions, "SELECT task_id FROM task_queue")
	}

	referenced, err := store.List[string](ctx, a.Store.DB, `
SELECT json_quote(task_id) FROM (
  `+strings.Join(unions, "\n  UNION ")+`
) WHERE task_id IS NOT NULL AND task_id <> ''
  AND NOT EXISTS(SELECT 1 FROM issues i WHERE i.id = task_id)`)
	if err != nil {
		return err
	}
	if len(referenced) == 0 {
		if err := a.Store.Write(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, "INSERT OR REPLACE INTO settings(key,value) VALUES(?, '1')", store.WorksNoteIssuesMigratedKey)
			return err
		}); err != nil {
			return err
		}
		return a.Store.DropLegacyWorksTables(ctx)
	}
	want := make(map[string]bool, len(referenced))
	for _, id := range referenced {
		want[id] = true
	}

	a.notesMu.Lock()
	catalog, noteErr := a.readNotes(ctx)
	a.notesMu.Unlock()
	if noteErr != nil && len(catalog.summaries) == 0 {
		// Leave migration pending if notes directory is temporarily offline.
		return nil
	}

	nowISO := now()
	if err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		for _, summary := range catalog.summaries {
			if summary.State == model.TaskNoteDeleted || summary.Conflict != "" {
				continue
			}
			for _, task := range catalog.noteTasks[summary.ID] {
				if !want[task.ID] {
					continue
				}
				status := model.IssueStatusTodo
				if task.Done {
					status = model.IssueStatusDone
				}
				var closed, accepted int
				var disposition string
				var triageSnooze int64
				if hasTriage {
					_ = tx.QueryRowContext(ctx, "SELECT accepted, closed, disposition, snoozed_until FROM task_triage WHERE task_id=?", task.ID).
						Scan(&accepted, &closed, &disposition, &triageSnooze)
				}
				var dueAt, firedDueAt, deadlineSnooze int64
				var dueDate string
				var remindRaw sql.NullString
				var firedRaw = "[]"
				if hasDeadlines {
					if qErr := tx.QueryRowContext(ctx, "SELECT due_at, due_date, remind_offsets_json, fired_due_at, fired_offsets_json, snoozed_until FROM task_deadlines WHERE task_id=?", task.ID).
						Scan(&dueAt, &dueDate, &remindRaw, &firedDueAt, &firedRaw, &deadlineSnooze); errors.Is(qErr, sql.ErrNoRows) {
						firedRaw = "[]"
					}
				}
				deleted := 0
				if disposition == "deleted" {
					deleted = 1
				}
				snoozed := max(triageSnooze, deadlineSnooze)
				project := cmp.Or(task.Repository, summary.Project)
				var assignee sql.NullString
				if task.AgentID != "" {
					var exists string
					if tx.QueryRowContext(ctx, "SELECT id FROM agents WHERE id=?", task.AgentID).Scan(&exists) == nil {
						assignee = sql.NullString{String: exists, Valid: true}
					}
				}
				if _, err := tx.ExecContext(ctx, `
INSERT INTO issues(
  id, source_kind, note_id, note_task_id, title, project, status, assignee_agent_id,
  due_at, due_date, local_due_override, remind_offsets_json, fired_due_at, fired_offsets_json,
  snoozed_until, archived, deleted, created_at, updated_at
) VALUES(?, 'note', ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(id) DO NOTHING`,
					task.ID, summary.ID, task.ID, clipIssueTitle(task.Title), project, status, assignee,
					dueAt, dueDate, boolInt(dueAt > 0), remindRaw, firedDueAt, cmp.Or(firedRaw, "[]"),
					snoozed, closed, deleted, nowISO, nowISO,
				); err != nil {
					return err
				}
			}
		}
		_, err := tx.ExecContext(ctx, "INSERT OR REPLACE INTO settings(key,value) VALUES(?, '1')", store.WorksNoteIssuesMigratedKey)
		return err
	}); err != nil {
		return err
	}
	return a.Store.DropLegacyWorksTables(ctx)
}

func boolInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

func clipIssueTitle(s string) string {
	s = strings.Join(strings.Fields(strings.TrimSpace(s)), " ")
	if s == "" {
		return "Untitled"
	}
	r := []rune(s)
	if len(r) > 80 {
		return string(r[:80])
	}
	return s
}

func summaryOf(body string) string {
	r := []rune(strings.TrimSpace(body))
	if len(r) > 512 {
		return string(r[:512])
	}
	return string(r)
}

func ensureNoteIssueTx(ctx context.Context, tx *sql.Tx, note model.TaskNote, taskID string) (model.Issue, error) {
	existing, err := getIssue(ctx, tx, taskID, true)
	if err == nil {
		return existing, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return model.Issue{}, err
	}
	var matched *notes.Task
	for _, item := range notes.Tasks(note.Markdown) {
		if item.ID == taskID {
			t := item
			matched = &t
			break
		}
	}
	if matched == nil {
		return model.Issue{}, conflict("The task must be present in the note")
	}
	title := clipIssueTitle(matched.Title)
	body := strings.TrimSpace(notes.Text(note.Markdown, taskID))
	status := model.IssueStatusTodo
	if matched.Done {
		status = model.IssueStatusDone
	}
	var assignee sql.NullString
	if matched.AgentID != "" {
		var validAgent string
		if tx.QueryRowContext(ctx, "SELECT id FROM agents WHERE id=? AND coalesce(json_extract(data,'$.archived'),0)=0", matched.AgentID).Scan(&validAgent) == nil {
			assignee = sql.NullString{String: validAgent, Valid: true}
		}
	}
	project := note.Project
	if matched.Repository != "" {
		project = matched.Repository
	}
	ts := now()
	if _, err := tx.ExecContext(ctx, `
INSERT INTO issues(
  id, source_kind, note_id, note_task_id, title, body, summary, project, status, assignee_agent_id, created_at, updated_at
) VALUES(?, 'note', ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(id) DO UPDATE SET
  deleted = 0,
  delete_reason = '',
  note_id = excluded.note_id,
  note_task_id = excluded.note_task_id,
  title = excluded.title,
  body = excluded.body,
  summary = excluded.summary,
  project = excluded.project,
  updated_at = excluded.updated_at`,
		taskID, note.ID, taskID, title, body, summaryOf(body), project, status, assignee, ts, ts,
	); err != nil {
		return model.Issue{}, err
	}
	if err := store.Event(tx, model.Event{Type: "issues"}); err != nil {
		return model.Issue{}, err
	}
	return getIssue(ctx, tx, taskID, true)
}

func isAutomationOriginRun(ctx context.Context, q store.Queryer, automationID, parentRunID string) bool {
	if strings.TrimSpace(automationID) != "" {
		return true
	}
	cur := strings.TrimSpace(parentRunID)
	for depth := 0; depth < model.MaxDelegationHops && cur != ""; depth++ {
		if strings.HasPrefix(cur, "remote:") {
			return false
		}
		var autoID, nextParent string
		err := q.QueryRowContext(ctx, `
SELECT COALESCE(json_extract(r.data,'$.automationId'),''), COALESCE(json_extract(s.data,'$.parentRunId'),'')
FROM runs r JOIN sessions s ON s.id = r.session_id
WHERE r.id = ?`, cur).Scan(&autoID, &nextParent)
		if err != nil {
			return false
		}
		if strings.TrimSpace(autoID) != "" {
			return true
		}
		if nextParent == cur {
			break
		}
		cur = strings.TrimSpace(nextParent)
	}
	return false
}

func (a *App) CreateAgentIssue(ctx context.Context, agentID string, origin *model.RunLocation, input model.WorkItemInput) (model.Issue, error) {
	input.Title = strings.TrimSpace(input.Title)
	input.Body = strings.TrimSpace(input.Body)
	input.LocalNote = strings.TrimSpace(input.LocalNote)
	input.Project = strings.TrimSpace(input.Project)
	input.Priority = model.WorkItemPriority(strings.TrimSpace(string(input.Priority)))
	input.Status = model.IssueStatus(strings.TrimSpace(string(input.Status)))
	input.RequestKey = strings.TrimSpace(input.RequestKey)
	var out model.Issue
	if err := validateWorkItemTitle(input.Title); err != nil {
		return out, err
	}
	if err := validateWorkItemBody(input.Body); err != nil {
		return out, err
	}
	if len(input.LocalNote) > maxIssueLocalNoteBytes || strings.ContainsRune(input.LocalNote, 0) {
		return out, invalid("Keep the local note within 16 KiB")
	}
	if input.Project != "" && !validTaskLabel(input.Project) {
		return out, invalid("Enter a project name up to 100 characters")
	}
	if err := validateWorkItemPriority(input.Priority); err != nil {
		return out, err
	}
	if input.Status == "" {
		input.Status = model.IssueStatusTodo
	}
	if input.Status != model.IssueStatusTriage && input.Status != model.IssueStatusTodo {
		return out, invalid("New issues must start in Triage or To-do")
	}
	if len(input.RequestKey) > 100 || strings.ContainsAny(input.RequestKey, "\r\n\x00") {
		return out, invalid("Use a request key up to 100 bytes")
	}
	scope := "agent:" + agentID
	if origin != nil {
		scope = "run:" + origin.RunID
	}
	digest := hash(input)
	err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		if err := checkWorkItemAgent(ctx, tx, agentID); err != nil {
			return err
		}
		if input.RequestKey != "" {
			var id, existingHash string
			var deleted int
			err := tx.QueryRowContext(ctx, "SELECT id, input_hash, deleted FROM issues WHERE dedupe_scope=? AND dedupe_key=?", scope, input.RequestKey).Scan(&id, &existingHash, &deleted)
			switch {
			case err == nil && existingHash != digest:
				return conflict("This request key already belongs to a different work item")
			case err == nil && deleted != 0:
				return conflict("This work item was deleted from Works")
			case err == nil:
				out, err = getIssue(ctx, tx, id, true)
				return err
			case !errors.Is(err, sql.ErrNoRows):
				return err
			}
		}
		id := ID()
		ts := now()
		originRunID := ""
		originJSON := ""
		if origin != nil {
			originRunID = origin.RunID
			originJSON = store.JSON(origin)
		}
		var dedupeKey any
		if input.RequestKey != "" {
			dedupeKey = input.RequestKey
		}
		if _, err := tx.ExecContext(ctx, `
INSERT INTO issues(
  id, source_kind, origin_run_id, origin_json, dedupe_scope, dedupe_key, input_hash,
  title, body, summary, local_note, project, status, priority, assignee_agent_id, created_by_agent_id,
  accepted, created_at, updated_at
) VALUES(?, 'manual', ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			id, originRunID, originJSON, scope, dedupeKey, digest,
			input.Title, input.Body, summaryOf(input.Body), input.LocalNote, input.Project,
			input.Status, input.Priority, agentID, agentID,
			boolInt(input.Status != model.IssueStatusTriage), ts, ts,
		); err != nil {
			return err
		}
		if err := store.Event(tx, model.Event{Type: "issues"}); err != nil {
			return err
		}
		var err error
		out, err = getIssue(ctx, tx, id, true)
		return err
	})
	return out, err
}

func (a *App) CreateAgentIssueCLI(ctx context.Context, authHeader string, input model.WorkItemInput) (model.Issue, error) {
	owner := a.activeExecutionByToken(authHeader)
	if owner == nil {
		return model.Issue{}, &Error{Status: http.StatusUnauthorized, Message: "Invalid or expired execution capability"}
	}
	owner.mu.Lock()
	defer owner.mu.Unlock()
	if err := owner.ctx.Err(); err != nil {
		return model.Issue{}, err
	}
	if a.isReadOnlyExecutionLocked(ctx, owner) {
		return model.Issue{}, invalid("This run is read-only")
	}
	if owner.permissionChange != nil {
		return model.Issue{}, conflict("Wait for the permission change to finish")
	}
	if strings.TrimSpace(input.RequestKey) == "" {
		return model.Issue{}, invalid("A requestKey is required")
	}
	if isAutomationOriginRun(ctx, a.Store.ReadDB(), owner.run.AutomationID, owner.session.ParentRunID) {
		input.Status = model.IssueStatusTriage
	}
	origin := model.RunLocation{
		ChatID: owner.run.ChatID, SessionID: owner.run.SessionID, RunID: owner.run.ID, Topic: owner.session.Kind == "topic",
	}
	item, err := a.CreateAgentIssue(ctx, owner.session.AgentID, &origin, input)
	if err == nil {
		a.promoteActionableRunLocked(ctx, owner)
	}
	return item, err
}

func (a *App) CreateIssue(ctx context.Context, input model.IssueCreate) (model.Issue, error) {
	input.Title = strings.TrimSpace(input.Title)
	input.Body = strings.TrimSpace(input.Body)
	input.LocalNote = strings.TrimSpace(input.LocalNote)
	input.Project = strings.TrimSpace(input.Project)
	input.AssigneeAgentID = strings.TrimSpace(input.AssigneeAgentID)
	input.OriginRunID = strings.TrimSpace(input.OriginRunID)
	input.RequestKey = strings.TrimSpace(input.RequestKey)
	input.NoteID = strings.TrimSpace(input.NoteID)
	input.NoteTaskID = strings.TrimSpace(input.NoteTaskID)

	sourceKind := input.SourceKind
	if sourceKind == "" {
		if input.NoteID != "" && input.NoteTaskID != "" {
			sourceKind = model.IssueSourceNote
		} else {
			sourceKind = model.IssueSourceManual
		}
	}
	if sourceKind != model.IssueSourceManual && sourceKind != model.IssueSourceNote {
		return model.Issue{}, invalid("Only manual or note issues can be created directly")
	}

	if sourceKind == model.IssueSourceNote {
		if !taskIDPattern.MatchString(input.NoteID) || !taskIDPattern.MatchString(input.NoteTaskID) {
			return model.Issue{}, invalid("Choose a valid note task")
		}
		note, err := a.TaskNote(ctx, input.NoteID)
		if err != nil {
			return model.Issue{}, err
		}
		if note.State != model.TaskNoteActive {
			return model.Issue{}, conflict("Restore this note before promoting its task")
		}
		var out model.Issue
		err = a.Store.Write(ctx, func(tx *sql.Tx) error {
			if input.AssigneeAgentID != "" {
				if err := checkWorkItemAgent(ctx, tx, input.AssigneeAgentID); err != nil {
					return err
				}
			}
			var err error
			out, err = ensureNoteIssueTx(ctx, tx, note, input.NoteTaskID)
			if err != nil {
				return err
			}
			if input.AssigneeAgentID != "" && out.AssigneeAgentID == "" {
				if _, err := tx.ExecContext(ctx, "UPDATE issues SET assignee_agent_id=?, updated_at=? WHERE id=?", input.AssigneeAgentID, now(), out.ID); err != nil {
					return err
				}
				out.AssigneeAgentID = input.AssigneeAgentID
			}
			return nil
		})
		return out, err
	}

	if err := validateWorkItemTitle(input.Title); err != nil {
		return model.Issue{}, err
	}
	if err := validateWorkItemBody(input.Body); err != nil {
		return model.Issue{}, err
	}
	if len(input.LocalNote) > maxIssueLocalNoteBytes || strings.ContainsRune(input.LocalNote, 0) {
		return model.Issue{}, invalid("Keep the local note within 16 KiB")
	}
	if input.Project != "" && !validTaskLabel(input.Project) {
		return model.Issue{}, invalid("Enter a project name up to 100 characters")
	}
	if len(input.RequestKey) > 100 || strings.ContainsAny(input.RequestKey, "\r\n\x00") {
		return model.Issue{}, invalid("Use a request key up to 100 bytes")
	}
	if err := validateWorkItemPriority(input.Priority); err != nil {
		return model.Issue{}, err
	}
	status := input.Status
	if status == "" {
		status = model.IssueStatusTodo
	}
	if status != model.IssueStatusTriage && status != model.IssueStatusTodo {
		return model.Issue{}, invalid("New issues must start in Triage or To-do")
	}
	var dueAt int64
	var dueDate string
	var remindRaw any
	if input.Deadline != nil {
		var remindOffsets *[]int
		var err error
		dueAt, dueDate, remindOffsets, err = normalizeDeadlineInput(*input.Deadline, time.Local)
		if err != nil {
			return model.Issue{}, err
		}
		if remindOffsets != nil {
			remindRaw = store.JSON(*remindOffsets)
		}
	}

	var out model.Issue
	err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		if input.ID != "" {
			if !taskIDPattern.MatchString(input.ID) {
				return invalid("Use a UUID for the issue")
			}
			var deleted int
			err := tx.QueryRowContext(ctx, "SELECT deleted FROM issues WHERE id=?", input.ID).Scan(&deleted)
			if err == nil {
				if deleted != 0 {
					return conflict("This issue was deleted from Works")
				}
				out, err = getIssue(ctx, tx, input.ID, true)
				return err
			}
			if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
		}
		if input.AssigneeAgentID != "" {
			if err := checkWorkItemAgent(ctx, tx, input.AssigneeAgentID); err != nil {
				return err
			}
		}
		var origin *model.RunLocation
		scope := "user"
		var dedupeKey any
		digest := hash(input)
		if input.OriginRunID != "" {
			loc, err := resolveOriginRunLocation(ctx, tx, input.OriginRunID)
			if err != nil {
				return err
			}
			origin = loc
			scope = "user-run:" + loc.RunID
			dedupeKey = cmp.Or(input.RequestKey, digest)
			var existingID string
			var deleted int
			err = tx.QueryRowContext(ctx, "SELECT id, deleted FROM issues WHERE dedupe_scope=? AND dedupe_key=?", scope, dedupeKey).Scan(&existingID, &deleted)
			if err == nil {
				if deleted != 0 {
					return conflict("This issue was deleted from Works")
				}
				out, err = getIssue(ctx, tx, existingID, true)
				return err
			}
			if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
		} else if input.RequestKey != "" {
			dedupeKey = input.RequestKey
			var existingID, existingHash string
			var deleted int
			err := tx.QueryRowContext(ctx, "SELECT id, input_hash, deleted FROM issues WHERE dedupe_scope=? AND dedupe_key=?", scope, input.RequestKey).Scan(&existingID, &existingHash, &deleted)
			switch {
			case err == nil && existingHash != digest:
				return conflict("This request key already belongs to a different issue")
			case err == nil && deleted != 0:
				return conflict("This issue was deleted from Works")
			case err == nil:
				out, err = getIssue(ctx, tx, existingID, true)
				return err
			case !errors.Is(err, sql.ErrNoRows):
				return err
			}
		}
		id := cmp.Or(input.ID, ID())
		ts := now()
		originJSON := ""
		originRunID := ""
		if origin != nil {
			originJSON = store.JSON(origin)
			originRunID = origin.RunID
		}
		var assignee any
		if input.AssigneeAgentID != "" {
			assignee = input.AssigneeAgentID
		}
		if _, err := tx.ExecContext(ctx, `
INSERT INTO issues(
  id, source_kind, origin_run_id, origin_json, dedupe_scope, dedupe_key, input_hash,
  title, body, summary, local_note, project, status, priority, assignee_agent_id,
  due_at, due_date, local_due_override, remind_offsets_json, accepted, created_at, updated_at
) VALUES(?, 'manual', ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			id, originRunID, originJSON, scope, dedupeKey, digest,
			input.Title, input.Body, summaryOf(input.Body), input.LocalNote, input.Project,
			status, input.Priority, assignee,
			dueAt, dueDate, boolInt(dueAt > 0), remindRaw, boolInt(status != model.IssueStatusTriage), ts, ts,
		); err != nil {
			return err
		}
		if err := store.Event(tx, model.Event{Type: "issues"}); err != nil {
			return err
		}
		var err error
		out, err = getIssue(ctx, tx, id, true)
		return err
	})
	if err == nil && dueAt > 0 {
		a.wakeTaskReminders()
	}
	return out, err
}

func resolveOriginRunLocation(ctx context.Context, q store.Queryer, runID string) (*model.RunLocation, error) {
	var loc model.RunLocation
	var kind string
	err := q.QueryRowContext(ctx, `
SELECT r.chat_id, r.session_id, r.id, s.kind
FROM runs r JOIN sessions s ON s.id = r.session_id
WHERE r.id = ?`, runID).Scan(&loc.ChatID, &loc.SessionID, &loc.RunID, &kind)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, invalid("Origin run not found")
	}
	if err != nil {
		return nil, err
	}
	loc.Topic = kind == "topic"
	return &loc, nil
}

func (a *App) UpdateIssue(ctx context.Context, id string, patch model.IssueUpdate) (model.Issue, error) {
	var (
		out        model.Issue
		wakeRemind bool
	)
	switch patch.Action {
	case "", "accept", "unaccept", "return_to_todo", "cancel", "duplicate", "reopen":
	default:
		return model.Issue{}, invalid("Choose a valid issue action")
	}
	if patch.Action == "" && patch.Title == nil && patch.Body == nil && patch.LocalNote == nil &&
		patch.Project == nil && patch.Status == nil && patch.Resolution == nil &&
		patch.DecisionReason == nil && patch.DuplicateOfIssueID == nil &&
		patch.Priority == nil && patch.AssigneeAgentID == nil &&
		patch.Done == nil && patch.Archived == nil &&
		patch.SnoozedUntil == nil && patch.Deadline == nil && !patch.ClearDeadline {
		return model.Issue{}, invalid("Specify at least one field to update")
	}

	var lockedNotes bool
	if patch.Done != nil || patch.Status != nil || patch.Action == "return_to_todo" || patch.Action == "reopen" || patch.Action == "cancel" || patch.Action == "duplicate" {
		var sourceKind string
		if qErr := a.Store.ReadDB().QueryRowContext(ctx, "SELECT source_kind FROM issues WHERE id=? AND deleted=0", id).Scan(&sourceKind); qErr == nil && sourceKind == string(model.IssueSourceNote) {
			a.notesMu.Lock()
			defer a.notesMu.Unlock()
			lockedNotes = true
		}
	}

	err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		current, err := getIssue(ctx, tx, id, true)
		if err != nil {
			return err
		}

		if patch.ResultSequence > 0 && ((patch.Done != nil && *patch.Done) || (patch.Archived != nil && *patch.Archived) ||
			(patch.Status != nil && *patch.Status == model.IssueStatusDone) || patch.Action == "accept") {
			if current.Execution == nil || current.Execution.ResultSequence != patch.ResultSequence {
				return conflict("Result changed. Refresh to view the latest result.")
			}
			if err := readRunTx(ctx, tx, current.Execution.RunID); err != nil {
				return err
			}
		}

		title := current.Title
		if patch.Title != nil {
			if current.SourceKind == model.IssueSourceExternal || current.SourceKind == model.IssueSourceAutomation {
				return invalid("Synced issue titles are managed by their source")
			}
			if current.SourceKind == model.IssueSourceNote {
				return invalid("Note-backed issue titles are managed in the source note")
			}
			clean := strings.TrimSpace(*patch.Title)
			if err := validateWorkItemTitle(clean); err != nil {
				return err
			}
			title = clean
		}
		body := current.Body
		if patch.Body != nil {
			if current.SourceKind == model.IssueSourceExternal || current.SourceKind == model.IssueSourceAutomation {
				return invalid("Use localNote to annotate synced issues without overwriting remote content")
			}
			if current.SourceKind == model.IssueSourceNote {
				return invalid("Note-backed issue content is managed in the source note; use localNote for board annotations")
			}
			clean := strings.TrimSpace(*patch.Body)
			if err := validateWorkItemBody(clean); err != nil {
				return err
			}
			body = clean
		}
		localNote := current.LocalNote
		if patch.LocalNote != nil {
			clean := strings.TrimSpace(*patch.LocalNote)
			if len(clean) > maxIssueLocalNoteBytes || strings.ContainsRune(clean, 0) {
				return invalid("Keep the local note within 16 KiB")
			}
			localNote = clean
		}
		project := current.Project
		if patch.Project != nil {
			if current.SourceKind == model.IssueSourceNote {
				return invalid("Note-backed issue project is managed in the source note")
			}
			clean := strings.TrimSpace(*patch.Project)
			if clean != "" && !validTaskLabel(clean) {
				return invalid("Enter a project name up to 100 characters")
			}
			project = clean
		}
		priority := current.Priority
		if patch.Priority != nil {
			if err := validateWorkItemPriority(*patch.Priority); err != nil {
				return err
			}
			priority = *patch.Priority
		}
		assignee := current.AssigneeAgentID
		if patch.AssigneeAgentID != nil {
			clean := strings.TrimSpace(*patch.AssigneeAgentID)
			if clean != assignee {
				if hasActive, err := taskHasUnfinishedRuns(ctx, tx, id); err != nil {
					return err
				} else if hasActive {
					return conflict("Wait for the current execution to finish before reassigning")
				}
				if clean != "" {
					if err := checkWorkItemAgent(ctx, tx, clean); err != nil {
						return err
					}
				}
				assignee = clean
			}
		}

		status := current.Status
		resolution := current.Resolution
		decisionReason := current.DecisionReason
		duplicateOf := current.DuplicateOfIssueID
		resolvedAt := current.ResolvedAt
		archived := current.Archived
		snoozed := current.SnoozedUntil
		clearSession := false
		forceAccept := 0 // 0=unchanged, 1=set 1, -1=set 0
		ts := now()

		if patch.DecisionReason != nil {
			clean := strings.TrimSpace(*patch.DecisionReason)
			if len(clean) > 2000 || strings.ContainsRune(clean, 0) {
				return invalid("Keep the decision reason within 2000 characters")
			}
			decisionReason = clean
		}
		if patch.Resolution != nil {
			clean := strings.TrimSpace(*patch.Resolution)
			switch clean {
			case "", "cancelled", "duplicate":
				resolution = clean
			default:
				return invalid("Choose a valid issue resolution")
			}
		}
		if patch.DuplicateOfIssueID != nil {
			clean := strings.TrimSpace(*patch.DuplicateOfIssueID)
			if clean == id {
				return invalid("An issue cannot duplicate itself")
			}
			if clean != "" {
				var targetExists bool
				if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM issues WHERE id=? AND deleted=0)", clean).Scan(&targetExists); err != nil {
					return err
				}
				if !targetExists {
					return invalid("Choose an existing issue as duplicate target")
				}
			}
			duplicateOf = clean
		}

		switch patch.Action {
		case "accept":
			if current.SourceKind != model.IssueSourceManual && current.SourceKind != model.IssueSourceExternal {
				return invalid("Only a proposed or synced task needs confirmation")
			}
			if current.Done {
				return conflict("The task must be present and open")
			}
			if err := checkTaskNotClosed(ctx, tx, id); err != nil {
				return err
			}
			if err := checkTaskUnlinked(ctx, tx, id); err != nil {
				return err
			}
			forceAccept = 1
			if status == model.IssueStatusTriage {
				status = model.IssueStatusTodo
			}
			resolution = ""
			duplicateOf = ""
			resolvedAt = ""
			snoozed = 0
		case "unaccept":
			if current.SourceKind != model.IssueSourceManual && current.SourceKind != model.IssueSourceExternal {
				return invalid("Only a proposed or synced task can be returned to triage")
			}
			if current.Done {
				return conflict("The task must be present and open")
			}
			if err := checkTaskNotClosed(ctx, tx, id); err != nil {
				return err
			}
			if err := checkTaskUnlinked(ctx, tx, id); err != nil {
				return err
			}
			forceAccept = -1
			clearSession = true
			snoozed = 0
			resolution = ""
			duplicateOf = ""
			decisionReason = ""
			resolvedAt = ""
			var triageSource bool
			if current.SourceKind == model.IssueSourceManual && current.CreatedByAgentID != "" {
				triageSource = true
			} else if current.SourceKind == model.IssueSourceExternal && current.SourceID != "" {
				var intake string
				_ = tx.QueryRowContext(ctx, "SELECT COALESCE(intake_mode,'triage') FROM task_sources WHERE id=?", current.SourceID).Scan(&intake)
				triageSource = intake == string(model.TaskSourceIntakeModeTriage)
			}
			if triageSource {
				status = model.IssueStatusTriage
			} else {
				status = model.IssueStatusTodo
			}
		case "return_to_todo":
			forceAccept = 1
			status = model.IssueStatusTodo
			resolution = ""
			duplicateOf = ""
			decisionReason = ""
			resolvedAt = ""
			archived = false
			snoozed = 0
			clearSession = true
		case "cancel":
			status = model.IssueStatusCancelled
			resolution = "cancelled"
			duplicateOf = ""
			archived = false
			snoozed = 0
			resolvedAt = ts
		case "duplicate":
			if duplicateOf == "" {
				return invalid("Choose an existing issue to mark as duplicate of")
			}
			status = model.IssueStatusCancelled
			resolution = "duplicate"
			archived = false
			snoozed = 0
			resolvedAt = ts
		case "reopen":
			forceAccept = 1
			status = model.IssueStatusTodo
			resolution = ""
			duplicateOf = ""
			decisionReason = ""
			resolvedAt = ""
			archived = false
			snoozed = 0
		}

		if patch.Archived != nil {
			if *patch.Archived && !archived {
				snoozed = 0
			} else if !*patch.Archived && archived {
				snoozed = 0
			}
			archived = *patch.Archived
		}
		if patch.Status != nil {
			if !patch.Status.Valid() {
				return invalid("Choose a valid issue status")
			}
			if *patch.Status == model.IssueStatusDone && status != model.IssueStatusDone {
				if err := checkTaskCompletable(ctx, tx, id); err != nil {
					return err
				}
				snoozed = 0
				resolution = ""
				duplicateOf = ""
				resolvedAt = ts
			}
			if *patch.Status == model.IssueStatusCancelled && status != model.IssueStatusCancelled {
				snoozed = 0
				if resolution == "" {
					resolution = "cancelled"
				}
				resolvedAt = ts
			}
			if *patch.Status == model.IssueStatusTodo && status != model.IssueStatusTodo {
				snoozed = 0
				resolution = ""
				duplicateOf = ""
				resolvedAt = ""
			}
			if *patch.Status == model.IssueStatusTriage {
				snoozed = 0
				resolution = ""
				duplicateOf = ""
				resolvedAt = ""
			}
			status = *patch.Status
		}
		if patch.Done != nil {
			if *patch.Done && status != model.IssueStatusDone {
				if err := checkTaskCompletable(ctx, tx, id); err != nil {
					return err
				}
				status = model.IssueStatusDone
				resolution = ""
				duplicateOf = ""
				resolvedAt = ts
				snoozed = 0
			} else if !*patch.Done && status == model.IssueStatusDone {
				status = model.IssueStatusTodo
				resolvedAt = ""
			}
		}
		if patch.SnoozedUntil != nil {
			if *patch.SnoozedUntil > 0 {
				if status == model.IssueStatusDone || status == model.IssueStatusCancelled || archived {
					return conflict("Completed, cancelled, or archived issues cannot be snoozed")
				}
				if err := validateTaskSnoozeUntil(*patch.SnoozedUntil, time.Now()); err != nil {
					return err
				}
				snoozed = *patch.SnoozedUntil
				wakeRemind = true
			} else {
				snoozed = 0
			}
		}

		dueAt := current.DueAt
		dueDate := current.DueDate
		localDue := current.LocalDueOverride
		var remindJSON any
		if current.RemindOffsets != nil {
			remindJSON = store.JSON(*current.RemindOffsets)
		}
		resetFired := false
		if patch.ClearDeadline {
			if current.SourceKind == model.IssueSourceExternal && !current.LocalDueOverride {
				// Preserve external source deadline when no local override existed.
			} else {
				dueAt = 0
				dueDate = ""
			}
			localDue = false
			remindJSON = nil
			resetFired = true
			wakeRemind = true
		} else if patch.Deadline != nil {
			nextDueAt, nextDueDate, nextOffsets, err := normalizeDeadlineInput(*patch.Deadline, time.Local)
			if err != nil {
				return err
			}
			if nextDueAt != dueAt || nextDueDate != dueDate {
				resetFired = true
			}
			dueAt = nextDueAt
			dueDate = nextDueDate
			localDue = true
			if nextOffsets != nil {
				remindJSON = store.JSON(*nextOffsets)
			}
			wakeRemind = true
		}

		var assigneeArg any
		if assignee != "" {
			assigneeArg = assignee
		}
		acceptedExpr := `CASE WHEN ?='todo' THEN 1 WHEN ?='triage' THEN 0 ELSE accepted END`
		if forceAccept == 1 {
			acceptedExpr = `1`
		} else if forceAccept == -1 {
			acceptedExpr = `0`
		}
		query := `
UPDATE issues SET
  title=?, body=?, summary=?, local_note=?, project=?, status=?, resolution=?, decision_reason=?, duplicate_of_issue_id=?, resolved_at=?, priority=?,
  assignee_agent_id=?, due_at=?, due_date=?, local_due_override=?, remind_offsets_json=?,
  snoozed_until=?, accepted=` + acceptedExpr + `, archived=?, updated_at=?`
		var args []any
		if forceAccept == 0 {
			args = []any{
				title, body, summaryOf(body), localNote, project, status, resolution, decisionReason, duplicateOf, resolvedAt, priority,
				assigneeArg, dueAt, dueDate, boolInt(localDue), remindJSON,
				snoozed, status, status, boolInt(archived), ts,
			}
		} else {
			args = []any{
				title, body, summaryOf(body), localNote, project, status, resolution, decisionReason, duplicateOf, resolvedAt, priority,
				assigneeArg, dueAt, dueDate, boolInt(localDue), remindJSON,
				snoozed, boolInt(archived), ts,
			}
		}
		if clearSession {
			query += `, session_id=NULL`
		}
		if resetFired {
			query += `, fired_due_at=0, fired_offsets_json='[]'`
		}
		query += ` WHERE id=?`
		args = append(args, id)
		if _, err := tx.ExecContext(ctx, query, args...); err != nil {
			return err
		}

		if current.SourceKind == model.IssueSourceAutomation && ((status == model.IssueStatusDone) != current.Done || patch.Action == "return_to_todo") {
			_, _ = tx.ExecContext(ctx, "UPDATE automation_runs SET done=? WHERE id=?", boolInt(status == model.IssueStatusDone), id)
			if status == model.IssueStatusDone && !current.Done {
				var originRunID string
				_ = tx.QueryRowContext(ctx, "SELECT COALESCE(run_id,'') FROM automation_runs WHERE id=?", id).Scan(&originRunID)
				if originRunID != "" {
					if err := readRunTx(ctx, tx, originRunID); err != nil {
						return err
					}
				}
			}
			_ = store.Event(tx, model.Event{Type: "automation-runs"})
		}
		if current.SourceKind == model.IssueSourceNote && current.NoteID != "" && ((status == model.IssueStatusDone) != current.Done || patch.Action == "return_to_todo") {
			if !lockedNotes {
				return conflict("Retry updating this note-backed issue")
			}
			noteTaskID := cmp.Or(current.NoteTaskID, current.ID)
			noteVersion, err := a.writeNoteTaskCheckLocked(ctx, current.NoteID, noteTaskID, status == model.IssueStatusDone)
			if err != nil {
				return err
			}
			if noteVersion != "" {
				if err := store.Event(tx, model.Event{Type: "task-note", TaskNoteID: current.NoteID, TaskNoteVersion: noteVersion}); err != nil {
					return err
				}
			}
		}
		if err := store.Event(tx, model.Event{Type: "issues"}); err != nil {
			return err
		}
		out, err = getIssue(ctx, tx, id, true)
		return err
	})
	if err == nil && wakeRemind {
		a.wakeTaskReminders()
	}
	return out, err
}

func (a *App) DeleteIssue(ctx context.Context, id string) error {
	var alreadyDeleted bool
	err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		var deleted int
		err := tx.QueryRowContext(ctx, "SELECT deleted FROM issues WHERE id=?", id).Scan(&deleted)
		if err != nil {
			return err
		}
		if deleted != 0 {
			alreadyDeleted = true
			return nil
		}
		if _, err := tx.ExecContext(ctx, "UPDATE issues SET archived=1, deleted=1, delete_reason='user', snoozed_until=0, updated_at=? WHERE id=?", now(), id); err != nil {
			return err
		}
		return store.Event(tx, model.Event{Type: "issues"})
	})
	if err == nil && !alreadyDeleted {
		a.wakeTaskReminders()
	}
	return err
}

func (a *App) BatchUpdateIssues(ctx context.Context, input model.IssueBatchUpdate) (model.IssueBatchResult, error) {
	if len(input.IDs) == 0 || len(input.IDs) > maxTaskWorkflowBatch {
		return model.IssueBatchResult{}, invalid("Select between 1 and 200 issues")
	}
	if input.Action == "snooze" {
		if err := validateTaskSnoozeUntil(input.SnoozedUntil, time.Now()); err != nil {
			return model.IssueBatchResult{}, err
		}
	}
	seen := make(map[string]bool, len(input.IDs))
	ids := make([]string, 0, len(input.IDs))
	for _, id := range input.IDs {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return model.IssueBatchResult{}, invalid("Select between 1 and 200 issues")
	}

	res := model.IssueBatchResult{
		Results: make([]model.IssueBatchItemResult, 0, len(ids)),
	}
	for _, id := range ids {
		var err error
		switch input.Action {
		case "accept":
			_, err = a.UpdateIssue(ctx, id, model.IssueUpdate{Action: "accept", ResultSequence: input.ResultSequences[id]})
		case "unaccept":
			_, err = a.UpdateIssue(ctx, id, model.IssueUpdate{Action: "unaccept"})
		case "return_to_todo":
			_, err = a.UpdateIssue(ctx, id, model.IssueUpdate{Action: "return_to_todo"})
		case "todo":
			st := model.IssueStatusTodo
			ar := false
			_, err = a.UpdateIssue(ctx, id, model.IssueUpdate{Status: &st, Archived: &ar})
		case "done":
			d := true
			_, err = a.UpdateIssue(ctx, id, model.IssueUpdate{Done: &d, ResultSequence: input.ResultSequences[id]})
		case "cancel":
			var reason *string
			if strings.TrimSpace(input.DecisionReason) != "" {
				r := strings.TrimSpace(input.DecisionReason)
				reason = &r
			}
			_, err = a.UpdateIssue(ctx, id, model.IssueUpdate{Action: "cancel", DecisionReason: reason, ResultSequence: input.ResultSequences[id]})
		case "reopen":
			_, err = a.UpdateIssue(ctx, id, model.IssueUpdate{Action: "reopen", ResultSequence: input.ResultSequences[id]})
		case "unarchive":
			ar := false
			_, err = a.UpdateIssue(ctx, id, model.IssueUpdate{Archived: &ar, ResultSequence: input.ResultSequences[id]})
		case "archive":
			ar := true
			_, err = a.UpdateIssue(ctx, id, model.IssueUpdate{Archived: &ar})
		case "delete":
			err = a.DeleteIssue(ctx, id)
		case "snooze":
			sn := input.SnoozedUntil
			_, err = a.UpdateIssue(ctx, id, model.IssueUpdate{SnoozedUntil: &sn})
		case "unsnooze":
			var zero int64
			_, err = a.UpdateIssue(ctx, id, model.IssueUpdate{SnoozedUntil: &zero})
		case "assign":
			ag := input.AssigneeAgentID
			_, err = a.UpdateIssue(ctx, id, model.IssueUpdate{AssigneeAgentID: &ag})
		case "priority":
			if input.Priority == nil {
				return res, invalid("Choose a priority")
			}
			_, err = a.UpdateIssue(ctx, id, model.IssueUpdate{Priority: input.Priority})
		default:
			return res, invalid("Choose a valid batch action")
		}
		if err != nil {
			res.Skipped++
			res.Results = append(res.Results, model.IssueBatchItemResult{
				ID: id, Outcome: "skipped", Message: err.Error(),
			})
		} else {
			res.Updated++
			res.Results = append(res.Results, model.IssueBatchItemResult{
				ID: id, Outcome: "updated",
			})
		}
	}
	return res, nil
}

func issueRecordKind(kind model.IssueSourceKind) model.TaskRecord {
	switch kind {
	case model.IssueSourceExternal:
		return model.TaskRecordExternal
	case model.IssueSourceNote:
		return model.TaskRecordNote
	case model.IssueSourceAutomation:
		return model.TaskRecordAutomation
	default:
		return model.TaskRecordWorkItem
	}
}

func composeIssueDispatchPrompt(baseText, localNote string, mode model.TaskDispatchMode, defaultNote, userNote string, includeDefault *bool, readOnly bool) string {
	var parts []string
	if strings.TrimSpace(baseText) != "" {
		parts = append(parts, strings.TrimSpace(baseText))
	}
	if clean := strings.TrimSpace(localNote); clean != "" {
		parts = append(parts, "补充说明：\n"+clean)
	}
	switch mode {
	case model.TaskDispatchModePlan:
		parts = append(parts, "执行偏好（先出方案）：请先只读梳理相关代码、影响面与具体改动方案，先向我汇报对齐，确认后再修改代码。")
	case model.TaskDispatchModeClarify:
		parts = append(parts, "执行偏好（先对齐需求）：请先简要复述你对需求的理解，列出不明确的边界、假设或待确认问题，与我对齐后再动手实现。")
	}
	if readOnly {
		parts = append(parts, "权限约束：本次仅做只读排查与分析，不要修改任何文件。")
	}
	if (includeDefault == nil || *includeDefault) && strings.TrimSpace(defaultNote) != "" {
		parts = append(parts, strings.TrimSpace(defaultNote))
	}
	if clean := strings.TrimSpace(userNote); clean != "" {
		parts = append(parts, clean)
	}
	return strings.Join(parts, "\n\n")
}

func resolveIssueReadOnlyCeiling(ctx context.Context, q store.Queryer, agent model.Agent, scope model.Scope) string {
	config, err := configuredProvider(ctx, q, agent.Profile.Provider)
	if err != nil {
		return "read_only"
	}
	catalog, _ := cachedCatalogForProvider(ctx, q, config, scope)
	if perm, ok := provider.PermissionForPolicy(config, catalog, model.AgentPermissionReadOnly, model.DefaultPermissionAuto); ok && perm != "" {
		if provider.DelegationPermissionMode(config, catalog, perm) == "read_only" {
			return "read_only"
		}
	}
	return "ask"
}

func (a *App) createIssueWorkingCopy(ctx context.Context, agentID, issueID, title string, readOnly bool) (string, error) {
	owner, err := a.agentWorktreeOwner(ctx, a.Store.ReadDB(), agentID)
	if err != nil {
		return "", err
	}
	reqID := ID()
	options, err := a.workingCopyOptionsForOwner(ctx, owner, reqID)
	if err != nil || len(options.Groups) == 0 {
		return "", err
	}
	choices := make([]model.CopyChoice, 0, len(options.Groups))
	for _, repo := range options.Groups {
		base := repo.Head
		if base == "" && len(repo.Bases) > 0 {
			base = repo.Bases[0].Hash
		}
		if base == "" {
			continue
		}
		choices = append(choices, model.CopyChoice{
			Source: repo.Source,
			Base:   base,
		})
	}
	if len(choices) == 0 {
		return "", nil
	}
	short := issueID
	if len(short) > 8 {
		short = short[:8]
	}
	cleanTitle := clipIssueTitle(title)
	if utf8.RuneCountInString(cleanTitle) > 40 {
		cleanTitle = string([]rune(cleanTitle)[:40])
	}
	name := fmt.Sprintf("%s (%s)", cleanTitle, short)
	copyGroup, err := a.SaveWorkingCopy(ctx, agentID, "", model.CreateWorkingCopy{
		Scope:   options.Scope,
		ID:      reqID,
		Name:    name,
		Choices: choices,
	})
	if err != nil {
		return "", err
	}
	if copyGroup.State != "ready" || copyGroup.Error != "" {
		msg := copyGroup.Error
		if msg == "" {
			msg = "Failed to prepare worktree for task dispatch"
		}
		return "", conflict(msg)
	}
	if !readOnly {
		for _, checkout := range copyGroup.Checkouts {
			if checkout.Base == "" {
				continue
			}
			setupCmd := strings.TrimSpace(owner.worktreeSetup[checkout.GitDir])
			if setupCmd == "" {
				continue
			}
			if err := a.runBackgroundWorktreeSetup(ctx, owner, checkout, setupCmd, comparisonSetupTimeout); err != nil {
				checkout.Error = err.Error()
				writeCtx := context.WithoutCancel(ctx)
				_ = a.Store.Write(writeCtx, func(tx *sql.Tx) error {
					_ = updateCheckoutForOwner(writeCtx, tx, owner, checkout)
					return emitWorktreesEvent(tx)
				})
				return "", err
			}
		}
	}
	return copyGroup.ID, nil
}

// DispatchIssue enqueues or immediately dispatches any unified Issue with full
// execution preferences (mode, global default note, local note, read-only, or
// isolated Git worktree). When input.NoteID is set and the note checkbox has
// not yet been promoted, it atomically promotes the note task first.
func (a *App) DispatchIssue(ctx context.Context, id string, input model.IssueDispatchInput) (model.IssueDispatchResult, error) {
	input.AgentID = strings.TrimSpace(input.AgentID)
	input.NoteID = strings.TrimSpace(input.NoteID)
	input.CommandID = cmp.Or(strings.TrimSpace(input.CommandID), ID())
	input.Note = strings.TrimSpace(input.Note)
	input.Title = strings.TrimSpace(input.Title)
	input.WorkingCopyID = strings.TrimSpace(input.WorkingCopyID)

	if !taskIDPattern.MatchString(id) || input.AgentID == "" {
		return model.IssueDispatchResult{}, invalid("Select an issue and an Agent")
	}
	if !input.Mode.Valid() {
		return model.IssueDispatchResult{}, invalid("Choose a valid dispatch mode")
	}

	iss, err := a.Issue(ctx, id)
	if errors.Is(err, sql.ErrNoRows) && input.NoteID != "" {
		if !taskIDPattern.MatchString(input.NoteID) {
			return model.IssueDispatchResult{}, invalid("Choose a valid note task")
		}
		note, nErr := a.TaskNote(ctx, input.NoteID)
		if nErr != nil {
			return model.IssueDispatchResult{}, nErr
		}
		if note.State != model.TaskNoteActive {
			return model.IssueDispatchResult{}, conflict("Restore this note before promoting its task")
		}
		if input.Version != "" && note.Version != input.Version {
			return model.IssueDispatchResult{}, conflict("The task note changed before dispatch")
		}
		err = a.Store.Write(ctx, func(tx *sql.Tx) error {
			var e error
			iss, e = ensureNoteIssueTx(ctx, tx, note, id)
			return e
		})
	}
	if err != nil {
		return model.IssueDispatchResult{}, err
	}
	if iss.SourceKind == model.IssueSourceAutomation {
		return model.IssueDispatchResult{}, invalid("Run an automation from its plan")
	}

	workingCopyID := input.WorkingCopyID
	if input.CreateWorktree && workingCopyID == "" {
		if createdID, err := a.createIssueWorkingCopy(ctx, input.AgentID, id, iss.Title, input.ReadOnly); err != nil {
			return model.IssueDispatchResult{}, err
		} else if createdID != "" {
			workingCopyID = createdID
		}
	}

	noteVersion := input.Version
	noteText := input.Text
	if iss.SourceKind == model.IssueSourceNote && iss.NoteID != "" && (noteVersion == "" || noteText == "") {
		note, nErr := a.TaskNote(ctx, iss.NoteID)
		if nErr == nil {
			if noteVersion == "" {
				noteVersion = note.Version
			}
			if noteText == "" {
				noteText = cmp.Or(strings.TrimSpace(notes.Text(note.Markdown, cmp.Or(iss.NoteTaskID, iss.ID))), iss.Title)
			}
		}
	}

	run, err := a.dispatchIssueImmediate(ctx, iss, model.IssueDispatchInput{
		CommandID:          input.CommandID,
		AgentID:            input.AgentID,
		NoteID:             iss.NoteID,
		Version:            noteVersion,
		Title:              cmp.Or(input.Title, clipIssueTitle(iss.Title)),
		Text:               noteText,
		WorkingCopyID:      workingCopyID,
		Selection:          input.Selection,
		Note:               input.Note,
		Mode:               input.Mode,
		IncludeDefaultNote: input.IncludeDefaultNote,
		ReadOnly:           input.ReadOnly,
	})
	if err != nil {
		return model.IssueDispatchResult{}, err
	}
	updated, _ := a.Issue(ctx, id)
	return model.IssueDispatchResult{Issue: updated, Run: &run}, nil
}

// BatchDispatchIssues dispatches multiple tasks grouped by Agent:
//   - If an Agent has 1 task, launches a normal single-task Topic.
//   - If an Agent has N > 1 tasks, launches ONE unified Topic for that Agent
//     containing all N tasks and binds all N issues to that single Topic session.
func (a *App) BatchDispatchIssues(ctx context.Context, input model.IssueBatchDispatchInput) (model.IssueBatchDispatchResult, error) {
	if len(input.Items) == 0 || len(input.Items) > maxTaskWorkflowBatch {
		return model.IssueBatchDispatchResult{}, invalid("Select between 1 and 200 tasks")
	}
	if !input.Mode.Valid() {
		return model.IssueBatchDispatchResult{}, invalid("Choose a valid dispatch mode")
	}
	baseCmd := strings.TrimSpace(input.CommandID)
	if baseCmd == "" {
		baseCmd = ID()
	}

	seen := make(map[string]bool, len(input.Items))
	agentOrder := make([]string, 0)
	byAgent := make(map[string][]model.IssueBatchDispatchItem)
	out := model.IssueBatchDispatchResult{
		Results: make([]model.IssueBatchDispatchItemResult, 0, len(input.Items)),
	}

	for _, item := range input.Items {
		tid := strings.TrimSpace(item.TaskID)
		aid := strings.TrimSpace(item.AgentID)
		if tid == "" || seen[tid] {
			continue
		}
		seen[tid] = true
		if aid == "" {
			out.Skipped++
			out.Results = append(out.Results, model.IssueBatchDispatchItemResult{
				TaskID: tid, Outcome: "skipped", Message: "Choose an Agent",
			})
			continue
		}
		item.TaskID = tid
		item.AgentID = aid
		if _, exists := byAgent[aid]; !exists {
			agentOrder = append(agentOrder, aid)
		}
		byAgent[aid] = append(byAgent[aid], item)
	}
	if len(agentOrder) == 0 {
		if out.Skipped > 0 {
			return out, nil
		}
		return model.IssueBatchDispatchResult{}, invalid("Select at least one task")
	}

	for gIdx, agentID := range agentOrder {
		groupItems := byAgent[agentID]
		if len(groupItems) == 1 {
			item := groupItems[0]
			cmdID := fmt.Sprintf("%s:%d", baseCmd, gIdx)
			if len(cmdID) > 100 {
				cmdID = ID()
			}
			res, err := a.DispatchIssue(ctx, item.TaskID, model.IssueDispatchInput{
				CommandID: cmdID,
				AgentID:   agentID,
				NoteID:    item.NoteID,
				Version:   item.Version,
				Title:     item.Title,
				Text:      item.Text,
				Mode:      input.Mode,
				ReadOnly:  input.ReadOnly,
				Note:      input.Note,
			})
			if err != nil {
				out.Skipped++
				out.Results = append(out.Results, model.IssueBatchDispatchItemResult{
					TaskID: item.TaskID, AgentID: agentID, Outcome: "skipped", Message: err.Error(),
				})
				continue
			}
			out.Dispatched++
			var chatID, sessionID, runID string
			if res.Run != nil {
				chatID, sessionID, runID = res.Run.ChatID, res.Run.SessionID, res.Run.ID
			}
			out.Groups = append(out.Groups, model.IssueBatchDispatchGroup{
				AgentID:   agentID,
				ChatID:    chatID,
				SessionID: sessionID,
				RunID:     runID,
				TaskIDs:   []string{item.TaskID},
			})
			out.Results = append(out.Results, model.IssueBatchDispatchItemResult{
				TaskID:    item.TaskID,
				AgentID:   agentID,
				ChatID:    chatID,
				SessionID: sessionID,
				RunID:     runID,
				Outcome:   "dispatched",
			})
			continue
		}

		// Multi-task group for one Agent: validate each item individually so one invalid
		// item does not block the rest of the batch, then launch ONE unified Topic.
		type preparedBatchItem struct {
			item        model.IssueBatchDispatchItem
			iss         model.Issue
			record      model.TaskRecord
			noteVersion string
			noteText    string
		}
		valid := make([]preparedBatchItem, 0, len(groupItems))
		hasNote := false
		for _, item := range groupItems {
			iss, err := a.resolveIssueForDispatch(ctx, item.TaskID, item.NoteID, item.Title)
			if err != nil {
				out.Skipped++
				out.Results = append(out.Results, model.IssueBatchDispatchItemResult{
					TaskID: item.TaskID, AgentID: agentID, Outcome: "skipped", Message: err.Error(),
				})
				continue
			}
			if iss.SourceKind == model.IssueSourceAutomation {
				out.Skipped++
				out.Results = append(out.Results, model.IssueBatchDispatchItemResult{
					TaskID: item.TaskID, AgentID: agentID, Outcome: "skipped", Message: "Run an automation from its plan",
				})
				continue
			}
			if iss.Done || iss.Archived || iss.Status == model.IssueStatusCancelled {
				out.Skipped++
				out.Results = append(out.Results, model.IssueBatchDispatchItemResult{
					TaskID: item.TaskID, AgentID: agentID, Outcome: "skipped", Message: "The task must be present and open",
				})
				continue
			}
			if err := checkTaskUnlinked(ctx, a.Store.ReadDB(), iss.ID); err != nil {
				out.Skipped++
				out.Results = append(out.Results, model.IssueBatchDispatchItemResult{
					TaskID: item.TaskID, AgentID: agentID, Outcome: "skipped", Message: err.Error(),
				})
				continue
			}
			noteVersion := item.Version
			noteText := item.Text
			if iss.SourceKind == model.IssueSourceNote {
				hasNote = true
				if iss.NoteID != "" && (noteVersion == "" || noteText == "") {
					if note, nErr := a.TaskNote(ctx, iss.NoteID); nErr == nil {
						if noteVersion == "" {
							noteVersion = note.Version
						}
						if noteText == "" {
							noteText = cmp.Or(strings.TrimSpace(notes.Text(note.Markdown, cmp.Or(iss.NoteTaskID, iss.ID))), iss.Title)
						}
					}
				}
			}
			valid = append(valid, preparedBatchItem{
				item:        item,
				iss:         iss,
				record:      issueRecordKind(iss.SourceKind),
				noteVersion: noteVersion,
				noteText:    noteText,
			})
		}

		if len(valid) == 0 {
			continue
		}
		if len(valid) == 1 {
			v := valid[0]
			cmdID := fmt.Sprintf("%s:%d", baseCmd, gIdx)
			if len(cmdID) > 100 {
				cmdID = ID()
			}
			res, err := a.DispatchIssue(ctx, v.iss.ID, model.IssueDispatchInput{
				CommandID: cmdID,
				AgentID:   agentID,
				NoteID:    v.iss.NoteID,
				Version:   v.noteVersion,
				Title:     v.item.Title,
				Text:      v.noteText,
				Mode:      input.Mode,
				ReadOnly:  input.ReadOnly,
				Note:      input.Note,
			})
			if err != nil {
				out.Skipped++
				out.Results = append(out.Results, model.IssueBatchDispatchItemResult{
					TaskID: v.iss.ID, AgentID: agentID, Outcome: "skipped", Message: err.Error(),
				})
				continue
			}
			out.Dispatched++
			var chatID, sessionID, runID string
			if res.Run != nil {
				chatID, sessionID, runID = res.Run.ChatID, res.Run.SessionID, res.Run.ID
			}
			out.Groups = append(out.Groups, model.IssueBatchDispatchGroup{
				AgentID:   agentID,
				ChatID:    chatID,
				SessionID: sessionID,
				RunID:     runID,
				TaskIDs:   []string{v.iss.ID},
			})
			out.Results = append(out.Results, model.IssueBatchDispatchItemResult{
				TaskID:    v.iss.ID,
				AgentID:   agentID,
				ChatID:    chatID,
				SessionID: sessionID,
				RunID:     runID,
				Outcome:   "dispatched",
			})
			continue
		}

		// Launch ONE unified Topic for all N valid tasks belonging to this Agent.
		var b strings.Builder
		fmt.Fprintf(&b, "请在此统一会话中按顺序处理以下 %d 项任务，并在最后按条目简明汇总每项任务的完成状态、关键改动与验证结果：\n", len(valid))
		bindings := make([]batchTaskBinding, 0, len(valid))
		taskIDs := make([]string, 0, len(valid))
		for idx, v := range valid {
			bindings = append(bindings, batchTaskBinding{
				issueID: v.iss.ID,
				record:  v.record,
				noteID:  v.iss.NoteID,
				version: v.noteVersion,
			})
			taskIDs = append(taskIDs, v.iss.ID)
			fmt.Fprintf(&b, "\n### %d. %s\n", idx+1, strings.TrimSpace(v.iss.Title))
			if v.iss.Project != "" || v.iss.ExternalRef != "" {
				var meta []string
				if v.iss.Project != "" {
					meta = append(meta, "项目："+v.iss.Project)
				}
				if v.iss.ExternalRef != "" {
					meta = append(meta, "引用："+v.iss.ExternalRef)
				}
				if v.iss.ExternalURL != "" {
					meta = append(meta, v.iss.ExternalURL)
				}
				b.WriteString(strings.Join(meta, " · ") + "\n")
			}
			detail := strings.TrimSpace(v.iss.Body)
			if v.iss.SourceKind == model.IssueSourceNote && strings.TrimSpace(v.noteText) != "" {
				detail = strings.TrimSpace(v.noteText)
			}
			if detail != "" && detail != strings.TrimSpace(v.iss.Title) {
				b.WriteString(detail + "\n")
			}
			if cleanNote := strings.TrimSpace(v.iss.LocalNote); cleanNote != "" {
				b.WriteString("补充说明：" + cleanNote + "\n")
			}
		}

		settings, _ := taskDispatchSettings(ctx, a.Store.ReadDB())
		mode := cmp.Or(input.Mode, settings.DefaultMode)
		prompt := composeIssueDispatchPrompt(b.String(), "", mode, settings.DefaultNote, input.Note, nil, input.ReadOnly)
		sessionTitle := clipIssueTitle(fmt.Sprintf("批量处理 %d 项：%s", len(valid), valid[0].iss.Title))
		cmdID := fmt.Sprintf("%s:batch:%d", baseCmd, gIdx)
		if len(cmdID) > 100 {
			cmdID = ID()
		}

		origin := sendOrigin{
			batchTasks: &batchTaskOrigin{
				sessionTitle: sessionTitle,
				items:        bindings,
			},
		}
		if input.ReadOnly {
			if ag, aErr := store.Get[model.Agent](ctx, a.Store.ReadDB(), "SELECT data FROM agents WHERE id=?", agentID); aErr == nil {
				origin.maxPermissionMode = resolveIssueReadOnlyCeiling(ctx, a.Store.ReadDB(), ag, ag.Profile.Scope)
				origin.disableWriteTools = true
			}
		}

		a.mu.Lock()
		if hasNote {
			a.notesMu.Lock()
		}
		run, err := a.sendLocked(ctx, model.SendInput{
			CommandID: cmdID,
			AgentID:   agentID,
			Operation: "topic",
			Text:      prompt,
		}, origin)
		if hasNote {
			a.notesMu.Unlock()
		}
		a.mu.Unlock()

		if err != nil {
			for _, v := range valid {
				out.Skipped++
				out.Results = append(out.Results, model.IssueBatchDispatchItemResult{
					TaskID: v.iss.ID, AgentID: agentID, Outcome: "skipped", Message: err.Error(),
				})
			}
			continue
		}
		out.Dispatched += len(valid)
		out.Groups = append(out.Groups, model.IssueBatchDispatchGroup{
			AgentID:   agentID,
			ChatID:    run.ChatID,
			SessionID: run.SessionID,
			RunID:     run.ID,
			TaskIDs:   taskIDs,
		})
		for _, v := range valid {
			out.Results = append(out.Results, model.IssueBatchDispatchItemResult{
				TaskID:    v.iss.ID,
				AgentID:   agentID,
				ChatID:    run.ChatID,
				SessionID: run.SessionID,
				RunID:     run.ID,
				Outcome:   "dispatched",
			})
		}
	}
	return out, nil
}

func (a *App) resolveIssueForDispatch(ctx context.Context, id, noteID, title string) (model.Issue, error) {
	iss, err := a.Issue(ctx, id)
	if err == nil {
		return iss, nil
	}
	if errors.Is(err, sql.ErrNoRows) && noteID != "" {
		note, nErr := a.TaskNote(ctx, noteID)
		if nErr != nil {
			return model.Issue{}, nErr
		}
		if wErr := a.Store.Write(ctx, func(tx *sql.Tx) error {
			_, eErr := ensureNoteIssueTx(ctx, tx, note, id)
			return eErr
		}); wErr != nil {
			return model.Issue{}, wErr
		}
		return a.Issue(ctx, id)
	}
	_ = title
	return model.Issue{}, err
}

func (a *App) dispatchIssueImmediate(ctx context.Context, iss model.Issue, input model.IssueDispatchInput) (model.Run, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if iss.SourceKind == model.IssueSourceNote {
		a.notesMu.Lock()
		defer a.notesMu.Unlock()
	}
	var baseText string
	switch iss.SourceKind {
	case model.IssueSourceExternal:
		baseText = iss.Title
		if iss.ExternalURL != "" {
			baseText += "\n\n" + iss.ExternalURL
		}
		if iss.Body != "" {
			baseText += "\n\n" + iss.Body
		}
	case model.IssueSourceNote:
		baseText = cmp.Or(input.Text, iss.Title)
	default:
		baseText = taskMessage(iss.Title, iss.Body)
	}
	settings, _ := taskDispatchSettings(ctx, a.Store.DB)
	mode := cmp.Or(input.Mode, settings.DefaultMode)
	prompt := composeIssueDispatchPrompt(baseText, iss.LocalNote, mode, settings.DefaultNote, input.Note, input.IncludeDefaultNote, input.ReadOnly)
	label := []rune(strings.TrimSpace(cmp.Or(input.Title, iss.Title)))
	origin := sendOrigin{
		taskRecord: issueRecordKind(iss.SourceKind),
		task: &model.TaskDispatch{
			TaskID:             iss.ID,
			NoteID:             iss.NoteID,
			Version:            input.Version,
			CommandID:          input.CommandID,
			AgentID:            input.AgentID,
			WorkingCopyID:      input.WorkingCopyID,
			Selection:          input.Selection,
			Title:              string(label[:min(len(label), 80)]),
			Text:               baseText,
			Note:               input.Note,
			Mode:               mode,
			IncludeDefaultNote: input.IncludeDefaultNote,
			ReadOnly:           input.ReadOnly,
		},
	}
	if input.ReadOnly {
		if ag, aErr := store.Get[model.Agent](ctx, a.Store.DB, "SELECT data FROM agents WHERE id=?", input.AgentID); aErr == nil {
			origin.maxPermissionMode = resolveIssueReadOnlyCeiling(ctx, a.Store.DB, ag, ag.Profile.Scope)
			origin.disableWriteTools = true
		}
	}
	return a.sendLocked(ctx, model.SendInput{
		CommandID:     input.CommandID,
		AgentID:       input.AgentID,
		WorkingCopyID: input.WorkingCopyID,
		Selection:     input.Selection,
		Operation:     "topic",
		Text:          prompt,
	}, origin)
}

func slicesContainsString(list []string, target string) bool {
	return slices.Contains(list, target)
}
