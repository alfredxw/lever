package app

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	"lever/internal/analytics"
	"lever/internal/model"
	"lever/internal/notes"
	"lever/internal/store"
	"lever/internal/workspace"
)

var ErrTaskNoteVersion = errors.New("The task note has a newer version")

func markdownPath(path string) bool {
	ext := filepath.Ext(path)
	return strings.EqualFold(ext, ".md") || strings.EqualFold(ext, ".markdown")
}

type noteCatalog struct {
	summaries   []model.TaskNoteSummary
	noteTasks   map[string][]notes.Task
	notes       map[string]model.TaskNote
	tasks       map[string]noteTask
	broken      map[string]error
	conflicts   map[string]error
	unavailable error
}

type parsedNote struct {
	info           fs.FileInfo
	links          []string
	sessionLinks   []string
	note           model.TaskNote
	rawFrontmatter string
	derivedID      bool
	markers        map[string]notes.Marker
	tasks          []notes.Task
}

func (p parsedNote) matches(info fs.FileInfo) bool {
	return p.info != nil && os.SameFile(info, p.info) && info.Size() == p.info.Size() && info.ModTime().Equal(p.info.ModTime()) && info.Mode() == p.info.Mode()
}

type noteTask struct {
	Title   string `json:"-"`
	NoteID  string `json:"noteId"`
	Done    bool   `json:"done"`
	Deleted bool   `json:"deleted,omitempty"`
}

// A reference lookup may refresh the file cache before the Board or search
// reads it. Each consumer acknowledges its own changes under notesMu.
func (a *App) markNoteChangedLocked(id string) {
	if a.pendingNoteIssues == nil {
		a.pendingNoteIssues = make(map[string]struct{})
	}
	a.pendingNoteIssues[id] = struct{}{}
	a.noteSearchSynced = false
}

