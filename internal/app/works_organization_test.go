package app

import (
	"slices"
	"strings"
	"testing"

	"lever/internal/model"
)

func TestWorksOrganizationSettingAndSnapshot(t *testing.T) {
	a := openForStarterAgentTest(t, t.TempDir())
	ctx := t.Context()

	got, err := a.WorksOrganization(ctx)
	if err != nil {
		t.Fatalf("WorksOrganization default: %v", err)
	}
	if len(got.PinnedProjectIDs) != 0 || len(got.ProjectOrder) != 0 || len(got.PinnedNoteIDs) != 0 || len(got.NoteOrder) != 0 {
		t.Fatalf("default WorksOrganization = %+v, want empty", got)
	}

	if _, err := a.SaveWorksOrganization(ctx, model.WorksOrganizationSettings{
		PinnedProjectIDs: []string{strings.Repeat("x", maxWorksOrganizationIDLen+1)},
	}); err == nil {
		t.Fatal("expected overlong ID to fail")
	}

	saved, err := a.SaveWorksOrganization(ctx, model.WorksOrganizationSettings{
		PinnedProjectIDs: []string{" proj-b ", "proj-a", "proj-b", ""},
		ProjectOrder:     []string{"proj-c", "proj-a", "proj-c"},
		PinnedNoteIDs:    []string{"note-2", "note-1", "note-2"},
		NoteOrder:        []string{"note-3", "note-1"},
	})
	if err != nil {
		t.Fatalf("SaveWorksOrganization: %v", err)
	}
	if !slices.Equal(saved.PinnedProjectIDs, []string{"proj-b", "proj-a"}) ||
		!slices.Equal(saved.ProjectOrder, []string{"proj-c", "proj-a"}) ||
		!slices.Equal(saved.PinnedNoteIDs, []string{"note-2", "note-1"}) ||
		!slices.Equal(saved.NoteOrder, []string{"note-3", "note-1"}) {
		t.Fatalf("normalized WorksOrganization = %+v", saved)
	}

	snap, err := a.WorksSnapshot(ctx)
	if err != nil {
		t.Fatalf("WorksSnapshot: %v", err)
	}
	if !slices.Equal(snap.Organization.PinnedProjectIDs, []string{"proj-b", "proj-a"}) ||
		!slices.Equal(snap.Organization.ProjectOrder, []string{"proj-c", "proj-a"}) ||
		!slices.Equal(snap.Organization.PinnedNoteIDs, []string{"note-2", "note-1"}) ||
		!slices.Equal(snap.Organization.NoteOrder, []string{"note-3", "note-1"}) {
		t.Fatalf("WorksSnapshot.Organization = %+v", snap.Organization)
	}

	cleared, err := a.SaveWorksOrganization(ctx, model.WorksOrganizationSettings{})
	if err != nil {
		t.Fatalf("clear WorksOrganization: %v", err)
	}
	if len(cleared.PinnedProjectIDs) != 0 || len(cleared.ProjectOrder) != 0 || len(cleared.PinnedNoteIDs) != 0 || len(cleared.NoteOrder) != 0 {
		t.Fatalf("cleared WorksOrganization = %+v, want empty", cleared)
	}
	snap, err = a.WorksSnapshot(ctx)
	if err != nil {
		t.Fatalf("WorksSnapshot after clear: %v", err)
	}
	if len(snap.Organization.PinnedProjectIDs) != 0 || len(snap.Organization.PinnedNoteIDs) != 0 {
		t.Fatalf("WorksSnapshot.Organization after clear = %+v, want empty", snap.Organization)
	}
}
