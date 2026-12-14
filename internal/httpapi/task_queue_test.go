package httpapi_test

import (
	"context"
	"net/http"
	"testing"
	"testing/fstest"
	"time"

	"lever/internal/app"
	"lever/internal/httpapi"
	"lever/internal/model"
)

func (f *fixture) taskIssue(id string) model.Issue {
	f.t.Helper()
	var items []model.Issue
	f.request("GET", "/tasks/issues", nil, 200, &items)
	for _, item := range items {
		if item.ID == id {
			return item
		}
	}
	return model.Issue{}
}

func (f *fixture) queuedProposedWorkItem(agent model.Agent, title, body string) model.TaskQueueInput {
	f.t.Helper()
	item, err := f.a.CreateAgentIssue(context.Background(), agent.ID, nil, model.WorkItemInput{
		Title:  title,
		Body:   body,
		Status: model.IssueStatusTriage,
	})
	if err != nil {
		f.t.Fatal(err)
	}
	return model.TaskQueueInput{
		Record: model.TaskRecordWorkItem,
		TaskDispatch: model.TaskDispatch{
			TaskID: item.ID, AgentID: agent.ID, CommandID: app.ID(),
		},
	}
}

func (f *fixture) queuedWorkItem(agent model.Agent, title, body string) model.TaskQueueInput {
	f.t.Helper()
	item, err := f.a.CreateAgentIssue(context.Background(), agent.ID, nil, model.WorkItemInput{Title: title, Body: body})
	if err != nil {
		f.t.Fatal(err)
	}
	return model.TaskQueueInput{
		Record: model.TaskRecordWorkItem,
		TaskDispatch: model.TaskDispatch{
			TaskID: item.ID, AgentID: agent.ID, CommandID: app.ID(),
		},
	}
}

