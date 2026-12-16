package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"lever/internal/app"
	"lever/internal/cli"
	"lever/internal/model"
)

type cliTestRunView struct {
	model.Run
	PendingRequests []model.Request `json:"pendingRequests,omitempty"`
}

func TestAutomationSelectionOverridesAndPermissions(t *testing.T) {
	f := newFixture(t)
	var agent model.Agent
	f.request("POST", "/agents", model.Agent{
		Name: "Ask Codex Agent",
		Profile: model.Profile{
			Provider:   "codex",
			Model:      "gpt-default",
			Permission: "ask",
			Scope:      model.Scope{Roots: []model.Root{{ID: "root", Path: f.root}}, PrimaryRootID: "root"},
			Skills:     []string{},
			Delegations: []model.DelegationRule{},
		},
	}, http.StatusOK, &agent)

	// 1. Task-level model + effort + fast + permission override overrides Agent's ask mode.
	plan := f.createAutomation(model.AutomationInput{
		Name:   "Override model and permission",
		Prompt: "[wire] inspect repo",
		Trigger: model.AutomationTrigger{
			Kind:     "schedule",
			Schedule: &model.AutomationSchedule{IntervalMinutes: 60},
		},
		Destination: model.AutomationDestination{Mode: "topic", AgentID: agent.ID},
		Selection: &model.Selection{
			Provider:   "codex",
			Model:      "gpt-6.2-sol",
			Effort:     "max",
			Fast:       true,
			Permission: "full_access",
		},
	})
	if plan.Selection == nil || plan.Selection.Model != "gpt-6.2-sol" || plan.Selection.Effort != "max" || plan.Selection.Permission != "full_access" || !plan.Selection.Fast {
		t.Fatalf("automation did not persist selection: %+v", plan.Selection)
	}
	f.request("POST", "/tasks/automations/"+plan.ID+"/run", map[string]string{"commandId": app.ID()}, http.StatusOK, nil)
	run := f.wait(f.waitAutomationRuns(plan.ID, 1)[0].Execution.RunID, "completed")
	if run.Selection.Provider != "codex" || run.Selection.Model != "gpt-6.2-sol" ||
		run.Selection.Effort != "max" || !run.Selection.Fast || run.Selection.Permission != "full_access" {
		t.Fatalf("automation run did not honor selection override: %+v", run.Selection)
	}

	// 2. Permission-only override preserves Agent's provider & model while switching permission.
	permOnly := f.createAutomation(model.AutomationInput{
		Name:   "Permission only",
		Prompt: "run without ask",
		Trigger: model.AutomationTrigger{
			Kind:     "schedule",
			Schedule: &model.AutomationSchedule{IntervalMinutes: 60},
		},
		Destination: model.AutomationDestination{Mode: "topic", AgentID: agent.ID},
		Selection:   &model.Selection{Permission: "auto_review"},
	})
	f.request("POST", "/tasks/automations/"+permOnly.ID+"/run", map[string]string{"commandId": app.ID()}, http.StatusOK, nil)
	permRun := f.wait(f.waitAutomationRuns(permOnly.ID, 1)[0].Execution.RunID, "completed")
	if permRun.Selection.Provider != "codex" || permRun.Selection.Model != "gpt-default" || permRun.Selection.Permission != "auto_review" {
		t.Fatalf("permission-only override did not merge cleanly: %+v", permRun.Selection)
	}

	// 3. Cross-provider override maps the Agent's permission policy when omitted.
	cross := f.createAutomation(model.AutomationInput{
		Name:   "Cross provider",
		Prompt: "run on claude",
		Trigger: model.AutomationTrigger{
			Kind:     "schedule",
			Schedule: &model.AutomationSchedule{IntervalMinutes: 60},
		},
		Destination: model.AutomationDestination{Mode: "topic", AgentID: agent.ID},
		Selection:   &model.Selection{Provider: "claude", Model: "claude-sonnet", Effort: "high"},
	})
	f.request("POST", "/tasks/automations/"+cross.ID+"/run", map[string]string{"commandId": app.ID()}, http.StatusOK, nil)
	crossRun := f.wait(f.waitAutomationRuns(cross.ID, 1)[0].Execution.RunID, "completed")
	if crossRun.Selection.Provider != "claude" || crossRun.Selection.Model != "claude-sonnet" ||
		crossRun.Selection.Effort != "high" || crossRun.Selection.Permission != "ask" {
		t.Fatalf("cross-provider automation selection mismatch: %+v", crossRun.Selection)
	}

	// 4. Multi-target per-target selection override.
	multi := f.createAutomation(model.AutomationInput{
		Name:   "Multi target selections",
		Prompt: "check targets",
		Trigger: model.AutomationTrigger{
			Kind:     "schedule",
			Schedule: &model.AutomationSchedule{IntervalMinutes: 60},
		},
		Destination: model.AutomationDestination{Mode: "topic", AgentID: agent.ID},
		Targets: []model.AutomationTarget{
			{ID: "t-codex", AgentID: agent.ID, Selection: &model.Selection{Provider: "codex", Model: "gpt-a", Permission: "full_access"}},
			{ID: "t-claude", AgentID: agent.ID, Selection: &model.Selection{Provider: "claude", Model: "claude-b", Permission: "auto"}},
		},
	})
	f.request("POST", "/tasks/automations/"+multi.ID+"/run", map[string]string{"commandId": app.ID()}, http.StatusOK, nil)
	for _, entry := range f.waitAutomationRuns(multi.ID, 2) {
		r := f.wait(entry.Execution.RunID, "completed")
		switch entry.TargetID {
		case "t-codex":
			if r.Selection.Provider != "codex" || r.Selection.Model != "gpt-a" || r.Selection.Permission != "full_access" {
				t.Fatalf("unexpected t-codex selection: %+v", r.Selection)
			}
		case "t-claude":
			if r.Selection.Provider != "claude" || r.Selection.Model != "claude-b" || r.Selection.Permission != "auto" {
				t.Fatalf("unexpected t-claude selection: %+v", r.Selection)
			}
		}
	}

	// 5. Validation rejects invalid provider, permission, or effort at save time.
	for _, bad := range []*model.Selection{
		{Provider: "missing-provider"},
		{Provider: "codex", Permission: "nonexistent-perm"},
		{Provider: "codex", Effort: "bogus-effort"},
	} {
		f.request("POST", "/tasks/automations", model.AutomationInput{
			Name:   "Invalid selection",
			Prompt: "check",
			Trigger: model.AutomationTrigger{
				Kind:     "schedule",
				Schedule: &model.AutomationSchedule{IntervalMinutes: 60},
			},
			Destination: model.AutomationDestination{Mode: "topic", AgentID: agent.ID},
			Selection:   bad,
		}, http.StatusBadRequest, nil)
	}
}

