package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"lever/internal/app"
	"lever/internal/host"
	"lever/internal/localipc"
	"lever/internal/model"
)

func createNamedTestViewPlugin(t *testing.T, id, name string) string {
	t.Helper()
	dir := t.TempDir()
	uiDir := filepath.Join(dir, "ui")
	if err := os.MkdirAll(uiDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(uiDir, "index.html"), []byte(`<!doctype html><html><body><h1>`+name+`</h1></body></html>`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(uiDir, "icon.svg"), []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`), 0o600); err != nil {
		t.Fatal(err)
	}
	manifest := model.PluginManifest{
		ManifestVersion: 1,
		ID:              id,
		Name:            name,
		Version:         "1.0.0",
		Description:     "Isolation test view plugin",
		Contributes: model.PluginContributions{
			Views: []model.ViewContribution{
				{
					ID:          "main",
					Title:       name,
					Surface:     "primary",
					Icon:        "sparkles",
					Entry:       "ui/index.html",
					Permissions: []string{"agents:read"},
				},
				{
					ID:          "tab",
					Title:       name + " Tab",
					Surface:     "workspaceTab",
					Icon:        "sparkles",
					Entry:       "ui/index.html",
					Permissions: []string{"agents:read"},
				},
			},
		},
	}
	data, _ := json.Marshal(manifest)
	if err := os.WriteFile(filepath.Join(dir, "lever-plugin.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestOriginIsolationBetweenPluginsAndHTMLPreviews(t *testing.T) {
	f := newFixture(t)

	dirA := createNamedTestViewPlugin(t, "example.plugin-a", "Plugin A")
	dirB := createNamedTestViewPlugin(t, "example.plugin-b", "Plugin B")
	var pluginA, pluginB model.Plugin
	f.request("POST", "/plugins", map[string]string{"directory": dirA}, 200, &pluginA)
	f.request("POST", "/plugins", map[string]string{"directory": dirB}, 200, &pluginB)

	var sessA1, sessA2, sessB model.PluginViewSession
	f.request("POST", "/plugins/"+pluginA.ID+"/views/main/session", nil, 200, &sessA1)
	f.request("POST", "/plugins/"+pluginA.ID+"/views/tab/session", nil, 200, &sessA2)
	f.request("POST", "/plugins/"+pluginB.ID+"/views/main/session", nil, 200, &sessB)

	// Same plugin shares its dedicated origin; distinct plugins get distinct origins.
	if sessA1.Origin != sessA2.Origin {
		t.Fatalf("expected views of same plugin to share origin: %s vs %s", sessA1.Origin, sessA2.Origin)
	}
	if sessA1.Origin == sessB.Origin || sessA1.Origin == f.s.URL || sessB.Origin == f.s.URL {
		t.Fatalf("expected distinct isolated origins for plugin A (%s), plugin B (%s), and main (%s)", sessA1.Origin, sessB.Origin, f.s.URL)
	}

	// Cross-plugin token cannot be used on another plugin's origin.
	for _, bad := range []string{
		sessB.Origin + "/v/" + sessA1.Token + "/index.html",
		sessA1.Origin + "/v/" + sessB.Token + "/index.html",
	} {
		res, err := http.Get(bad)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != http.StatusNotFound {
			t.Fatalf("cross-plugin token %s returned %d, want 404", bad, res.StatusCode)
		}
	}

	// Untrusted HTML preview runs on its own dedicated origin separate from main and all plugin origins.
	if err := os.WriteFile(filepath.Join(f.root, "page.html"), []byte("<!doctype html><p>preview</p>"), 0o600); err != nil {
		t.Fatal(err)
	}
	agent := f.agent("codex")
	req, _ := http.NewRequest(http.MethodGet, f.s.URL+"/api/agents/"+agent.ID+"/file?root=root&preview=html&path=page.html", nil)
	req.Header.Set("Authorization", "Bearer "+f.s.Token)
	req.Header.Set("Sec-Fetch-Dest", "iframe")
	previewRes, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	previewRes.Body.Close()
	if previewRes.StatusCode != http.StatusOK {
		t.Fatalf("HTML preview status=%d, want 200", previewRes.StatusCode)
	}
	previewOrigin := previewRes.Request.URL.Scheme + "://" + previewRes.Request.URL.Host
	if previewOrigin == f.s.URL || previewOrigin == sessA1.Origin || previewOrigin == sessB.Origin {
		t.Fatalf("HTML preview origin %s must be isolated from main (%s), plugin A (%s), and plugin B (%s)", previewOrigin, f.s.URL, sessA1.Origin, sessB.Origin)
	}

	// HTML preview origin must NOT expose plugin bridge/theme/view endpoints, and plugin origin must NOT expose /p/*.
	for _, bad := range []string{
		previewOrigin + "/__lever/bridge.js",
		previewOrigin + "/__lever/theme.css",
		previewOrigin + "/v/" + sessA1.Token + "/index.html",
		sessA1.Origin + previewRes.Request.URL.Path,
	} {
		res, err := http.Get(bad)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != http.StatusNotFound {
			t.Fatalf("cross-surface route %s returned %d, want 404", bad, res.StatusCode)
		}
	}
}

func TestDesktopIPCRequiresStrictOperatorToken(t *testing.T) {
	const address = "127.0.0.1:0"
	dir := t.TempDir()

	ready, report := io.Pipe()
	defer ready.Close()
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer report.Close()
		_ = host.ServeDesktop(t.Context(), dir, address, "", report)
	}()
	t.Cleanup(func() { <-done })

	var startup struct{ Error string }
	if err := json.NewDecoder(ready).Decode(&startup); err != nil || startup.Error != "" {
		t.Fatalf("start desktop backend: %v %s", err, startup.Error)
	}

	ipcClient := &http.Client{
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return localipc.Dial(ctx, dir)
			},
		},
	}
	defer ipcClient.CloseIdleConnections()

	postIPC := func(path string, headers map[string]string) (*http.Response, string) {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "http://lever"+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		res, err := ipcClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(res.Body)
		res.Body.Close()
		return res, string(body)
	}

	// 1. Unauthenticated /desktop/attach and /desktop/restart are rejected with 403.
	for _, tc := range []struct {
		name    string
		path    string
		headers map[string]string
	}{
		{"attach missing token", "/desktop/attach?address=" + url.QueryEscape(address), nil},
		{"attach wrong token", "/desktop/attach?address=" + url.QueryEscape(address), map[string]string{localipc.OperatorHeader: "wrong-token"}},
		{"attach exec bearer only", "/desktop/attach?address=" + url.QueryEscape(address), map[string]string{"Authorization": "Bearer fake-exec-token"}},
		{"restart missing token", "/desktop/restart", nil},
		{"restart wrong token", "/desktop/restart", map[string]string{localipc.OperatorHeader: "wrong-token"}},
		{"restart exec bearer only", "/desktop/restart", map[string]string{"Authorization": "Bearer fake-exec-token"}},
	} {
		res, body := postIPC(tc.path, tc.headers)
		if res.StatusCode != http.StatusForbidden {
			t.Fatalf("%s: status=%d body=%q, want 403", tc.name, res.StatusCode, body)
		}
		if strings.Contains(body, "pairUrl") || strings.Contains(body, "#token=") {
			t.Fatalf("%s leaked pairing URL: %q", tc.name, body)
		}
	}

	// 2. Legitimate host.ConnectDesktop authenticates via the local operator token and works seamlessly.
	attached, err := host.ConnectDesktop(dir, address, "", false)
	if err != nil {
		t.Fatalf("ConnectDesktop with valid operator token failed: %v", err)
	}
	if attached.PairURL == "" || !strings.Contains(attached.PairURL, "#token=") {
		t.Fatalf("unexpected pairing URL: %+v", attached)
	}

	// 3. While attached, unauthenticated /desktop/restart still returns 403, whereas an
	// authenticated /desktop/restart passes auth and reaches the handler (409 while attached).
	opToken := localipc.ReadOperatorToken(dir)
	if opToken == "" {
		t.Fatal("expected operator token file to exist while backend runs")
	}
	res, body := postIPC("/desktop/restart", nil)
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("unauthenticated /desktop/restart while attached status=%d body=%q, want 403", res.StatusCode, body)
	}
	res, body = postIPC("/desktop/restart", map[string]string{localipc.OperatorHeader: opToken})
	if res.StatusCode != http.StatusConflict {
		t.Fatalf("authenticated /desktop/restart while attached status=%d body=%q, want 409", res.StatusCode, body)
	}

	attached.Close()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("desktop backend did not exit after closing attachment")
	}

	// 4. Fresh idle backend accepts authenticated /desktop/restart with 204 and exits.
	ready2, report2 := io.Pipe()
	defer ready2.Close()
	done2 := make(chan struct{})
	go func() {
		defer close(done2)
		defer report2.Close()
		_ = host.ServeDesktop(t.Context(), dir, address, "", report2)
	}()
	t.Cleanup(func() { <-done2 })
	var startup2 struct{ Error string }
	if err := json.NewDecoder(ready2).Decode(&startup2); err != nil || startup2.Error != "" {
		t.Fatalf("start second desktop backend: %v %s", err, startup2.Error)
	}
	opToken2 := localipc.ReadOperatorToken(dir)
	if opToken2 == "" || opToken2 == opToken {
		t.Fatalf("expected fresh operator token for restarted backend, got %q", opToken2)
	}
	// Stale token from previous instance is rejected.
	res, body = postIPC("/desktop/restart", map[string]string{localipc.OperatorHeader: opToken})
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("stale operator token status=%d body=%q, want 403", res.StatusCode, body)
	}
	res, body = postIPC("/desktop/restart", map[string]string{localipc.OperatorHeader: opToken2})
	if res.StatusCode != http.StatusNoContent {
		t.Fatalf("authenticated /desktop/restart status=%d body=%q, want 204", res.StatusCode, body)
	}
	select {
	case <-done2:
	case <-time.After(5 * time.Second):
		t.Fatal("second desktop backend did not exit after authenticated /desktop/restart")
	}
}

func TestAgentCLINodesRouteAndRemoteActionGuards(t *testing.T) {
	t.Setenv("LEVER_AGENT_URL", "")
	t.Setenv("LEVER_EXECUTION_TOKEN", "")
	f := newFixture(t)
	f.startLocalCLI()

	// Start a full_access Pi run to verify /agent-cli/nodes/{node}/{route...} rejects non-port-tunnel routes even under full_access.
	fullAgent := f.agent("pi")
	fullAgent.Profile.Permission = model.AgentPermissionFullAccess
	f.request("PUT", "/agents/"+fullAgent.ID, fullAgent, 200, &fullAgent)
	fullChat := f.chat(fullAgent)
	var fullStarted model.Run
	f.request("POST", "/messages", model.SendInput{
		CommandID: app.ID(),
		ChatID:    fullChat.ID,
		Operation: "topic",
		Text:      "[pi-question]",
		Selection: &model.Selection{Provider: "pi", Permission: "full_access"},
	}, 200, &fullStarted)
	fullActive := f.wait(fullStarted.ID, "waiting_user")
	fullTokenBytes, err := os.ReadFile(filepath.Join(f.root, "pi-execution-token"))
	fullToken := strings.TrimSpace(string(fullTokenBytes))
	if err != nil || fullToken == "" {
		t.Fatalf("missing full_access execution token: %v", err)
	}

	doAgent := func(method, path, token string, body []byte, extraHeaders map[string]string) *http.Response {
		t.Helper()
		var reader io.Reader
		if body != nil {
			reader = bytes.NewReader(body)
		}
		req, err := http.NewRequestWithContext(t.Context(), method, f.s.URL+path, reader)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		for k, v := range extraHeaders {
			req.Header.Set(k, v)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}

	// 1. HIGH-05: /agent-cli/nodes/{node}/{route...} must ONLY allow WebSocket ports/{port}/connect.
	for _, tc := range []struct {
		name    string
		path    string
		headers map[string]string
		want    int
	}{
		{"host-file forbidden", "/agent-cli/nodes/peer-1/host-file?path=/etc/passwd", nil, http.StatusForbidden},
		{"terminal forbidden even with ws", "/agent-cli/nodes/peer-1/agents/a1/terminal", map[string]string{"Upgrade": "websocket"}, http.StatusForbidden},
		{"remote desktop shell forbidden", "/agent-cli/nodes/peer-1/remote-desktop/shell", map[string]string{"Upgrade": "websocket"}, http.StatusForbidden},
		{"transfer read forbidden", "/agent-cli/nodes/peer-1/transfer/read?path=/etc/passwd", nil, http.StatusForbidden},
		{"overview forbidden", "/agent-cli/nodes/peer-1/overview", nil, http.StatusForbidden},
		{"events forbidden", "/agent-cli/nodes/peer-1/events", nil, http.StatusForbidden},
		{"port connect without websocket upgrade forbidden", "/agent-cli/nodes/peer-1/ports/8080/connect", nil, http.StatusForbidden},
		{"port 0 forbidden", "/agent-cli/nodes/peer-1/ports/0/connect", map[string]string{"Upgrade": "websocket"}, http.StatusForbidden},
		{"port 70000 forbidden", "/agent-cli/nodes/peer-1/ports/70000/connect", map[string]string{"Upgrade": "websocket"}, http.StatusForbidden},
		{"non-numeric port forbidden", "/agent-cli/nodes/peer-1/ports/abc/connect", map[string]string{"Upgrade": "websocket"}, http.StatusForbidden},
		// Valid WebSocket port tunnel route passes the route guard and reaches RouteNode (404 for unknown peer).
		{"valid ws port tunnel reaches RouteNode", "/agent-cli/nodes/unknown-peer/ports/8080/connect", map[string]string{"Upgrade": "websocket"}, http.StatusNotFound},
	} {
		res := doAgent(http.MethodGet, tc.path, fullToken, nil, tc.headers)
		resBody, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode != tc.want {
			t.Fatalf("%s (%s): status=%d body=%q, want %d", tc.name, tc.path, res.StatusCode, string(resBody), tc.want)
		}
	}

	// Stop the full_access run and start an interactive non-full_access Pi run for HIGH-06 checks.
	f.request("POST", "/runs/"+fullActive.ID+"/stop", nil, 200, nil)
	f.wait(fullActive.ID, "interrupted")
	_ = os.Remove(filepath.Join(f.root, "pi-execution-token"))

	askAgent := f.agent("pi")
	askChat := f.chat(askAgent)
	askActive := f.wait(f.send(askChat.ID, "topic", "", "[pi-question]").ID, "waiting_user")
	t.Cleanup(func() {
		f.request("POST", "/runs/"+askActive.ID+"/stop", nil, 200, nil)
	})
	askTokenBytes, err := os.ReadFile(filepath.Join(f.root, "pi-execution-token"))
	askToken := strings.TrimSpace(string(askTokenBytes))
	if err != nil || askToken == "" {
		t.Fatalf("missing interactive execution token: %v", err)
	}

	// 2. HIGH-06: ssh_test and cloud_providers with custom controlPlaneUrl must require write approval (not treated as read-only).
	var ssrfHits atomic.Int32
	ssrfTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ssrfHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer ssrfTarget.Close()

	assertRequiresApproval := func(name string, payload []byte, wantDetailSubstr string) {
		t.Helper()
		statusCh := make(chan int, 1)
		go func() {
			res := doAgent(http.MethodPost, "/agent-cli/remote", askToken, payload, nil)
			_ = res.Body.Close()
			statusCh <- res.StatusCode
		}()
		var approvalReq model.Request
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			var ov model.Overview
			f.request("GET", "/overview", nil, 200, &ov)
			for _, req := range ov.Requests {
				if req.RunID == askActive.ID && req.Status == "pending" && req.Kind == "approval" {
					approvalReq = req
					break
				}
			}
			if approvalReq.ID != "" {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		if approvalReq.ID == "" {
			t.Fatalf("%s: expected interactive approval request instead of read-only execution", name)
		}
		if wantDetailSubstr != "" && !strings.Contains(approvalReq.Detail, wantDetailSubstr) {
			t.Fatalf("%s: approval detail %q missing %q", name, approvalReq.Detail, wantDetailSubstr)
		}
		f.request("POST", "/requests/"+approvalReq.ID+"/answer", model.Answer{Allow: false, OptionID: "deny"}, 200, nil)
		if status := <-statusCh; status != http.StatusForbidden {
			t.Fatalf("%s: declined status=%d, want 403", name, status)
		}
	}

	assertRequiresApproval("ssh_test", []byte(`{"action":"ssh_test","ssh":{"host":"127.0.0.1"}}`), "ssh_test")
	assertRequiresApproval("cloud_providers custom controlPlaneUrl", []byte(`{"action":"cloud_providers","cloud":{"controlPlaneUrl":"`+ssrfTarget.URL+`"}}`), ssrfTarget.URL)
	if hits := ssrfHits.Load(); hits != 0 {
		t.Fatalf("custom controlPlaneUrl target was hit %d times before approval", hits)
	}

	// Normal read-only remote action ("status") still succeeds immediately without prompting.
	statusRes := doAgent(http.MethodPost, "/agent-cli/remote", askToken, []byte(`{"action":"status"}`), nil)
	statusRes.Body.Close()
	if statusRes.StatusCode != http.StatusOK {
		t.Fatalf("read-only remote status failed: %d", statusRes.StatusCode)
	}

	// Local IPC socket also enforces the port-tunnel-only restriction on /nodes/{node}/{route...}.
	ipcClient := &http.Client{
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return localipc.Dial(ctx, f.a.Store.Dir)
			},
		},
	}
	defer ipcClient.CloseIdleConnections()
	ipcReq, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://lever/nodes/peer-1/overview", nil)
	if err != nil {
		t.Fatal(err)
	}
	ipcReq.Header.Set(localipc.OperatorHeader, localipc.ReadOperatorToken(f.a.Store.Dir))
	ipcRes, err := ipcClient.Do(ipcReq)
	if err != nil {
		t.Fatal(err)
	}
	ipcRes.Body.Close()
	if ipcRes.StatusCode != http.StatusForbidden {
		t.Fatalf("local IPC /nodes/peer-1/overview status=%d, want 403", ipcRes.StatusCode)
	}
}

func TestHTMLPreviewBlocksSensitiveFilesAndHomeSiblings(t *testing.T) {
	f := newFixture(t)

	noRedirect := &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	doGet := func(client *http.Client, rawURL string, auth bool) (*http.Response, string) {
		t.Helper()
		req, err := http.NewRequest(http.MethodGet, rawURL, nil)
		if err != nil {
			t.Fatal(err)
		}
		if auth {
			req.Header.Set("Authorization", "Bearer "+f.s.Token)
		}
		req.Header.Set("Sec-Fetch-Dest", "iframe")
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(res.Body)
		res.Body.Close()
		return res, string(body)
	}

	writeFile := func(path, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	// 1. Workspace HTML preview blocks .git, .env*, credentials, and intra-workspace symlinks to them.
	writeFile(filepath.Join(f.root, "report.html"), "<!doctype html><h1>Report</h1>")
	writeFile(filepath.Join(f.root, "style.css"), "body{color:black}")
	writeFile(filepath.Join(f.root, ".env"), "SECRET_KEY=topsecret")
	writeFile(filepath.Join(f.root, ".env.local"), "LOCAL_SECRET=123")
	writeFile(filepath.Join(f.root, ".env.example"), "EXAMPLE_KEY=placeholder")
	writeFile(filepath.Join(f.root, ".git", "config"), "[core]\n\trepositoryformatversion = 0\n")
	writeFile(filepath.Join(f.root, ".ssh", "id_rsa"), "PRIVATE KEY")
	writeFile(filepath.Join(f.root, ".aws", "credentials"), "[default]\naws_secret_access_key=abc\n")
	writeFile(filepath.Join(f.root, "certs", "server.key"), "KEYDATA")
	if runtime.GOOS != "windows" {
		_ = os.Symlink(filepath.Join(f.root, ".env"), filepath.Join(f.root, "env-link.txt"))
		_ = os.Symlink(filepath.Join(f.root, ".git", "config"), filepath.Join(f.root, "git-link.txt"))
	}

	agent := f.agent("codex")
	wsRes, wsBody := doGet(http.DefaultClient, f.s.URL+"/api/agents/"+agent.ID+"/file?root=root&preview=html&path=report.html", true)
	if wsRes.StatusCode != http.StatusOK || !strings.Contains(wsBody, "<h1>Report</h1>") {
		t.Fatalf("workspace HTML preview failed: %d %q", wsRes.StatusCode, wsBody)
	}
	// Legitimate sibling CSS and .env.example remain accessible.
	for _, okRel := range []string{"./style.css", "./.env.example"} {
		target, _ := wsRes.Request.URL.Parse(okRel)
		r, _ := doGet(http.DefaultClient, target.String(), false)
		if r.StatusCode != http.StatusOK {
			t.Fatalf("workspace preview legitimate asset %s returned %d, want 200", okRel, r.StatusCode)
		}
	}
	// Sensitive files and directories return 404 (without directory 302 leaks).
	wsBlocked := []string{
		"./.env",
		"./.env.local",
		"./.git",
		"./.git/config",
		"./.ssh",
		"./.ssh/id_rsa",
		"./.aws/credentials",
		"./certs/server.key",
	}
	if runtime.GOOS != "windows" {
		wsBlocked = append(wsBlocked, "./env-link.txt", "./git-link.txt")
	}
	for _, rel := range wsBlocked {
		target, _ := wsRes.Request.URL.Parse(rel)
		r, _ := doGet(noRedirect, target.String(), false)
		if r.StatusCode != http.StatusNotFound {
			t.Fatalf("workspace preview sensitive asset %s returned %d, want 404", rel, r.StatusCode)
		}
	}

	// 2. Host HTML preview inside a normal directory blocks sensitive credentials, .git, .env*, and agent credential files.
	hostDir := t.TempDir()
	writeFile(filepath.Join(hostDir, "index.html"), "<!doctype html><h1>Host</h1>")
	writeFile(filepath.Join(hostDir, "app.css"), "h1{margin:0}")
	writeFile(filepath.Join(hostDir, ".env"), "HOST_SECRET=1")
	writeFile(filepath.Join(hostDir, ".env.production"), "PROD_SECRET=2")
	writeFile(filepath.Join(hostDir, ".git", "config"), "[core]")
	writeFile(filepath.Join(hostDir, ".ssh", "id_rsa"), "SSH_KEY")
	writeFile(filepath.Join(hostDir, ".aws", "credentials"), "AWS_KEY")

	hostRes, hostBody := doGet(http.DefaultClient, f.s.URL+"/api/host-file?preview=html&path="+url.QueryEscape(filepath.Join(hostDir, "index.html")), true)
	if hostRes.StatusCode != http.StatusOK || !strings.Contains(hostBody, "<h1>Host</h1>") {
		t.Fatalf("host HTML preview failed: %d %q", hostRes.StatusCode, hostBody)
	}
	cssURL, _ := hostRes.Request.URL.Parse("./app.css")
	if cssRes, _ := doGet(http.DefaultClient, cssURL.String(), false); cssRes.StatusCode != http.StatusOK {
		t.Fatalf("host HTML preview sibling app.css failed: %d", cssRes.StatusCode)
	}
	for _, rel := range []string{"./.env", "./.env.production", "./.git", "./.git/config", "./.ssh", "./.ssh/id_rsa", "./.aws/credentials"} {
		target, _ := hostRes.Request.URL.Parse(rel)
		r, _ := doGet(noRedirect, target.String(), false)
		if r.StatusCode != http.StatusNotFound {
			t.Fatalf("host preview sensitive asset %s returned %d, want 404", rel, r.StatusCode)
		}
	}

	// Agent credential files inside CLAUDE_CONFIG_DIR are blocked even when opening an HTML file in that dir.
	claudeDir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", claudeDir)
	writeFile(filepath.Join(claudeDir, "demo.html"), "<!doctype html><h1>Demo</h1>")
	writeFile(filepath.Join(claudeDir, ".credentials.json"), `{"token":"secret"}`)
	writeFile(filepath.Join(claudeDir, "settings.json"), `{"env":{"API_KEY":"secret"}}`)
	claudeRes, _ := doGet(http.DefaultClient, f.s.URL+"/api/host-file?preview=html&path="+url.QueryEscape(filepath.Join(claudeDir, "demo.html")), true)
	if claudeRes.StatusCode != http.StatusOK {
		t.Fatalf("claude dir demo.html preview failed: %d", claudeRes.StatusCode)
	}
	for _, rel := range []string{"./.credentials.json", "./settings.json"} {
		target, _ := claudeRes.Request.URL.Parse(rel)
		r, _ := doGet(noRedirect, target.String(), false)
		if r.StatusCode != http.StatusNotFound {
			t.Fatalf("host preview agent credential %s returned %d, want 404", rel, r.StatusCode)
		}
	}

	// 3. Opening an HTML file directly inside $HOME still loads sibling web assets
	// (CSS/JS/HTML) while blocking dotfiles, credentials, and non-web personal documents.
	fakeHome := t.TempDir()
	t.Setenv("HOME", fakeHome)
	t.Setenv("USERPROFILE", fakeHome)
	writeFile(filepath.Join(fakeHome, "report.html"), "<!doctype html><h1>Home Report</h1>")
	writeFile(filepath.Join(fakeHome, "style.css"), "body{color:blue}")
	writeFile(filepath.Join(fakeHome, "other.html"), "<!doctype html><p>other</p>")
	writeFile(filepath.Join(fakeHome, "notes.txt"), "private home note")
	writeFile(filepath.Join(fakeHome, ".zshrc"), "export SECRET=1")
	writeFile(filepath.Join(fakeHome, ".ssh", "id_rsa"), "HOME_SSH_KEY")
	writeFile(filepath.Join(fakeHome, ".claude", ".credentials.json"), `{"secret":true}`)

	homeRes, homeBody := doGet(http.DefaultClient, f.s.URL+"/api/host-file?preview=html&path="+url.QueryEscape("~/report.html"), true)
	if homeRes.StatusCode != http.StatusOK || !strings.Contains(homeBody, "<h1>Home Report</h1>") {
		t.Fatalf("$HOME report.html preview failed: %d %q", homeRes.StatusCode, homeBody)
	}
	for _, rel := range []string{"./style.css", "./other.html"} {
		target, _ := homeRes.Request.URL.Parse(rel)
		r, _ := doGet(noRedirect, target.String(), false)
		if r.StatusCode != http.StatusOK {
			t.Fatalf("$HOME preview should allow sibling web asset %s: status=%d, want 200", rel, r.StatusCode)
		}
	}
	for _, rel := range []string{"./notes.txt", "./.zshrc", "./.ssh/id_rsa", "./.claude/.credentials.json"} {
		target, _ := homeRes.Request.URL.Parse(rel)
		r, _ := doGet(noRedirect, target.String(), false)
		if r.StatusCode != http.StatusNotFound {
			t.Fatalf("$HOME preview leaked sensitive/personal sibling %s: status=%d, want 404", rel, r.StatusCode)
		}
	}
}

func TestHTMLPreviewAllowsHarmlessAncestorPathsAndEliminatesTraversalOracles(t *testing.T) {
	f := newFixture(t)

	noRedirect := &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	doGet := func(client *http.Client, rawURL string, auth bool) (*http.Response, string) {
		t.Helper()
		req, err := http.NewRequest(http.MethodGet, rawURL, nil)
		if err != nil {
			t.Fatal(err)
		}
		if auth {
			req.Header.Set("Authorization", "Bearer "+f.s.Token)
		}
		req.Header.Set("Sec-Fetch-Dest", "iframe")
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(res.Body)
		res.Body.Close()
		return res, string(body)
	}
	writeFile := func(path, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	// 1. Ancestor directories named .lever, RUNNER~1, or (on non-Windows) 2026:12
	// must NOT break HTML preview or sibling assets, while relative sensitive paths
	// (.git, .env, .ssh), symlink escapes, and ..%5c traversal remain blocked with 404.
	ancestors := []string{".lever", "RUNNER~1"}
	if runtime.GOOS != "windows" {
		ancestors = append(ancestors, "2026:12")
	}
	for _, anc := range ancestors {
		t.Run("ancestor_"+anc, func(t *testing.T) {
			base := t.TempDir()
			outsideDir := filepath.Join(base, anc, "outside-dir")
			writeFile(filepath.Join(outsideDir, "index.html"), "<!doctype html><h1>Outside</h1>")
			writeFile(filepath.Join(base, anc, "outside.txt"), "secret-outside")

			previewRoot := filepath.Join(base, anc, "preview-root")
			writeFile(filepath.Join(previewRoot, "index.html"), "<!doctype html><h1>OK "+anc+"</h1>")
			writeFile(filepath.Join(previewRoot, "app.css"), "body{color:green}")
			writeFile(filepath.Join(previewRoot, ".env"), "SECRET=1")
			writeFile(filepath.Join(previewRoot, ".git", "config"), "[core]")
			writeFile(filepath.Join(previewRoot, ".ssh", "id_rsa"), "PRIVATE")
			if runtime.GOOS != "windows" {
				if err := os.Symlink(outsideDir, filepath.Join(previewRoot, "escape-dir")); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(filepath.Join(base, anc, "outside.txt"), filepath.Join(previewRoot, "escape-file.txt")); err != nil {
					t.Fatal(err)
				}
			}

			// Host preview under ancestor path succeeds along with sibling assets.
			res, body := doGet(http.DefaultClient, f.s.URL+"/api/host-file?preview=html&path="+url.QueryEscape(filepath.Join(previewRoot, "index.html")), true)
			if res.StatusCode != http.StatusOK || !strings.Contains(body, "<h1>OK "+anc+"</h1>") {
				t.Fatalf("host preview under %s failed: %d %q", anc, res.StatusCode, body)
			}
			cssURL, _ := res.Request.URL.Parse("./app.css")
			if cssRes, cssBody := doGet(http.DefaultClient, cssURL.String(), false); cssRes.StatusCode != http.StatusOK || !strings.Contains(cssBody, "color:green") {
				t.Fatalf("host preview sibling app.css under %s failed: %d %q", anc, cssRes.StatusCode, cssBody)
			}

			// Extract base /p/{token}/ prefix to test raw traversal without client path normalization.
			basePreviewURL := res.Request.URL.Scheme + "://" + res.Request.URL.Host + strings.TrimSuffix(res.Request.URL.Path, "index.html")
			blockedRaw := []string{
				".env",
				".git",
				".git/config",
				".ssh",
				".ssh/id_rsa",
				"..%5coutside.txt",
				"..%5coutside-dir",
			}
			if runtime.GOOS != "windows" {
				blockedRaw = append(blockedRaw, "escape-dir", "escape-dir/index.html", "escape-file.txt")
			}
			for _, rawRel := range blockedRaw {
				r, _ := doGet(noRedirect, basePreviewURL+rawRel, false)
				if r.StatusCode != http.StatusNotFound {
					t.Fatalf("host preview under %s for %q returned %d (Location=%q), want 404 with no redirect oracle", anc, rawRel, r.StatusCode, r.Header.Get("Location"))
				}
			}

			// Workspace/local preview under the same ancestor path also works cleanly.
			var wsAgent model.Agent
			f.request("POST", "/agents", model.Agent{
				Name: "Ancestor Agent " + anc,
				Profile: model.Profile{
					Provider: "codex",
					Scope:    model.Scope{Roots: []model.Root{{ID: "root", Path: previewRoot}}},
				},
			}, 200, &wsAgent)
			wsRes, wsBody := doGet(http.DefaultClient, f.s.URL+"/api/agents/"+wsAgent.ID+"/file?root=root&preview=html&path=index.html", true)
			if wsRes.StatusCode != http.StatusOK || !strings.Contains(wsBody, "<h1>OK "+anc+"</h1>") {
				t.Fatalf("workspace preview under %s failed: %d %q", anc, wsRes.StatusCode, wsBody)
			}
			wsCSS, _ := wsRes.Request.URL.Parse("./app.css")
			if r, _ := doGet(http.DefaultClient, wsCSS.String(), false); r.StatusCode != http.StatusOK {
				t.Fatalf("workspace preview sibling app.css under %s failed: %d", anc, r.StatusCode)
			}
			wsBaseURL := wsRes.Request.URL.Scheme + "://" + wsRes.Request.URL.Host + strings.TrimSuffix(wsRes.Request.URL.Path, "index.html")
			for _, rawRel := range blockedRaw {
				r, _ := doGet(noRedirect, wsBaseURL+rawRel, false)
				if r.StatusCode != http.StatusNotFound {
					t.Fatalf("workspace preview under %s for %q returned %d (Location=%q), want 404", anc, rawRel, r.StatusCode, r.Header.Get("Location"))
				}
			}
		})
	}
}

func TestUninstallPluginClosesViewOriginAndPRWatchValidatesJSON(t *testing.T) {
	f := newFixture(t)

	// 1. Uninstalling a plugin must close its isolated view origin listener cleanly.
	dir := createNamedTestViewPlugin(t, "example.plugin-cleanup", "Cleanup Plugin")
	var installed model.Plugin
	f.request("POST", "/plugins", map[string]string{"directory": dir}, 200, &installed)

	var sess model.PluginViewSession
	f.request("POST", "/plugins/"+installed.ID+"/views/main/session", nil, 200, &sess)
	if res, err := http.Get(sess.Origin + "/__lever/bridge.js"); err != nil || res.StatusCode != http.StatusOK {
		t.Fatalf("expected plugin origin to serve bridge before uninstall: err=%v res=%v", err, res)
	} else {
		res.Body.Close()
	}

	f.request("DELETE", "/plugins/"+installed.ID, nil, 200, nil)

	originURL, err := url.Parse(sess.Origin)
	if err != nil {
		t.Fatal(err)
	}
	if conn, dialErr := net.DialTimeout("tcp", originURL.Host, 300*time.Millisecond); dialErr == nil {
		conn.Close()
		t.Fatalf("plugin origin %s remained listening after plugin uninstall", sess.Origin)
	}

	// 2. POST /api/sessions/{id}/pr/watch and /pr/send-fix must reject malformed/unknown/oversized JSON with 400
	// while allowing an empty body to pass JSON decoding (reaching session lookup -> 404 for unknown session).
	sessID := "nonexistent-session-id"
	postRaw := func(path, body string) int {
		t.Helper()
		var reader io.Reader
		if body != "" {
			reader = strings.NewReader(body)
		}
		req, err := http.NewRequest(http.MethodPost, f.s.URL+"/api"+path, reader)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+f.s.Token)
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	for _, ep := range []string{"/sessions/" + sessID + "/pr/watch", "/sessions/" + sessID + "/pr/send-fix"} {
		if code := postRaw(ep, ""); code != http.StatusNotFound {
			t.Fatalf("POST %s with empty body returned %d, want 404 (empty body must pass JSON decode)", ep, code)
		}
		for _, badBody := range []string{
			"{not-json",
			`{"unknownField":true}`,
			`{"url":"` + strings.Repeat("a", 40<<10) + `"}`,
		} {
			if code := postRaw(ep, badBody); code != http.StatusBadRequest {
				t.Fatalf("POST %s with invalid body len=%d returned %d, want 400", ep, len(badBody), code)
			}
		}
	}
}
