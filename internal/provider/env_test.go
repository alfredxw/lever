package provider

import (
	"context"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"lever/internal/model"
)

func TestValidateEnv(t *testing.T) {
	valid := model.Provider{
		Type: "antigravity",
		Env: map[string]string{
			"HTTP_PROXY":  "http://proxy.example:8118",
			"HTTPS_PROXY": "http://proxy.example:8118",
			"NO_PROXY":    "localhost,127.0.0.1,::1",
			"EMPTY_VALUE": "",
			"_LEADING":    "a=b=c",
		},
	}
	if err := ValidateEnv(valid); err != nil {
		t.Fatalf("expected valid env, got %v", err)
	}
	if runtime.GOOS != "windows" {
		bothCases := model.Provider{
			Type: "codex",
			Env: map[string]string{
				"HTTP_PROXY": "http://proxy.example:8118",
				"http_proxy": "http://proxy.example:8118",
			},
		}
		if err := ValidateEnv(bothCases); err != nil {
			t.Fatalf("expected distinct case keys on Unix, got %v", err)
		}
	}

	cases := []struct {
		name   string
		config model.Provider
	}{
		{"empty name", model.Provider{Type: "codex", Env: map[string]string{"": "1"}}},
		{"leading digit", model.Provider{Type: "codex", Env: map[string]string{"1BAD": "1"}}},
		{"dash in name", model.Provider{Type: "codex", Env: map[string]string{"BAD-NAME": "1"}}},
		{"equals in name", model.Provider{Type: "codex", Env: map[string]string{"A=B": "1"}}},
		{"long name", model.Provider{Type: "codex", Env: map[string]string{strings.Repeat("A", MaxEnvNameLen+1): "1"}}},
		{"reserved codex home", model.Provider{Type: "codex", Env: map[string]string{"CODEX_HOME": "/tmp/x"}}},
		{"reserved codex home lowercase", model.Provider{Type: "codex", Env: map[string]string{"codex_home": "/tmp/x"}}},
		{"reserved claude config dir", model.Provider{Type: "claude", Env: map[string]string{"CLAUDE_CONFIG_DIR": "/tmp/x"}}},
		{"reserved pi config dir", model.Provider{Type: "pi", Env: map[string]string{"PI_CODING_AGENT_DIR": "/tmp/x"}}},
		{"newline in value", model.Provider{Type: "acp", Env: map[string]string{"FOO": "line1\nline2"}}},
		{"cr in value", model.Provider{Type: "acp", Env: map[string]string{"FOO": "line1\rline2"}}},
		{"nul in value", model.Provider{Type: "acp", Env: map[string]string{"FOO": "a\x00b"}}},
		{"long value", model.Provider{Type: "acp", Env: map[string]string{"FOO": strings.Repeat("x", MaxEnvValueLen+1)}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := ValidateEnv(tc.config); err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
		})
	}

	tooMany := model.Provider{Type: "acp", Env: make(map[string]string, MaxEnvVars+1)}
	for i := range MaxEnvVars + 1 {
		tooMany.Env["VAR_"+string(rune('A'+i/26))+string(rune('A'+i%26))+string(rune('0'+i%10))] = "1"
	}
	if err := ValidateEnv(tooMany); err == nil {
		t.Fatal("expected error when exceeding MaxEnvVars")
	}

	// Non-matching driver's config var is allowed (e.g. CODEX_HOME on an ACP wrapper).
	if err := ValidateEnv(model.Provider{Type: "acp", Env: map[string]string{"CODEX_HOME": "/tmp/x"}}); err != nil {
		t.Fatalf("unexpected error for non-reserved var on acp: %v", err)
	}
}