func TestLocalCLIFixtureIsolation(t *testing.T) {
	t.Setenv("LEVER_AGENT_URL", "http://127.0.0.1:1/agent-cli")
	t.Setenv("LEVER_EXECUTION_TOKEN", "host-token")
	t.Setenv("LEVER_DATA_DIR", t.TempDir())
	f := newFixture(t)
	if os.Getenv("LEVER_AGENT_URL") != "" || os.Getenv("LEVER_EXECUTION_TOKEN") != "" ||
		os.Getenv("LEVER_DATA_DIR") != f.a.Store.Dir {
		t.Fatal("local CLI must only use the fixture's data directory")
	}
}

func TestLocalCLIFullModulesAndCommunication(t *testing.T) {
	f := newFixture(t)
	if err := f.s.StartLocalCLI(nil); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := f.s.CloseLocalCLI(ctx); err != nil {
			t.Error(err)
		}
	})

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
			err = json.Unmarshal(stdout.Bytes(), out)
		}
		return stdout.String(), err
	}

	// 1. Providers list & models.
	var providers []model.ProviderInfo
	if _, err := runCLI("", []string{"providers", "list"}, &providers); err != nil || len(providers) == 0 {
		t.Fatalf("providers list failed: %v (%d)", err, len(providers))
	}

	// 2. Agent create, get, list --full, update.
	var createdAgent model.Agent
	if _, err := runCLI("", []string{
		"agent", "create",
		"--name", "CLI Agent",
		"--provider", "codex",
		"--root", f.root,
		"--model", "gpt-test",
		"--permission", "ask",
	}, &createdAgent); err != nil {
		t.Fatalf("agent create failed: %v", err)
	}
	var fetchedAgent model.Agent
	if _, err := runCLI("", []string{"agent", "get", "--id", createdAgent.ID}, &fetchedAgent); err != nil || fetchedAgent.Profile.Permission != "ask" {
		t.Fatalf("agent get failed: %v %+v", err, fetchedAgent)
	}
	var updatedAgent model.Agent
	if _, err := runCLI("", []string{"agent", "update", "--id", createdAgent.ID, "--permission", "full_access"}, &updatedAgent); err != nil || updatedAgent.Profile.Permission != "full_access" {
		t.Fatalf("agent update failed: %v %+v", err, updatedAgent)
	}

	// 3. Chat create + send --wait (round-trip communication).
	var chat model.Chat
	if _, err := runCLI("", []string{"chat", "create", "--agent", createdAgent.ID, "--title", "CLI Comms"}, &chat); err != nil {
		t.Fatalf("chat create failed: %v", err)
	}
	var waited cliTestRunView
	if _, err := runCLI("", []string{
		"chat", "send",
		"--chat", chat.ID,
		"--text", "hello from cli",
		"--model", "gpt-override",
		"--effort", "high",
		"--wait",
		"--timeout", "15s",
	}, &waited); err != nil {
		t.Fatalf("chat send --wait failed: %v", err)
	}
	if waited.Status != "completed" || waited.Selection.Model != "gpt-override" || waited.Selection.Effort != "high" {
		t.Fatalf("unexpected waited run: %+v", waited)
	}

	// 4. Approval round-trip via CLI: chat send --wait stops at waiting_user with pendingRequests -> run answer -> run wait.
	var askRun cliTestRunView
	if _, err := runCLI("", []string{
		"chat", "send",
		"--chat", chat.ID,
		"--operation", "topic",
		"--text", "[approval] need approval",
		"--permission", "ask",
		"--wait",
		"--timeout", "15s",
	}, &askRun); err != nil {
		t.Fatalf("chat send [approval] --wait failed: %v", err)
	}
	if askRun.Status != "waiting_user" || len(askRun.PendingRequests) != 1 {
		t.Fatalf("expected waiting_user with 1 pending request, got status=%s requests=%d", askRun.Status, len(askRun.PendingRequests))
	}
	if _, err := runCLI("", []string{"run", "answer", "--request", askRun.PendingRequests[0].ID, "--allow=true"}, nil); err != nil {
		t.Fatalf("run answer failed: %v", err)
	}
	var finishedAsk cliTestRunView
	if _, err := runCLI("", []string{"run", "wait", "--id", askRun.ID, "--timeout", "15s"}, &finishedAsk); err != nil || finishedAsk.Status != "completed" {
		t.Fatalf("run wait after answer failed: %v status=%s", err, finishedAsk.Status)
	}

	// 5. Events tail streams NDJSON.
	rawEvents, err := runCLI("", []string{"events", "tail", "--after", "0", "--limit", "2", "--timeout", "5s"}, nil)
	if err != nil {
		t.Fatalf("events tail failed: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(rawEvents), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected 2 NDJSON event lines, got %d: %s", len(lines), rawEvents)
	}

	// 6. Automations full lifecycle via CLI (create with model/effort/permission, get, update, disable, enable, run, history, archive).
	var auto model.Automation
	if _, err := runCLI("", []string{
		"automations", "create",
		"--name", "CLI Scheduled",
		"--prompt", "daily check",
		"--agent", createdAgent.ID,
		"--time", "11:00",
		"--timezone", "Asia/Shanghai",
		"--weekdays", "tu,fr",
		"--model", "gpt-6.2-sol",
		"--effort", "max",
		"--permission", "full_access",
		"--notify", "silent",
	}, &auto); err != nil {
		t.Fatalf("automations create failed: %v", err)
	}
	if auto.Selection == nil || auto.Selection.Model != "gpt-6.2-sol" || auto.Selection.Effort != "max" || auto.Selection.Permission != "full_access" || !auto.Quiet {
		t.Fatalf("unexpected created automation: %+v", auto)
	}
	var updatedAuto model.Automation
	if _, err := runCLI("", []string{"automations", "update", "--id", auto.ID, "--effort", "xhigh"}, &updatedAuto); err != nil || updatedAuto.Selection == nil || updatedAuto.Selection.Effort != "xhigh" || updatedAuto.Selection.Model != "gpt-6.2-sol" {
		t.Fatalf("automations update failed: %v %+v", err, updatedAuto.Selection)
	}
	if _, err := runCLI("", []string{"automations", "disable", "--id", auto.ID}, nil); err != nil {
		t.Fatalf("automations disable failed: %v", err)
	}
	if _, err := runCLI("", []string{"automations", "enable", "--id", auto.ID}, nil); err != nil {
		t.Fatalf("automations enable failed: %v", err)
	}
	if _, err := runCLI("", []string{"automations", "run", "--id", auto.ID}, nil); err != nil {
		t.Fatalf("automations run failed: %v", err)
	}
	f.waitAutomationRuns(auto.ID, 1)
	var history []model.AutomationRun
	if _, err := runCLI("", []string{"automations", "history", "--id", auto.ID}, &history); err != nil || len(history) != 1 {
		t.Fatalf("automations history failed: %v len=%d", err, len(history))
	}
	if _, err := runCLI("", []string{"automations", "archive", "--id", auto.ID}, nil); err != nil {
		t.Fatalf("automations archive failed: %v", err)
	}

	// 7. Codex automation migration (dry-run + real import).
	codexDir := t.TempDir()
	missingRepo := t.TempDir()
	longName := strings.Repeat("调", 90)
	writeCodexTask := func(id, content string, withMemory bool) {
		p := filepath.Join(codexDir, id)
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(p, "automation.toml"), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if withMemory {
			if err := os.WriteFile(filepath.Join(p, "memory.md"), []byte("# memo"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	writeCodexTask("matched", `id = "matched"
kind = "cron"
name = "`+longName+`"
prompt = "daily review"
status = "PAUSED"
rrule = "RRULE:FREQ=DAILY;BYHOUR=9;BYMINUTE=0"
model = "gpt-6.2-sol"
reasoning_effort = "xhigh"
cwds = ["`+filepath.ToSlash(f.root)+`"]
`, true)
	writeCodexTask("newdir", `id = "newdir"
kind = "cron"
name = "New Dir Task"
prompt = "scan notes"
status = "ACTIVE"
rrule = "RRULE:FREQ=WEEKLY;BYHOUR=11;BYMINUTE=0;BYDAY=MO,WE"
model = "gpt-6.2-astra"
reasoning_effort = "max"
notification_policy = "failed_runs_only"
cwds = ["`+filepath.ToSlash(missingRepo)+`"]
`, false)

	var importOut struct {
		DryRun bool `json:"dryRun"`
		Items  []struct {
			CodexID      string   `json:"codexId"`
			Action       string   `json:"action"`
			AutomationID string   `json:"automationId"`
			CreatedAgent bool     `json:"createdAgent"`
			Paused       bool     `json:"paused"`
			Warnings     []string `json:"warnings"`
		} `json:"items"`
	}
	if _, err := runCLI("", []string{"automations", "import-codex", "--dir", codexDir, "--dry-run"}, &importOut); err != nil {
		t.Fatalf("import-codex dry-run failed: %v", err)
	}
	if !importOut.DryRun || len(importOut.Items) != 2 {
		t.Fatalf("unexpected dry-run result: %+v", importOut)
	}
	if _, err := runCLI("", []string{"automations", "import-codex", "--dir", codexDir, "--create-missing-agents", "--permission", "full_access"}, &importOut); err != nil {
		t.Fatalf("import-codex failed: %v", err)
	}
	byCodex := map[string]struct {
		action       string
		id           string
		createdAgent bool
		paused       bool
		warnings     []string
	}{}
	for _, it := range importOut.Items {
		byCodex[it.CodexID] = struct {
			action       string
			id           string
			createdAgent bool
			paused       bool
			warnings     []string
		}{it.Action, it.AutomationID, it.CreatedAgent, it.Paused, it.Warnings}
	}
	if byCodex["matched"].action != "imported" || !byCodex["matched"].paused || len(byCodex["matched"].warnings) != 1 {
		t.Fatalf("unexpected matched import: %+v", byCodex["matched"])
	}
	if byCodex["newdir"].action != "imported" || !byCodex["newdir"].createdAgent {
		t.Fatalf("unexpected newdir import: %+v", byCodex["newdir"])
	}
	var pausedImported model.Automation
	if _, err := runCLI("", []string{"automations", "get", "--id", byCodex["matched"].id}, &pausedImported); err != nil || pausedImported.Enabled || !pausedImported.EffectiveMemoryEnabled() {
		t.Fatalf("expected paused Codex automation to remain paused with memory enabled in Lever: %v %+v", err, pausedImported)
	}
	var importedMem model.AutomationMemory
	if _, err := runCLI("", []string{"memory", "read", "--scope", "automation", "--automation", byCodex["matched"].id}, &importedMem); err != nil || strings.TrimSpace(importedMem.Content) != "# memo" {
		t.Fatalf("expected Codex memory.md to be imported into automation memory: %v %+v", err, importedMem)
	}

	// 8. Unified issues CLI (plus thin work-items alias) & notes create/list/get.
	var wi model.Issue
	if _, err := runCLI("", []string{"work-items", "create", "--agent", createdAgent.ID, "--title", "CLI WI", "--body", "detail"}, &wi); err != nil {
		t.Fatalf("work-items create failed: %v", err)
	}
	var wis []model.Issue
	if _, err := runCLI("", []string{"work-items", "list", "--agent", createdAgent.ID, "--done=false"}, &wis); err != nil || len(wis) != 1 {
		t.Fatalf("work-items list failed: %v len=%d", err, len(wis))
	}
	var allIssues []model.Issue
	if _, err := runCLI("", []string{"issues", "list", "--agent", createdAgent.ID, "--done=false"}, &allIssues); err != nil || len(allIssues) != 1 || allIssues[0].ID != wi.ID {
		t.Fatalf("issues list failed: %v %+v", err, allIssues)
	}
	var updatedWI model.Issue
	if _, err := runCLI("", []string{"issues", "update", "--id", wi.ID, "--priority", "high"}, &updatedWI); err != nil || updatedWI.Priority != model.WorkItemPriorityHigh {
		t.Fatalf("issues update failed: %v %+v", err, updatedWI)
	}
	var wiDispatch model.IssueDispatchResult
	if _, err := runCLI("", []string{"work-items", "dispatch", "--id", wi.ID, "--agent", createdAgent.ID, "--model", "gpt-wi"}, &wiDispatch); err != nil || wiDispatch.Run == nil || wiDispatch.Run.Selection.Model != "gpt-wi" {
		t.Fatalf("work-items dispatch failed: %v %+v", err, wiDispatch)
	}
	f.wait(wiDispatch.Run.ID, "completed")

	var note model.TaskNote
	if _, err := runCLI("", []string{"notes", "create", "--title", "CLI Note", "--text", "line 1\nline 2"}, &note); err != nil || note.Title != "CLI Note" {
		t.Fatalf("notes create failed: %v %+v", err, note)
	}
	var notes []model.TaskNoteSummary
	if _, err := runCLI("", []string{"notes", "list"}, &notes); err != nil || len(notes) == 0 {
		t.Fatalf("notes list failed: %v len=%d", err, len(notes))
	}

	// 9. Shared project management via CLI (create, list, get, agent bind/guard, add/remove root sync, delete).
	projectDirA := t.TempDir()
	projectDirB := t.TempDir()
	projectDirC := t.TempDir()
	var createdProject model.Project
	if _, err := runCLI("", []string{
		"project", "create",
		"--name", "Shared Workspace",
		"--root", projectDirA,
		"--root", projectDirB,
		"--primary-root", projectDirB,
	}, &createdProject); err != nil {
		t.Fatalf("project create failed: %v", err)
	}
	if createdProject.ID == "" || len(createdProject.Roots) != 2 || createdProject.PrimaryRootID != createdProject.Roots[1].ID {
		t.Fatalf("unexpected created project: %+v", createdProject)
	}
	var listedProjects []model.Project
	if _, err := runCLI("", []string{"projects", "list"}, &listedProjects); err != nil || len(listedProjects) != 1 || listedProjects[0].ID != createdProject.ID {
		t.Fatalf("projects list failed: %v %+v", err, listedProjects)
	}
	var fetchedProject model.Project
	if _, err := runCLI("", []string{"project", "get", "--id", createdProject.ID}, &fetchedProject); err != nil || fetchedProject.Name != "Shared Workspace" {
		t.Fatalf("project get failed: %v %+v", err, fetchedProject)
	}
	// Create an agent bound directly to the shared project.
	var projectAgent model.Agent
	if _, err := runCLI("", []string{
		"agent", "create",
		"--name", "Project Worker",
		"--provider", "codex",
		"--project", createdProject.ID,
	}, &projectAgent); err != nil {
		t.Fatalf("agent create --project failed: %v", err)
	}
	if projectAgent.Profile.ProjectID != createdProject.ID || len(projectAgent.Profile.Roots) != 2 {
		t.Fatalf("expected agent bound to shared project scope, got %+v", projectAgent.Profile)
	}
	// Attempting to mutate roots directly on a project-linked agent fails with clear guidance.
	if _, err := runCLI("", []string{"agent", "update", "--id", projectAgent.ID, "--add-root", projectDirC}, nil); err == nil || !strings.Contains(err.Error(), "lever project update --id "+createdProject.ID) {
		t.Fatalf("expected project update guidance on linked agent root edit, got %v", err)
	}
	// Unlinking and re-linking an agent via --project works cleanly.
	var relinkedAgent model.Agent
	if _, err := runCLI("", []string{"agent", "update", "--id", projectAgent.ID, "--project", ""}, &relinkedAgent); err != nil || relinkedAgent.Profile.ProjectID != "" {
		t.Fatalf("agent unlink --project '' failed: %v %+v", err, relinkedAgent.Profile)
	}
	if _, err := runCLI("", []string{"agent", "update", "--id", projectAgent.ID, "--project", createdProject.ID}, &relinkedAgent); err != nil || relinkedAgent.Profile.ProjectID != createdProject.ID {
		t.Fatalf("agent re-link --project failed: %v %+v", err, relinkedAgent.Profile)
	}
	// Adding a root to the shared project preserves existing root IDs and syncs linked agents.
	origRoot0ID := createdProject.Roots[0].ID
	origPrimaryID := createdProject.PrimaryRootID
	var updatedProject model.Project
	if _, err := runCLI("", []string{
		"project", "update",
		"--id", createdProject.ID,
		"--name", "Shared Workspace v2",
		"--add-root", projectDirC,
	}, &updatedProject); err != nil {
		t.Fatalf("project update --add-root failed: %v", err)
	}
	if updatedProject.Name != "Shared Workspace v2" || len(updatedProject.Roots) != 3 ||
		updatedProject.Roots[0].ID != origRoot0ID || updatedProject.PrimaryRootID != origPrimaryID {
		t.Fatalf("unexpected updated project: %+v", updatedProject)
	}
	var syncedAgent model.Agent
	if _, err := runCLI("", []string{"agent", "get", "--id", projectAgent.ID}, &syncedAgent); err != nil || len(syncedAgent.Profile.Roots) != 3 {
		t.Fatalf("expected linked agent synced to 3 roots, got err=%v profile=%+v", err, syncedAgent.Profile)
	}
	// Removing a root by path updates both the project and linked agent.
	if _, err := runCLI("", []string{
		"project", "update",
		"--id", createdProject.ID,
		"--remove-root", projectDirC,
	}, &updatedProject); err != nil || len(updatedProject.Roots) != 2 {
		t.Fatalf("project update --remove-root failed: %v %+v", err, updatedProject)
	}
	// Deleting the project unlinks the agent while keeping its scope snapshot.
	var deleteResp struct {
		Deleted bool `json:"deleted"`
	}
	if _, err := runCLI("", []string{"project", "delete", "--id", createdProject.ID}, &deleteResp); err != nil || !deleteResp.Deleted {
		t.Fatalf("project delete failed: %v %+v", err, deleteResp)
	}
	var unlinkedAgent model.Agent
	if _, err := runCLI("", []string{"agent", "get", "--id", projectAgent.ID}, &unlinkedAgent); err != nil || unlinkedAgent.Profile.ProjectID != "" || len(unlinkedAgent.Profile.Roots) != 2 {
		t.Fatalf("expected unlinked agent keeping scope snapshot, got err=%v profile=%+v", err, unlinkedAgent.Profile)
	}

	// 10. Security isolation: active execution token cannot call operator CLI endpoints.
	t.Setenv("LEVER_EXECUTION_TOKEN", "active-run-token")
	for _, blocked := range [][]string{
		{"agent", "get", "--id", createdAgent.ID},
		{"project", "list"},
		{"project", "get", "--id", createdProject.ID},
		{"providers", "list"},
		{"chat", "send", "--chat", chat.ID, "--text", "blocked"},
		{"run", "get", "--id", waited.ID},
		{"automations", "get", "--id", byCodex["newdir"].id},
		{"work-items", "list"},
		{"task-sources", "types"},
		{"task-sources", "list"},
		{"notes", "list"},
	} {
		if _, err := runCLI("", blocked, nil); err == nil {
			t.Fatalf("CLI allowed %v with LEVER_EXECUTION_TOKEN set", blocked)
		}
	}
	t.Setenv("LEVER_EXECUTION_TOKEN", "")
}

func TestProjectCLIExecutionPolicyAndApproval(t *testing.T) {
	t.Setenv("LEVER_EXECUTION_TOKEN", "")
	t.Setenv("LEVER_AGENT_URL", "")
	f := newFixture(t)
	f.startLocalCLI()

	extraDir := t.TempDir()
	var project model.Project
	f.request("POST", "/projects", model.Project{
		Name: "Shared Pi Project",
		Scope: model.Scope{
			Roots:         []model.Root{{ID: "r-main", Path: f.root}},
			PrimaryRootID: "r-main",
		},
	}, http.StatusOK, &project)

	var agent model.Agent
	f.request("POST", "/agents", model.Agent{
		Name: "Pi Project Agent",
		Profile: model.Profile{
			Provider:    "pi",
			ProjectID:   project.ID,
			Permission:  "ask",
			Skills:      []string{},
			Delegations: []model.DelegationRule{},
		},
	}, http.StatusOK, &agent)
	chat := f.chat(agent)

	var sent model.Run
	f.request("POST", "/messages", model.SendInput{
		CommandID: app.ID(),
		ChatID:    chat.ID,
		Operation: "main",
		Text:      "[pi-question]",
	}, http.StatusOK, &sent)
	activeRun := f.wait(sent.ID, "waiting_user")
	defer func() {
		f.request("POST", "/runs/"+activeRun.ID+"/stop", nil, http.StatusOK, nil)
		f.wait(activeRun.ID, "interrupted")
	}()

	rawToken, err := os.ReadFile(filepath.Join(f.root, "pi-execution-token"))
	token := strings.TrimSpace(string(rawToken))
	if err != nil || token == "" {
		t.Fatalf("Pi runtime did not receive execution token: %v", err)
	}
	t.Setenv("LEVER_AGENT_URL", f.s.URL+"/agent-cli")
	t.Setenv("LEVER_EXECUTION_TOKEN", token)

	runExecCLI := func(args ...string) (string, error) {
		t.Helper()
		var out, errOut bytes.Buffer
		handled, err := cli.RunWithInput(args, "", nil, &out, &errOut)
		if !handled {
			t.Fatalf("cli did not handle args %v", args)
		}
		return out.String(), err
	}

	// Read-only project queries work directly in ask mode.
	listOut, err := runExecCLI("project", "list")
	if err != nil || !strings.Contains(listOut, project.ID) {
		t.Fatalf("expected project list to succeed in ask mode: out=%q err=%v", listOut, err)
	}
	getOut, err := runExecCLI("project", "get", "--id", project.ID)
	if err != nil || !strings.Contains(getOut, "Shared Pi Project") {
		t.Fatalf("expected project get to succeed in ask mode: out=%q err=%v", getOut, err)
	}

	waitApproval := func(title string) model.Request {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			var overview model.Overview
			f.request("GET", "/overview", nil, http.StatusOK, &overview)
			for _, req := range overview.Requests {
				if req.RunID == activeRun.ID && req.Status == "pending" && req.Kind == "approval" && req.Title == title {
					return req
				}
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for approval card %q", title)
		return model.Request{}
	}

	// Mutating project update prompts for approval; declining leaves the project unchanged.
	denyCh := make(chan error, 1)
	go func() {
		_, err := runExecCLI("project", "update", "--id", project.ID, "--add-root", extraDir)
		denyCh <- err
	}()
	denyReq := waitApproval("Update Lever Project")
	f.request("POST", "/requests/"+denyReq.ID+"/answer", model.Answer{Allow: false, OptionID: "deny"}, http.StatusOK, nil)
	if err := <-denyCh; err == nil || !strings.Contains(err.Error(), "declined") {
		t.Fatalf("expected declined error for denied project update, got %v", err)
	}

	// Approving the card updates the shared project and syncs the linked agent.
	allowCh := make(chan error, 1)
	var allowOut string
	go func() {
		var err error
		allowOut, err = runExecCLI("project", "update", "--id", project.ID, "--add-root", extraDir)
		allowCh <- err
	}()
	allowReq := waitApproval("Update Lever Project")
	f.request("POST", "/requests/"+allowReq.ID+"/answer", model.Answer{Allow: true, OptionID: "allow_once"}, http.StatusOK, nil)
	if err := <-allowCh; err != nil {
		t.Fatalf("expected approved project update to succeed, got %v", err)
	}
	var updated model.Project
	if err := json.Unmarshal([]byte(allowOut), &updated); err != nil || len(updated.Roots) != 2 {
		t.Fatalf("unexpected approved project update output %q err=%v", allowOut, err)
	}
	var syncedAgent model.Agent
	agentOut, err := runExecCLI("agent", "get", "--id", agent.ID)
	if err != nil || json.Unmarshal([]byte(agentOut), &syncedAgent) != nil || len(syncedAgent.Profile.Roots) != 2 {
		t.Fatalf("expected linked agent synced after approved project update: out=%q err=%v", agentOut, err)
	}
}
