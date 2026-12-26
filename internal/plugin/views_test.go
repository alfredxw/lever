package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"lever/internal/device"
	"lever/internal/model"
	"lever/internal/workspace"
)

func TestSanitizeMonochromeSVG(t *testing.T) {
	t.Run("rewrites colored shapes to currentColor and strips comments", func(t *testing.T) {
		raw := `<!-- comment --><svg xmlns="http://www.w3.org/2000/svg" width="32" height="32" viewBox="0 0 24 24" fill="#ff0000" stroke="blue"><path d="M4 4h16v16H4z" fill="red" stroke="none"/></svg>`
		got, err := SanitizeMonochromeSVG([]byte(raw))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(got, "#ff0000") || strings.Contains(got, "blue") || strings.Contains(got, `"red"`) || strings.Contains(got, "comment") {
			t.Fatalf("unsanitized attributes remained: %s", got)
		}
		if !strings.Contains(got, `fill="currentColor"`) || !strings.Contains(got, `stroke="currentColor"`) || !strings.Contains(got, `viewBox="0 0 24 24"`) {
			t.Fatalf("expected monochrome currentColor svg, got: %s", got)
		}
	})

	for _, tc := range []struct {
		name string
		raw  string
	}{
		{"script tag", `<svg viewBox="0 0 24 24"><script>alert(1)</script></svg>`},
		{"foreignObject", `<svg viewBox="0 0 24 24"><foreignObject></foreignObject></svg>`},
		{"url fill", `<svg viewBox="0 0 24 24"><path d="M0 0" fill="url(#x)"/></svg>`},
		{"text node", `<svg viewBox="0 0 24 24">hello</svg>`},
		{"non svg root", `<div/>`},
	} {
		t.Run("rejects "+tc.name, func(t *testing.T) {
			if _, err := SanitizeMonochromeSVG([]byte(tc.raw)); err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
		})
	}
}

func TestValidateViewsManifest(t *testing.T) {
	valid := model.PluginManifest{
		ManifestVersion: 1,
		ID:              "example.views",
		Name:            "Example Views",
		Version:         "1.0.0",
		Contributes: model.PluginContributions{
			Views: []model.ViewContribution{
				{
					ID:             "desk",
					Title:          "Research Desk",
					Surface:        ViewSurfacePrimary,
					Icon:           "book-open",
					Entry:          "ui/index.html",
					Backend:        &model.ViewBackend{Driver: ViewBackendActionDriver, Command: "bin/handler", TimeoutSeconds: 300},
					Permissions:    []string{"storage:plugin", "agents:read", "chat:compose"},
					ConnectOrigins: []string{"https://api.example.com", "https://*.example.com", "http://127.0.0.1:8080", "http://*.localhost:8080"},
				},
			},
		},
	}
	if err := Validate(valid); err != nil {
		t.Fatalf("valid view manifest rejected: %v", err)
	}

	cases := []struct {
		name   string
		mutate func(*model.PluginManifest)
	}{
		{"bad surface", func(m *model.PluginManifest) { m.Contributes.Views[0].Surface = "floating" }},
		{"non html entry", func(m *model.PluginManifest) { m.Contributes.Views[0].Entry = "ui/app.js" }},
		{"escaping entry", func(m *model.PluginManifest) { m.Contributes.Views[0].Entry = "../outside.html" }},
		{"bad backend driver", func(m *model.PluginManifest) { m.Contributes.Views[0].Backend.Driver = "http" }},
		{"unknown permission", func(m *model.PluginManifest) { m.Contributes.Views[0].Permissions = []string{"shell:exec"} }},
		{"duplicate permission", func(m *model.PluginManifest) {
			m.Contributes.Views[0].Permissions = []string{"agents:read", "agents:read"}
		}},
		{"bare wildcard origin", func(m *model.PluginManifest) { m.Contributes.Views[0].ConnectOrigins = []string{"https://*"} }},
		{"double wildcard origin", func(m *model.PluginManifest) { m.Contributes.Views[0].ConnectOrigins = []string{"https://*.*.example.com"} }},
		{"mid wildcard origin", func(m *model.PluginManifest) { m.Contributes.Views[0].ConnectOrigins = []string{"https://api.*.example.com"} }},
		{"ip wildcard origin", func(m *model.PluginManifest) { m.Contributes.Views[0].ConnectOrigins = []string{"https://*.127.0.0.1"} }},
		{"csp injection origin", func(m *model.PluginManifest) { m.Contributes.Views[0].ConnectOrigins = []string{"https://api.example.com; script-src *"} }},
		{"origin with path", func(m *model.PluginManifest) {
			m.Contributes.Views[0].ConnectOrigins = []string{"https://api.example.com/v1"}
		}},
		{"negative timeout", func(m *model.PluginManifest) { m.Contributes.Views[0].Backend.TimeoutSeconds = -1 }},
		{"excessive timeout", func(m *model.PluginManifest) {
			m.Contributes.Views[0].Backend.TimeoutSeconds = MaxViewActionTimeoutSeconds + 1
		}},
		{"bad icon name", func(m *model.PluginManifest) { m.Contributes.Views[0].Icon = "Bad Icon!" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := valid
			view := valid.Contributes.Views[0]
			if view.Backend != nil {
				b := *view.Backend
				view.Backend = &b
			}
			m.Contributes.Views = []model.ViewContribution{view}
			tc.mutate(&m)
			if err := Validate(m); err == nil {
				t.Fatalf("expected validation error for %s", tc.name)
			}
		})
	}
}

