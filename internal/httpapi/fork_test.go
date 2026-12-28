package httpapi_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"lever/internal/app"
	"lever/internal/model"
)

func TestSessionForkNativeCodexAndInheritedRuns(t *testing.T) {
	f := newFixture(t)
	agent := f.agent("codex")
	chat := f.chat(agent)

	turn1 := f.wait(f.send(chat.ID, "main", "", "first architecture choice").ID, "completed")
	turn2 := f.wait(f.send(chat.ID, "main", "", "second experiment to discard").ID, "completed")
	if turn1.NativeTurnID == nil || *turn1.NativeTurnID == "" {
		t.Fatalf("expected turn1 to record NativeTurnID, got %+v", turn1)
	}

	// Fork from earlier historical turn1: Codex schedules native thread/fork with lastTurnId asynchronously.
	var forkA model.SessionView
	f.request("POST", "/sessions/"+turn1.SessionID+"/fork", model.ForkSessionInput{
		UpToRunID: turn1.ID,
	}, 200, &forkA)
	if forkA.Session.Kind != "topic" || forkA.Session.ChatID != chat.ID || forkA.Session.ID == turn1.SessionID {
		t.Fatalf("unexpected forked topic session: %+v", forkA.Session)
	}
	if forkA.Session.HandoffFrom == nil ||
		forkA.Session.HandoffFrom.SessionID != turn1.SessionID ||
		forkA.Session.HandoffFrom.UpToRunID != turn1.ID ||
		forkA.Session.HandoffFrom.UpToSequence != turn1.Sequence ||
		forkA.Session.HandoffFrom.Mode != "native" ||
		forkA.Session.HandoffFrom.TurnCount != 1 {
		t.Fatalf("unexpected forkA handoff metadata: %+v", forkA.Session.HandoffFrom)
	}

	// Inherited runs endpoint returns ONLY turn1 (excludes turn2).
	var inherited model.InheritedRuns
	f.request("GET", "/sessions/"+forkA.Session.ID+"/inherited-runs", nil, 200, &inherited)
	if inherited.Total != 1 || len(inherited.Runs) != 1 || inherited.Runs[0].ID != turn1.ID {
		t.Fatalf("expected inherited runs = [turn1], got %+v", inherited)
	}

	// Same turn can be forked multiple times in parallel.
	var forkB model.SessionView
	f.request("POST", "/sessions/"+turn1.SessionID+"/fork", model.ForkSessionInput{
		UpToRunID: turn1.ID,
	}, 200, &forkB)
	if forkB.Session.ID == forkA.Session.ID {
		t.Fatalf("expected second fork from same turn to create a distinct topic")
	}

	// Sending a reply in forkA awaits/reuses the native fork (no handoff JSONL needed).
	replyA := f.wait(f.send(chat.ID, "reply", forkA.Session.ID, "explore option A").ID, "completed")
	if replyA.Handoff {
		t.Fatalf("expected native-forked Codex reply not to use text handoff, got %+v", replyA)
	}
	var forkAAfter model.SessionView
	f.request("GET", "/sessions/"+forkA.Session.ID, nil, 200, &forkAAfter)
	if forkAAfter.Session.NativeID == "" || !strings.Contains(forkAAfter.Session.NativeID, *turn1.NativeTurnID) {
		t.Fatalf("expected Codex native fork to pass turn1 lastTurnId, got NativeID=%q", forkAAfter.Session.NativeID)
	}

	// Chained fork: main(turn1) -> forkA(replyA) -> forkC; inherited-runs walks both hops in order.
	var forkC model.SessionView
	f.request("POST", "/sessions/"+forkA.Session.ID+"/fork", model.ForkSessionInput{
		UpToRunID: replyA.ID,
	}, 200, &forkC)
	var inheritedC model.InheritedRuns
	f.request("GET", "/sessions/"+forkC.Session.ID+"/inherited-runs", nil, 200, &inheritedC)
	if inheritedC.Total != 2 || len(inheritedC.Runs) != 2 || inheritedC.Runs[0].ID != turn1.ID || inheritedC.Runs[1].ID != replyA.ID {
		t.Fatalf("expected chained inherited runs [turn1, replyA], got %+v", inheritedC)
	}

	// Switching provider before first turn in forkB falls back cleanly to portable handoff without leaking turn2.
	var switched model.Run
	f.request("POST", "/messages", model.SendInput{
		CommandID: app.ID(),
		ChatID:    chat.ID,
		Operation: "reply",
		SessionID: forkB.Session.ID,
		Text:      "explore option B on claude",
		Selection: &model.Selection{Provider: "claude"},
	}, 200, &switched)
	switched = f.wait(switched.ID, "completed")
	if !switched.Handoff {
		t.Fatalf("expected provider-switched fork to fall back to handoff")
	}
	historyBytes, err := os.ReadFile(filepath.Join(f.a.Store.Dir, "sessions", forkB.Session.ID, "history-"+switched.ID+".jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	history := string(historyBytes)
	if !strings.Contains(history, "first architecture choice") || strings.Contains(history, turn2.Input) {
		t.Fatalf("switched fork history violated boundary: %s", history)
	}
}

func TestSessionForkClaudeTipAndStaleTipFallback(t *testing.T) {
	f := newFixture(t)
	agent := f.agent("claude")
	chat := f.chat(agent)

	// Run first turn on Claude and seed a matching Claude transcript file on disk so forkClaude treats it as native-eligible.
	turn1 := f.wait(f.send(chat.ID, "main", "", "claude initial context").ID, "completed")
	var mainView model.SessionView
	f.request("GET", "/sessions/"+turn1.SessionID, nil, 200, &mainView)
	if mainView.Session.NativeID == "" {
		t.Fatalf("expected Claude turn1 to bind NativeID")
	}
	// Fake runtime uses "claude-<ts>" by default; replace with a UUID so findClaudeTranscriptPath matches.
	claudeUUID := app.ID()
	if _, err := f.a.Store.DB.Exec("UPDATE sessions SET data=json_set(data,'$.nativeId',?) WHERE id=?", claudeUUID, turn1.SessionID); err != nil {
		t.Fatal(err)
	}
	var providers []model.ProviderInfo
	f.request("GET", "/providers", nil, 200, &providers)
	var claudeConfigDir string
	for _, p := range providers {
		if p.ID == "claude" {
			claudeConfigDir = p.ConfigPath
			break
		}
	}
	if claudeConfigDir == "" {
		t.Fatalf("claude provider config path not found in %+v", providers)
	}
	projectDir := filepath.Join(claudeConfigDir, "projects", "test-proj")
	if err := os.MkdirAll(projectDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projectDir, claudeUUID+".jsonl"), []byte(`{"type":"user","uuid":"`+turn1.ID+`","message":{"role":"user","content":"claude initial context"}}`+"\n"), 0600); err != nil {
		t.Fatal(err)
	}

	// Fork 1: tip stays fresh -> deferred native --fork-session binds brand-new NativeID without JSONL handoff.
	var freshFork model.SessionView
	f.request("POST", "/sessions/"+turn1.SessionID+"/fork", model.ForkSessionInput{UpToRunID: turn1.ID}, 200, &freshFork)
	if freshFork.Session.HandoffFrom == nil || freshFork.Session.HandoffFrom.Mode != "native" {
		t.Fatalf("expected Claude tip fork to start in native mode, got %+v", freshFork.Session.HandoffFrom)
	}
	// Fork 2: created at tip, but parent advances before fork sends its first turn -> must safely downgrade to handoff.
	var staleFork model.SessionView
	f.request("POST", "/sessions/"+turn1.SessionID+"/fork", model.ForkSessionInput{UpToRunID: turn1.ID}, 200, &staleFork)

	freshReply := f.wait(f.send(chat.ID, "reply", freshFork.Session.ID, "fresh claude branch").ID, "completed")
	if freshReply.Handoff {
		t.Fatalf("expected fresh Claude tip fork to run natively without text handoff")
	}
	var freshAfter model.SessionView
	f.request("GET", "/sessions/"+freshFork.Session.ID, nil, 200, &freshAfter)
	if freshAfter.Session.NativeID == "" || freshAfter.Session.NativeID == claudeUUID {
		t.Fatalf("expected Claude --fork-session to bind a new NativeID, got %q", freshAfter.Session.NativeID)
	}

	// Now advance parent session so staleFork's UpToRunID is no longer tip.
	turn2 := f.wait(f.send(chat.ID, "main", "", "parent moved ahead").ID, "completed")
	staleReply := f.wait(f.send(chat.ID, "reply", staleFork.Session.ID, "stale branch reply").ID, "completed")
	if !staleReply.Handoff {
		t.Fatalf("expected stale Claude tip fork to downgrade to portable handoff")
	}
	staleHistory, err := os.ReadFile(filepath.Join(f.a.Store.Dir, "sessions", staleFork.Session.ID, "history-"+staleReply.ID+".jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(staleHistory), "claude initial context") || strings.Contains(string(staleHistory), turn2.Input) {
		t.Fatalf("stale Claude fork leaked parent's later turn: %s", string(staleHistory))
	}
}

func TestSessionForkAsyncACPReturnsImmediatelyAndAwaitsInFlightNativeFork(t *testing.T) {
	f := newFixture(t)
	cfg := f.acpProvider("slowfork", "--fork", "--fork-delay-ms=700")
	agent := f.acpAgent(cfg)
	chat := f.chat(agent)

	turn1 := f.wait(f.send(chat.ID, "main", "", "acp initial context").ID, "completed")
	var mainView model.SessionView
	f.request("GET", "/sessions/"+turn1.SessionID, nil, 200, &mainView)
	if mainView.Session.NativeID == "" {
		t.Fatalf("expected ACP turn1 to bind NativeID")
	}

	// Forking from the tip must return immediately instead of blocking on the 700ms session/fork RPC.
	start := time.Now()
	var forked model.SessionView
	f.request("POST", "/sessions/"+turn1.SessionID+"/fork", model.ForkSessionInput{
		UpToRunID: turn1.ID,
	}, 200, &forked)
	elapsed := time.Since(start)
	if elapsed >= 500*time.Millisecond {
		t.Fatalf("expected POST /fork to return immediately while native ACP fork runs in background, took %v", elapsed)
	}
	if forked.Session.HandoffFrom == nil || forked.Session.HandoffFrom.Mode != "native" {
		t.Fatalf("expected async ACP fork to start in native mode, got %+v", forked.Session.HandoffFrom)
	}

	// Sending a reply right away must await the in-flight background fork and run natively without text handoff.
	reply := f.wait(f.send(chat.ID, "reply", forked.Session.ID, "follow-up on forked acp").ID, "completed")
	if reply.Handoff {
		t.Fatalf("expected immediate reply on async ACP fork to reuse native fork without text handoff")
	}
	var forkedAfter model.SessionView
	f.request("GET", "/sessions/"+forked.Session.ID, nil, 200, &forkedAfter)
	if forkedAfter.Session.NativeID == "" || forkedAfter.Session.NativeID == mainView.Session.NativeID {
		t.Fatalf("expected distinct native ACP fork session ID, source=%q forked=%q", mainView.Session.NativeID, forkedAfter.Session.NativeID)
	}
	if !strings.HasPrefix(forkedAfter.Session.NativeID, "slowfork-fork-") {
		t.Fatalf("expected ACP session/fork ID prefix, got %q", forkedAfter.Session.NativeID)
	}
}

func TestSessionForkAsyncACPTipInvalidatedWhenParentAdvances(t *testing.T) {
	f := newFixture(t)
	cfg := f.acpProvider("racefork", "--fork", "--fork-delay-ms=900")
	agent := f.acpAgent(cfg)
	chat := f.chat(agent)

	turn1 := f.wait(f.send(chat.ID, "main", "", "acp turn one").ID, "completed")

	var forked model.SessionView
	f.request("POST", "/sessions/"+turn1.SessionID+"/fork", model.ForkSessionInput{
		UpToRunID: turn1.ID,
	}, 200, &forked)
	if forked.Session.HandoffFrom == nil || forked.Session.HandoffFrom.Mode != "native" {
		t.Fatalf("expected async ACP fork to start in native mode, got %+v", forked.Session.HandoffFrom)
	}

	// Advance parent session while the background tip-only ACP fork is still in flight.
	turn2 := f.wait(f.send(chat.ID, "main", "", "acp turn two must not leak").ID, "completed")

	// The child fork must NOT commit a potentially contaminated native session; it must downgrade cleanly to handoff.
	reply := f.wait(f.send(chat.ID, "reply", forked.Session.ID, "child reply after parent advanced").ID, "completed")
	if !reply.Handoff {
		t.Fatalf("expected invalidated tip-only ACP fork to fall back to portable handoff")
	}
	historyBytes, err := os.ReadFile(filepath.Join(f.a.Store.Dir, "sessions", forked.Session.ID, "history-"+reply.ID+".jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	history := string(historyBytes)
	if !strings.Contains(history, "acp turn one") || strings.Contains(history, turn2.Input) {
		t.Fatalf("invalidated ACP fork leaked parent's later turn: %s", history)
	}
	var forkedAfter model.SessionView
	f.request("GET", "/sessions/"+forked.Session.ID, nil, 200, &forkedAfter)
	if forkedAfter.Session.HandoffFrom == nil || forkedAfter.Session.HandoffFrom.Mode != "handoff" {
		t.Fatalf("expected invalidated fork handoff mode to downgrade to handoff, got %+v", forkedAfter.Session.HandoffFrom)
	}
}

func TestSessionForkAsyncACPUnsupportedDowngradesToHandoff(t *testing.T) {
	f := newFixture(t)
	cfg := f.acpProvider("nofork")
	agent := f.acpAgent(cfg)
	chat := f.chat(agent)

	turn1 := f.wait(f.send(chat.ID, "main", "", "acp no-fork context").ID, "completed")

	var forked model.SessionView
	f.request("POST", "/sessions/"+turn1.SessionID+"/fork", model.ForkSessionInput{
		UpToRunID: turn1.ID,
	}, 200, &forked)

	// Wait for background fork probe to observe ErrForkUnsupported and downgrade cleanly.
	deadline := time.Now().Add(10 * time.Second)
	for {
		var view model.SessionView
		f.request("GET", "/sessions/"+forked.Session.ID, nil, 200, &view)
		if view.Session.HandoffFrom != nil && view.Session.HandoffFrom.Mode == "handoff" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for unsupported ACP fork to downgrade to handoff, got %+v", view.Session.HandoffFrom)
		}
		time.Sleep(25 * time.Millisecond)
	}

	reply := f.wait(f.send(chat.ID, "reply", forked.Session.ID, "follow-up on no-fork acp").ID, "completed")
	if !reply.Handoff {
		t.Fatalf("expected unsupported ACP fork to fall back to portable handoff")
	}
}

func TestSessionForkAsyncACPPreBoundSurvivesLaterParentAdvance(t *testing.T) {
	f := newFixture(t)
	cfg := f.acpProvider("prebound", "--fork", "--fork-delay-ms=100")
	agent := f.acpAgent(cfg)
	chat := f.chat(agent)

	turn1 := f.wait(f.send(chat.ID, "main", "", "acp turn one before diverge").ID, "completed")

	var forked model.SessionView
	f.request("POST", "/sessions/"+turn1.SessionID+"/fork", model.ForkSessionInput{
		UpToRunID: turn1.ID,
	}, 200, &forked)

	// Wait for background native fork to finish and bind NativeID while parent is still idle.
	deadline := time.Now().Add(10 * time.Second)
	for {
		var view model.SessionView
		f.request("GET", "/sessions/"+forked.Session.ID, nil, 200, &view)
		if strings.HasPrefix(view.Session.NativeID, "prebound-fork-") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for background ACP fork to bind NativeID, got %+v", view.Session)
		}
		time.Sleep(25 * time.Millisecond)
	}

	// Even if parent advances later, the already-bound native fork still runs natively without degrading to text handoff.
	_ = f.wait(f.send(chat.ID, "main", "", "acp later parent turn").ID, "completed")
	reply := f.wait(f.send(chat.ID, "reply", forked.Session.ID, "child follow-up after parent moved").ID, "completed")
	if reply.Handoff {
		t.Fatalf("expected pre-bound async ACP fork to remain native even after parent advanced later")
	}
}