func (f *fixture) waitForTask(id, status string) model.TaskExecution {
	f.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		var items []model.Issue
		f.request("GET", "/tasks/issues", nil, 200, &items)
		for _, item := range items {
			if item.ID == id && item.Execution != nil && item.Execution.Status == status {
				return *item.Execution
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	f.t.Fatalf("task %s did not reach %s", id, status)
	return model.TaskExecution{}
}

func TestAgentTaskQueueTriageAndOrder(t *testing.T) {
	f := newFixture(t)
	agent := f.agent("codex")
	first := f.queuedProposedWorkItem(agent, "First", "[approval]")
	second := f.queuedProposedWorkItem(agent, "Second", "[approval]")
	third := f.queuedProposedWorkItem(agent, "Third", "[approval]")
	dropped := f.queuedProposedWorkItem(agent, "Withdraw", "")
	patch := func(item model.TaskQueueInput, upd model.IssueUpdate, code int) {
		f.request("PATCH", "/tasks/issues/"+item.TaskID, upd, code, nil)
	}
	enqueue := func(item model.TaskQueueInput, code int) {
		f.request("POST", "/tasks/queue", item, code, nil)
	}

	arTrue, arFalse := true, false
	patch(second, model.IssueUpdate{Archived: &arTrue}, 200)
	if item := f.taskIssue(second.TaskID); !item.Archived || item.Status != model.IssueStatusTriage {
		t.Fatalf("archived proposal: %+v", item)
	}
	enqueue(second, 409)
	patch(second, model.IssueUpdate{Archived: &arFalse}, 200)
	if item := f.taskIssue(second.TaskID); item.Archived || item.Status != model.IssueStatusTriage {
		t.Fatalf("reopened proposal: %+v", item)
	}
	patch(second, model.IssueUpdate{Action: "accept"}, 200)
	if item := f.taskIssue(second.TaskID); item.Status != model.IssueStatusTodo || item.Queue != nil {
		t.Fatalf("accept should leave item in to-do: %+v", item)
	}

	enqueue(first, 200)
	f.waitForTask(first.TaskID, "waiting_user")
	for _, item := range []model.TaskQueueInput{second, third, dropped} {
		enqueue(item, 200)
	}
	enqueue(third, 200)
	duplicate := third
	duplicate.Note = "different input for the same command"
	enqueue(duplicate, 409)
	if item := f.taskIssue(third.TaskID); item.Status == model.IssueStatusTriage || item.Queue == nil || item.Queue.Position != 2 {
		t.Fatalf("queue should accept and rank the proposal: %+v", item)
	}
	var overview model.Overview
	f.request("GET", "/overview", nil, 200, &overview)
	if len(overview.Chats) != 1 {
		t.Fatalf("queued tasks already have Chats: %+v", overview.Chats)
	}
	f.request("PUT", "/tasks/queue/order", map[string]any{
		"agentId": agent.ID, "ids": []string{third.CommandID, second.CommandID, dropped.CommandID},
	}, 200, nil)
	if item := f.taskIssue(third.TaskID); item.Queue == nil || item.Queue.Position != 1 {
		t.Fatalf("reordered task: %+v", item)
	}
	patch(dropped, model.IssueUpdate{Action: "withdraw", QueueID: dropped.CommandID}, 200)
	enqueue(dropped, 200) // A late retry must not put a withdrawn task back in line.
	if item := f.taskIssue(dropped.TaskID); item.Queue != nil || item.Status == model.IssueStatusTriage {
		t.Fatalf("withdraw should return the accepted item to to-do: %+v", item)
	}

	agent.Profile.TaskConcurrency = 2
	f.request("PUT", "/agents/"+agent.ID, agent, 200, &agent)
	f.waitForTask(third.TaskID, "waiting_user")
	if item := f.taskIssue(second.TaskID); item.Queue == nil || item.Queue.Position != 1 {
		t.Fatalf("third task should fill the second slot: %+v", item)
	}
	patch(third, model.IssueUpdate{Action: "withdraw", QueueID: third.CommandID}, 409)
	f.request("POST", "/requests/"+overview.Requests[0].ID+"/answer", model.Answer{Allow: true}, 200, nil)
	f.waitForTask(first.TaskID, "completed")
	f.waitForTask(second.TaskID, "waiting_user")
}

func TestTaskQueueStartIntervalSurvivesRestart(t *testing.T) {
	f := newFixture(t)
	agent := f.agent("codex")
	agent.Profile.TaskConcurrency = 2
	agent.Profile.TaskStartIntervalMinutes = 1
	f.request("PUT", "/agents/"+agent.ID, agent, http.StatusOK, &agent)
	first := f.queuedWorkItem(agent, "Finish first", "")
	second := f.queuedWorkItem(agent, "Run after the interval", "")
	f.request("POST", "/tasks/queue", first, 200, nil)
	firstRun := f.waitForTask(first.TaskID, "completed")
	f.request("POST", "/tasks/queue", second, 200, nil)
	dataDir := f.a.Store.Dir
	_ = f.s.HTTP.Close()
	if err := f.a.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := app.Open(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { reopened.Close() })
	server, err := httpapi.New(reopened, "127.0.0.1:0", "", fstest.MapFS{"index.html": {Data: []byte("Lever")}})
	if err != nil {
		t.Fatal(err)
	}
	go server.Serve()
	t.Cleanup(func() { server.HTTP.Close() })
	next := &fixture{t: t, a: reopened, s: server, root: f.root}
	if item := next.taskIssue(second.TaskID); item.Queue == nil || item.Queue.Position != 1 {
		t.Fatalf("pending task and start interval must survive restart: %+v", item)
	}
	// Move the persisted start into the past to exercise the next tick without a minute-long test.
	if _, err := reopened.Store.DB.Exec("UPDATE issue_queue SET started_at=? WHERE run_id=?", time.Now().Add(-time.Minute).UnixMilli(), firstRun.RunID); err != nil {
		t.Fatal(err)
	}
	secondRun := next.waitForTask(second.TaskID, "completed")
	if !firstRun.Topic || !secondRun.Topic || firstRun.ChatID != secondRun.ChatID || firstRun.SessionID == secondRun.SessionID {
		t.Fatalf("work items should share one dedicated Chat with separate Topics: %+v vs %+v", firstRun, secondRun)
	}
	var overview model.Overview
	next.request("GET", "/overview", nil, 200, &overview)
	if len(overview.Chats) != 1 || overview.Chats[0].Source != "works" || len(overview.Conversations) != 2 {
		t.Fatalf("recovery created duplicate Chats or Topics: chats=%+v conversations=%+v", overview.Chats, overview.Conversations)
	}
}

func TestAgentTaskQueuePauseAndLiveSettings(t *testing.T) {
	f := newFixture(t)
	agent := f.agent("codex")
	paused := true
	concurrency := 2
	var updated model.Agent
	f.request("PATCH", "/agents/"+agent.ID+"/task-queue", model.AgentTaskQueueSettings{
		TaskQueuePaused: &paused,
		TaskConcurrency: &concurrency,
	}, 200, &updated)
	if !updated.Profile.TaskQueuePaused || updated.Profile.TaskConcurrency != 2 {
		t.Fatalf("unexpected agent task queue settings: %+v", updated.Profile)
	}

	first := f.queuedWorkItem(agent, "Wait while paused", "")
	second := f.queuedWorkItem(agent, "Second while paused", "")
	f.request("POST", "/tasks/queue", first, 200, nil)
	f.request("POST", "/tasks/queue", second, 200, nil)
	time.Sleep(80 * time.Millisecond)
	if iss := f.taskIssue(first.TaskID); iss.Queue == nil || iss.Queue.Position != 1 {
		t.Fatalf("paused agent should keep first item queued: %+v", iss)
	}
	var items []model.Issue
	f.request("GET", "/tasks/issues", nil, 200, &items)
	for _, item := range items {
		if item.Execution != nil {
			t.Fatalf("paused agent started executions: %+v", item.Execution)
		}
	}

	paused = false
	var resumed model.Agent
	f.request("PATCH", "/agents/"+agent.ID+"/task-queue", model.AgentTaskQueueSettings{
		TaskQueuePaused: &paused,
	}, 200, &resumed)
	if resumed.Profile.TaskQueuePaused {
		t.Fatalf("expected agent queue to resume: %+v", resumed.Profile)
	}
	f.waitForTask(first.TaskID, "completed")
	f.waitForTask(second.TaskID, "completed")
}
