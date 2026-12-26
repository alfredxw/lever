package app

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"lever/internal/model"
	"lever/internal/store"
)

const draftNoteSettingKey = "draft_note_id"

func (a *App) DraftNote(ctx context.Context) (model.DraftNoteSettings, error) {
	var noteID string
	err := a.Store.DB.QueryRowContext(ctx, "SELECT value FROM settings WHERE key=?", draftNoteSettingKey).Scan(&noteID)
	if errors.Is(err, sql.ErrNoRows) {
		return model.DraftNoteSettings{}, nil
	}
	if err != nil {
		return model.DraftNoteSettings{}, err
	}
	noteID = strings.TrimSpace(noteID)
	if !taskIDPattern.MatchString(noteID) {
		return model.DraftNoteSettings{}, nil
	}
	return model.DraftNoteSettings{NoteID: noteID}, nil
}

func (a *App) SaveDraftNote(ctx context.Context, input model.DraftNoteSettings) (model.DraftNoteSettings, error) {
	noteID := strings.TrimSpace(input.NoteID)
	a.notesMu.Lock()
	defer a.notesMu.Unlock()
	if noteID != "" {
		if !taskIDPattern.MatchString(noteID) {
			return model.DraftNoteSettings{}, invalid("Choose a valid note")
		}
		note, err := a.taskNote(ctx, noteID)
		if err != nil {
			return model.DraftNoteSettings{}, err
		}
		if note.State != model.TaskNoteActive {
			return model.DraftNoteSettings{}, invalid("Choose an active editable note")
		}
	}
	err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		if noteID == "" {
			if _, err := tx.ExecContext(ctx, "DELETE FROM settings WHERE key=?", draftNoteSettingKey); err != nil {
				return err
			}
		} else {
			if _, err := tx.ExecContext(ctx, `
INSERT INTO settings(key,value) VALUES(?,?)
ON CONFLICT(key) DO UPDATE SET value=excluded.value`, draftNoteSettingKey, noteID); err != nil {
				return err
			}
		}
		return store.Event(tx, model.Event{Type: "task-draft-note"})
	})
	return model.DraftNoteSettings{NoteID: noteID}, err
}
