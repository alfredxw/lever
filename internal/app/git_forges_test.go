package app

import (
	"database/sql"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"lever/internal/model"
	"lever/internal/plugin"
	"lever/internal/store"
)

func initForgeTestGitRepo(t *testing.T, remoteURL, branch string) string {
	t.Helper()
	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Tester",
			"GIT_AUTHOR_EMAIL=tester@example.com",
			"GIT_COMMITTER_NAME=Tester",
			"GIT_COMMITTER_EMAIL=tester@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, string(out))
		}
	}
	run("init")
	run("checkout", "-b", branch)
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("hello\n"), 0600); err != nil {
		t.Fatal(err)
	}
	run("add", "README.md")
	run("commit", "-m", "init")
	run("remote", "add", "origin", remoteURL)
	return dir
}

func seedPRWatchSessionWithRoot(t *testing.T, a *App, label, rootPath string) model.Session {
	t.Helper()
	ctx := t.Context()
	conn, err := a.SaveProvider(ctx, ProviderInput{
		Provider: model.Provider{
			PluginID:       "lever.codex",
			ContributionID: "codex",
			Type:           "codex",
			Name:           "PR runtime " + label,
			Enabled:        true,
		},
	})
	if err != nil {
		t.Fatalf("SaveProvider: %v", err)
	}
	agent, err := a.SaveAgent(ctx, model.Agent{
		Name: "PR Agent " + label,
		Profile: model.Profile{
			Provider: conn.ID,
			Scope:    model.Scope{Roots: []model.Root{{ID: "root-" + label, Path: rootPath}}, PrimaryRootID: "root-" + label},
		},
	})
	if err != nil {
		t.Fatalf("SaveAgent: %v", err)
	}
	chat, err := a.CreateChat(ctx, agent.ID, "PR "+label)
	if err != nil {
		t.Fatalf("CreateChat: %v", err)
	}
	sess := model.Session{
		ID:        "sess-forge-" + label,
		ChatID:    chat.ID,
		AgentID:   agent.ID,
		Kind:      "main",
		Title:     "PR " + label,
		Scope:     agent.Profile.Scope,
		CreatedAt: now(),
	}
	if err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "INSERT INTO sessions(id,chat_id,kind,data) VALUES(?,?,'main',?)", sess.ID, chat.ID, store.JSON(sess))
		return err
	}); err != nil {
		t.Fatalf("insert session: %v", err)
	}
	return sess
}

