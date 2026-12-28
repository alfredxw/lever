package provider

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestAgentCLIRelayRotatesTokensAndRestrictsRoutes(t *testing.T) {
	var gotPath, gotAuth, gotOp string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		gotOp = r.Header.Get("X-Lever-Operator")
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	defer upstream.Close()

	relay, err := newAgentCLIRelay(upstream.URL+"/mcp", "turn-1-token")
	if err != nil {
		t.Fatal(err)
	}
	defer relay.close()

	baseURL, secret := relay.endpoint()
	do := func(method, path, auth, origin string) int {
		t.Helper()
		req, err := http.NewRequest(method, baseURL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		if auth != "" {
			req.Header.Set("Authorization", "Bearer "+auth)
		}
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		req.Header.Set("X-Lever-Operator", "spoofed")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}

	if code := do(http.MethodPost, "/topics", secret, ""); code != http.StatusOK {
		t.Fatalf("expected 200 on POST /topics, got %d", code)
	}
	if gotPath != "/agent-cli/topics" || gotAuth != "Bearer turn-1-token" || gotOp != "" {
		t.Fatalf("unexpected upstream request: path=%q auth=%q op=%q", gotPath, gotAuth, gotOp)
	}
	if code := do(http.MethodGet, "/topics", secret, ""); code != http.StatusOK {
		t.Fatalf("expected 200 on GET /topics, got %d", code)
	}
	for _, tc := range []struct {
		method string
		path   string
		want   int
	}{
		{http.MethodPost, "/browser/attach", http.StatusOK},
		{http.MethodGet, "/browser/attach", http.StatusForbidden},
		{http.MethodPost, "/run/ask", http.StatusOK},
		{http.MethodGet, "/run/ask", http.StatusForbidden},
		{http.MethodPost, "/run/notify", http.StatusOK},
		{http.MethodPost, "/run/silence", http.StatusOK},
		{http.MethodGet, "/run/notify", http.StatusForbidden},
		{http.MethodGet, "/watches", http.StatusOK},
		{http.MethodPost, "/watches", http.StatusOK},
		{http.MethodPatch, "/watches/watch-1", http.StatusOK},
		{http.MethodDelete, "/watches/watch-1", http.StatusOK},
		{http.MethodPost, "/watches/watch-1", http.StatusForbidden},
		{http.MethodDelete, "/watches/watch-1/extra", http.StatusForbidden},
		{http.MethodGet, "/automations", http.StatusOK},
		{http.MethodPost, "/automations", http.StatusOK},
		{http.MethodPatch, "/automations/auto-1", http.StatusOK},
		{http.MethodPost, "/automations/auto-1/run", http.StatusOK},
		{http.MethodGet, "/automations/auto-1/history", http.StatusOK},
		{http.MethodGet, "/agents", http.StatusOK},
		{http.MethodPut, "/agents/a-1", http.StatusOK},
		{http.MethodGet, "/projects", http.StatusOK},
		{http.MethodPost, "/projects", http.StatusOK},
		{http.MethodGet, "/projects/p-1", http.StatusOK},
		{http.MethodPut, "/projects/p-1", http.StatusOK},
		{http.MethodDelete, "/projects/p-1", http.StatusOK},
		{http.MethodGet, "/task-sources/types", http.StatusOK},
		{http.MethodPost, "/task-sources/types", http.StatusForbidden},
		{http.MethodGet, "/task-sources", http.StatusOK},
		{http.MethodPost, "/task-sources", http.StatusOK},
		{http.MethodGet, "/task-sources/s-1", http.StatusOK},
		{http.MethodPut, "/task-sources/s-1", http.StatusOK},
		{http.MethodDelete, "/task-sources/s-1", http.StatusOK},
		{http.MethodPost, "/task-sources/s-1/sync", http.StatusOK},
		{http.MethodGet, "/task-sources/s-1/sync", http.StatusForbidden},
		{http.MethodPost, "/task-sources/inspect", http.StatusOK},
		{http.MethodGet, "/task-sources/inspect", http.StatusForbidden},
		{http.MethodPost, "/task-sources/preview", http.StatusOK},
		{http.MethodGet, "/larkx/status", http.StatusOK},
		{http.MethodGet, "/larkx/chats", http.StatusOK},
		{http.MethodGet, "/larkx/search", http.StatusOK},
		{http.MethodPost, "/larkx/send", http.StatusOK},
		{http.MethodGet, "/larkx/send", http.StatusForbidden},
		{http.MethodPost, "/larkx/status", http.StatusForbidden},
		{http.MethodGet, "/task-sources/lark-preview", http.StatusOK},
		{http.MethodPost, "/task-sources/lark-preview", http.StatusForbidden},
		{http.MethodGet, "/chats", http.StatusOK},
		{http.MethodDelete, "/chats", http.StatusForbidden},
		{http.MethodGet, "/events", http.StatusOK},
		{http.MethodPost, "/requests/req-1/answer", http.StatusForbidden},
		{http.MethodPost, "/remote", http.StatusOK},
		{http.MethodGet, "/nodes/node-1/ports/5173/connect", http.StatusOK},
		{http.MethodGet, "/nodes/node-1/ports/1/connect", http.StatusOK},
		{http.MethodGet, "/nodes/node-1/ports/65535/connect", http.StatusOK},
		{http.MethodPost, "/nodes/node-1/ports/5173/connect", http.StatusForbidden},
		{http.MethodGet, "/nodes/node-1/ports/0/connect", http.StatusForbidden},
		{http.MethodGet, "/nodes/node-1/ports/65536/connect", http.StatusForbidden},
		{http.MethodGet, "/nodes/node-1/ports/-1/connect", http.StatusForbidden},
		{http.MethodGet, "/nodes/node-1/ports/+80/connect", http.StatusForbidden},
		{http.MethodGet, "/nodes/node-1/ports/080/connect", http.StatusForbidden},
		{http.MethodGet, "/nodes/node-1/ports/abc/connect", http.StatusForbidden},
		{http.MethodGet, "/nodes/node-1/ports/5173/connect/extra", http.StatusForbidden},
		{http.MethodGet, "/nodes/node-1/ports/5173/extra/connect", http.StatusForbidden},
		{http.MethodGet, "/nodes/node-1/terminals", http.StatusForbidden},
		{http.MethodGet, "/nodes/node-1/remote-desktop", http.StatusForbidden},
		{http.MethodGet, "/nodes/node-1/host-file", http.StatusForbidden},
		{http.MethodGet, "/nodes/node-1/transfer/read", http.StatusForbidden},
		{http.MethodGet, "/nodes/node-1/overview", http.StatusForbidden},
		{http.MethodGet, "/nodes/node-1/events", http.StatusForbidden},
		{http.MethodPost, "/desktop/attach", http.StatusForbidden},
		{http.MethodGet, "/api/overview", http.StatusForbidden},
		{http.MethodGet, "/automations/../../mcp", http.StatusForbidden},
	} {
		if code := do(tc.method, tc.path, secret, ""); code != tc.want {
			t.Fatalf("%s %s = %d, want %d", tc.method, tc.path, code, tc.want)
		}
	}
	if code := do(http.MethodPost, "/mcp", secret, ""); code != http.StatusForbidden {
		t.Fatalf("expected 403 on POST /mcp, got %d", code)
	}
	if code := do(http.MethodPost, "/topics", "wrong-secret", ""); code != http.StatusForbidden {
		t.Fatalf("expected 403 on wrong secret, got %d", code)
	}
	if code := do(http.MethodPost, "/topics", secret, "https://example.com"); code != http.StatusForbidden {
		t.Fatalf("expected 403 on browser Origin, got %d", code)
	}

	relay.clear()
	if code := do(http.MethodPost, "/topics", secret, ""); code != http.StatusUnauthorized {
		t.Fatalf("expected 401 after clear, got %d", code)
	}

	if err := relay.set(upstream.URL+"/mcp", "turn-2-token"); err != nil {
		t.Fatal(err)
	}
	if code := do(http.MethodPost, "/context/find", secret, ""); code != http.StatusOK {
		t.Fatalf("expected 200 after set, got %d", code)
	}
	if gotPath != "/agent-cli/context/find" || gotAuth != "Bearer turn-2-token" {
		t.Fatalf("token did not rotate: path=%q auth=%q", gotPath, gotAuth)
	}
}

func TestApplyAgentCLIEnvWritesShimAndSetsVars(t *testing.T) {
	dir := t.TempDir()
	cmd := exec.Command("true")
	cmd.Env = []string{"PATH=/usr/bin:/bin"}
	applyAgentCLIEnv(cmd, agentCLIEnvSpec{
		dataDir: dir,
		url:     "http://127.0.0.1:43210",
		token:   "exec-secret",
	})
	if got := envValue(cmd.Env, "LEVER_AGENT_URL"); got != "http://127.0.0.1:43210" {
		t.Fatalf("unexpected LEVER_AGENT_URL: %q", got)
	}
	if got := envValue(cmd.Env, "LEVER_EXECUTION_TOKEN"); got != "exec-secret" {
		t.Fatalf("unexpected LEVER_EXECUTION_TOKEN: %q", got)
	}
	wantBin := filepath.Join(dir, "tools", "bin")
	pathVal := envValue(cmd.Env, "PATH")
	if !strings.HasPrefix(pathVal, wantBin) {
		t.Fatalf("expected PATH to start with %q, got %q", wantBin, pathVal)
	}

	// Empty spec must still strip inherited LEVER_AGENT_URL and LEVER_EXECUTION_TOKEN.
	cmdEmpty := exec.Command("true")
	cmdEmpty.Env = []string{
		"PATH=/usr/bin:/bin",
		"LEVER_AGENT_URL=http://127.0.0.1:43210",
		"LEVER_EXECUTION_TOKEN=leaked-token",
		"LEVER_MCP_URL=http://127.0.0.1:43210/mcp",
	}
	applyAgentCLIEnv(cmdEmpty, agentCLIEnvSpec{})
	if got := envValue(cmdEmpty.Env, "LEVER_AGENT_URL"); got != "" {
		t.Fatalf("empty spec leaked LEVER_AGENT_URL=%q", got)
	}
	if got := envValue(cmdEmpty.Env, "LEVER_EXECUTION_TOKEN"); got != "" {
		t.Fatalf("empty spec leaked LEVER_EXECUTION_TOKEN=%q", got)
	}
	if got := envValue(cmdEmpty.Env, "LEVER_MCP_URL"); got != "http://127.0.0.1:43210/mcp" {
		t.Fatalf("empty spec should not clobber explicit LEVER_MCP_URL, got %q", got)
	}
}
