package httpapi_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"lever/internal/app"
	"lever/internal/cli"
	"lever/internal/model"
)

func runAgentCLICmd(t *testing.T, stdin string, args ...string) (string, error) {
	t.Helper()
	var out, errOut bytes.Buffer
	handled, err := cli.RunWithInput(args, "", strings.NewReader(stdin), &out, &errOut)
	if !handled {
		t.Fatalf("cli did not handle args %v", args)
	}
	return out.String(), err
}

func TestMigratedAgentCLISubcommandsRoundTrip(t *testing.T) {
	t.Setenv("LEVER_EXECUTION_TOKEN", "")
	t.Setenv("LEVER_AGENT_URL", "")
	f := newFixture(t)
	f.startLocalCLI()
	agent := f.agent("pi")
	chat := f.chat(agent)

	var note model.TaskNote
	f.request("POST", "/tasks/notes", model.TaskNote{ID: app.ID(), Title: "Spec Note", Markdown: "alpha-beta-content"}, 200, &note)
	var sent model.Run
	f.request("POST", "/messages", model.SendInput{
		CommandID:  app.ID(),
		ChatID:     chat.ID,
		Operation:  "main",
		Text:       "[pi-question]",
		References: []model.Reference{{Kind: "note", ID: note.ID, Name: note.Title}},
	}, 200, &sent)
	activeRun := f.wait(sent.ID, "waiting_user")
	defer func() {
		f.request("POST", "/runs/"+activeRun.ID+"/stop", nil, 200, nil)
		f.wait(activeRun.ID, "interrupted")
	}()

	// Bundled lever-cli builtin skill should exist alongside lever-topics and lever-evidence.
	skillPath := filepath.Join(f.a.Store.Dir, "sessions", activeRun.SessionID, "skills", "lever-cli", model.SkillEntry)
	if _, err := os.Stat(skillPath); err != nil {
		t.Fatalf("expected builtin lever-cli skill bundled: %v", err)
	}

	rawToken, err := os.ReadFile(filepath.Join(f.root, "pi-execution-token"))
	token := strings.TrimSpace(string(rawToken))
	if err != nil || token == "" {
		t.Fatalf("Pi runtime did not receive execution token: %v", err)
	}
	t.Setenv("LEVER_AGENT_URL", f.s.URL+"/agent-cli")
	t.Setenv("LEVER_EXECUTION_TOKEN", token)

	// 1. lever context ref reads the referenced note.
	refOut, err := runAgentCLICmd(t, "", "context", "ref", "--kind", "note", "--id", note.ID)
	if err != nil || !strings.Contains(refOut, "alpha-beta-content") {
		t.Fatalf("lever context ref failed: out=%q err=%v", refOut, err)
	}

	// 2. lever memory append / read / replace round-trip (stdin supported).
	if out, err := runAgentCLICmd(t, "- Prefer t.TempDir()", "memory", "append", "--text", "-"); err != nil || !strings.Contains(out, "MEMORY.md") {
		t.Fatalf("lever memory append failed: out=%q err=%v", out, err)
	}
	memOut, err := runAgentCLICmd(t, "", "memory", "read")
	if err != nil || !strings.Contains(memOut, "Prefer t.TempDir()") {
		t.Fatalf("lever memory read failed: out=%q err=%v", memOut, err)
	}
	if _, err := runAgentCLICmd(t, "", "memory", "replace", "--old", "Prefer t.TempDir()", "--new", "Always use t.TempDir()"); err != nil {
		t.Fatalf("lever memory replace failed: %v", err)
	}
	explicitMemOut, err := runAgentCLICmd(t, "", "memory", "read", "--agent", agent.ID)
	if err != nil || !strings.Contains(explicitMemOut, "Always use t.TempDir()") {
		t.Fatalf("expected explicit --agent read-only memory query to succeed, got out=%q err=%v", explicitMemOut, err)
	}

	// 3. lever work-items create scopes to current run's agent without --agent and starts in todo.
	wiOut, err := runAgentCLICmd(t, "", "work-items", "create", "--title", "Follow-up task", "--request-key", "wi-cli-1", "--body", "Check edge cases", "--priority", "high", "--project", "lever", "--local-note", "From chat")
	if err != nil || !strings.Contains(wiOut, "Follow-up task") {
		t.Fatalf("lever work-items create failed: out=%q err=%v", wiOut, err)
	}
	var createdWI model.Issue
	if err := json.Unmarshal([]byte(wiOut), &createdWI); err != nil {
		t.Fatalf("failed to parse work-items create JSON %q: %v", wiOut, err)
	}
	if createdWI.Status != model.IssueStatusTodo || createdWI.BoardStatus != model.IssueBoardStatusTodo ||
		createdWI.Priority != model.WorkItemPriorityHigh || createdWI.Project != "lever" || createdWI.LocalNote != "From chat" {
		t.Fatalf("expected direct agent work item in todo with metadata, got %+v", createdWI)
	}
	// Explicit --agent work-item write requires interactive approval in non-full_access mode; declining blocks it.
	wiErrCh := make(chan error, 1)
	go func() {
		_, err := runAgentCLICmd(t, "", "work-items", "create", "--agent", agent.ID, "--title", "Denied", "--request-key", "wi-cli-2")
		wiErrCh <- err
	}()
	var pendingReq model.Request
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		var overview model.Overview
		f.request("GET", "/overview", nil, 200, &overview)
		for _, req := range overview.Requests {
			if req.RunID == activeRun.ID && req.Status == "pending" && req.Kind == "approval" && req.Title == "Create issue" {
				pendingReq = req
				break
			}
		}
		if pendingReq.ID != "" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if pendingReq.ID == "" {
		t.Fatal("expected interactive approval card for explicit --agent work-item creation")
	}
	f.request("POST", "/requests/"+pendingReq.ID+"/answer", model.Answer{Allow: false, OptionID: "deny"}, 200, nil)
	if err := <-wiErrCh; err == nil || !strings.Contains(err.Error(), "declined") {
		t.Fatalf("expected declined error for explicit --agent work-item write, got %v", err)
	}

	// 4. lever agent create inherits conversation scope and is idempotent by --request-key.
	agOut1, err := runAgentCLICmd(t, "", "agent", "create", "--name", "Helper CLI Agent", "--request-key", "ag-cli-1", "--instructions", "Assist reviews")
	if err != nil {
		t.Fatalf("lever agent create failed: out=%q err=%v", agOut1, err)
	}
	agOut2, err := runAgentCLICmd(t, "", "agent", "create", "--name", "Helper CLI Agent", "--request-key", "ag-cli-1", "--instructions", "Assist reviews")
	if err != nil || strings.TrimSpace(agOut1) != strings.TrimSpace(agOut2) {
		t.Fatalf("expected idempotent agent create, got %q vs %q err=%v", agOut1, agOut2, err)
	}
	var created struct {
		AgentID string `json:"agentId"`
		Name    string `json:"name"`
	}
	if err := json.Unmarshal([]byte(agOut1), &created); err != nil || created.AgentID == "" || created.Name != "Helper CLI Agent" {
		t.Fatalf("unexpected agent create output: %q err=%v", agOut1, err)
	}

	// 5. lever task complete fails cleanly on a non-task run.
	if _, err := runAgentCLICmd(t, "", "task", "complete"); err == nil || !strings.Contains(err.Error(), "not assigned a completable Lever task") {
		t.Fatalf("expected lever task complete to reject non-task run, got %v", err)
	}

	// 6. lever memory utterances / suggest reject non-review runs.
	if _, err := runAgentCLICmd(t, "", "memory", "utterances"); err == nil {
		t.Fatal("expected lever memory utterances rejected outside memory review run")
	}
	if _, err := runAgentCLICmd(t, "", "memory", "suggest", "--text", "nope"); err == nil {
		t.Fatal("expected lever memory suggest rejected outside memory review run")
	}

	// 7. lever transfer list succeeds and returns JSON over /agent-cli/transfer/nodes.
	trOut, err := runAgentCLICmd(t, "", "transfer", "list")
	if err != nil {
		t.Fatalf("lever transfer list failed: %v", err)
	}
	var trResp app.FileTransferOutput
	if err := json.Unmarshal([]byte(trOut), &trResp); err != nil {
		t.Fatalf("unexpected transfer list output %q: %v", trOut, err)
	}
	// 8. lever transfer send accepts absolute paths outside workspace roots, prompts in ask mode, and routes to the transfer layer.
	trErrCh := make(chan error, 1)
	go func() {
		_, err := runAgentCLICmd(t, "", "transfer", "send", "--node", "peer-1", "--src", "/etc/hosts")
		trErrCh <- err
	}()
	var trApproval model.Request
	trDeadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(trDeadline) {
		var overview model.Overview
		f.request("GET", "/overview", nil, 200, &overview)
		for _, req := range overview.Requests {
			if req.RunID == activeRun.ID && req.Status == "pending" && req.Kind == "approval" && req.Title == "Send hosts to peer-1" {
				trApproval = req
				break
			}
		}
		if trApproval.ID != "" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if trApproval.ID == "" {
		t.Fatal("expected interactive approval card for transfer send in ask mode")
	}
	f.request("POST", "/requests/"+trApproval.ID+"/answer", model.Answer{Allow: true, OptionID: "allow"}, 200, nil)
	if err := <-trErrCh; err == nil || strings.Contains(err.Error(), "workspace directories") {
		t.Fatalf("expected transfer send to reach peer routing without workspace-root rejection, got %v", err)
	}
}