func TestStdioViewActionInvoke(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script test")
	}
	dir, err := workspace.Canonical(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	binDir := filepath.Join(dir, "bin")
	if err := os.MkdirAll(binDir, 0700); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(binDir, "handler")
	src := `#!/bin/sh
input="$(cat)"
case "$input" in
  *'"action":"echo"'*)
    printf '{"data":{"received":%s,"dataDir":"%s"}}\n' "$input" "$LEVER_PLUGIN_DATA_DIR"
    ;;
  *'"action":"fail"'*)
    printf '{"error":{"code":"bad_input","message":"missing query","status":400}}\n'
    ;;
  *'"action":"sleep"'*)
    sleep 5
    printf '{"data":{}}\n'
    ;;
esac
`
	if err := os.WriteFile(script, []byte(src), 0700); err != nil {
		t.Fatal(err)
	}

	runner := StdioViewAction{
		Directory: dir,
		PluginID:  "example.views",
		InstallID: "inst_1",
		ViewID:    "desk",
		Command:   "bin/handler",
		DataDir:   filepath.Join(dir, "data"),
		CacheDir:  filepath.Join(dir, "cache"),
	}
	res, err := runner.Invoke(context.Background(), "echo", model.PluginViewActionRequest{
		Params:  json.RawMessage(`{"q":"lever"}`),
		Context: &model.PluginViewContext{Surface: "primary"},
	})
	if err != nil {
		t.Fatalf("echo failed: %v", err)
	}
	var payload struct {
		Received struct {
			Action string          `json:"action"`
			Params json.RawMessage `json:"params"`
		} `json:"received"`
		DataDir string `json:"dataDir"`
	}
	if err := json.Unmarshal(res.Data, &payload); err != nil {
		t.Fatalf("decode response: %v (%s)", err, string(res.Data))
	}
	if payload.Received.Action != "echo" || payload.DataDir != runner.DataDir {
		t.Fatalf("unexpected payload: %+v", payload)
	}

	_, err = runner.Invoke(context.Background(), "fail", model.PluginViewActionRequest{})
	var actErr *ViewActionError
	if err == nil || !strings.Contains(err.Error(), "missing query") {
		t.Fatalf("expected structured error, got %v", err)
	}
	if ok := func() bool {
		e, ok := err.(*ViewActionError)
		if ok {
			actErr = e
		}
		return ok
	}(); !ok || actErr.Status != 400 || actErr.Code != "bad_input" {
		t.Fatalf("unexpected error metadata: %+v", actErr)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if _, err := runner.Invoke(ctx, "sleep", model.PluginViewActionRequest{}); err == nil {
		t.Fatal("expected timeout error")
	}

	shortRunner := runner
	shortRunner.Timeout = 100 * time.Millisecond
	if _, err := shortRunner.Invoke(context.Background(), "sleep", model.PluginViewActionRequest{}); err == nil {
		t.Fatal("expected per-backend timeout error")
	}
}

func TestManifestForwardCompatAndCombinedContributions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("executable bit check")
	}
	dir, err := workspace.Canonical(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"bin/channel", "bin/view-handler", "ui/index.html"} {
		full := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		mode := os.FileMode(0o600)
		content := "<!doctype html><h1>ok</h1>"
		if strings.HasPrefix(rel, "bin/") {
			mode = 0o700
			content = "#!/bin/sh\nexit 0\n"
		}
		if err := os.WriteFile(full, []byte(content), mode); err != nil {
			t.Fatal(err)
		}
	}
	raw := `{
		"manifestVersion": 1,
		"id": "example.combo",
		"name": "Combo Plugin",
		"version": "1.0.0",
		"futureMetadata": {"homepage": "https://example.com"},
		"contributes": {
			"channels": [{"id": "chat", "name": "Chat", "driver": "personal-stdio-v1", "command": "bin/channel"}],
			"views": [{"id": "panel", "title": "Panel", "surface": "primary", "entry": "ui/index.html", "backend": {"driver": "action-stdio-v1", "command": "bin/view-handler", "timeoutSeconds": 120}}],
			"futureContribution": [{"id": "ignored"}]
		}
	}`
	if err := os.WriteFile(filepath.Join(dir, ManifestFile), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	m, _, err := ReadPackage(dir)
	if err != nil {
		t.Fatalf("expected combined channel+view manifest with unknown fields to load, got: %v", err)
	}
	if len(m.Contributes.Channels) != 1 || len(m.Contributes.Views) != 1 || m.Contributes.Views[0].Backend.TimeoutSeconds != 120 {
		t.Fatalf("unexpected parsed manifest: %+v", m.Contributes)
	}

	// Declaring more than one personal channel is still rejected.
	m.Contributes.Channels = append(m.Contributes.Channels, m.Contributes.Channels[0])
	if err := Validate(m); err == nil {
		t.Fatal("expected multiple personal channels to be rejected")
	}
}

