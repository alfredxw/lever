package httpapi_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"lever/internal/app"
	"lever/internal/model"
)

func initTestGitRepo(t *testing.T, dir string) string {
	t.Helper()
	runGit := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Test",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Test",
			"GIT_COMMITTER_EMAIL=test@example.com",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	runGit("init", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, ".gitignore"), []byte("*.ignored\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "app.txt"), []byte("base-line\n"), 0600); err != nil {
		t.Fatal(err)
	}
	runGit("add", "-A")
	runGit("commit", "-m", "initial commit")
	return runGit("rev-parse", "HEAD")
}

func listGitBranches(t *testing.T, dir string) []string {
	t.Helper()
	cmd := exec.Command("git", "-C", dir, "for-each-ref", "--format=%(refname:short)", "refs/heads")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git for-each-ref failed: %v\n%s", err, out)
	}
	var branches []string
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if line != "" {
			branches = append(branches, line)
		}
	}
	return branches
}

func TestIsolatedComparisonSameAgentApplyToBaseAndCleanup(t *testing.T) {
	f := newFixture(t)
	baseSHA := initTestGitRepo(t, f.root)
	owner := f.agent("codex")
	chat := f.chat(owner)

	var scopeInfo model.ComparisonScopeInfo
	f.request("GET", "/agents/"+owner.ID+"/comparison-info?chatId="+chat.ID, nil, 200, &scopeInfo)
	if !scopeInfo.HasGitRepo || scopeInfo.Dirty || scopeInfo.HeadShort == "" {
		t.Fatalf("unexpected clean scope info: %+v", scopeInfo)
	}

	input := model.ComparisonInput{
		CommandID: app.ID(),
		ChatID:    chat.ID,
		Mode:      model.ComparisonModeWorktree,
		Contenders: []model.ComparisonContender{
			{AgentID: owner.ID, Selection: model.ComparisonSelection{Selection: model.Selection{Provider: "codex", Model: "gpt-a"}, ModelName: "Codex A"}},
			{AgentID: owner.ID, Selection: model.ComparisonSelection{Selection: model.Selection{Provider: "claude", Model: "claude-b"}, ModelName: "Claude B"}},
		},
		Text: "[wire] Implement in isolated worktrees",
	}
	var comp model.Comparison
	f.request("POST", "/comparisons", input, 200, &comp)
	if comp.Mode != model.ComparisonModeWorktree || len(comp.SessionIDs) != 2 {
		t.Fatalf("unexpected comparison: %+v", comp)
	}

	var results []model.ComparisonResult
	f.request("GET", "/comparisons/"+comp.ID, nil, 200, &results)
	if len(results) != 2 {
		t.Fatalf("want 2 results, got %d", len(results))
	}
	f.wait(results[0].Run.ID, "completed")
	f.wait(results[1].Run.ID, "completed")

	wt0 := results[0].Session.Scope.Roots[0].Path
	wt1 := results[1].Session.Scope.Roots[0].Path
	if wt0 == f.root || wt1 == f.root || wt0 == wt1 {
		t.Fatalf("contenders did not get distinct isolated worktrees: base=%q wt0=%q wt1=%q", f.root, wt0, wt1)
	}

	// Simulate concurrent edits in both worktrees: winner edits app.txt, adds an
	// untracked file, and creates a gitignored artifact; loser writes conflicting text.
	if err := os.WriteFile(filepath.Join(wt0, "app.txt"), []byte("winner-line\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt0, "new_feature.txt"), []byte("brand-new\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt0, "scratch.ignored"), []byte("should-not-copy\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt1, "app.txt"), []byte("loser-line\n"), 0600); err != nil {
		t.Fatal(err)
	}

	// Base workspace must still be byte-identical to initial commit.
	if got, err := os.ReadFile(filepath.Join(f.root, "app.txt")); err != nil || string(got) != "base-line\n" {
		t.Fatalf("base workspace was modified during comparison: %q, %v", got, err)
	}

	var preflight model.ComparisonAdoptPreflight
	f.request("GET", "/comparisons/"+comp.ID+"/adopt-preflight?sessionId="+results[0].Session.ID, nil, 200, &preflight)
	if !preflight.CanApplyToBase || preflight.RecommendedAction != model.ComparisonAdoptApplyToBase || !preflight.HasChanges || preflight.FilesChanged != 2 {
		t.Fatalf("unexpected preflight: %+v", preflight)
	}

	var adopted model.Comparison
	f.request("POST", "/comparisons/"+comp.ID+"/adopt", model.ComparisonAdoptInput{SessionID: results[0].Session.ID}, 200, &adopted)
	if adopted.Decision == nil || adopted.Decision.Status != model.ComparisonDecisionAdopted || adopted.Decision.Strategy != model.ComparisonAdoptApplyToBase || adopted.Decision.CleanedWorktrees != 2 {
		t.Fatalf("unexpected adopted comparison: %+v", adopted)
	}

	// Winner edits landed in base checkout without ignored artifacts.
	if got, err := os.ReadFile(filepath.Join(f.root, "app.txt")); err != nil || string(got) != "winner-line\n" {
		t.Fatalf("winner edit did not land in base: %q, %v", got, err)
	}
	if got, err := os.ReadFile(filepath.Join(f.root, "new_feature.txt")); err != nil || string(got) != "brand-new\n" {
		t.Fatalf("winner untracked file did not land in base: %q, %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(f.root, "scratch.ignored")); !os.IsNotExist(err) {
		t.Fatalf("ignored file leaked into base checkout")
	}

	// Both ephemeral worktrees and lever/* comparison branches must be cleaned up.
	if _, err := os.Stat(wt0); !os.IsNotExist(err) {
		t.Fatalf("winner worktree still exists at %s", wt0)
	}
	if _, err := os.Stat(wt1); !os.IsNotExist(err) {
		t.Fatalf("loser worktree still exists at %s", wt1)
	}
	branches := listGitBranches(t, f.root)
	if !slices.Equal(branches, []string{"main"}) {
		t.Fatalf("ephemeral comparison branches were not cleaned up: %v (baseSHA=%s)", branches, baseSHA)
	}
}

func TestIsolatedComparisonDirtyBaseFallsBackToKeepWorktreeAndDiscardCleansAll(t *testing.T) {
	f := newFixture(t)
	_ = initTestGitRepo(t, f.root)
	owner := f.agent("codex")
	chat := f.chat(owner)

	// Dirty the base workspace before adopting.
	if err := os.WriteFile(filepath.Join(f.root, "app.txt"), []byte("local-dirty\n"), 0600); err != nil {
		t.Fatal(err)
	}
	var scopeInfo model.ComparisonScopeInfo
	f.request("GET", "/agents/"+owner.ID+"/comparison-info?chatId="+chat.ID, nil, 200, &scopeInfo)
	if !scopeInfo.HasGitRepo || !scopeInfo.Dirty {
		t.Fatalf("expected dirty scope info, got %+v", scopeInfo)
	}

	// 1. Adopt falls back safely to keep_worktree without clobbering dirty base.
	var comp model.Comparison
	f.request("POST", "/comparisons", model.ComparisonInput{
		CommandID: app.ID(),
		ChatID:    chat.ID,
		Mode:      model.ComparisonModeWorktree,
		Contenders: []model.ComparisonContender{
			{AgentID: owner.ID, Selection: model.ComparisonSelection{Selection: model.Selection{Provider: "codex", Model: "m1"}, ModelName: "M1"}},
			{AgentID: owner.ID, Selection: model.ComparisonSelection{Selection: model.Selection{Provider: "claude", Model: "m2"}, ModelName: "M2"}},
		},
		Text: "[wire] Dirty base fallback",
	}, 200, &comp)
	var results []model.ComparisonResult
	f.request("GET", "/comparisons/"+comp.ID, nil, 200, &results)
	f.wait(results[0].Run.ID, "completed")
	f.wait(results[1].Run.ID, "completed")
	if err := os.WriteFile(filepath.Join(results[0].Session.Scope.Roots[0].Path, "app.txt"), []byte("candidate-0\n"), 0600); err != nil {
		t.Fatal(err)
	}

	var preflight model.ComparisonAdoptPreflight
	f.request("GET", "/comparisons/"+comp.ID+"/adopt-preflight?sessionId="+results[0].Session.ID, nil, 200, &preflight)
	if preflight.CanApplyToBase || !preflight.CanKeepWorktree || preflight.RecommendedAction != model.ComparisonAdoptKeepWorktree {
		t.Fatalf("dirty base preflight should recommend keep_worktree: %+v", preflight)
	}
	// Explicit apply_to_base must be refused with 409 without touching base.
	f.request("POST", "/comparisons/"+comp.ID+"/adopt", model.ComparisonAdoptInput{
		SessionID: results[0].Session.ID,
		Strategy:  model.ComparisonAdoptApplyToBase,
	}, 409, nil)

	var adopted model.Comparison
	f.request("POST", "/comparisons/"+comp.ID+"/adopt", model.ComparisonAdoptInput{
		SessionID: results[0].Session.ID,
	}, 200, &adopted)
	if adopted.Decision == nil || adopted.Decision.Strategy != model.ComparisonAdoptKeepWorktree || adopted.Decision.CleanedWorktrees != 1 {
		t.Fatalf("unexpected fallback adopt decision: %+v", adopted.Decision)
	}
	if got, _ := os.ReadFile(filepath.Join(f.root, "app.txt")); string(got) != "local-dirty\n" {
		t.Fatalf("dirty base file was overwritten: %q", got)
	}
	if _, err := os.Stat(results[0].Session.Scope.Roots[0].Path); err != nil {
		t.Fatalf("kept winner worktree disappeared: %v", err)
	}
	if _, err := os.Stat(results[1].Session.Scope.Roots[0].Path); !os.IsNotExist(err) {
		t.Fatalf("loser worktree was not cleaned up")
	}
	var copies []model.WorkingCopy
	f.request("GET", "/agents/"+owner.ID+"/working-copies", nil, 200, &copies)
	promoted := false
	for _, cp := range copies {
		if cp.ID == results[0].Session.WorkingCopyID && cp.ComparisonID == "" {
			promoted = true
		}
	}
	if !promoted {
		t.Fatalf("winner working copy was not promoted out of comparison status: %+v", copies)
	}

	// 2. Discard cleans ALL ephemeral comparison worktrees and branches.
	var comp2 model.Comparison
	f.request("POST", "/comparisons", model.ComparisonInput{
		CommandID: app.ID(),
		ChatID:    chat.ID,
		Mode:      model.ComparisonModeWorktree,
		Contenders: []model.ComparisonContender{
			{AgentID: owner.ID, Selection: model.ComparisonSelection{Selection: model.Selection{Provider: "codex", Model: "m1"}, ModelName: "M1"}},
			{AgentID: owner.ID, Selection: model.ComparisonSelection{Selection: model.Selection{Provider: "claude", Model: "m2"}, ModelName: "M2"}},
		},
		Text: "[wire] Discard all",
	}, 200, &comp2)
	var results2 []model.ComparisonResult
	f.request("GET", "/comparisons/"+comp2.ID, nil, 200, &results2)
	f.wait(results2[0].Run.ID, "completed")
	f.wait(results2[1].Run.ID, "completed")

	var discarded model.Comparison
	f.request("POST", "/comparisons/"+comp2.ID+"/discard", nil, 200, &discarded)
	if discarded.Decision == nil || discarded.Decision.Status != model.ComparisonDecisionDiscarded || discarded.Decision.CleanedWorktrees != 2 {
		t.Fatalf("unexpected discard decision: %+v", discarded.Decision)
	}
	for _, r := range results2 {
		if _, err := os.Stat(r.Session.Scope.Roots[0].Path); !os.IsNotExist(err) {
			t.Fatalf("discarded worktree still exists: %s", r.Session.Scope.Roots[0].Path)
		}
	}
}
