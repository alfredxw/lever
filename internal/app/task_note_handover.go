package app

import (
	"context"
	"database/sql"
	"errors"

	"lever/internal/model"
	"lever/internal/store"
)

func (a *App) NoteHandover(ctx context.Context, id string) (model.NoteHandover, error) {
	if !taskIDPattern.MatchString(id) {
		return model.NoteHandover{}, invalid("Choose a note")
	}
	var settings model.NoteHandover
	err := a.Store.DB.QueryRowContext(ctx, `SELECT COALESCE(agent_id,''),one_click FROM note_handovers WHERE note_id=?`, id).
		Scan(&settings.AgentID, &settings.OneClick)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return settings, err
}

func (a *App) SaveNoteHandover(ctx context.Context, id string, settings model.NoteHandover) (model.NoteHandover, error) {
	a.notesMu.Lock()
	defer a.notesMu.Unlock()
	if _, err := a.taskNote(ctx, id); err != nil {
		return model.NoteHandover{}, err
	}
	// Note handovers always route to the chosen Agent's canonical main Chat.
	settings.ChatID = ""
	err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		if settings.AgentID != "" {
			agent, err := store.Get[model.Agent](ctx, tx, "SELECT data FROM agents WHERE id=?", settings.AgentID)
			if errors.Is(err, sql.ErrNoRows) || agent.Archived {
				return invalid("Select an active Agent")
			}
			if err != nil {
				return err
			}
		}
		var err error
		if settings == (model.NoteHandover{}) {
			_, err = tx.ExecContext(ctx, "DELETE FROM note_handovers WHERE note_id=?", id)
		} else {
			_, err = tx.ExecContext(ctx, `INSERT INTO note_handovers(note_id,agent_id,chat_id,one_click) VALUES(?,NULLIF(?,''),NULL,?)
ON CONFLICT(note_id) DO UPDATE SET agent_id=excluded.agent_id,chat_id=NULL,one_click=excluded.one_click`, id, settings.AgentID, settings.OneClick)
		}
		if err != nil {
			return err
		}
		return store.Event(tx, model.Event{Type: "note-handover", TaskNoteID: id})
	})
	return settings, err
}