func TestApplyProfileEnvironmentPrecedence(t *testing.T) {
	t.Run("configured env overrides host and survives managed profile stripping", func(t *testing.T) {
		cmd := &exec.Cmd{
			Env: []string{
				"PATH=/usr/bin",
				"HTTP_PROXY=http://host.example:8080",
				"ANTHROPIC_API_KEY=host-key",
				"ANTHROPIC_BASE_URL=https://host.example",
				"CLAUDECODE=1",
			},
		}
		config := model.Provider{
			Type:              "claude",
			ManagedProfile:    true,
			ConfigDir:         "/tmp/claude-profile",
			AutoCompactWindow: 300000,
			Env: map[string]string{
				"HTTP_PROXY":                      "http://custom.example:8118",
				"ANTHROPIC_BASE_URL":              "https://custom.example",
				"CLAUDE_CODE_ENTRYPOINT":          "custom-entry",
				"CLAUDE_CODE_AUTO_COMPACT_WINDOW": "123456",
			},
		}
		if err := applyProfile(cmd, config); err != nil {
			t.Fatal(err)
		}
		got := envMap(cmd.Env)
		if got["HTTP_PROXY"] != "http://custom.example:8118" {
			t.Fatalf("HTTP_PROXY = %q", got["HTTP_PROXY"])
		}
		if _, leaked := got["ANTHROPIC_API_KEY"]; leaked {
			t.Fatal("host ANTHROPIC_API_KEY leaked into managed profile")
		}
		if _, leaked := got["CLAUDECODE"]; leaked {
			t.Fatal("host CLAUDECODE leaked into child")
		}
		if got["ANTHROPIC_BASE_URL"] != "https://custom.example" {
			t.Fatalf("explicit ANTHROPIC_BASE_URL = %q", got["ANTHROPIC_BASE_URL"])
		}
		if got["CLAUDE_CODE_ENTRYPOINT"] != "custom-entry" {
			t.Fatalf("explicit CLAUDE_CODE_ENTRYPOINT = %q", got["CLAUDE_CODE_ENTRYPOINT"])
		}
		if got["CLAUDE_CONFIG_DIR"] != "/tmp/claude-profile" {
			t.Fatalf("CLAUDE_CONFIG_DIR = %q", got["CLAUDE_CONFIG_DIR"])
		}
		if got["CLAUDE_CODE_AUTO_COMPACT_WINDOW"] != "300000" {
			t.Fatalf("AutoCompactWindow should take precedence, got %q", got["CLAUDE_CODE_AUTO_COMPACT_WINDOW"])
		}
	})

	t.Run("managed antigravity applies custom env while protecting managed invariants", func(t *testing.T) {
		stateDir := t.TempDir()
		binDir := t.TempDir()
		acpName, harnessName := antigravityNames()
		acpPath := filepath.Join(binDir, acpName)
		harnessPath := filepath.Join(binDir, harnessName)
		for _, p := range []string{acpPath, harnessPath} {
			if err := os.WriteFile(p, []byte("#!/bin/sh\n"), 0700); err != nil {
				t.Fatal(err)
			}
		}
		config := model.Provider{
			ID:   "agy-managed",
			Type: "antigravity",
			Env: map[string]string{
				"HTTPS_PROXY":              "http://proxy.example:8118",
				"NO_PROXY":                 "localhost,127.0.0.1",
				"GEMINI_HOME":              "/should-not-override",
				"BROWSER":                  "/should-not-override",
				"ANTIGRAVITY_HARNESS_PATH": "/should-not-override",
			},
		}
		ctx := WithStateDir(context.Background(), stateDir)
		cmd, _, cleanup, err := antigravityCommand(ctx, config, acpPath, t.TempDir(), nil, false)
		if err != nil {
			t.Fatal(err)
		}
		defer cleanup()
		got := envMap(cmd.Env)
		if got["HTTPS_PROXY"] != "http://proxy.example:8118" || got["NO_PROXY"] != "localhost,127.0.0.1" {
			t.Fatalf("proxy env did not reach managed antigravity: %v", got)
		}
		if got["GEMINI_HOME"] == "/should-not-override" || got["GEMINI_HOME"] == "" {
			t.Fatalf("managed GEMINI_HOME was overridden: %q", got["GEMINI_HOME"])
		}
		if !strings.Contains(got["BROWSER"], "--antigravity-auth-url") {
			t.Fatalf("managed BROWSER hook was overridden: %q", got["BROWSER"])
		}
		if got["ANTIGRAVITY_HARNESS_PATH"] == "/should-not-override" || got["ANTIGRAVITY_HARNESS_PATH"] == "" {
			t.Fatalf("managed harness path was overridden: %q", got["ANTIGRAVITY_HARNESS_PATH"])
		}
	})

	t.Run("local agy cli applies custom env while keeping browser hook", func(t *testing.T) {
		config := model.Provider{
			ID:      "antigravity",
			Type:    "antigravity",
			Command: "agy",
			Env: map[string]string{
				"HTTPS_PROXY": "http://proxy.example:8118",
				"BROWSER":     "/should-not-override",
			},
		}
		cmd, _, cleanup, err := antigravityCommand(context.Background(), config, "/usr/local/bin/agy", t.TempDir(), nil, true)
		if err != nil {
			t.Fatal(err)
		}
		defer cleanup()
		got := envMap(cmd.Env)
		if got["HTTPS_PROXY"] != "http://proxy.example:8118" {
			t.Fatalf("HTTPS_PROXY = %q", got["HTTPS_PROXY"])
		}
		if !strings.Contains(got["BROWSER"], "--antigravity-auth-url") {
			t.Fatalf("BROWSER hook was overridden: %q", got["BROWSER"])
		}
	})

	t.Run("configured proxy env clears opposite-case inherited proxy vars", func(t *testing.T) {
		cmd := &exec.Cmd{
			Env: []string{
				"PATH=/usr/bin",
				"http_proxy=http://host-old.example:8080",
				"https_proxy=http://host-old.example:8080",
				"all_proxy=socks5://host-old.example:1080",
				"no_proxy=old.local",
				"foo=host-lower",
			},
		}
		config := model.Provider{
			Type: "antigravity",
			Env: map[string]string{
				"HTTPS_PROXY": "http://127.0.0.1:18118",
				"HTTP_PROXY":  "",
				"NO_PROXY":    "localhost,127.0.0.1",
				"FOO":         "custom-upper",
			},
		}
		if err := applyProfile(cmd, config); err != nil {
			t.Fatal(err)
		}
		got := envMap(cmd.Env)
		if got["HTTPS_PROXY"] != "http://127.0.0.1:18118" {
			t.Fatalf("HTTPS_PROXY = %q", got["HTTPS_PROXY"])
		}
		if _, leaked := got["https_proxy"]; leaked {
			t.Fatalf("inherited lowercase https_proxy was not cleared: %v", got)
		}
		if v, ok := got["HTTP_PROXY"]; !ok || v != "" {
			t.Fatalf("HTTP_PROXY = %q (present=%v), want empty override", v, ok)
		}
		if _, leaked := got["http_proxy"]; leaked {
			t.Fatalf("inherited lowercase http_proxy was not cleared: %v", got)
		}
		if _, leaked := got["no_proxy"]; leaked {
			t.Fatalf("inherited lowercase no_proxy was not cleared: %v", got)
		}
		// Unconfigured proxy vars and non-proxy vars keep host values.
		if got["all_proxy"] != "socks5://host-old.example:1080" {
			t.Fatalf("unconfigured all_proxy changed: %q", got["all_proxy"])
		}
		if runtime.GOOS != "windows" && got["foo"] != "host-lower" {
			t.Fatalf("non-proxy lowercase var was unexpectedly cleared: %v", got)
		}
	})

	t.Run("applyProfile and managed antigravity strip inherited Lever control-plane env", func(t *testing.T) {
		t.Setenv("LEVER_EXECUTION_TOKEN", "host-exec-secret")
		t.Setenv("LEVER_AGENT_URL", "http://127.0.0.1:4778/agent-cli")
		t.Setenv("LEVER_MCP_TOKEN", "host-mcp-secret")
		t.Setenv("LEVER_MCP_TOKEN_FILE", "/tmp/host-mcp-token")
		t.Setenv("LEVER_MCP_URL", "http://127.0.0.1:4778/mcp")
		t.Setenv("LEVER_DATA_DIR", "/tmp/host-lever-data")
		t.Setenv("LEVER_PUSH_CONFIG", "/tmp/host-push.json")
		t.Setenv("LEVER_RELAY_TOKEN", "host-relay-secret")

		cmd := &exec.Cmd{
			Env: []string{
				"PATH=/usr/bin",
				"LEVER_EXECUTION_TOKEN=leaked-exec",
				"LEVER_AGENT_URL=http://127.0.0.1:4778/agent-cli",
				"LEVER_MCP_TOKEN=leaked-mcp",
				"LEVER_MCP_TOKEN_FILE=/tmp/leaked-token",
				"LEVER_MCP_URL=http://127.0.0.1:4778/mcp",
				"LEVER_MCP_BRIDGE_URL=http://127.0.0.1:4778/bridge",
				"LEVER_MCP_BRIDGE_HEADERS={}",
				"LEVER_DATA_DIR=/tmp/leaked-data",
				"LEVER_PUSH_CONFIG=/tmp/leaked-push.json",
				"LEVER_RELAY_TOKEN=leaked-relay",
			},
		}
		if err := applyProfile(cmd, model.Provider{Type: "codex"}); err != nil {
			t.Fatal(err)
		}
		got := envMap(cmd.Env)
		for _, secret := range []string{
			"LEVER_EXECUTION_TOKEN", "LEVER_AGENT_URL", "LEVER_MCP_TOKEN",
			"LEVER_MCP_TOKEN_FILE", "LEVER_MCP_URL", "LEVER_MCP_BRIDGE_URL",
			"LEVER_MCP_BRIDGE_HEADERS", "LEVER_DATA_DIR", "LEVER_PUSH_CONFIG",
			"LEVER_RELAY_TOKEN",
		} {
			if _, leaked := got[secret]; leaked {
				t.Fatalf("applyProfile leaked %s into provider env", secret)
			}
		}

		// Also verify managed antigravityCommand strips control-plane env inherited from os.Environ().
		stateDir := t.TempDir()
		binDir := t.TempDir()
		acpName, harnessName := antigravityNames()
		acpPath := filepath.Join(binDir, acpName)
		harnessPath := filepath.Join(binDir, harnessName)
		for _, p := range []string{acpPath, harnessPath} {
			if err := os.WriteFile(p, []byte("#!/bin/sh\n"), 0700); err != nil {
				t.Fatal(err)
			}
		}
		agyCmd, _, cleanup, err := antigravityCommand(WithStateDir(context.Background(), stateDir), model.Provider{ID: "agy-managed", Type: "antigravity"}, acpPath, t.TempDir(), nil, false)
		if err != nil {
			t.Fatal(err)
		}
		defer cleanup()
		agyGot := envMap(agyCmd.Env)
		for _, secret := range []string{
			"LEVER_EXECUTION_TOKEN", "LEVER_AGENT_URL", "LEVER_MCP_TOKEN",
			"LEVER_MCP_TOKEN_FILE", "LEVER_MCP_URL", "LEVER_DATA_DIR",
			"LEVER_PUSH_CONFIG", "LEVER_RELAY_TOKEN",
		} {
			if _, leaked := agyGot[secret]; leaked {
				t.Fatalf("managed antigravityCommand leaked %s", secret)
			}
		}
	})
}