// The file library is authoritative. Every snapshot can be rebuilt after an
// external move or edit without updating the Chat database.
func (a *App) readNotes(ctx context.Context) (noteCatalog, error) {
	catalog := noteCatalog{
		summaries: []model.TaskNoteSummary{},
		notes:     map[string]model.TaskNote{},
		tasks:     map[string]noteTask{},
		broken:    map[string]error{},
		conflicts: map[string]error{},
		noteTasks: map[string][]notes.Task{},
	}
	root := a.notesDir
	files := make(map[string]parsedNote)
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			if path == root {
				return fmt.Errorf("%w: %w", ErrTaskNotesUnavailable, err)
			}
			if !errors.Is(err, os.ErrNotExist) && catalog.unavailable == nil {
				catalog.unavailable = fmt.Errorf("%w: %w", ErrTaskNotesUnavailable, err)
			}
			return nil
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if path == root {
			if !entry.IsDir() {
				return ErrTaskNotesUnavailable
			}
			return nil
		}
		if entry.IsDir() {
			if filepath.Dir(path) == root && taskNoteState(entry.Name()) != model.TaskNoteActive {
				return nil
			}
			if strings.HasPrefix(entry.Name(), ".") || strings.HasSuffix(entry.Name(), ".assets") {
				return fs.SkipDir
			}
			return nil
		}
		if !entry.Type().IsRegular() || strings.HasPrefix(entry.Name(), ".") || !markdownPath(path) {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		info, err := entry.Info()
		parsed := a.noteFiles[rel]
		reloaded := false
		if err == nil && !parsed.matches(info) {
			reloaded = true
			var file model.FileContent
			file, err = workspace.Read(root, rel)
			if errors.Is(err, workspace.ErrUnsupportedPreview) {
				catalog.broken[rel] = &Error{409, fmt.Sprintf("%s: %s", rel, err)}
				return nil
			}
			if err == nil {
				parsed, err = decodeTaskNote(file)
				if err != nil {
					catalog.broken[rel] = &Error{409, fmt.Sprintf("%s: %s", rel, err)}
					return nil
				}
				parsed.info = info
			}
		}
		if err != nil {
			catalog.broken[rel] = fmt.Errorf("%w: %s: %w", ErrTaskNotesUnavailable, rel, err)
			if catalog.unavailable == nil {
				catalog.unavailable = catalog.broken[rel]
			}
			return nil
		}
		files[rel] = parsed
		note := parsed.note
		if reloaded {
			a.markNoteChangedLocked(note.ID)
		}
		note.Path = rel
		note.Directory = root
		note.State = taskNoteState(rel)
		if previous, exists := catalog.notes[note.ID]; exists {
			catalog.conflicts[note.ID] = conflict(fmt.Sprintf("Resolve the duplicate note files %q and %q in the Notes folder, then retry.", previous.Path, rel))
		} else {
			catalog.notes[note.ID] = note
			var updatedAt int64
			if parsed.info != nil {
				updatedAt = parsed.info.ModTime().UnixMilli()
			}
			catalog.summaries = append(catalog.summaries, model.TaskNoteSummary{
				ID: note.ID, Title: note.Title, Project: note.Project, Version: note.Version, UpdatedAt: updatedAt, State: note.State, Directory: root, Links: parsed.links, SessionLinks: parsed.sessionLinks,
			})
			catalog.noteTasks[note.ID] = parsed.tasks
		}
		for id, marker := range parsed.markers {
			if previous, exists := catalog.tasks[id]; exists {
				if previous.NoteID != note.ID {
					other := catalog.notes[previous.NoteID]
					issue := conflict(fmt.Sprintf("Resolve the duplicate task in %q and %q, then retry.", other.Path, rel))
					for _, noteID := range []string{other.ID, note.ID} {
						if catalog.conflicts[noteID] == nil {
							catalog.conflicts[noteID] = issue
						}
					}
				}
				continue
			}
			catalog.tasks[id] = noteTask{NoteID: note.ID, Title: marker.Title, Done: marker.Done, Deleted: note.State == model.TaskNoteDeleted}
		}
		return nil
	})
	if err == nil {
		for path, prev := range a.noteFiles {
			if files[path].note.ID != prev.note.ID {
				a.markNoteChangedLocked(prev.note.ID)
			}
		}
		a.noteFiles = files
	}
	for i := range catalog.summaries {
		summary := &catalog.summaries[i]
		if issue := catalog.conflicts[summary.ID]; issue != nil {
			// Conflicted copies have no authoritative lifecycle state.
			summary.State, summary.Conflict = model.TaskNoteActive, issue.Error()
		}
	}
	return catalog, err
}

func (catalog noteCatalog) lookupNote(id string) (model.TaskNote, error) {
	if err := catalog.conflicts[id]; err != nil {
		return model.TaskNote{}, err
	}
	if note, ok := catalog.notes[id]; ok {
		return note, nil
	}
	if catalog.unavailable != nil {
		return model.TaskNote{}, catalog.unavailable
	}
	return model.TaskNote{}, os.ErrNotExist
}

func decodeTaskNote(file model.FileContent) (parsedNote, error) {
	if file.Truncated {
		return parsedNote{}, errors.New("note exceeds the file size limit")
	}
	doc, err := notes.Decode(file.Path, file.Content)
	if err != nil {
		return parsedNote{}, err
	}
	markers, err := notes.Markers(doc.Markdown)
	if err != nil {
		return parsedNote{}, err
	}
	return parsedNote{
		note:           model.TaskNote{ID: doc.ID, Title: doc.Title, Project: doc.Project, Version: file.Version, Markdown: doc.Markdown},
		rawFrontmatter: doc.RawFrontmatter,
		derivedID:      doc.DerivedID,
		markers:        markers,
		links:          notes.Links(doc.Markdown),
		sessionLinks:   notes.SessionLinks(doc.Markdown),
		tasks:          notes.Tasks(doc.Markdown),
	}, nil
}

