package provider

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"lever/internal/model"
)

func TestACPSkillCapabilitiesFollowConnection(t *testing.T) {
	for _, row := range []struct {
		config model.Provider
		want   bool
	}{
		{model.Provider{Type: "antigravity"}, true},
		{model.Provider{Type: "acp", Command: "/opt/traex", Args: []string{"acp", "serve"}}, true},
		{model.Provider{Type: "acp", Command: "traecli.exe", Args: []string{"--acp"}}, true},
		{model.Provider{Type: "acp", PluginID: "lever.dsh"}, true},
		{model.Provider{Type: "acp", Name: "TRAE CLI", Command: "custom", Args: []string{"--acp"}}, false},
		{model.Provider{Type: "acp", Command: "traex", Args: []string{"app-server"}}, false},
	} {
		stale := model.Catalog{Capabilities: model.ProviderCapabilities{Skills: !row.want, SkillContext: !row.want}}
		for _, caps := range []model.ProviderCapabilities{ConfiguredCapabilities(row.config), NormalizeCatalog(row.config, stale).Capabilities} {
			if caps.Skills != row.want || caps.SkillContext != row.want {
				t.Fatalf("%+v returned incorrect Skill capabilities: %+v", row.config, caps)
			}
		}
	}
}

func TestTraeSkillArgumentsPreserveConnectionRules(t *testing.T) {
	plan := SkillPlan{Disabled: []string{"from-agent"}}
	for _, args := range [][]string{{"acp", "serve", "--config", `skills.config=[{name="other",enabled=false},]`}, {"acp", "serve", `--config=skills.config=[{name="other",enabled=false}]`}} {
		merged := traeSkillArguments(args, plan)
		if !slices.Equal(merged[:len(args)], args) || !slices.Equal(merged[len(args):], []string{"-c", `skills.config=[{name="other",enabled=false},{name="from-agent",enabled=false}]`}) {
			t.Fatalf("connection settings were replaced: %q", merged)
		}
	}
	args := []string{"acp", "serve", "-c", `skills={config=[{name="other",enabled=false}]}`}
	if !slices.Equal(traeSkillArguments(args, plan), args) || !slices.Equal(traeSkillArguments(args, SkillPlan{}), args) {
		t.Fatal("a custom policy or an unchanged connection was rewritten")
	}
}

func TestClaudeSkillArgumentsIncludesPermissionsDenyAndPreservesExisting(t *testing.T) {
	settings := object{
		"permissions": object{
			"disableBypassPermissionsMode": "disable",
			"deny":                         []any{"Bash(rm -rf *)"},
		},
	}
	args := claudeSkillArguments(model.Scope{}, SkillPlan{Disabled: []string{"plugin:review", "path:/tmp/a"}}, settings)
	if len(args) < 2 || args[0] != "--settings" {
		t.Fatalf("unexpected claude args: %v", args)
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(args[1]), &parsed); err != nil {
		t.Fatal(err)
	}
	overrides := obj(parsed["skillOverrides"])
	if overrides["plugin:review"] != "off" || overrides["path:/tmp/a"] != nil {
		t.Fatalf("unexpected skillOverrides: %v", overrides)
	}
	perms := obj(parsed["permissions"])
	if perms["disableBypassPermissionsMode"] != "disable" {
		t.Fatalf("existing permissions key was lost: %v", perms)
	}
	deny := arr(perms["deny"])
	for _, want := range []string{"Bash(rm -rf *)", "Skill(plugin:review)", "Skill(plugin:review *)"} {
		if !slices.ContainsFunc(deny, func(v any) bool { return v == want }) {
			t.Fatalf("missing deny rule %q in %v", want, deny)
		}
	}
}

func TestCodexSkillArgumentsSupportsPathSelectors(t *testing.T) {
	args := codexSkillArguments(SkillPlan{
		Disabled:      []string{"legacy-name", "path:/tmp/user/dup"},
		DisabledPaths: []string{"/tmp/other/dup/SKILL.md"},
	})
	if len(args) != 2 || args[0] != "-c" {
		t.Fatalf("unexpected codex args: %v", args)
	}
	for _, want := range []string{`{path="/tmp/other/dup/SKILL.md",enabled=false}`, `{path="/tmp/user/dup/SKILL.md",enabled=false}`, `{name="legacy-name",enabled=false}`} {
		if !strings.Contains(args[1], want) {
			t.Fatalf("missing %s in %s", want, args[1])
		}
	}
}

func TestPiSkillArgumentsUsesPrecomputedEnabledPathsWithoutSpawning(t *testing.T) {
	plan := SkillPlan{
		Disabled:     []string{"blocked"},
		EnabledPaths: []string{"/skills/alpha/SKILL.md", "/skills/beta/SKILL.md"},
	}
	args, err := piSkillArguments(context.Background(), "/nonexistent/pi-binary", model.Provider{ID: "pi", Type: "pi"}, t.TempDir(), plan)
	if err != nil {
		t.Fatalf("expected zero subprocess spawn when EnabledPaths is populated, got err: %v", err)
	}
	want := []string{"--no-skills", "--skill", "/skills/alpha/SKILL.md", "--skill", "/skills/beta/SKILL.md"}
	if !slices.Equal(args, want) {
		t.Fatalf("got %v, want %v", args, want)
	}
}
