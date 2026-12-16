package httpapi

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"lever/internal/app"
	"lever/internal/cli"
	"lever/internal/model"
)

func TestScriptCLIAskDecisionAndNotify(t *testing.T) {
	t.Setenv("LEVER_AGENT_URL", "")
	t.Setenv("LEVER_EXECUTION_TOKEN", "")
	dir := t.TempDir()
	t.Setenv("LEVER_DATA_DIR", dir)
	a, err := app.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()

	srv, err := New(a, "127.0.0.1:0", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.StartLocalCLI(nil); err != nil {
		t.Fatal(err)
	}
	defer srv.Close(t.Context())

	// 1. lever notify succeeds and returns JSON notification.
	var out, errOut bytes.Buffer
	handled, err := cli.Run([]string{"notify", "Build ready", "v2.1 compiled"}, dir, &out, &errOut)
	if !handled || err != nil {
		t.Fatalf("lever notify failed: handled=%v err=%v stderr=%s", handled, err, errOut.String())
	}
	if !strings.Contains(out.String(), `"title":"Build ready"`) {
		t.Fatalf("unexpected notify output: %s", out.String())
	}

	// 2. lever decision raise with idempotent --ref returns identical decision ID.
	out.Reset()
	errOut.Reset()
	_, err = cli.Run([]string{
		"decision", "raise",
		"--ref", "deploy-42",
		"--title", "Deploy staging?",
		"--options", "canary,full,abort",
	}, dir, &out, &errOut)
	if err != nil {
		t.Fatalf("decision raise 1: %v", err)
	}
	var first model.ScriptDecision
	if err := json.Unmarshal(out.Bytes(), &first); err != nil || first.ID == "" || first.Status != "pending" {
		t.Fatalf("unexpected decision raise 1 output: %s", out.String())
	}

	out.Reset()
	_, err = cli.Run([]string{
		"decision", "raise",
		"--ref", "deploy-42",
		"--title", "Deploy staging?",
	}, dir, &out, &errOut)
	if err != nil {
		t.Fatalf("decision raise 2: %v", err)
	}
	var second model.ScriptDecision
	if err := json.Unmarshal(out.Bytes(), &second); err != nil || second.ID != first.ID {
		t.Fatalf("idempotent ref failed: first=%s second=%s", first.ID, second.ID)
	}

	// Answer the decision via App API, then fetch via `lever decision get`.
	if _, err := a.AnswerScriptDecision(t.Context(), first.ID, model.ScriptDecisionAnswer{
		Allow:    true,
		Selected: "canary",
	}); err != nil {
		t.Fatalf("AnswerScriptDecision: %v", err)
	}
	out.Reset()
	_, err = cli.Run([]string{"decision", "get", "deploy-42"}, dir, &out, &errOut)
	if err != nil {
		t.Fatalf("decision get: %v", err)
	}
	var got model.ScriptDecision
	if err := json.Unmarshal(out.Bytes(), &got); err != nil || got.Status != "answered" || got.Selected != "canary" {
		t.Fatalf("unexpected decision get: %+v", got)
	}

	// 3. Blocking `lever ask --options ...` unblocks when answered and prints selection.
	askDone := make(chan error, 1)
	var askOut, askErr bytes.Buffer
	go func() {
		_, e := cli.Run([]string{"ask", "Pick target", "--options", "dev,prod", "--timeout", "10s"}, dir, &askOut, &askErr)
		askDone <- e
	}()

	deadline := time.Now().Add(3 * time.Second)
	var pendingID string
	for time.Now().Before(deadline) {
		list, _ := a.ListScriptDecisions(t.Context(), "pending")
		if len(list) > 0 {
			pendingID = list[0].ID
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if pendingID == "" {
		t.Fatal("timed out waiting for pending `lever ask` card")
	}
	if _, err := a.AnswerScriptDecision(t.Context(), pendingID, model.ScriptDecisionAnswer{
		Allow:    true,
		Selected: "dev",
	}); err != nil {
		t.Fatalf("answer ask: %v", err)
	}
	if err := <-askDone; err != nil {
		t.Fatalf("lever ask returned error: %v stderr=%s", err, askErr.String())
	}
	if strings.TrimSpace(askOut.String()) != "dev" {
		t.Fatalf("lever ask stdout = %q, want %q", askOut.String(), "dev")
	}

	// 4. Denied yes/no `lever ask` exits with code 1.
	denyDone := make(chan error, 1)
	var denyOut, denyErr bytes.Buffer
	go func() {
		_, e := cli.Run([]string{"ask", "Force push main?", "--timeout", "10s"}, dir, &denyOut, &denyErr)
		denyDone <- e
	}()
	deadline = time.Now().Add(3 * time.Second)
	pendingID = ""
	for time.Now().Before(deadline) {
		list, _ := a.ListScriptDecisions(t.Context(), "pending")
		if len(list) > 0 {
			pendingID = list[0].ID
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if pendingID == "" {
		t.Fatal("timed out waiting for pending deny ask card")
	}
	if _, err := a.AnswerScriptDecision(t.Context(), pendingID, model.ScriptDecisionAnswer{Allow: false}); err != nil {
		t.Fatal(err)
	}
	denyResErr := <-denyDone
	if cli.ExitCode(denyResErr) != 1 {
		t.Fatalf("denied ask exit code = %d, want 1 (err=%v)", cli.ExitCode(denyResErr), denyResErr)
	}
}