func (a *App) TaskNotes(ctx context.Context) ([]model.TaskNoteSummary, error) {
	a.notesMu.Lock()
	defer a.notesMu.Unlock()
	catalog, err := a.readNotes(ctx)
	if err == nil {
		a.reconcileCatalogNoteIssuesLocked(ctx, catalog)
	}
	if err == nil && len(catalog.summaries) == 0 {
		err = catalog.unavailable
	}
	return catalog.summaries, err
}

func (a *App) TaskNote(ctx context.Context, id string) (model.TaskNote, error) {
	a.notesMu.Lock()
	defer a.notesMu.Unlock()
	catalog, err := a.readNotes(ctx)
	if err != nil {
		return model.TaskNote{}, err
	}
	a.reconcileCatalogNoteIssuesLocked(ctx, catalog)
	note, err := catalog.lookupNote(id)
	if note.State == model.TaskNoteDeleted {
		return model.TaskNote{}, os.ErrNotExist
	}
	return note, err
}

// The caller holds notesMu for the complete operation on this directory.
func (a *App) taskNote(ctx context.Context, id string) (model.TaskNote, error) {
	catalog, err := a.readNotes(ctx)
	if err != nil {
		return model.TaskNote{}, err
	}
	note, err := catalog.lookupNote(id)
	if note.State == model.TaskNoteDeleted {
		return model.TaskNote{}, os.ErrNotExist
	}
	return note, err
}

func validTaskLabel(title string) bool {
	return utf8.RuneCountInString(title) <= 100 && !strings.ContainsAny(title, "\r\n\x00")
}

func noteFilename(title string) string {
	name := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || strings.ContainsRune(`/\:*?"<>|`, r) {
			return '-'
		}
		return r
	}, title)
	name = strings.Trim(name, ". ")
	for len(name) > 200 {
		_, size := utf8.DecodeLastRuneInString(name)
		name = name[:len(name)-size]
	}
	if name == "" || !filepath.IsLocal(name+".md") {
		name = "Note"
	}
	return name
}

func (a *App) CreateTaskNote(ctx context.Context, input model.TaskNote) (model.TaskNote, error) {
	input.Title = strings.TrimSpace(input.Title)
	input.Project = strings.TrimSpace(input.Project)
	if input.Title == "" {
		return model.TaskNote{}, invalid("Enter a note title up to 100 characters")
	}
	note, err := a.writeTaskNote(ctx, input.ID, input, true)
	if err == nil {
		surface := analyticsSurfaceFromContext(ctx)
		if surface == "" {
			surface = analytics.SurfaceDesktop
		}
		a.Analytics().RecordCoreWork(analytics.FeatureWorks, "note_create", surface)
	}
	return note, err
}

func (a *App) SaveTaskNote(ctx context.Context, id string, input model.TaskNote) (model.TaskNote, error) {
	input.Project = strings.TrimSpace(input.Project)
	note, err := a.writeTaskNote(ctx, id, input, false)
	if err == nil {
		surface := analyticsSurfaceFromContext(ctx)
		if surface == "" {
			surface = analytics.SurfaceDesktop
		}
		a.Analytics().RecordCoreWork(analytics.FeatureWorks, "note_save", surface)
	}
	return note, err
}

const maxNoteMutationRecords = 256

type noteMutationRecord struct {
	noteID string
	result model.TaskNote
}

func (a *App) lookupNoteMutationLocked(mutationID, noteID string) (model.TaskNote, bool) {
	if mutationID == "" || a.noteMutations == nil {
		return model.TaskNote{}, false
	}
	rec, ok := a.noteMutations[mutationID]
	if !ok || rec.noteID != noteID {
		return model.TaskNote{}, false
	}
	return rec.result, true
}

func escapeSQLLike(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `%`, `\%`)
	s = strings.ReplaceAll(s, `_`, `\_`)
	return s
}

