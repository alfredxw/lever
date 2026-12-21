package app

import (
	"encoding/json"
	"errors"
	"testing"

	"lever/internal/model"
)

func TestSaveTaskNotePrevMutationIDFastForwardAndThirdPartyConflict(t *testing.T) {
	dir := t.TempDir()
	a := openForStarterAgentTest(t, dir)
	ctx := t.Context()

	noteID := "33333333-3333-4333-8333-333333333333"

	// 1. Offline-created note (M1) followed by a second offline POST (M2) with prevMutationId=M1
	// (simulating Mac waking to apply M1 and sleeping again before mobile refreshed).
	if _, err := a.CreateTaskNote(ctx, model.TaskNote{
		ID:         noteID,
		Title:      "Offline Draft",
		Markdown:   "Paragraph one",
		MutationID: "mut-create-1",
	}); err != nil {
		t.Fatalf("CreateTaskNote M1: %v", err)
	}

	updatedCreate, err := a.CreateTaskNote(ctx, model.TaskNote{
		ID:             noteID,
		Title:          "Offline Draft",
		Markdown:       "Paragraph one revised offline",
		MutationID:     "mut-create-2",
		PrevMutationID: "mut-create-1",
	})
	if err != nil {
		t.Fatalf("CreateTaskNote M2 with prevMutationId failed: %v", err)
	}
	if updatedCreate.Markdown != "Paragraph one revised offline" {
		t.Fatalf("unexpected markdown after offline create fast-forward: %q", updatedCreate.Markdown)
	}

	// 2. Offline edit #1 (M3) advances version v_a -> v_b; offline edit #2 (M4) arrives
	// still carrying stale version v_a + overlapping line edit + prevMutationId=M3.
	// Because no third party touched the note, it must fast-forward without 409 conflict.
	if _, err := a.SaveTaskNote(ctx, noteID, model.TaskNote{
		ID:         noteID,
		Title:      "Offline Draft",
		Version:    updatedCreate.Version,
		Markdown:   "Line 1 first offline edit",
		MutationID: "mut-edit-3",
		Base: &model.TaskNoteBase{
			Title:    updatedCreate.Title,
			Markdown: updatedCreate.Markdown,
		},
	}); err != nil {
		t.Fatalf("SaveTaskNote M3: %v", err)
	}

	savedM4, err := a.SaveTaskNote(ctx, noteID, model.TaskNote{
		ID:             noteID,
		Title:          "Offline Draft",
		Version:        updatedCreate.Version, // stale version from before M3
		Markdown:       "Line 1 second offline edit",
		MutationID:     "mut-edit-4",
		PrevMutationID: "mut-edit-3",
		Base: &model.TaskNoteBase{
			Title:    updatedCreate.Title,
			Markdown: updatedCreate.Markdown,
		},
	})
	if err != nil {
		t.Fatalf("SaveTaskNote M4 fast-forward failed: %v", err)
	}
	if savedM4.Markdown != "Line 1 second offline edit" {
		t.Fatalf("unexpected markdown after M4 fast-forward: %q", savedM4.Markdown)
	}

	// 3. Simulate a Host restart (clearing in-memory noteMutations) where remote_mailbox
	// still holds M4's applied receipt; M5 with prevMutationId=M4 must still fast-forward.
	a.notesMu.Lock()
	a.noteMutations = nil
	a.noteMutationOrder = nil
	a.notesMu.Unlock()

	receiptJSON, _ := json.Marshal(map[string]any{
		"status": "applied",
		"result": map[string]any{
			"status": 200,
			"body":   savedM4,
		},
	})
	_, err = a.Store.DB.ExecContext(ctx, "INSERT OR IGNORE INTO remote_memberships(hub,space,origin,credential,epoch) VALUES('local','local','','','e1')")
	if err != nil {
		t.Fatalf("seed remote_memberships: %v", err)
	}
	_, err = a.Store.DB.ExecContext(ctx, "INSERT OR REPLACE INTO remote_mailbox(hub,space,id,result) VALUES('local','local',?,?)", "dropbox:mut-edit-4", string(receiptJSON))
	if err != nil {
		t.Fatalf("seed remote_mailbox: %v", err)
	}

	savedM5, err := a.SaveTaskNote(ctx, noteID, model.TaskNote{
		ID:             noteID,
		Title:          "Offline Draft",
		Version:        updatedCreate.Version, // still stale
		Markdown:       "Line 1 third offline edit after restart",
		MutationID:     "mut-edit-5",
		PrevMutationID: "mut-edit-4",
		Base: &model.TaskNoteBase{
			Title:    updatedCreate.Title,
			Markdown: updatedCreate.Markdown,
		},
	})
	if err != nil {
		t.Fatalf("SaveTaskNote M5 fast-forward via remote_mailbox failed: %v", err)
	}
	if savedM5.Markdown != "Line 1 third offline edit after restart" {
		t.Fatalf("unexpected markdown after M5: %q", savedM5.Markdown)
	}

	// 4. Third-party edit modifies the same line on the Host -> M6 with prevMutationId=M5
	// MUST NOT fast-forward and must return ErrTaskNoteVersion to protect third-party work.
	_, err = a.SaveTaskNote(ctx, noteID, model.TaskNote{
		ID:       noteID,
		Title:    "Offline Draft",
		Version:  savedM5.Version,
		Markdown: "Line 1 edited on Mac by user",
	})
	if err != nil {
		t.Fatalf("third-party SaveTaskNote: %v", err)
	}

	_, err = a.SaveTaskNote(ctx, noteID, model.TaskNote{
		ID:             noteID,
		Title:          "Offline Draft",
		Version:        updatedCreate.Version,
		Markdown:       "Line 1 fourth offline edit conflicting with Mac",
		MutationID:     "mut-edit-6",
		PrevMutationID: "mut-edit-5",
		Base: &model.TaskNoteBase{
			Title:    updatedCreate.Title,
			Markdown: updatedCreate.Markdown,
		},
	})
	if !errors.Is(err, ErrTaskNoteVersion) {
		t.Fatalf("expected ErrTaskNoteVersion when third-party edited note, got %v", err)
	}
}

