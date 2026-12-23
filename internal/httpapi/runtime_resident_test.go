package httpapi_test

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"lever/internal/app"
	"lever/internal/model"
	"lever/internal/provider"
)

func TestCodexAndAntigravityResidentReuseSwitchAndReplaceRun(t *testing.T) {
	type wire struct {
		Native string `json:"native"`
		PID    int    `json:"pid"`
	}
	readWire := func(t *testing.T, run model.Run) wire {
		t.Helper()
		var got wire
		if len(run.Items) != 1 || json.Unmarshal([]byte(strings.TrimPrefix(run.Items[0].Text, "wire:")), &got) != nil {
			t.Fatalf("unexpected wire receipt: %+v", run.Items)
		}
		return got
	}
	readACP := func(t *testing.T, run model.Run) (string, int) {
		t.Helper()
		r := acpReceipt(t, run)
		native, _ := r["native"].(string)
		pidFloat, _ := r["pid"].(float64)
		return native, int(pidFloat)
	}

	f := newFixture(t)
	codexAgent := f.agent("codex")
	chat := f.chat(codexAgent)

	sendCodex := func(text string, sel *model.Selection, replaceID string) (model.Run, wire) {
		t.Helper()
		var run model.Run
		f.request("POST", "/messages", model.SendInput{
			CommandID: app.ID(), ChatID: chat.ID, Operation: "main", Text: text, Selection: sel, ReplaceRunID: replaceID,
		}, 200, &run)
		run = f.wait(run.ID, "completed")
		return run, readWire(t, run)
	}

	// Codex turn 1 -> turn 2 must reuse the same resident PID instead of self-evicting.
	r1, w1 := sendCodex("[wire] codex 1", nil, "")
	if w1.Native == "" || w1.PID == 0 {
		t.Fatalf("unexpected codex turn 1 wire: %+v", w1)
	}
	if !provider.HasResidentSession(f.a.Store.Dir, r1.SessionID, "codex") {
		t.Fatal("expected parked codex resident after turn 1")
	}
	r2, w2 := sendCodex("[wire] codex 2", nil, "")
	if w2.Native != w1.Native || w2.PID != w1.PID {
		t.Fatalf("expected codex turn 2 to reuse PID %d (%s), got %+v", w1.PID, w1.Native, w2)
	}

	// Editing a sent message (ReplaceRunID clears NativeID) must start a fresh native thread, not rebind old resident.
	_, wReplaced := sendCodex("[wire] codex replaced", nil, r2.ID)
	if wReplaced.Native == "" || wReplaced.Native == w1.Native || wReplaced.PID == w1.PID {
		t.Fatalf("expected ReplaceRunID to open a fresh codex thread and process, old=%+v new=%+v", w1, wReplaced)
	}

	// Switching from Codex to Claude must immediately replace the parked Codex resident with Claude.
	_, wClaude := sendCodex("[wire] switch to claude", &model.Selection{Provider: "claude"}, "")
	if wClaude.PID == 0 || provider.HasResidentSession(f.a.Store.Dir, r1.SessionID, "codex") {
		t.Fatal("expected codex resident to be evicted when switching session to claude")
	}
	if !provider.HasResidentSession(f.a.Store.Dir, r1.SessionID, "claude") {
		t.Fatal("expected claude resident after switching to claude")
	}

	// Switching from Claude to unpooled Pi must evict the parked Claude resident.
	var piRun model.Run
	f.request("POST", "/messages", model.SendInput{
		CommandID: app.ID(), ChatID: chat.ID, Operation: "main", Text: "switch to pi",
		Selection: &model.Selection{Provider: "pi"},
	}, 200, &piRun)
	f.wait(piRun.ID, "completed")
	if provider.HasResidentSession(f.a.Store.Dir, r1.SessionID, "") {
		t.Fatal("expected parked resident to be evicted when switching to unpooled pi")
	}

	// Antigravity turn 1 -> turn 2 must reuse resident PID; ReplaceRunID must start a fresh native session.
	t.Setenv("ANTIGRAVITY_CLI_CONFIG_DIR", t.TempDir())
	t.Setenv("GEMINI_HOME", t.TempDir())
	t.Setenv("GEMINI_API_KEY", "")
	agyAgent := f.acpAgent(model.Provider{ID: "antigravity", Name: "Antigravity"})
	agyChat := f.chat(agyAgent)

	a1 := f.wait(f.send(agyChat.ID, "main", "", "agy turn 1").ID, "completed")
	n1, p1 := readACP(t, a1)
	if n1 == "" || p1 == 0 || !provider.HasResidentSession(f.a.Store.Dir, a1.SessionID, "antigravity") {
		t.Fatalf("expected parked antigravity resident after turn 1, native=%q pid=%d", n1, p1)
	}
	a2 := f.wait(f.send(agyChat.ID, "main", "", "agy turn 2").ID, "completed")
	n2, p2 := readACP(t, a2)
	if n2 != n1 || p2 != p1 {
		t.Fatalf("expected antigravity turn 2 to reuse PID %d (%s), got PID %d (%s)", p1, n1, p2, n2)
	}

	// Metadata-only rename must keep the warm resident; profile change must evict it.
	agyAgent.Name = "Antigravity Renamed"
	f.request("PUT", "/agents/"+agyAgent.ID, agyAgent, 200, &agyAgent)
	if !provider.HasResidentSession(f.a.Store.Dir, a1.SessionID, "antigravity") {
		t.Fatal("expected agent rename without profile changes to keep warm resident")
	}
	agyAgent.Profile.Instructions = "Changed instructions"
	f.request("PUT", "/agents/"+agyAgent.ID, agyAgent, 200, &agyAgent)
	if provider.HasResidentSession(f.a.Store.Dir, a1.SessionID, "") {
		t.Fatal("expected agent profile edit to evict idle resident")
	}

	// ReplaceRunID on Antigravity clears NativeID and must not rebind old resident.
	a3 := f.wait(f.send(agyChat.ID, "main", "", "agy turn 3").ID, "completed")
	n3, p3 := readACP(t, a3)
	var aReplaced model.Run
	f.request("POST", "/messages", model.SendInput{
		CommandID: app.ID(), ChatID: agyChat.ID, Operation: "main", Text: "agy replaced", ReplaceRunID: a3.ID,
	}, 200, &aReplaced)
	aReplaced = f.wait(aReplaced.ID, "completed")
	nRep, pRep := readACP(t, aReplaced)
	if nRep == "" || nRep == n3 || pRep == p3 {
		t.Fatalf("expected ReplaceRunID to open a fresh antigravity session, old=(%s,%d) new=(%s,%d)", n3, p3, nRep, pRep)
	}

	// Updating global delegation settings must evict idle residents.
	var delSettings model.DelegationSettings
	f.request("GET", "/settings/delegation", nil, 200, &delSettings)
	delSettings.WaitMode = model.DelegationWaitModeAuto
	f.request("PUT", "/settings/delegation", delSettings, 200, &delSettings)
	if provider.HasResidentSession(f.a.Store.Dir, a1.SessionID, "") {
		t.Fatal("expected SaveDelegationSettings to evict idle resident")
	}
}