// lookupNoteMutationVersionLocked returns the saved note version produced by a
// prior unmerged mutationID for noteID, checking the in-memory ring buffer
// first and falling back to persisted remote_mailbox receipts across Host
// restarts. If the prior mutation resulted in a merge with third-party Host
// changes, it returns ("", false) so subsequent edits fall through to 3-way
// merge instead of overwriting third-party edits.
func (a *App) lookupNoteMutationVersionLocked(ctx context.Context, mutationID, noteID string) (string, bool) {
	if mutationID == "" {
		return "", false
	}
	if prev, ok := a.lookupNoteMutationLocked(mutationID, noteID); ok && prev.Version != "" {
		if prev.Merged {
			return "", false
		}
		return prev.Version, true
	}
	if a.Store == nil {
		return "", false
	}
	legacyID := "dropbox:" + mutationID
	scopedSuffix := ":" + mutationID
	rows, err := a.Store.ReadDB().QueryContext(
		ctx,
		`SELECT id, result FROM remote_mailbox WHERE id=? OR id LIKE ? ESCAPE '\'`,
		legacyID,
		"dropbox:%:"+escapeSQLLike(mutationID),
	)
	if err != nil {
		return "", false
	}
	defer rows.Close()
	for rows.Next() {
		var rowID, raw string
		if err := rows.Scan(&rowID, &raw); err != nil || raw == "" {
			continue
		}
		if rowID != legacyID && !(strings.HasPrefix(rowID, "dropbox:") && strings.HasSuffix(rowID, scopedSuffix)) {
			continue
		}
		var outcome struct {
			Status string `json:"status"`
			Result struct {
				Status int            `json:"status"`
				Body   model.TaskNote `json:"body"`
			} `json:"result"`
		}
		if json.Unmarshal([]byte(raw), &outcome) != nil {
			continue
		}
		if outcome.Status == "applied" && outcome.Result.Status >= 200 && outcome.Result.Status < 300 &&
			outcome.Result.Body.ID == noteID && outcome.Result.Body.Version != "" {
			if outcome.Result.Body.Merged {
				return "", false
			}
			return outcome.Result.Body.Version, true
		}
	}
	return "", false
}

func (a *App) recordNoteMutationLocked(mutationID, noteID string, result model.TaskNote) {
	if mutationID == "" {
		return
	}
	if a.noteMutations == nil {
		a.noteMutations = make(map[string]noteMutationRecord, 32)
	}
	if _, exists := a.noteMutations[mutationID]; !exists {
		if len(a.noteMutationOrder) >= maxNoteMutationRecords {
			evict := a.noteMutationOrder[0]
			copy(a.noteMutationOrder, a.noteMutationOrder[1:])
			a.noteMutationOrder = a.noteMutationOrder[:len(a.noteMutationOrder)-1]
			delete(a.noteMutations, evict)
		}
		a.noteMutationOrder = append(a.noteMutationOrder, mutationID)
	}
	a.noteMutations[mutationID] = noteMutationRecord{noteID: noteID, result: result}
}