func TestSaveTaskNoteMergedPriorMutationDoesNotFastForward(t *testing.T) {
	dir := t.TempDir()
	a := openForStarterAgentTest(t, dir)
	ctx := t.Context()

	noteID := "44444444-4444-4444-8444-444444444444"
	baseMarkdown := "Alpha\n\nBeta\n\nGamma"
	created, err := a.CreateTaskNote(ctx, model.TaskNote{
		ID:       noteID,
		Title:    "Shared Note",
		Markdown: baseMarkdown,
	})
	if err != nil {
		t.Fatalf("CreateTaskNote: %v", err)
	}

	// Host makes a third-party edit to Gamma (version v0 -> vHost).
	hostEdited, err := a.SaveTaskNote(ctx, noteID, model.TaskNote{
		ID:       noteID,
		Title:    "Shared Note",
		Version:  created.Version,
		Markdown: "Alpha\n\nBeta\n\nGamma edited on Host",
	})
	if err != nil {
		t.Fatalf("Host SaveTaskNote: %v", err)
	}

	// Offline client edit #1 (M1) based on v0 edits Alpha only -> 3-way merges cleanly with Host's Gamma edit (Merged=true).
	mergedM1, err := a.SaveTaskNote(ctx, noteID, model.TaskNote{
		ID:         noteID,
		Title:      "Shared Note",
		Version:    created.Version,
		Markdown:   "Alpha offline 1\n\nBeta\n\nGamma",
		MutationID: "mut-merged-1",
		Base: &model.TaskNoteBase{
			Title:    "Shared Note",
			Markdown: baseMarkdown,
		},
	})
	if err != nil {
		t.Fatalf("SaveTaskNote M1 merge: %v", err)
	}
	if !mergedM1.Merged {
		t.Fatalf("expected M1 to be marked Merged=true")
	}
	if mergedM1.Markdown != "Alpha offline 1\n\nBeta\n\nGamma edited on Host" {
		t.Fatalf("unexpected merged M1 markdown: %q", mergedM1.Markdown)
	}
	_ = hostEdited

	// Offline client edit #2 (M2) still has stale base v0 (without Host's Gamma edit),
	// edits Beta, and references prevMutationId=M1. Because M1 was Merged=true,
	// M2 MUST NOT fast-forward (which would wipe Host's Gamma edit); it must fall
	// through to 3-way merge and preserve Host's edit!
	savedM2, err := a.SaveTaskNote(ctx, noteID, model.TaskNote{
		ID:             noteID,
		Title:          "Shared Note",
		Version:        created.Version,
		Markdown:       "Alpha offline 1\n\nBeta offline 2\n\nGamma",
		MutationID:     "mut-merged-2",
		PrevMutationID: "mut-merged-1",
		Base: &model.TaskNoteBase{
			Title:    "Shared Note",
			Markdown: baseMarkdown,
		},
	})
	if err != nil {
		t.Fatalf("SaveTaskNote M2 should 3-way merge preserving Host edit, got err: %v", err)
	}
	if !savedM2.Merged {
		t.Fatalf("expected M2 to be Merged=true")
	}
	wantM2 := "Alpha offline 1\n\nBeta offline 2\n\nGamma edited on Host"
	if savedM2.Markdown != wantM2 {
		t.Fatalf("M2 silently overwrote third-party Host edit!\ngot:  %q\nwant: %q", savedM2.Markdown, wantM2)
	}

	// Simulate Host restart where M2's merged receipt lives in remote_mailbox under a sender-scoped key.
	// M3 referencing M2 must ALSO decline fast-forward and preserve Host's edit!
	a.notesMu.Lock()
	a.noteMutations = nil
	a.noteMutationOrder = nil
	a.notesMu.Unlock()

	receiptJSON, _ := json.Marshal(map[string]any{
		"status": "applied",
		"result": map[string]any{
			"status": 200,
			"body":   savedM2,
		},
	})
	if _, err := a.Store.DB.ExecContext(ctx, "INSERT OR IGNORE INTO remote_memberships(hub,space,origin,credential,epoch) VALUES('local','local','','','e1')"); err != nil {
		t.Fatalf("seed remote_memberships: %v", err)
	}
	if _, err := a.Store.DB.ExecContext(ctx, "INSERT OR REPLACE INTO remote_mailbox(hub,space,id,result) VALUES('local','local',?,?)", "dropbox:peer-dev-1:mut-merged-2", string(receiptJSON)); err != nil {
		t.Fatalf("seed remote_mailbox: %v", err)
	}

	savedM3, err := a.SaveTaskNote(ctx, noteID, model.TaskNote{
		ID:              noteID,
		Title:           "Shared Note",
		Version:         created.Version,
		Markdown:        "Alpha offline 1\n\nBeta offline 2\n\nGamma",
		MutationID:      "mut-merged-3",
		PrevMutationID:  "mut-merged-2",
		PrevMutationIDs: []string{"mut-merged-2", "mut-merged-1"},
		Base: &model.TaskNoteBase{
			Title:    "Shared Note",
			Markdown: baseMarkdown,
		},
	})
	if err != nil {
		t.Fatalf("SaveTaskNote M3 after restart: %v", err)
	}
	if savedM3.Markdown != wantM2 {
		t.Fatalf("M3 after restart overwrote Host edit!\ngot:  %q\nwant: %q", savedM3.Markdown, wantM2)
	}
}

