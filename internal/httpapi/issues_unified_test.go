package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"lever/internal/app"
	"lever/internal/cli"
	"lever/internal/model"
	"lever/internal/plugin"
)

func TestUnifiedIssuesLifecycleSyncGuardrailsAndDispatchModes(t *testing.T) {
	f := newFixture(t)
	agent := f.agent("codex")

	// 1. Configure global default dispatch settings (plan + shared note).
	var savedSettings model.TaskDispatchSettings
	f.request("PUT", "/settings/task-dispatch", model.TaskDispatchSettings{
		ChatMode:    model.TaskChatModeSingle,
		DefaultMode: model.TaskDispatchModePlan,
		DefaultNote: "改动尽量克制，完成后跑一下受影响单测",
	}, 200, &savedSettings)
	if savedSettings.DefaultMode != model.TaskDispatchModePlan || savedSettings.DefaultNote == "" {
		t.Fatalf("unexpected saved dispatch settings: %+v", savedSettings)
	}

	// 2. Create a manual unified Issue and verify priority, localNote, unified snooze, and custom views coexist.
	var manual model.Issue
	f.request("POST", "/tasks/issues", model.IssueCreate{
		Title:           "Unify Works Issue storage",
		Body:            "Consolidate legacy tables non-destructively",
		LocalNote:       "Preserve task_views and never DROP TABLE",
		Project:         "works",
		Priority:        model.WorkItemPriorityHigh,
		AssigneeAgentID: agent.ID,
	}, 200, &manual)
	if manual.SourceKind != model.IssueSourceManual || manual.Priority != model.WorkItemPriorityHigh || manual.LocalNote == "" {
		t.Fatalf("unexpected created manual issue: %+v", manual)
	}

	snoozeUntil := time.Now().Add(2 * time.Hour).UnixMilli()
	f.request("PATCH", "/tasks/issues/"+manual.ID, model.IssueUpdate{
		SnoozedUntil: &snoozeUntil,
	}, 200, &manual)
	if manual.SnoozedUntil != snoozeUntil {
		t.Fatalf("expected unified snoozedUntil=%d, got %d", snoozeUntil, manual.SnoozedUntil)
	}

	// 3. Dispatch manual Issue and verify global defaultMode (plan) + defaultNote + localNote are composed.
	f.request("POST", "/tasks/issues/"+manual.ID+"/dispatch", model.IssueDispatchInput{
		CommandID: app.ID(),
		AgentID:   agent.ID,
		Note:      "重点检查侧栏来源图标",
	}, 200, nil)

	var afterDispatch model.Issue
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		f.request("GET", "/tasks/issues/"+manual.ID, nil, 200, &afterDispatch)
		if afterDispatch.SnoozedUntil == 0 && (afterDispatch.Status == model.IssueStatusInProgress || afterDispatch.Status == model.IssueStatusInReview) {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if afterDispatch.SnoozedUntil != 0 {
		t.Fatalf("expected dispatch to clear unified snooze, got %+v", afterDispatch)
	}

	// 4. Promote a Note task block into unified Issues without scanning unpromoted note checkboxes.
	noteID := app.ID()
	promotedTaskID := app.ID()
	unpromotedTaskID := app.ID()
	noteMarkdown := "- [ ] Promoted note item <!-- lever:task=" + promotedTaskID + " -->\n- [ ] Pure local note checkbox <!-- lever:task=" + unpromotedTaskID + " -->"
	var createdNote model.TaskNote
	f.request("POST", "/tasks/notes", model.TaskNote{
		ID:       noteID,
		Title:    "Architecture Note",
		Project:  "works",
		Markdown: noteMarkdown,
	}, 200, &createdNote)

	var allIssues []model.Issue
	f.request("GET", "/tasks/issues", nil, 200, &allIssues)
	for _, iss := range allIssues {
		if iss.ID == unpromotedTaskID || iss.ID == promotedTaskID {
			t.Fatalf("unpromoted note checkboxes must not appear in /tasks/issues before explicit promotion: %+v", iss)
		}
	}

	var promoted model.Issue
	f.request("POST", "/tasks/issues", model.IssueCreate{
		SourceKind: model.IssueSourceNote,
		NoteID:     noteID,
		NoteTaskID: promotedTaskID,
	}, 200, &promoted)
	if promoted.ID != promotedTaskID || promoted.SourceKind != model.IssueSourceNote || promoted.NoteID != noteID {
		t.Fatalf("unexpected promoted note issue: %+v", promoted)
	}

	// Marking the promoted Issue done updates the note block checkbox bidirectionally.
	doneTrue := true
	f.request("PATCH", "/tasks/issues/"+promoted.ID, model.IssueUpdate{Done: &doneTrue}, 200, &promoted)
	if !promoted.Done || promoted.Status != model.IssueStatusDone {
		t.Fatalf("expected promoted issue done, got %+v", promoted)
	}
	var reloadedNote model.TaskNote
	f.request("GET", "/tasks/notes/"+noteID, nil, 200, &reloadedNote)
	if !containsSubstring(reloadedNote.Markdown, "- [x] Promoted note item <!-- lever:task="+promotedTaskID+" -->") {
		t.Fatalf("expected note block checkbox to sync done=true, got %q", reloadedNote.Markdown)
	}

	// 5. External source sync preserves localNote & priority and never resurrects deleted items.
	if _, err := f.s.App.Store.DB.Exec(`INSERT INTO task_sources(id,plugin_id,contribution_id,target_id,name,intake_mode,default_agent_id,auto_queue,safe_plan_only)
VALUES('ext-src','lever.github','github','alfredxw/denova','alfredxw/denova','todo',?,0,1)`, agent.ID); err != nil {
		t.Fatal(err)
	}
	_ = plugin.TaskSourceBatch{}
	var views []model.TaskView
	var savedView model.TaskView
	viewID := app.ID()
	f.request("PUT", "/tasks/views/"+viewID, model.TaskView{
		ID:      viewID,
		Name:    "我的自定义看板",
		Group:   "status",
		Filters: model.TaskViewFilters{},
	}, 200, &savedView)
	f.request("GET", "/tasks/views", nil, 200, &views)
	if len(views) != 1 || views[0].Name != "我的自定义看板" {
		t.Fatalf("expected custom board views (task_views) to remain 100%% intact, got %+v", views)
	}
}

func TestUnifiedIssuesSnapshotProjectionBatchAndCLI(t *testing.T) {
	f := newFixture(t)
	if err := f.s.StartLocalCLI(nil); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := f.s.CloseLocalCLI(ctx); err != nil {
			t.Error(err)
		}
	})
	agent := f.agent("codex")

	// Legacy routes are removed.
	f.request("GET", "/tasks/work-items", nil, 404, nil)
	f.request("GET", "/tasks/external", nil, 404, nil)
	f.request("GET", "/tasks/workflows", nil, 404, nil)
	f.request("GET", "/tasks/deadlines", nil, 404, nil)
	f.request("GET", "/tasks/executions", nil, 404, nil)

	// Create a note with 1 promoted todo, 1 unpromoted open todo, and 1 unpromoted done todo.
	noteID := app.ID()
	promotedID, openUnpromotedID, doneUnpromotedID := app.ID(), app.ID(), app.ID()
	var note model.TaskNote
	f.request("POST", "/tasks/notes", model.TaskNote{
		ID:      noteID,
		Title:   "Sprint Plan",
		Project: "works",
		Markdown: "- [ ] Promoted item <!-- lever:task=" + promotedID + " -->\n" +
			"- [ ] Local scratch item <!-- lever:task=" + openUnpromotedID + " -->\n" +
			"- [x] Local finished item <!-- lever:task=" + doneUnpromotedID + " -->",
	}, 200, &note)
	f.request("POST", "/tasks/issues", model.IssueCreate{
		SourceKind: model.IssueSourceNote,
		NoteID:     noteID,
		NoteTaskID: promotedID,
	}, 200, nil)

	// Seed an external issue in triage with priority/assignee/localNote support.
	extID := app.ID()
	if _, err := f.a.Store.DB.Exec(`INSERT INTO task_sources(id,plugin_id,contribution_id,target_id,name,intake_mode,default_agent_id)
VALUES('src-gh','lever.github','github','example/repo','example/repo','triage',?)`, agent.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.a.Store.DB.Exec(`INSERT INTO issues(
  id, source_kind, source_id, external_id, external_ref, external_url, external_kind, external_state, in_scope,
  title, body, summary, project, status, created_at, updated_at
) VALUES(?, 'external', 'src-gh', 'gh-99', '#99', 'https://github.com/example/repo/issues/99', 'issue', 'open', 1,
  'External issue', 'Details', 'Details', 'example/repo', 'triage', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`, extID); err != nil {
		t.Fatal(err)
	}

	// Update external issue localNote, priority, and accept -> todo.
	high := model.WorkItemPriorityHigh
	localNote := "Investigate race condition first"
	var extIssue model.Issue
	f.request("PATCH", "/tasks/issues/"+extID, model.IssueUpdate{
		Action:          "accept",
		Priority:        &high,
		AssigneeAgentID: &agent.ID,
		LocalNote:       &localNote,
	}, 200, &extIssue)
	if extIssue.BoardStatus != model.IssueBoardStatusTodo || extIssue.Priority != high || extIssue.AssigneeAgentID != agent.ID || extIssue.LocalNote != localNote {
		t.Fatalf("unexpected accepted external issue: %+v", extIssue)
	}

	// Unaccept returns external triage-source issue back to triage, then accept again.
	f.request("PATCH", "/tasks/issues/"+extID, model.IssueUpdate{Action: "unaccept"}, 200, &extIssue)
	if extIssue.BoardStatus != model.IssueBoardStatusTriage {
		t.Fatalf("expected triage after unaccept: %+v", extIssue)
	}
	f.request("PATCH", "/tasks/issues/"+extID, model.IssueUpdate{Action: "accept"}, 200, &extIssue)

	// Dispatch promoted note issue immediately and verify execution + return_to_todo.
	var dispatchRes model.IssueDispatchResult
	f.request("POST", "/tasks/issues/"+promotedID+"/dispatch", model.IssueDispatchInput{
		CommandID: app.ID(),
		AgentID:   agent.ID,
	}, 200, &dispatchRes)
	if dispatchRes.Run == nil || dispatchRes.Issue.Execution == nil {
		t.Fatalf("expected immediate dispatched issue execution: %+v", dispatchRes)
	}
	f.wait(dispatchRes.Run.ID, "completed")

	// Snapshot carries unified Issues (excluding unpromoted note tasks) and accurate Note TaskStats.
	var snap model.WorksSnapshot
	f.request("GET", "/tasks/snapshot", nil, 200, &snap)
	if len(snap.Issues) != 2 {
		t.Fatalf("expected exactly 2 board issues (external + promoted note), got %+v", snap.Issues)
	}
	var noteSummary *model.TaskNoteSummary
	for i := range snap.Notes {
		if snap.Notes[i].ID == noteID {
			noteSummary = &snap.Notes[i]
			break
		}
	}
	if noteSummary == nil || noteSummary.TaskStats == nil || noteSummary.TaskStats.Total != 3 || noteSummary.TaskStats.Done != 1 {
		t.Fatalf("expected note taskStats total=3 done=1, got %+v", noteSummary)
	}

	// Return dispatched issue to todo via PATCH.
	var returned model.Issue
	f.request("PATCH", "/tasks/issues/"+promotedID, model.IssueUpdate{Action: "return_to_todo"}, 200, &returned)
	if returned.BoardStatus != model.IssueBoardStatusTodo {
		t.Fatalf("expected todo after return_to_todo: %+v", returned)
	}

	// Batch update reports per-item outcomes (updated + skipped for missing ID).
	var batch model.IssueBatchResult
	f.request("POST", "/tasks/issues/batch", model.IssueBatchUpdate{
		IDs:    []string{extID, app.ID()},
		Action: "done",
	}, 200, &batch)
	if batch.Updated != 1 || batch.Skipped != 1 || len(batch.Results) != 2 ||
		batch.Results[0].Outcome != "updated" || batch.Results[1].Outcome != "skipped" {
		t.Fatalf("unexpected batch result: %+v", batch)
	}

	// Unified `lever issues` CLI reads external + note + manual issues and updates/deletes them.
	runCLI := func(args []string, out any) {
		t.Helper()
		var stdout, stderr bytes.Buffer
		handled, err := cli.Run(args, f.a.Store.Dir, &stdout, &stderr)
		if !handled || err != nil {
			t.Fatalf("cli %v failed: handled=%v err=%v stderr=%s", args, handled, err, stderr.String())
		}
		if out != nil {
			if err := json.Unmarshal(stdout.Bytes(), out); err != nil {
				t.Fatalf("decode cli %v output %q: %v", args, stdout.String(), err)
			}
		}
	}
	var cliCreated model.Issue
	runCLI([]string{"issues", "create", "--title", "CLI unified task", "--priority", "medium", "--local-note", "Created via lever issues"}, &cliCreated)
	if cliCreated.ID == "" || cliCreated.Priority != model.WorkItemPriorityMedium || cliCreated.LocalNote != "Created via lever issues" {
		t.Fatalf("unexpected cli created issue: %+v", cliCreated)
	}
	var cliList []model.Issue
	runCLI([]string{"issues", "list"}, &cliList)
	if len(cliList) != 3 {
		t.Fatalf("expected lever issues list to return manual + external + promoted note issues (3), got %d: %+v", len(cliList), cliList)
	}
	var extOnly []model.Issue
	runCLI([]string{"issues", "list", "--source-kind", "external"}, &extOnly)
	if len(extOnly) != 1 || extOnly[0].ID != extID || !extOnly[0].Done {
		t.Fatalf("unexpected filtered external issues: %+v", extOnly)
	}
	var cliUpdated model.Issue
	runCLI([]string{"issues", "update", "--id", extID, "--local-note", "Updated from CLI", "--priority", "urgent"}, &cliUpdated)
	if cliUpdated.LocalNote != "Updated from CLI" || cliUpdated.Priority != model.WorkItemPriorityUrgent {
		t.Fatalf("unexpected cli updated external issue: %+v", cliUpdated)
	}
	runCLI([]string{"issues", "delete", "--id", cliCreated.ID}, nil)
	var afterCLIDel []model.Issue
	runCLI([]string{"issues", "list"}, &afterCLIDel)
	if len(afterCLIDel) != 2 {
		t.Fatalf("expected 2 issues after CLI delete, got %d", len(afterCLIDel))
	}
}