func (a *App) writeTaskNote(ctx context.Context, id string, input model.TaskNote, create bool) (model.TaskNote, error) {
	var result model.TaskNote
	mutationID := strings.TrimSpace(input.MutationID)
	const maxPrevMutationIDs = 32
	prevMutationIDs := make([]string, 0, min(maxPrevMutationIDs, 1+len(input.PrevMutationIDs)))
	seenPrev := make(map[string]struct{}, 1+len(input.PrevMutationIDs))
	addPrevMutationID := func(raw string) {
		cand := strings.TrimSpace(raw)
		if cand == "" || len(prevMutationIDs) >= maxPrevMutationIDs {
			return
		}
		if _, dup := seenPrev[cand]; dup {
			return
		}
		seenPrev[cand] = struct{}{}
		prevMutationIDs = append(prevMutationIDs, cand)
	}
	addPrevMutationID(input.PrevMutationID)
	for _, cand := range input.PrevMutationIDs {
		addPrevMutationID(cand)
	}
	force := input.Force
	input.MutationID = ""
	input.PrevMutationID = ""
	input.PrevMutationIDs = nil
	input.Merged = false
	input.Force = false
	if !create && input.ID == "" {
		input.ID = id
	}
	if input.ID != id || !notes.IDPattern.MatchString(id) || !validTaskLabel(input.Title) || !validTaskLabel(input.Project) {
		return result, invalid("Enter a valid note ID, title and project name")
	}
	input.Markdown = notes.NormalizeLineEndings(input.Markdown)
	if _, err := notes.ValidateMarkdown(input.Markdown); err != nil {
		return result, invalid(err.Error())
	}
	submittedMarkdown := input.Markdown
	submittedTitle := input.Title
	submittedProject := input.Project
	if input.Base != nil {
		input.Base.Markdown = notes.NormalizeLineEndings(input.Base.Markdown)
		if _, err := notes.ValidateMarkdown(input.Base.Markdown); err != nil {
			return result, invalid(err.Error())
		}
	}

	a.notesMu.Lock()
	defer a.notesMu.Unlock()
	if prev, ok := a.lookupNoteMutationLocked(mutationID, id); ok {
		return prev, nil
	}
	if input.Directory != "" && input.Directory != a.notesDir {
		return result, ErrTaskNotesDirectoryChanged
	}
	catalog, err := a.readNotes(ctx)
	if err != nil {
		return result, err
	}
	if err := catalog.conflicts[id]; err != nil {
		return result, err
	}
	current, exists := catalog.notes[id]
	if current.State == model.TaskNoteDeleted {
		if create {
			return result, conflict("This note ID is already in use")
		}
		return result, conflict("Restore the deleted note before saving changes")
	}
	isSameAsSubmitted := func(note model.TaskNote) bool {
		return note.Title == submittedTitle && note.Project == submittedProject && note.Markdown == submittedMarkdown
	}
	unchanged := func() bool {
		return exists && current.Title == input.Title && current.Project == input.Project && current.Markdown == input.Markdown
	}
	if unchanged() {
		current.Merged = false
		a.recordNoteMutationLocked(mutationID, id, current)
		return current, nil
	}
	if len(prevMutationIDs) > 0 && exists {
		for _, candID := range prevMutationIDs {
			if prevVer, ok := a.lookupNoteMutationVersionLocked(ctx, candID, id); ok && prevVer == current.Version {
				// The Host's note is still at the exact version created/saved by
				// one of the caller's own prior unmerged offline mutations with
				// zero third-party edits in between, so fast-forward cleanly
				// without self-conflicting.
				if create {
					create = false
				}
				input.Version = current.Version
				break
			}
		}
	}
	if !create && exists && input.Version != current.Version && !force {
		if input.Base == nil {
			return result, ErrTaskNoteVersion
		}
		if input, err = mergeTaskNote(input, current); err != nil {
			return result, err
		}
		if unchanged() {
			current.Merged = !isSameAsSubmitted(current)
			a.recordNoteMutationLocked(mutationID, id, current)
			return current, nil
		}
	}
	if create && exists {
		return result, conflict("This note ID is already in use")
	}
	if !create && !exists {
		if err := catalog.broken[input.Path]; err != nil {
			return result, err
		}
		if catalog.unavailable != nil {
			return result, catalog.unavailable
		}
		return result, os.ErrNotExist
	}
	var rawFrontmatter string
	if !create {
		rawFrontmatter = a.noteFiles[current.Path].rawFrontmatter
	}
	source, err := notes.Encode(notes.Document{
		ID:             id,
		Title:          input.Title,
		Project:        input.Project,
		Markdown:       input.Markdown,
		RawFrontmatter: rawFrontmatter,
	})
	if err != nil {
		return result, invalid(err.Error())
	}
	if len(source) > workspace.MaxFileBytes {
		return result, invalid("The serialized note exceeds 2 MiB")
	}
	markers, err := notes.Markers(input.Markdown)
	if err != nil {
		return result, invalid(err.Error())
	}
	for taskID, marker := range markers {
		if task := catalog.tasks[taskID]; task.NoteID != "" && task.NoteID != id {
			return result, conflict("This task is already in another note")
		}
		if marker.Done && !catalog.tasks[taskID].Done {
			if err := checkTaskInBoard(ctx, a.Store.DB, taskID); errors.Is(err, sql.ErrNoRows) {
				continue // Removed from Works. The original note is still editable.
			} else if err != nil {
				return result, err
			}
			if err := checkTaskNotClosed(ctx, a.Store.DB, taskID); err != nil {
				return result, err
			}
		}
	}
	sum := sha256.Sum256([]byte(source))
	input.Version = hex.EncodeToString(sum[:])
	input.Directory = a.notesDir
	input.Base = nil
	input.Merged = !isSameAsSubmitted(input)
	if create {
		input.State = model.TaskNoteActive
		name := noteFilename(input.Title)
		for n := 1; ; n++ {
			input.Path = name + ".md"
			if n > 1 {
				input.Path = fmt.Sprintf("%s %d.md", name, n)
			}
			err = workspace.CreateText(a.notesDir, input.Path, source)
			if !errors.Is(err, os.ErrExist) {
				break
			}
		}
	} else {
		input.Path = current.Path
		input.State = current.State
		_, err = workspace.Write(a.notesDir, current.Path, source, current.Version)
		if errors.Is(err, workspace.ErrFileConflict) {
			delete(a.noteFiles, current.Path)
			return result, ErrTaskNoteVersion
		}
	}
	if err != nil {
		return result, err
	}
	a.recordNoteMutationLocked(mutationID, id, input)
	if !create {
		if err := a.syncPromotedNoteIssues(ctx, id, input.Project, input.Markdown, notes.Tasks(input.Markdown)); err != nil {
			slog.Warn("sync promoted note issues failed", "noteId", id, "err", err)
		}
	}
	a.notifyTaskNote(ctx, id, input.Version)
	return input, nil
}

