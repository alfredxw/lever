package app

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"lever/internal/model"
)

func cuaPreset() model.MCPServer {
	return model.MCPServer{ID: cuaDriverMCPID, Command: "cua-driver", Args: []string{"mcp"}, Enabled: true,
		Transport: "stdio", AgentScope: model.AgentScopeAll, Probe: &model.MCPProbeResult{OK: true}}
}

func TestCuaCLIPreset(t *testing.T) {
	if !prefersCuaCLI(cuaPreset()) {
		t.Fatal("default preset should prefer CLI")
	}
	for name, change := range map[string]func(*model.MCPServer){
		"off":             func(s *model.MCPServer) { s.Enabled = false },
		"selected":        func(s *model.MCPServer) { s.AgentScope = model.AgentScopeSelected },
		"legacy selected": func(s *model.MCPServer) { s.AgentScope = "" },
		"disabled tool":   func(s *model.MCPServer) { s.DisabledTools = []string{"click"} },
		"custom":          func(s *model.MCPServer) { s.Command = "other" },
		"grant":           func(s *model.MCPServer) { s.Args = []string{"mcp", "--grant", "existing-profile"} },
		"env":             func(s *model.MCPServer) { s.Env = map[string]string{"MODE": "custom"} },
		"secret":          func(s *model.MCPServer) { s.SecretEnvKeys = []string{"KEY"} },
		"workspace":       func(s *model.MCPServer) { s.Isolation = model.MCPIsolationWorkspace },
		"direct":          func(s *model.MCPServer) { s.ToolLoading = model.MCPToolLoadingDirect },
		"on demand":       func(s *model.MCPServer) { s.ToolLoading = model.MCPToolLoadingOnDemand },
		"unverified":      func(s *model.MCPServer) { s.Probe = nil },
	} {
		s := cuaPreset()
		change(&s)
		if prefersCuaCLI(s) {
			t.Errorf("%s must not switch to CLI", name)
		}
	}
}

func TestCuaCLIRouting(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fixture")
	}
	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Shutdown() })
	bin := filepath.Join(t.TempDir(), "cua-driver")
	a.cuaInstaller = &cuaInstallerConfig{lookExecutable: func(string) (string, error) { return bin, nil }}
	const script = `#!/bin/sh
case "$1" in
status) echo "tool calls: open";;
manifest) echo '{"subcommands":[{"name":"call","args":[{"name":"--screenshot-out-file"}]},{"name":"list-tools"},{"name":"describe"}]}';;
*) exit 1;;
esac
`
	for _, tc := range []struct {
		name, kind, plugin, permission string
		cli                            bool
	}{
		{"codex", "codex", "", "", true}, {"claude", "claude", "", "", true}, {"pi", "pi", "", "", true},
		{"antigravity", "antigravity", "", "", true}, {"dsh", "acp", "lever.dsh", "", true},
		{"generic", "acp", "", "", false}, {"plan", "claude", "", "plan", false}, {"readonly", "codex", "", "read_only", false},
		{"disabled", "codex", "", "", false}, {"cold", "codex", "", "", false}, {"legacy", "pi", "", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := script
			if tc.name == "cold" {
				body = "#!/bin/sh\nexit 1\n"
			}
			if tc.name == "legacy" {
				body = strings.ReplaceAll(body, "--screenshot-out-file", "--other")
			}
			if err := os.WriteFile(bin, []byte(body), 0700); err != nil {
				t.Fatal(err)
			}
			e := &execution{app: a, ctx: t.Context(), provider: model.Provider{Type: tc.kind, PluginID: tc.plugin}}
			e.run.Selection.Permission = tc.permission
			profile := model.Profile{}
			if tc.name == "disabled" {
				profile.DisabledSkills = []string{"lever-cua"}
			}
			other := model.MCPServer{ID: "docs", Enabled: true, AgentScope: model.AgentScopeAll}
			rows, hint := e.prepareCuaCLI([]model.MCPServer{a.decorateMCPServer(cuaPreset()), other}, &profile, t.TempDir())
			if (hint != "") != tc.cli || (len(profile.Skills) == 1) != tc.cli {
				t.Fatalf("hint %q, skills %v", hint, profile.Skills)
			}
			managed, deferred := a.gatewayMCPServers(rows, nil, e.provider, "", "http://127.0.0.1:1234", "token")
			if len(deferred) != 0 || len(managed) != len(rows) || managed[len(managed)-1].ID != "docs" || (len(managed) == 1) != tc.cli {
				t.Fatalf("servers %+v, deferred %v", managed, deferred)
			}
			if tc.cli {
				data, err := os.ReadFile(filepath.Join(profile.Skills[0], "SKILL.md"))
				if err != nil || !strings.Contains(string(data), "cua-driver call") || !strings.Contains(string(data), "--screenshot-out-file") {
					t.Fatalf("missing native guide: %v", err)
				}
			}
		})
	}
}