func TestExampleAPIStudioPlugin(t *testing.T) {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("failed to locate test file")
	}
	dir, err := workspace.Canonical(filepath.Join(filepath.Dir(file), "..", "..", "examples", "plugins", "api-studio"))
	if err != nil {
		t.Fatal(err)
	}
	manifest, _, err := ReadPackage(dir)
	if err != nil {
		t.Fatalf("ReadPackage(%s): %v", dir, err)
	}
	if err := Validate(manifest); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if len(manifest.Contributes.Views) != 2 || manifest.Contributes.Views[0].Backend == nil {
		t.Fatalf("expected 2 views with backend in api-studio manifest: %+v", manifest.Contributes.Views)
	}
	if _, err := ReadViewIconSVG(dir, manifest.Contributes.Views[0].Icon); err != nil {
		t.Fatalf("ReadViewIconSVG: %v", err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/ok":
			_, _ = w.Write([]byte(`{"ok":true,"header":"` + r.Header.Get("X-Test") + `"}`))
		case "/fail":
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":"boom"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	runner := StdioViewAction{
		Directory: dir,
		PluginID:  manifest.ID,
		InstallID: "inst_example",
		ViewID:    manifest.Contributes.Views[0].ID,
		Command:   manifest.Contributes.Views[0].Backend.Command,
		DataDir:   t.TempDir(),
		CacheDir:  t.TempDir(),
	}

	okParams, _ := json.Marshal(map[string]any{
		"method":  "GET",
		"url":     srv.URL + "/ok",
		"headers": []map[string]any{{"enabled": true, "key": "X-Test", "value": "lever"}},
	})
	res, err := runner.Invoke(context.Background(), "send_request", model.PluginViewActionRequest{Params: okParams})
	if err != nil {
		t.Fatalf("send_request /ok failed: %v", err)
	}
	var okResp struct {
		Status int    `json:"status"`
		IsJSON bool   `json:"isJson"`
		Body   string `json:"body"`
	}
	if err := json.Unmarshal(res.Data, &okResp); err != nil || okResp.Status != 200 || !okResp.IsJSON || !strings.Contains(okResp.Body, `"lever"`) {
		t.Fatalf("unexpected /ok response: %s (%v)", string(res.Data), err)
	}

	failParams, _ := json.Marshal(map[string]any{"method": "POST", "url": srv.URL + "/fail", "body": `{"a":1}`})
	res, err = runner.Invoke(context.Background(), "send_request", model.PluginViewActionRequest{Params: failParams})
	if err != nil {
		t.Fatalf("send_request /fail failed: %v", err)
	}
	var failResp struct {
		Status int    `json:"status"`
		Body   string `json:"body"`
	}
	if err := json.Unmarshal(res.Data, &failResp); err != nil || failResp.Status != 500 || !strings.Contains(failResp.Body, "boom") {
		t.Fatalf("unexpected /fail response: %s (%v)", string(res.Data), err)
	}

	// Non-HTTP URLs must be rejected cleanly.
	_, err = runner.Invoke(context.Background(), "send_request", model.PluginViewActionRequest{
		Params: json.RawMessage(`{"method":"GET","url":"file:///etc/passwd"}`),
	})
	var actErr *ViewActionError
	if !errors.As(err, &actErr) || actErr.Code != "bad_request" || actErr.Status != 400 {
		t.Fatalf("expected bad_request 400 for file URL, got %v", err)
	}

	// Discover .http files in workspace scope.
	scopeDir := t.TempDir()
	httpFile := "@baseUrl = http://127.0.0.1:9999\n\n### Create Order\nPOST {{baseUrl}}/orders\nAuthorization: Bearer top-secret\nContent-Type: application/json\n\n{\"sku\":\"pro\"}\n"
	if err := os.WriteFile(filepath.Join(scopeDir, "dev.http"), []byte(httpFile), 0600); err != nil {
		t.Fatal(err)
	}
	discParams, _ := json.Marshal(map[string]any{"scopePaths": []string{scopeDir}})
	discRes, err := runner.Invoke(context.Background(), "discover_http_files", model.PluginViewActionRequest{Params: discParams})
	if err != nil {
		t.Fatalf("discover_http_files failed: %v", err)
	}
	var discData struct {
		Variables map[string]string `json:"variables"`
		Requests  []struct {
			Name    string `json:"name"`
			Method  string `json:"method"`
			URL     string `json:"url"`
			Headers []struct {
				Key    string `json:"key"`
				Secret bool   `json:"secret"`
			} `json:"headers"`
		} `json:"requests"`
	}
	if err := json.Unmarshal(discRes.Data, &discData); err != nil || len(discData.Requests) != 1 || discData.Variables["baseUrl"] != "http://127.0.0.1:9999" {
		t.Fatalf("unexpected discover_http_files response: %s (%v)", string(discRes.Data), err)
	}
	if discData.Requests[0].Method != "POST" || discData.Requests[0].Name != "Create Order" || len(discData.Requests[0].Headers) != 2 || !discData.Requests[0].Headers[0].Secret {
		t.Fatalf("unexpected parsed .http request: %+v", discData.Requests[0])
	}

	// Batch smoke check returns individual statuses.
	batchParams, _ := json.Marshal(map[string]any{
		"items": []map[string]any{
			{"id": "ok", "method": "GET", "url": srv.URL + "/ok"},
			{"id": "fail", "method": "POST", "url": srv.URL + "/fail"},
		},
	})
	batchRes, err := runner.Invoke(context.Background(), "batch_check", model.PluginViewActionRequest{Params: batchParams})
	if err != nil {
		t.Fatalf("batch_check failed: %v", err)
	}
	var batchData struct {
		Results []struct {
			ID     string `json:"id"`
			Status int    `json:"status"`
		} `json:"results"`
	}
	if err := json.Unmarshal(batchRes.Data, &batchData); err != nil || len(batchData.Results) != 2 || batchData.Results[0].Status != 200 || batchData.Results[1].Status != 500 {
		t.Fatalf("unexpected batch_check response: %s (%v)", string(batchRes.Data), err)
	}

	_, err = runner.Invoke(context.Background(), "unknown_action_probe", model.PluginViewActionRequest{})
	if !errors.As(err, &actErr) || actErr.Code != "unknown_action" || actErr.Status != 400 {
		t.Fatalf("expected unknown_action 400 ViewActionError, got %v", err)
	}

	cmd := device.Command(filepath.Join(dir, "bin", "handler"))
	cmd.Stdin = strings.NewReader("{bad json")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("handler should return structured error on invalid JSON, got exit err: %v", err)
	}
	var badResp struct {
		Error struct {
			Code   string `json:"code"`
			Status int    `json:"status"`
		} `json:"error"`
	}
	if err := json.Unmarshal(out, &badResp); err != nil || badResp.Error.Code != "invalid_json" || badResp.Error.Status != 400 {
		t.Fatalf("unexpected invalid JSON response: %s (%v)", string(out), err)
	}
}