// writeNoteTaskCheckLocked updates a single task checkbox in its source .md
// file. The caller must hold a.notesMu; it does not touch SQLite so it is safe
// to call inside a.Store.Write while maintaining notesMu -> SQLite lock order.
func (a *App) writeNoteTaskCheckLocked(ctx context.Context, noteID, taskID string, done bool) (string, error) {
	note, err := a.taskNote(ctx, noteID)
	if err != nil {
		return "", err
	}
	markers, err := notes.ValidateMarkdown(note.Markdown)
	if err != nil {
		return "", err
	}
	if _, ok := markers[taskID]; !ok {
		return "", conflict("The task is no longer in this note")
	}
	if markers[taskID].Done == done {
		return "", nil
	}
	updated, ok := notes.SetTaskDone(note.Markdown, taskID, done)
	if !ok {
		return "", conflict("The task is no longer in this note")
	}
	source, err := notes.Encode(notes.Document{
		ID:             note.ID,
		Title:          note.Title,
		Project:        strings.TrimSpace(note.Project),
		Markdown:       updated,
		RawFrontmatter: a.noteFiles[note.Path].rawFrontmatter,
	})
	if err != nil {
		return "", invalid(err.Error())
	}
	if len(source) > workspace.MaxFileBytes {
		return "", invalid("The serialized note exceeds 2 MiB")
	}
	written, err := workspace.Write(a.notesDir, note.Path, source, note.Version)
	if errors.Is(err, workspace.ErrFileConflict) {
		delete(a.noteFiles, note.Path)
		return "", ErrTaskNoteVersion
	}
	if err != nil {
		return "", err
	}
	return written.Version, nil
}

// A note's return from the trash can reactivate its issues. Explicit Board
// deletions and tasks removed from the Markdown must stay deleted.
const syncableNoteIssue = "source_kind='note' AND (deleted=0 OR delete_reason='note_trashed')"

