package httpapi_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"lever/internal/cli"
	"lever/internal/cliops"
	"lever/internal/model"
)

func workspaceFixture(t *testing.T) (*fixture, func(int, ...string) string) {
	t.Helper()
	t.Setenv("LEVER_EXECUTION_TOKEN", "")
	t.Setenv("LEVER_AGENT_URL", "")
	f := newFixture(t)
	f.startLocalCLI()
	return f, func(code int, args ...string) string {
		t.Helper()
		var out, stderr bytes.Buffer
		ok, err := cli.RunWithInput(args, f.a.Store.Dir, nil, &out, &stderr)
		if !ok || cli.ExitCode(err) != code {
			t.Fatalf("%v: %v (%s) %s", args, err, stderr.String(), out.String())
		}
		return out.String()
	}
}

func TestWorkspaceCLIWorkflow(t *testing.T) {
	f, run := workspaceFixture(t)
	agent := f.agent("codex")
	chat := f.chat(agent)
	file := filepath.Join(t.TempDir(), "sample.txt")
	if err := os.WriteFile(file, []byte("hello"), 0600); err != nil {
		t.Fatal(err)
	}
	var first cliTestRunView
	args := []string{"chat", "send", "--chat", chat.ID, "--file", file, "--text", "workspace-unique", "--command-id", "upload-key", "--check", "--timeout", "15s"}
	raw := run(0, args...)
	if err := json.Unmarshal([]byte(raw), &first); err != nil || first.Status != "completed" || len(first.Attachments) != 1 {
		t.Fatal(err, raw)
	}
	assertContains := func(want string, args ...string) {
		t.Helper()
		if got := run(0, args...); !strings.Contains(got, want) {
			t.Fatalf("%v: wanted %q, got %s", args, want, got)
		}
	}
	assertContains(first.ID, args...)
	if err := os.WriteFile(file, []byte("other"), 0600); err != nil {
		t.Fatal(err)
	}
	run(1, args...)
	var count int
	if err := f.a.Store.ReadDB().QueryRow("SELECT count(*) FROM attachments WHERE chat_id=?", chat.ID).Scan(&count); err != nil || count != 1 {
		t.Fatalf("attachment leak: %d %v", count, err)
	}
	assertContains("operator", "whoami")
	assertContains("completed", "status")
	assertContains("run retry", "capabilities")
	assertContains(first.ID, "run", "list", "--since", "24h", "--status", "completed", "--chat", chat.ID)
	assertContains(first.ID, "run", "result", "--id", first.ID)
	assertContains(first.ID, "run", "tree", "--id", first.ID)
	assertContains(first.ID, "session", "history", "--id", first.SessionID)
	assertContains(first.SessionID, "session", "list", "--chat", chat.ID)
	assertContains(first.ID, "search", "workspace-unique", "--scope", "all")
	assertContains(first.ID, "search", "workspace-unique", "--agent", agent.ID)
	run(0, "chat", "rename", "--id", chat.ID, "--title", "renamed")
	assertContains("renamed", "chat", "get", "--id", chat.ID)
	run(0, "session", "pin", "--id", first.SessionID)
	run(0, "session", "unpin", "--id", first.SessionID)
	run(1, "run", "retry", "--id", first.ID)
	run(1, "run", "list", "--limit", "-1")
	run(0, "queue", "list")
	run(0, "delegation", "list", "--run", first.ID)
	var waiting cliTestRunView
	raw = run(5, "chat", "send", "--chat", chat.ID, "--operation", "topic", "--text", "[approval] test", "--permission", "ask", "--quote", first.ID, "--check", "--timeout", "15s")
	if err := json.Unmarshal([]byte(raw), &waiting); err != nil || len(waiting.PendingRequests) != 1 || waiting.Quote == nil {
		t.Fatal(err, raw)
	}
	id := waiting.PendingRequests[0].ID
	assertContains(id, "request", "list", "--run", waiting.ID)
	assertContains(id, "inbox", "list")
	run(1, "run", "answer", "--request", id)
	run(1, "request", "answer", "--id", id, "--answers", `{"x":["y"]}`)
	assertContains(id, "request", "get", "--id", id)
	run(0, "request", "approve", "--id", id)
	run(0, "run", "wait", "--id", waiting.ID, "--check", "--timeout", "15s")
	assertContains(waiting.SessionID, "topic", "page", "--chat", chat.ID)
	run(0, "topic", "rename", "--chat", chat.ID, "--id", waiting.SessionID, "--title", "topicname")
	assertContains("topicname", "topic", "get", "--id", waiting.SessionID)
}

