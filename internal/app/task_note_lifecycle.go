package app

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"lever/internal/model"
	"lever/internal/notes"
	"lever/internal/store"
	"lever/internal/workspace"
)

const (
	noteArchiveDir = ".lever-archive"
	noteTrashDir   = ".lever-trash"
)

func taskNoteState(path string) model.TaskNoteState {
	dir, _, _ := strings.Cut(path, "/")
	switch strings.ToLower(dir) {
	case noteArchiveDir:
		return model.TaskNoteArchived
	case noteTrashDir:
		return model.TaskNoteDeleted
	default:
		return model.TaskNoteActive
	}
}

func (a *App) SetTaskNoteState(ctx context.Context, id string, state model.TaskNoteState, expectedDirectory string) (model.TaskNote, error) {
	var directory string
	switch state {
	case model.TaskNoteActive:
	case model.TaskNoteArchived:
		directory = noteArchiveDir
	case model.TaskNoteDeleted:
		directory = noteTrashDir
	default:
		return model.TaskNote{}, invalid("Select a valid note state")
	}

	a.notesMu.Lock()
	defer a.notesMu.Unlock()
	if expectedDirectory != "" && expectedDirectory != a.notesDir {
		return model.TaskNote{}, ErrTaskNotesDirectoryChanged
	}
	catalog, err := a.readNotes(ctx)
	if err != nil {
		return model.TaskNote{}, err
	}
	note, err := catalog.lookupNote(id)
	if err != nil {
		return model.TaskNote{}, err
	}
	if note.State == state {
		return note, nil
	}
	if note.State == model.TaskNoteDeleted && state != model.TaskNoteActive {
		return model.TaskNote{}, conflict("Restore the deleted note first")
	}

	root := a.notesDir
	// Ensure external Markdown notes without YAML frontmatter preserve their ID across moves.
	if file, rErr := workspace.Read(root, note.Path); rErr == nil && !strings.HasPrefix(strings.TrimPrefix(file.Content, "\xef\xbb\xbf"), "---\n") && !strings.HasPrefix(strings.TrimPrefix(file.Content, "\xef\xbb\xbf"), "---\r\n") {
		if encoded, eErr := notes.Encode(notes.Document{ID: note.ID, Title: note.Title, Project: note.Project, Markdown: note.Markdown}); eErr == nil {
			if written, wErr := workspace.Write(root, note.Path, encoded, note.Version); wErr == nil {
				note.Version = written.Version
			}
		}
	}
	relative := note.Path
	if note.State != model.TaskNoteActive {
		_, relative, _ = strings.Cut(relative, "/")
	}
	base := filepath.Join(directory, relative)
	parent := filepath.Dir(base)
	if err := createNoteDirectory(root, parent); err != nil {
		return model.TaskNote{}, err
	}
	ext := filepath.Ext(base)
	name := noteFilename(strings.TrimSuffix(filepath.Base(base), ext))
	for n := 1; ; n++ {
		target := base
		if n > 1 {
			target = filepath.Join(parent, fmt.Sprintf("%s %d%s", name, n, ext))
		}
		entry, err := workspace.ChangeEntry(root, note.Path, "move", filepath.ToSlash(target))
		if errors.Is(err, os.ErrExist) {
			continue
		}
		if err != nil {
			return model.TaskNote{}, err
		}
		prevState := note.State
		note.Path, note.State = entry.Path, state
		if state == model.TaskNoteDeleted {
			_ = a.Store.Write(ctx, func(tx *sql.Tx) error {
				_, _ = tx.ExecContext(ctx, "UPDATE issue_queue SET state='withdrawn', dispatch_json='{}' WHERE state='queued' AND issue_id IN (SELECT id FROM issues WHERE source_kind='note' AND note_id=?)", id)
				res, err := tx.ExecContext(ctx, "UPDATE issues SET deleted=1, delete_reason='note_trashed', snoozed_until=0, updated_at=? WHERE source_kind='note' AND note_id=? AND deleted=0", now(), id)
				if err != nil {
					return err
				}
				if n, _ := res.RowsAffected(); n > 0 {
					return store.Event(tx, model.Event{Type: "issues"})
				}
				return nil
			})
		} else if prevState == model.TaskNoteDeleted && state == model.TaskNoteActive {
			extracted := catalog.noteTasks[id]
			if len(extracted) > 0 {
				_ = a.Store.Write(ctx, func(tx *sql.Tx) error {
					changed := false
					ts := now()
					for _, task := range extracted {
						res, err := tx.ExecContext(ctx, "UPDATE issues SET deleted=0, delete_reason='', updated_at=? WHERE id=? AND source_kind='note' AND note_id=? AND deleted=1 AND delete_reason='note_trashed'", ts, task.ID, id)
						if err == nil {
							if n, _ := res.RowsAffected(); n > 0 {
								changed = true
							}
						}
					}
					if changed {
						return store.Event(tx, model.Event{Type: "issues"})
					}
					return nil
				})
			}
		}
		a.notifyTaskNote(ctx, id, note.Version)
		return note, nil
	}
}

// Note discovery skips symlinked directories. Create the destination using
// real directories so the moved note stays in the catalog.
func createNoteDirectory(dir, relative string) error {
	if relative == "." {
		return nil
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	path := ""
	for _, part := range strings.Split(filepath.ToSlash(relative), "/") {
		path = filepath.Join(path, part)
		switch err := root.Mkdir(path, 0700); {
		case err == nil:
			continue
		case !errors.Is(err, os.ErrExist):
			return err
		}
		info, err := root.Lstat(path)
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return conflict("A file occupies the note's destination folder")
		}
	}
	return nil
}
