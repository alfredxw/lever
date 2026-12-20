package httpapi_test

import (
	"slices"
	"testing"

	"lever/internal/model"
	"lever/internal/remoteproto"
)

func TestWorksOrganizationEndpointAndMailboxAllowlist(t *testing.T) {
	if !remoteproto.MailboxAllows("PUT", "/tasks/organization") {
		t.Fatal("expected offline mailbox to allow PUT /tasks/organization")
	}
	if remoteproto.MailboxWritesNotes("/tasks/organization") {
		t.Fatal("expected PUT /tasks/organization not to require writable notes fs grant")
	}

	f := newFixture(t)
	var settings model.WorksOrganizationSettings
	f.request("GET", "/tasks/organization", nil, 200, &settings)
	if len(settings.PinnedProjectIDs) != 0 || len(settings.PinnedNoteIDs) != 0 {
		t.Fatalf("initial organization = %+v, want empty", settings)
	}

	want := model.WorksOrganizationSettings{
		PinnedProjectIDs: []string{"proj-1"},
		ProjectOrder:     []string{"proj-2", "proj-1"},
		PinnedNoteIDs:    []string{"note-1"},
		NoteOrder:        []string{"note-2", "note-1"},
	}
	f.request("PUT", "/tasks/organization", want, 200, &settings)
	if !slices.Equal(settings.PinnedProjectIDs, want.PinnedProjectIDs) ||
		!slices.Equal(settings.ProjectOrder, want.ProjectOrder) ||
		!slices.Equal(settings.PinnedNoteIDs, want.PinnedNoteIDs) ||
		!slices.Equal(settings.NoteOrder, want.NoteOrder) {
		t.Fatalf("saved organization = %+v, want %+v", settings, want)
	}

	var snap model.WorksSnapshot
	f.request("GET", "/tasks/snapshot", nil, 200, &snap)
	if !slices.Equal(snap.Organization.PinnedProjectIDs, want.PinnedProjectIDs) ||
		!slices.Equal(snap.Organization.PinnedNoteIDs, want.PinnedNoteIDs) {
		t.Fatalf("snapshot organization = %+v, want %+v", snap.Organization, want)
	}

	f.request("PUT", "/tasks/organization", model.WorksOrganizationSettings{}, 200, &settings)
	if len(settings.PinnedProjectIDs) != 0 || len(settings.ProjectOrder) != 0 || len(settings.PinnedNoteIDs) != 0 || len(settings.NoteOrder) != 0 {
		t.Fatalf("cleared organization = %+v, want empty", settings)
	}
}