func TestWorkspaceCLIManagement(t *testing.T) {
	f, run := workspaceFixture(t)
	agent := f.agent("codex")
	for _, key := range strings.Fields(cliops.Settings) {
		run(0, "settings", "get", key)
	}
	run(1, "settings", "get", "../tokens")
	run(0, "settings", "set", "auto-retry", "--json", `{"enabled":true,"maxTransientRetries":3,"waitForUsageReset":false}`)
	if got := run(0, "settings", "get", "auto-retry"); !strings.Contains(got, `"maxTransientRetries":3`) {
		t.Fatal(got)
	}
	run(0, "providers", "capabilities", "--id", "codex")
	run(0, "providers", "get", "--id", "codex")
	run(0, "providers", "test", "--id", "codex")
	run(0, "providers", "disable", "--id", "pi")
	run(0, "providers", "enable", "--id", "pi")
	run(0, "doctor", "--agent", agent.ID)
	run(0, "memory", "get", "--agent", agent.ID)
	run(0, "skills", "list")
	run(0, "skills", "disable", "--agent", agent.ID, "--name", "example")
	run(0, "skills", "enable", "--agent", agent.ID, "--name", "example")
	run(0, "plugins", "list")
	run(0, "mcp", "list")
	var note struct{ ID string }
	if err := json.Unmarshal([]byte(run(0, "notes", "create", "--title", "workspace", "--text", "unique-note-search")), &note); err != nil {
		t.Fatal(err)
	}
	run(0, "notes", "move", "--id", note.ID, "--project", "p")
	for _, action := range []string{"archive", "restore", "delete", "restore"} {
		run(0, "notes", action, "--id", note.ID)
	}
	run(1, "providers", "update", "--id", "codex", "--json", `{"id":"pi"}`)
	run(1, "memory", "set", "--agent", agent.ID, "--json", "{}")
	run(0, "memory", "set", "--agent", agent.ID, "--json", `{"content":"test"}`)
	if !strings.Contains(run(0, "memory", "get", "--agent", agent.ID), "test") {
		t.Fatal("memory not updated")
	}
	if got := run(1, "memory", "review", "--agent", agent.ID, "--id", "missing", "--action", "accept"); got != "" {
		t.Fatal(got)
	}
	run(0, "stats", "--since", "7d", "--scope", "lever", "--by", "agent")
	if got := run(0, "notes", "search", "--query", "unique-note-search"); !strings.Contains(got, "workspace") {
		t.Fatal(got)
	}
}

func TestAgentUpdateWithMissingRoot(t *testing.T) {
	f, run := workspaceFixture(t)
	agent := f.agent("codex")
	root := agent.Profile.Roots[0]
	if err := os.Remove(root.Path); err != nil {
		t.Fatal(err)
	}
	create := agent
	create.ID = ""
	f.request("POST", "/agents", create, 400, nil)

	path := "/agents/" + agent.ID
	saved := agent
	saved.Name = "Renamed"
	saved.Profile.Permission = "full_access"
	f.request("PUT", path, saved, 200, &saved)
	if saved.Name != "Renamed" || saved.Profile.Permission != "full_access" {
		t.Fatal("profile changes were not saved")
	}
	f.request("PUT", path, agent, 409, nil)
	raw := run(0, "agent", "update", "--id", agent.ID, "--archive=true")
	if err := json.Unmarshal([]byte(raw), &saved); err != nil || !saved.Archived ||
		len(saved.Profile.Roots) != 1 || saved.Profile.Roots[0] != root {
		t.Fatalf("archive must preserve the missing root: %v %s", err, raw)
	}
	for _, roots := range [][]model.Root{
		nil,
		{{ID: root.ID, Path: root.Path + "-changed"}},
		{{ID: "new", Path: root.Path}},
		{root, {ID: "new", Path: root.Path + "-added"}},
	} {
		bad := saved
		bad.Profile.Roots = roots
		bad.Profile.PrimaryRootID = ""
		f.request("PUT", path, bad, 400, nil)
	}
	raw = run(0, "agent", "update", "--id", agent.ID, "--remove-root", root.ID, "--add-root", t.TempDir())
	if err := json.Unmarshal([]byte(raw), &saved); err != nil || len(saved.Profile.Roots) != 1 ||
		saved.Profile.Roots[0].ID == root.ID || saved.Profile.PrimaryRootID != saved.Profile.Roots[0].ID {
		t.Fatalf("replace missing root: %v %s", err, raw)
	}
}

