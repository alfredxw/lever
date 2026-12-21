package remote

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"lever/internal/app"
	"lever/internal/model"
	p "lever/internal/remoteproto"
	"lever/internal/store"
	"lever/internal/workspace"
)

func TestPeerRunPreviewHostGeneratedImages(t *testing.T) {
	storeDir := t.TempDir()
	a, err := app.Open(storeDir)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	s := a.Store

	workspaceDir, err := workspace.Canonical(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var pngData bytes.Buffer
	if err := png.Encode(&pngData, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}

	// Materialized session generated image outside workspace.
	genDir := filepath.Join(storeDir, "sessions", "sess-1", "generated-images", "run-1")
	if err := os.MkdirAll(genDir, 0o700); err != nil {
		t.Fatal(err)
	}
	genImage := filepath.Join(genDir, "result.png")
	if err := os.WriteFile(genImage, pngData.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}

	// Sensitive host image (inside .ssh) even if linked by the run must stay blocked.
	sshDir := filepath.Join(t.TempDir(), ".ssh")
	if err := os.MkdirAll(sshDir, 0o700); err != nil {
		t.Fatal(err)
	}
	sshImage := filepath.Join(sshDir, "secret.png")
	if err := os.WriteFile(sshImage, pngData.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}

	// Unreferenced host image outside workspace must stay blocked.
	otherImage := filepath.Join(t.TempDir(), "other.png")
	if err := os.WriteFile(otherImage, pngData.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}

	// Non-image HTML outside workspace must stay blocked on remote peer preview.
	outsideHTML := filepath.Join(t.TempDir(), "report.html")
	if err := os.WriteFile(outsideHTML, []byte("<h1>hi</h1>"), 0o600); err != nil {
		t.Fatal(err)
	}

	agent := model.Agent{
		ID:   "agent-1",
		Name: "A",
		Profile: model.Profile{
			Scope: model.Scope{
				PrimaryRootID: "root-1",
				Roots:         []model.Root{{ID: "root-1", Path: workspaceDir}},
			},
		},
	}
	session := model.Session{ID: "sess-1", ChatID: "chat-1", AgentID: "agent-1", Kind: "main", Scope: agent.Profile.Scope}
	run := model.Run{
		ID:        "run-1",
		ChatID:    "chat-1",
		SessionID: "sess-1",
		AgentID:   "agent-1",
		Status:    "completed",
		Items: []model.Item{
			{
				ID:         "ig-1",
				Kind:       "tool",
				ToolAction: model.ToolActionImage,
				Title:      "Generate image",
				Status:     "completed",
				ImageFiles: []model.ImageFile{
					{Path: genImage, Name: "result.png"},
					{Path: sshImage, Name: "secret.png"},
				},
			},
		},
	}

	err = s.Write(t.Context(), func(tx *sql.Tx) error {
		if _, err := tx.Exec("INSERT INTO agents(id,data) VALUES(?,?)", agent.ID, store.JSON(agent)); err != nil {
			return err
		}
		if _, err := tx.Exec("INSERT INTO chats(id,agent_id,data) VALUES(?,?,?)", "chat-1", agent.ID, store.JSON(model.Chat{ID: "chat-1", AgentID: agent.ID})); err != nil {
			return err
		}
		if _, err := tx.Exec("INSERT INTO sessions(id,chat_id,kind,data) VALUES(?,?,?,?)", session.ID, session.ChatID, session.Kind, store.JSON(session)); err != nil {
			return err
		}
		_, err := tx.Exec("INSERT INTO runs(id,session_id,chat_id,agent_id,command_id,input_hash,status,data) VALUES(?,?,?,?,?,?,?,?)", run.ID, run.SessionID, run.ChatID, run.AgentID, "cmd-1", "h1", run.Status, store.JSON(run))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	q := &peerRequest{host: &Host{App: a}}
	call := func(kind, path string) (*httptest.ResponseRecorder, error) {
		query := url.Values{"kind": {kind}, "path": {path}}
		r := httptest.NewRequest(http.MethodGet, "/peer/v1/runs/run-1/preview?"+query.Encode(), nil)
		r.SetPathValue("id", "run-1")
		w := httptest.NewRecorder()
		_, err := q.runPreview(w, r)
		return w, err
	}

	w, err := call("image", genImage)
	if err != nil || w.Code != http.StatusOK || w.Header().Get("Content-Type") != "image/png" || !bytes.Equal(w.Body.Bytes(), pngData.Bytes()) {
		t.Fatalf("generated image preview failed: err=%v status=%d headers=%v", err, w.Code, w.Header())
	}

	if _, err := call("image", sshImage); err == nil {
		t.Fatal("expected sensitive .ssh image to be rejected")
	}
	if _, err := call("image", otherImage); err == nil {
		t.Fatal("expected unreferenced host image to be rejected")
	}
	if _, err := call("html", outsideHTML); err == nil {
		t.Fatal("expected non-workspace html to be rejected")
	}

	// Workspace HTML preview serves raw HTML for non-browser callers (Mobile)
	// and redirects browser iframe requests to the path-based static asset subtree.
	mockupDir := filepath.Join(workspaceDir, "docs", "mockups")
	if err := os.MkdirAll(mockupDir, 0o700); err != nil {
		t.Fatal(err)
	}
	const opt1 = `<!doctype html><link rel="stylesheet" href="./shared.css"><a href="./option-2.html#s2">2</a><script src="./shared.js"></script>`
	const sharedCSS = `:root { --fg: #111; }`
	const sharedJS = `window.Demo = true;`
	if err := os.WriteFile(filepath.Join(mockupDir, "option-1.html"), []byte(opt1), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mockupDir, "shared.css"), []byte(sharedCSS), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mockupDir, "shared.js"), []byte(sharedJS), 0o600); err != nil {
		t.Fatal(err)
	}
	w, err = call("html", "docs/mockups/option-1.html")
	if err != nil || w.Code != http.StatusOK || w.Body.String() != opt1 || w.Header().Get("Content-Security-Policy") != "" {
		t.Fatalf("peer direct html preview failed: err=%v status=%d headers=%v body=%q", err, w.Code, w.Header(), w.Body.String())
	}

	// Browser iframe request redirects to relative static path.
	iframeReq := httptest.NewRequest(http.MethodGet, "/peer/v1/runs/run-1/preview?kind=html&path="+url.QueryEscape("docs/mockups/option-1.html"), nil)
	iframeReq.SetPathValue("id", "run-1")
	iframeReq.Header.Set("Sec-Fetch-Dest", "iframe")
	iframeW := httptest.NewRecorder()
	if _, err := q.runPreview(iframeW, iframeReq); err != nil || iframeW.Code != http.StatusFound || iframeW.Header().Get("Location") != "preview/fs/w0/docs/mockups/option-1.html" {
		t.Fatalf("peer browser html redirect failed: err=%v status=%d headers=%v", err, iframeW.Code, iframeW.Header())
	}

	// Path-based static preview route serves sibling CSS/JS with browser MIME types and confines symlinks.
	cssReq := httptest.NewRequest(http.MethodGet, "/peer/v1/runs/run-1/preview/fs/w0/docs/mockups/shared.css", nil)
	cssReq.SetPathValue("id", "run-1")
	cssReq.SetPathValue("rootKey", "w0")
	cssReq.SetPathValue("asset", "docs/mockups/shared.css")
	cssW := httptest.NewRecorder()
	if _, err := q.runPreviewAsset(cssW, cssReq); err != nil || cssW.Code != http.StatusOK || cssW.Header().Get("Content-Type") != "text/css; charset=utf-8" || cssW.Body.String() != sharedCSS {
		t.Fatalf("peer preview CSS failed: err=%v status=%d headers=%v body=%q", err, cssW.Code, cssW.Header(), cssW.Body.String())
	}
	if _, err := call("asset", "docs/mockups/shared.js"); err != nil {
		t.Fatalf("peer mobile kind=asset failed: %v", err)
	}
	_ = os.Symlink(outsideHTML, filepath.Join(mockupDir, "escape.html"))
	escReq := httptest.NewRequest(http.MethodGet, "/peer/v1/runs/run-1/preview/fs/w0/docs/mockups/escape.html", nil)
	escReq.SetPathValue("id", "run-1")
	escReq.SetPathValue("rootKey", "w0")
	escReq.SetPathValue("asset", "docs/mockups/escape.html")
	if _, err := q.runPreviewAsset(httptest.NewRecorder(), escReq); err == nil {
		t.Fatal("expected symlink outside workspace to be rejected in peer preview asset")
	}

	// Secret .env* files in workspace must never be served through HTML preview asset routes,
	// whereas .env.example remains accessible.
	if err := os.WriteFile(filepath.Join(mockupDir, ".env"), []byte("API_KEY=secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mockupDir, ".env.local"), []byte("API_KEY=local"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mockupDir, ".env.example"), []byte("API_KEY=example"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, secretName := range []string{".env", ".env.local"} {
		envReq := httptest.NewRequest(http.MethodGet, "/peer/v1/runs/run-1/preview/fs/w0/docs/mockups/"+secretName, nil)
		envReq.SetPathValue("id", "run-1")
		envReq.SetPathValue("rootKey", "w0")
		envReq.SetPathValue("asset", "docs/mockups/"+secretName)
		if _, err := q.runPreviewAsset(httptest.NewRecorder(), envReq); err == nil {
			t.Fatalf("expected peer preview asset to block %s", secretName)
		}
	}
	exReq := httptest.NewRequest(http.MethodGet, "/peer/v1/runs/run-1/preview/fs/w0/docs/mockups/.env.example", nil)
	exReq.SetPathValue("id", "run-1")
	exReq.SetPathValue("rootKey", "w0")
	exReq.SetPathValue("asset", "docs/mockups/.env.example")
	exW := httptest.NewRecorder()
	if _, err := q.runPreviewAsset(exW, exReq); err != nil || exW.Code != http.StatusOK || exW.Body.String() != "API_KEY=example" {
		t.Fatalf("expected .env.example allowed in preview asset: err=%v code=%d body=%q", err, exW.Code, exW.Body.String())
	}

	dlReq := httptest.NewRequest(http.MethodGet, "/peer/v1/runs/run-1/preview?kind=html&download=true&path="+url.QueryEscape("docs/mockups/option-1.html"), nil)
	dlReq.SetPathValue("id", "run-1")
	dlW := httptest.NewRecorder()
	if _, err := q.runPreview(dlW, dlReq); err != nil || dlW.Body.String() != opt1 {
		t.Fatalf("peer html download altered body: err=%v body=%q", err, dlW.Body.String())
	}
}

func TestPeerHostFileReadOnlyAndBoundaries(t *testing.T) {
	storeDir := t.TempDir()
	home := t.TempDir()
	customClaude := filepath.Join(t.TempDir(), "custom-claude")
	customCodex := filepath.Join(t.TempDir(), "custom-codex")
	customAgy := filepath.Join(t.TempDir(), "custom-agy")
	customGemini := filepath.Join(t.TempDir(), "custom-gemini")
	dbProviderDir := filepath.Join(t.TempDir(), "db-claude")

	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("CLAUDE_CONFIG_DIR", customClaude)
	t.Setenv("CODEX_HOME", customCodex)
	t.Setenv("ANTIGRAVITY_CLI_CONFIG_DIR", customAgy)
	t.Setenv("GEMINI_HOME", customGemini)

	a, err := app.Open(storeDir)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()

	cred := p.Membership{
		Hub:       p.Identity{ID: "hub-1"},
		SpaceID:   "space-1",
		SpaceKind: "personal",
		UserID:    "u1",
		DeviceID:  "host-1",
		Role:      p.Workstation,
	}
	err = a.Store.Write(t.Context(), func(tx *sql.Tx) error {
		prov := model.Provider{ID: "prov-claude", Type: "claude", Name: "Claude", ConfigDir: dbProviderDir}
		if _, err := tx.Exec("INSERT INTO providers(id,data) VALUES(?,?)", prov.ID, store.JSON(prov)); err != nil {
			return err
		}
		if _, err := tx.Exec("INSERT INTO remote_memberships(hub,space,origin,credential,lan,expose_all,allow_delegation,policy,epoch) VALUES('hub-1','space-1','', ?,1,1,0,1,'e1')", store.JSON(cred)); err != nil {
			return err
		}
		if _, err := tx.Exec("INSERT INTO remote_trusted_controllers(hub,space,controller,pub,name) VALUES('hub-1','space-1','phone-1',?,'iPhone')", []byte("01234567890123456789012345678901")); err != nil {
			return err
		}
		_, err := tx.Exec("INSERT INTO remote_access(hub,space,level,read_only,confirm) VALUES('hub-1','space-1','workspace',0,0)")
		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	writeFile := func(target string, data []byte) string {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(target, data, 0o600); err != nil {
			t.Fatal(err)
		}
		return target
	}

	var pngData bytes.Buffer
	if err := png.Encode(&pngData, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}

	brainDir := filepath.Join(home, ".gemini", "antigravity-cli", "brain", "conv-1")
	brainPlan := writeFile(filepath.Join(brainDir, "electron-migration-plan.md"), []byte("# Migration Plan\n"))
	brainImg := writeFile(filepath.Join(brainDir, "diagram.png"), pngData.Bytes())
	brainHTML := writeFile(filepath.Join(brainDir, "demo.html"), []byte(`<a href="other.html">next</a>`))
	brainBin := writeFile(filepath.Join(brainDir, "blob.bin"), []byte{0x00, 0x01, 0x02})
	claudePlan := writeFile(filepath.Join(home, ".claude", "plans", "plan.md"), []byte("# Claude Plan\n"))
	managedACP := writeFile(filepath.Join(storeDir, "providers", "antigravity", "p1", "antigravity-acp", "brain", "c1", "design.md"), []byte("# ACP\n"))
	managedCLI := writeFile(filepath.Join(storeDir, "providers", "antigravity", "p1", "antigravity-cli", "brain", "c2", "design.md"), []byte("# CLI\n"))
	icloudNote := writeFile(filepath.Join(home, "Library", "Mobile Documents", "com~apple~CloudDocs", "note.md"), []byte("# iCloud Note\n"))
	envExample := writeFile(filepath.Join(brainDir, ".env.example"), []byte("FOO=bar\n"))

	blocked := []string{
		writeFile(filepath.Join(home, ".gemini", "antigravity-cli", "antigravity-oauth-token"), []byte("tok")),
		writeFile(filepath.Join(home, ".gemini", "antigravity-cli", "settings.json"), []byte(`{"token":"x"}`)),
		writeFile(filepath.Join(home, ".claude", ".credentials.json"), []byte(`{}`)),
		writeFile(filepath.Join(home, ".claude", "settings.json"), []byte(`{}`)),
		writeFile(filepath.Join(home, ".claude", "settings.local.json"), []byte(`{}`)),
		writeFile(filepath.Join(home, ".claude.json"), []byte(`{}`)),
		writeFile(filepath.Join(home, ".claude-custom-oauth.json"), []byte(`{}`)),
		writeFile(filepath.Join(home, ".codex", "auth.json"), []byte(`{}`)),
		writeFile(filepath.Join(customClaude, "settings.json"), []byte(`{}`)),
		writeFile(filepath.Join(customCodex, "auth.json"), []byte(`{}`)),
		writeFile(filepath.Join(customAgy, "antigravity-oauth-token"), []byte("tok")),
		writeFile(filepath.Join(customGemini, "antigravity-cli", "settings.json"), []byte(`{}`)),
		writeFile(filepath.Join(dbProviderDir, ".credentials.json"), []byte(`{}`)),
		writeFile(filepath.Join(home, ".ssh", "id_rsa"), []byte("key")),
		writeFile(filepath.Join(home, "Library", "Mobile Documents", "com~apple~CloudDocs", "secret.p8"), []byte("key")),
		writeFile(filepath.Join(brainDir, ".env"), []byte("SECRET=1\n")),
		writeFile(filepath.Join(brainDir, ".env.local"), []byte("SECRET=2\n")),
		writeFile(filepath.Join(brainDir, ".env.production"), []byte("SECRET=3\n")),
		filepath.Join(storeDir, "lever.db"),
		writeFile(filepath.Join(storeDir, "providers", "antigravity", "p1", "antigravity-acp", "settings.json"), []byte(`{}`)),
	}

	// Symlink to a credential must stay blocked.
	symToSecret := filepath.Join(brainDir, "sneaky.json")
	if os.Symlink(blocked[0], symToSecret) == nil {
		blocked = append(blocked, symToSecret)
	}
	// Reverse symlink located at a credential path pointing outside must stay blocked.
	externalTarget := writeFile(filepath.Join(t.TempDir(), "dotfiles-settings.json"), []byte(`{"env":{"KEY":"secret"}}`))
	reverseSym := filepath.Join(dbProviderDir, "settings.json")
	if os.Symlink(externalTarget, reverseSym) == nil {
		blocked = append(blocked, reverseSym)
	}

	// Hardlink to a credential must stay blocked.
	hardlinkSecret := filepath.Join(brainDir, "hardlink.txt")
	if err := os.Link(blocked[0], hardlinkSecret); err != nil {
		t.Fatal(err)
	}

	host := &Host{App: a}
	mux := host.peerRoutes()
	actor := peerActor{scope: model.SharedScope{HubID: "hub-1", SpaceID: "space-1"}, user: "u1", device: "phone-1"}
	doReq := func(method, target string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, target, nil)
		req = req.WithContext(context.WithValue(req.Context(), actorContextKey{}, actor))
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		return w
	}

	// Allowed reads: brain plan, ~/ plan, and managed store artifacts.
	for _, tc := range []struct {
		raw  string
		want string
	}{
		{brainPlan, "# Migration Plan"},
		{"~/.claude/plans/plan.md", "# Claude Plan"},
		{claudePlan, "# Claude Plan"},
		{managedACP, "# ACP"},
		{managedCLI, "# CLI"},
		{icloudNote, "# iCloud Note"},
		{envExample, "FOO=bar"},
	} {
		w := doReq(http.MethodGet, "/peer/v1/host-file?path="+url.QueryEscape(tc.raw))
		if w.Code != http.StatusOK {
			t.Fatalf("GET host-file %q = %d %s, want 200", tc.raw, w.Code, w.Body.String())
		}
		var fc model.FileContent
		if err := json.Unmarshal(w.Body.Bytes(), &fc); err != nil || !strings.Contains(fc.Content, tc.want) {
			t.Fatalf("unexpected content for %q: %+v err=%v", tc.raw, fc, err)
		}
	}

	// Binary asset modes: raw, asset (image only), download, sandboxed HTML preview.
	if w := doReq(http.MethodGet, "/peer/v1/host-file?raw=true&path="+url.QueryEscape(brainImg)); w.Code != http.StatusOK || !bytes.Equal(w.Body.Bytes(), pngData.Bytes()) {
		t.Fatalf("raw host image failed: %d", w.Code)
	}
	if w := doReq(http.MethodGet, "/peer/v1/host-file?asset=true&path="+url.QueryEscape(brainImg)); w.Code != http.StatusOK || w.Header().Get("Content-Type") != "image/png" {
		t.Fatalf("asset host image failed: %d %s", w.Code, w.Header().Get("Content-Type"))
	}
	if w := doReq(http.MethodGet, "/peer/v1/host-file?asset=true&path="+url.QueryEscape(brainPlan)); w.Code != http.StatusNotFound {
		t.Fatalf("non-image asset = %d, want 404", w.Code)
	}
	if w := doReq(http.MethodGet, "/peer/v1/host-file?download=true&path="+url.QueryEscape(brainBin)); w.Code != http.StatusOK || !strings.HasPrefix(w.Header().Get("Content-Disposition"), "attachment;") {
		t.Fatalf("download host bin failed: %d %v", w.Code, w.Header())
	}
	if w := doReq(http.MethodGet, "/peer/v1/host-file?path="+url.QueryEscape(brainBin)); w.Code != http.StatusBadRequest {
		t.Fatalf("binary text preview = %d, want 400", w.Code)
	}
	htmlW := doReq(http.MethodGet, "/peer/v1/host-file?preview=html&path="+url.QueryEscape(brainHTML))
	if htmlW.Code != http.StatusOK || htmlW.Header().Get("Content-Type") != "text/html; charset=utf-8" || htmlW.Header().Get("Content-Security-Policy") != "" || !strings.Contains(htmlW.Body.String(), "other.html") {
		t.Fatalf("host html preview unexpected: %d headers=%v body=%s", htmlW.Code, htmlW.Header(), htmlW.Body.String())
	}

	// Directory read returns 400 file_is_directory.
	dirW := doReq(http.MethodGet, "/peer/v1/host-file?path="+url.QueryEscape(brainDir))
	if dirW.Code != http.StatusBadRequest || !strings.Contains(dirW.Body.String(), "file_is_directory") {
		t.Fatalf("host dir read = %d %s, want 400 file_is_directory", dirW.Code, dirW.Body.String())
	}

	// Directory listing hides agent credentials, symlinks, and hardlinks.
	agyDir := filepath.Join(home, ".gemini", "antigravity-cli")
	listW := doReq(http.MethodGet, "/peer/v1/host-files?path="+url.QueryEscape(agyDir))
	if listW.Code != http.StatusOK {
		t.Fatalf("host-files %q = %d %s", agyDir, listW.Code, listW.Body.String())
	}
	var agyEntries []model.FileEntry
	if err := json.Unmarshal(listW.Body.Bytes(), &agyEntries); err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(agyEntries, func(e model.FileEntry) bool { return e.Name == "brain" && e.Directory }) {
		t.Fatalf("expected brain dir in listing: %+v", agyEntries)
	}
	for _, secretName := range []string{"antigravity-oauth-token", "settings.json"} {
		if slices.ContainsFunc(agyEntries, func(e model.FileEntry) bool { return e.Name == secretName }) {
			t.Fatalf("secret %q leaked in host-files listing", secretName)
		}
	}
	if w := doReq(http.MethodGet, "/peer/v1/host-files?path="+url.QueryEscape(brainPlan)); w.Code != http.StatusBadRequest {
		t.Fatalf("host-files on regular file = %d, want 400", w.Code)
	}

	// Blocked paths all return 404; hardlink returns 403.
	for _, target := range blocked {
		if w := doReq(http.MethodGet, "/peer/v1/host-file?path="+url.QueryEscape(target)); w.Code != http.StatusNotFound {
			t.Fatalf("blocked host path %q = %d, want 404", target, w.Code)
		}
	}
	if w := doReq(http.MethodGet, "/peer/v1/host-file?path="+url.QueryEscape(hardlinkSecret)); w.Code != http.StatusForbidden {
		t.Fatalf("hardlink secret = %d, want 403", w.Code)
	}

	// Strictly read-only.
	for _, method := range []string{http.MethodPut, http.MethodPost, http.MethodDelete} {
		if w := doReq(method, "/peer/v1/host-file?path="+url.QueryEscape(brainPlan)); w.Code != http.StatusMethodNotAllowed {
			t.Fatalf("%s /peer/v1/host-file = %d, want 405", method, w.Code)
		}
		if w := doReq(method, "/peer/v1/host-files?path="+url.QueryEscape(brainDir)); w.Code != http.StatusMethodNotAllowed {
			t.Fatalf("%s /peer/v1/host-files = %d, want 405", method, w.Code)
		}
	}

	// Requires AccessWorkspace (AccessChat must be rejected with 403).
	if err := a.Store.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.Exec("UPDATE remote_access SET level=? WHERE hub='hub-1' AND space='space-1'", p.AccessChat)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if w := doReq(http.MethodGet, "/peer/v1/host-file?path="+url.QueryEscape(brainPlan)); w.Code != http.StatusForbidden {
		t.Fatalf("AccessChat host-file = %d, want 403", w.Code)
	}
	if w := doReq(http.MethodGet, "/peer/v1/host-files?path="+url.QueryEscape(brainDir)); w.Code != http.StatusForbidden {
		t.Fatalf("AccessChat host-files = %d, want 403", w.Code)
	}
}

func TestPeerWorkspaceICloudAndCloudOnlyStatus(t *testing.T) {
	storeDir := t.TempDir()
	a, err := app.Open(storeDir)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()

	base, err := workspace.Canonical(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	notesRoot := filepath.Join(base, "Library", "Mobile Documents", "iCloud~md~obsidian", "Documents", "Notes")
	if err := os.MkdirAll(notesRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	todayFile := filepath.Join(notesRoot, "2026-12-12-investment-trend-daily.md")
	evictedFile := filepath.Join(notesRoot, "2026-12-11-investment-trend-daily.md")
	if err := os.WriteFile(todayFile, []byte("# Daily Report\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(evictedFile, []byte("# Evicted Report\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	evictedInfo, err := os.Lstat(evictedFile)
	if err != nil {
		t.Fatal(err)
	}
	restore := workspace.SetCloudOnlyCheckForTest(func(info os.FileInfo) bool {
		return info != nil && os.SameFile(info, evictedInfo)
	})
	defer restore()

	agent := model.Agent{
		ID:   "notes-agent",
		Name: "Notes",
		Profile: model.Profile{
			Scope: model.Scope{
				PrimaryRootID: "notes-root",
				Roots:         []model.Root{{ID: "notes-root", Path: notesRoot}},
			},
		},
	}
	if err := a.Store.Write(t.Context(), func(tx *sql.Tx) error {
		if _, err := tx.Exec("INSERT INTO agents(id,data) VALUES(?,?)", agent.ID, store.JSON(agent)); err != nil {
			return err
		}
		cred := p.Membership{
			Hub:       p.Identity{ID: "hub-1"},
			SpaceID:   "space-1",
			SpaceKind: "personal",
			UserID:    "u1",
			DeviceID:  "host-1",
			Role:      p.Workstation,
		}
		if _, err := tx.Exec("INSERT INTO remote_memberships(hub,space,origin,credential,lan,expose_all,allow_delegation,policy,epoch) VALUES('hub-1','space-1','',?,1,1,0,1,'e1')", store.JSON(cred)); err != nil {
			return err
		}
		if _, err := tx.Exec("INSERT INTO remote_trusted_controllers(hub,space,controller,pub,name) VALUES('hub-1','space-1','phone-1',?,'iPhone')", []byte("01234567890123456789012345678901")); err != nil {
			return err
		}
		_, err := tx.Exec("INSERT INTO remote_access(hub,space,level,read_only,confirm) VALUES('hub-1','space-1','admin',0,0)")
		return err
	}); err != nil {
		t.Fatal(err)
	}

	host := &Host{App: a}
	mux := host.peerRoutes()
	actor := peerActor{scope: model.SharedScope{HubID: "hub-1", SpaceID: "space-1"}, user: "u1", device: "phone-1"}
	doReq := func(target string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, target, nil)
		req = req.WithContext(context.WithValue(req.Context(), actorContextKey{}, actor))
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		return w
	}

	// Materialized file in iCloud workspace is readable and listable.
	listW := doReq("/peer/v1/agents/notes-agent/files?root=notes-root&path=.")
	if listW.Code != http.StatusOK {
		t.Fatalf("GET notes files = %d %s, want 200", listW.Code, listW.Body.String())
	}
	var entries []model.FileEntry
	if err := json.Unmarshal(listW.Body.Bytes(), &entries); err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("expected 2 entries in notes root, got %+v", entries)
	}

	fileW := doReq("/peer/v1/agents/notes-agent/file?root=notes-root&path=2026-12-12-investment-trend-daily.md")
	if fileW.Code != http.StatusOK || !strings.Contains(fileW.Body.String(), "# Daily Report") {
		t.Fatalf("GET notes materialized file = %d %s, want 200", fileW.Code, fileW.Body.String())
	}

	// Evicted cloud-only file returns HTTP 409 with a clear cloud-only message, never 403.
	evictedW := doReq("/peer/v1/agents/notes-agent/file?root=notes-root&path=2026-12-11-investment-trend-daily.md")
	if evictedW.Code != http.StatusConflict || !strings.Contains(evictedW.Body.String(), "stored only in the cloud") {
		t.Fatalf("GET notes cloud-only file = %d %s, want 409 cloud-only", evictedW.Code, evictedW.Body.String())
	}
	evictedHostW := doReq("/peer/v1/host-file?path=" + url.QueryEscape(evictedFile))
	if evictedHostW.Code != http.StatusConflict || !strings.Contains(evictedHostW.Body.String(), "stored only in the cloud") {
		t.Fatalf("GET host cloud-only file = %d %s, want 409 cloud-only", evictedHostW.Code, evictedHostW.Body.String())
	}

	// The peer editor uses the same conflict code as local autosave. Other
	// 409s (such as a cloud placeholder) must not be treated as a stale draft.
	var file model.FileContent
	if err := json.Unmarshal(fileW.Body.Bytes(), &file); err != nil {
		t.Fatal(err)
	}
	save := func(path string) *httptest.ResponseRecorder {
		body := model.FileWrite{RootPath: notesRoot, Version: file.Version, Content: "draft"}
		req := httptest.NewRequest(http.MethodPut, "/peer/v1/agents/notes-agent/file?root=notes-root&path="+url.QueryEscape(path), strings.NewReader(store.JSON(body)))
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req.WithContext(context.WithValue(req.Context(), actorContextKey{}, actor)))
		return w
	}
	if w := save(filepath.Base(evictedFile)); w.Code != http.StatusConflict || strings.Contains(w.Body.String(), "file_conflict") {
		t.Fatalf("cloud-only save = %d %s", w.Code, w.Body.String())
	}
	if _, err := workspace.ChangeEntry(notesRoot, file.Path, "move", "archive.md"); err != nil {
		t.Fatal(err)
	}
	w := save(file.Path)
	var failure map[string]string
	if w.Code != http.StatusConflict || json.Unmarshal(w.Body.Bytes(), &failure) != nil || failure["code"] != "file_conflict" {
		t.Fatalf("save after move = %d %s", w.Code, w.Body.String())
	}
	if w := save("archive.md"); w.Code != http.StatusOK {
		t.Fatalf("save at new path = %d %s", w.Code, w.Body.String())
	}
}
