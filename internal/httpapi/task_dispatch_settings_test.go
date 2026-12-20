package httpapi_test

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"lever/internal/app"
	"lever/internal/model"
)

func TestTaskDispatchChatModes(t *testing.T) {
	t.Setenv("GH_TOKEN", "fixture")
	original := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = original })
	const updated = "2026-11-13T06:00:00Z"
	http.DefaultTransport = githubFixture(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host != "api.github.com" {
			return original.RoundTrip(req)
		}
		h := http.Header{"Date": {time.Date(2026, time.November, 13, 6, 0, 0, 0, time.UTC).Format(http.TimeFormat)}}
		var body string
		switch req.URL.Path {
		case "/repos/example/mode", "/repositories/303":
			body = `{"id":303,"full_name":"example/mode"}`
		case "/repositories/303/issues":
			if req.URL.Query().Get("state") == "open" {
				body = `[{"node_id":"m1","number":1,"updated_at":"` + updated + `","state":"open","title":"Ext single"},` +
					`{"node_id":"m2","number":2,"updated_at":"` + updated + `","state":"open","title":"Ext bySource"},` +
					`{"node_id":"m3","number":3,"updated_at":"` + updated + `","state":"open","title":"Ext newChat"}]`
			} else {
				body = "[]"
			}
		default:
			return &http.Response{StatusCode: 404, Header: h, Body: io.NopCloser(strings.NewReader("{}"))}, nil
		}
		return &http.Response{StatusCode: 200, Header: h, Body: io.NopCloser(strings.NewReader(body))}, nil
	})

	f := newFixture(t)
	agentA, agentB := f.agent("codex"), f.agent("claude")

	// Default setting is "single", and invalid values are rejected.
	var settings model.TaskDispatchSettings
	f.request("GET", "/settings/task-dispatch", nil, 200, &settings)
	if settings.ChatMode != model.TaskChatModeSingle {
		t.Fatalf("expected default task chat mode single, got %+v", settings)
	}
	f.request("PUT", "/settings/task-dispatch", model.TaskDispatchSettings{ChatMode: "bogus"}, 400, nil)

	// Prepare one note with 5 tasks and one external task source with 3 tasks.
	var note model.TaskNote
	f.request("POST", "/tasks/notes", model.TaskNoteSummary{ID: app.ID(), Title: "Sprint"}, 200, &note)
	noteTaskTitles := []string{"Note single", "Note pinned single", "Note bySource", "Note newChat", "Note pinned newChat"}
	noteTaskIDs := map[string]string{}
	lines := make([]string, 0, len(noteTaskTitles))
	for _, title := range noteTaskTitles {
		id := app.ID()
		noteTaskIDs[title] = id
		lines = append(lines, fmt.Sprintf("- [ ] %s <!-- lever:task=%s -->", title, id))
	}
	note.Markdown = strings.Join(lines, "\n")
	f.request("PUT", "/tasks/notes/"+note.ID, note, 200, &note)

	var source model.TaskSource
	f.request("POST", "/tasks/sources", map[string]string{
		"pluginId": "lever.github", "contributionId": "github", "target": "example/mode",
	}, 200, &source)
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(25 * time.Millisecond) {
		var sources []model.TaskSource
		f.request("GET", "/tasks/sources", nil, 200, &sources)
		if len(sources) == 1 && !sources[0].SyncPending && sources[0].LastSyncedAt > 0 && sources[0].Error == "" {
			break
		}
	}
	var extList []model.Issue
	f.request("GET", "/tasks/issues", nil, 200, &extList)
	extByTitle := map[string]model.Issue{}
	for _, item := range extList {
		if item.SourceKind == model.IssueSourceExternal {
			extByTitle[item.Title] = item
		}
	}
	if len(extByTitle) != 3 {
		t.Fatalf("expected 3 external issues, got %+v", extList)
	}

	dispatchNow := func(id string, in model.IssueDispatchInput) model.Run {
		t.Helper()
		var res model.IssueDispatchResult
		f.request("POST", "/tasks/issues/"+id+"/dispatch", in, 200, &res)
		if res.Run == nil {
			t.Fatalf("expected immediate dispatch run for %s, got %+v", id, res)
		}
		return *res.Run
	}

	// 1. Default "single" mode: workItem, note task, and external task on agentA share ONE "works" Chat with 3 Topics.
	var wiSingle, wiOther model.Issue
	f.request("POST", "/tasks/issues", model.IssueCreate{Title: "WI single"}, 200, &wiSingle)
	f.request("POST", "/tasks/issues", model.IssueCreate{Title: "WI agentB"}, 200, &wiOther)

	wiSingleRun := dispatchNow(wiSingle.ID, model.IssueDispatchInput{CommandID: app.ID(), AgentID: agentA.ID})
	f.wait(wiSingleRun.ID, "completed")

	noteSingleRun := dispatchNow(noteTaskIDs["Note single"], model.IssueDispatchInput{
		NoteID: note.ID, Version: note.Version, CommandID: app.ID(), AgentID: agentA.ID,
		Title: "Note single", Text: "Note single body",
	})
	f.wait(noteSingleRun.ID, "completed")

	extSingleRun := dispatchNow(extByTitle["Ext single"].ID, model.IssueDispatchInput{
		CommandID: app.ID(), AgentID: agentA.ID,
	})
	f.wait(extSingleRun.ID, "completed")

	wiOtherRun := dispatchNow(wiOther.ID, model.IssueDispatchInput{CommandID: app.ID(), AgentID: agentB.ID})
	f.wait(wiOtherRun.ID, "completed")

	if noteSingleRun.ChatID != wiSingleRun.ChatID || extSingleRun.ChatID != wiSingleRun.ChatID {
		t.Fatalf("single mode did not share one works Chat: wi=%s note=%s ext=%s", wiSingleRun.ChatID, noteSingleRun.ChatID, extSingleRun.ChatID)
	}
	if wiSingleRun.SessionID == noteSingleRun.SessionID || noteSingleRun.SessionID == extSingleRun.SessionID || wiSingleRun.SessionID == extSingleRun.SessionID {
		t.Fatal("single mode tasks did not open distinct Topics")
	}
	if wiOtherRun.ChatID == wiSingleRun.ChatID {
		t.Fatal("different Agents shared a works Chat")
	}
	var worksChat model.ChatView
	f.request("GET", "/chats/"+wiSingleRun.ChatID, nil, 200, &worksChat)
	if worksChat.Chat.Source != "works" || worksChat.Chat.Title != "Works" || len(worksChat.Sessions) != 3 {
		t.Fatalf("unexpected unified works Chat: %+v", worksChat)
	}

	// Explicit NoteHandover.ChatID still overrides "single" mode.
	pinnedChat := f.chat(agentA)
	f.request("PUT", "/tasks/notes/"+note.ID+"/handover", model.NoteHandover{
		AgentID: agentA.ID, ChatID: pinnedChat.ID,
	}, 200, nil)
	pinnedSingleRun := dispatchNow(noteTaskIDs["Note pinned single"], model.IssueDispatchInput{
		NoteID: note.ID, Version: note.Version, CommandID: app.ID(), AgentID: agentA.ID,
		Title: "Note pinned single", Text: "Pinned single body",
	})
	f.wait(pinnedSingleRun.ID, "completed")
	if pinnedSingleRun.ChatID != pinnedChat.ID || pinnedSingleRun.Operation != "topic" {
		t.Fatalf("explicit note handover did not override single mode: %+v", pinnedSingleRun)
	}
	f.request("PUT", "/tasks/notes/"+note.ID+"/handover", model.NoteHandover{}, 200, nil)

	// 2. "bySource" mode: workItem, note, and external source each get their own dedicated Chat + Topic.
	f.request("PUT", "/settings/task-dispatch", model.TaskDispatchSettings{ChatMode: model.TaskChatModeBySource}, 200, &settings)
	if settings.ChatMode != model.TaskChatModeBySource {
		t.Fatalf("expected bySource mode, got %+v", settings)
	}
	var wiBySource model.Issue
	f.request("POST", "/tasks/issues", model.IssueCreate{Title: "WI bySource"}, 200, &wiBySource)

	wiBySourceRun := dispatchNow(wiBySource.ID, model.IssueDispatchInput{CommandID: app.ID(), AgentID: agentA.ID})
	f.wait(wiBySourceRun.ID, "completed")

	noteBySourceRun := dispatchNow(noteTaskIDs["Note bySource"], model.IssueDispatchInput{
		NoteID: note.ID, Version: note.Version, CommandID: app.ID(), AgentID: agentA.ID,
		Title: "Note bySource", Text: "Note bySource body",
	})
	f.wait(noteBySourceRun.ID, "completed")

	extBySourceRun := dispatchNow(extByTitle["Ext bySource"].ID, model.IssueDispatchInput{
		CommandID: app.ID(), AgentID: agentA.ID,
	})
	f.wait(extBySourceRun.ID, "completed")

	if wiBySourceRun.ChatID == wiSingleRun.ChatID || wiBySourceRun.ChatID == noteBySourceRun.ChatID ||
		noteBySourceRun.ChatID == extBySourceRun.ChatID || wiBySourceRun.ChatID == extBySourceRun.ChatID {
		t.Fatalf("bySource mode did not isolate per-source Chats: wi=%s note=%s ext=%s works=%s",
			wiBySourceRun.ChatID, noteBySourceRun.ChatID, extBySourceRun.ChatID, wiSingleRun.ChatID)
	}
	var wiChat, noteChat, extChat model.ChatView
	f.request("GET", "/chats/"+wiBySourceRun.ChatID, nil, 200, &wiChat)
	f.request("GET", "/chats/"+noteBySourceRun.ChatID, nil, 200, &noteChat)
	f.request("GET", "/chats/"+extBySourceRun.ChatID, nil, 200, &extChat)
	if wiChat.Chat.Source != "workItem" || wiChat.Chat.Title != "Work items" || wiChat.Sessions[0].Kind != "topic" {
		t.Fatalf("unexpected bySource workItem Chat: %+v", wiChat)
	}
	if noteChat.Chat.Source != "note" || noteChat.Chat.NoteID != note.ID || noteChat.Chat.Title != "Sprint" || noteChat.Sessions[0].Kind != "topic" {
		t.Fatalf("unexpected bySource note Chat: %+v", noteChat)
	}
	if extChat.Chat.Source != "taskSource" || extChat.Chat.TaskSourceID != source.ID || extChat.Chat.Title != "example/mode" || extChat.Sessions[0].Kind != "topic" {
		t.Fatalf("unexpected bySource external Chat: %+v", extChat)
	}

	// 3. "newChat" mode: each task creates a standalone source="task" Chat with main session,
	//    origin-linked work items remain non-intrusive with a conversation Reference,
	//    and explicit NoteHandover.ChatID still overrides "newChat".
	f.request("PUT", "/settings/task-dispatch", model.TaskDispatchSettings{ChatMode: model.TaskChatModeNewChat}, 200, &settings)
	if settings.ChatMode != model.TaskChatModeNewChat {
		t.Fatalf("expected newChat mode, got %+v", settings)
	}

	originChat := f.chat(agentA)
	originRun := f.wait(f.send(originChat.ID, "main", "", "origin context for newChat mode").ID, "completed")
	var wiNewChat model.Issue
	f.request("POST", "/tasks/issues", model.IssueCreate{
		Title:       "WI newChat",
		OriginRunID: originRun.ID,
	}, 200, &wiNewChat)

	wiNewRun := dispatchNow(wiNewChat.ID, model.IssueDispatchInput{CommandID: app.ID(), AgentID: agentA.ID})
	wiNewDone := f.wait(wiNewRun.ID, "completed")

	noteNewRun := dispatchNow(noteTaskIDs["Note newChat"], model.IssueDispatchInput{
		NoteID: note.ID, Version: note.Version, CommandID: app.ID(), AgentID: agentA.ID,
		Title: "Note newChat", Text: "Note newChat body",
	})
	f.wait(noteNewRun.ID, "completed")

	extNewRun := dispatchNow(extByTitle["Ext newChat"].ID, model.IssueDispatchInput{
		CommandID: app.ID(), AgentID: agentA.ID,
	})
	f.wait(extNewRun.ID, "completed")

	if wiNewRun.ChatID == originChat.ID || wiNewRun.ChatID == noteNewRun.ChatID || noteNewRun.ChatID == extNewRun.ChatID {
		t.Fatalf("newChat mode did not create standalone Chats: wi=%s note=%s ext=%s origin=%s",
			wiNewRun.ChatID, noteNewRun.ChatID, extNewRun.ChatID, originChat.ID)
	}
	if len(wiNewDone.References) != 1 || wiNewDone.References[0].Kind != "chat" || wiNewDone.References[0].ID != originRun.SessionID {
		t.Fatalf("origin-linked work item in newChat mode lost its origin Reference: %+v", wiNewDone.References)
	}
	for label, check := range map[string]struct {
		chatID string
		taskID string
		title  string
	}{
		"workItem": {wiNewRun.ChatID, wiNewChat.ID, "WI newChat"},
		"note":     {noteNewRun.ChatID, noteTaskIDs["Note newChat"], "Note newChat"},
		"external": {extNewRun.ChatID, extByTitle["Ext newChat"].ID, "Ext newChat"},
	} {
		var view model.ChatView
		f.request("GET", "/chats/"+check.chatID, nil, 200, &view)
		if view.Chat.Source != "task" || view.Chat.TaskID != check.taskID || view.Chat.Title != check.title ||
			len(view.Sessions) != 1 || view.Sessions[0].Kind != "main" {
			t.Fatalf("unexpected newChat view for %s: %+v", label, view)
		}
	}

	// Explicit NoteHandover.ChatID still overrides "newChat" mode.
	f.request("PUT", "/tasks/notes/"+note.ID+"/handover", model.NoteHandover{
		AgentID: agentA.ID, ChatID: pinnedChat.ID,
	}, 200, nil)
	pinnedNewRun := dispatchNow(noteTaskIDs["Note pinned newChat"], model.IssueDispatchInput{
		NoteID: note.ID, Version: note.Version, CommandID: app.ID(), AgentID: agentA.ID,
		Title: "Note pinned newChat", Text: "Pinned newChat body",
	})
	f.wait(pinnedNewRun.ID, "completed")
	if pinnedNewRun.ChatID != pinnedChat.ID || pinnedNewRun.Operation != "topic" {
		t.Fatalf("explicit note handover did not override newChat mode: %+v", pinnedNewRun)
	}
}

