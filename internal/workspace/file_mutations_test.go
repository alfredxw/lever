package workspace

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"testing/synctest"

	"lever/internal/model"
)

func TestQueuedMoveInvalidatesLocalAndPeerSaves(t *testing.T) {
	root, err := Canonical(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	docs := filepath.Join(root, "docs")
	if err := os.Mkdir(docs, 0700); err != nil {
		t.Fatal(err)
	}
	if err := CreateText(root, "docs/plan.md", "original"); err != nil {
		t.Fatal(err)
	}
	original, err := Read(root, "docs/plan.md")
	if err != nil {
		t.Fatal(err)
	}
	synctest.Test(t, func(t *testing.T) {
		// Pause a copy that reads docs. The move must queue behind it, and
		// later requests must not open the old parent before the move runs.
		copying, err := beginMutation(t.Context(), root, "docs", "copy", "backup", false)
		if err != nil {
			t.Fatal(err)
		}
		moved := make(chan error, 1)
		go func() {
			_, err := ChangeEntry(root, "docs", "move", "archive")
			moved <- err
		}()
		synctest.Wait()
		saves := make(chan error, 2)
		go func() {
			_, err := Write(root, "docs/plan.md", "desktop", original.Version)
			saves <- err
		}()
		go func() {
			_, err := PeerFile(docs, "plan.md", "", &model.FileWrite{
				RootPath: docs, Content: "phone", Version: original.Version,
			})
			saves <- err
		}()
		created := make(chan error, 1)
		go func() {
			_, err := PeerCreate(root, "docs/new", "", false)
			created <- err
		}()
		synctest.Wait()
		if len(moved)+len(saves)+len(created) != 0 {
			t.Error("a conflicting operation bypassed the copy")
		}
		copying.release()
		if err := <-moved; err != nil {
			t.Fatal(err)
		}
		for range 2 {
			if err := <-saves; !errors.Is(err, ErrFileConflict) {
				t.Errorf("stale save = %v, want conflict", err)
			}
		}
		if err := <-created; !errors.Is(err, os.ErrNotExist) {
			t.Errorf("stale create = %v, want missing parent", err)
		}
	})
	got, err := Read(root, "archive/plan.md")
	if err != nil || got.Content != original.Content {
		t.Fatalf("moved file = %+v, %v", got, err)
	}
}

func TestFileMutationOverlapAndCancellation(t *testing.T) {
	root, err := Canonical(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	other := t.TempDir()
	for _, path := range []string{"a", "ab", "b"} {
		if _, err := Create(root, path, true); err != nil {
			t.Fatal(err)
		}
	}
	synctest.Test(t, func(t *testing.T) {
		copying, err := beginMutation(t.Context(), root, "a", "copy", "b/out", false)
		if err != nil {
			t.Fatal(err)
		}
		defer copying.release()
		// Independent siblings, roots and a second reader can all proceed.
		if err := CreateText(root, "ab/note", "ok"); err != nil {
			t.Fatal(err)
		}
		if _, err := PeerCreate(root, "b/other", "", false); err != nil {
			t.Fatal(err)
		}
		if err := CreateText(other, "a", "ok"); err != nil {
			t.Fatal(err)
		}
		if _, err := ChangeEntry(root, "a", "copy", "another"); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		result := make(chan error, 3)
		go func() {
			_, err := CreateContext(ctx, filepath.Join(root, "a"), "note", false)
			result <- err
		}()
		go func() {
			_, err := PeerChangeContext(ctx, root, "b", "", "delete", "")
			result <- err
		}()
		go func() {
			_, err := ChangeEntryContext(ctx, root, "b/out", "move", "a")
			result <- err
		}()
		synctest.Wait()
		if len(result) != 0 {
			t.Error("overlapping mutations did not wait")
		}
		cancel()
		for range 3 {
			if err := <-result; !errors.Is(err, context.Canceled) {
				t.Errorf("wait = %v, want cancellation", err)
			}
		}
		// A canceled writer must no longer hold up the next reader.
		if _, err := ChangeEntry(root, "a", "copy", "after"); err != nil {
			t.Fatal(err)
		}
	})
}

func TestConcurrentDuplicateNames(t *testing.T) {
	root, err := Canonical(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := CreateText(root, "plan.md", "source"); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 2)
	go func() {
		_, err := PeerChange(root, "plan.md", "", "duplicate", "")
		done <- err
	}()
	go func() {
		_, err := ChangeEntry(root, "plan.md", "duplicate", "")
		done <- err
	}()
	for range 2 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	for _, path := range []string{"plan copy.md", "plan copy 2.md"} {
		if got, err := Read(root, path); err != nil || got.Content != "source" {
			t.Errorf("duplicate = %+v, %v", got, err)
		}
	}
}

func TestFileMutationAliases(t *testing.T) {
	root, err := Canonical(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Create(root, "docs", true); err != nil {
		t.Fatal(err)
	}
	if err := CreateText(root, "docs/plan.md", "initial"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("docs", filepath.Join(root, "link")); err != nil {
		t.Skip(err)
	}
	base, err := Read(root, "docs/plan.md")
	if err != nil {
		t.Fatal(err)
	}
	synctest.Test(t, func(t *testing.T) {
		writing, err := beginMutation(t.Context(), root, "docs/plan.md", "write", "", false)
		if err != nil {
			t.Fatal(err)
		}
		results := make(chan error, 2)
		go func() {
			_, err := Write(root, "link/plan.md", "via link", base.Version)
			results <- err
		}()
		go func() {
			_, err := Write(filepath.Join(root, "link"), "plan.md", "via root", base.Version)
			results <- err
		}()
		synctest.Wait()
		if len(results) != 0 {
			t.Error("alias bypassed active writer")
		}
		writing.release()
		first, second := <-results, <-results
		if first != nil {
			first, second = second, first
		}
		if first != nil || !errors.Is(second, ErrFileConflict) {
			t.Fatalf("expected one save and one conflict, got %v, %v", first, second)
		}
	})
	if _, err := PeerFile(root, "link/plan.md", "", &model.FileWrite{RootPath: root, Content: "phone", Version: base.Version}); !errors.Is(err, os.ErrPermission) {
		t.Fatalf("peer followed a link: %v", err)
	}
}

func TestSaveBeforeMoveAndStaleAssetHandle(t *testing.T) {
	root := t.TempDir()
	if _, err := Create(root, "docs", true); err != nil {
		t.Fatal(err)
	}
	if err := CreateText(root, "docs/plan.md", "original"); err != nil {
		t.Fatal(err)
	}
	base, err := Read(root, "docs/plan.md")
	if err != nil {
		t.Fatal(err)
	}
	synctest.Test(t, func(t *testing.T) {
		hold, err := beginMutation(t.Context(), root, "docs/plan.md", "write", "", false)
		if err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 2)
		go func() {
			_, err := PeerFile(root, "docs/plan.md", "", &model.FileWrite{RootPath: root, Content: "updated", Version: base.Version})
			done <- err
		}()
		synctest.Wait()
		go func() {
			_, err := ChangeEntry(root, "docs", "move", "moved")
			done <- err
		}()
		synctest.Wait()
		hold.release()
		for range 2 {
			if err := <-done; err != nil {
				t.Fatal(err)
			}
		}
	})
	if got, err := Read(root, "moved/plan.md"); err != nil || got.Content != "updated" {
		t.Fatalf("moved file = %+v, %v", got, err)
	}
	dir, err := os.OpenRoot(filepath.Join(root, "moved"))
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	if _, err := ChangeEntry(root, "moved", "move", "archive"); err != nil {
		t.Fatal(err)
	}
	if _, err := Create(root, "moved", true); err != nil {
		t.Fatal(err)
	}
	// Simulate a parent moved by an external tool after opening it.
	updated, err := Read(root, "archive/plan.md")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := writeFileAt(dir, "moved/plan.md", "stale", updated.Version); !errors.Is(err, ErrFileConflict) {
		t.Fatalf("save through moved parent = %v", err)
	}
	if err := CreateFile(dir, "asset", []byte("data")); !errors.Is(err, ErrFileConflict) {
		t.Fatalf("stale directory handle = %v", err)
	}
}

func TestFileClaimCaseAndUnicodeAliases(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "windows" {
		t.Skip("case-sensitive path keys")
	}
	root := t.TempDir()
	if claimPath(root, "Résumé/PLAN.md") != claimPath(root, "re\u0301sume\u0301/plan.md") {
		t.Error("case or normalization alias bypasses coordination")
	}
}

func TestExistingLocalFileSpelling(t *testing.T) {
	root := t.TempDir()
	name := "plan.md"
	if runtime.GOOS != "windows" {
		name = `plan\draft.md`
	}
	if err := os.WriteFile(filepath.Join(root, name), []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	file, err := Read(root, "./"+name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Write(root, file.Path, "new", file.Version); err != nil {
		t.Fatal(err)
	}
	if got, err := Read(root, name); err != nil || got.Content != "new" {
		t.Fatalf("saved file = %+v, %v", got, err)
	}
}