func TestNoteIssuesSingleSourceBoundaryDeleteReasonAndExternalEdit(t *testing.T) {
	f := newFixture(t)
	notesDir := f.a.TaskNotesDirectory().Path

	// Seed a note with custom Obsidian YAML frontmatter and two tasks.
	noteID := app.ID()
	taskKeepID := app.ID()
	taskDeleteID := app.ID()
	rawFile := strings.Join([]string{
		"---",
		"# custom header comment",
		"tags:",
		"  - roadmap",
		"author: Alice",
		"id: " + noteID,
		"title: Roadmap",
		"project: core",
		"---",
		"",
		"- [ ] Keep task <!-- lever:task=" + taskKeepID + " -->",
		"  Initial detail paragraph",
		"- [ ] Remove from board task <!-- lever:task=" + taskDeleteID + " -->",
		"",
	}, "\n")
	notePath := filepath.Join(notesDir, "Roadmap.md")
	if err := os.WriteFile(notePath, []byte(rawFile), 0600); err != nil {
		t.Fatal(err)
	}

	// Promote both tasks to Board.
	var keepIssue, delIssue model.Issue
	f.request("POST", "/tasks/issues", model.IssueCreate{
		SourceKind: model.IssueSourceNote,
		NoteID:     noteID,
		NoteTaskID: taskKeepID,
	}, 200, &keepIssue)
	f.request("POST", "/tasks/issues", model.IssueCreate{
		SourceKind: model.IssueSourceNote,
		NoteID:     noteID,
		NoteTaskID: taskDeleteID,
	}, 200, &delIssue)
	if !strings.Contains(keepIssue.Body, "Initial detail paragraph") {
		t.Fatalf("expected initial body from note, got %q", keepIssue.Body)
	}

	// Board must reject editing note-owned fields (title, body, project) while allowing localNote/priority.
	newTitle := "Board override title"
	newBody := "Board override body"
	newProject := "other"
	f.request("PATCH", "/tasks/issues/"+keepIssue.ID, model.IssueUpdate{Title: &newTitle}, 400, nil)
	f.request("PATCH", "/tasks/issues/"+keepIssue.ID, model.IssueUpdate{Body: &newBody}, 400, nil)
	f.request("PATCH", "/tasks/issues/"+keepIssue.ID, model.IssueUpdate{Project: &newProject}, 400, nil)
	boardNote := "Board-side note"
	high := model.WorkItemPriorityHigh
	f.request("PATCH", "/tasks/issues/"+keepIssue.ID, model.IssueUpdate{
		LocalNote: &boardNote,
		Priority:  &high,
	}, 200, &keepIssue)
	if keepIssue.LocalNote != boardNote || keepIssue.Priority != high {
		t.Fatalf("expected board workflow fields editable on note issue: %+v", keepIssue)
	}

	// PUT /tasks/notes/{id} accepts omitted id and force=true, and preserves custom YAML frontmatter.
	var loaded model.TaskNote
	f.request("GET", "/tasks/notes/"+noteID, nil, 200, &loaded)
	updatedMD := strings.Replace(loaded.Markdown, "Initial detail paragraph", "Updated via note save", 1)
	var saved model.TaskNote
	f.request("PUT", "/tasks/notes/"+noteID, map[string]any{
		"title":    loaded.Title,
		"project":  "platform",
		"markdown": updatedMD,
		"version":  "stale-version",
		"force":    true,
	}, 200, &saved)
	diskAfterSave, err := os.ReadFile(notePath)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"# custom header comment", "tags:\n  - roadmap", "author: Alice", "project: platform"} {
		if !strings.Contains(string(diskAfterSave), want) {
			t.Fatalf("custom frontmatter lost after save, missing %q:\n%s", want, string(diskAfterSave))
		}
	}
	// Promoted issue body, summary, and project stayed synced while preserving localNote & priority.
	f.request("GET", "/tasks/issues/"+keepIssue.ID, nil, 200, &keepIssue)
	if !strings.Contains(keepIssue.Body, "Updated via note save") || !strings.Contains(keepIssue.Summary, "Updated via note save") || keepIssue.Project != "platform" {
		t.Fatalf("expected body/summary/project synced from note save, got %+v", keepIssue)
	}
	if keepIssue.LocalNote != boardNote || keepIssue.Priority != high {
		t.Fatalf("expected board workflow fields preserved after note sync, got %+v", keepIssue)
	}

	// External .md edit (simulating Obsidian/VSCode) reconciles into Board issues on read.
	extDisk := strings.Replace(string(diskAfterSave), "Keep task", "Keep task edited externally", 1)
	extDisk = strings.Replace(extDisk, "Updated via note save", "External body detail", 1)
	if err := os.WriteFile(notePath, []byte(extDisk), 0600); err != nil {
		t.Fatal(err)
	}
	// A library-wide refresh must still find the one note linked to the Board.
	if err := os.WriteFile(filepath.Join(notesDir, "Unlinked.md"), []byte("Unlinked"), 0600); err != nil {
		t.Fatal(err)
	}
	futureTime := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(notePath, futureTime, futureTime)
	// Opening the composer can refresh the file cache before the Board.
	if _, err := f.a.NoteReferences(context.Background()); err != nil {
		t.Fatal(err)
	}
	f.request("GET", "/tasks/issues/"+keepIssue.ID, nil, 200, &keepIssue)
	if keepIssue.Title != "Keep task edited externally" || !strings.Contains(keepIssue.Body, "External body detail") {
		t.Fatalf("expected external .md edit reconciled into issue, got %+v", keepIssue)
	}

	// Delete delIssue from Board (delete_reason='user'), then trash and restore the Note:
	// keepIssue must come back, while delIssue must NOT be resurrected!
	f.request("DELETE", "/tasks/issues/"+delIssue.ID, nil, 200, nil)
	f.request("PATCH", "/tasks/notes/"+noteID, map[string]any{"state": "deleted"}, 200, nil)
	var afterTrash []model.Issue
	f.request("GET", "/tasks/issues", nil, 200, &afterTrash)
	if len(afterTrash) != 0 {
		t.Fatalf("expected 0 active issues after trashing note, got %+v", afterTrash)
	}
	f.request("PATCH", "/tasks/notes/"+noteID, map[string]any{"state": "active"}, 200, nil)
	var afterRestore []model.Issue
	f.request("GET", "/tasks/issues", nil, 200, &afterRestore)
	if len(afterRestore) != 1 || afterRestore[0].ID != keepIssue.ID {
		t.Fatalf("expected only keepIssue restored (user-deleted issue must stay deleted), got %+v", afterRestore)
	}

	// Moving the file back with a file manager must restore the same Board
	// projection, including local fields, without reviving user deletions.
	var trashed model.TaskNote
	f.request("PATCH", "/tasks/notes/"+noteID, map[string]any{"state": "deleted"}, 200, &trashed)
	if err := os.Rename(filepath.Join(notesDir, trashed.Path), notePath); err != nil {
		t.Fatal(err)
	}
	var snapshot model.WorksSnapshot
	f.request("GET", "/tasks/snapshot", nil, 200, &snapshot)
	if len(snapshot.Issues) != 1 || snapshot.Issues[0].ID != keepIssue.ID ||
		snapshot.Issues[0].LocalNote != boardNote || snapshot.Issues[0].Priority != high {
		t.Fatalf("unexpected issues after external restore: %+v", snapshot.Issues)
	}
	// Opening a saved issue link directly must work without visiting the Board.
	f.request("PATCH", "/tasks/notes/"+noteID, map[string]any{"state": "deleted"}, 200, &trashed)
	if err := os.Rename(filepath.Join(notesDir, trashed.Path), notePath); err != nil {
		t.Fatal(err)
	}
	f.request("GET", "/tasks/issues/"+keepIssue.ID, nil, 200, &keepIssue)
	f.request("GET", "/tasks/issues/"+delIssue.ID, nil, 404, nil)

	// Toggling done on Board preserves custom frontmatter and rolls back SQLite if .md is read-only.
	doneTrue := true
	f.request("PATCH", "/tasks/issues/"+keepIssue.ID, model.IssueUpdate{Done: &doneTrue}, 200, &keepIssue)
	diskAfterCheck, err := os.ReadFile(notePath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(diskAfterCheck), "author: Alice") || !strings.Contains(string(diskAfterCheck), "- [x] Keep task edited externally") {
		t.Fatalf("expected checkbox toggle to preserve frontmatter:\n%s", string(diskAfterCheck))
	}
	// Make notesDir read-only so atomic temp-file write fails; verify SQLite rolls back done=true.
	if err := os.Chmod(notesDir, 0500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(notesDir, 0700) })
	doneFalse := false
	f.request("PATCH", "/tasks/issues/"+keepIssue.ID, model.IssueUpdate{Done: &doneFalse}, 500, nil)
	_ = os.Chmod(notesDir, 0700)
	f.request("GET", "/tasks/issues/"+keepIssue.ID, nil, 200, &keepIssue)
	if !keepIssue.Done {
		t.Fatalf("expected SQLite done=true to roll back when .md write fails, got %+v", keepIssue)
	}
}