func createTestGitForgePluginDir(t *testing.T, pluginID, contribID, name, kind string, hosts []string) string {
	t.Helper()
	dir := t.TempDir()
	binDir := filepath.Join(dir, "bin")
	if err := os.MkdirAll(binDir, 0700); err != nil {
		t.Fatal(err)
	}
	script := `#!/bin/sh
set -eu
input="$(cat)"
state_file="$LEVER_PLUGIN_DATA_DIR/retried"
case "$input" in
  *'"action":"operate_check"'*)
    printf '%s\n' "$input" > "$state_file"
    printf '{"ok":true,"message":"Check retry queued"}\n'
    ;;
  *'"action":"find_open_by_branch"'*|*'"action":"get_status"'*)
    if [ -f "$state_file" ]; then
      printf '{"status":{"number":108,"url":"https://code.example.org/ee/sub/lever/merge_requests/108","title":"Support plugin forges","branch":"feat/codebase","baseBranch":"main","headSha":"1122334455667788","state":"open","mergeable":true,"checks":[{"name":"ci/test","status":"running","url":"https://code.example.org/runs/99","jobId":"run-99"}]}}\n'
    else
      printf '{"status":{"number":108,"url":"https://code.example.org/ee/sub/lever/merge_requests/108","title":"Support plugin forges","branch":"feat/codebase","baseBranch":"main","headSha":"1122334455667788","state":"open","mergeable":false,"failedLogExcerpt":"FAIL unit","checks":[{"name":"ci/test","status":"failed","url":"https://code.example.org/runs/99","jobId":"run-99","operations":[{"id":"retry","label":"Retry","description":"Re-run CI job"}]}]}}\n'
    fi
    ;;
  *)
    printf '{"error":{"code":"response","message":"unknown action","status":400,"permanent":true}}\n' >&2
    exit 1
    ;;
esac
`
	if err := os.WriteFile(filepath.Join(binDir, "forge"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	manifest := model.PluginManifest{
		ManifestVersion: 1,
		ID:              pluginID,
		Name:            name,
		Version:         "1.0.0",
		Contributes: model.PluginContributions{
			GitForges: []model.GitForgeContribution{{
				ID:      contribID,
				Name:    name,
				Driver:  plugin.GitForgeStdioDriver,
				Command: "bin/forge",
				Hosts:   hosts,
				Kind:    kind,
			}},
		},
	}
	raw, _ := json.Marshal(manifest)
	if err := os.WriteFile(filepath.Join(dir, plugin.ManifestFile), raw, 0600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestPluginGitForgeRoutingOperateCheckAndProtection(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell fixture")
	}
	ctx := t.Context()
	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })

	// Install custom git forge plugin for code.example.org & *.example.org.
	pluginDir := createTestGitForgePluginDir(t, "inhouse.codebase", "codebase", "Codebase", "gitlab", []string{"code.example.org", "*.example.org"})
	installed, err := a.InstallPlugin(ctx, model.PluginManifest{}, pluginDir)
	if err != nil {
		t.Fatalf("InstallPlugin: %v", err)
	}

	// 1. Auto-detect unknown host (classifyForgeHost == "") -> routes to inhouse.codebase/codebase.
	repoDir := initForgeTestGitRepo(t, "git@code.example.org:ee/sub/lever.git", "feat/codebase")
	sess := seedPRWatchSessionWithRoot(t, a, "codebase", repoDir)

	inspected, err := a.InspectSessionPR(ctx, sess.ID, false)
	if err != nil {
		t.Fatalf("InspectSessionPR: %v", err)
	}
	if inspected.DetectedProvider != "inhouse.codebase/codebase" ||
		inspected.DetectedProviderKind != "gitlab" ||
		inspected.DetectedProviderName != "Codebase" ||
		inspected.DetectedHost != "code.example.org" ||
		inspected.DetectedRepo != "ee/sub/lever" {
		t.Fatalf("unexpected detected plugin forge: %+v", inspected)
	}

	// Explicit plugin host override also wins over built-in classifyForgeHost ("gitlab.example.org").
	if resolved, ok := a.resolveGitForgeForHost(ctx, "gitlab.example.org", "gitlab"); !ok || resolved.Provider != "inhouse.codebase/codebase" {
		t.Fatalf("expected plugin forge override for gitlab.example.org, got (%+v, %v)", resolved, ok)
	}

	// 2. Bind via MR URL routes to plugin forge and persists operations, evidences, alerts.
	bound, err := a.BindSessionPRWatch(ctx, sess.ID, model.BindPRWatchInput{
		URL: "https://code.example.org/ee/sub/lever/merge_requests/108",
	})
	if err != nil {
		t.Fatalf("BindSessionPRWatch URL: %v", err)
	}
	if bound.Binding == nil || bound.Binding.Provider != "inhouse.codebase/codebase" ||
		bound.Binding.ProviderKind != "gitlab" || bound.Binding.ProviderName != "Codebase" {
		t.Fatalf("unexpected bound plugin forge: %+v", bound.Binding)
	}
	if len(bound.Binding.Checks) != 1 || len(bound.Binding.Checks[0].Operations) != 1 || bound.Binding.Checks[0].Operations[0].ID != "retry" {
		t.Fatalf("expected check operations persisted, got %+v", bound.Binding.Checks)
	}
	if len(bound.Alerts) != 1 || !strings.HasPrefix(bound.Alerts[0].Title, "MR !108") || bound.Alerts[0].ProviderName != "Codebase" {
		t.Fatalf("expected MR !108 alert with Codebase metadata, got %+v", bound.Alerts)
	}

	// 3. OperateSessionPRCheck triggers operate_check and refreshes status immediately!
	opResp, err := a.OperateSessionPRCheck(ctx, sess.ID, model.OperatePRCheckInput{
		CheckRunID:  "run-99",
		OperationID: "retry",
	})
	if err != nil {
		t.Fatalf("OperateSessionPRCheck: %v", err)
	}
	if !opResp.OK || opResp.Message != "Check retry queued" {
		t.Fatalf("unexpected operate response: %+v", opResp)
	}
	if opResp.Status.Binding == nil || len(opResp.Status.Binding.Checks) != 1 || opResp.Status.Binding.Checks[0].Status != "running" {
		t.Fatalf("expected refreshed status after operate_check, got %+v", opResp.Status.Binding)
	}

	// 4. Reject explicit binding to undeclared host.
	if _, err := a.BindSessionPRWatch(ctx, sess.ID, model.BindPRWatchInput{
		Provider: "inhouse.codebase/codebase",
		Host:     "evil.example.com",
		Repo:     "ee/sub/lever",
		Number:   1,
	}); err == nil {
		t.Fatal("expected BindSessionPRWatch to reject undeclared host for plugin forge")
	}

	// 5. Update blockers & auto-update safety check.
	removedManifest := installed.Manifest
	removedManifest.Contributes.GitForges = nil
	blockers, err := pluginBlockers(ctx, a.Store.DB, installed, removedManifest)
	if err != nil || len(blockers) != 1 {
		t.Fatalf("expected 1 update blocker for active git forge PR watch, got (%+v, %v)", blockers, err)
	}
	changedHostManifest := installed.Manifest
	changedHostManifest.Contributes.GitForges = []model.GitForgeContribution{{
		ID:      "codebase",
		Name:    "Codebase",
		Driver:  plugin.GitForgeStdioDriver,
		Command: "bin/forge",
		Hosts:   []string{"other.example.org"},
		Kind:    "gitlab",
	}}
	if manifestsSafeForAutoUpdate(installed.Manifest, changedHostManifest) {
		t.Fatal("expected manifestsSafeForAutoUpdate to reject changed gitForges hosts")
	}

	// 6. Disabling plugin stops host resolution and pauses active watch on poll.
	if err := a.UpdatePlugin(ctx, installed.ID, false, false); err != nil {
		t.Fatalf("disable plugin: %v", err)
	}
	if _, ok := a.resolveGitForgeForHost(ctx, "code.example.org", ""); ok {
		t.Fatal("expected disabled plugin forge not to match host")
	}
	afterDisable, err := a.InspectSessionPR(ctx, sess.ID, true)
	if err != nil {
		t.Fatalf("InspectSessionPR after disable: %v", err)
	}
	if afterDisable.Binding == nil || afterDisable.Binding.WatchEnabled {
		t.Fatalf("expected watch auto-paused after plugin disable, got %+v", afterDisable.Binding)
	}
}

func TestUnifiedPluginDataDirAcrossAllStdioContributions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell fixture")
	}
	ctx := t.Context()
	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })

	dir := t.TempDir()
	for _, sub := range []string{"bin", "ui"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "ui", "index.html"), []byte("<!doctype html><html></html>"), 0600); err != nil {
		t.Fatal(err)
	}
	writeBin := func(name, body string) {
		if err := os.WriteFile(filepath.Join(dir, "bin", name), []byte("#!/bin/sh\nset -eu\n"+body), 0700); err != nil {
			t.Fatal(err)
		}
	}
	writeBin("task", `
cat >/dev/null
printf '%s\n%s\n' "$LEVER_PLUGIN_DATA_DIR" "$LEVER_TASK_SOURCE_CACHE" > "$LEVER_PLUGIN_DATA_DIR/task.env"
printf '{"ready":true,"canSave":true,"summary":"ok","config":{}}\n'
`)
	writeBin("event", `
cat >/dev/null
printf '%s\n%s\n' "$LEVER_PLUGIN_DATA_DIR" "$LEVER_EVENT_SOURCE_CACHE" > "$LEVER_PLUGIN_DATA_DIR/event.env"
printf '{"cursor":"c1","events":[]}\n'
`)
	writeBin("forge", `
cat >/dev/null
printf '%s\n%s\n' "$LEVER_PLUGIN_DATA_DIR" "$LEVER_PLUGIN_CACHE_DIR" > "$LEVER_PLUGIN_DATA_DIR/forge.env"
printf '{"status":null}\n'
`)
	writeBin("view", `
cat >/dev/null
printf '%s\n' "$LEVER_PLUGIN_DATA_DIR" > "$LEVER_PLUGIN_DATA_DIR/view.env"
printf '{"data":{"ok":true}}\n'
`)

	manifest := model.PluginManifest{
		ManifestVersion: 1,
		ID:              "example.unified",
		Name:            "Unified Plugin",
		Version:         "1.0.0",
		Contributes: model.PluginContributions{
			TaskSources:  []model.TaskSourceContribution{{ID: "tasks", Name: "Tasks", Driver: plugin.TaskSourceStdioDriver, Command: "bin/task"}},
			EventSources: []model.EventSourceContribution{{ID: "events", Name: "Events", Driver: plugin.EventSourcePollDriver, Command: "bin/event", Fields: []model.EventSourceField{}}},
			GitForges:    []model.GitForgeContribution{{ID: "forge", Name: "Forge", Driver: plugin.GitForgeStdioDriver, Command: "bin/forge", Hosts: []string{"code.example.org"}}},
			Views: []model.ViewContribution{{
				ID:      "home",
				Title:   "Home",
				Surface: plugin.ViewSurfacePrimary,
				Entry:   "ui/index.html",
				Backend: &model.ViewBackend{Driver: plugin.ViewBackendActionDriver, Command: "bin/view"},
			}},
		},
	}
	raw, _ := json.Marshal(manifest)
	if err := os.WriteFile(filepath.Join(dir, plugin.ManifestFile), raw, 0600); err != nil {
		t.Fatal(err)
	}
	p, err := a.InstallPlugin(ctx, model.PluginManifest{}, dir)
	if err != nil {
		t.Fatalf("InstallPlugin: %v", err)
	}
	wantDataDir := a.pluginDataDir(p.ID)

	// 1. Task source
	taskAdapter, _, enabled, err := a.resolveExternalTaskSource(ctx, a.Store.DB, p.ID, "tasks", "src-1")
	if err != nil || !enabled {
		t.Fatalf("resolveExternalTaskSource: enabled=%v err=%v", enabled, err)
	}
	if _, err := taskAdapter.Inspect(ctx, model.TaskSourceInspectRequest{}); err != nil {
		t.Fatalf("task Inspect: %v", err)
	}
	// 2. Event source
	evAdapter := a.eventSourceAdapter(p, "events", "auto-1")
	if evAdapter == nil {
		t.Fatal("expected eventSourceAdapter")
	}
	if _, err := evAdapter.Poll(ctx, nil, "", 5); err != nil {
		t.Fatalf("event Poll: %v", err)
	}
	// 3. Git forge
	if _, err := a.findOpenChangeRequest(ctx, "example.unified/forge", "code.example.org", "org/repo", "feat/x"); err != nil {
		t.Fatalf("git forge FindOpenByBranch: %v", err)
	}
	// 4. View backend
	if _, err := a.InvokePluginViewAction(ctx, p.ID, "home", "ping", model.PluginViewActionRequest{}); err != nil {
		t.Fatalf("view Invoke: %v", err)
	}

	// Verify all four wrote to the exact same LEVER_PLUGIN_DATA_DIR and kept legacy caches intact.
	for _, check := range []struct {
		file      string
		wantCache string
	}{
		{"task.env", a.taskSourceCacheDir(p.ID)},
		{"event.env", a.eventSourceCacheDir(p.ID)},
		{"forge.env", a.gitForgeCacheDir(p.ID)},
		{"view.env", ""},
	} {
		data, err := os.ReadFile(filepath.Join(wantDataDir, check.file))
		if err != nil {
			t.Fatalf("read %s: %v", check.file, err)
		}
		lines := strings.Split(strings.TrimSpace(string(data)), "\n")
		if lines[0] != wantDataDir {
			t.Fatalf("%s LEVER_PLUGIN_DATA_DIR = %q, want %q", check.file, lines[0], wantDataDir)
		}
		if check.wantCache != "" && (len(lines) < 2 || lines[1] != check.wantCache) {
			t.Fatalf("%s cache dir = %q, want %q", check.file, string(data), check.wantCache)
		}
	}

	// Uninstalling cleans up shared data dir and all cache dirs.
	if err := a.UpdatePlugin(ctx, p.ID, false, true); err != nil {
		t.Fatalf("uninstall plugin: %v", err)
	}
	for _, dirPath := range []string{wantDataDir, a.taskSourceCacheDir(p.ID), a.eventSourceCacheDir(p.ID), a.gitForgeCacheDir(p.ID)} {
		if _, err := os.Stat(dirPath); !os.IsNotExist(err) {
			t.Fatalf("expected %s removed on uninstall, stat err=%v", dirPath, err)
		}
	}
}