func TestClaudeLaunchSpecIncludesEnv(t *testing.T) {
	base := Input{Provider: model.Provider{ID: "claude", Type: "claude"}}
	withEnv := Input{Provider: model.Provider{ID: "claude", Type: "claude", Env: map[string]string{"HTTPS_PROXY": "http://proxy.example:8118"}}}
	s1 := newClaudeLaunchSpec(base, "/bin/claude", "/tmp", "lever", nil)
	s2 := newClaudeLaunchSpec(withEnv, "/bin/claude", "/tmp", "lever", nil)
	if reflect.DeepEqual(s1, s2) {
		t.Fatal("expected claude launch spec to change when Provider.Env changes")
	}
}

func TestHTTPClientForEnvProxy(t *testing.T) {
	t.Setenv("HTTPS_PROXY", "http://host-proxy.example:8080")
	if got := httpClientForEnv(nil); got != http.DefaultClient {
		t.Fatal("expected http.DefaultClient when env is empty")
	}
	if got := httpClientForEnv(map[string]string{"FOO": "bar"}); got != http.DefaultClient {
		t.Fatal("expected http.DefaultClient when no proxy vars are configured")
	}
	client := httpClientForEnv(map[string]string{
		"HTTPS_PROXY": "http://custom-proxy.example:8118",
		"NO_PROXY":    "direct.example",
	})
	transport, ok := client.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("unexpected transport type %T", client.Transport)
	}
	proxyURL, err := transport.Proxy(&http.Request{URL: &url.URL{Scheme: "https", Host: "dl.google.com"}})
	if err != nil || proxyURL == nil || proxyURL.String() != "http://custom-proxy.example:8118" {
		t.Fatalf("unexpected proxy URL: %v, err=%v", proxyURL, err)
	}
	directURL, err := transport.Proxy(&http.Request{URL: &url.URL{Scheme: "https", Host: "direct.example"}})
	if err != nil || directURL != nil {
		t.Fatalf("expected direct connection for NO_PROXY host, got %v, err=%v", directURL, err)
	}

	disabled := httpClientForEnv(map[string]string{"HTTPS_PROXY": ""})
	disabledTransport := disabled.Transport.(*http.Transport)
	bypassed, err := disabledTransport.Proxy(&http.Request{URL: &url.URL{Scheme: "https", Host: "dl.google.com"}})
	if err != nil || bypassed != nil {
		t.Fatalf("expected empty HTTPS_PROXY to override host proxy, got %v, err=%v", bypassed, err)
	}
}

