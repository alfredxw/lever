package httpapi_test

import (
	"testing"

	"lever/internal/app"
	"lever/internal/model"
	"lever/internal/remoteproto"
)

func TestDraftNoteEndpointAndMailboxAllowlist(t *testing.T) {
	if !remoteproto.MailboxAllows("PUT", "/tasks/notes/draft") {
		t.Fatal("expected offline mailbox to allow PUT /tasks/notes/draft")
	}
	if !remoteproto.MailboxWritesNotes("/tasks/notes/draft") {
		t.Fatal("expected PUT /tasks/notes/draft to require writable notes grant")
	}
	if slot := remoteproto.MailboxReplaceSlot("PUT", "/tasks/notes/draft", nil); slot != "draft" {
		t.Fatalf("MailboxReplaceSlot(PUT /tasks/notes/draft) = %q, want %q", slot, "draft")
	}

	f := newFixture(t)
	var settings model.DraftNoteSettings
	f.request("GET", "/tasks/notes/draft", nil, 200, &settings)
	if settings.NoteID != "" {
		t.Fatalf("initial draft setting = %+v, want empty", settings)
	}

	var note model.TaskNote
	f.request("POST", "/tasks/notes", model.TaskNoteSummary{ID: app.ID(), Title: "Drafts"}, 200, &note)
	f.request("PUT", "/tasks/notes/draft", model.DraftNoteSettings{NoteID: note.ID}, 200, &settings)
	if settings.NoteID != note.ID {
		t.Fatalf("saved draft setting = %+v, want %s", settings, note.ID)
	}

	var snap model.WorksSnapshot
	f.request("GET", "/tasks/snapshot", nil, 200, &snap)
	if snap.DraftNoteID != note.ID {
		t.Fatalf("snapshot draftNoteId = %q, want %q", snap.DraftNoteID, note.ID)
	}

	var cleared model.DraftNoteSettings
	f.request("PUT", "/tasks/notes/draft", model.DraftNoteSettings{}, 200, &cleared)
	if cleared.NoteID != "" {
		t.Fatalf("cleared draft setting = %+v, want empty", cleared)
	}
	var after model.DraftNoteSettings
	f.request("GET", "/tasks/notes/draft", nil, 200, &after)
	if after.NoteID != "" {
		t.Fatalf("GET after clear = %+v, want empty", after)
	}
}
