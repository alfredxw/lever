package app

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"time"

	"lever/internal/model"
	"lever/internal/notes"
)

// Older runs have no task snapshot. The board and Chat can identify the
// original assignment, but an older Note no longer has a verifiable task body.
func taskForReplay(ctx context.Context, tx *sql.Tx, source *model.Run, chatTaskID, sessionKind string) (*model.RunTask, error) {
	if source.Task != nil || (source.AutomationID == "" && (sessionKind != "main" || chatTaskID == "")) {
		return source.Task, nil
	}
	var task model.RunTask
	err := tx.QueryRowContext(ctx, `SELECT id,'automation' FROM automation_runs WHERE run_id=? AND work_item=1
UNION ALL SELECT id,'workItem' FROM issues WHERE id=? AND source_kind='manual' AND deleted=0 AND ?='' AND ?='main' LIMIT 1`,
		source.ID, chatTaskID, source.AutomationID, sessionKind).Scan(&task.ID, &task.Record)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return &task, err
}

// An ordinary follow-up in a task conversation may finish the same local task.
// Automation cards belong to a specific fire, even when several fires share a Chat.
func (a *App) followupTask(ctx context.Context, id string) *model.RunTask {
	location, err := a.LocateTask(ctx, id)
	if err != nil {
		return nil
	}
	switch location.Record {
	case model.TaskRecordWorkItem:
		return &model.RunTask{ID: id, Record: location.Record}
	case model.TaskRecordNote:
		note, err := a.TaskNote(ctx, location.NoteID)
		if err == nil && note.State == model.TaskNoteActive {
			if delivery, err := noteDispatch(note, id); err == nil {
				return delivery.Task
			}
		}
	}
	return nil
}

func (a *App) CompleteCurrentTaskCLI(ctx context.Context, authHeader string) (map[string]bool, error) {
	e := a.activeExecutionByToken(authHeader)
	if e == nil {
		return nil, &Error{Status: http.StatusUnauthorized, Message: "Invalid or expired execution capability"}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.ctx.Err(); err != nil {
		return nil, err
	}
	if e.run.Task == nil || e.run.Task.Record == "" {
		return nil, conflict("This run is not assigned a completable Lever task")
	}
	if e.app.isReadOnlyExecutionLocked(ctx, e) {
		return nil, conflict("Read-only runs cannot complete the assigned task")
	}
	if e.permissionChange != nil {
		return nil, conflict("Wait for the permission change to finish")
	}
	if e.run.Status != "running" {
		return nil, conflict("This run is not actively running")
	}
	if !e.run.TaskCompletionRequested {
		run := e.run
		run.TaskCompletionRequested = true
		if err := e.write(ctx, func(tx *sql.Tx) error { return e.saveRunSnapshotTx(tx, &run) }); err != nil {
			e.dirty = true
			return nil, err
		}
		e.run.TaskCompletionRequested, e.run.Items = true, run.Items
		e.syncCheckpointsLocked(time.Now())
	}
	return map[string]bool{"requested": true}, nil
}

func (a *App) completeNoteTask(ctx context.Context, task model.RunTask) error {
	return a.setNoteTaskCheck(ctx, task.NoteID, task.ID, &task, true)
}

func (a *App) setNoteTaskCheck(ctx context.Context, noteID, id string, snapshot *model.RunTask, done bool) error {
	note, err := a.TaskNote(ctx, noteID)
	if err != nil {
		return err
	}
	if snapshot != nil && (note.State != model.TaskNoteActive || note.Directory != snapshot.Directory) {
		return ErrTaskNoteVersion
	}
	markers, err := notes.ValidateMarkdown(note.Markdown)
	if err != nil {
		return err
	}
	section := notes.TaskSection(note.Markdown, id)
	if section == "" {
		return conflict("The dispatched task is no longer in this note")
	}
	if snapshot != nil && hash(section) != snapshot.Version {
		return ErrTaskNoteVersion
	}
	if markers[id].Done == done {
		return nil
	}
	updated, ok := notes.SetTaskDone(note.Markdown, id, done)
	if !ok {
		return conflict("The dispatched task is no longer in this note")
	}
	note.Markdown = updated
	note.Project = strings.TrimSpace(note.Project)
	_, err = a.writeTaskNote(ctx, note.ID, note, false)
	return err
}
