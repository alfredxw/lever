package httpapi_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"lever/internal/app"
	"lever/internal/hub"
	"lever/internal/model"
	"lever/internal/remote"
	p "lever/internal/remoteproto"
)

// A phone reaches Works through the Hub, keeps reading it while the Owner is
// offline, and leaves changes the Owner applies when it reconnects.
func TestWorksThroughHub(t *testing.T) {
	hubDir := t.TempDir()
	h, err := hub.Open(hubDir)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	if err = h.Setup("owner", "personal fixture password"); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(h.Handler(nil))
	defer server.Close()
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar, Timeout: 5 * time.Second}
	call := func(method, path string, body any, out any) int {
		t.Helper()
		raw, _ := json.Marshal(body)
		req, _ := http.NewRequestWithContext(t.Context(), method, server.URL+path, bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		data, _ := io.ReadAll(resp.Body)
		if out != nil && resp.StatusCode == 200 {
			if err := json.Unmarshal(data, out); err != nil {
				t.Fatalf("%s %s: %v %s", method, path, err, data)
			}
		}
		return resp.StatusCode
	}
	expect := func(method, path string, body, out any) {
		t.Helper()
		if status := call(method, path, body, out); status != 200 {
			t.Fatalf("%s %s: %d", method, path, status)
		}
	}
	waitFor := func(what string, ok func() bool) {
		t.Helper()
		for deadline := time.Now().Add(12 * time.Second); !ok(); time.Sleep(40 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatal(what)
			}
		}
	}
	expect("POST", "/api/login", map[string]string{"name": "owner", "password": "personal fixture password"}, nil)
	var account struct{ Spaces []p.Space }
	expect("GET", "/api/me", nil, &account)
	space := account.Spaces[0].ID
	var ticket struct{ Code string }
	expect("POST", "/api/spaces/"+space+"/tickets", map[string]string{"role": "workstation"}, &ticket)
	f := newFixture(t)
	agent := f.agent("codex")
	paired, err := remote.PairStore(t.Context(), f.a.Store, remote.PairConfig{Link: "leverdevice://pair?hub=" + url.QueryEscape(server.URL) + "&code=" + ticket.Code, Role: p.Workstation})
	if err != nil {
		t.Fatal(err)
	}
	f.s.Remote.Close()
	f.s.Remote = remote.Start(f.a, f.s.Works)
	node := f.a.Store.DeviceID
	base := "/api/nodes/" + node + "/"
	waitFor("owner never came online", func() bool { return call("GET", base+"tasks/snapshot", nil, nil) == 200 })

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
		if _, err := f.a.SaveTaskNote(t.Context(), note.ID, desktop); err != nil {
			t.Fatal(err)
		}
		phone := note
		phone.Markdown = doc("one", "two", "THREE")
		phone.Base = &model.TaskNoteBase{Title: note.Title, Markdown: note.Markdown}
		expect("PUT", base+"tasks/notes/"+note.ID, phone, &note)
		if !strings.Contains(note.Markdown, "ONE") || !strings.Contains(note.Markdown, "THREE") {
			t.Fatalf("merged note %s", note.Markdown)
		}
	})

	f.s.Remote.Close()
	waitFor("the owner stayed online", func() bool {
		return call("POST", base+"tasks/issues", map[string]string{"title": "probe"}, nil) == 503
	})
	if status := call("GET", base+"tasks/snapshot", nil, nil); status != 503 {
		t.Fatalf("offline tasks/snapshot = %d, want 503", status)
	}

	// The phone edits the note and adds a task while the Owner is offline;
	// meanwhile the desktop edits the same paragraph.
	phone := note
	phone.Markdown = doc("ONE", "two", "THREE!", "four")
	phone.Base = &model.TaskNoteBase{Title: note.Title, Markdown: note.Markdown}
	body, _ := json.Marshal(phone)
	itemID := app.ID()
	changes := []p.MailboxRequest{
		{ID: app.ID(), Method: "PUT", Path: "/tasks/notes/" + note.ID, Body: body},
		{ID: app.ID(), Method: "POST", Path: "/tasks/issues", Body: json.RawMessage(`{"id":"` + itemID + `","title":"Written offline"}`)},
	}
	for _, change := range changes {
		expect("POST", "/api/spaces/"+space+"/outbox/"+node, change, nil)
	}
	if call("POST", "/api/spaces/"+space+"/outbox/"+node, p.MailboxRequest{ID: app.ID(), Method: "POST", Path: "/tasks/issues/" + itemID + "/dispatch"}, nil) != 400 {
		t.Fatal("the Hub accepted a dispatch for later")
	}
	desktop := note
	desktop.Markdown = doc("ONE", "two", "THREE?")
	if _, err := f.a.SaveTaskNote(t.Context(), note.ID, desktop); err != nil {
		t.Fatal(err)
	}

	f.s.Remote = remote.Start(f.a, f.s.Works)
	var sent []p.MailboxItem
	waitFor("the owner never applied the mailbox", func() bool {
		sent = nil
		call("GET", "/api/spaces/"+space+"/outbox/"+node, nil, &sent)
		return len(sent) == 2 && sent[0].Status != "queued" && sent[1].Status != "queued"
	})
	if sent[0].Status != "conflict" || sent[0].Result == nil || sent[0].Result.CopyID == "" || sent[1].Status != "applied" {
		t.Fatalf("mailbox results %+v", sent)
	}
	copied, err := f.a.TaskNote(t.Context(), sent[0].Result.CopyID)
	if err != nil || !strings.Contains(copied.Markdown, "THREE!") {
		t.Fatalf("offline copy %v %s", err, copied.Markdown)
	}
	if item, err := f.a.Issue(t.Context(), itemID); err != nil || item.Title != "Written offline" {
		t.Fatalf("offline issue %v %+v", err, item)
	}
	saved, err := f.a.TaskNote(t.Context(), note.ID)
	if err != nil || !strings.Contains(saved.Markdown, "THREE?") {
		t.Fatalf("desktop edit lost %v %s", err, saved.Markdown)
	}

	t.Run("views, handover, queues and admin webhook tokens follow access levels", func(t *testing.T) {
		waitFor("reconnected owner reachable", func() bool { return call("GET", base+"tasks/snapshot", nil, nil) == 200 })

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

		if _, err := f.s.Remote.Manage(t.Context(), remote.Management{Action: "access", Scope: paired, AccessLevel: p.AccessAdmin}); err != nil {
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
				TaskID: itemID, CommandID: app.ID(), AgentID: agent.ID, Title: "Written offline", Text: "Written offline",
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

		if _, err := f.s.Remote.Manage(t.Context(), remote.Management{Action: "access", Scope: paired, AccessLevel: p.AccessWorkspace}); err != nil {
			t.Fatal(err)
		}
		var redacted model.AutomationSnapshot
		expect("GET", base+"tasks/automation-snapshot", nil, &redacted)
		if len(redacted.Automations) != 1 || redacted.Automations[0].EventToken != "" || redacted.Automations[0].EventURL != "" {
			t.Fatalf("workspace peer received webhook secret: %+v", redacted.Automations)
		}
	})
}
