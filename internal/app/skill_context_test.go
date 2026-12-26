package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"lever/internal/model"
	"lever/internal/provider"
)

func TestSkillContextReplacesOversizedAndEmptyCatalogs(t *testing.T) {
	plan := provider.SkillPlan{Assets: t.TempDir()}
	if err := prepareSkillContext(&plan, nil, true); err != nil || plan.Context != "" || plan.AntigravityCatalogRoot != "" {
		t.Fatalf("unexpected initial catalog: %+v, %v", plan, err)
	}
	description := strings.Repeat("example ", 1200)
	entries := []skillCatalogEntry{{Name: "zeta", Description: description, Path: "/library/zeta/SKILL.md"}, {Name: "alpha", Path: "/library/alpha/SKILL.md"}}
	err := prepareSkillContext(&plan, entries, true)
	path := filepath.Join(skillContextDirectory(plan.Assets), "index.json")
	if err != nil || len(plan.Context) >= 1024 || !strings.Contains(plan.Context, filepath.Base(path)) || plan.AntigravityCatalogRoot != filepath.Dir(path) {
		t.Fatalf("catalog was not bounded: %d bytes, %v", len(plan.Context), err)
	}
	data, err := os.ReadFile(path)
	var saved []skillCatalogEntry
	if err != nil || json.Unmarshal(data, &saved) != nil || len(saved) != 2 || saved[0].Name != "alpha" || saved[1].Description != description {
		t.Fatalf("incomplete or unsorted catalog: %v", err)
	}
	plan.Disabled = []string{"dotted.name"}
	err = prepareSkillContext(&plan, nil, true)
	if err != nil || !strings.Contains(plan.Context, "No supplemental") {
		t.Fatalf("stale catalog not cleared: %q, %v", plan.Context, err)
	}
	if data, err = os.ReadFile(path); err != nil || string(data) != "[]" {
		t.Fatalf("old entries survived: %s, %v", data, err)
	}
	if data, err = os.ReadFile(filepath.Join(plan.AntigravityCatalogRoot, ".agents", "skills.json")); err != nil || string(data) != `{"exclude":["dotted.name"]}` {
		t.Fatalf("native exact-name mask: %s, %v", data, err)
	}
}

func TestPrepareSkillPlanExcludesDisableModelInvocationFromContextAndDeduplicatesByPriority(t *testing.T) {
	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()

	// Create a managed skill named "deploy" AND a higher-priority repo skill named "deploy",
	// plus a managed skill with disable-model-invocation: true.
	managedDeploy, err := a.CreateSkill("deploy")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(managedDeploy.Path, model.SkillEntry), []byte("---\nname: deploy\ndescription: Managed deploy\n---\n"), 0600); err != nil {
		t.Fatal(err)
	}
	manualSkill, err := a.CreateSkill("manual-only")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(manualSkill.Path, model.SkillEntry), []byte("---\nname: manual-only\ndescription: Run only via slash\ndisable-model-invocation: true\n---\n"), 0600); err != nil {
		t.Fatal(err)
	}

	repoRoot := t.TempDir()
	repoDeploy := filepath.Join(repoRoot, ".agents", "skills", "deploy")
	if err := os.MkdirAll(repoDeploy, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDeploy, model.SkillEntry), []byte("---\nname: deploy\ndescription: Repo override deploy\n---\n"), 0600); err != nil {
		t.Fatal(err)
	}

	scope := model.Scope{PrimaryRootID: "root", Roots: []model.Root{{ID: "root", Path: repoRoot}}}
	cfg := model.Provider{ID: "dsh", Type: "acp", PluginID: "lever.dsh"}
	assets := t.TempDir()
	plan, cleanup, err := a.prepareSkillPlan(t.Context(), scope, model.Profile{Provider: cfg.ID, Scope: scope}, cfg, assets, builtinSkillsNone)
	defer cleanup()
	if err != nil {
		t.Fatalf("prepareSkillPlan failed: %v", err)
	}
	if plan.Fingerprint == "" {
		t.Fatal("expected non-empty skill snapshot fingerprint")
	}
	raw, err := os.ReadFile(filepath.Join(skillContextDirectory(assets), "index.json"))
	if err != nil {
		t.Fatalf("missing index.json: %v", err)
	}
	var entries []skillCatalogEntry
	if err := json.Unmarshal(raw, &entries); err != nil {
		t.Fatal(err)
	}
	var deployEntries []skillCatalogEntry
	for _, entry := range entries {
		if entry.Name == "manual-only" {
			t.Fatalf("disable-model-invocation skill leaked into SkillContext catalog: %s", raw)
		}
		if entry.Name == "deploy" {
			deployEntries = append(deployEntries, entry)
		}
	}
	if len(deployEntries) != 1 || deployEntries[0].Description != "Repo override deploy" {
		t.Fatalf("expected repo deploy skill to win deduplication, got %+v", deployEntries)
	}
	// Verify manual-only still remains selectable via explicit directory suggestions.
	refs, err := a.directorySkillReferences(t.Context(), scope, cfg, model.Profile{Provider: cfg.ID, Scope: scope})
	if err != nil {
		t.Fatal(err)
	}
	foundManual := false
	for _, ref := range refs {
		if ref.Name == "manual-only" {
			foundManual = true
		}
	}
	if !foundManual {
		t.Fatalf("disable-model-invocation skill missing from explicit slash suggestions: %+v", refs)
	}
}
