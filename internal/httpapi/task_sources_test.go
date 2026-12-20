package httpapi_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"lever/internal/app"
	"lever/internal/model"
)

type githubFixture func(*http.Request) (*http.Response, error)

func (f githubFixture) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestGitHubTaskSourceKeepsCursorAndChatAcrossFailedPages(t *testing.T) {
	// Feed the GitHub adapter realistic responses without reaching the network.
	t.Setenv("GH_TOKEN", "fixture")
	original := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = original })
	const updated = "2026-11-13T06:00:00Z"
	started, _ := time.Parse(time.RFC3339, updated)
	var stage atomic.Int32
	var incrementalSince atomic.Value
	openIssue := `{"node_id":"issue1","number":1,"updated_at":"` + updated + `","state":"open","title":"Issue one","body":"Original body"}`
	openPR := `{"node_id":"pr2","number":2,"updated_at":"` + updated + `","state":"open","title":"PR two","pull_request":{"merged_at":null}}`
	mergedPR := strings.Replace(strings.Replace(openPR, `"state":"open"`, `"state":"closed"`, 1), `"merged_at":null`, `"merged_at":"`+updated+`"`, 1)
	mergedPR = strings.Replace(mergedPR, "PR two", "PR two updated", 1)
	closedIssue := strings.Replace(openIssue, `"state":"open"`, `"state":"closed"`, 1)
	http.DefaultTransport = githubFixture(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host != "api.github.com" {
			return original.RoundTrip(req)
		}
		phase := stage.Load()
		h := http.Header{"Date": {started.Add(time.Duration(phase) * time.Hour).Format(http.TimeFormat)}}
		status, body := 200, `{"id":12,"full_name":"example/project"}`
		switch req.URL.Path {
		case "/repos/example/project", "/repositories/12":
		case "/repositories/12/issues":
			q := req.URL.Query()
			if phase == 0 {
				body = "[]"
				if q.Get("state") == "open" {
					body = "[" + openIssue + "," + openPR + "]"
				}
			} else if phase == 1 && q.Get("page") == "2" {
				status, body = 502, "{}"
			} else {
				incrementalSince.Store(q.Get("since"))
				if phase == 1 {
					h.Set("Link", `<https://api.github.com/repositories/12/issues?page=2>; rel="next"`)
				}
				if phase < 3 {
					body = "[" + closedIssue + "," + mergedPR + "]"
				} else {
					body = "[" + openIssue + "]"
				}
			}
		default:
			t.Errorf("unexpected GitHub path %s", req.URL.Path)
			status, body = 404, "{}"
		}
		return &http.Response{StatusCode: status, Header: h, Body: io.NopCloser(strings.NewReader(body))}, nil
	})

	f := newFixture(t)
	agent := f.agent("codex")
	input := map[string]string{"pluginId": "lever.github", "contributionId": "github", "target": "example/project"}
	var source model.TaskSource
	f.request("POST", "/tasks/sources", input, 200, &source)
	f.request("POST", "/tasks/sources", input, 409, nil)
	awaitSource := func(failure string) model.TaskSource {
		t.Helper()
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(25 * time.Millisecond) {
			var list []model.TaskSource
			f.request("GET", "/tasks/sources", nil, 200, &list)
			if len(list) == 1 && !list[0].SyncPending && list[0].LastSyncedAt != 0 && list[0].Error == failure {
				return list[0]
			}
		}
		t.Fatalf("sync did not settle with error %q", failure)
		return model.TaskSource{}
	}
	readTasks := func() []model.Issue {
		t.Helper()
		var issues []model.Issue
		f.request("GET", "/tasks/issues", nil, 200, &issues)
		out := make([]model.Issue, 0, len(issues))
		for _, iss := range issues {
			if iss.SourceKind == model.IssueSourceExternal {
				out = append(out, iss)
			}
		}
		return out
	}
	first := awaitSource("")
	tasks := readTasks()
	if len(tasks) != 2 || tasks[0].ExternalKind != "pr" || tasks[1].ExternalKind != "issue" {
		t.Fatalf("expected both open items, got %#v", tasks)
	}
	pr := tasks[0]
	issue := readBoardMention(f, agent, "externalTask", tasks[1].ID)
	if issue.Body.State != "open" || !strings.Contains(issue.Body.Text, "Original body") {
		t.Fatal("referenced issue did not read its saved content", issue)
	}
	var dispatchRes model.IssueDispatchResult
	dispatch := model.IssueDispatchInput{CommandID: app.ID(), AgentID: agent.ID}
	dispatchPath := "/tasks/issues/" + pr.ID + "/dispatch"
	f.request("POST", dispatchPath, dispatch, 200, &dispatchRes)
	run := *dispatchRes.Run
	f.wait(run.ID, "completed")
	tasks = readTasks()

	stage.Store(1)
	syncPath := "/tasks/sources/" + source.ID + "/sync"
	f.request("POST", syncPath, nil, 200, nil)
	if failed := awaitSource("response"); failed.LastSyncedAt != first.LastSyncedAt || !reflect.DeepEqual(readTasks(), tasks) {
		t.Fatal("failed pagination replaced the saved snapshot")
	}

	stage.Store(2)
	f.request("POST", syncPath, nil, 200, nil)
	awaitSource("")
	tasks = readTasks()
	if incrementalSince.Load() != "2026-11-13T05:59:00Z" ||
		len(tasks) != 2 || tasks[0].ID != pr.ID || tasks[0].ExternalState != "merged" || tasks[1].ExternalState != "closed" {
		t.Fatalf("retry did not reconcile the original records: %#v", tasks)
	}
	if tasks[0].Execution == nil || tasks[0].Execution.ChatID != run.ChatID || tasks[0].Execution.Done || tasks[1].Execution != nil {
		t.Fatalf("merge changed local progress or Chat: %#v", tasks)
	}
	var replayRes model.IssueDispatchResult
	f.request("POST", dispatchPath, dispatch, 200, &replayRes)
	replay := *replayRes.Run
	if replay.ID != run.ID || replay.Input != "PR two\n\nhttps://github.com/example/project/pull/2" {
		t.Fatalf("retry did not return the original run and input: %#v", replay)
	}
	doneTrue := true
	f.request("PATCH", "/tasks/issues/"+pr.ID, model.IssueUpdate{Done: &doneTrue}, 200, nil)

	stage.Store(3)
	f.request("POST", syncPath, nil, 200, nil)
	awaitSource("")
	tasks = readTasks()
	if len(tasks) != 2 || tasks[1].ExternalState != "open" || !tasks[0].Done || tasks[0].ID != pr.ID {
		t.Fatalf("reopening an issue changed task identity or local completion: %#v", tasks)
	}
	f.request("DELETE", "/tasks/sources/"+source.ID, nil, 200, nil)
	if tasks = readTasks(); len(tasks) != 1 || tasks[0].ID != pr.ID {
		t.Fatalf("untracking did not keep the task with local work: %#v", tasks)
	}
	var location model.TaskLocation
	f.request("GET", "/tasks/locate/"+pr.ID, nil, 200, &location)
	var restored model.TaskSource
	f.request("POST", "/tasks/sources", input, 200, &restored)
	if restored.ID != source.ID {
		t.Fatal("adding the repository again changed its identity")
	}
	awaitSource("")
	location = model.TaskLocation{Record: model.TaskRecordExternal}
	f.boardAction(pr.ID, location, "todo", 200)
	f.boardAction(pr.ID, location, "close", 200)
	f.boardAction(pr.ID, location, "delete", 200)
	f.request("POST", syncPath, nil, 200, nil)
	awaitSource("")
	if tasks = readTasks(); slices.ContainsFunc(tasks, func(task model.Issue) bool { return task.ID == pr.ID }) {
		t.Fatalf("deleted external task remained in list after sync: %+v", tasks)
	}
	f.request("GET", "/tasks/locate/"+pr.ID, nil, 404, nil)
	f.request("PATCH", "/tasks/issues/"+pr.ID, model.IssueUpdate{Done: &doneTrue}, 404, nil)
	f.request("GET", "/tasks/issues/"+pr.ID, nil, 404, nil)
	var storedStatus, storedExternalState string
	if err := f.a.Store.DB.QueryRowContext(context.Background(), "SELECT status, external_state FROM issues WHERE id=?", pr.ID).Scan(&storedStatus, &storedExternalState); err != nil {
		t.Fatal(err)
	}
	if storedStatus == string(model.IssueStatusDone) || storedExternalState != "merged" {
		t.Fatalf("the board action changed the synced record: status=%s external_state=%s", storedStatus, storedExternalState)
	}
}