func TestClaudeQuietRunKeepsWarmResidentAndBuiltinSkills(t *testing.T) {
	type wire struct {
		Native string `json:"native"`
		PID    int    `json:"pid"`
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

	r1 := f.wait(f.send(chat.ID, "main", "", "[wire] interactive 1").ID, "completed")
	w1 := readWire(t, r1)
	builtinSkillPath := filepath.Join(f.a.Store.Dir, "sessions", r1.SessionID, "skills", "lever-topics", model.SkillEntry)
	if _, err := os.Stat(builtinSkillPath); err != nil {
		t.Fatalf("expected builtin lever-topics skill bundled on interactive session: %v", err)
	}

	// Trigger a quiet run (same run.Quiet=true path as beforeCacheExpires /compact) in the same main session.
	plan := f.createAutomation(model.AutomationInput{
		Name:        "Quiet maintenance",
		Prompt:      "[wire] quiet maintenance",
		Quiet:       true,
		Trigger:     model.AutomationTrigger{Kind: "event", BatchSize: 1},
		Destination: model.AutomationDestination{ChatID: chat.ID, SessionID: r1.SessionID, Mode: "session"},
	})
	f.postAutomationEvent(plan, plan.EventToken, "quiet-1", "{}", http.StatusOK)
	history := f.waitAutomationRuns(plan.ID, 1)
	rq := f.wait(history[0].Execution.RunID, "completed")
	if !rq.Quiet {
		t.Fatalf("expected quiet automation run, got %+v", rq)
	}
	wq := readWire(t, rq)
	if wq.PID != w1.PID || wq.Native != w1.Native {
		t.Fatalf("quiet run cold-restarted warm Claude resident: w1=%+v wq=%+v", w1, wq)
	}
	if _, err := os.Stat(builtinSkillPath); err != nil {
		t.Fatalf("quiet run deleted bundled builtin skill: %v", err)
	}

	r2 := f.wait(f.send(chat.ID, "main", "", "[wire] interactive 2").ID, "completed")
	w2 := readWire(t, r2)
	if w2.PID != w1.PID || w2.Native != w1.Native {
		t.Fatalf("follow-up interactive turn cold-restarted warm Claude resident: w1=%+v w2=%+v", w1, w2)
	}
}

func TestAntigravitySkillRefDeterministicAndReusesResident(t *testing.T) {
	t.Setenv("ANTIGRAVITY_CLI_CONFIG_DIR", t.TempDir())
	t.Setenv("GEMINI_HOME", t.TempDir())
	t.Setenv("GEMINI_API_KEY", "")

	f := newFixture(t)
	skillDir := filepath.Join(t.TempDir(), "my-skill")
	if err := os.MkdirAll(skillDir, 0700); err != nil {
		t.Fatal(err)
	}
	skillEntry := filepath.Join(skillDir, model.SkillEntry)
	if err := os.WriteFile(skillEntry, []byte("---\nname: my-skill\ndescription: v1\n---\n# v1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	var added model.Skill
	f.request("POST", "/skills", map[string]string{"directory": skillDir}, 200, &added)
	skillEntry = filepath.Join(added.Path, model.SkillEntry)

	agent := f.acpAgent(model.Provider{ID: "antigravity", Name: "Antigravity"})
	agent.Profile.Skills = []string{added.Path}
	f.request("PUT", "/agents/"+agent.ID, agent, 200, &agent)
	chat := f.chat(agent)
	ref := []model.Reference{{Kind: "skill", Name: "my-skill", Path: skillEntry, Provider: "antigravity"}}

	send := func(text string, refs []model.Reference) (model.Run, map[string]any) {
		t.Helper()
		var run model.Run
		f.request("POST", "/messages", model.SendInput{
			CommandID: app.ID(), ChatID: chat.ID, Operation: "main", Text: text, References: refs,
		}, 200, &run)
		run = f.wait(run.ID, "completed")
		return run, acpReceipt(t, run)
	}

	r1, rec1 := send("use skill once", ref)
	pid1 := int(rec1["pid"].(float64))
	wantRefDir := filepath.Join(f.a.Store.Dir, "sessions", r1.SessionID, "skill-refs")
	if _, err := os.Stat(wantRefDir); err != nil {
		t.Fatalf("expected deterministic skill-refs directory: %v", err)
	}

	// Follow-up plain text turn keeps skill-refs mounted and reuses the same PID.
	_, rec2 := send("plain follow-up", nil)
	if pid2 := int(rec2["pid"].(float64)); pid2 != pid1 {
		t.Fatalf("expected plain follow-up after @skill to reuse PID %d, got %d", pid1, pid2)
	}

	// Repeating the unchanged @skill also reuses the same PID.
	_, rec3 := send("use skill again", ref)
	if pid3 := int(rec3["pid"].(float64)); pid3 != pid1 {
		t.Fatalf("expected unchanged @skill turn to reuse PID %d, got %d", pid1, pid3)
	}

	// Editing SKILL.md updates the staged package and restarts the resident once.
	if err := os.WriteFile(skillEntry, []byte("---\nname: my-skill\ndescription: v2\n---\n# v2\n"), 0600); err != nil {
		t.Fatal(err)
	}
	_, rec4 := send("use edited skill", ref)
	if pid4 := int(rec4["pid"].(float64)); pid4 == pid1 {
		t.Fatalf("expected edited @skill to restart antigravity resident from PID %d", pid1)
	}
}

func TestAntigravityColdStartCancellableWhenPooled(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell wrapper test is Unix-only")
	}
	fakeBin := os.Getenv("LEVER_ANTIGRAVITY_PATH")
	if fakeBin == "" {
		t.Skip("LEVER_ANTIGRAVITY_PATH not set")
	}
	wrapper := filepath.Join(t.TempDir(), "fake-agy-hold")
	script := "#!/bin/sh\nexec \"" + fakeBin + "\" \"$@\" --hold-initialize\n"
	if err := os.WriteFile(wrapper, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LEVER_ANTIGRAVITY_PATH", wrapper)
	t.Setenv("ANTIGRAVITY_CLI_CONFIG_DIR", t.TempDir())
	t.Setenv("GEMINI_HOME", t.TempDir())
	t.Setenv("GEMINI_API_KEY", "")

	f := newFixture(t)
	agent := f.acpAgent(model.Provider{ID: "antigravity", Name: "Antigravity"})
	chat := f.chat(agent)

	run := f.send(chat.ID, "main", "", "slow startup")
	// Wait until initialize is entered (fake runtime touches no file, so wait until run transitions to running).
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		var cur model.Run
		f.request("GET", "/runs/"+run.ID, nil, 200, &cur)
		if cur.Status == "running" {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond)

	startStop := time.Now()
	f.request("POST", "/runs/"+run.ID+"/stop", map[string]any{}, 200, nil)
	stopped := f.wait(run.ID, "interrupted")
	if elapsed := time.Since(startStop); elapsed > 10*time.Second {
		t.Fatalf("pooled antigravity cold-start stop took too long (%v), status=%s", elapsed, stopped.Status)
	}
}