func TestSaveTaskNotePrevMutationIDsChainAfterReplaceKeySkip(t *testing.T) {
	dir := t.TempDir()
	a := openForStarterAgentTest(t, dir)
	ctx := t.Context()

	noteID := "55555555-5555-4555-8555-555555555555"
	created, err := a.CreateTaskNote(ctx, model.TaskNote{
		ID:       noteID,
		Title:    "Chain Note",
		Markdown: "Line 1 initial",
	})
	if err != nil {
		t.Fatalf("CreateTaskNote: %v", err)
	}

	// M1 drains onto the Host and updates Line 1.
	savedM1, err := a.SaveTaskNote(ctx, noteID, model.TaskNote{
		ID:         noteID,
		Title:      "Chain Note",
		Version:    created.Version,
		Markdown:   "Line 1 edit M1",
		MutationID: "mut-chain-1",
		Base: &model.TaskNoteBase{
			Title:    "Chain Note",
			Markdown: "Line 1 initial",
		},
	})
	if err != nil {
		t.Fatalf("SaveTaskNote M1: %v", err)
	}

	// Simulate Host restart where M1 is stored under a sender-scoped dropbox mailbox ID.
	a.notesMu.Lock()
	a.noteMutations = nil
	a.noteMutationOrder = nil
	a.notesMu.Unlock()

	receiptJSON, _ := json.Marshal(map[string]any{
		"status": "applied",
		"result": map[string]any{
			"status": 200,
			"body":   savedM1,
		},
	})
	if _, err := a.Store.DB.ExecContext(ctx, "INSERT OR IGNORE INTO remote_memberships(hub,space,origin,credential,epoch) VALUES('local','local','','','e1')"); err != nil {
		t.Fatalf("seed remote_memberships: %v", err)
	}
	if _, err := a.Store.DB.ExecContext(ctx, "INSERT OR REPLACE INTO remote_mailbox(hub,space,id,result) VALUES('local','local',?,?)", "dropbox:ios-device-9:mut-chain-1", string(receiptJSON)); err != nil {
		t.Fatalf("seed remote_mailbox: %v", err)
	}

	// M2 was superseded in the Dropbox by ReplaceKey before draining, so the Host never saw M2.
	// M3 arrives with PrevMutationID="mut-chain-2" AND PrevMutationIDs=["mut-chain-2","mut-chain-1"].
	// It must match mut-chain-1 via sender-scoped remote_mailbox and fast-forward cleanly!
	savedM3, err := a.SaveTaskNote(ctx, noteID, model.TaskNote{
		ID:              noteID,
		Title:           "Chain Note",
		Version:         created.Version, // stale version from before M1
		Markdown:        "Line 1 edit M3 after M2 replaced",
		MutationID:      "mut-chain-3",
		PrevMutationID:  "mut-chain-2",
		PrevMutationIDs: []string{"mut-chain-2", "mut-chain-1"},
		Base: &model.TaskNoteBase{
			Title:    "Chain Note",
			Markdown: "Line 1 initial",
		},
	})
	if err != nil {
		t.Fatalf("SaveTaskNote M3 with prevMutationIds failed: %v", err)
	}
	if savedM3.Markdown != "Line 1 edit M3 after M2 replaced" {
		t.Fatalf("unexpected markdown after M3 fast-forward: %q", savedM3.Markdown)
	}
	if len(savedM3.PrevMutationIDs) != 0 {
		t.Fatalf("expected PrevMutationIDs to be cleared in response, got %+v", savedM3.PrevMutationIDs)
	}
}