func TestGitHubTaskSourceScopeReconcilesOpenTasksAndPreservesLocalWork(t *testing.T) {
	t.Setenv("GH_TOKEN", "fixture")
	original := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = original })
	started := time.Date(2026, time.November, 13, 6, 0, 0, 0, time.UTC)
	var stage atomic.Int32
	var expandedSince atomic.Value
	openIssue := `{"node_id":"issue1","number":1,"updated_at":"2026-11-12T23:00:00Z","state":"open","title":"Older issue"}`
	oldPR := `{"node_id":"pr2","number":2,"updated_at":"2026-11-12T23:00:00Z","state":"open","title":"Previously open PR","pull_request":{}}`
	openPR := `{"node_id":"pr3","number":3,"updated_at":"2026-11-12T23:00:00Z","state":"open","title":"PR with a Chat","pull_request":{}}`
	closedPR := strings.Replace(strings.Replace(oldPR, `"state":"open"`, `"state":"closed"`, 1), "2026-11-12T23:00:00Z", "2026-11-13T07:30:00Z", 1)
	http.DefaultTransport = githubFixture(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host != "api.github.com" {
			return original.RoundTrip(req)
		}
		phase := stage.Load()
		header := http.Header{"Date": {started.Add(time.Duration(phase) * time.Hour).Format(http.TimeFormat)}}
		status, body := 200, `{"id":12,"full_name":"example/project"}`
		switch req.URL.Path {
		case "/repos/example/project", "/repositories/12":
		case "/repositories/12/issues":
			query := req.URL.Query()
			body = "[]"
			if query.Get("state") == "open" {
				body = "[" + openIssue + "," + openPR + "]"
				if phase < 2 {
					body = "[" + openIssue + "," + oldPR + "," + openPR + "]"
				}
			} else if phase == 1 {
				expandedSince.Store(query.Get("since"))
			}
		case "/repositories/12/issues/2":
			body = closedPR
		default:
			t.Errorf("unexpected GitHub path %s", req.URL.Path)
			status, body = 404, "{}"
		}
		return &http.Response{StatusCode: status, Header: header, Body: io.NopCloser(strings.NewReader(body))}, nil
	})

	f := newFixture(t)
	input := map[string]string{
		"pluginId": "lever.github", "contributionId": "github",
		"target": "example/project", "syncKind": "pr",
	}
	var source model.TaskSource
	f.request("POST", "/tasks/sources", input, 200, &source)
	path := "/tasks/sources/" + source.ID
	awaitSync := func(kind model.TaskSourceKind) {
		t.Helper()
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(25 * time.Millisecond) {
			var sources []model.TaskSource
			f.request("GET", "/tasks/sources", nil, 200, &sources)
			if len(sources) == 1 && sources[0].SyncKind == kind && !sources[0].SyncPending && sources[0].LastSyncedAt != 0 && sources[0].Error == "" {
				return
			}
		}
		t.Fatalf("sync did not settle for %q", kind)
	}
	readTasks := func() map[string]model.Issue {
		t.Helper()
		var tasks []model.Issue
		f.request("GET", "/tasks/issues", nil, 200, &tasks)
		byRef := make(map[string]model.Issue, len(tasks))
		for _, task := range tasks {
			if task.SourceKind == model.IssueSourceExternal {
				byRef[task.ExternalRef] = task
			}
		}
		return byRef
	}
	setKind := func(kind model.TaskSourceKind) {
		t.Helper()
		f.request("PUT", path, map[string]model.TaskSourceKind{"syncKind": kind}, 200, nil)
		awaitSync(kind)
	}
	awaitSync(model.TaskSourceKindPR)
	tasks := readTasks()
	pr, otherPR := tasks["#3"], tasks["#2"]
	var stored int
	if err := f.a.Store.DB.QueryRowContext(context.Background(),
		"SELECT count(*) FROM issues WHERE source_kind='external' AND source_id=?", source.ID).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if len(tasks) != 2 || stored != 2 || pr.ExternalKind != "pr" || otherPR.ExternalKind != "pr" {
		t.Fatalf("PR-only sync imported unexpected tasks: %#v (stored %d)", tasks, stored)
	}
	var dispatchRes model.IssueDispatchResult
	f.request("POST", "/tasks/issues/"+pr.ID+"/dispatch", model.IssueDispatchInput{
		CommandID: app.ID(), AgentID: f.agent("codex").ID,
	}, 200, &dispatchRes)
	run := *dispatchRes.Run
	f.wait(run.ID, "completed")
	doneTrue := true
	f.request("PATCH", "/tasks/issues/"+pr.ID, model.IssueUpdate{Done: &doneTrue}, 200, nil)
	f.request("PUT", path, map[string]string{"syncKind": "other"}, 400, nil)

	stage.Store(1)
	setKind(model.TaskSourceKindBoth)
	tasks = readTasks()
	issue := tasks["#1"]
	if len(tasks) != 3 || issue.ExternalKind != "issue" || tasks["#3"].ID != pr.ID ||
		expandedSince.Load() != "2026-11-13T05:59:00Z" {
		t.Fatalf("expanding scope lost the open snapshot or incremental cursor: %#v", tasks)
	}

	stage.Store(2)
	setKind(model.TaskSourceKindIssue)
	tasks = readTasks()
	if len(tasks) != 2 || tasks["#1"].ID != issue.ID || tasks["#3"].ID != pr.ID || !tasks["#3"].Done {
		t.Fatalf("narrowing scope should keep only the issue and the PR with local work: %#v", tasks)
	}
	var archivedPR model.Issue
	f.request("GET", "/tasks/issues/"+otherPR.ID, nil, 200, &archivedPR)
	if archivedPR.ExternalState != "open" {
		t.Fatalf("PR was updated outside the sync scope: %#v", archivedPR)
	}

	stage.Store(3)
	setKind(model.TaskSourceKindBoth)
	tasks = readTasks()
	if len(tasks) != 3 || tasks["#2"].ID != otherPR.ID || tasks["#2"].ExternalState != "closed" || tasks["#1"].ID != issue.ID {
		t.Fatalf("re-enabling PR sync did not reconcile the cached PR: %#v", tasks)
	}
	execCount := 0
	for _, task := range tasks {
		if task.Execution != nil {
			execCount++
		}
	}
	if execCount != 1 || tasks["#3"].Execution == nil || tasks["#3"].Execution.ChatID != run.ChatID || !tasks["#3"].Execution.Done {
		t.Fatalf("scope changes lost the linked Chat or local completion: %#v", tasks)
	}
}

