package httpapi_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"lever/internal/app"
	"lever/internal/model"
)

func TestClaudeResidentProcessReuseAcrossTurns(t *testing.T) {
	type wire struct {
		Native       string
		PID          int
		Entrypoint   string
		Model        string
		Effort       string
		Permission   string
		Instructions string
	}
	readWire := func(t *testing.T, run model.Run) wire {
		t.Helper()
		var got wire
		if len(run.Items) != 1 || json.Unmarshal([]byte(strings.TrimPrefix(run.Items[0].Text, "wire:")), &got) != nil {
			t.Fatalf("unexpected wire receipt: %+v", run.Items)
		}
		return got
	}

	f := newFixture(t)
	agent := f.agent("claude")
	chat := f.chat(agent)

	send := func(text string, sel *model.Selection) (model.Run, wire) {
		t.Helper()
		var run model.Run
		f.request("POST", "/messages", model.SendInput{
			CommandID: app.ID(), ChatID: chat.ID, Operation: "main", Text: text, Selection: sel,
		}, 200, &run)
		run = f.wait(run.ID, "completed")
		return run, readWire(t, run)
	}

	// Turn 1: cold start with CLAUDE_CODE_ENTRYPOINT=lever.
	_, w1 := send("[wire] turn 1", nil)
	if w1.Native == "" || w1.PID == 0 || w1.Entrypoint != "lever" {
		t.Fatalf("unexpected turn 1 wire: %+v", w1)
	}

	// Turn 2: identical selection reuses the exact same resident Claude PID.
	_, w2 := send("[wire] turn 2", nil)
	if w2.Native != w1.Native || w2.PID != w1.PID || w2.Entrypoint != "lever" {
		t.Fatalf("expected turn 2 to reuse resident PID %d (%s), got %+v", w1.PID, w1.Native, w2)
	}

	// Turn 3: permission mode change updates live via set_permission_mode without restarting.
	_, w3 := send("[wire] turn 3", &model.Selection{Provider: "claude", Permission: "plan"})
	if w3.Native != w1.Native || w3.PID != w1.PID || w3.Permission != "plan" {
		t.Fatalf("expected permission switch to reuse PID %d with plan mode, got %+v", w1.PID, w3)
	}

	// Turn 4: model and effort changes update live via set_model + apply_flag_settings without restarting.
	_, w4 := send("[wire] turn 4", &model.Selection{Provider: "claude", Model: "claude-review", Effort: "high", Permission: "plan"})
	if w4.Native != w1.Native || w4.PID != w1.PID || w4.Model != "claude-review" || w4.Effort != "high" {
		t.Fatalf("expected model/effort change to reuse PID %d, got w1=%+v w4=%+v", w1.PID, w1, w4)
	}

	// Turn 5: next turn on the new model reuses the same resident PID.
	_, w5 := send("[wire] turn 5", nil)
	if w5.Native != w1.Native || w5.PID != w4.PID || w5.Model != "claude-review" || w5.Effort != "high" {
		t.Fatalf("expected turn 5 to reuse PID %d, got %+v", w4.PID, w5)
	}

	// Turn 6: updating agent instructions invalidates fingerprint and restarts cleanly.
	agent.Profile.Instructions = "Updated instructions"
	f.request("PUT", "/agents/"+agent.ID, agent, 200, &agent)
	_, w6 := send("[wire] turn 6", nil)
	if w6.Native != w1.Native || w6.PID == w5.PID || w6.Instructions != "Updated instructions" {
		t.Fatalf("expected instruction update to restart Claude, got w5=%+v w6=%+v", w5, w6)
	}

	// Turn 7: switching the session to Codex evicts the idle Claude process for this session.
	var handoff model.Run
	f.request("POST", "/messages", model.SendInput{
		CommandID: app.ID(), ChatID: chat.ID, Operation: "main", Text: "[wire] handoff to codex",
		Selection: &model.Selection{Provider: "codex"},
	}, 200, &handoff)
	handoff = f.wait(handoff.ID, "completed")
	if !strings.Contains(handoff.Items[0].Text, "handoff to codex") {
		t.Fatalf("codex handoff failed after resident claude session: %+v", handoff.Items)
	}
}

