package httpapi_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"lever/internal/app"
	"lever/internal/cli"
	"lever/internal/model"
)

func stubGitHubRepoTransport(t *testing.T, repoID int, repoName string) {
	t.Helper()
	t.Setenv("GH_TOKEN", "fixture")
	original := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = original })
	const updated = "2026-12-12T04:00:00Z"
	started, _ := time.Parse(time.RFC3339, updated)
	openIssue := `{"node_id":"I_cli_1","number":1,"updated_at":"` + updated + `","state":"open","title":"CLI synced issue","body":"Synced via task-sources CLI"}`
	openPR := `{"node_id":"PR_cli_2","number":2,"updated_at":"` + updated + `","state":"open","title":"CLI synced PR","pull_request":{"merged_at":null}}`
	repoJSON, _ := json.Marshal(map[string]any{"id": repoID, "full_name": repoName})
	http.DefaultTransport = githubFixture(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host != "api.github.com" {
			return original.RoundTrip(req)
		}
		h := http.Header{"Date": {started.Format(http.TimeFormat)}}
		switch req.URL.Path {
		case "/repos/" + repoName, "/repositories/42":
			return &http.Response{StatusCode: 200, Header: h, Body: io.NopCloser(bytes.NewReader(repoJSON))}, nil
		case "/repositories/42/issues":
			body := "[]"
			if req.URL.Query().Get("state") == "open" {
				body = "[" + openIssue + "," + openPR + "]"
			}
			return &http.Response{StatusCode: 200, Header: h, Body: io.NopCloser(strings.NewReader(body))}, nil
		default:
			return &http.Response{StatusCode: 404, Header: h, Body: io.NopCloser(strings.NewReader("{}"))}, nil
		}
	})
}

