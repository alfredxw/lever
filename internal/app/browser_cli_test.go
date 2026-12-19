package app

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"lever/internal/model"
)

func TestBrowserCLISwitchAndScope(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX CLI fixture")
	}
	ctx := t.Context()
	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Shutdown() })
	home := t.TempDir()
	t.Setenv("HOME", home)
	bin := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(bin, 0700); err != nil {
		t.Fatal(err)
	}
	writeTool := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+body+"\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	writeTool("playwright-cli", "echo unsupported")
	_, err = a.CreateMCPServer(ctx, model.MCPServerInput{ID: "playwright", Name: "Playwright", Command: "npx", Args: []string{"custom"}, Transport: "stdio", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	checkMCP := func(enabled bool) {
		t.Helper()
		servers, err := a.MCPServers(ctx)
		if err != nil || len(servers) != 1 || servers[0].Enabled != enabled || servers[0].Args[0] != "custom" {
			t.Fatalf("saved MCP: %+v, %v", servers, err)
		}
	}
	cfg := model.BrowserCLI{Enabled: true, Mode: "extension", AgentScope: "selected", AgentIDs: []string{"allowed"}}
	if _, err = a.SetBrowserCLI(ctx, cfg); err == nil {
		t.Fatal("accepted incompatible CLI")
	}
	checkMCP(true)
	writeTool("playwright-cli", `test "$*" = "--help attach" && echo --extension || echo version`)
	writeTool("ego-browser", `test "$*" = skill && echo guide`)
	writeTool("agent-browser", "echo version")
	session := model.Session{ID: "session", AgentID: "allowed"}
	plainACP := model.Provider{Type: "acp"}
	for _, tc := range []struct{ mode, want string }{
		{"extension", "attach --extension"},
		{"standalone", "open --headed --persistent"},
		{"agent-browser", "agent-browser --session lever-"},
		{"ego-lite", "ego-browser skill"},
	} {
		cfg.Mode = tc.mode
		if _, err = a.SetBrowserCLI(ctx, cfg); err != nil {
			t.Fatal(err)
		}
		checkMCP(false)
		path, hint, err := a.browserSkill(ctx, session, model.Profile{}, plainACP)
		if err != nil || path != "" || !strings.HasPrefix(hint, "If the task requires a browser,") || !strings.Contains(hint, tc.want) {
			t.Fatalf("%s fallback: %q %q %v", tc.mode, path, hint, err)
		}
		path, taskHint, err := a.browserSkill(ctx, session, model.Profile{}, model.Provider{Type: "codex"})
		if err != nil || path == "" || taskHint != "" {
			t.Fatalf("%s skill: %q %q %v", tc.mode, path, taskHint, err)
		}
		data, err := os.ReadFile(filepath.Join(path, model.SkillEntry))
		if err != nil || !strings.Contains(string(data), hint) {
			t.Fatalf("wrong skill: %s %v", data, err)
		}
	}
	for _, runtime := range []model.Provider{
		{Type: "codex"}, {Type: "claude"}, {Type: "pi"}, {Type: "antigravity"}, {Type: "acp", PluginID: "lever.dsh"},
		{Type: "acp", Command: "traex", Args: []string{"acp", "serve"}},
	} {
		path, hint, err := a.browserSkill(ctx, session, model.Profile{}, runtime)
		if err != nil || path == "" || hint != "" {
			t.Fatalf("%+v should only advertise a skill: %q %q %v", runtime, path, hint, err)
		}
		assets := t.TempDir()
		plan, cleanup, err := a.prepareSkillPlan(ctx, model.Scope{}, model.Profile{Skills: []string{path}}, runtime, assets, builtinSkillsNone)
		cleanup()
		if err != nil || len(plan.Bundled) != 1 || plan.Bundled[0] != path {
			t.Fatalf("%s browser bundle: %v %v", runtime.Type, plan.Bundled, err)
		}
		cleared, cleanup, err := a.prepareSkillPlan(ctx, model.Scope{}, model.Profile{}, runtime, assets, builtinSkillsNone)
		cleanup()
		if err != nil || len(cleared.Bundled) != 0 || !cleared.Changed {
			t.Fatalf("%s stale browser bundle: %v %v", runtime.Type, cleared, err)
		}
	}
	assertAbsent := func(s model.Session, p model.Profile) {
		t.Helper()
		for _, config := range []model.Provider{{Type: "codex"}, plainACP} {
			if path, hint, err := a.browserSkill(ctx, s, p, config); path != "" || hint != "" || err != nil {
				t.Fatalf("%s unexpected browser skill: %s %s %v", config.Type, path, hint, err)
			}
		}
	}
	assertAbsent(model.Session{AgentID: "other"}, model.Profile{})
	assertAbsent(session, model.Profile{DisabledSkills: []string{"lever-browser"}})
	if _, err = a.SetMCPServerEnabled(ctx, "playwright", true); err != nil {
		t.Fatal(err)
	}
	assertAbsent(session, model.Profile{})
	checkMCP(true)
	if _, err = a.SetBrowserCLI(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	cfg.Enabled = false
	if _, err = a.SetBrowserCLI(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	assertAbsent(session, model.Profile{})
}

func TestBrowserCLIConversationIsolation(t *testing.T) {
	for _, mode := range []string{"extension", "standalone", "agent-browser"} {
		cmd, err := browserCommand(mode)
		if err != nil {
			t.Fatal(err)
		}
		guide := func(id string) string { return browserGuide(mode, id, cmd, false) }
		if guide("a") == guide("b") || guide("a") != guide("a") {
			t.Fatalf("unstable or shared %s browser", mode)
		}
	}
}

func TestPlaywrightTabGuide(t *testing.T) {
	cmd := []string{"npx", "-y", "@playwright/cli"}
	prefix := strings.Join(cmd, " ") + " -s=" + browserSessionName("chat")
	for _, tc := range []struct {
		mode      string
		automatic bool
		start     string
	}{
		{"extension", true, "lever browser attach"},
		{"extension", false, prefix + " attach --extension=chrome"},
		{"standalone", false, prefix + " open --headed --persistent"},
	} {
		guide := browserGuide(tc.mode, "chat", cmd, tc.automatic)
		for _, want := range []string{
			tc.start, prefix + " goto <url>", prefix + " snapshot", "tab-new <url>",
			"Never navigate to about:blank", "live profile", "unused blank tabs", "last tab",
		} {
			if !strings.Contains(guide, want) {
				t.Errorf("%s missing %q in %s", tc.start, want, guide)
			}
		}
		if tc.automatic && strings.Contains(guide, "--extension") {
			t.Error("automatic connection suggests manual attach")
		}
	}
}

func TestBrowserAutomaticConnection(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX CLI fixture")
	}
	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Shutdown() })
	ctx := t.Context()
	owner, sess := seedWatchExecution(t, a, "browser", "bound", "", false)
	t.Setenv("PLAYWRIGHT_MCP_INIT_PAGE", "")
	t.Setenv("PLAYWRIGHT_MCP_RESUME_SESSION", "")
	t.Setenv("PLAYWRIGHT_MCP_CONFIG", "")
	home := t.TempDir()
	t.Setenv("HOME", home)
	bin := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(bin, 0700); err != nil {
		t.Fatal(err)
	}
	script := `#!/bin/sh
if [ "$*" = "--help attach" ]; then echo --extension; exit 0; fi
test "$*" = "-s=` + browserSessionName(sess.ID) + ` attach --extension=chrome" || exit 2
test -s "$PLAYWRIGHT_MCP_INIT_PAGE" && test -f "$LEVER_BROWSER_TURN" || exit 4
echo "$PLAYWRIGHT_MCP_EXTENSION_TOKEN" >&2
test "$PLAYWRIGHT_MCP_EXTENSION_TOKEN" = "private-token" || exit 3
`
	if err := os.WriteFile(filepath.Join(bin, "playwright-cli"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	cfg := model.BrowserCLI{Mode: "extension", Enabled: true, AgentScope: "selected", AgentIDs: []string{sess.AgentID}}
	if _, err := a.SetBrowserCLI(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	if err := a.writeMCPSecrets("playwright", mcpSecretsFile{Env: map[string]string{playwrightExtensionTokenEnv: "private-token"}}); err != nil {
		t.Fatal(err)
	}
	_, guide, err := a.browserSkill(ctx, sess, owner.profile, model.Provider{Type: "acp"})
	if err != nil || !strings.Contains(guide, "lever browser attach") || strings.Contains(guide, "private-token") {
		t.Fatalf("unexpected guide %s %v", guide, err)
	}
	attach := func(auth string, want bool) {
		t.Helper()
		dir, err := a.AttachBrowserCLI(ctx, auth)
		if (err == nil) != want || want && dir == "" || err != nil && strings.Contains(err.Error(), "private-token") {
			t.Fatalf("attach: %s %v", dir, err)
		}
	}
	attach("Bearer wrong", false)
	attach("Bearer bound", true)
	if err := a.SetBrowserToken(""); err != nil || a.hasBrowserToken() {
		t.Fatal("clear", err)
	}
	attach("Bearer bound", false)
	if err := a.SetBrowserToken("invalid-private-token"); err != nil {
		t.Fatal(err)
	}
	attach("Bearer bound", false)
	if err := a.SetBrowserToken("export PLAYWRIGHT_MCP_EXTENSION_TOKEN='private-token';"); err != nil {
		t.Fatal(err)
	}
	attach("Bearer bound", true)
	owner.run.DisableWriteTools = true
	attach("Bearer bound", false)
	owner.run.DisableWriteTools = false
	cfg.AgentIDs = nil
	if _, err := a.SetBrowserCLI(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	attach("Bearer bound", false)
	dir := filepath.Join(a.Store.Dir, "sessions", sess.ID, "browser")
	markers := func() int {
		paths, err := filepath.Glob(filepath.Join(dir, ".attach-*"))
		if err != nil {
			t.Fatal(err)
		}
		return len(paths)
	}
	if markers() == 0 {
		t.Fatal("startup page released before the execution ended")
	}
	owner.cancel()
	waitUntil(t, time.Second, func() bool { return markers() == 0 }, "release startup pages")
	for _, key := range []string{"PLAYWRIGHT_MCP_INIT_PAGE", "PLAYWRIGHT_MCP_RESUME_SESSION", "PLAYWRIGHT_MCP_CONFIG"} {
		t.Run(key, func(t *testing.T) {
			t.Setenv(key, "1")
			if env := a.browserStartupTabEnv(ctx, dir); env != nil {
				t.Fatalf("overrode %s: %v", key, env)
			}
		})
	}
}

func TestBrowserStartupTab(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node.js unavailable")
	}
	cmd := exec.CommandContext(t.Context(), node, "--test", "browser_startup_tab.test.cjs")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("startup page lifecycle: %v\n%s", err, out)
	}
}