func TestWorkspaceCLIAgentScope(t *testing.T) {
	f, run := workspaceFixture(t)
	agent := f.agent("pi")
	chat := f.chat(agent)
	sent := f.send(chat.ID, "main", "", "[pi-question]")
	f.wait(sent.ID, "waiting_user")
	defer func() { f.request("POST", "/runs/"+sent.ID+"/stop", nil, 200, nil); f.wait(sent.ID, "interrupted") }()
	var requests []struct{ ID string }
	if err := json.Unmarshal([]byte(run(0, "request", "list", "--run", sent.ID)), &requests); err != nil || len(requests) != 1 {
		t.Fatal(err, requests)
	}
	token, err := os.ReadFile(filepath.Join(f.root, "pi-execution-token"))
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("LEVER_AGENT_URL", f.s.URL+"/agent-cli")
	t.Setenv("LEVER_EXECUTION_TOKEN", strings.TrimSpace(string(token)))
	if raw := run(0, "whoami"); !strings.Contains(raw, sent.ID) || strings.Contains(raw, strings.TrimSpace(string(token))) {
		t.Fatal("incorrect identity or token exposure")
	}
	run(0, "run", "list", "--agent", agent.ID)
	run(1, "request", "approve", "--id", requests[0].ID)
	run(1, "settings", "set", "guardrails", "--json", `{"enabled":false}`)
	t.Setenv("LEVER_EXECUTION_TOKEN", "invalid")
	run(1, "status")
}

func TestWorkspaceCLIExtensions(t *testing.T) {
	_, run := workspaceFixture(t)
	config := `{"id":"demo-stdio","name":"Example","transport":"stdio","enabled":false,"command":"echo","secretEnv":{"DEMO":"fixture-secret"}}`
	if got := run(0, "mcp", "add", "--json", config); strings.Contains(got, "fixture-secret") || !strings.Contains(got, "demo-stdio") {
		t.Fatal("MCP ID or secret redaction")
	}
	run(0, "mcp", "update", "--id", "demo-stdio", "--json", strings.Replace(config, "Example", "Updated", 1))
	for _, op := range []string{"enable", "disable", "remove"} {
		run(0, "mcp", op, "--id", "demo-stdio")
	}
	manifest := model.PluginManifest{ManifestVersion: 1, ID: "example.acp", Name: "Example", Version: "1.0.0", Contributes: model.PluginContributions{Providers: []model.ProviderContribution{{ID: "agent", Name: "Example", Driver: "acp", Command: os.Getenv("LEVER_CODEX_PATH"), Args: []string{"--acp", "plugin"}}}}}
	data, err := json.Marshal(map[string]any{"manifest": manifest})
	if err != nil {
		t.Fatal(err)
	}
	var installed model.Plugin
	if err := json.Unmarshal([]byte(run(0, "plugins", "install", "--json", string(data))), &installed); err != nil {
		t.Fatal(err)
	}
	for _, op := range []string{"disable", "enable", "remove"} {
		run(0, "plugins", op, "--id", installed.ID)
	}
}

func TestWorkspaceCLIRetryAndQueue(t *testing.T) {
	f, run := workspaceFixture(t)
	agent := f.acpAgent(f.acpProvider("retry-acp"))
	chat := f.chat(agent)
	failed := f.wait(f.send(chat.ID, "main", "", "[fail-before-output-once] cli").ID, "failed")
	run(1, "run", "wait", "--id", failed.ID, "--check")
	args := []string{"run", "retry", "--id", failed.ID, "--command-id", "retry-cli"}
	var retried model.Run
	if err := json.Unmarshal([]byte(run(0, args...)), &retried); err != nil {
		t.Fatal(err)
	}
	f.wait(retried.ID, "completed")
	if retry := run(0, args...); !strings.Contains(retry, retried.ID) {
		t.Fatal("retry created duplicate run")
	}
	other := f.chat(f.agent("codex"))
	pending := f.wait(f.send(other.ID, "main", "", "[approval] wait").ID, "waiting_user")
	defer func() {
		f.request("POST", "/runs/"+pending.ID+"/stop", nil, 200, nil)
		f.wait(pending.ID, "interrupted")
	}()
	var queued model.Run
	if err := json.Unmarshal([]byte(run(0, "chat", "send", "--chat", other.ID, "--text", "queued", "--delivery", "queue")), &queued); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(run(0, "queue", "list", "--session", pending.SessionID), queued.ID) {
		t.Fatal("missing queued message")
	}
	run(0, "queue", "remove", "--id", queued.ID)
	run(7, "run", "wait", "--id", queued.ID, "--check")
}
