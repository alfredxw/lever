package httpapi_test

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"lever/internal/app"
	"lever/internal/lanclient"
	"lever/internal/model"
	"lever/internal/multinode"
	"lever/internal/remote"
	p "lever/internal/remoteproto"
)

func TestWorksThroughPeer(t *testing.T) {
	ctx := t.Context()
	f := newFixture(t)
	defer func() { f.s.Remote.Close() }()
	agent := f.agent("codex")

	rawTicket, err := f.s.Remote.Manage(ctx, remote.Management{Action: "lan_ticket"})
	if err != nil {
		t.Fatal(err)
	}
	ticket := rawTicket.(remote.LANTicketResult)
	paired := ticket.Scope

	var phone multinode.Accounts
	if err := phone.Pair(ctx, ticket.Link, "Phone", "ios"); err != nil {
		t.Fatal(err)
	}
	var lan lanclient.Client
	var dir multinode.MobileDirectory
	dir.Refresh(ctx, phone, &lan)

	node := f.a.Store.DeviceID
	base := "/api/nodes/" + node + "/"

	call := func(method, path string, body any, out any) int {
		t.Helper()
		var bodyStr string
		if body != nil {
			raw, _ := json.Marshal(body)
			bodyStr = string(raw)
		}
		raw, _, matched, err := dir.Request(ctx, phone.SpacePath(), method, path, bodyStr)
		if !matched {
			t.Fatalf("unmatched path: %s", path)
		}
		if err != nil {
			var he *p.HTTPError
			if errors.As(err, &he) {
				return he.Status
			}
			t.Fatalf("%s %s: %v", method, path, err)
		}
		if out != nil {
			if err := json.Unmarshal(raw, out); err != nil {
				t.Fatalf("%s %s: %v %s", method, path, err, raw)
			}
		}
		return 200
	}
	expect := func(method, path string, body, out any) {
		t.Helper()
		if status := call(method, path, body, out); status != 200 {
			t.Fatalf("%s %s: %d", method, path, status)
		}
	}

	doc := func(paragraphs ...string) string {
		return strings.Join(paragraphs, "\n\n")
	}
	var note model.TaskNote
	expect("POST", base+"tasks/notes", model.TaskNote{ID: app.ID(), Title: "Plan", Markdown: doc("one", "two", "three")}, &note)
	if call("POST", base+"tasks/automations", map[string]any{"name": "x"}, nil) != 403 {
		t.Fatal("a workspace grant changed an automation")
	}

	t.Run("an edit of an older version merges", func(t *testing.T) {
		desktop := note
		desktop.Markdown = doc("ONE", "two", "three")
		if _, err := f.a.SaveTaskNote(ctx, note.ID, desktop); err != nil {
			t.Fatal(err)
		}
		edit := note
		edit.Markdown = doc("one", "two", "THREE")
		edit.Base = &model.TaskNoteBase{Title: note.Title, Markdown: note.Markdown}
		expect("PUT", base+"tasks/notes/"+note.ID, edit, &note)
		if !strings.Contains(note.Markdown, "ONE") || !strings.Contains(note.Markdown, "THREE") {
			t.Fatalf("merged note %s", note.Markdown)
		}
	})

	t.Run("views, handover, queues and admin webhook tokens follow access levels", func(t *testing.T) {
		itemID := app.ID()
		expect("POST", base+"tasks/issues", map[string]any{"id": itemID, "title": "Queued item"}, nil)

		viewID := app.ID()
		var view model.TaskView
		expect("PUT", base+"tasks/views/"+viewID, model.TaskView{
			ID: viewID, Name: "Focus", Group: "project", Sort: "priority",
		}, &view)
		if view.Revision != 1 {
			t.Fatalf("saved view %+v", view)
		}

		expect("PUT", base+"tasks/notes/"+note.ID+"/handover", model.NoteHandover{AgentID: agent.ID, OneClick: true}, nil)
		expect("PATCH", base+"tasks/notes/"+note.ID, map[string]string{"state": "archived"}, nil)
		expect("PATCH", base+"tasks/notes/"+note.ID, map[string]string{"state": "active"}, nil)

		if call("PATCH", base+"agents/"+agent.ID+"/task-queue", map[string]any{"taskConcurrency": 3}, nil) != 403 {
			t.Fatal("workspace peer changed agent task queue settings")
		}

		if _, err := f.s.Remote.Manage(ctx, remote.Management{Action: "access", Scope: paired, AccessLevel: p.AccessAdmin}); err != nil {
			t.Fatal(err)
		}
		paused := true
		concurrency := 3
		expect("PATCH", base+"agents/"+agent.ID+"/task-queue", model.AgentTaskQueueSettings{
			TaskConcurrency: &concurrency, TaskQueuePaused: &paused,
		}, nil)
		expect("POST", base+"tasks/queue", model.TaskQueueInput{
			Record: model.TaskRecordWorkItem,
			TaskDispatch: model.TaskDispatch{
				TaskID: itemID, CommandID: app.ID(), AgentID: agent.ID, Title: "Queued item", Text: "Queued item",
			},
		}, nil)

		var snap model.WorksSnapshot
		expect("GET", base+"tasks/snapshot", nil, &snap)
		if q := snap.AgentQueues[agent.ID]; q.TaskConcurrency == nil || *q.TaskConcurrency != 3 || q.TaskQueuePaused == nil || !*q.TaskQueuePaused {
			t.Fatalf("agent queue snapshot %+v", q)
		}

		var created model.Automation
		expect("POST", base+"tasks/automations", model.AutomationInput{
			Name:        "Hook",
			Prompt:      "Handle webhook",
			Trigger:     model.AutomationTrigger{Kind: "event"},
			Destination: model.AutomationDestination{Mode: "topic", AgentID: agent.ID},
		}, &created)
		if created.EventToken == "" || created.EventURL == "" {
			t.Fatalf("admin created webhook missing token/url: %+v", created)
		}

		if _, err := f.s.Remote.Manage(ctx, remote.Management{Action: "access", Scope: paired, AccessLevel: p.AccessWorkspace}); err != nil {
			t.Fatal(err)
		}
		var redacted model.AutomationSnapshot
		expect("GET", base+"tasks/automation-snapshot", nil, &redacted)
		if len(redacted.Automations) != 1 || redacted.Automations[0].EventToken != "" || redacted.Automations[0].EventURL != "" {
			t.Fatalf("workspace peer received webhook secret: %+v", redacted.Automations)
		}
	})
}
