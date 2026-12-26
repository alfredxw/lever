package httpapi

import (
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"

	"lever/internal/app"
	"lever/internal/model"
)

// worksRoutes serves Works and Automations. Paired devices reach the same
// handlers through the peer API, which applies their access level first.
func (s *Server) worksRoutes(mux *http.ServeMux) {
	s.taskRoutes(mux)
	s.automationRoutes(mux)
}

func (s *Server) taskRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/tasks/snapshot", func(w http.ResponseWriter, r *http.Request) {
		snapshot, err := s.App.WorksSnapshot(r.Context())
		respond(w, snapshot, err)
	})
	mux.HandleFunc("GET /api/tasks/issues", func(w http.ResponseWriter, r *http.Request) {
		issues, err := s.App.Issues(r.Context())
		respond(w, issues, err)
	})
	mux.HandleFunc("POST /api/tasks/issues", func(w http.ResponseWriter, r *http.Request) {
		var input model.IssueCreate
		if err := read(w, r, &input); err != nil {
			respond(w, nil, err)
			return
		}
		created, err := s.App.CreateIssue(r.Context(), input)
		respond(w, created, err)
	})
	mux.HandleFunc("GET /api/tasks/issues/{id}", func(w http.ResponseWriter, r *http.Request) {
		issue, err := s.App.Issue(r.Context(), r.PathValue("id"))
		respond(w, issue, err)
	})
	mux.HandleFunc("PATCH /api/tasks/issues/{id}", func(w http.ResponseWriter, r *http.Request) {
		var input model.IssueUpdate
		if err := read(w, r, &input); err != nil {
			respond(w, nil, err)
			return
		}
		updated, err := s.App.UpdateIssue(r.Context(), r.PathValue("id"), input)
		respond(w, updated, err)
	})
	mux.HandleFunc("DELETE /api/tasks/issues/{id}", func(w http.ResponseWriter, r *http.Request) {
		respond(w, nil, s.App.DeleteIssue(r.Context(), r.PathValue("id")))
	})
	mux.HandleFunc("POST /api/tasks/issues/batch", func(w http.ResponseWriter, r *http.Request) {
		var input model.IssueBatchUpdate
		if err := read(w, r, &input); err != nil {
			respond(w, nil, err)
			return
		}
		result, err := s.App.BatchUpdateIssues(r.Context(), input)
		respond(w, result, err)
	})
	mux.HandleFunc("POST /api/tasks/issues/{id}/dispatch", func(w http.ResponseWriter, r *http.Request) {
		var input model.IssueDispatchInput
		if err := read(w, r, &input); err != nil {
			respond(w, nil, err)
			return
		}
		res, err := s.App.DispatchIssue(r.Context(), r.PathValue("id"), input)
		respond(w, res, err)
	})
	mux.HandleFunc("POST /api/tasks/issues/{id}/remind-snooze", func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			Minutes int `json:"minutes"`
		}
		if err := read(w, r, &input); err != nil {
			respond(w, nil, err)
			return
		}
		saved, err := s.App.SnoozeIssueReminder(r.Context(), r.PathValue("id"), input.Minutes)
		respond(w, saved, err)
	})
	mux.HandleFunc("PATCH /api/tasks/notes/{id}/tasks/{task}", func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			Done bool `json:"done"`
		}
		if err := read(w, r, &input); err != nil {
			respond(w, nil, err)
			return
		}
		note, err := s.App.SetNoteTaskDone(r.Context(), r.PathValue("id"), r.PathValue("task"), input.Done)
		respond(w, note, err)
	})
	mux.HandleFunc("GET /api/tasks/notes/references", func(w http.ResponseWriter, r *http.Request) {
		refs, err := s.App.NoteReferences(r.Context())
		respond(w, refs, err)
	})
	mux.HandleFunc("GET /api/tasks/notes/bookmark", func(w http.ResponseWriter, r *http.Request) {
		settings, err := s.App.BookmarkNote(r.Context())
		respond(w, settings, err)
	})
	mux.HandleFunc("PUT /api/tasks/notes/bookmark", func(w http.ResponseWriter, r *http.Request) {
		var input model.BookmarkNoteSettings
		if err := read(w, r, &input); err != nil {
			respond(w, nil, err)
			return
		}
		settings, err := s.App.SaveBookmarkNote(r.Context(), input)
		respond(w, settings, err)
	})
	mux.HandleFunc("GET /api/tasks/notes/draft", func(w http.ResponseWriter, r *http.Request) {
		settings, err := s.App.DraftNote(r.Context())
		respond(w, settings, err)
	})
	mux.HandleFunc("PUT /api/tasks/notes/draft", func(w http.ResponseWriter, r *http.Request) {
		var input model.DraftNoteSettings
		if err := read(w, r, &input); err != nil {
			respond(w, nil, err)
			return
		}
		settings, err := s.App.SaveDraftNote(r.Context(), input)
		respond(w, settings, err)
	})
	mux.HandleFunc("GET /api/tasks/organization", func(w http.ResponseWriter, r *http.Request) {
		settings, err := s.App.WorksOrganization(r.Context())
		respond(w, settings, err)
	})
	mux.HandleFunc("PUT /api/tasks/organization", func(w http.ResponseWriter, r *http.Request) {
		var input model.WorksOrganizationSettings
		if err := read(w, r, &input); err != nil {
			respond(w, nil, err)
			return
		}
		settings, err := s.App.SaveWorksOrganization(r.Context(), input)
		respond(w, settings, err)
	})
	mux.HandleFunc("GET /api/tasks/board/references", func(w http.ResponseWriter, r *http.Request) {
		refs, err := s.App.BoardReferences(r.Context())
		respond(w, refs, err)
	})
	mux.HandleFunc("GET /api/tasks/views", func(w http.ResponseWriter, r *http.Request) {
		views, err := s.App.TaskViews(r.Context())
		respond(w, views, err)
	})
	mux.HandleFunc("PUT /api/tasks/views/{id}", func(w http.ResponseWriter, r *http.Request) {
		var input model.TaskView
		if err := read(w, r, &input); err != nil {
			respond(w, nil, err)
			return
		}
		view, err := s.App.SaveTaskView(r.Context(), r.PathValue("id"), input)
		respond(w, view, err)
	})
	mux.HandleFunc("DELETE /api/tasks/views/{id}", func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			Revision int64 `json:"revision"`
		}
		if err := read(w, r, &input); err != nil {
			respond(w, nil, err)
			return
		}
		respond(w, nil, s.App.DeleteTaskView(r.Context(), r.PathValue("id"), input.Revision))
	})
	mux.HandleFunc("GET /api/tasks/notes", func(w http.ResponseWriter, r *http.Request) {
		notes, err := s.App.TaskNotes(r.Context())
		respond(w, notes, err)
	})
	mux.HandleFunc("GET /api/tasks/notes-directory", func(w http.ResponseWriter, r *http.Request) {
		respond(w, s.App.TaskNotesDirectory(), nil)
	})
	mux.HandleFunc("PUT /api/tasks/notes-directory", func(w http.ResponseWriter, r *http.Request) {
		var input model.TaskNotesDirectoryUpdate
		if err := read(w, r, &input); err != nil {
			respond(w, nil, err)
			return
		}
		dir, err := s.App.SetTaskNotesDirectory(r.Context(), input)
		respond(w, dir, err)
	})
	mux.HandleFunc("POST /api/tasks/notes", func(w http.ResponseWriter, r *http.Request) {
		var input model.TaskNote
		if err := readLimit(w, r, &input, 2<<20); err != nil {
			respond(w, nil, err)
			return
		}
		note, err := s.App.CreateTaskNote(r.Context(), input)
		respond(w, note, err)
	})
	mux.HandleFunc("GET /api/tasks/notes/{id}", func(w http.ResponseWriter, r *http.Request) {
		note, err := s.App.TaskNote(r.Context(), r.PathValue("id"))
		respond(w, note, err)
	})
	mux.HandleFunc("GET /api/tasks/notes/{id}/handover", func(w http.ResponseWriter, r *http.Request) {
		settings, err := s.App.NoteHandover(r.Context(), r.PathValue("id"))
		respond(w, settings, err)
	})
	mux.HandleFunc("PUT /api/tasks/notes/{id}/handover", func(w http.ResponseWriter, r *http.Request) {
		var input model.NoteHandover
		if err := read(w, r, &input); err != nil {
			respond(w, nil, err)
			return
		}
		settings, err := s.App.SaveNoteHandover(r.Context(), r.PathValue("id"), input)
		respond(w, settings, err)
	})
	mux.HandleFunc("PUT /api/tasks/notes/{id}", func(w http.ResponseWriter, r *http.Request) {
		var input model.TaskNote
		if err := readLimit(w, r, &input, 2<<20); err != nil {
			respond(w, nil, err)
			return
		}
		note, err := s.App.SaveTaskNote(r.Context(), r.PathValue("id"), input)
		respond(w, note, err)
	})
	mux.HandleFunc("PATCH /api/tasks/notes/{id}", func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			State     model.TaskNoteState `json:"state"`
			Directory string              `json:"directory"`
		}
		if err := read(w, r, &input); err != nil {
			respond(w, nil, err)
			return
		}
		note, err := s.App.SetTaskNoteState(r.Context(), r.PathValue("id"), input.State, input.Directory)
		respond(w, note, err)
	})
	uploadNoteAsset := func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, app.MaxNoteAssetBytes+(64<<10))
		reader, err := r.MultipartReader()
		if err != nil {
			respond(w, nil, &app.Error{Status: 400, Message: "Expected a file upload"})
			return
		}
		part, err := reader.NextPart()
		if err != nil || part.FormName() != "file" || part.FileName() == "" {
			respond(w, nil, &app.Error{Status: 400, Message: "Expected one attachment"})
			return
		}
		data, err := io.ReadAll(io.LimitReader(part, app.MaxNoteAssetBytes+1))
		if err != nil || len(data) > app.MaxNoteAssetBytes {
			respond(w, nil, &app.Error{Status: 400, Message: "Attachments are limited to 20 MiB"})
			return
		}
		if _, err := reader.NextPart(); !errors.Is(err, io.EOF) {
			respond(w, nil, &app.Error{Status: 400, Message: "Upload one attachment at a time"})
			return
		}
		var asset app.NoteAsset
		if id := r.PathValue("id"); id != "" {
			asset, err = s.App.SaveNoteAsset(r.Context(), id, part.FileName(), data)
		} else {
			asset, err = s.App.ImportNoteAsset(r.URL.Query().Get("directory"), part.FileName(), data)
		}
		respond(w, asset, err)
	}
	mux.HandleFunc("POST /api/tasks/notes/{id}/assets", uploadNoteAsset)
	mux.HandleFunc("POST /api/tasks/note-assets", uploadNoteAsset)
	mux.HandleFunc("GET /api/tasks/note-assets/{asset}", func(w http.ResponseWriter, r *http.Request) {
		file, imageType, err := s.App.OpenNoteAsset(r.PathValue("asset"))
		if err != nil {
			respond(w, nil, err)
			return
		}
		defer file.Close()
		name := strings.TrimSpace(r.URL.Query().Get("name"))
		if name == "" {
			name = r.PathValue("asset")
		}
		disposition := "attachment"
		if imageType == "" {
			imageType = "application/octet-stream"
		} else {
			disposition = "inline"
		}
		w.Header().Set("Content-Type", imageType)
		w.Header().Set("Content-Disposition", mime.FormatMediaType(disposition, map[string]string{"filename": name}))
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'")
		w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
		w.Header().Set("ETag", `"`+r.PathValue("asset")+`"`)
		http.ServeContent(w, r, "", time.Time{}, file)
	})
	mux.HandleFunc("POST /api/tasks/issues/batch-dispatch", func(w http.ResponseWriter, r *http.Request) {
		var input model.IssueBatchDispatchInput
		if err := readLimit(w, r, &input, 4<<20); err != nil {
			respond(w, nil, err)
			return
		}
		result, err := s.App.BatchDispatchIssues(r.Context(), input)
		respond(w, result, err)
	})
	mux.HandleFunc("GET /api/tasks/triage/capabilities", func(w http.ResponseWriter, r *http.Request) {
		caps, err := s.App.TaskTriageCapabilities(r.Context())
		respond(w, caps, err)
	})
	mux.HandleFunc("GET /api/tasks/triage/latest", func(w http.ResponseWriter, r *http.Request) {
		snap, err := s.App.LatestTaskTriage(r.Context())
		respond(w, snap, err)
	})
	mux.HandleFunc("POST /api/tasks/triage", func(w http.ResponseWriter, r *http.Request) {
		var input model.TaskTriageInput
		if err := read(w, r, &input); err != nil {
			respond(w, nil, err)
			return
		}
		snap, err := s.App.StartTaskTriage(r.Context(), input)
		respond(w, snap, err)
	})
	mux.HandleFunc("DELETE /api/tasks/triage/latest", func(w http.ResponseWriter, r *http.Request) {
		respond(w, nil, s.App.ClearLatestTaskTriage(r.Context()))
	})
	mux.HandleFunc("GET /api/tasks/locate/{id}", func(w http.ResponseWriter, r *http.Request) {
		note, err := s.App.LocateTask(r.Context(), r.PathValue("id"))
		respond(w, note, err)
	})
	mux.HandleFunc("GET /api/tasks/sources", func(w http.ResponseWriter, r *http.Request) {
		sources, err := s.App.TaskSources(r.Context())
		respond(w, sources, err)
	})
	mux.HandleFunc("POST /api/tasks/sources", func(w http.ResponseWriter, r *http.Request) {
		var input model.TaskSourceCreate
		if err := read(w, r, &input); err != nil {
			respond(w, nil, err)
			return
		}
		source, err := s.App.AddTaskSource(r.Context(), input)
		respond(w, source, err)
	})
	mux.HandleFunc("GET /api/tasks/sources/lark-preview", func(w http.ResponseWriter, r *http.Request) {
		preview, err := s.App.LarkTaskPreview(r.Context(), r.URL.Query().Get("sourceId"))
		respond(w, preview, err)
	})
	mux.HandleFunc("POST /api/tasks/sources/inspect", func(w http.ResponseWriter, r *http.Request) {
		var input model.TaskSourceInspectRequest
		if err := read(w, r, &input); err != nil {
			respond(w, nil, err)
			return
		}
		result, err := s.App.InspectTaskSource(r.Context(), input)
		respond(w, result, err)
	})
	mux.HandleFunc("POST /api/tasks/sources/preview", func(w http.ResponseWriter, r *http.Request) {
		var input model.TaskSourcePreviewRequest
		if err := read(w, r, &input); err != nil {
			respond(w, nil, err)
			return
		}
		result, err := s.App.PreviewTaskSource(r.Context(), input)
		respond(w, result, err)
	})
	mux.HandleFunc("PUT /api/tasks/sources/{id}", func(w http.ResponseWriter, r *http.Request) {
		var input model.TaskSourceUpdate
		if err := read(w, r, &input); err != nil {
			respond(w, nil, err)
			return
		}
		respond(w, nil, s.App.UpdateTaskSource(r.Context(), r.PathValue("id"), input))
	})
	mux.HandleFunc("POST /api/tasks/sources/{id}/sync", func(w http.ResponseWriter, r *http.Request) {
		respond(w, nil, s.App.RequestTaskSync(r.Context(), r.PathValue("id")))
	})
	mux.HandleFunc("DELETE /api/tasks/sources/{id}", func(w http.ResponseWriter, r *http.Request) {
		respond(w, nil, s.App.RemoveTaskSource(r.Context(), r.PathValue("id")))
	})
	mux.HandleFunc("GET /api/settings/task-reminders", func(w http.ResponseWriter, r *http.Request) {
		settings, err := s.App.TaskReminderSettings(r.Context())
		respond(w, settings, err)
	})
	mux.HandleFunc("PUT /api/settings/task-reminders", func(w http.ResponseWriter, r *http.Request) {
		var input model.TaskReminderSettings
		if err := read(w, r, &input); err != nil {
			respond(w, nil, err)
			return
		}
		saved, err := s.App.SaveTaskReminderSettings(r.Context(), input)
		respond(w, saved, err)
	})
	mux.HandleFunc("GET /api/settings/task-dispatch", func(w http.ResponseWriter, r *http.Request) {
		settings, err := s.App.TaskDispatchSettings(r.Context())
		respond(w, settings, err)
	})
	mux.HandleFunc("PUT /api/settings/task-dispatch", func(w http.ResponseWriter, r *http.Request) {
		var input model.TaskDispatchSettings
		if err := read(w, r, &input); err != nil {
			respond(w, nil, err)
			return
		}
		saved, err := s.App.SaveTaskDispatchSettings(r.Context(), input)
		respond(w, saved, err)
	})
}