func TestExternalTaskDispatchGroupsBySourceChatAndKeepsOpenTopicOutOfScope(t *testing.T) {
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
		case "/repos/example/alpha", "/repositories/101":
			body = `{"id":101,"full_name":"example/alpha"}`
		case "/repos/example/beta", "/repositories/202":
			body = `{"id":202,"full_name":"example/beta"}`
		case "/repositories/101/issues":
			if req.URL.Query().Get("state") == "open" {
				body = `[{"node_id":"a1","number":1,"updated_at":"` + updated + `","state":"open","title":"Alpha one"},` +
					`{"node_id":"a2","number":2,"updated_at":"` + updated + `","state":"open","title":"Alpha two"},` +
					`{"node_id":"a3","number":3,"updated_at":"` + updated + `","state":"open","title":"Alpha untouched"}]`
			} else {
				body = "[]"
			}
		case "/repositories/202/issues":
			if req.URL.Query().Get("state") == "open" {
				body = `[{"node_id":"b1","number":10,"updated_at":"` + updated + `","state":"open","title":"Beta ten"}]`
			} else {
				body = "[]"
			}
		default:
			return &http.Response{StatusCode: 404, Header: h, Body: io.NopCloser(strings.NewReader("{}"))}, nil
		}
		return &http.Response{StatusCode: 200, Header: h, Body: io.NopCloser(strings.NewReader(body))}, nil
	})

	f := newFixture(t)
	f.request("PUT", "/settings/task-dispatch", model.TaskDispatchSettings{ChatMode: model.TaskChatModeBySource}, 200, nil)
	agentA, agentB := f.agent("codex"), f.agent("claude")
	var alpha, beta model.TaskSource
	f.request("POST", "/tasks/sources", map[string]string{"pluginId": "lever.github", "contributionId": "github", "target": "example/alpha"}, 200, &alpha)
	f.request("POST", "/tasks/sources", map[string]string{"pluginId": "lever.github", "contributionId": "github", "target": "example/beta"}, 200, &beta)
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(25 * time.Millisecond) {
		var sources []model.TaskSource
		f.request("GET", "/tasks/sources", nil, 200, &sources)
		ready := len(sources) == 2
		for _, src := range sources {
			if src.SyncPending || src.LastSyncedAt == 0 || src.Error != "" {
				ready = false
			}
		}
		if ready {
			break
		}
	}
	var all []model.Issue
	f.request("GET", "/tasks/issues", nil, 200, &all)
	byTitle := map[string]model.Issue{}
	for _, task := range all {
		if task.SourceKind == model.IssueSourceExternal {
			byTitle[task.Title] = task
		}
	}
	if len(byTitle) != 4 {
		t.Fatalf("expected 4 synced tasks, got %+v", all)
	}

	var alphaOneRes, alphaTwoRes, betaRes model.IssueDispatchResult
	f.request("POST", "/tasks/issues/"+byTitle["Alpha one"].ID+"/dispatch", model.IssueDispatchInput{
		CommandID: app.ID(), AgentID: agentA.ID,
	}, 200, &alphaOneRes)
	alphaOneRun := *alphaOneRes.Run
	f.wait(alphaOneRun.ID, "completed")

	f.request("POST", "/tasks/issues/"+byTitle["Alpha two"].ID+"/dispatch", model.IssueDispatchInput{
		CommandID: app.ID(), AgentID: agentA.ID,
	}, 200, &alphaTwoRes)
	alphaTwoRun := *alphaTwoRes.Run
	f.wait(alphaTwoRun.ID, "completed")

	f.request("POST", "/tasks/issues/"+byTitle["Beta ten"].ID+"/dispatch", model.IssueDispatchInput{
		CommandID: app.ID(), AgentID: agentA.ID,
	}, 200, &betaRes)
	betaRun := *betaRes.Run
	f.wait(betaRun.ID, "completed")

	if alphaTwoRun.ChatID != alphaOneRun.ChatID || alphaTwoRun.SessionID == alphaOneRun.SessionID {
		t.Fatalf("tasks from the same external source did not share one Chat with distinct Topics: one=%+v two=%+v", alphaOneRun, alphaTwoRun)
	}
	if betaRun.ChatID == alphaOneRun.ChatID {
		t.Fatal("tasks from different external sources shared the same Chat")
	}

	var alphaChat, betaChat model.ChatView
	f.request("GET", "/chats/"+alphaOneRun.ChatID, nil, 200, &alphaChat)
	f.request("GET", "/chats/"+betaRun.ChatID, nil, 200, &betaChat)
	if alphaChat.Chat.Source != "taskSource" || alphaChat.Chat.TaskSourceID != alpha.ID || alphaChat.Chat.Title != "example/alpha" || len(alphaChat.Sessions) != 2 {
		t.Fatalf("unexpected alpha source Chat: %+v", alphaChat)
	}
	if betaChat.Chat.Source != "taskSource" || betaChat.Chat.TaskSourceID != beta.ID || betaChat.Chat.Title != "example/beta" || len(betaChat.Sessions) != 1 || betaChat.Sessions[0].Kind != "topic" {
		t.Fatalf("unexpected beta source Chat: %+v", betaChat)
	}

	// Dispatching a task from example/alpha to another Agent creates that Agent's own source Chat.
	var otherAgentRes model.IssueDispatchResult
	f.request("POST", "/tasks/issues/"+byTitle["Alpha untouched"].ID+"/dispatch", model.IssueDispatchInput{
		CommandID: app.ID(), AgentID: agentB.ID,
	}, 200, &otherAgentRes)
	otherAgentRun := *otherAgentRes.Run
	f.wait(otherAgentRun.ID, "completed")
	if otherAgentRun.ChatID == alphaOneRun.ChatID {
		t.Fatal("different Agents shared a taskSource Chat")
	}

	// Removing example/alpha while its dispatched Topic tasks are still open (done=false) must keep them visible.
	f.request("DELETE", "/tasks/sources/"+alpha.ID, nil, 200, nil)
	var afterDelete []model.Issue
	f.request("GET", "/tasks/issues", nil, 200, &afterDelete)
	if len(afterDelete) != 4 {
		t.Fatalf("open external tasks with Topic executions disappeared after source removal: %+v", afterDelete)
	}
	for _, iss := range afterDelete {
		if iss.Execution == nil || !iss.Execution.Topic {
			t.Fatalf("expected external task execution to be a Topic: %+v", iss)
		}
	}
}