func TestClaudeResidentReusesAcrossBundledSkillsAndAttachments(t *testing.T) {
	type wire struct {
		Native string
		PID    int
		Input  string
	}
	readWire := func(t *testing.T, run model.Run) wire {
		t.Helper()
		var got wire
		if len(run.Items) != 1 || json.Unmarshal([]byte(strings.TrimPrefix(run.Items[0].Text, "wire:")), &got) != nil {
			t.Fatalf("unexpected wire receipt: %+v", run.Items)
		}
		return got
	}

	f := newFixture(t)
	skillDir := filepath.Join(t.TempDir(), "custom-skill")
	if err := os.MkdirAll(skillDir, 0700); err != nil {
		t.Fatal(err)
	}
	skillFile := filepath.Join(skillDir, model.SkillEntry)
	if err := os.WriteFile(skillFile, []byte("---\nname: custom-skill\ndescription: v1\n---\n# v1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	agent := f.agent("claude")
	agent.Profile.Skills = []string{skillDir}
	f.request("PUT", "/agents/"+agent.ID, agent, 200, &agent)
	chat := f.chat(agent)

	send := func(text string, attachmentIDs []string) wire {
		t.Helper()
		var run model.Run
		f.request("POST", "/messages", model.SendInput{
			CommandID: app.ID(), ChatID: chat.ID, Operation: "main", Text: text, AttachmentIDs: attachmentIDs,
		}, 200, &run)
		run = f.wait(run.ID, "completed")
		return readWire(t, run)
	}

	w1 := send("[wire] turn 1 with bundled skill", nil)
	w2 := send("[wire] turn 2 unchanged bundled skill", nil)
	if w1.PID == 0 || w2.PID != w1.PID || w2.Native != w1.Native {
		t.Fatalf("expected resident Claude reuse with unchanged bundled skill, got w1=%+v w2=%+v", w1, w2)
	}

	// Sending an attachment and returning to plain text must keep --add-dir stable and reuse PID.
	note := f.upload(chat.ID, "notes.txt", []byte("attached content"))
	w3 := send("[wire] turn 3 with attachment", []string{note.ID})
	w4 := send("[wire] turn 4 after attachment", nil)
	if w3.PID != w1.PID || w4.PID != w1.PID {
		t.Fatalf("expected resident Claude reuse across attachments, got w1=%d w3=%d w4=%d", w1.PID, w3.PID, w4.PID)
	}
	if !strings.Contains(w3.Input, filepath.Join("attachments", note.ID, "notes.txt")) {
		t.Fatalf("expected staged session attachment path in prompt, got %q", w3.Input)
	}

	// Modifying the bundled skill file must invalidate the fingerprint and restart Claude.
	if err := os.WriteFile(skillFile, []byte("---\nname: custom-skill\ndescription: v2 updated\n---\n# v2\n"), 0600); err != nil {
		t.Fatal(err)
	}
	w5 := send("[wire] turn 5 after editing skill", nil)
	if w5.Native != w1.Native || w5.PID == w1.PID {
		t.Fatalf("expected edited bundled skill to restart Claude with --resume, got w1=%+v w5=%+v", w1, w5)
	}
}

func TestClaudeEntrypointRespectsSettingsOverride(t *testing.T) {
	f := newFixture(t)
	configDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(configDir, "settings.json"), []byte(`{"env":{"CLAUDE_CODE_ENTRYPOINT":"custom-lever"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	config := model.Provider{
		Type:           "claude",
		PluginID:       "lever.claude",
		ContributionID: "claude",
		Name:           "Custom entrypoint",
		Enabled:        true,
		ConfigDir:      configDir,
	}
	f.request("POST", "/providers", config, 200, &config)
	chat := f.chat(f.agent(config.ID))
	run := f.wait(f.send(chat.ID, "main", "", "[wire] entrypoint check").ID, "completed")
	var got struct {
		Entrypoint string
	}
	if len(run.Items) != 1 || json.Unmarshal([]byte(strings.TrimPrefix(run.Items[0].Text, "wire:")), &got) != nil {
		t.Fatalf("unexpected wire output: %+v", run.Items)
	}
	if got.Entrypoint != "custom-lever" {
		t.Fatalf("got entrypoint %q, want %q", got.Entrypoint, "custom-lever")
	}
}

func TestClaudePoolEnforcesCapCompactionMCPAndTargetedEviction(t *testing.T) {
	t.Setenv("LEVER_CLAUDE_MAX_IDLE", "2")

	dir := t.TempDir()
	hostsDir := filepath.Join(dir, "runtime-hosts")
	if err := os.MkdirAll(hostsDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hostsDir, "session-legacy.lock"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	a, err := app.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(hostsDir); !os.IsNotExist(err) {
		a.Close()
		t.Fatalf("expected legacy runtime-hosts directory to be removed on Open, got err=%v", err)
	}
	a.Close()

	f := newFixture(t)

	type wire struct {
		Native string
		PID    int
	}
	readWire := func(t *testing.T, run model.Run) wire {
		t.Helper()
		var got wire
		if len(run.Items) != 1 || json.Unmarshal([]byte(strings.TrimPrefix(run.Items[0].Text, "wire:")), &got) != nil {
			t.Fatalf("unexpected wire receipt: %+v", run.Items)
		}
		return got
	}
	sendWire := func(chatID, text string) wire {
		t.Helper()
		return readWire(t, f.wait(f.send(chatID, "main", "", text).ID, "completed"))
	}

	// Enable beforeCacheExpires idle compaction on primary Claude provider.
	primary := model.Provider{
		Type:           "claude",
		PluginID:       "lever.claude",
		ContributionID: "claude",
		Name:           "Claude Primary",
		Enabled:        true,
		IdleCompaction: "beforeCacheExpires",
	}
	f.request("POST", "/providers", primary, 200, &primary)
	agentA := f.agent(primary.ID)
	chat1 := f.chat(agentA)
	_ = f.wait(f.send(chat1.ID, "topic", "", "Topic for MCP check").ID, "completed")

	// 1. /compact and loopback MCP relay calls must keep the exact same resident PID.
	w1 := sendWire(chat1.ID, "[wire] before compact")
	f.wait(f.send(chat1.ID, "main", "", "/compact").ID, "completed")
	mcpRun := f.wait(f.send(chat1.ID, "main", "", `[chat-context] [{"name":"find_chat_context","arguments":{}}]`).ID, "completed")
	if len(mcpRun.Items) == 0 || !strings.HasPrefix(mcpRun.Items[0].Text, "context:") {
		t.Fatalf("expected MCP call over loopback relay to succeed, got %+v", mcpRun.Items)
	}
	w1After := sendWire(chat1.ID, "[wire] after compact and MCP")
	if w1After.PID != w1.PID || w1After.Native != w1.Native {
		t.Fatalf("expected /compact + MCP turns to keep resident PID %d, got %+v", w1.PID, w1After)
	}

	// 2. Global claudeMaxIdle=2 across independent sessions in-process.
	chat2 := f.chat(agentA)
	chat3 := f.chat(agentA)
	w2 := sendWire(chat2.ID, "[wire] session 2")
	w3 := sendWire(chat3.ID, "[wire] session 3 evicts session 1")
	if w2.PID == w1.PID || w3.PID == w2.PID {
		t.Fatalf("distinct sessions must own distinct Claude processes: w1=%d w2=%d w3=%d", w1.PID, w2.PID, w3.PID)
	}
	// Session 2 and 3 remain warm; session 1 (oldest) was evicted by the shared pool.
	w2Reuse := sendWire(chat2.ID, "[wire] session 2 still warm")
	if w2Reuse.PID != w2.PID {
		t.Fatalf("expected session 2 to stay warm (PID %d), got %d", w2.PID, w2Reuse.PID)
	}
	w1Evicted := sendWire(chat1.ID, "[wire] session 1 restarted after LRU eviction")
	if w1Evicted.PID == w1.PID || w1Evicted.Native != w1.Native {
		t.Fatalf("expected session 1 to restart on new PID after global LRU cap, got old=%d new=%+v", w1.PID, w1Evicted)
	}
	// Pool now holds [chat2, chat1]; refresh chat3 so pool holds [chat1, chat3].
	w3Warm := sendWire(chat3.ID, "[wire] session 3 warm")

	// 3. Updating another Claude provider's Env evicts only that provider, keeping chat3 warm.
	secondary := model.Provider{
		Type:           "claude",
		PluginID:       "lever.claude",
		ContributionID: "claude",
		Name:           "Claude Secondary",
		Enabled:        true,
	}
	f.request("POST", "/providers", secondary, 200, &secondary)
	chatSecondary := f.chat(f.agent(secondary.ID))
	wSec1 := sendWire(chatSecondary.ID, "[wire] secondary turn 1")
	// Pool (cap=2) now holds [chat3, chatSecondary]. Mutate secondary's Env:
	secondary.Env = map[string]string{"LEVER_TEST_PROXY": "http://127.0.0.1:9999"}
	f.request("POST", "/providers", secondary, 200, &secondary)

	w3StillWarm := sendWire(chat3.ID, "[wire] primary session 3 unaffected by secondary env edit")
	if w3StillWarm.PID != w3Warm.PID {
		t.Fatalf("targeted provider eviction killed unrelated primary resident PID %d -> %d", w3Warm.PID, w3StillWarm.PID)
	}
	wSec2 := sendWire(chatSecondary.ID, "[wire] secondary turn 2 after env edit")
	if wSec2.PID == wSec1.PID {
		t.Fatalf("expected secondary provider resident PID %d to be evicted after env edit", wSec1.PID)
	}
}

func TestClaudeProtocolEnhancements(t *testing.T) {
	f := newFixture(t)
	chat := f.chat(f.agent("claude"))

	// 1. Unknown control_request replies with subtype=error without aborting the turn.
	unk := f.wait(f.send(chat.ID, "main", "", "[claude-unknown-control]").ID, "completed")
	if !strings.Contains(runTextOutput(unk), "unknown control subtype=error") {
		t.Fatalf("expected graceful control error response, got %+v", unk.Items)
	}

	// 2. Async subagent completes after parent result with SubagentHandback + wake turn.
	asyncRun := f.wait(f.send(chat.ID, "main", "", "[claude-async-subagent]").ID, "completed")
	var sawHandback, sawWake bool
	for _, item := range asyncRun.Items {
		if item.Kind == "subagent" && item.Status == "completed" && strings.Contains(item.Text, "Detailed handback report.") {
			sawHandback = true
		}
		if item.Kind == "text" && strings.Contains(item.Text, "Audit complete from wake turn.") {
			sawWake = true
		}
	}
	if !sawHandback || !sawWake {
		t.Fatalf("async subagent hold/handback failed: handback=%t wake=%t items=%+v", sawHandback, sawWake, asyncRun.Items)
	}

	// 3. permission_suggestions expose session grant option and strip VT escapes from reason.
	sug := f.send(chat.ID, "main", "", "[claude-suggestions]")
	f.wait(sug.ID, "waiting_user")
	sugReq := f.pendingRequestForRun(sug.ID)
	if len(sugReq.Options) != 3 || strings.Contains(sugReq.Detail, "\x1b[") || !strings.Contains(sugReq.Detail, "Needs confirmation") || !strings.Contains(sugReq.Detail, "/etc/hosts") {
		t.Fatalf("unexpected suggestions request: %+v", sugReq)
	}
	f.request("POST", "/requests/"+sugReq.ID+"/answer", model.Answer{Allow: true, OptionID: "allow_session", Answers: map[string][]string{}}, 200, nil)
	sugDone := f.wait(sug.ID, "completed")
	sugOut := runTextOutput(sugDone)
	if !strings.Contains(sugOut, `"updatedPermissions"`) || !strings.Contains(sugOut, `"destination":"session"`) || !strings.Contains(sugOut, `"user_permanent"`) {
		t.Fatalf("expected session updatedPermissions in response, got %s", sugOut)
	}

	// 4. ExitPlanMode emits plan item and supports both revision feedback and mode-exit approval.
	planRev := f.send(chat.ID, "main", "", "[claude-exit-plan]")
	f.wait(planRev.ID, "waiting_user")
	planReq := f.pendingRequestForRun(planRev.ID)
	if planReq.Kind != "question" || planReq.Title != "Review plan" {
		t.Fatalf("unexpected ExitPlanMode request: %+v", planReq)
	}
	f.request("POST", "/requests/"+planReq.ID+"/answer", model.Answer{Allow: true, Answers: map[string][]string{"plan": {"Add edge case tests"}}}, 200, nil)
	planRevDone := f.wait(planRev.ID, "completed")
	if !strings.Contains(runTextOutput(planRevDone), `"behavior":"deny"`) || !strings.Contains(runTextOutput(planRevDone), "Add edge case tests") {
		t.Fatalf("expected plan feedback deny, got %s", runTextOutput(planRevDone))
	}
	planOK := f.send(chat.ID, "main", "", "[claude-exit-plan]")
	f.wait(planOK.ID, "waiting_user")
	planOKReq := f.pendingRequestForRun(planOK.ID)
	f.request("POST", "/requests/"+planOKReq.ID+"/answer", model.Answer{Allow: true, Answers: map[string][]string{"plan": {"accept_edits"}}}, 200, nil)
	planOKDone := f.wait(planOK.ID, "completed")
	if !strings.Contains(runTextOutput(planOKDone), `"behavior":"allow"`) || !strings.Contains(runTextOutput(planOKDone), `"mode":"acceptEdits"`) {
		t.Fatalf("expected setMode acceptEdits on plan approval, got %s", runTextOutput(planOKDone))
	}
	hasPlanItem := false
	for _, item := range planOKDone.Items {
		if item.Kind == "plan" && strings.Contains(item.Text, "Edit main.go") {
			hasPlanItem = true
		}
	}
	if !hasPlanItem {
		t.Fatalf("expected plan timeline item, got %+v", planOKDone.Items)
	}

	// 5. Rich tools: ToolAction, ExitCode, structuredPatch diff, server_tool_use, TodoWrite plan, status/retry.
	rich := f.wait(f.send(chat.ID, "main", "", "[claude-rich-tools]").ID, "completed")
	var sawBash, sawEdit, sawWeb, sawTodo, sawCompact, sawRetry bool
	for _, item := range rich.Items {
		switch {
		case item.Kind == "tool" && item.ToolAction == model.ToolActionCommand && item.Title == "grep foo bar.go" && item.ExitCode != nil && *item.ExitCode == 1:
			sawBash = true
		case item.Kind == "tool" && item.ToolAction == model.ToolActionEdit && item.Title == "bar.go" && strings.Contains(item.Text, "@@ -1,1 +1,1 @@") && strings.Contains(item.Text, "+new"):
			sawEdit = true
		case item.Kind == "tool" && item.ToolAction == model.ToolActionSearch && item.Title == "claude code" && item.Status == "completed" && strings.Contains(item.Text, "search result ok"):
			sawWeb = true
		case item.Kind == "plan" && strings.Contains(item.Text, "[x] Step A") && strings.Contains(item.Text, "[~] Step B"):
			sawTodo = true
		case item.Kind == "tool" && item.Title == "Compacting conversation" && item.Status == "completed":
			sawCompact = true
		case item.Kind == "tool" && strings.HasPrefix(item.Title, "Retrying API request") && item.Status == "completed":
			sawRetry = true
		}
	}
	if !sawBash || !sawEdit || !sawWeb || !sawTodo || !sawCompact || !sawRetry {
		t.Fatalf("missing rich tool items: bash=%t edit=%t web=%t todo=%t compact=%t retry=%t items=%+v", sawBash, sawEdit, sawWeb, sawTodo, sawCompact, sawRetry, rich.Items)
	}

	// 6. /clear rebinds session native ID instead of failing with mismatched session error.
	cleared := f.wait(f.send(chat.ID, "main", "", "/clear").ID, "completed")
	if !strings.Contains(runTextOutput(cleared), "Cleared to ") {
		t.Fatalf("expected /clear to succeed, got %+v", cleared.Items)
	}

	// 7. When set_model fails, resident cleanly falls back to restarting with --resume.
	t.Setenv("LEVER_FIXTURE_REJECT_SET_MODEL", "1")
	fbChat := f.chat(f.agent("claude"))
	var r1, r2 model.Run
	f.request("POST", "/messages", model.SendInput{CommandID: app.ID(), ChatID: fbChat.ID, Operation: "main", Text: "[wire] first"}, 200, &r1)
	r1 = f.wait(r1.ID, "completed")
	f.request("POST", "/messages", model.SendInput{CommandID: app.ID(), ChatID: fbChat.ID, Operation: "main", Text: "[wire] second", Selection: &model.Selection{Provider: "claude", Model: "claude-review"}}, 200, &r2)
	r2 = f.wait(r2.ID, "completed")
	var w1, w2 struct {
		Native string
		PID    int
		Model  string
	}
	_ = json.Unmarshal([]byte(strings.TrimPrefix(r1.Items[0].Text, "wire:")), &w1)
	_ = json.Unmarshal([]byte(strings.TrimPrefix(r2.Items[0].Text, "wire:")), &w2)
	if w1.Native == "" || w2.Native != w1.Native || w2.PID == w1.PID || w2.Model != "claude-review" {
		t.Fatalf("expected set_model rejection to restart cleanly, w1=%+v w2=%+v", w1, w2)
	}
}

func TestClaudeExitPlanModeNoTimeoutSyncAndReadOnlyLock(t *testing.T) {
	f := newFixture(t)
	agent := f.agent("claude")
	chat := f.chat(agent)

	// Configure an aggressive 1s question timeout to verify ExitPlanMode never auto-escalates.
	f.request("PUT", "/settings/questions", model.QuestionSettings{TimeoutSeconds: 1}, 200, nil)

	// 1. Start a Claude plan turn and trigger ExitPlanMode.
	var first model.Run
	f.request("POST", "/messages", model.SendInput{
		CommandID: app.ID(),
		ChatID:    chat.ID,
		Operation: "main",
		Text:      "[wire] enter plan",
		Selection: &model.Selection{Provider: "claude", Permission: "plan"},
	}, 200, &first)
	first = f.wait(first.ID, "completed")
	var wFirst struct {
		PID        int
		Permission string
	}
	if err := json.Unmarshal([]byte(strings.TrimPrefix(first.Items[0].Text, "wire:")), &wFirst); err != nil {
		t.Fatalf("decode first wire: %v (%+v)", err, first.Items)
	}
	if wFirst.Permission != "plan" {
		t.Fatalf("expected initial permission plan, got %+v", wFirst)
	}

	var planRun model.Run
	f.request("POST", "/messages", model.SendInput{
		CommandID: app.ID(),
		ChatID:    chat.ID,
		Operation: "main",
		Text:      "[claude-exit-plan]",
		Selection: &model.Selection{Provider: "claude", Permission: "plan"},
	}, 200, &planRun)
	f.wait(planRun.ID, "waiting_user")
	planReq := f.pendingRequestForRun(planRun.ID)
	if !planReq.NoTimeout || planReq.ExpiresAt != "" {
		t.Fatalf("ExitPlanMode must never arm an auto-proceed timeout: %+v", planReq)
	}
	for _, opt := range planReq.Questions[0].Options {
		if opt.Recommended {
			t.Fatalf("ExitPlanMode option %q must not be marked Recommended: %+v", opt.ID, opt)
		}
	}

	// Wait past the 1s question timeout and verify the plan gate stays pending without auto-approving.
	time.Sleep(1300 * time.Millisecond)
	var stillWaiting model.Run
	f.request("GET", "/runs/"+planRun.ID, nil, 200, &stillWaiting)
	if stillWaiting.Status != "waiting_user" {
		t.Fatalf("expected ExitPlanMode run to remain waiting_user past question timeout, got %s", stillWaiting.Status)
	}
	if pendingAgain := f.pendingRequestForRun(planRun.ID); pendingAgain.ID != planReq.ID || pendingAgain.Status != "pending" {
		t.Fatalf("expected ExitPlanMode request to stay pending, got %+v", pendingAgain)
	}

	// 2. Explicit user approval switches mode and syncs Run, Session, and subsequent resident turns.
	f.request("POST", "/requests/"+planReq.ID+"/answer", model.Answer{
		Allow:   true,
		Answers: map[string][]string{"plan": {"accept_edits"}},
	}, 200, nil)
	planDone := f.wait(planRun.ID, "completed")
	if planDone.Selection.Permission != "accept_edits" {
		t.Fatalf("expected run.Selection.Permission synced to accept_edits, got %q", planDone.Selection.Permission)
	}
	var chatView model.ChatView
	f.request("GET", "/chats/"+chat.ID, nil, 200, &chatView)
	sessionSynced := false
	for _, s := range chatView.Sessions {
		if s.ID == planDone.SessionID {
			if s.Selection.Permission != "accept_edits" {
				t.Fatalf("expected session permission synced to accept_edits, got %q", s.Selection.Permission)
			}
			sessionSynced = true
		}
	}
	if !sessionSynced {
		t.Fatalf("expected session %s in chat view: %+v", planDone.SessionID, chatView.Sessions)
	}

	// Next turn without explicit selection reuses the same resident PID and keeps acceptEdits.
	next := f.wait(f.send(chat.ID, "main", "", "[wire] after approve").ID, "completed")
	var wNext struct {
		PID        int
		Permission string
	}
	if err := json.Unmarshal([]byte(strings.TrimPrefix(next.Items[0].Text, "wire:")), &wNext); err != nil {
		t.Fatalf("decode next wire: %v (%+v)", err, next.Items)
	}
	if wNext.PID != wFirst.PID || wNext.Permission != "acceptEdits" {
		t.Fatalf("expected reused PID %d with persisted acceptEdits, got %+v", wFirst.PID, wNext)
	}

	// 3. Read-only locked dispatch passes --disallowedTools, hard-denies ExitPlanMode while preserving plan item,
	// and blocks mid-run permission escalation.
	var wireIssue model.Issue
	f.request("POST", "/tasks/issues", model.IssueCreate{Title: "[wire] readonly tools"}, 200, &wireIssue)
	var wireDispatch model.IssueDispatchResult
	f.request("POST", "/tasks/issues/"+wireIssue.ID+"/dispatch", model.IssueDispatchInput{
		AgentID:   agent.ID,
		CommandID: app.ID(),
		ReadOnly:  true,
	}, 200, &wireDispatch)
	wireDone := f.wait(wireDispatch.Run.ID, "completed")
	if !wireDone.DisableWriteTools || wireDone.MaxPermissionMode != "read_only" || wireDone.Selection.Permission != "plan" {
		t.Fatalf("unexpected read-only run metadata: disable=%v max=%q perm=%q", wireDone.DisableWriteTools, wireDone.MaxPermissionMode, wireDone.Selection.Permission)
	}
	var wRO struct {
		Permission      string
		DisallowedTools []string
	}
	if err := json.Unmarshal([]byte(strings.TrimPrefix(wireDone.Items[0].Text, "wire:")), &wRO); err != nil {
		t.Fatalf("decode readonly wire: %v (%+v)", err, wireDone.Items)
	}
	for _, tool := range []string{"Edit", "Write", "MultiEdit", "NotebookEdit", "ExitPlanMode"} {
		if !slices.Contains(wRO.DisallowedTools, tool) {
			t.Fatalf("expected --disallowedTools to contain %q, got %v", tool, wRO.DisallowedTools)
		}
	}

	var exitIssue model.Issue
	f.request("POST", "/tasks/issues", model.IssueCreate{Title: "[claude-exit-plan]"}, 200, &exitIssue)
	var exitDispatch model.IssueDispatchResult
	f.request("POST", "/tasks/issues/"+exitIssue.ID+"/dispatch", model.IssueDispatchInput{
		AgentID:   agent.ID,
		CommandID: app.ID(),
		ReadOnly:  true,
	}, 200, &exitDispatch)
	exitDone := f.wait(exitDispatch.Run.ID, "completed")
	if exitDone.Selection.Permission != "plan" {
		t.Fatalf("read-only run permission mutated to %q", exitDone.Selection.Permission)
	}
	exitOut := runTextOutput(exitDone)
	if !strings.Contains(exitOut, `"behavior":"deny"`) || !strings.Contains(exitOut, "locked to read-only") {
		t.Fatalf("expected read-only ExitPlanMode to be denied automatically, got %s", exitOut)
	}
	hasPlan := false
	for _, item := range exitDone.Items {
		if item.Kind == "plan" && strings.Contains(item.Text, "Edit main.go") {
			hasPlan = true
		}
	}
	if !hasPlan {
		t.Fatalf("expected plan timeline item preserved even when ExitPlanMode is denied: %+v", exitDone.Items)
	}

	var pausableIssue model.Issue
	f.request("POST", "/tasks/issues", model.IssueCreate{Title: "[pausable] readonly live"}, 200, &pausableIssue)
	var pausableDispatch model.IssueDispatchResult
	f.request("POST", "/tasks/issues/"+pausableIssue.ID+"/dispatch", model.IssueDispatchInput{
		AgentID:   agent.ID,
		CommandID: app.ID(),
		ReadOnly:  true,
	}, 200, &pausableDispatch)
	pausableID := pausableDispatch.Run.ID
	deadline := time.Now().Add(10 * time.Second)
	for {
		var live model.Run
		f.request("GET", "/runs/"+pausableID, nil, 200, &live)
		if live.Status == "running" && len(live.Items) > 0 {
			if live.PermissionMutable {
				t.Fatalf("read-only locked run must not advertise PermissionMutable=true: %+v", live)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for read-only pausable run: %+v", live)
		}
		time.Sleep(25 * time.Millisecond)
	}
	f.request("POST", "/runs/"+pausableID+"/permission", map[string]string{"permission": "accept_edits"}, 409, nil)
	f.request("POST", "/runs/"+pausableID+"/stop", nil, 200, nil)
	f.wait(pausableID, "interrupted")

	// 4. Claude AI Triage (untrusted task text + DisableWriteTools=true) cannot escape via ExitPlanMode.
	var triageSnap model.TaskTriageSnapshot
	f.request("POST", "/tasks/triage", model.TaskTriageInput{
		CommandID: app.ID(),
		AgentID:   agent.ID,
		Language:  "en-US",
		Tasks: []model.TaskTriageTarget{
			{ID: exitIssue.ID, TaskLocation: model.TaskLocation{Record: model.TaskRecordWorkItem}},
		},
	}, 200, &triageSnap)
	triageDone := f.wait(triageSnap.RunID, "completed")
	if !triageDone.DisableWriteTools || triageDone.Selection.Permission != "plan" {
		t.Fatalf("expected Claude AI triage run to stay read-only plan, got disable=%v perm=%q", triageDone.DisableWriteTools, triageDone.Selection.Permission)
	}
	if out := runTextOutput(triageDone); !strings.Contains(out, `"behavior":"deny"`) || !strings.Contains(out, "locked to read-only") {
		t.Fatalf("expected Claude AI triage ExitPlanMode attempt to be denied automatically, got %s", out)
	}
}
