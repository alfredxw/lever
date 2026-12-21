package provider

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"lever/internal/model"
)

func TestAgentPermissionAtTargetRuntime(t *testing.T) {
	for _, tc := range []struct {
		provider                model.Provider
		ask, auto, full, legacy string
	}{
		{model.Provider{Type: "codex"}, "ask", "auto_review", "full_access", "read_only"},
		{model.Provider{Type: "claude"}, "ask", "auto", "full_access", "plan"},
		{model.Provider{Type: "pi"}, "ask", "accept_edits", "full_access", "ask"},
		{model.Provider{Type: "antigravity", Command: "agy"}, "default", "auto", "turbo", "request-review"},
	} {
		catalog := NormalizeCatalog(tc.provider, model.Catalog{Permissions: []model.PermissionInfo{{ID: "default"}, {ID: "auto"}}})
		advertised := ApplyDefaultPermission(tc.provider, catalog, model.DefaultPermissionYOLO)
		for policy, want := range map[model.AgentPermissionPolicy]string{
			model.AgentPermissionAsk: tc.ask, model.AgentPermissionAuto: tc.auto,
			model.AgentPermissionFullAccess: tc.full, model.AgentPermissionReadOnly: tc.legacy,
		} {
			for _, discovered := range []*model.Catalog{nil, &catalog} {
				if got, ok := PermissionForPolicy(tc.provider, discovered, policy, model.DefaultPermissionYOLO); !ok || got != want {
					t.Errorf("%s %s: got (%q, %t), want %q", tc.provider.Type, policy, got, ok, want)
				}
			}
			if got := advertised.PolicyPermissions[string(policy)]; got != want {
				t.Errorf("%s advertises %q for %s, want %q", tc.provider.Type, got, policy, want)
			}
		}
	}
	config := model.Provider{Type: "acp"}
	catalog := model.Catalog{DefaultPermission: "native-default", Permissions: []model.PermissionInfo{
		{ID: "p1", Name: "Ask"}, {ID: "p2", Mode: "full_access"},
	}}
	for _, tc := range []struct {
		policy model.AgentPermissionPolicy
		want   string
		ok     bool
	}{{"", "p2", true}, {"ask", "p1", true}, {"auto", "", false}, {"full_access", "p2", true}} {
		if got, ok := PermissionForPolicy(config, &catalog, tc.policy, model.DefaultPermissionYOLO); got != tc.want || ok != tc.ok {
			t.Errorf("ACP %s: got (%q, %t), want (%q, %t)", tc.policy, got, ok, tc.want, tc.ok)
		}
	}
}

func TestACPDelegationUsesDeclaredModesForOpaqueIDs(t *testing.T) {
	config := model.Provider{Type: "acp"}
	catalog := model.Catalog{Permissions: []model.PermissionInfo{{ID: "p1", Name: "Ask"}, {ID: "p2", Mode: "full_access"}}}
	if got := DelegationPermissionMode(config, &catalog, "p1"); got != "ask" {
		t.Fatal("wrong parent limit", got)
	}
	if id, ok := CapPermission(config, &catalog, "p2", "ask"); !ok || id != "p1" {
		t.Fatal("child exceeded parent limit", id, ok)
	}
	if _, ok := CapPermission(config, &catalog, "p2", "read_only"); ok {
		t.Fatal("target does not offer a read-only mode")
	}
}