func TestExternalStdioTaskSourceLifecycle(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell fixture")
	}
	dir := t.TempDir()
	manifest := `{
  "manifestVersion": 1,
  "id": "inhouse.demo-tracker",
  "name": "Demo Tracker",
  "version": "0.1.0",
  "contributes": {
    "taskSources": [
      {
        "id": "tracker",
        "name": "Demo Tracker",
        "driver": "task-stdio-v1",
        "command": "bridge",
        "multiInstance": true,
        "customName": true
      }
    ]
  }
}`
	if err := os.WriteFile(filepath.Join(dir, "lever-plugin.json"), []byte(manifest), 0600); err != nil {
		t.Fatal(err)
	}
	script := `#!/bin/sh
input="$(cat)"
touch "$LEVER_TASK_SOURCE_CACHE/marker"
case "$input" in
  *'"action":"inspect"'*)
    case "$input" in
      *'"mode":"view"'*)
        printf '{"ready":true,"canSave":true,"suggestedName":"Team View","summary":"View mode","config":{"mode":"view"},"fields":[{"key":"mode","label":"Mode","kind":"toggle"}]}'
        ;;
      *)
        printf '{"ready":true,"canSave":true,"suggestedName":"My Todos","summary":"Todo mode","config":{"mode":"todo"},"fields":[{"key":"mode","label":"Mode","kind":"toggle"}]}'
        ;;
    esac
    ;;
  *'"action":"preview"'*)
    printf '{"asOf":1700000000000,"total":2,"limit":200,"items":[{"externalId":"p:1","title":"Item one","badge":"P0","badgeTone":"danger"},{"externalId":"p:2","title":"Item two"}]}'
    ;;
  *'"action":"pull"'*)
    case "$input" in
      *'"mode":"view"'*)
        printf '{"summary":"View mode","items":[{"externalId":"p:2","reference":"#2","kind":"story","state":"open","title":"Item two","url":"https://example.invalid/2","body":"Details 2","meta":["阶段: 开发中","P0"]}],"visibleIds":["p:2"]}'
        ;;
      *)
        printf '{"summary":"Todo mode","items":[{"externalId":"p:1","reference":"#1","kind":"issue","state":"open","title":"Item one","url":"https://example.invalid/1","body":"Details 1"}],"visibleIds":["p:1"]}'
        ;;
    esac
    ;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "bridge"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}

	f := newFixture(t)
	var installed model.Plugin
	f.request("POST", "/plugins", map[string]any{"directory": dir}, 200, &installed)

	var inspected model.TaskSourceInspect
	f.request("POST", "/tasks/sources/inspect", model.TaskSourceInspectRequest{
		PluginID: installed.ID, ContributionID: "tracker", Config: json.RawMessage(`{"mode":"todo"}`),
	}, 200, &inspected)
	if !inspected.Ready || !inspected.CanSave || inspected.SuggestedName != "My Todos" {
		t.Fatalf("unexpected inspect response: %+v", inspected)
	}

	var preview model.TaskSourcePreview
	f.request("POST", "/tasks/sources/preview", model.TaskSourcePreviewRequest{
		PluginID: installed.ID, ContributionID: "tracker", Config: json.RawMessage(`{"mode":"todo"}`),
	}, 200, &preview)
	if preview.Total != 2 || len(preview.Items) != 2 {
		t.Fatalf("unexpected preview response: %+v", preview)
	}

	// Create two independent named instances under the same plugin (multiInstance + customName).
	var first, second model.TaskSource
	f.request("POST", "/tasks/sources", model.TaskSourceCreate{
		PluginID: installed.ID, ContributionID: "tracker", Name: "My Queue", Config: json.RawMessage(`{"mode":"todo"}`),
	}, 200, &first)
	f.request("POST", "/tasks/sources", model.TaskSourceCreate{
		PluginID: installed.ID, ContributionID: "tracker", Name: "Sprint View", Config: json.RawMessage(`{"mode":"view"}`),
	}, 200, &second)
	if first.ID == second.ID || first.Name != "My Queue" || second.Name != "Sprint View" || first.Summary != "Todo mode" || second.Summary != "View mode" {
		t.Fatalf("multi-instance task sources failed: first=%+v second=%+v", first, second)
	}

	deadline := time.Now().Add(5 * time.Second)
	var syncedTasks []model.Issue
	for {
		var tasks []model.Issue
		f.request("GET", "/tasks/issues", nil, 200, &tasks)
		if len(tasks) == 2 {
			syncedTasks = tasks
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("expected 2 synced external tasks, got %+v", tasks)
		}
		time.Sleep(25 * time.Millisecond)
	}
	byTitle := map[string]model.Issue{}
	for _, task := range syncedTasks {
		byTitle[task.Title] = task
	}
	if byTitle["Item one"].Summary != "Details 1" || len(byTitle["Item one"].Meta) != 0 {
		t.Fatalf("unexpected Item one summary/meta: %+v", byTitle["Item one"])
	}
	if byTitle["Item two"].Summary != "Details 2" || !slices.Equal(byTitle["Item two"].Meta, []string{"阶段: 开发中", "P0"}) {
		t.Fatalf("unexpected Item two summary/meta: %+v", byTitle["Item two"])
	}

	// Updating config switches mode, updates summary, and refreshes in_scope tasks.
	renamed := "My Renamed Queue"
	f.request("PUT", "/tasks/sources/"+first.ID, model.TaskSourceUpdate{
		Name: &renamed, Config: json.RawMessage(`{"mode":"view"}`),
	}, 200, nil)
	for {
		var sources []model.TaskSource
		f.request("GET", "/tasks/sources", nil, 200, &sources)
		var updated model.TaskSource
		for _, s := range sources {
			if s.ID == first.ID {
				updated = s
			}
		}
		if updated.Name == renamed && updated.Summary == "View mode" && !updated.SyncPending && updated.LastSyncedAt != 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("source update did not sync: %+v", updated)
		}
		time.Sleep(25 * time.Millisecond)
	}

	// Uninstalling removes the plugin's task-source cache directory.
	cacheMarker := filepath.Join(f.a.Store.Dir, "task-sources", installed.ID, "marker")
	if _, err := os.Stat(cacheMarker); err != nil {
		t.Fatalf("expected task-source cache marker to exist before uninstall: %v", err)
	}
	f.request("DELETE", "/plugins/"+installed.ID, nil, 200, nil)
	if _, err := os.Stat(filepath.Dir(cacheMarker)); !os.IsNotExist(err) {
		t.Fatalf("expected task-source cache directory to be removed on uninstall, err=%v", err)
	}
}

func TestTaskSourceDefaultAgent(t *testing.T) {
	t.Setenv("GH_TOKEN", "fixture")
	original := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = original })
	const issue = `{"node_id":"issue901","number":11,"state":"open","title":"Default agent issue","body":"Body","html_url":"https://github.com/example/defaults/issues/11","updated_at":"2026-11-13T06:00:00Z"}`
	http.DefaultTransport = githubFixture(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host != "api.github.com" {
			return original.RoundTrip(req)
		}
		h := http.Header{
			"Content-Type": {"application/json"},
			"Date":         {time.Date(2026, 11, 13, 6, 0, 0, 0, time.UTC).Format(http.TimeFormat)},
		}
		switch req.URL.Path {
		case "/repos/example/defaults", "/repositories/99":
			return &http.Response{StatusCode: 200, Header: h, Body: io.NopCloser(strings.NewReader(`{"id":99,"full_name":"example/defaults"}`))}, nil
		case "/repositories/99/issues":
			return &http.Response{StatusCode: 200, Header: h, Body: io.NopCloser(strings.NewReader("[" + issue + "]"))}, nil
		default:
			t.Errorf("unexpected GitHub path %s", req.URL.Path)
			return &http.Response{StatusCode: 404, Header: h, Body: io.NopCloser(strings.NewReader("{}"))}, nil
		}
	})

	f := newFixture(t)
	firstAgent := f.agent("codex")
	secondAgent := f.agent("codex")
	archivedAgent := f.agent("codex")
	archivedAgent.Archived = true
	f.request("PUT", "/agents/"+archivedAgent.ID, archivedAgent, 200, nil)

	// Reject unknown or archived default Agent on create.
	f.request("POST", "/tasks/sources", model.TaskSourceCreate{
		PluginID: "lever.github", ContributionID: "github", Target: "example/defaults", DefaultAgentID: "missing-agent",
	}, 400, nil)
	f.request("POST", "/tasks/sources", model.TaskSourceCreate{
		PluginID: "lever.github", ContributionID: "github", Target: "example/defaults", DefaultAgentID: archivedAgent.ID,
	}, 400, nil)

	// Create with an active default Agent and verify unified Issue projection.
	var source model.TaskSource
	f.request("POST", "/tasks/sources", model.TaskSourceCreate{
		PluginID: "lever.github", ContributionID: "github", Target: "example/defaults", DefaultAgentID: firstAgent.ID,
	}, 200, &source)
	if source.DefaultAgentID != firstAgent.ID {
		t.Fatalf("expected defaultAgentId=%s, got %+v", firstAgent.ID, source)
	}
	deadline := time.Now().Add(5 * time.Second)
	var synced []model.Issue
	for {
		f.request("GET", "/tasks/issues", nil, 200, &synced)
		var list []model.TaskSource
		f.request("GET", "/tasks/sources", nil, 200, &list)
		if len(synced) == 1 && len(list) == 1 && !list[0].SyncPending && list[0].LastSyncedAt != 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("source did not finish initial sync: tasks=%+v sources=%+v", synced, list)
		}
		time.Sleep(25 * time.Millisecond)
	}
	if synced[0].SourceID != source.ID || synced[0].DefaultAgentID != firstAgent.ID {
		t.Fatalf("expected external issue sourceId=%s defaultAgentId=%s, got %+v", source.ID, firstAgent.ID, synced[0])
	}

	// Updating another field without defaultAgentId preserves it.
	paused := false
	f.request("PUT", "/tasks/sources/"+source.ID, model.TaskSourceUpdate{Enabled: &paused}, 200, nil)
	var sources []model.TaskSource
	f.request("GET", "/tasks/sources", nil, 200, &sources)
	if len(sources) != 1 || sources[0].DefaultAgentID != firstAgent.ID {
		t.Fatalf("expected defaultAgentId preserved across unrelated update, got %+v", sources)
	}

	// Reject archived default Agent on update.
	f.request("PUT", "/tasks/sources/"+source.ID, model.TaskSourceUpdate{DefaultAgentID: &archivedAgent.ID}, 400, nil)

	// Switch to second active Agent; external task reflects it without triggering sync.
	f.request("PUT", "/tasks/sources/"+source.ID, model.TaskSourceUpdate{DefaultAgentID: &secondAgent.ID}, 200, nil)
	f.request("GET", "/tasks/sources", nil, 200, &sources)
	if sources[0].DefaultAgentID != secondAgent.ID || sources[0].SyncPending {
		t.Fatalf("expected updated defaultAgentId without syncPending, got %+v", sources[0])
	}
	f.request("GET", "/tasks/issues", nil, 200, &synced)
	if synced[0].DefaultAgentID != secondAgent.ID {
		t.Fatalf("expected external issue defaultAgentId=%s, got %+v", secondAgent.ID, synced[0])
	}

	// Empty string clears defaultAgentId.
	empty := ""
	f.request("PUT", "/tasks/sources/"+source.ID, model.TaskSourceUpdate{DefaultAgentID: &empty}, 200, nil)
	sources = nil
	f.request("GET", "/tasks/sources", nil, 200, &sources)
	if sources[0].DefaultAgentID != "" {
		t.Fatalf("expected cleared defaultAgentId, got %+v", sources[0])
	}
	synced = nil
	f.request("GET", "/tasks/issues", nil, 200, &synced)
	if synced[0].DefaultAgentID != "" {
		t.Fatalf("expected cleared external issue defaultAgentId, got %+v", synced[0])
	}

	// Deleting the referenced Agent clears defaultAgentId via ON DELETE SET NULL.
	f.request("PUT", "/tasks/sources/"+source.ID, model.TaskSourceUpdate{DefaultAgentID: &secondAgent.ID}, 200, nil)
	if _, err := f.a.Store.DB.Exec("DELETE FROM agents WHERE id=?", secondAgent.ID); err != nil {
		t.Fatalf("delete agent: %v", err)
	}
	sources = nil
	f.request("GET", "/tasks/sources", nil, 200, &sources)
	if sources[0].DefaultAgentID != "" {
		t.Fatalf("expected defaultAgentId cleared on agent delete, got %+v", sources[0])
	}

	// Re-adding a removed source applies its new defaultAgentId.
	f.request("DELETE", "/tasks/sources/"+source.ID, nil, 200, nil)
	var restored model.TaskSource
	f.request("POST", "/tasks/sources", model.TaskSourceCreate{
		PluginID: "lever.github", ContributionID: "github", Target: "example/defaults", DefaultAgentID: firstAgent.ID,
	}, 200, &restored)
	if restored.ID != source.ID || restored.DefaultAgentID != firstAgent.ID {
		t.Fatalf("expected restored source id=%s defaultAgentId=%s, got %+v", source.ID, firstAgent.ID, restored)
	}
}

func TestTaskSourceProjectAutoBindsAgent(t *testing.T) {
	t.Setenv("GH_TOKEN", "fixture")
	original := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = original })
	const issue = `{"node_id":"issue955","number":21,"state":"open","title":"Shared project task","body":"Body","html_url":"https://github.com/example/projbind/issues/21","updated_at":"2026-11-13T06:00:00Z"}`
	http.DefaultTransport = githubFixture(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host != "api.github.com" {
			return original.RoundTrip(req)
		}
		h := http.Header{
			"Content-Type": {"application/json"},
			"Date":         {time.Date(2026, 11, 13, 6, 0, 0, 0, time.UTC).Format(http.TimeFormat)},
		}
		switch req.URL.Path {
		case "/repos/example/projbind", "/repositories/105":
			return &http.Response{StatusCode: 200, Header: h, Body: io.NopCloser(strings.NewReader(`{"id":105,"full_name":"example/projbind"}`))}, nil
		case "/repositories/105/issues":
			return &http.Response{StatusCode: 200, Header: h, Body: io.NopCloser(strings.NewReader("[" + issue + "]"))}, nil
		default:
			t.Errorf("unexpected GitHub path %s", req.URL.Path)
			return &http.Response{StatusCode: 404, Header: h, Body: io.NopCloser(strings.NewReader("{}"))}, nil
		}
	})

	f := newFixture(t)
	var proj model.Project
	f.request("POST", "/projects", model.Project{
		Name: "Lever Core",
		Scope: model.Scope{
			Roots: []model.Root{{ID: "r1", Path: f.root}},
		},
	}, 200, &proj)

	firstAgent := f.agent("codex")
	firstAgent.Profile.ProjectID = proj.ID
	f.request("PUT", "/agents/"+firstAgent.ID, firstAgent, 200, &firstAgent)

	// 1. Unbound source does NOT pollute issue.Project with source.Name.
	var source model.TaskSource
	f.request("POST", "/tasks/sources", model.TaskSourceCreate{
		PluginID: "lever.github", ContributionID: "github", Target: "example/projbind",
		IntakeMode: model.TaskSourceIntakeModeAutoAssign,
	}, 200, &source)
	deadline := time.Now().Add(5 * time.Second)
	var synced []model.Issue
	for {
		f.request("GET", "/tasks/issues", nil, 200, &synced)
		var list []model.TaskSource
		f.request("GET", "/tasks/sources", nil, 200, &list)
		if len(synced) == 1 && len(list) == 1 && !list[0].SyncPending && list[0].LastSyncedAt != 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("source did not finish initial sync: tasks=%+v sources=%+v", synced, list)
		}
		time.Sleep(25 * time.Millisecond)
	}
	if synced[0].Project != "" || synced[0].SourceName != "example/projbind" {
		t.Fatalf("unbound source should keep Project empty and preserve SourceName, got %+v", synced[0])
	}
	if synced[0].DefaultAgentID != "" || synced[0].AssigneeAgentID != "" {
		t.Fatalf("unbound source without explicit defaultAgent should have empty agent fields, got %+v", synced[0])
	}

	// 2. Binding source to shared Project with 1 active Agent automatically propagates Project + DefaultAgentID + AssigneeAgentID.
	f.request("PUT", "/tasks/sources/"+source.ID, model.TaskSourceUpdate{ProjectID: &proj.ID}, 200, nil)
	synced = nil
	f.request("GET", "/tasks/issues", nil, 200, &synced)
	if synced[0].Project != "Lever Core" {
		t.Fatalf("expected issue.Project=Lever Core after project bind, got %+v", synced[0])
	}
	if synced[0].DefaultAgentID != firstAgent.ID || synced[0].AssigneeAgentID != firstAgent.ID {
		t.Fatalf("expected unique project agent %s inherited & auto-assigned, got default=%s assignee=%s", firstAgent.ID, synced[0].DefaultAgentID, synced[0].AssigneeAgentID)
	}

	// 3. Adding a 2nd active Agent to the same Project stops implicit unique-agent inheritance (never guesses),
	//    while explicit source.defaultAgentId override still wins.
	secondAgent := f.agent("codex")
	secondAgent.Profile.ProjectID = proj.ID
	f.request("PUT", "/agents/"+secondAgent.ID, secondAgent, 200, &secondAgent)

	synced = nil
	f.request("GET", "/tasks/issues", nil, 200, &synced)
	if synced[0].DefaultAgentID != "" {
		t.Fatalf("expected empty implicit defaultAgentId with 2 project agents, got %+v", synced[0])
	}
	f.request("PUT", "/tasks/sources/"+source.ID, model.TaskSourceUpdate{DefaultAgentID: &secondAgent.ID}, 200, nil)
	synced = nil
	f.request("GET", "/tasks/issues", nil, 200, &synced)
	if synced[0].DefaultAgentID != secondAgent.ID {
		t.Fatalf("expected explicit override defaultAgentId=%s, got %+v", secondAgent.ID, synced[0])
	}

	// 4. Unbinding projectId clears issue.Project back to "".
	empty := ""
	f.request("PUT", "/tasks/sources/"+source.ID, model.TaskSourceUpdate{ProjectID: &empty}, 200, nil)
	synced = nil
	f.request("GET", "/tasks/issues", nil, 200, &synced)
	if synced[0].Project != "" {
		t.Fatalf("expected unbound source to clear issue.Project, got %+v", synced[0])
	}
}
