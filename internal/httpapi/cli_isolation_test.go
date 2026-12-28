package httpapi_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"lever/internal/app"
	"lever/internal/localipc"
	"lever/internal/model"
	larkbot "lever/internal/plugin/builtin/lark-bot"
	"lever/internal/store"
)

func TestAgentCLIRequestAnswerRequiresLocalOperatorAndGuestIsolation(t *testing.T) {
	t.Setenv("LEVER_AGENT_URL", "")
	t.Setenv("LEVER_EXECUTION_TOKEN", "")
	f := newFixture(t)
	f.startLocalCLI()
	ctx := t.Context()

	// Seed a private note and a private agent with MEMORY.md to verify isolation.
	privateAgent := f.agent("codex")
	privateChat := f.chat(privateAgent)
	if _, err := f.a.AppendAgentMemory(ctx, privateAgent.ID, "- Secret local preference", false); err != nil {
		t.Fatalf("AppendAgentMemory: %v", err)
	}
	if _, err := f.a.CreateTaskNote(ctx, model.TaskNote{ID: app.ID(), Title: "Private Note", Project: "Private", Markdown: "top-secret-sentinel"}); err != nil {
		t.Fatalf("CreateTaskNote: %v", err)
	}

	// Start Run A waiting on an approval request.
	askAgent := f.agent("codex")
	askChat := f.chat(askAgent)
	runA := f.wait(f.send(askChat.ID, "topic", "", "[approval] need approval").ID, "waiting_user")
	t.Cleanup(func() {
		f.request("POST", "/runs/"+runA.ID+"/stop", nil, http.StatusOK, nil)
	})
	var ov model.Overview
	f.request("GET", "/overview", nil, http.StatusOK, &ov)
	var reqAID string
	for _, r := range ov.Requests {
		if r.RunID == runA.ID && r.Status == "pending" {
			reqAID = r.ID
			break
		}
	}
	if reqAID == "" {
		t.Fatalf("expected pending approval request for run A, got %+v", ov.Requests)
	}

	// Start Run B as a local full_access Owner execution to verify:
	// (a) Option 2A: even a local full_access Owner cannot answer Run A's request.
	// (b) Option 1A: once tagged as a non-admin Feishu sender, all host control-plane routes return 403,
	//     and promoting the sender to Feishu admin restores access.
	fullAgent := f.agent("pi")
	fullAgent.Profile.Permission = model.AgentPermissionFullAccess
	f.request("PUT", "/agents/"+fullAgent.ID, fullAgent, http.StatusOK, &fullAgent)
	fullChat := f.chat(fullAgent)
	var startedB model.Run
	f.request("POST", "/messages", model.SendInput{
		CommandID: app.ID(),
		ChatID:    fullChat.ID,
		Operation: "topic",
		Text:      "[pi-question]",
		Selection: &model.Selection{Provider: "pi", Permission: "full_access"},
	}, http.StatusOK, &startedB)
	runB := f.wait(startedB.ID, "waiting_user")
	t.Cleanup(func() {
		f.request("POST", "/runs/"+runB.ID+"/stop", nil, http.StatusOK, nil)
	})
	rawToken, err := os.ReadFile(filepath.Join(f.root, "pi-execution-token"))
	tokenB := strings.TrimSpace(string(rawToken))
	if err != nil || tokenB == "" {
		t.Fatalf("missing execution token for run B: %v", err)
	}

	doAgent := func(method, path string, body []byte) (int, []byte) {
		t.Helper()
		var r io.Reader
		if body != nil {
			r = bytes.NewReader(body)
		}
		req, err := http.NewRequestWithContext(ctx, method, f.s.URL+"/agent-cli"+path, r)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+tokenB)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		out, _ := io.ReadAll(res.Body)
		return res.StatusCode, out
	}

	// 1. Option 2A: Run B (local full_access Owner) cannot answer Run A's pending request via /agent-cli/.
	if code, body := doAgent(http.MethodPost, "/requests/"+reqAID+"/answer", []byte(`{"allow":true}`)); code != http.StatusForbidden {
		t.Fatalf("POST /agent-cli/requests/%s/answer = %d (%s), want 403", reqAID, code, string(body))
	}

	// Option 2A over localipc: any Authorization header (execution token) is also rejected with 403.
	ipcClient := &http.Client{
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return localipc.Dial(ctx, f.a.Store.Dir)
			},
		},
	}
	opToken := localipc.ReadOperatorToken(f.a.Store.Dir)
	if opToken == "" {
		t.Fatal("ReadOperatorToken returned empty token")
	}
	ipcReq, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://lever/requests/"+reqAID+"/answer", strings.NewReader(`{"allow":true}`))
	if err != nil {
		t.Fatal(err)
	}
	ipcReq.Header.Set("Authorization", "Bearer "+tokenB)
	ipcReq.Header.Set(localipc.OperatorHeader, opToken)
	ipcReq.Header.Set("Content-Type", "application/json")
	ipcRes, err := ipcClient.Do(ipcReq)
	if err != nil {
		t.Fatal(err)
	}
	ipcRes.Body.Close()
	if ipcRes.StatusCode != http.StatusForbidden {
		t.Fatalf("localipc POST /requests/%s/answer with execution token = %d, want 403", reqAID, ipcRes.StatusCode)
	}

	// Run B's capabilities must report request approval commands as denied.
	if code, raw := doAgent(http.MethodGet, "/ops/capabilities", nil); code != http.StatusOK {
		t.Fatalf("GET /ops/capabilities = %d (%s)", code, string(raw))
	} else {
		var caps struct {
			Operations map[string]string `json:"operations"`
		}
		if err := json.Unmarshal(raw, &caps); err != nil {
			t.Fatal(err)
		}
		for _, op := range []string{"request approve", "request deny", "request answer", "run answer"} {
			if caps.Operations[op] != "denied" {
				t.Fatalf("expected %q=denied for agent execution, got %q", op, caps.Operations[op])
			}
		}
	}

	// Local operator (without Authorization, with X-Lever-Operator) can still answer Run A's request.
	opReq, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://lever/requests/"+reqAID+"/answer", strings.NewReader(`{"allow":true}`))
	if err != nil {
		t.Fatal(err)
	}
	opReq.Header.Set(localipc.OperatorHeader, opToken)
	opReq.Header.Set("Content-Type", "application/json")
	opRes, err := ipcClient.Do(opReq)
	if err != nil {
		t.Fatal(err)
	}
	opRes.Body.Close()
	if opRes.StatusCode != http.StatusOK {
		t.Fatalf("local operator POST /requests/%s/answer = %d, want 200", reqAID, opRes.StatusCode)
	}
	f.wait(runA.ID, "completed")

	// 2. Option 1A HTTP-level Guest isolation: tag Run B as a non-admin Feishu group sender.
	if err := f.a.Store.Write(ctx, func(tx *sql.Tx) error {
		bots := map[string]any{
			"Bots": []map[string]any{{
				"id":      "bot-1",
				"appId":   "cli_test",
				"enabled": true,
				"binding": map[string]any{"userId": "ou_owner"},
				"settings": map[string]any{
					"admins": []string{"ou_admin"},
				},
			}},
		}
		if _, err := tx.ExecContext(ctx,
			"INSERT INTO channel_connections(kind,data) VALUES(?,?) ON CONFLICT(kind) DO UPDATE SET data=excluded.data",
			larkbot.ChannelID, store.JSON(bots)); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, "INSERT INTO feishu_delivery_meta(run_id,data) VALUES(?,?)",
			runB.ID, `{"botId":"bot-1","remoteChatId":"oc_group_1","remoteUserId":"ou_guest","chatType":"group"}`)
		return err
	}); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		method string
		path   string
		body   []byte
	}{
		{http.MethodGet, "/ops/search?query=top-secret-sentinel&scope=all", nil},
		{http.MethodGet, "/ops/run.list", nil},
		{http.MethodGet, "/chats", nil},
		{http.MethodGet, "/agents", nil},
		{http.MethodGet, "/notes", nil},
		{http.MethodGet, "/automations", nil},
		{http.MethodPost, "/messages", []byte(`{"chatId":"` + privateChat.ID + `","text":"hijack"}`)},
		{http.MethodGet, "/resources", nil},
		{http.MethodGet, "/larkx/status", nil},
		{http.MethodGet, "/transfer/nodes", nil},
		{http.MethodPost, "/watches", []byte(`{"name":"w","prompt":"p"}`)},
	} {
		if code, body := doAgent(tc.method, tc.path, tc.body); code != http.StatusForbidden {
			t.Fatalf("guest %s %s = %d (%s), want 403", tc.method, tc.path, code, string(body))
		}
	}

	// Explicit cross-target selectors fail for Guest; own-session lookup + whoami/capabilities remain available.
	if code, _ := doAgent(http.MethodPost, "/context/find", []byte(`{"chatId":"`+privateChat.ID+`"}`)); code != http.StatusBadRequest {
		t.Fatalf("guest explicit chatId /context/find = %d, want 400", code)
	}
	if code, _ := doAgent(http.MethodGet, "/memory?agent="+privateAgent.ID, nil); code != http.StatusBadRequest {
		t.Fatalf("guest explicit agent /memory = %d, want 400", code)
	}
	if code, body := doAgent(http.MethodPost, "/context/find", []byte(`{}`)); code != http.StatusOK {
		t.Fatalf("guest own-session /context/find = %d (%s), want 200", code, string(body))
	}
	if code, raw := doAgent(http.MethodGet, "/ops/whoami", nil); code != http.StatusOK {
		t.Fatalf("guest /ops/whoami = %d (%s), want 200", code, string(raw))
	} else {
		var id app.CLIIdentity
		if err := json.Unmarshal(raw, &id); err != nil || !id.Isolated || id.Writes != "denied" {
			t.Fatalf("unexpected guest whoami: %+v err=%v", id, err)
		}
	}
	if code, raw := doAgent(http.MethodGet, "/ops/capabilities", nil); code != http.StatusOK {
		t.Fatalf("guest /ops/capabilities = %d (%s), want 200", code, string(raw))
	} else {
		var caps struct {
			Operations map[string]string `json:"operations"`
		}
		if err := json.Unmarshal(raw, &caps); err != nil {
			t.Fatal(err)
		}
		if caps.Operations["whoami"] != "read" || caps.Operations["capabilities"] != "read" {
			t.Fatalf("expected whoami/capabilities readable for guest, got %+v", caps.Operations)
		}
		for _, op := range []string{"search", "run list", "chat list", "notes list", "chat send"} {
			if caps.Operations[op] != "denied" {
				t.Fatalf("expected %q=denied for guest, got %q", op, caps.Operations[op])
			}
		}
	}

	// 3. Option 1A: promote sender to Feishu Admin in the same group -> Owner access restored immediately.
	if err := f.a.Store.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "UPDATE feishu_delivery_meta SET data=json_set(data,'$.remoteUserId','ou_admin') WHERE run_id=?", runB.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if code, raw := doAgent(http.MethodGet, "/ops/whoami", nil); code != http.StatusOK {
		t.Fatalf("admin /ops/whoami = %d (%s), want 200", code, string(raw))
	} else {
		var id app.CLIIdentity
		if err := json.Unmarshal(raw, &id); err != nil || id.Isolated || id.Writes != "allowed" {
			t.Fatalf("unexpected admin whoami: %+v err=%v", id, err)
		}
	}
	if code, body := doAgent(http.MethodGet, "/chats", nil); code != http.StatusOK {
		t.Fatalf("admin GET /chats = %d (%s), want 200", code, string(body))
	}
	if code, body := doAgent(http.MethodGet, "/notes", nil); code != http.StatusOK {
		t.Fatalf("admin GET /notes = %d (%s), want 200", code, string(body))
	}
	if code, body := doAgent(http.MethodGet, "/resources", nil); code != http.StatusOK {
		t.Fatalf("admin GET /resources = %d (%s), want 200", code, string(body))
	}
}