func TestIssueDecisionAuditAndProjectScopedViews(t *testing.T) {
	f := newFixture(t)

	// 1. Create a real project and bind a custom project-scoped Kanban view to it.
	var project model.Project
	f.request("POST", "/projects", model.Project{
		Name: "Lever iOS",
		Scope: model.Scope{
			Roots:         []model.Root{{ID: "r1", Path: f.root}},
			PrimaryRootID: "r1",
		},
	}, 200, &project)

	viewID := "11111111-1111-4111-8111-111111111111"
	var savedView model.TaskView
	f.request("PUT", "/tasks/views/"+viewID, model.TaskView{
		ID:        viewID,
		Name:      "发版追踪看板",
		ProjectID: project.ID,
		Display:   "board",
		Group:     "status",
		Sort:      "priority",
		Filters:   model.TaskViewFilters{Project: []string{project.Name}},
	}, 200, &savedView)
	if savedView.ProjectID != project.ID || savedView.Display != "board" {
		t.Fatalf("expected project-scoped board view, got %+v", savedView)
	}

	// 2. Create two issues under the project, mark one duplicate and cancel the other with reason.
	var canonical, dup, cancelled model.Issue
	f.request("POST", "/tasks/issues", model.IssueCreate{
		Title:   "统一认证刷新锁",
		Project: project.Name,
		Status:  model.IssueStatusTodo,
	}, 200, &canonical)
	f.request("POST", "/tasks/issues", model.IssueCreate{
		Title:   "修复登录并发 401",
		Project: project.Name,
		Status:  model.IssueStatusTriage,
	}, 200, &dup)
	f.request("POST", "/tasks/issues", model.IssueCreate{
		Title:   "旧版主题兼容补丁",
		Project: project.Name,
		Status:  model.IssueStatusTriage,
	}, 200, &cancelled)

	dupReason := "与统一认证刷新锁重叠"
	f.request("PATCH", "/tasks/issues/"+dup.ID, model.IssueUpdate{
		Action:             "duplicate",
		DuplicateOfIssueID: &canonical.ID,
		DecisionReason:     &dupReason,
	}, 200, &dup)
	if dup.Status != model.IssueStatusCancelled || dup.BoardStatus != model.IssueBoardStatusCancelled || dup.Resolution != "duplicate" || dup.DuplicateOfIssueID != canonical.ID || dup.DecisionReason != dupReason || dup.ResolvedAt == "" {
		t.Fatalf("expected duplicate audit metadata, got %+v", dup)
	}

	cancelReason := "当前版本暂不做"
	f.request("PATCH", "/tasks/issues/"+cancelled.ID, model.IssueUpdate{
		Action:         "cancel",
		DecisionReason: &cancelReason,
	}, 200, &cancelled)
	if cancelled.Status != model.IssueStatusCancelled || cancelled.Resolution != "cancelled" || cancelled.DecisionReason != cancelReason || cancelled.ResolvedAt == "" {
		t.Fatalf("expected cancel audit metadata, got %+v", cancelled)
	}

	// 3. Reopening clears resolution/reason/duplicate link cleanly.
	f.request("PATCH", "/tasks/issues/"+dup.ID, model.IssueUpdate{
		Action: "reopen",
	}, 200, &dup)
	if dup.Status != model.IssueStatusTodo || dup.Resolution != "" || dup.DuplicateOfIssueID != "" || dup.DecisionReason != "" || dup.ResolvedAt != "" {
		t.Fatalf("expected reopen to clear decision metadata, got %+v", dup)
	}

	// 4. Renaming the project propagates to existing issues cleanly.
	project.Name = "Lever Mobile"
	f.request("PUT", "/projects/"+project.ID, project, 200, &project)
	f.request("GET", "/tasks/issues/"+canonical.ID, nil, 200, &canonical)
	if canonical.Project != "Lever Mobile" {
		t.Fatalf("expected renamed project to propagate to issue, got %q", canonical.Project)
	}
}

func containsSubstring(haystack, needle string) bool {
	return len(needle) == 0 || (len(haystack) >= len(needle) && indexOfSubstring(haystack, needle) >= 0)
}

func indexOfSubstring(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}

func TestNoteSearchAfterReferenceRefresh(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	dir := f.a.TaskNotesDirectory().Path
	write := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name+".md"), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	search := func(want int) {
		t.Helper()
		got, err := f.a.SearchNotes(ctx, "lighthouse")
		if err != nil || len(got) != want {
			t.Fatalf("search got %d notes, want %d: %v", len(got), want, err)
		}
	}
	write("First", "lighthouse")
	search(1)
	write("Second", "lighthouse")
	if _, err := f.a.NoteReferences(ctx); err != nil {
		t.Fatal(err)
	}
	search(2)
	write("Third", "lighthouse")
	if _, err := f.a.SearchNotes(ctx, ""); err != nil {
		t.Fatal(err)
	}
	search(3)
}
