package app

import (
	"os"
	"path/filepath"
	"testing"

	"lever/internal/model"
)

func TestResolveCLIInstallSpecWhitelist(t *testing.T) {
	lookAll := func(name string) (string, error) { return "/usr/bin/" + name, nil }

	for _, pluginID := range []string{"lever.claude", "lever.codex", "lever.pi", "lever.antigravity"} {
		spec, err := resolveCLIInstallSpec("darwin", pluginID, lookAll)
		if err != nil {
			t.Fatalf("darwin %s: unexpected err: %v", pluginID, err)
		}
		if spec.contributionID == "" {
			t.Fatalf("darwin %s: empty contributionID", pluginID)
		}
		if _, err := resolveCLIInstallSpec("windows", pluginID, lookAll); err != nil {
			t.Fatalf("windows %s: unexpected err: %v", pluginID, err)
		}
	}

	if _, err := resolveCLIInstallSpec("darwin", "lever.acp", lookAll); err == nil {
		t.Fatal("expected unsupported plugin to fail")
	}
	if _, err := resolveCLIInstallSpec("darwin", "evil;rm -rf /", lookAll); err == nil {
		t.Fatal("expected injected plugin id to fail")
	}
}

func TestStarterAgentPrefersProviderWithLocalAuthHint(t *testing.T) {
	dir := t.TempDir()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("LEVER_CODEX_PATH", executable)
	t.Setenv("LEVER_CLAUDE_PATH", executable)
	// Point CODEX_HOME to empty dir (unauthenticated) and CLAUDE_CONFIG_DIR to dir with credentials.
	codexHome := filepath.Join(dir, "codex-empty")
	claudeHome := filepath.Join(dir, "claude-authed")
	if err := os.MkdirAll(codexHome, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(claudeHome, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(claudeHome, ".credentials.json"), []byte(`{"claudeAiOauth":{"accessToken":"tok"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CODEX_HOME", codexHome)
	t.Setenv("OPENAI_API_KEY", "")
	t.Setenv("CODEX_API_KEY", "")
	t.Setenv("CODEX_ACCESS_TOKEN", "")
	t.Setenv("CLAUDE_CONFIG_DIR", claudeHome)

	a := openForStarterAgentTest(t, dir)
	ctx := t.Context()
	if _, err := a.ConnectLocalProviders(ctx); err != nil {
		t.Fatal(err)
	}
	state, err := a.Overview(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(state.Agents) != 1 {
		t.Fatalf("expected 1 starter agent, got %d", len(state.Agents))
	}
	if state.Agents[0].Profile.Provider != "claude" {
		t.Fatalf("expected starter agent to pick authenticated claude over unauthenticated codex, got %q", state.Agents[0].Profile.Provider)
	}
}

func TestImportDiscoveredMCPServerAppliesAgentScope(t *testing.T) {
	dir := t.TempDir()
	home := t.TempDir()
	claudeCfg := `{"mcpServers":{"demo":{"command":"npx","args":["-y","demo-mcp"],"env":{"API_TOKEN":"secret-123"}}}}`
	if err := os.WriteFile(filepath.Join(home, ".claude.json"), []byte(claudeCfg), 0600); err != nil {
		t.Fatal(err)
	}
	a := openForStarterAgentTest(t, dir)
	srv, err := a.importDiscoveredMCPServerFromHome(t.Context(), home, model.ImportDiscoveredMCPInput{
		Source:     "claude",
		Key:        "demo",
		AgentScope: model.AgentScopeAll,
	})
	if err != nil {
		t.Fatal(err)
	}
	if srv.AgentScope != model.AgentScopeAll {
		t.Fatalf("expected agentScope=all, got %q", srv.AgentScope)
	}
	if srv.ToolLoading != model.MCPToolLoadingAuto {
		t.Fatalf("expected default toolLoading=auto, got %q", srv.ToolLoading)
	}
}