func TestTaskSourcesCLILifecycle(t *testing.T) {
	t.Setenv("LEVER_AGENT_URL", "")
	t.Setenv("LEVER_EXECUTION_TOKEN", "")
	stubGitHubRepoTransport(t, 42, "example/lever")

	f := newFixture(t)
	f.startLocalCLI()
	agent := f.agent("codex")

	runCLI := func(stdin string, args []string, out any) (string, error) {
		t.Helper()
		var stdout, stderr bytes.Buffer
		var in io.Reader
		if stdin != "" {
			in = strings.NewReader(stdin)
		}
		handled, err := cli.RunWithInput(args, f.a.Store.Dir, in, &stdout, &stderr)
		if !handled {
			t.Fatalf("CLI did not handle %v", args)
		}
		if err == nil && out != nil {
			if uErr := json.Unmarshal(stdout.Bytes(), out); uErr != nil {
				t.Fatalf("decode %v output %q: %v", args, stdout.String(), uErr)
			}
		}
		return stdout.String(), err
	}

	// 1. Discover available task source types.
	var types []struct {
		PluginID       string `json:"pluginId"`
		ContributionID string `json:"contributionId"`
		PluginEnabled  bool   `json:"pluginEnabled"`
	}
	if _, err := runCLI("", []string{"task-sources", "types"}, &types); err != nil {
		t.Fatalf("task-sources types failed: %v", err)
	}
	foundGitHub := false
	for _, item := range types {
		if item.PluginID == "lever.github" && item.ContributionID == "github" && item.PluginEnabled {
			foundGitHub = true
		}
	}
	if !foundGitHub {
		t.Fatalf("expected enabled lever.github/github in types, got %+v", types)
	}

	// 2. Create GitHub issue source with shorthand --plugin github.
	var created model.TaskSource
	if _, err := runCLI("", []string{
		"task-sources", "create",
		"--plugin", "github",
		"--target", "example/lever",
		"--sync-kind", "issue",
		"--intake-mode", "triage",
		"--default-agent", agent.ID,
	}, &created); err != nil {
		t.Fatalf("task-sources create failed: %v", err)
	}
	if created.ID == "" || created.PluginID != "lever.github" || created.ContributionID != "github" ||
		created.Name != "example/lever" || created.SyncKind != model.TaskSourceKindIssue ||
		created.IntakeMode != model.TaskSourceIntakeModeTriage || created.DefaultAgentID != agent.ID || !created.Enabled {
		t.Fatalf("unexpected created source: %+v", created)
	}

	// 3. List with filters and get via the `sources` alias.
	var listed []model.TaskSource
	if _, err := runCLI("", []string{"task-sources", "list", "--plugin", "github", "--enabled=true"}, &listed); err != nil || len(listed) != 1 || listed[0].ID != created.ID {
		t.Fatalf("task-sources list failed: err=%v list=%+v", err, listed)
	}
	var fetched model.TaskSource
	if _, err := runCLI("", []string{"sources", "get", "--id", created.ID}, &fetched); err != nil || fetched.ID != created.ID {
		t.Fatalf("sources get failed: err=%v fetched=%+v", err, fetched)
	}

	// 4. Wait for background GitHub sync and verify only the Issue synced into Works items.
	deadline := time.Now().Add(5 * time.Second)
	var syncedIssues []model.Issue
	for {
		var items []model.Issue
		if _, err := runCLI("", []string{"issues", "list", "--source-kind", "external"}, &items); err == nil && len(items) == 1 {
			syncedIssues = items
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for synced external issue")
		}
		time.Sleep(25 * time.Millisecond)
	}
	if syncedIssues[0].SourceID != created.ID || syncedIssues[0].ExternalRef != "#1" || syncedIssues[0].ExternalKind != "issue" || syncedIssues[0].Status != model.IssueStatusTriage {
		t.Fatalf("unexpected synced issue: %+v", syncedIssues[0])
	}

	// 5. Update sync kind, intake mode, auto-queue, safe-plan-only, and clear default agent.
	var updated model.TaskSource
	if _, err := runCLI("", []string{
		"task-sources", "update",
		"--id", created.ID,
		"--sync-kind", "both",
		"--intake-mode", "auto_assign",
		"--auto-queue=true",
		"--safe-plan-only=false",
	}, &updated); err != nil {
		t.Fatalf("task-sources update failed: %v", err)
	}
	if updated.SyncKind != model.TaskSourceKindBoth || updated.IntakeMode != model.TaskSourceIntakeModeAutoAssign ||
		!updated.AutoQueue || updated.SafePlanOnly {
		t.Fatalf("unexpected updated source: %+v", updated)
	}
	var cleared model.TaskSource
	if _, err := runCLI("", []string{"task-sources", "update", "--id", created.ID, "--default-agent", ""}, &cleared); err != nil || cleared.DefaultAgentID != "" {
		t.Fatalf("clearing default-agent failed: err=%v cleared=%+v", err, cleared)
	}

	// 6. Disable, enable, and trigger manual sync.
	var disabled model.TaskSource
	if _, err := runCLI("", []string{"task-sources", "disable", "--id", created.ID}, &disabled); err != nil || disabled.Enabled {
		t.Fatalf("task-sources disable failed: err=%v disabled=%+v", err, disabled)
	}
	var enabled model.TaskSource
	if _, err := runCLI("", []string{"task-sources", "enable", "--id", created.ID}, &enabled); err != nil || !enabled.Enabled {
		t.Fatalf("task-sources enable failed: err=%v enabled=%+v", err, enabled)
	}
	var synced model.TaskSource
	if _, err := runCLI("", []string{"task-sources", "sync", "--id", created.ID}, &synced); err != nil || synced.ID != created.ID {
		t.Fatalf("task-sources sync failed: err=%v synced=%+v", err, synced)
	}

	// 7. Delete source.
	var deleted struct {
		Deleted bool `json:"deleted"`
	}
	if _, err := runCLI("", []string{"task-sources", "delete", "--id", created.ID}, &deleted); err != nil || !deleted.Deleted {
		t.Fatalf("task-sources delete failed: err=%v resp=%+v", err, deleted)
	}
	if _, err := runCLI("", []string{"task-sources", "list"}, &listed); err != nil || len(listed) != 0 {
		t.Fatalf("expected 0 sources after delete, got err=%v list=%+v", err, listed)
	}

	// 8. External stdio task source inspect, preview, create, and update via CLI.
	if runtime.GOOS != "windows" {
		dir := t.TempDir()
		manifest := `{
  "manifestVersion": 1,
  "id": "inhouse.cli-tracker",
  "name": "CLI Tracker",
  "version": "0.1.0",
  "contributes": {
    "taskSources": [
      {
        "id": "tracker",
        "name": "CLI Tracker",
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
case "$input" in
  *'"action":"inspect"'*)
    case "$input" in
      *'"mode":"view"'*)
        printf '{"ready":true,"canSave":true,"suggestedName":"Team View","summary":"View mode","config":{"mode":"view"}}'
        ;;
      *)
        printf '{"ready":true,"canSave":true,"suggestedName":"My Queue","summary":"Todo mode","config":{"mode":"todo"}}'
        ;;
    esac
    ;;
  *'"action":"preview"'*)
    printf '{"asOf":1700000000000,"total":1,"items":[{"externalId":"p:1","title":"External item"}]}'
    ;;
  *'"action":"pull"'*)
    printf '{"summary":"Todo mode","items":[{"externalId":"p:1","reference":"#1","kind":"issue","state":"open","title":"External item"}],"visibleIds":["p:1"]}'
    ;;
esac
`
		if err := os.WriteFile(filepath.Join(dir, "bridge"), []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
		var installed model.Plugin
		f.request("POST", "/plugins", map[string]any{"directory": dir}, 200, &installed)

		var inspected model.TaskSourceInspect
		if _, err := runCLI("", []string{
			"task-sources", "inspect",
			"--plugin", installed.ID + "/tracker",
			"--config", `{"mode":"todo"}`,
		}, &inspected); err != nil || !inspected.Ready || !inspected.CanSave || inspected.SuggestedName != "My Queue" {
			t.Fatalf("external inspect via CLI failed: err=%v res=%+v", err, inspected)
		}

		var preview model.TaskSourcePreview
		if _, err := runCLI("", []string{
			"task-sources", "preview",
			"--plugin", installed.ID + "/tracker",
			"--config", `{"mode":"todo"}`,
		}, &preview); err != nil || preview.Total != 1 || len(preview.Items) != 1 {
			t.Fatalf("external preview via CLI failed: err=%v res=%+v", err, preview)
		}

		var extSource model.TaskSource
		if _, err := runCLI("", []string{
			"task-sources", "create",
			"--plugin", installed.ID + "/tracker",
			"--name", "Custom Queue",
			"--config", `{"mode":"todo"}`,
		}, &extSource); err != nil || extSource.Name != "Custom Queue" || extSource.Summary != "Todo mode" {
			t.Fatalf("external create via CLI failed: err=%v source=%+v", err, extSource)
		}

		if _, err := runCLI("", []string{
			"task-sources", "update",
			"--id", extSource.ID,
			"--name", "Sprint View",
			"--config", `{"mode":"view"}`,
		}, &extSource); err != nil || extSource.Name != "Sprint View" || extSource.Summary != "View mode" {
			t.Fatalf("external update via CLI failed: err=%v source=%+v", err, extSource)
		}
	}
}

func TestTaskSourcesCLIExecutionPolicyAndApproval(t *testing.T) {
	t.Setenv("LEVER_AGENT_URL", "")
	t.Setenv("LEVER_EXECUTION_TOKEN", "")
	stubGitHubRepoTransport(t, 42, "example/lever")

	f := newFixture(t)
	f.startLocalCLI()

	// 1. Interactive ask-mode execution: reads succeed, writes prompt for approval.
	var askAgent model.Agent
	f.request("POST", "/agents", model.Agent{
		Name: "Pi Ask Agent",
		Profile: model.Profile{
			Provider:    "pi",
			Permission:  "ask",
			Scope:       model.Scope{Roots: []model.Root{{ID: "r", Path: f.root}}, PrimaryRootID: "r"},
			Skills:      []string{},
			Delegations: []model.DelegationRule{},
		},
	}, http.StatusOK, &askAgent)
	askChat := f.chat(askAgent)
	var askSent model.Run
	f.request("POST", "/messages", model.SendInput{
		CommandID: app.ID(),
		ChatID:    askChat.ID,
		Operation: "main",
		Text:      "[pi-question]",
	}, http.StatusOK, &askSent)
	askRun := f.wait(askSent.ID, "waiting_user")
	t.Cleanup(func() {
		f.request("POST", "/runs/"+askRun.ID+"/stop", nil, http.StatusOK, nil)
	})

	rawToken, err := os.ReadFile(filepath.Join(f.root, "pi-execution-token"))
	token := strings.TrimSpace(string(rawToken))
	if err != nil || token == "" {
		t.Fatalf("Pi runtime did not receive execution token: %v", err)
	}
	t.Setenv("LEVER_AGENT_URL", f.s.URL+"/agent-cli")
	t.Setenv("LEVER_EXECUTION_TOKEN", token)

	runExec := func(out any, args ...string) error {
		t.Helper()
		var stdout, stderr bytes.Buffer
		handled, err := cli.RunWithInput(args, "", strings.NewReader(""), &stdout, &stderr)
		if !handled {
			t.Fatalf("CLI did not handle %v", args)
		}
		if err == nil && out != nil {
			if uErr := json.Unmarshal(stdout.Bytes(), out); uErr != nil {
				t.Fatalf("decode %v output %q: %v", args, stdout.String(), uErr)
			}
		}
		return err
	}

	if err := runExec(nil, "task-sources", "types"); err != nil {
		t.Fatalf("expected task-sources types to succeed in ask mode: %v", err)
	}
	if err := runExec(nil, "task-sources", "list"); err != nil {
		t.Fatalf("expected task-sources list to succeed in ask mode: %v", err)
	}

	waitApproval := func(runID, title string) model.Request {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			var ov model.Overview
			f.request("GET", "/overview", nil, http.StatusOK, &ov)
			for _, req := range ov.Requests {
				if req.RunID == runID && req.Status == "pending" && req.Kind == "approval" && req.Title == title {
					return req
				}
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for approval card %q", title)
		return model.Request{}
	}

	// Denying approval blocks creation.
	denyCh := make(chan error, 1)
	go func() {
		denyCh <- runExec(nil, "task-sources", "create", "--plugin", "github", "--target", "example/lever", "--sync-kind", "issue")
	}()
	denyReq := waitApproval(askRun.ID, "Add task source")
	f.request("POST", "/requests/"+denyReq.ID+"/answer", model.Answer{Allow: false, OptionID: "deny"}, http.StatusOK, nil)
	if err := <-denyCh; err == nil || !strings.Contains(err.Error(), "declined") {
		t.Fatalf("expected declined error for denied create, got %v", err)
	}

	// Approving creates the source.
	var created model.TaskSource
	allowCh := make(chan error, 1)
	go func() {
		allowCh <- runExec(&created, "task-sources", "create", "--plugin", "github", "--target", "example/lever", "--sync-kind", "issue")
	}()
	allowReq := waitApproval(askRun.ID, "Add task source")
	f.request("POST", "/requests/"+allowReq.ID+"/answer", model.Answer{Allow: true, OptionID: "allow_once"}, http.StatusOK, nil)
	if err := <-allowCh; err != nil || created.ID == "" || created.SyncKind != model.TaskSourceKindIssue {
		t.Fatalf("expected approved create to succeed, err=%v source=%+v", err, created)
	}

	// Stop ask run and verify full_access run executes mutations directly without prompting.
	f.request("POST", "/runs/"+askRun.ID+"/stop", nil, http.StatusOK, nil)
	f.wait(askRun.ID, "interrupted")
	_ = os.Remove(filepath.Join(f.root, "pi-execution-token"))

	fullAgent := f.agent("pi")
	fullAgent.Profile.Permission = model.AgentPermissionFullAccess
	f.request("PUT", "/agents/"+fullAgent.ID, fullAgent, http.StatusOK, &fullAgent)
	fullChat := f.chat(fullAgent)
	var fullSent model.Run
	f.request("POST", "/messages", model.SendInput{
		CommandID: app.ID(),
		ChatID:    fullChat.ID,
		Operation: "topic",
		Text:      "[pi-question]",
		Selection: &model.Selection{Provider: "pi", Permission: "full_access"},
	}, http.StatusOK, &fullSent)
	fullRun := f.wait(fullSent.ID, "waiting_user")
	t.Cleanup(func() {
		f.request("POST", "/runs/"+fullRun.ID+"/stop", nil, http.StatusOK, nil)
	})
	rawFullToken, err := os.ReadFile(filepath.Join(f.root, "pi-execution-token"))
	fullToken := strings.TrimSpace(string(rawFullToken))
	if err != nil || fullToken == "" {
		t.Fatalf("full_access Pi runtime did not receive execution token: %v", err)
	}
	t.Setenv("LEVER_EXECUTION_TOKEN", fullToken)

	var updated model.TaskSource
	if err := runExec(&updated, "task-sources", "update", "--id", created.ID, "--intake-mode", "todo"); err != nil || updated.IntakeMode != model.TaskSourceIntakeModeTodo {
		t.Fatalf("full_access task-sources update failed: err=%v updated=%+v", err, updated)
	}
	if err := runExec(&updated, "task-sources", "sync", "--id", created.ID); err != nil {
		t.Fatalf("full_access task-sources sync failed: %v", err)
	}
	if err := runExec(nil, "task-sources", "delete", "--id", created.ID); err != nil {
		t.Fatalf("full_access task-sources delete failed: %v", err)
	}
}
