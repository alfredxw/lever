package remote

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"

	"github.com/google/uuid"

	"lever/internal/model"
	"lever/internal/notes"
)

func (h *Host) servePeerRecorded(ctx context.Context, actor peerActor, method, path string, body []byte) (int, json.RawMessage) {
	req := httptest.NewRequestWithContext(ctx, method, "/peer/v1"+path, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.servePeer(w, req, actor)
	out := w.Body.Bytes()
	if !json.Valid(out) {
		out, _ = json.Marshal(map[string]string{"error": string(bytes.TrimSpace(out))})
	}
	return w.Code, out
}

// keepNoteCopy derives the copy's ID from the change so a repeated attempt
// finds the same note instead of creating another.
func (h *Host) keepNoteCopy(ctx context.Context, change string, body []byte) (string, error) {
	var note model.TaskNote
	if err := json.Unmarshal(body, &note); err != nil {
		return "", err
	}
	if _, err := notes.ValidateMarkdown(note.Markdown); err != nil {
		return "", err
	}
	renewed := notes.RenewTasks(note.Markdown)
	title := []rune(note.Title + " (offline copy)")
	copied, err := h.App.CreateTaskNote(ctx, model.TaskNote{
		ID:       uuid.NewSHA1(uuid.NameSpaceURL, []byte("lever:mailbox-copy:"+change)).String(),
		Title:    string(title[:min(len(title), 100)]),
		Project:  note.Project,
		Markdown: renewed,
	})
	return copied.ID, err
}