func TestDefaultPermissionForModeAcrossProviders(t *testing.T) {
	cases := []struct {
		name     string
		provider model.Provider
		wantAuto string
		wantYOLO string
	}{
		{"codex", model.Provider{ID: "codex", Type: "codex"}, "auto_review", "full_access"},
		{"claude", model.Provider{ID: "claude", Type: "claude"}, "auto", "full_access"},
		{"pi", model.Provider{ID: "pi", Type: "pi"}, "accept_edits", "full_access"},
		{"antigravity-cli", model.Provider{ID: "antigravity", Type: "antigravity", Command: "agy"}, "auto", "turbo"},
		{"antigravity-managed", model.Provider{ID: "agy-managed", Type: "antigravity"}, "", ""},
		{"acp", model.Provider{ID: "custom", Type: "acp"}, "", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := DefaultPermissionForMode(tc.provider, model.DefaultPermissionAuto); got != tc.wantAuto {
				t.Fatalf("Auto default = %q, want %q", got, tc.wantAuto)
			}
			if got := DefaultPermissionForMode(tc.provider, model.DefaultPermissionYOLO); got != tc.wantYOLO {
				t.Fatalf("YOLO default = %q, want %q", got, tc.wantYOLO)
			}
		})
	}
}

func TestDefaultPermissionForCatalog(t *testing.T) {
	agyCLI := model.Catalog{
		DefaultPermission: "default",
		Permissions: []model.PermissionInfo{
			{ID: "request-review", Mode: "request_review"},
			{ID: "default", Mode: "ask"},
			{ID: "auto", Mode: "auto"},
			{ID: "turbo", Mode: "full_access"},
		},
	}
	if got := DefaultPermissionForCatalog(agyCLI, model.DefaultPermissionAuto); got != "auto" {
		t.Fatalf("agy CLI auto = %q, want auto", got)
	}
	if got := DefaultPermissionForCatalog(agyCLI, model.DefaultPermissionYOLO); got != "turbo" {
		t.Fatalf("agy CLI yolo = %q, want turbo", got)
	}

	agyManaged := model.Catalog{
		DefaultPermission: "default",
		Permissions: []model.PermissionInfo{
			{ID: "default", Mode: "ask"},
			{ID: "auto", Mode: "auto"},
			{ID: "yolo", Mode: "full_access"},
		},
	}
	if got := DefaultPermissionForCatalog(agyManaged, model.DefaultPermissionAuto); got != "auto" {
		t.Fatalf("agy managed auto = %q, want auto", got)
	}
	if got := DefaultPermissionForCatalog(agyManaged, model.DefaultPermissionYOLO); got != "yolo" {
		t.Fatalf("agy managed yolo = %q, want yolo", got)
	}

	opaqueACP := model.Catalog{
		DefaultPermission: "review-mode",
		Permissions: []model.PermissionInfo{
			{ID: "review-mode", Name: "Review"},
			{ID: "build-mode", Name: "Build"},
		},
	}
	if got := DefaultPermissionForCatalog(opaqueACP, model.DefaultPermissionAuto); got != "review-mode" {
		t.Fatalf("opaque ACP auto = %q, want review-mode", got)
	}
	if got := DefaultPermissionForCatalog(opaqueACP, model.DefaultPermissionYOLO); got != "review-mode" {
		t.Fatalf("opaque ACP yolo = %q, want review-mode", got)
	}

	namedACP := model.Catalog{
		DefaultPermission: "ask-user",
		Permissions: []model.PermissionInfo{
			{ID: "ask-user", Name: "Ask"},
			{ID: "auto-mode", Name: "Auto"},
			{ID: "yolo-mode", Name: "YOLO"},
		},
	}
	if got := DefaultPermissionForCatalog(namedACP, model.DefaultPermissionAuto); got != "auto-mode" {
		t.Fatalf("named ACP auto = %q, want auto-mode", got)
	}
	if got := DefaultPermissionForCatalog(namedACP, model.DefaultPermissionYOLO); got != "yolo-mode" {
		t.Fatalf("named ACP yolo = %q, want yolo-mode", got)
	}
}