func TestTaskDispatchModelSelection(t *testing.T) {
	f := newFixture(t)
	var agent model.Agent
	f.request("POST", "/agents", model.Agent{
		Name: "Custom Codex",
		Profile: model.Profile{
			Provider:     "codex",
			Model:        "gpt-5.3-codex",
			Permission:   "full_access",
			Instructions: "profile-v1",
			Scope:        model.Scope{Roots: []model.Root{{ID: "root", Path: f.root}}, PrimaryRootID: "root"},
			Skills:       []string{},
			Delegations:  []model.DelegationRule{},
		},
	}, 200, &agent)

	// 1. Direct dispatch with same-provider model/effort override inherits Profile permission (full_access).
	var item1 model.Issue
	f.request("POST", "/tasks/issues", model.IssueCreate{Title: "Same provider model override"}, 200, &item1)
	cmd1 := app.ID()
	sameProviderSel := &model.Selection{Provider: "codex", Model: "gpt-5.4", Effort: "high", Fast: true}
	var res1 model.IssueDispatchResult
	f.request("POST", "/tasks/issues/"+item1.ID+"/dispatch", model.IssueDispatchInput{
		CommandID: cmd1, AgentID: agent.ID, Selection: sameProviderSel,
	}, 200, &res1)
	done1 := f.wait(res1.Run.ID, "completed")
	if done1.Selection.Provider != "codex" || done1.Selection.Model != "gpt-5.4" ||
		done1.Selection.Effort != "high" || !done1.Selection.Fast || done1.Selection.Permission != "full_access" {
		t.Fatalf("unexpected same-provider selection resolution: %+v", done1.Selection)
	}

	// Idempotency: identical retry returns the same run, changing Selection returns 409.
	var replay model.IssueDispatchResult
	f.request("POST", "/tasks/issues/"+item1.ID+"/dispatch", model.IssueDispatchInput{
		CommandID: cmd1, AgentID: agent.ID, Selection: sameProviderSel,
	}, 200, &replay)
	if replay.Run == nil || replay.Run.ID != res1.Run.ID {
		t.Fatalf("idempotent retry returned different run: %+v vs %+v", replay.Run, res1.Run)
	}
	f.request("POST", "/tasks/issues/"+item1.ID+"/dispatch", model.IssueDispatchInput{
		CommandID: cmd1, AgentID: agent.ID, Selection: &model.Selection{Provider: "codex", Model: "gpt-5.3-codex"},
	}, 409, nil)

	// 2. Direct dispatch switching provider maps the Agent's cross-provider permission policy (full_access -> full_access).
	var item2 model.Issue
	f.request("POST", "/tasks/issues", model.IssueCreate{Title: "Cross provider override"}, 200, &item2)
	var res2 model.IssueDispatchResult
	f.request("POST", "/tasks/issues/"+item2.ID+"/dispatch", model.IssueDispatchInput{
		CommandID: app.ID(), AgentID: agent.ID,
		Selection: &model.Selection{Provider: "claude", Model: "claude-opus-4-6", Effort: "medium"},
	}, 200, &res2)
	done2 := f.wait(res2.Run.ID, "completed")
	if done2.Selection.Provider != "claude" || done2.Selection.Model != "claude-opus-4-6" ||
		done2.Selection.Effort != "medium" || done2.Selection.Permission != "full_access" || done2.Handoff {
		t.Fatalf("unexpected cross-provider task selection: %+v handoff=%v", done2.Selection, done2.Handoff)
	}

	// 3. Direct note dispatch also honors Selection and Agent permission policy.
	var note model.TaskNote
	f.request("POST", "/tasks/notes", model.TaskNoteSummary{ID: app.ID(), Title: "Models"}, 200, &note)
	noteTaskID := app.ID()
	note.Markdown = fmt.Sprintf("- [ ] Note model task <!-- lever:task=%s -->", noteTaskID)
	f.request("PUT", "/tasks/notes/"+note.ID, note, 200, &note)
	var noteRes model.IssueDispatchResult
	f.request("POST", "/tasks/issues/"+noteTaskID+"/dispatch", model.IssueDispatchInput{
		NoteID: note.ID, Version: note.Version, CommandID: app.ID(),
		AgentID: agent.ID, Title: "Note model task", Text: "Run with chosen model",
		Selection: &model.Selection{Provider: "claude", Model: "claude-sonnet-4-6"},
	}, 200, &noteRes)
	noteDone := f.wait(noteRes.Run.ID, "completed")
	if noteDone.Selection.Provider != "claude" || noteDone.Selection.Model != "claude-sonnet-4-6" || noteDone.Selection.Permission != "full_access" {
		t.Fatalf("note dispatch did not honor selection: %+v", noteDone.Selection)
	}

	// 4. Invalid provider selection is rejected directly on dispatch.
	var badItem model.Issue
	f.request("POST", "/tasks/issues", model.IssueCreate{Title: "Bad provider"}, 200, &badItem)
	f.request("POST", "/tasks/issues/"+badItem.ID+"/dispatch", model.IssueDispatchInput{
		CommandID: app.ID(), AgentID: agent.ID,
		Selection: &model.Selection{Provider: "nonexistent-provider", Model: "foo"},
	}, 400, nil)
}
