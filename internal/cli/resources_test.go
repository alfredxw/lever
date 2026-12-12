package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"lever/internal/model"
	"lever/internal/workspace"
)

func TestApplyScopeRootUpdates(t *testing.T) {
	base := t.TempDir()
	dirA := filepath.Join(base, "repo-a")
	dirB := filepath.Join(base, "repo-b")
	dirC := filepath.Join(base, "repo-c")
	for _, dir := range []string{dirA, dirB, dirC} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	canonA, err := workspace.Canonical(dirA)
	if err != nil {
		t.Fatal(err)
	}
	canonB, err := workspace.Canonical(dirB)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Add root preserves existing root IDs and primary root, and is idempotent.
	scope := model.Scope{
		Roots:         []model.Root{{ID: "root-a", Path: canonA}},
		PrimaryRootID: "root-a",
	}
	if err := applyScopeRootUpdates(&scope, scopeRootUpdate{
		addRoots: []string{dirA + string(filepath.Separator), dirB, dirB},
	}); err != nil {
		t.Fatalf("add roots failed: %v", err)
	}
	if len(scope.Roots) != 2 || scope.Roots[0].ID != "root-a" || scope.PrimaryRootID != "root-a" {
		t.Fatalf("unexpected scope after add: %+v", scope)
	}

	// 2. Selecting a newly added root as primary assigns it an ID.
	if err := applyScopeRootUpdates(&scope, scopeRootUpdate{
		addRoots:    []string{dirC},
		primaryRoot: dirC,
		primarySet:  true,
	}); err != nil {
		t.Fatalf("add with primary failed: %v", err)
	}
	if len(scope.Roots) != 3 || scope.Roots[2].ID == "" || scope.PrimaryRootID != scope.Roots[2].ID {
		t.Fatalf("expected newly added primary root ID, got %+v", scope)
	}
	rootCID := scope.Roots[2].ID

	// 3. Removing the current primary root by ID resets PrimaryRootID for server fallback.
	if err := applyScopeRootUpdates(&scope, scopeRootUpdate{
		removeRoots: []string{rootCID},
	}); err != nil {
		t.Fatalf("remove primary by ID failed: %v", err)
	}
	if len(scope.Roots) != 2 || scope.PrimaryRootID != "" {
		t.Fatalf("expected empty primary after removing primary root, got %+v", scope)
	}

	// 4. Replace preserves existing root IDs and primary root when still present.
	scope.Roots[1].ID = "root-b"
	scope.Roots[1].Path = canonB
	scope.PrimaryRootID = "root-b"
	if err := applyScopeRootUpdates(&scope, scopeRootUpdate{
		replaceRoots: []string{dirC, dirB},
	}); err != nil {
		t.Fatalf("replace roots failed: %v", err)
	}
	if len(scope.Roots) != 2 || scope.Roots[1].ID != "root-b" || scope.PrimaryRootID != "root-b" {
		t.Fatalf("expected retained root-b ID and primary, got %+v", scope)
	}

	// 5. Rejects invalid combinations and missing targets.
	if err := applyScopeRootUpdates(&scope, scopeRootUpdate{
		replaceRoots: []string{dirA},
		addRoots:     []string{dirB},
	}); err == nil || !strings.Contains(err.Error(), "cannot be combined") {
		t.Fatalf("expected combine error, got %v", err)
	}
	if err := applyScopeRootUpdates(&scope, scopeRootUpdate{
		removeRoots: []string{"missing-root"},
	}); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("expected missing remove-root error, got %v", err)
	}
	if err := applyScopeRootUpdates(&scope, scopeRootUpdate{
		primaryRoot: dirA,
		primarySet:  true,
	}); err == nil || !strings.Contains(err.Error(), "does not belong to scope") {
		t.Fatalf("expected primary-root membership error, got %v", err)
	}
}