func TestSelectionResolvesLegacyAntigravityPermission(t *testing.T) {
	for _, tc := range []struct {
		kind, command, permission, want string
	}{
		{"antigravity", "agy", "full_access", "turbo"},
		{"antigravity", "/opt/bin/agy", "full_access", "turbo"},
		{"antigravity", "agy", "auto", "auto"},
		{"antigravity", "agy", "default", "default"},
		{"antigravity", "agy", "unknown", "unknown"},
		{"antigravity", "managed", "full_access", "full_access"},
		{"acp", "agy", "full_access", "full_access"},
		{"codex", "codex", "full_access", "full_access"},
		{"claude", "claude", "full_access", "full_access"},
		{"pi", "pi", "full_access", "full_access"},
	} {
		config := model.Provider{Type: tc.kind, Command: tc.command}
		saved := model.Selection{Provider: "custom", Permission: tc.permission}
		for _, input := range []model.Selection{saved, {Provider: saved.Provider}} {
			got, err := ResolveSelectionWithDefault(input, saved, config, "")
			if err != nil || got.Permission != tc.want {
				t.Errorf("%s %s input=%q: got %q, %v; want %q", tc.kind, tc.command, input.Permission, got.Permission, err, tc.want)
			}
		}
	}
}

func TestAntigravityPresetArgsSetsAllowNonWorkspaceAccessExplicitly(t *testing.T) {
	geminiHome := t.TempDir()
	t.Setenv("GEMINI_HOME", geminiHome)
	cliDir := filepath.Join(geminiHome, "antigravity-cli")
	if err := os.MkdirAll(cliDir, 0o700); err != nil {
		t.Fatal(err)
	}
	userPath := filepath.Join(cliDir, "settings.json")
	if err := os.WriteFile(userPath, []byte(`{"allowNonWorkspaceAccess":true,"customKey":"keep"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	cwd := t.TempDir()
	for _, tc := range []struct {
		id              string
		wantNonWork     bool
		wantSandbox     bool
		wantToolPerm    string
	}{
		{"request-review", false, false, "request-review"},
		{"default", false, true, "proceed-in-sandbox"},
		{"auto", false, true, "request-review"},
		{antigravityTurbo, true, false, "always-proceed"},
	} {
		t.Run(tc.id, func(t *testing.T) {
			preset := antigravityCLIPreset(tc.id)
			if preset == nil {
				t.Fatalf("missing preset %q", tc.id)
			}
			args, _, cleanup, err := antigravityPresetArgs(cwd, preset)
			if err != nil {
				t.Fatalf("antigravityPresetArgs(%s): %v", tc.id, err)
			}
			var cliDirName string
			for i := 0; i+1 < len(args); i++ {
				if args[i] == "--cli_dir_name" {
					cliDirName = args[i+1]
				}
			}
			if cliDirName == "" {
				cleanup()
				t.Fatalf("missing --cli_dir_name in args: %v", args)
			}
			raw, err := os.ReadFile(filepath.Join(cliDir, cliDirName, "settings.json"))
			if err != nil {
				cleanup()
				t.Fatal(err)
			}
			var got map[string]any
			if err := json.Unmarshal(raw, &got); err != nil {
				cleanup()
				t.Fatal(err)
			}
			val, present := got["allowNonWorkspaceAccess"]
			if !present || val != tc.wantNonWork {
				cleanup()
				t.Fatalf("%s: allowNonWorkspaceAccess = (%v, present=%v), want %v", tc.id, val, present, tc.wantNonWork)
			}
			if got["enableTerminalSandbox"] != tc.wantSandbox || got["toolPermission"] != tc.wantToolPerm {
				cleanup()
				t.Fatalf("%s: unexpected preset fields: %v", tc.id, got)
			}
			if got["customKey"] != "keep" {
				cleanup()
				t.Fatalf("%s: custom user key lost: %v", tc.id, got)
			}
			cleanup()

			// User's original settings.json must remain untouched.
			userRaw, err := os.ReadFile(userPath)
			if err != nil {
				t.Fatal(err)
			}
			var userGot map[string]any
			if err := json.Unmarshal(userRaw, &userGot); err != nil {
				t.Fatal(err)
			}
			if userGot["allowNonWorkspaceAccess"] != true || userGot["customKey"] != "keep" {
				t.Fatalf("user settings.json was unexpectedly modified: %v", userGot)
			}
		})
	}
}