func (a *App) reconcileNoteIssues(ctx context.Context) {
	var hasNoteIssues bool
	if err := a.Store.ReadDB().QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM issues WHERE "+syncableNoteIssue+")").Scan(&hasNoteIssues); err != nil || !hasNoteIssues {
		return
	}
	a.notesMu.Lock()
	defer a.notesMu.Unlock()
	catalog, err := a.readNotes(ctx)
	if err == nil {
		a.reconcileCatalogNoteIssuesLocked(ctx, catalog)
	}
}

// reconcileCatalogNoteIssuesLocked propagates external .md edits, moves, and
// deletions into promoted source_kind='note' issues. Caller holds a.notesMu.
func (a *App) reconcileCatalogNoteIssuesLocked(ctx context.Context, catalog noteCatalog) {
	if len(a.pendingNoteIssues) == 0 {
		return
	}
	var hasNoteIssues bool
	if err := a.Store.ReadDB().QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM issues WHERE "+syncableNoteIssue+")").Scan(&hasNoteIssues); err != nil {
		return
	}
	if !hasNoteIssues {
		clear(a.pendingNoteIssues)
		return
	}
	// On a full library refresh, avoid opening one write transaction per
	// file when only a few notes have tasks on the Board.
	if len(a.pendingNoteIssues) > 1 && len(a.pendingNoteIssues) >= len(catalog.notes) {
		ids, err := store.List[string](ctx, a.Store.ReadDB(), `SELECT DISTINCT json_quote(note_id)
FROM issues WHERE `+syncableNoteIssue+` AND note_id IN (SELECT key FROM json_each(?))`, store.JSON(a.pendingNoteIssues))
		if err != nil {
			return
		}
		clear(a.pendingNoteIssues)
		for _, id := range ids {
			a.pendingNoteIssues[id] = struct{}{}
		}
	}
	for noteID := range a.pendingNoteIssues {
		note, ok := catalog.notes[noteID]
		var err error
		switch {
		case catalog.conflicts[noteID] != nil:
			continue
		case !ok:
			if catalog.unavailable != nil || len(catalog.broken) > 0 {
				continue
			}
			err = a.softDeleteNoteIssues(ctx, noteID, "note_deleted")
		case note.State == model.TaskNoteDeleted:
			err = a.softDeleteNoteIssues(ctx, noteID, "note_trashed")
		default:
			err = a.syncPromotedNoteIssues(ctx, noteID, note.Project, note.Markdown, catalog.noteTasks[noteID])
		}
		if err != nil {
			slog.Warn("reconcile promoted note issues failed", "noteId", noteID, "err", err)
			continue
		}
		delete(a.pendingNoteIssues, noteID)
	}
}

func (a *App) softDeleteNoteIssues(ctx context.Context, noteID, reason string) error {
	var hasActive bool
	if err := a.Store.ReadDB().QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM issues WHERE source_kind='note' AND note_id=? AND deleted=0)", noteID).Scan(&hasActive); err != nil || !hasActive {
		return err
	}
	return a.Store.Write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, "UPDATE issues SET deleted=1, delete_reason=?, snoozed_until=0, updated_at=? WHERE source_kind='note' AND note_id=? AND deleted=0", reason, now(), noteID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			return store.Event(tx, model.Event{Type: "issues"})
		}
		return nil
	})
}

