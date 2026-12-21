package httpapi_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"lever/internal/model"
)

func createTestViewPlugin(t *testing.T, withStorage bool) string {
	t.Helper()
	dir := t.TempDir()
	uiDir := filepath.Join(dir, "ui")
	binDir := filepath.Join(dir, "bin")
	if err := os.MkdirAll(uiDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(binDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(uiDir, "index.html"), []byte(`<!doctype html><html><head><link rel="stylesheet" href="/__lever/theme.css"><script src="/__lever/bridge.js"></script></head><body><h1>Desk</h1><script src="./app.js"></script></body></html>`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(uiDir, "app.js"), []byte(`console.log("loaded");`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(uiDir, ".env"), []byte(`SECRET=1`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(uiDir, "icon.svg"), []byte(`<svg viewBox="0 0 24 24" fill="#123456"><circle cx="12" cy="12" r="8"/></svg>`), 0600); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\ncat | awk '{print \"{\\\"data\\\":{\\\"echo\\\":\" $0 \"}}\"}'\n"
	if err := os.WriteFile(filepath.Join(binDir, "handler"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	perms := []string{"agents:read", "chat:compose"}
	if withStorage {
		perms = append(perms, "storage:plugin")
	}
	manifest := model.PluginManifest{
		ManifestVersion: 1,
		ID:              "example.research-desk",
		Name:            "Research Desk",
		Version:         "1.0.0",
		Description:     "Test view plugin",
		Contributes: model.PluginContributions{
			Views: []model.ViewContribution{
				{
					ID:             "desk",
					Title:          "Research",
					Surface:        "primary",
					Icon:           "ui/icon.svg",
					Entry:          "ui/index.html",
					Backend:        &model.ViewBackend{Driver: "action-stdio-v1", Command: "bin/handler"},
					Permissions:    perms,
					ConnectOrigins: []string{"https://api.example.com"},
				},
				{
					ID:          "panel",
					Title:       "Tab Panel",
					Surface:     "workspaceTab",
					Icon:        "sparkles",
					Entry:       "ui/index.html",
					Permissions: []string{"agents:read"},
				},
			},
		},
	}
	data, _ := json.Marshal(manifest)
	if err := os.WriteFile(filepath.Join(dir, "lever-plugin.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestPluginViewsIsolationActionsStorageAndLifecycle(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script backend test")
	}
	f := newFixture(t)
	dir := createTestViewPlugin(t, true)

	var installed model.Plugin
	f.request("POST", "/plugins", map[string]string{"directory": dir}, 200, &installed)
	if len(installed.Manifest.Contributes.Views) != 2 {
		t.Fatalf("expected 2 views, got %+v", installed.Manifest.Contributes.Views)
	}

	// Custom monochrome SVG icon endpoint
	var iconResp struct {
		SVG string `json:"svg"`
	}
	f.request("GET", "/plugins/"+installed.ID+"/views/desk/icon", nil, 200, &iconResp)
	if !strings.Contains(iconResp.SVG, `fill="currentColor"`) || strings.Contains(iconResp.SVG, "#123456") {
		t.Fatalf("icon was not monochrome sanitized: %s", iconResp.SVG)
	}

	// Mint isolated session
	var sess model.PluginViewSession
	f.request("POST", "/plugins/"+installed.ID+"/views/desk/session", nil, 200, &sess)
	if sess.Origin == "" || sess.Origin == f.s.URL || sess.Token == "" || sess.Nonce == "" {
		t.Fatalf("session did not isolate origin: %+v (main=%s)", sess, f.s.URL)
	}

	// Main page CSP includes frame-src for isolated loopback plugin views & previews
	mainRes, err := http.Get(f.s.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	mainRes.Body.Close()
	if csp := mainRes.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "frame-src 'self' http://127.0.0.1:*") {
		t.Fatalf("main page CSP missing isolated loopback frame-src: %s", csp)
	}

	// Fetch entry HTML as iframe and verify CSP with connectOrigins & frame-ancestors
	req, _ := http.NewRequest("GET", sess.URL, nil)
	req.Header.Set("Sec-Fetch-Dest", "iframe")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != 200 || !strings.Contains(string(body), "<h1>Desk</h1>") {
		t.Fatalf("unexpected entry response %d: %s", res.StatusCode, string(body))
	}
	csp := res.Header.Get("Content-Security-Policy")
	if !strings.Contains(csp, "connect-src 'self' https://api.example.com") || !strings.Contains(csp, "frame-ancestors "+f.s.URL) {
		t.Fatalf("unexpected view CSP: %s", csp)
	}

	// Opening the HTML or active SVG directly as top-level document gets sandboxed with no scripts
	for _, target := range []string{
		sess.URL,
		sess.Origin + "/v/" + sess.Token + "/icon.svg",
	} {
		docReq, _ := http.NewRequest("GET", target, nil)
		docReq.Header.Set("Sec-Fetch-Dest", "document")
		docRes, err := http.DefaultClient.Do(docReq)
		if err != nil {
			t.Fatal(err)
		}
		docRes.Body.Close()
		if docCSP := docRes.Header.Get("Content-Security-Policy"); !strings.HasPrefix(docCSP, "sandbox; default-src 'none'") {
			t.Fatalf("top-level document %s was not strictly sandboxed: %s", target, docCSP)
		}
	}

	// SVG fetched as an <img> remains sandboxed while keeping inline style support
	imgReq, _ := http.NewRequest("GET", sess.Origin+"/v/"+sess.Token+"/icon.svg", nil)
	imgReq.Header.Set("Sec-Fetch-Dest", "image")
	imgRes, err := http.DefaultClient.Do(imgReq)
	if err != nil {
		t.Fatal(err)
	}
	imgRes.Body.Close()
	if imgRes.StatusCode != 200 || !strings.HasPrefix(imgRes.Header.Get("Content-Security-Policy"), "sandbox; default-src 'none'") {
		t.Fatalf("svg image response unexpected: status=%d csp=%s", imgRes.StatusCode, imgRes.Header.Get("Content-Security-Policy"))
	}

	// Sibling JS and built-in bridge/theme are served on the isolated origin
	for _, path := range []string{
		sess.Origin + "/v/" + sess.Token + "/app.js",
		sess.Origin + "/__lever/bridge.js",
		sess.Origin + "/__lever/theme.css",
	} {
		r, err := http.Get(path)
		if err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
		if r.StatusCode != 200 {
			t.Fatalf("expected 200 for %s, got %d", path, r.StatusCode)
		}
	}

	// Dotfiles and manifest escape are rejected
	for _, bad := range []string{
		sess.Origin + "/v/" + sess.Token + "/.env",
		sess.Origin + "/v/" + sess.Token + "/../lever-plugin.json",
		sess.Origin + "/v/" + sess.Token + "/lever-plugin.json",
	} {
		r, err := http.Get(bad)
		if err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
		if r.StatusCode != 404 {
			t.Fatalf("expected 404 for %s, got %d", bad, r.StatusCode)
		}
	}

	// Wrong Host header rejected (DNS rebinding guard)
	u, _ := url.Parse(sess.Origin + "/__lever/bridge.js")
	badHostReq, _ := http.NewRequest("GET", u.String(), nil)
	badHostReq.Host = "evil.example.com"
	badHostRes, err := http.DefaultClient.Do(badHostReq)
	if err != nil {
		t.Fatal(err)
	}
	badHostRes.Body.Close()
	if badHostRes.StatusCode != 403 {
		t.Fatalf("expected 403 for unexpected host, got %d", badHostRes.StatusCode)
	}

	// Backend action-stdio-v1 invocation with authoritative agent scopePaths
	agent := f.agent("codex")
	var actionResp model.PluginViewActionResponse
	f.request("POST", "/plugins/"+installed.ID+"/views/desk/actions/ping", model.PluginViewActionRequest{
		Params: json.RawMessage(`{"hello":"world"}`),
		Context: &model.PluginViewContext{
			Surface:    "primary",
			AgentID:    agent.ID,
			ScopePaths: []string{"/forged/path"},
		},
	}, 200, &actionResp)
	if !strings.Contains(string(actionResp.Data), `"hello":"world"`) || strings.Contains(string(actionResp.Data), "/forged/path") || !strings.Contains(string(actionResp.Data), agent.Profile.Roots[0].Path) {
		t.Fatalf("action did not receive authoritative context: %s", string(actionResp.Data))
	}

	// Undeclared backend on panel view rejected
	f.request("POST", "/plugins/"+installed.ID+"/views/panel/actions/ping", model.PluginViewActionRequest{}, 400, nil)

	// Storage CRUD
	var saved model.PluginStorageEntry
	f.request("PUT", "/plugins/"+installed.ID+"/storage", map[string]string{"key": "bookmark/1", "value": `{"title":"Paper"}`}, 200, &saved)
	var got struct {
		Entry *model.PluginStorageEntry `json:"entry"`
	}
	f.request("GET", "/plugins/"+installed.ID+"/storage?key="+url.QueryEscape("bookmark/1"), nil, 200, &got)
	if got.Entry == nil || got.Entry.Value != `{"title":"Paper"}` {
		t.Fatalf("unexpected storage entry: %+v", got.Entry)
	}
	var listed struct {
		Entries []model.PluginStorageEntry `json:"entries"`
	}
	f.request("GET", "/plugins/"+installed.ID+"/storage?prefix=bookmark/", nil, 200, &listed)
	if len(listed.Entries) != 1 {
		t.Fatalf("expected 1 storage entry, got %+v", listed.Entries)
	}

	// Disable immediately revokes view token
	f.request("PUT", "/plugins/"+installed.ID, map[string]bool{"enabled": false}, 200, nil)
	revokedRes, err := http.Get(sess.URL)
	if err != nil {
		t.Fatal(err)
	}
	revokedRes.Body.Close()
	if revokedRes.StatusCode != 404 {
		t.Fatalf("expected 404 after plugin disabled, got %d", revokedRes.StatusCode)
	}
	f.request("POST", "/plugins/"+installed.ID+"/views/desk/session", nil, 409, nil)

	// Re-enable keeps storage, uninstall clears storage
	f.request("PUT", "/plugins/"+installed.ID, map[string]bool{"enabled": true}, 200, nil)
	f.request("GET", "/plugins/"+installed.ID+"/storage?key="+url.QueryEscape("bookmark/1"), nil, 200, &got)
	if got.Entry == nil {
		t.Fatal("storage lost across disable/enable")
	}
	f.request("DELETE", "/plugins/"+installed.ID, nil, 200, nil)
	var count int
	if err := f.a.Store.DB.QueryRow("SELECT COUNT(*) FROM plugin_kv WHERE plugin_id=?", installed.ID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("expected plugin_kv to be cleaned on uninstall, found %d", count)
	}
}

func TestPluginStorageRequiresPermission(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script backend test")
	}
	f := newFixture(t)
	dir := createTestViewPlugin(t, false)
	var installed model.Plugin
	f.request("POST", "/plugins", map[string]string{"directory": dir}, 200, &installed)
	f.request("PUT", "/plugins/"+installed.ID+"/storage", map[string]string{"key": "a", "value": "1"}, 403, nil)
	f.request("GET", "/plugins/"+installed.ID+"/storage", nil, 403, nil)
}
