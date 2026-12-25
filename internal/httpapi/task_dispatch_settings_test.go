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
	if worksChat.Chat.Source != "user" || len(worksChat.Sessions) != 3 {
		t.Fatalf("unexpected canonical main Chat for tasks: %+v", worksChat)
	}
	sourcesByID := map[string]string{}
	for _, s := range worksChat.Sessions {
		sourcesByID[s.ID] = s.Source
	}
	if sourcesByID[wiSingleRun.SessionID] != "workItem" || sourcesByID[noteSingleRun.SessionID] != "note" || sourcesByID[extSingleRun.SessionID] != "taskSource" {
		t.Fatalf("expected per-Topic task source attribution, got %+v", sourcesByID)
	}

	// Establish the foreground main session on agentA's canonical main Chat so an extra
	// explicitly created Chat used for NoteHandover override stays secondary.
	f.wait(f.send(wiSingleRun.ChatID, "main", "", "seed canonical main").ID, "completed")

	// Legacy NoteHandover.ChatID is stripped on save and note dispatches always converge onto canonical main Chat.
	extraChat := f.chat(agentA)
	var savedHandover model.NoteHandover
	f.request("PUT", "/tasks/notes/"+note.ID+"/handover", model.NoteHandover{
		AgentID: agentA.ID, ChatID: extraChat.ID,
	}, 200, &savedHandover)
	if savedHandover.ChatID != "" {
		t.Fatalf("expected note handover ChatID to be normalized empty, got %+v", savedHandover)
	}
	pinnedSingleRun := dispatchNow(noteTaskIDs["Note pinned single"], model.IssueDispatchInput{
		NoteID: note.ID, Version: note.Version, CommandID: app.ID(), AgentID: agentA.ID,
		Title: "Note pinned single", Text: "Pinned single body",
	})
	f.wait(pinnedSingleRun.ID, "completed")
	if pinnedSingleRun.ChatID != wiSingleRun.ChatID || pinnedSingleRun.Operation != "topic" {
		t.Fatalf("note handover should converge onto canonical main Chat %s, got %+v", wiSingleRun.ChatID, pinnedSingleRun)
	}
	f.request("PUT", "/tasks/notes/"+note.ID+"/handover", model.NoteHandover{}, 200, nil)

	// 2. Legacy "bySource" setting still routes all tasks as Topics onto canonical main Chat
	//    with per-Topic source attribution.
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

	if wiBySourceRun.ChatID != wiSingleRun.ChatID || noteBySourceRun.ChatID != wiSingleRun.ChatID || extBySourceRun.ChatID != wiSingleRun.ChatID {
		t.Fatalf("tasks should unify onto canonical main Chat: wi=%s note=%s ext=%s canonical=%s",
			wiBySourceRun.ChatID, noteBySourceRun.ChatID, extBySourceRun.ChatID, wiSingleRun.ChatID)
	}
	if wiBySourceRun.SessionID == noteBySourceRun.SessionID || noteBySourceRun.SessionID == extBySourceRun.SessionID {
		t.Fatalf("each task should open a distinct Topic: wi=%s note=%s ext=%s", wiBySourceRun.SessionID, noteBySourceRun.SessionID, extBySourceRun.SessionID)
	}

	// 3. Legacy "newChat" setting also routes tasks as Topics onto canonical main Chat,
	//    origin-linked work items keep their conversation Reference,
	//    and explicit NoteHandover.ChatID still overrides routing.
	f.request("PUT", "/settings/task-dispatch", model.TaskDispatchSettings{ChatMode: model.TaskChatModeNewChat}, 200, &settings)
	if settings.ChatMode != model.TaskChatModeNewChat {
		t.Fatalf("expected newChat mode, got %+v", settings)
	}

	originChat := f.chat(agentB)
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

	if wiNewRun.ChatID != wiSingleRun.ChatID || noteNewRun.ChatID != wiSingleRun.ChatID || extNewRun.ChatID != wiSingleRun.ChatID {
		t.Fatalf("all tasks should unify onto canonical main Chat: wi=%s note=%s ext=%s canonical=%s",
			wiNewRun.ChatID, noteNewRun.ChatID, extNewRun.ChatID, wiSingleRun.ChatID)
	}
	if len(wiNewDone.References) != 1 || wiNewDone.References[0].Kind != "chat" || wiNewDone.References[0].ID != originRun.SessionID {
		t.Fatalf("origin-linked work item lost its origin Reference: %+v", wiNewDone.References)
	}
	for label, check := range map[string]struct {
		sessionID string
		source    string
		taskID    string
		title     string
	}{
		"workItem": {wiNewRun.SessionID, "workItem", wiNewChat.ID, "WI newChat"},
		"note":     {noteNewRun.SessionID, "note", noteTaskIDs["Note newChat"], "Note newChat"},
		"external": {extNewRun.SessionID, "taskSource", extByTitle["Ext newChat"].ID, "Ext newChat"},
	} {
		var sview model.SessionView
		f.request("GET", "/sessions/"+check.sessionID, nil, 200, &sview)
		if sview.Session.Kind != "topic" || sview.Session.Source != check.source || sview.Session.TaskID != check.taskID || sview.Session.Title != check.title {
			t.Fatalf("unexpected task Topic session for %s: %+v", label, sview.Session)
		}
	}

	// NoteHandover always routes onto canonical main Chat even if legacy ChatID is passed.
	f.request("PUT", "/tasks/notes/"+note.ID+"/handover", model.NoteHandover{
		AgentID: agentA.ID, ChatID: extraChat.ID,
	}, 200, nil)
	pinnedNewRun := dispatchNow(noteTaskIDs["Note pinned newChat"], model.IssueDispatchInput{
		NoteID: note.ID, Version: note.Version, CommandID: app.ID(), AgentID: agentA.ID,
		Title: "Note pinned newChat", Text: "Pinned newChat body",
	})
	f.wait(pinnedNewRun.ID, "completed")
	if pinnedNewRun.ChatID != wiSingleRun.ChatID || pinnedNewRun.Operation != "topic" {
		t.Fatalf("note handover should converge onto canonical main Chat %s, got %+v", wiSingleRun.ChatID, pinnedNewRun)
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
