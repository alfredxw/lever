package httpapi_test

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"lever/internal/app"
	"lever/internal/model"
	"lever/internal/notes"
)

func TestTaskDispatchUsesSavedNoteAndKeepsTopicLink(t *testing.T) {
	f := newFixture(t)
	agent := f.agent("codex")
	newNote := func(title string) model.TaskNote {
		t.Helper()
		input := model.TaskNoteSummary{ID: app.ID(), Title: title}
		var note model.TaskNote
		f.request("POST", "/tasks/notes", input, 200, &note)
		return note
	}
	note, other := newNote("Work"), newNote("Ideas")
	taskID := app.ID()
	content := func(title string, done bool) string {
		mark := " "
		if done {
			mark = "x"
		}
		return fmt.Sprintf("- [%s] %s <!-- lever:task=%s -->", mark, title, taskID)
	}
	draft := note
	draft.Markdown = content("Check search", false)
	f.request("PUT", "/tasks/notes/"+note.ID, draft, 200, &note)
	f.request("PUT", "/tasks/notes/"+note.ID, draft, 200, nil)
	draft.Title = "Other window"
	f.request("PUT", "/tasks/notes/"+note.ID, draft, 409, nil)
	other.Markdown = note.Markdown
	f.request("PUT", "/tasks/notes/"+other.ID, other, 409, nil)

	input := model.IssueDispatchInput{
		NoteID: note.ID, Version: draft.Version, CommandID: app.ID(),
		AgentID: agent.ID, Title: "Check search", Text: "Check search\n\nSteps to reproduce",
	}
	dispatchPath := "/tasks/issues/" + taskID + "/dispatch"
	f.request("POST", dispatchPath, input, 409, nil)
	input.Version = note.Version
	var dispatchRes model.IssueDispatchResult
	f.request("POST", dispatchPath, input, 200, &dispatchRes)
	run := *dispatchRes.Run
	f.wait(run.ID, "completed")

	note.Markdown = content("Search checklist", true)
	f.request("PUT", "/tasks/notes/"+note.ID, note, 200, &note)
	var replayRes model.IssueDispatchResult
	f.request("POST", dispatchPath, input, 200, &replayRes)
	replay := *replayRes.Run
	if replay.ID != run.ID || replay.ChatID != run.ChatID {
		t.Fatalf("retry created a different execution: %#v", replay)
	}
	note.Markdown = content("Search checklist", false)
	f.request("PUT", "/tasks/notes/"+note.ID, note, 200, &note)
	input.CommandID, input.Version = app.ID(), note.Version
	f.request("POST", dispatchPath, input, 409, nil)
	note.Markdown = content("Search checklist", true)
	f.request("PUT", "/tasks/notes/"+note.ID, note, 200, &note)

	var issues []model.Issue
	f.request("GET", "/tasks/issues", nil, 200, &issues)
	if len(issues) != 1 || issues[0].Execution == nil || issues[0].Execution.ChatID != run.ChatID ||
		!issues[0].Execution.Topic || issues[0].Execution.SessionID != run.SessionID ||
		issues[0].Execution.Status != "completed" || !issues[0].Execution.Done || issues[0].Execution.NoteID != note.ID {
		t.Fatalf("wrong task execution after acceptance: %#v", issues)
	}
	exec0 := issues[0].Execution
	library := filepath.Join(f.a.Store.Dir, "notes")
	original := filepath.Join(library, filepath.FromSlash(note.Path))
	moved := filepath.Join(library, "Archive", "Renamed.md")
	if err := os.Mkdir(filepath.Dir(moved), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(original, moved); err != nil {
		t.Fatal(err)
	}
	onDisk, err := os.ReadFile(moved)
	if err != nil {
		t.Fatal(err)
	}
	edited := strings.Replace(string(onDisk), "Search checklist", "Edited externally", 1)
	if edited == string(onDisk) {
		t.Fatal("saved note text is missing from the Markdown file")
	}
	if err := os.WriteFile(moved, []byte(edited), 0600); err != nil {
		t.Fatal(err)
	}
	stale := note
	stale.Title = "Stale draft"
	f.request("PUT", "/tasks/notes/"+note.ID, stale, 409, nil)
	f.request("GET", "/tasks/notes/"+note.ID, nil, 200, &note)
	if note.Path != "Archive/Renamed.md" || !strings.Contains(note.Markdown, "Edited externally") {
		t.Fatalf("missing external note change: %#v", note)
	}

	var source model.TaskLocation
	f.request("GET", "/tasks/locate/"+taskID, nil, 200, &source)
	if source.NoteID != note.ID {
		t.Fatalf("task links to the wrong note: %#v", source)
	}
	var chat model.ChatView
	f.request("GET", "/chats/"+run.ChatID, nil, 200, &chat)
	if chat.Chat.Source != "user" || len(chat.Sessions) != 1 ||
		chat.Sessions[0].Kind != "topic" || chat.Sessions[0].Source != "note" || chat.Sessions[0].TaskID != taskID || chat.Sessions[0].Title != "Check search" ||
		len(chat.Runs) != 1 || chat.Runs[0].Input != input.Text {
		t.Fatalf("editing the note changed the Chat or its input: %#v", chat)
	}
	if chat.Runs[0].FinishedAt == "" || exec0.DispatchedAt != chat.Sessions[0].CreatedAt ||
		exec0.ActivityAt != chat.Runs[0].FinishedAt {
		t.Fatalf("task activity does not reflect the Chat and finished run: %#v", exec0)
	}
}

func TestNoteHandoverReusesChatAndRespectsOverrides(t *testing.T) {
	f := newFixture(t)
	agent, other := f.agent("codex"), f.agent("claude")
	var note model.TaskNote
	f.request("POST", "/tasks/notes", model.TaskNoteSummary{ID: app.ID(), Title: "Release"}, 200, &note)
	path := "/tasks/notes/" + note.ID
	titles := []string{"First", "Pinned", "Follow-up", "Other Agent"}
	ids := make(map[string]string)
	lines := make([]string, 0, len(titles))
	for _, title := range titles {
		id := app.ID()
		ids[title] = id
		lines = append(lines, fmt.Sprintf("- [ ] %s <!-- lever:task=%s -->", title, id))
	}
	note.Markdown = strings.Join(lines, "\n")
	f.request("PUT", path, note, 200, &note)
	dispatch := func(agentID, title, text string) model.Run {
		t.Helper()
		var res model.IssueDispatchResult
		f.request("POST", "/tasks/issues/"+ids[title]+"/dispatch", model.IssueDispatchInput{
			NoteID: note.ID, Version: note.Version, AgentID: agentID,
			CommandID: app.ID(), Title: title, Text: text,
		}, 200, &res)
		return *res.Run
	}
	firstRun := dispatch(agent.ID, "First", "[approval]")
	f.wait(firstRun.ID, "waiting_user")
	// Establish the foreground main session on agent's canonical main Chat so an extra
	// explicitly created Chat used for NoteHandover override stays secondary.
	f.wait(f.send(firstRun.ChatID, "main", "", "seed canonical main").ID, "completed")
	existing := f.chat(agent)
	settings := model.NoteHandover{AgentID: agent.ID, ChatID: existing.ID, OneClick: true}
	f.request("PUT", path+"/handover", settings, 200, nil)
	var saved model.NoteHandover
	f.request("GET", path+"/handover", nil, 200, &saved)
	expectedSaved := model.NoteHandover{AgentID: agent.ID, OneClick: true}
	if saved != expectedSaved {
		t.Fatalf("saved handover settings: got %+v, want %+v", saved, expectedSaved)
	}
	pinnedRun := dispatch(agent.ID, "Pinned", "Direct for canonical main Chat")
	f.wait(pinnedRun.ID, "completed")
	otherRun := dispatch(other.ID, "Other Agent", "Use the selected Agent's own Chat")
	f.wait(otherRun.ID, "completed")
	if otherRun.ChatID == existing.ID || otherRun.ChatID == firstRun.ChatID || otherRun.AgentID != other.ID {
		t.Fatalf("Agent override did not resolve its own Chat: %+v", otherRun)
	}

	f.request("PUT", path+"/handover", model.NoteHandover{}, 200, nil)
	againRun := dispatch(agent.ID, "Follow-up", "Use the canonical Chat again")
	f.wait(againRun.ID, "completed")
	f.request("POST", "/runs/"+firstRun.ID+"/stop", nil, 200, nil)
	if pinnedRun.ChatID != firstRun.ChatID {
		t.Fatalf("handover should converge onto canonical main Chat %s, got %+v", firstRun.ChatID, pinnedRun)
	}
	if againRun.ChatID != firstRun.ChatID || againRun.SessionID == firstRun.SessionID {
		t.Fatalf("handover did not reuse the note Chat with a new Topic: %+v and %+v", firstRun, againRun)
	}
	reply := f.send(againRun.ChatID, "reply", againRun.SessionID, deliverTask)
	if delivered := f.wait(reply.ID, "completed"); delivered.Task == nil || delivered.Task.ID != ids["Follow-up"] || !delivered.TaskCompletionRequested {
		t.Fatalf("Topic follow-up lost its task binding: %+v", delivered)
	}
	// The Note writeback runs after the completed run is persisted.
	for deadline := time.Now().Add(2 * time.Second); ; {
		f.request("GET", path, nil, 200, &note)
		markers, err := notes.Markers(note.Markdown)
		if err != nil || markers[ids["First"]].Done {
			t.Fatalf("Topic completion changed the wrong note block: %v, %v", markers, err)
		}
		if markers[ids["Follow-up"]].Done {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("Topic completion did not reach the assigned note block")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestTaskDispatchSendsOwnedImages(t *testing.T) {
	f := newFixture(t)
	agent := f.agent("codex")
	var note model.TaskNote
	f.request("POST", "/tasks/notes", model.TaskNoteSummary{ID: app.ID(), Title: "Screenshots"}, 200, &note)
	path := "/tasks/notes/" + note.ID
	png, err := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+jRZkAAAAASUVORK5CYII=")
	if err != nil {
		t.Fatal(err)
	}
	picture := func(asset app.NoteAsset) string {
		return fmt.Sprintf("![%s](%s)", asset.Name, asset.Path)
	}
	upload := func(name string, data []byte) app.NoteAsset {
		t.Helper()
		asset, err := f.a.SaveNoteAsset(t.Context(), note.ID, name, data)
		if err != nil || !asset.Image {
			t.Fatalf("save %s: %#v, %v", name, asset, err)
		}
		return asset
	}
	first, second := upload("before.png", png), upload("after.png", png)
	outside, nested := upload("unrelated.png", png), upload("subtask.png", png)
	tooLarge := make([]byte, (5<<20)+1)
	copy(tooLarge, png)
	large := upload("too-large.png", tooLarge)
	taskID, subtaskID := app.ID(), app.ID()
	board := func(name string) string {
		return fmt.Sprintf("[![%s](%s)](.assets/%s)", name, first.Path, strings.Repeat("1", 64))
	}
	save := func(extra ...string) {
		t.Helper()
		lines := []string{
			fmt.Sprintf("- [ ] Compare the screenshots <!-- lever:task=%s -->", taskID),
			"",
			"  " + picture(first),
			"",
			"  " + board("Design"),
			"",
			"  " + picture(second),
			"",
			fmt.Sprintf("  - [ ] Subtask <!-- lever:task=%s -->", subtaskID),
			"",
			"    " + picture(nested),
			"",
			"    " + board("Nested"),
		}
		for _, item := range extra {
			lines = append(lines, "", "  "+item)
		}
		lines = append(lines, "", picture(outside), "", board("Unrelated"))
		note.Markdown = strings.Join(lines, "\n")
		f.request("PUT", path, note, 200, &note)
	}
	input := model.IssueDispatchInput{
		NoteID: note.ID, CommandID: app.ID(), AgentID: agent.ID,
		Title: "Compare the screenshots", Text: "[wire] Compare the screenshots",
	}
	dispatchPath := "/tasks/issues/" + taskID + "/dispatch"
	for _, rejected := range []app.NoteAsset{
		{Path: ".assets/" + strings.Repeat("0", 64), Name: "missing.png", Image: true},
		large,
	} {
		save(picture(rejected))
		input.Version = note.Version
		var failure map[string]string
		f.request("POST", dispatchPath, input, 400, &failure)
		if !strings.Contains(failure["error"], rejected.Name) {
			t.Fatalf("dispatch did not identify the rejected image: %v", failure)
		}
		entries, err := os.ReadDir(filepath.Join(f.a.Store.Dir, "attachments"))
		if err != nil && !errors.Is(err, os.ErrNotExist) || len(entries) != 0 {
			t.Fatalf("dispatch left attachment files after rejection: %v, %v", entries, err)
		}
	}

	save()
	input.Version = note.Version
	var dispatchRes model.IssueDispatchResult
	f.request("POST", dispatchPath, input, 200, &dispatchRes)
	run := f.wait(dispatchRes.Run.ID, "completed")
	if len(run.Attachments) != 3 || run.Attachments[0].Name != first.Name || run.Attachments[1].Name != "Design.png" || run.Attachments[2].Name != second.Name {
		t.Fatalf("wrong task attachments: %#v", run.Attachments)
	}
	var receipt struct {
		Images int    `json:"images"`
		Input  string `json:"input"`
	}
	if len(run.Items) != 1 || json.Unmarshal([]byte(strings.TrimPrefix(run.Items[0].Text, "wire:")), &receipt) != nil ||
		receipt.Images != 3 || !strings.Contains(receipt.Input, input.Text) {
		t.Fatalf("runtime did not receive the text, screenshots and board preview: %#v", run.Items)
	}
	if err := os.Remove(filepath.Join(f.a.Store.Dir, "notes", filepath.FromSlash(first.Path))); err != nil {
		t.Fatal(err)
	}
	var replayRes model.IssueDispatchResult
	f.request("POST", dispatchPath, input, 200, &replayRes)
	replay := *replayRes.Run
	if replay.ID != run.ID || len(replay.Attachments) != len(run.Attachments) {
		t.Fatalf("dispatch replay did not return the accepted run: %#v", replay)
	}
	for i, file := range replay.Attachments {
		data, err := os.ReadFile(f.a.AttachmentPath(file))
		if err != nil || !bytes.Equal(data, png) || file.ID != run.Attachments[i].ID || file.ChatID != run.ChatID {
			t.Fatalf("missing Chat snapshot %s: %#v, %v", file.Name, file, err)
		}
	}
}