func (a *App) syncPromotedNoteIssues(ctx context.Context, noteID, noteProject, noteMarkdown string, noteTasks []notes.Task) error {
	byID := make(map[string]notes.Task, len(noteTasks))
	for _, item := range noteTasks {
		byID[item.ID] = item
	}
	return a.Store.Write(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, "SELECT id, title, body, project, status, deleted FROM issues WHERE note_id=? AND "+syncableNoteIssue, noteID)
		if err != nil {
			return err
		}
		type existingNoteIssue struct {
			id      string
			title   string
			body    string
			project string
			status  string
			deleted bool
		}
		var existing []existingNoteIssue
		for rows.Next() {
			var row existingNoteIssue
			if err := rows.Scan(&row.id, &row.title, &row.body, &row.project, &row.status, &row.deleted); err != nil {
				rows.Close()
				return err
			}
			existing = append(existing, row)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		if len(existing) == 0 {
			return nil
		}
		changed := false
		ts := now()
		for _, item := range existing {
			marker, present := byID[item.id]
			if !present {
				if _, err := tx.ExecContext(ctx, "UPDATE issues SET deleted=1, delete_reason='task_removed', snoozed_until=0, updated_at=? WHERE id=?", ts, item.id); err != nil {
					return err
				}
				changed = true
				continue
			}
			nextStatus := item.status
			clearSnooze := false
			if marker.Done && item.status != string(model.IssueStatusDone) {
				nextStatus = string(model.IssueStatusDone)
				clearSnooze = true
			} else if !marker.Done && item.status == string(model.IssueStatusDone) {
				nextStatus = string(model.IssueStatusTodo)
			}
			nextTitle := clipIssueTitle(marker.Title)
			nextBody := strings.TrimSpace(notes.Text(noteMarkdown, item.id))
			nextProject := noteProject
			if marker.Repository != "" {
				nextProject = marker.Repository
			}
			if !item.deleted && item.title == nextTitle && item.body == nextBody && item.project == nextProject && item.status == nextStatus {
				continue
			}
			query := "UPDATE issues SET deleted=0, delete_reason='', title=?, body=?, summary=?, project=?, status=?, updated_at=?"
			if clearSnooze {
				query += ", snoozed_until=0"
			}
			query += " WHERE id=?"
			if _, err := tx.ExecContext(ctx, query, nextTitle, nextBody, summaryOf(nextBody), nextProject, nextStatus, ts, item.id); err != nil {
				return err
			}
			changed = true
		}
		if changed {
			return store.Event(tx, model.Event{Type: "issues"})
		}
		return nil
	})
}

// mergeTaskNote rebases an edit of an older version onto the saved note.
func mergeTaskNote(input model.TaskNote, current model.TaskNote) (model.TaskNote, error) {
	merged, err := notes.Merge(input.Base.Markdown, input.Markdown, current.Markdown)
	if err != nil {
		return input, ErrTaskNoteVersion
	}
	if input.Title, err = notes.MergeText(input.Base.Title, input.Title, current.Title); err != nil {
		return input, ErrTaskNoteVersion
	}
	if input.Project, err = notes.MergeText(input.Base.Project, input.Project, current.Project); err != nil {
		return input, ErrTaskNoteVersion
	}
	input.Markdown = merged
	input.Version = current.Version
	return input, nil
}

// SetNoteTaskDone changes one task line without sending the whole note.
func (a *App) SetNoteTaskDone(ctx context.Context, noteID, taskID string, done bool) (model.TaskNote, error) {
	for attempt := 0; ; attempt++ {
		note, err := a.TaskNote(ctx, noteID)
		if err != nil {
			return note, err
		}
		updated, ok := notes.SetTaskDone(note.Markdown, taskID, done)
		if !ok {
			return note, os.ErrNotExist
		}
		note.Markdown = updated
		saved, err := a.writeTaskNote(ctx, noteID, note, false)
		if errors.Is(err, ErrTaskNoteVersion) && attempt == 0 {
			continue
		}
		return saved, err
	}
}

func (a *App) notifyTaskNote(ctx context.Context, id, version string) {
	// The notification is a hint to refresh from disk. A failed event write
	// cannot roll back a file change.
	_ = a.Store.Write(ctx, func(tx *sql.Tx) error {
		return store.Event(tx, model.Event{Type: "task-note", TaskNoteID: id, TaskNoteVersion: version})
	})
}
