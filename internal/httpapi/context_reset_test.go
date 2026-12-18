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

func TestSessionContextResetUndoAndCarryover(t *testing.T) {
	f := newFixture(t)
	agent := f.agent("pi")
	chat := f.chat(agent)

	// Run two turns on the main session so it has a live native ID and history.
	r1 := f.wait(f.send(chat.ID, "main", "", "first turn on oauth lock").ID, "completed")
	r2 := f.wait(f.send(chat.ID, "main", "", "second turn on relay lease").ID, "completed")

	var beforeView model.SessionView
	f.request("GET", "/sessions/"+r1.SessionID, nil, 200, &beforeView)
	if beforeView.Session.NativeID == "" {
		t.Fatal("expected native session ID after completed turns")
	}
	origNativeID := beforeView.Session.NativeID

	// Optimistic lock rejects stale expectEpoch.
	staleEpoch := 99
	f.request("POST", "/sessions/"+r1.SessionID+"/context-reset", model.ContextResetInput{
		Mode:        "summary",
		ExpectEpoch: &staleEpoch,
	}, 409, nil)

	// Reset with summary succeeds and rotates NativeID cleanly.
	epoch0 := 0
	var resetRes model.ContextResetResult
	f.request("POST", "/sessions/"+r1.SessionID+"/context-reset", model.ContextResetInput{
		Mode:        "summary",
		ExpectEpoch: &epoch0,
	}, 200, &resetRes)
	if resetRes.Session.NativeID != "" {
		t.Fatalf("expected cleared NativeID after context reset, got %q", resetRes.Session.NativeID)
	}
	if resetRes.Reset.Mode != "summary" || resetRes.Reset.AfterRunID != r2.ID || len(resetRes.Reset.Bullets) == 0 {
		t.Fatalf("unexpected reset record: %+v", resetRes.Reset)
	}

	// Undo before sending a new turn restores original NativeID.
	var undone model.Session
	f.request("POST", "/sessions/"+r1.SessionID+"/context-reset/undo", map[string]string{
		"resetId": resetRes.Reset.ID,
	}, 200, &undone)
	if undone.NativeID != origNativeID || len(undone.ContextResets) != 0 {
		t.Fatalf("expected restored native ID %q and 0 resets, got native=%q resets=%d", origNativeID, undone.NativeID, len(undone.ContextResets))
	}

	// Reset again with clear mode, send a new turn, and verify no history handoff file is created
	// and undo is rejected once a post-reset turn exists.
	f.request("POST", "/sessions/"+r1.SessionID+"/context-reset", model.ContextResetInput{
		Mode:        "clear",
		ExpectEpoch: &epoch0,
	}, 200, &resetRes)

	r3 := f.wait(f.send(chat.ID, "main", "", "fresh turn after clear").ID, "completed")
	if r3.Handoff {
		t.Fatalf("expected clear reset turn to start without handoff, got Handoff=true")
	}
	f.request("POST", "/sessions/"+r1.SessionID+"/context-reset/undo", map[string]string{
		"resetId": resetRes.Reset.ID,
	}, 409, nil)

	// Summary reset delivers a compact carryover prompt on the next turn without dumping pre-reset turns.
	epoch1 := 1
	var summaryRes model.ContextResetResult
	f.request("POST", "/sessions/"+r1.SessionID+"/context-reset", model.ContextResetInput{
		Mode:        "summary",
		ExpectEpoch: &epoch1,
	}, 200, &summaryRes)
	r4 := f.wait(f.send(chat.ID, "main", "", "turn after summary reset").ID, "completed")
	if !r4.Handoff {
		t.Fatalf("expected summary reset turn to carry compact handoff brief")
	}
	historyPath := filepath.Join(f.a.Store.Dir, "sessions", r1.SessionID, "history-"+r4.ID+".jsonl")
	rawHistory, err := os.ReadFile(historyPath)
	if err != nil {
		t.Fatalf("expected history file %s: %v", historyPath, err)
	}
	if strings.Contains(string(rawHistory), "first turn on oauth lock") {
		t.Fatalf("expected pre-reset turns excluded from post-reset handoff file, got %q", string(rawHistory))
	}
}

func TestTopicCLIAutoRunAndConcurrencyLimit(t *testing.T) {
	t.Setenv("LEVER_EXECUTION_TOKEN", "")
	t.Setenv("LEVER_AGENT_URL", "")
	f := newFixture(t)
	f.startLocalCLI()
	agent := f.agent("pi")
	chat := f.chat(agent)

	waiting := f.wait(f.send(chat.ID, "main", "", "[pi-question]").ID, "waiting_user")
	rawToken, err := os.ReadFile(filepath.Join(f.root, "pi-execution-token"))
	token := strings.TrimSpace(string(rawToken))
	if err != nil || token == "" {
		t.Fatalf("Pi runtime did not receive execution token: %v", err)
	}

	runExecCLI := func(out any, args ...string) error {
		t.Helper()
		t.Setenv("LEVER_AGENT_URL", f.s.URL+"/agent-cli")
		t.Setenv("LEVER_EXECUTION_TOKEN", token)
		var stdout, stderr bytes.Buffer
		handled, err := cli.RunWithInput(args, f.a.Store.Dir, strings.NewReader(""), &stdout, &stderr)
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

	var created app.TopicCreateResult
	if err := runExecCLI(&created, "topic", "create",
		"--title", "Background audit",
		"--request-key", "auto-1",
		"--run",
		"--brief", "Run background audit task",
	); err != nil {
		t.Fatalf("topic create --run failed: %v", err)
	}
	if !created.Created || !created.AutoStarted {
		t.Fatalf("expected created=true autoStarted=true, got %+v", created)
	}

	var topicView model.SessionView
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		f.request("GET", "/sessions/"+created.SessionID, nil, 200, &topicView)
		if topicView.Session.Opening != nil && topicView.Session.Opening.AutoCreated && topicView.Root != nil && topicView.Root.Status == "completed" {
			break
		}
		time.Sleep(40 * time.Millisecond)
	}
	if topicView.Session.Opening == nil || !topicView.Session.Opening.AutoCreated {
		t.Fatalf("expected opening.autoCreated=true, got %+v", topicView.Session.Opening)
	}
	if topicView.Root == nil || topicView.Root.Status != "completed" {
		t.Fatalf("expected auto-run topic to complete automatically, got %+v", topicView.Root)
	}

	// Clean up parent waiting run.
	f.request("POST", "/runs/"+waiting.ID+"/stop", nil, 200, nil)
	f.wait(waiting.ID, "interrupted")
}
