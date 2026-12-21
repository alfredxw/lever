package httpapi_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"lever/internal/model"
	"lever/internal/plugin"
)

func TestPRCheckOperateEndpointAndBridgeSetBadge(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell fixture")
	}
	f := newFixture(t)

	// 1. Verify plugin_view_bridge.js exposes window.lever.ui.setBadge.
	viewDir := createTestViewPlugin(t, false)
	var viewPlugin model.Plugin
	f.request("POST", "/plugins", map[string]string{"directory": viewDir}, 200, &viewPlugin)
	var viewSess model.PluginViewSession
	f.request("POST", "/plugins/"+viewPlugin.ID+"/views/desk/session", nil, 200, &viewSess)
	bridgeResp, err := http.Get(viewSess.Origin + "/__lever/bridge.js")
	if err != nil {
		t.Fatal(err)
	}
	bridgeBody, _ := io.ReadAll(bridgeResp.Body)
	bridgeResp.Body.Close()
	if bridgeResp.StatusCode != 200 || !strings.Contains(string(bridgeBody), `setBadge`) || !strings.Contains(string(bridgeBody), `"ui.setBadge"`) {
		t.Fatalf("bridge.js missing ui.setBadge: status=%d", bridgeResp.StatusCode)
	}

	// 2. Install a gitForge plugin and bind a session PR watch.
	forgeDir := t.TempDir()
	binDir := filepath.Join(forgeDir, "bin")
	if err := os.MkdirAll(binDir, 0700); err != nil {
		t.Fatal(err)
	}
	forgeScript := `#!/bin/sh
set -eu
input="$(cat)"
marker="$LEVER_PLUGIN_DATA_DIR/operated"
case "$input" in
  *'"action":"operate_check"'*)
    touch "$marker"
    printf '{"ok":true,"message":"Retried check"}\n'
    ;;
  *)
    if [ -f "$marker" ]; then
      printf '{"status":{"number":55,"url":"https://code.example.org/ee/lever/merge_requests/55","title":"HTTP operate check","headSha":"abcdef1","state":"open","checks":[{"name":"build","status":"passed","jobId":"job-55"}]}}\n'
    else
      printf '{"status":{"number":55,"url":"https://code.example.org/ee/lever/merge_requests/55","title":"HTTP operate check","headSha":"abcdef1","state":"open","checks":[{"name":"build","status":"failed","jobId":"job-55","operations":[{"id":"retry","label":"Retry"}]}]}}\n'
    fi
    ;;
esac
`
	if err := os.WriteFile(filepath.Join(binDir, "forge"), []byte(forgeScript), 0700); err != nil {
		t.Fatal(err)
	}
	manifest := model.PluginManifest{
		ManifestVersion: 1,
		ID:              "inhouse.codebase",
		Name:            "Codebase",
		Version:         "1.0.0",
		Contributes: model.PluginContributions{
			GitForges: []model.GitForgeContribution{{
				ID:      "codebase",
				Name:    "Codebase",
				Driver:  plugin.GitForgeStdioDriver,
				Command: "bin/forge",
				Hosts:   []string{"code.example.org"},
				Kind:    "gitlab",
			}},
		},
	}
	raw, _ := json.Marshal(manifest)
	if err := os.WriteFile(filepath.Join(forgeDir, plugin.ManifestFile), raw, 0600); err != nil {
		t.Fatal(err)
	}
	var forgePlugin model.Plugin
	f.request("POST", "/plugins", map[string]string{"directory": forgeDir}, 200, &forgePlugin)

	agent := f.agent("codex")
	chat := f.chat(agent)
	run := f.send(chat.ID, "topic", "", "check pr watch")
	f.wait(run.ID, "completed")
	sessionID := run.SessionID

	var bound model.SessionPRStatusResponse
	f.request("POST", "/sessions/"+sessionID+"/pr/watch", model.BindPRWatchInput{
		URL: "https://code.example.org/ee/lever/merge_requests/55",
	}, 200, &bound)
	if bound.Binding == nil || bound.Binding.Provider != "inhouse.codebase/codebase" {
		t.Fatalf("unexpected bound status: %+v", bound)
	}

	// 3. Unauthenticated request to POST /api/sessions/{id}/pr/checks/operate must be rejected with 401.
	unauthReq, err := http.NewRequest(http.MethodPost, f.s.URL+"/api/sessions/"+sessionID+"/pr/checks/operate", bytes.NewReader([]byte(`{"checkRunId":"job-55","operationId":"retry"}`)))
	if err != nil {
		t.Fatal(err)
	}
	unauthReq.Header.Set("Content-Type", "application/json")
	unauthRes, err := http.DefaultClient.Do(unauthReq)
	if err != nil {
		t.Fatal(err)
	}
	unauthRes.Body.Close()
	if unauthRes.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthenticated check operate, got %d", unauthRes.StatusCode)
	}

	// 4. Authenticated request invokes operate_check and returns refreshed status.
	var opResp model.OperatePRCheckResponse
	f.request("POST", "/sessions/"+sessionID+"/pr/checks/operate", model.OperatePRCheckInput{
		CheckRunID:  "job-55",
		OperationID: "retry",
	}, 200, &opResp)
	if !opResp.OK || opResp.Message != "Retried check" ||
		opResp.Status.Binding == nil || len(opResp.Status.Binding.Checks) != 1 || opResp.Status.Binding.Checks[0].Status != "passed" {
		t.Fatalf("unexpected operate check HTTP response: %+v", opResp)
	}
}
