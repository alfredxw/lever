package app

import (
	"os"
	"path/filepath"
	"testing"

	"lever/internal/model"
)

func TestDraftNoteSettingAndSnapshot(t *testing.T) {
	a := openForStarterAgentTest(t, t.TempDir())
	ctx := t.Context()

	got, err := a.DraftNote(ctx)
	if err != nil {
		t.Fatalf("DraftNote default: %v", err)
	}
	if got.NoteID != "" {
		t.Fatalf("default DraftNote = %+v, want empty", got)
	}

	if _, err := a.SaveDraftNote(ctx, model.DraftNoteSettings{NoteID: "not-a-uuid"}); err == nil {
		t.Fatal("expected error for invalid UUID")
	}
	if _, err := a.SaveDraftNote(ctx, model.DraftNoteSettings{NoteID: "11111111-1111-4111-8111-111111111111"}); err == nil {
		t.Fatal("expected error for missing note")
	}

	noteID := "11111111-1111-4111-8111-111111111111"
	created, err := a.CreateTaskNote(ctx, model.TaskNote{
		ID:       noteID,
		Title:    "Drafts",
		Markdown: "",
	})
	if err != nil {
		t.Fatalf("CreateTaskNote: %v", err)
	}

	mdPath := filepath.Join(a.notesDir, "raw-drafts.md")
	if err := os.WriteFile(mdPath, []byte("idea 1\n"), 0o600); err != nil {
		t.Fatalf("write raw-drafts.md: %v", err)
	}
	summaries, err := a.TaskNotes(ctx)
	if err != nil {
		t.Fatalf("TaskNotes: %v", err)
	}
	var mdID string
	for _, s := range summaries {
		if s.Title == "raw-drafts" {
			mdID = s.ID
		}
	}
	if mdID == "" {
		t.Fatal("expected raw-drafts.md summary")
	}
	if savedMD, err := a.SaveDraftNote(ctx, model.DraftNoteSettings{NoteID: mdID}); err != nil || savedMD.NoteID != mdID {
		t.Fatalf("expected external markdown note to be usable as draft note, got (%+v, %v)", savedMD, err)
	}

	archivedID := "22222222-2222-4222-8222-222222222222"
	if _, err := a.CreateTaskNote(ctx, model.TaskNote{ID: archivedID, Title: "Archived Drafts", Markdown: ""}); err != nil {
		t.Fatalf("CreateTaskNote archived: %v", err)
	}
	if _, err := a.SetTaskNoteState(ctx, archivedID, model.TaskNoteArchived, created.Directory); err != nil {
		t.Fatalf("SetTaskNoteState archived: %v", err)
	}
	if _, err := a.SaveDraftNote(ctx, model.DraftNoteSettings{NoteID: archivedID}); err == nil {
		t.Fatal("expected error for archived note")
	}

	saved, err := a.SaveDraftNote(ctx, model.DraftNoteSettings{NoteID: noteID})
	if err != nil || saved.NoteID != noteID {
		t.Fatalf("SaveDraftNote = (%+v, %v), want %s", saved, err, noteID)
	}
	got, err = a.DraftNote(ctx)
	if err != nil || got.NoteID != noteID {
		t.Fatalf("DraftNote = (%+v, %v), want %s", got, err, noteID)
	}
	snap, err := a.WorksSnapshot(ctx)
	if err != nil {
		t.Fatalf("WorksSnapshot: %v", err)
	}
	if snap.DraftNoteID != noteID {
		t.Fatalf("WorksSnapshot.DraftNoteID = %q, want %q", snap.DraftNoteID, noteID)
	}

	cleared, err := a.SaveDraftNote(ctx, model.DraftNoteSettings{})
	if err != nil || cleared.NoteID != "" {
		t.Fatalf("clear SaveDraftNote = (%+v, %v), want empty", cleared, err)
	}
	snap, err = a.WorksSnapshot(ctx)
	if err != nil {
		t.Fatalf("WorksSnapshot after clear: %v", err)
	}
	if snap.DraftNoteID != "" {
		t.Fatalf("WorksSnapshot.DraftNoteID after clear = %q, want empty", snap.DraftNoteID)
	}
}