func TestApplyWorkspaceEnvRespectsUserOverrideAndLaunchSpec(t *testing.T) {
	config := model.Provider{
		ID:   "codex",
		Type: "codex",
		Env: map[string]string{
			"LEVER_PORT_OFFSET": "999",
		},
	}
	cmd := exec.Command("echo")
	cmd.Env = []string{"PATH=/usr/bin"}
	if err := applyProfile(cmd, config); err != nil {
		t.Fatal(err)
	}
	wsEnv := map[string]string{
		"LEVER_SOURCE_ROOT":   "/repo",
		"LEVER_WORKTREE_SLOT": "2",
		"LEVER_PORT_OFFSET":   "200",
	}
	applyWorkspaceEnv(cmd, config, wsEnv)
	got := envMap(cmd.Env)
	if got["LEVER_SOURCE_ROOT"] != "/repo" || got["LEVER_WORKTREE_SLOT"] != "2" {
		t.Fatalf("expected workspace env injected, got %+v", got)
	}
	if got["LEVER_PORT_OFFSET"] != "999" {
		t.Fatalf("expected explicit Provider.Env override to win, got %q", got["LEVER_PORT_OFFSET"])
	}

	s1 := newCommonLaunchSpec(Input{Provider: model.Provider{ID: "codex", Type: "codex"}, WorkspaceEnv: map[string]string{"LEVER_WORKTREE_SLOT": "1"}}, "/bin/codex", "/wt1")
	s2 := newCommonLaunchSpec(Input{Provider: model.Provider{ID: "codex", Type: "codex"}, WorkspaceEnv: map[string]string{"LEVER_WORKTREE_SLOT": "2"}}, "/bin/codex", "/wt1")
	if reflect.DeepEqual(s1, s2) {
		t.Fatal("expected commonLaunchSpec to differentiate distinct WorkspaceEnv values")
	}
}
