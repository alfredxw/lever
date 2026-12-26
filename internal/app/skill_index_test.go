package app

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"lever/internal/model"
)

func TestParseSkillDocumentColonRepairAndFlags(t *testing.T) {
	raw := "---\nname: colon-skill\ndescription: Use when: user asks for AWS: ECS deploy\ndisable-model-invocation: true\nuser-invocable: false\n---\n\n# Deploy Helper\n"
	doc := parseSkillDocument([]byte(raw))
	if doc.name != "colon-skill" || doc.description != "Use when: user asks for AWS: ECS deploy" || doc.title != "Deploy Helper" {
		t.Fatalf("unexpected parsed metadata: %+v", doc)
	}
	if !doc.disableModelInvocation || doc.userInvocable == nil || *doc.userInvocable {
		t.Fatalf("expected disableModelInvocation=true and userInvocable=false, got %+v", doc)
	}
	if len(doc.diagnostics) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", doc.diagnostics)
	}

	rewritten, ok := rewriteSkillFrontmatterName([]byte(raw), "colon-skill-abc123")
	if !ok {
		t.Fatal("expected rewriteSkillFrontmatterName to succeed with prose colon description")
	}
	reparsed := parseSkillDocument(rewritten)
	if reparsed.name != "colon-skill-abc123" || reparsed.description != doc.description {
		t.Fatalf("unexpected reparsed rewritten skill: %+v", reparsed)
	}

	broken := "---\nname: [unclosed\n---\n# Broken\n"
	brokenDoc := parseSkillDocument([]byte(broken))
	if len(brokenDoc.diagnostics) == 0 || brokenDoc.diagnostics[0].Code != "invalid_yaml" {
		t.Fatalf("expected invalid_yaml diagnostic, got %+v", brokenDoc.diagnostics)
	}
}

func TestWalkSkillPackagesSymlinksAndCycles(t *testing.T) {
	base := t.TempDir()
	skillsRoot := filepath.Join(base, "skills")
	externalTeam := filepath.Join(base, "external-team")
	externalFile := filepath.Join(base, "linked-skill.md")

	if err := os.MkdirAll(filepath.Join(skillsRoot, "symlink-md"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(externalFile, []byte("---\nname: symlink-md\ndescription: Symlinked SKILL.md\n---\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(externalFile, filepath.Join(skillsRoot, "symlink-md", model.SkillEntry)); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	nestedSkill := filepath.Join(externalTeam, "nested-a")
	if err := os.MkdirAll(nestedSkill, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nestedSkill, model.SkillEntry), []byte("---\nname: nested-a\ndescription: Nested in symlinked collection\n---\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(externalTeam, filepath.Join(skillsRoot, "team-link")); err != nil {
		t.Fatal(err)
	}
	// Create a circular symlink back to the root to verify cycle termination.
	if err := os.Symlink(skillsRoot, filepath.Join(externalTeam, "loop-back")); err != nil {
		t.Fatal(err)
	}

	found := walkSkillPackages(context.Background(), skillsRoot, nil)
	canonNested, _ := filepath.EvalSymlinks(nestedSkill)
	canonSymlinkMD, _ := filepath.EvalSymlinks(filepath.Join(skillsRoot, "symlink-md"))
	if !slices.Contains(found, canonNested) || !slices.Contains(found, canonSymlinkMD) {
		t.Fatalf("expected both symlinked SKILL.md (%s) and symlinked collection skill (%s), got %v", canonSymlinkMD, canonNested, found)
	}
	if !skillDirectoryAvailable(canonSymlinkMD) {
		t.Fatalf("expected skillDirectoryAvailable to accept symlinked SKILL.md in %s", canonSymlinkMD)
	}
}

func TestCopySkillPackageHandlesSafeSymlinksAndBlocksEscapes(t *testing.T) {
	base := t.TempDir()
	src := filepath.Join(base, "pkg")
	dst := filepath.Join(base, "staged")
	secretFile := filepath.Join(base, "host-secret.txt")
	linkedManifest := filepath.Join(base, "shared-SKILL.md")

	if err := os.MkdirAll(filepath.Join(src, "refs"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(secretFile, []byte("top-secret"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(linkedManifest, []byte("---\nname: pkg\ndescription: ok\n---\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "refs", "guide.md"), []byte("hello"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(linkedManifest, filepath.Join(src, model.SkillEntry)); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := os.Symlink(filepath.Join(src, "refs", "guide.md"), filepath.Join(src, "intra.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secretFile, filepath.Join(src, "escape.txt")); err != nil {
		t.Fatal(err)
	}

	var total int64
	if err := copySkillPackage(src, dst, &total); err != nil {
		t.Fatalf("copySkillPackage failed: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(dst, model.SkillEntry)); err != nil || !strings.Contains(string(data), "name: pkg") {
		t.Fatalf("missing staged SKILL.md: %q, %v", data, err)
	}
	if data, err := os.ReadFile(filepath.Join(dst, "intra.md")); err != nil || string(data) != "hello" {
		t.Fatalf("missing intra-bundle symlink copy: %q, %v", data, err)
	}
	if _, err := os.Lstat(filepath.Join(dst, "escape.txt")); !os.IsNotExist(err) {
		t.Fatalf("escaping symlink was copied into bundle: %v", err)
	}
	total = 0
	if !skillPackageMatch(src, dst, &total) {
		t.Fatal("expected skillPackageMatch to match staged package with safe symlinks")
	}
}

func TestSyncClaudeSkillRootCopyFallbackSkipsUnchanged(t *testing.T) {
	base := t.TempDir()
	src := filepath.Join(base, "src")
	dst := filepath.Join(base, "mirror")
	if err := os.MkdirAll(filepath.Join(src, "alpha"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "alpha", model.SkillEntry), []byte("# Alpha\n"), 0600); err != nil {
		t.Fatal(err)
	}
	// Simulate Windows copy fallback state with signature file.
	target := filepath.Join(dst, ".claude", "skills")
	if err := os.MkdirAll(filepath.Join(target, "alpha"), 0700); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(dst, ".marker")
	if err := os.WriteFile(marker, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	sig, err := skillDirStatSignature(src)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dst, claudeSyncSigFile), []byte(src+"\n"+sig), 0600); err != nil {
		t.Fatal(err)
	}
	if err := syncClaudeSkillRoot(src, dst); err != nil {
		t.Fatalf("syncClaudeSkillRoot failed: %v", err)
	}
	// If syncClaudeSkillRoot skipped re-copying, our marker file survived.
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("expected unchanged copy fallback to skip RemoveAll+recopy, marker missing: %v", err)
	}
}
