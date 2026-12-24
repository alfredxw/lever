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
		policy     model.AgentPermissionPolicy
		want       string
		wantStatus model.PermissionResolutionStatus
	}{
		{"", "p2", model.PermissionResolutionExact},
		{"ask", "p1", model.PermissionResolutionExact},
		// Auto safely steps down to Ask instead of escalating to full_access or hard-failing.
		{"auto", "p1", model.PermissionResolutionSteppedDown},
		{"full_access", "p2", model.PermissionResolutionExact},
		{"read_only", "p1", model.PermissionResolutionSteppedDown},
	} {
		res := ResolvePermissionPolicy(config, &catalog, tc.policy, model.DefaultPermissionYOLO)
		if res.Permission != tc.want || res.Status != tc.wantStatus {
			t.Errorf("ACP %s: got (%q, %s), want (%q, %s)", tc.policy, res.Permission, res.Status, tc.want, tc.wantStatus)
		}
	}
}

func TestMonotonicLatticeNeverEscalatesAndHandlesCamelCaseAndOpaqueModes(t *testing.T) {
	config := model.Provider{Type: "acp"}

	// 1. CamelCase ACP modes (e.g. acceptEdits, bypassPermissions, dontAsk) resolve accurately.
	camelCatalog := model.Catalog{
		DefaultPermission: "default",
		Permissions: []model.PermissionInfo{
			{ID: "default", Name: "Default"},
			{ID: "acceptEdits", Name: "Accept edits"},
			{ID: "plan", Name: "Plan"},
			{ID: "bypassPermissions", Name: "Bypass permissions"},
		},
	}
	for _, tc := range []struct {
		policy model.AgentPermissionPolicy
		want   string
		status model.PermissionResolutionStatus
	}{
		{model.AgentPermissionAsk, "default", model.PermissionResolutionExact},
		{model.AgentPermissionAuto, "acceptEdits", model.PermissionResolutionExact},
		{model.AgentPermissionFullAccess, "bypassPermissions", model.PermissionResolutionExact},
		{model.AgentPermissionReadOnly, "plan", model.PermissionResolutionExact},
	} {
		res := ResolvePermissionPolicy(config, &camelCatalog, tc.policy, model.DefaultPermissionAuto)
		if res.Permission != tc.want || res.Status != tc.status {
			t.Errorf("camelCase ACP %q: got (%q, %s), want (%q, %s)", tc.policy, res.Permission, res.Status, tc.want, tc.status)
		}
	}

	// 2. Runtime offering only full_access MUST NOT escalate ask, auto, inherit(auto), or read_only.
	yoloOnly := model.Catalog{
		DefaultPermission: "danger-full-access",
		Permissions: []model.PermissionInfo{
			{ID: "danger-full-access", Name: "Danger Full Access"},
		},
	}
	for _, tc := range []struct {
		policy model.AgentPermissionPolicy
		global model.DefaultPermissionMode
		want   string
		status model.PermissionResolutionStatus
	}{
		{model.AgentPermissionFullAccess, model.DefaultPermissionAuto, "danger-full-access", model.PermissionResolutionExact},
		{model.AgentPermissionInherit, model.DefaultPermissionYOLO, "danger-full-access", model.PermissionResolutionExact},
		{model.AgentPermissionInherit, model.DefaultPermissionAuto, "", model.PermissionResolutionUnsupported},
		{model.AgentPermissionAuto, model.DefaultPermissionAuto, "", model.PermissionResolutionUnsupported},
		{model.AgentPermissionAsk, model.DefaultPermissionAuto, "", model.PermissionResolutionUnsupported},
		{model.AgentPermissionReadOnly, model.DefaultPermissionAuto, "", model.PermissionResolutionUnsupported},
	} {
		res := ResolvePermissionPolicy(config, &yoloOnly, tc.policy, tc.global)
		if res.Permission != tc.want || res.Status != tc.status {
			t.Errorf("yoloOnly policy=%q global=%q: got (%q, %s), want (%q, %s)", tc.policy, tc.global, res.Permission, res.Status, tc.want, tc.status)
		}
	}

	// 3. Opaque custom ACP modes use runtime_default consistently across inherit/ask/auto/full_access,
	//    while legacy read_only stays fail-closed.
	opaque := model.Catalog{
		DefaultPermission: "review-mode",
		Permissions: []model.PermissionInfo{
			{ID: "review-mode", Name: "Review safely"},
			{ID: "build-mode", Name: "Build changes"},
		},
	}
	for _, policy := range []model.AgentPermissionPolicy{
		model.AgentPermissionInherit,
		model.AgentPermissionAsk,
		model.AgentPermissionAuto,
		model.AgentPermissionFullAccess,
	} {
		res := ResolvePermissionPolicy(config, &opaque, policy, model.DefaultPermissionYOLO)
		if res.Permission != "review-mode" || res.Status != model.PermissionResolutionRuntimeDefault {
			t.Errorf("opaque ACP %q: got (%q, %s), want (\"review-mode\", runtime_default)", policy, res.Permission, res.Status)
		}
	}
	if res := ResolvePermissionPolicy(config, &opaque, model.AgentPermissionReadOnly, model.DefaultPermissionAuto); res.Status != model.PermissionResolutionUnsupported {
		t.Errorf("opaque ACP read_only: got %+v, want unsupported", res)
	}

	// 4. Consistent Follow-global (YOLO) vs explicit full_access when runtime only has [Ask, Auto].
	askAuto := model.Catalog{
		DefaultPermission: "ask-id",
		Permissions: []model.PermissionInfo{
			{ID: "ask-id", Name: "Supervised"},
			{ID: "auto-id", Name: "Workspace Write"},
		},
	}
	inheritYOLO := ResolvePermissionPolicy(config, &askAuto, model.AgentPermissionInherit, model.DefaultPermissionYOLO)
	explicitFull := ResolvePermissionPolicy(config, &askAuto, model.AgentPermissionFullAccess, model.DefaultPermissionYOLO)
	if inheritYOLO != explicitFull || explicitFull.Permission != "auto-id" || explicitFull.Status != model.PermissionResolutionSteppedDown {
		t.Errorf("inherit(YOLO)=%+v and full_access=%+v must both step down to auto-id", inheritYOLO, explicitFull)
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

func TestACPWithoutPermissionModesAcceptsManagedPolicies(t *testing.T) {
	config := model.Provider{ID: "custom-acp", Type: "acp", Command: "custom-acp"}
	discovered := model.Catalog{Provider: "custom-acp", Permissions: []model.PermissionInfo{}}

	for _, tc := range []struct {
		policy model.AgentPermissionPolicy
		ok     bool
	}{
		{model.AgentPermissionInherit, true},
		{model.AgentPermissionAsk, true},
		{model.AgentPermissionAuto, true},
		{model.AgentPermissionFullAccess, true},
		{model.AgentPermissionReadOnly, false},
	} {
		if id, ok := PermissionForPolicy(config, &discovered, tc.policy, model.DefaultPermissionYOLO); id != "" || ok != tc.ok {
			t.Errorf("discovered mode-less ACP %q: got (%q, %t), want (\"\", %t)", tc.policy, id, ok, tc.ok)
		}
	}

	// Before discovery, explicit policies stay unresolved so discovery is not bypassed.
	for _, policy := range []model.AgentPermissionPolicy{
		model.AgentPermissionAsk,
		model.AgentPermissionAuto,
		model.AgentPermissionFullAccess,
		model.AgentPermissionReadOnly,
	} {
		if id, ok := PermissionForPolicy(config, nil, policy, model.DefaultPermissionYOLO); id != "" || ok {
			t.Errorf("undiscovered ACP %q: got (%q, %t), want (\"\", false)", policy, id, ok)
		}
	}

	advertised := ApplyDefaultPermission(config, discovered, model.DefaultPermissionYOLO)
	for _, policy := range []string{"ask", "auto", "full_access"} {
		val, exists := advertised.PolicyPermissions[policy]
		if !exists || val != "" {
			t.Errorf("PolicyPermissions[%q] = (%q, %t), want (\"\", true)", policy, val, exists)
		}
	}
	if _, exists := advertised.PolicyPermissions["read_only"]; exists {
		t.Errorf("mode-less ACP must not advertise read_only policy: %+v", advertised.PolicyPermissions)
	}

	// Delegation ceilings must remain fail-closed when the target advertises no modes.
	if id, ok := CapPermission(config, &discovered, "", "ask"); ok || id != "" {
		t.Errorf("CapPermission on mode-less ACP = (%q, %t), want (\"\", false)", id, ok)
	}
}

func TestDSHPermissionPresetsAndPolicyResolution(t *testing.T) {
	config := model.Provider{ID: "dsh", Type: "acp", PluginID: "lever.dsh", Command: "dsh", Args: []string{"--profile", "acp"}}
	if NeedsPermissionDiscovery(config) {
		t.Fatal("built-in dsh ACP provider should not require discovery before permission resolution")
	}

	// Synthesizes presets when the runtime does not advertise native ACP modes.
	normalized := NormalizeCatalog(config, model.Catalog{Provider: "dsh", Permissions: []model.PermissionInfo{}})
	if normalized.DefaultPermission != dshWorkspaceWrite || len(normalized.Permissions) != 2 || len(normalized.LegacyPermissions) != 1 {
		t.Fatalf("unexpected synthesized dsh catalog: %+v", normalized)
	}
	for _, opt := range append(append([]model.PermissionInfo{}, normalized.Permissions...), normalized.LegacyPermissions...) {
		if !opt.NextTurnOnly {
			t.Errorf("expected NextTurnOnly on synthesized dsh option %q", opt.ID)
		}
	}

	for _, discovered := range []*model.Catalog{nil, &normalized} {
		for _, tc := range []struct {
			policy model.AgentPermissionPolicy
			global model.DefaultPermissionMode
			want   string
			status model.PermissionResolutionStatus
		}{
			{model.AgentPermissionAsk, model.DefaultPermissionAuto, dshWorkspaceWrite, model.PermissionResolutionExact},
			{model.AgentPermissionAuto, model.DefaultPermissionAuto, dshWorkspaceWrite, model.PermissionResolutionSteppedDown},
			{model.AgentPermissionFullAccess, model.DefaultPermissionAuto, dshDangerFullAccess, model.PermissionResolutionExact},
			{model.AgentPermissionReadOnly, model.DefaultPermissionAuto, dshReadOnly, model.PermissionResolutionExact},
			{model.AgentPermissionInherit, model.DefaultPermissionAuto, dshWorkspaceWrite, model.PermissionResolutionSteppedDown},
			{model.AgentPermissionInherit, model.DefaultPermissionYOLO, dshDangerFullAccess, model.PermissionResolutionExact},
		} {
			res := ResolvePermissionPolicy(config, discovered, tc.policy, tc.global)
			if res.Permission != tc.want || res.Status != tc.status {
				t.Errorf("discovered=%t policy=%q global=%q: got (%q, %s), want (%q, %s)", discovered != nil, tc.policy, tc.global, res.Permission, res.Status, tc.want, tc.status)
			}
		}
	}

	if id, ok := CapPermission(config, &normalized, dshDangerFullAccess, "ask"); !ok || id != dshWorkspaceWrite {
		t.Fatalf("CapPermission(ask) = (%q, %t), want (%q, true)", id, ok, dshWorkspaceWrite)
	}
	if id, ok := CapPermission(config, &normalized, dshDangerFullAccess, "read_only"); !ok || id != dshReadOnly {
		t.Fatalf("CapPermission(read_only) = (%q, %t), want (%q, true)", id, ok, dshReadOnly)
	}

	// Preserves native ACP modes if a newer dsh release advertises them.
	native := model.Catalog{
		Provider:          "dsh",
		DefaultPermission: "review-mode",
		Permissions: []model.PermissionInfo{
			{ID: "review-mode", Name: "Review safely"},
			{ID: "build-mode", Name: "Build changes"},
		},
	}
	kept := NormalizeCatalog(config, native)
	if len(kept.Permissions) != 2 || kept.Permissions[0].ID != "review-mode" || kept.Permissions[1].ID != "build-mode" || len(kept.LegacyPermissions) != 0 {
		t.Fatalf("native ACP modes should not be overwritten: %+v", kept)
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
		{"dsh", model.Provider{ID: "dsh", Type: "acp", PluginID: "lever.dsh", Command: "dsh", Args: []string{"--profile", "acp"}}, dshWorkspaceWrite, dshDangerFullAccess},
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

func TestClaudePlanExitCeilingAndLaunchSpec(t *testing.T) {
	if !PermissionWithinCeiling("ask", "") || !PermissionWithinCeiling("ask", "ask") || !PermissionWithinCeiling("plan", "ask") {
		t.Fatal("expected modes within ceiling to be allowed")
	}
	if PermissionWithinCeiling("accept_edits", "ask") || PermissionWithinCeiling("ask", "read_only") || PermissionWithinCeiling("unknown_mode", "ask") {
		t.Fatal("expected modes above ceiling or unknown modes to fail closed")
	}

	if opts := claudePlanExitOptions(Input{DisableWriteTools: true}); len(opts) != 0 {
		t.Fatalf("DisableWriteTools must block ExitPlanMode options, got %+v", opts)
	}
	if opts := claudePlanExitOptions(Input{MaxPermissionMode: "read_only"}); len(opts) != 0 {
		t.Fatalf("read_only ceiling must block ExitPlanMode options, got %+v", opts)
	}
	askOpts := claudePlanExitOptions(Input{MaxPermissionMode: "ask"})
	if len(askOpts) != 1 || askOpts[0].ID != claudePlanOptDefault || askOpts[0].Recommended {
		t.Fatalf("ask ceiling must allow only default review option without Recommended, got %+v", askOpts)
	}
	fullOpts := claudePlanExitOptions(Input{})
	if len(fullOpts) != 2 || fullOpts[0].ID != claudePlanOptAcceptEdits || fullOpts[1].ID != claudePlanOptDefault || fullOpts[0].Recommended || fullOpts[1].Recommended {
		t.Fatalf("unrestricted ExitPlanMode must offer both options without Recommended, got %+v", fullOpts)
	}

	cfg := model.Provider{ID: "claude", Type: "claude"}
	rawSuggestions := []any{
		object{"type": "setMode", "mode": "acceptEdits"},
		object{"type": "setMode", "mode": "default"},
	}
	filtered := claudeSessionPermissionUpdates(rawSuggestions, cfg, nil, "ask")
	if len(filtered) != 1 || str(filtered[0]["mode"]) != "default" {
		t.Fatalf("expected setMode suggestions above ask ceiling to be dropped, got %+v", filtered)
	}

	specRW := newClaudeLaunchSpec(Input{Provider: cfg}, "/bin/claude", "/tmp", "lever", nil)
	specRO := newClaudeLaunchSpec(Input{Provider: cfg, DisableWriteTools: true}, "/bin/claude", "/tmp", "lever", nil)
	if specRW.DisableWriteTools == specRO.DisableWriteTools {
		t.Fatal("expected DisableWriteTools to distinguish pooled Claude launch specs")
	}
}
