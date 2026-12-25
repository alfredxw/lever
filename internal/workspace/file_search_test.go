package workspace

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"lever/internal/model"
)

func TestSearchFilesScopesAndText(t *testing.T) {
	root, ordinary, outside := t.TempDir(), t.TempDir(), t.TempDir()
	write := func(dir, path, text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, path)), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, path), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(root, "docs/notes.md", "Heading\r\n中文😀 Needle.* here\r\nneedle.* again\n")
	write(root, ".gitignore", "ignored/\n")
	write(root, "ignored/private.md", "Needle.*")
	write(root, "binary", "\x00Needle.*")
	write(root, "invalid", "\xffNeedle.*")
	write(root, "large", "Needle.*"+strings.Repeat("x", MaxFileBytes))
	write(ordinary, "plain.txt", "Needle.* outside Git")
	write(ordinary, "node_modules/dependency.txt", "Needle.*")
	write(outside, "secret.txt", "Needle.* secret")
	if err := os.Symlink(filepath.Join(outside, "secret.txt"), filepath.Join(root, "escape.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "escape-dir")); err != nil {
		t.Fatal(err)
	}
	if output, err := exec.Command("git", "-C", root, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %s: %v", output, err)
	}
	profile := model.Scope{Roots: []model.Root{{ID: "git", Path: root}, {ID: "plain", Path: ordinary}, {ID: "overlap", Path: filepath.Join(root, "docs")}}}
	result, err := SearchFiles(context.Background(), profile, "needle.*", true)
	if err != nil || result.Truncated || len(result.Matches) != 3 {
		t.Fatalf("search: %+v, %v", result, err)
	}
	first := result.Matches[0]
	if first.RootID != "git" || first.Path != "docs/notes.md" || first.Line != 2 || first.Column != 6 || first.EndColumn != 14 || first.Text != "中文😀 Needle.* here" {
		t.Fatalf("wrong UTF-16 location: %+v", first)
	}
	if result.Matches[2].RootID != "plain" {
		t.Fatalf("ordinary scope missing: %+v", result)
	}
	paths, err := SearchFiles(context.Background(), profile, "NOTES.MD", false)
	if err != nil || len(paths.Matches) != 1 || paths.Matches[0].Line != 0 {
		t.Fatalf("filename search: %+v, %v", paths, err)
	}
	// Filename filtering must not accidentally become content search.
	paths, err = SearchFiles(context.Background(), profile, "needle.*", false)
	if err != nil || len(paths.Matches) != 0 {
		t.Fatalf("path/content modes crossed: %+v, %v", paths, err)
	}
}

func TestSearchFilesBoundsAndCancellation(t *testing.T) {
	root := t.TempDir()
	profile := model.Scope{Roots: []model.Root{{ID: "root", Path: root}}}
	path := filepath.Join(root, "long.txt")
	if err := os.WriteFile(path, []byte(strings.Repeat("文", 500)+"FIND"+strings.Repeat("字", 500)), 0600); err != nil {
		t.Fatal(err)
	}
	result, err := SearchFiles(context.Background(), profile, "find", true)
	if err != nil || len(result.Matches) != 1 || result.Matches[0].Column != 501 || len([]rune(result.Matches[0].Text)) > 206 {
		t.Fatalf("long line: %+v, %v", result, err)
	}
	if err := os.WriteFile(path, []byte(strings.Repeat("find\n", 201)), 0600); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(root, "z_after.txt")
	if err := os.WriteFile(other, []byte("find me too\n"), 0600); err != nil {
		t.Fatal(err)
	}
	InvalidatePathCache(root)
	result, err = SearchFiles(context.Background(), profile, "find", true)
	if err != nil || !result.Truncated || len(result.Matches) != defaultMaxMatchesPerFile+1 || !result.CappedFiles["root:long.txt"] {
		t.Fatalf("per-file cap and fairness failed: len=%d truncated=%v capped=%v err=%v", len(result.Matches), result.Truncated, result.CappedFiles, err)
	}
	if result.Matches[len(result.Matches)-1].Path != "z_after.txt" {
		t.Fatalf("hot file starved z_after.txt: last=%+v", result.Matches[len(result.Matches)-1])
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := SearchFiles(ctx, profile, "find", true); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled search: %v", err)
	}
	if _, err := SearchFiles(context.Background(), profile, "\xff", true); err == nil {
		t.Fatal("invalid UTF-8 query accepted")
	}
	if _, err := SearchFilesWithOptions(context.Background(), profile, SearchOptions{Query: "[unclosed", Content: true, Regex: true}); !errors.Is(err, ErrInvalidSearch) {
		t.Fatalf("invalid regex err = %v, want ErrInvalidSearch", err)
	}
}

func TestSearchContentTiersAndOptions(t *testing.T) {
	root := t.TempDir()
	write := func(rel, body string) {
		t.Helper()
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("src/code.go", "foo Foo foobar foo\nbar_foo foo-bar\n")
	write(".gitignore", "dist/\n")
	write("dist/generated.go", "foo Foo\n")
	if out, err := exec.Command("git", "-C", root, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %s: %v", out, err)
	}
	scope := model.Scope{Roots: []model.Root{{ID: "r", Path: root}}}

	tiers := []struct {
		name      string
		noRG      bool
		noGitGrep bool
	}{
		{"ripgrep", false, false},
		{"git-grep", true, false},
		{"go-scanner", true, true},
	}
	for _, tier := range tiers {
		t.Run(tier.name, func(t *testing.T) {
			testSearchHook.mu.Lock()
			testSearchHook.disableRipgrep = tier.noRG
			testSearchHook.disableGitGrep = tier.noGitGrep
			testSearchHook.mu.Unlock()
			t.Cleanup(func() {
				testSearchHook.mu.Lock()
				testSearchHook.disableRipgrep = false
				testSearchHook.disableGitGrep = false
				testSearchHook.mu.Unlock()
			})

			// Multi-match per line + case sensitivity + whole word.
			res, err := SearchFilesWithOptions(context.Background(), scope, SearchOptions{
				Query:         "foo",
				Content:       true,
				CaseSensitive: true,
				WholeWord:     true,
			})
			if err != nil {
				t.Fatalf("search failed: %v", err)
			}
			// Line 1: col 1 ("foo"), col 16 ("foo"); Line 2: col 9 ("foo" before "-bar").
			if len(res.Matches) != 3 {
				t.Fatalf("got %d matches (%+v), want 3", len(res.Matches), res.Matches)
			}
			if res.Matches[0].Line != 1 || res.Matches[0].Column != 1 || res.Matches[1].Line != 1 || res.Matches[1].Column != 16 || res.Matches[2].Line != 2 || res.Matches[2].Column != 9 {
				t.Fatalf("unexpected multi-match positions: %+v", res.Matches)
			}

			// Regex search works across all tiers (falls back to Go RE2 when rg disabled).
			rx, err := SearchFilesWithOptions(context.Background(), scope, SearchOptions{
				Query:   `foo[a-z]+`,
				Content: true,
				Regex:   true,
			})
			if err != nil || len(rx.Matches) != 1 || rx.Matches[0].Line != 1 || rx.Matches[0].Column != 9 {
				t.Fatalf("regex search got %+v, err=%v", rx, err)
			}
		})
	}
}

func TestPathSearchUnifiedFuzzyCacheAndNonGitIgnore(t *testing.T) {
	root := t.TempDir()
	write := func(rel, body string) {
		t.Helper()
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(".gitignore", "build/\n*.log\n!keep.log\n")
	write("README.md", "# root\n")
	write("web/src/ComposerInput.tsx", "export const x = 1\n")
	write("build/bundle.js", "ignored\n")
	write("debug.log", "ignored\n")
	write("keep.log", "kept\n")

	scope := model.Scope{Roots: []model.Root{{ID: "r", Path: root}}}
	// Empty path query returns shallowest files first and respects non-git .gitignore.
	emptyRes, err := SearchFilesWithOptions(context.Background(), scope, SearchOptions{Query: "", Content: false, Limit: 20})
	if err != nil {
		t.Fatalf("empty path search: %v", err)
	}
	var paths []string
	for _, m := range emptyRes.Matches {
		paths = append(paths, m.Path)
	}
	if !slices.Contains(paths, "README.md") || !slices.Contains(paths, "keep.log") || slices.Contains(paths, "build/bundle.js") || slices.Contains(paths, "debug.log") {
		t.Fatalf("non-git ignore mismatch: %v", paths)
	}

	// Fuzzy subsequence match works in mode=path too (same engine as @ mentions).
	fuzzyRes, err := SearchFilesWithOptions(context.Background(), scope, SearchOptions{Query: "cmpin", Content: false})
	if err != nil || len(fuzzyRes.Matches) != 1 || fuzzyRes.Matches[0].Path != "web/src/ComposerInput.tsx" {
		t.Fatalf("fuzzy path search got %+v, err=%v", fuzzyRes, err)
	}

	// Mutation invalidates cached inventory immediately.
	if _, err := CreateContext(context.Background(), root, "web/src/FreshFile.tsx", false); err != nil {
		t.Fatalf("create file: %v", err)
	}
	freshRes, err := SearchFilesWithOptions(context.Background(), scope, SearchOptions{Query: "FreshFile", Content: false})
	if err != nil || len(freshRes.Matches) != 1 || freshRes.Matches[0].Path != "web/src/FreshFile.tsx" {
		t.Fatalf("post-create search missed new file: %+v, err=%v", freshRes, err)
	}
}

func TestSearchFilesBatchedOrderAndUnicodeMatchers(t *testing.T) {
	root := t.TempDir()
	for i := range 80 {
		name := fmt.Sprintf("f-%03d.txt", i)
		body := fmt.Sprintf("plain line %d\n", i)
		if i%10 == 0 {
			body += fmt.Sprintf("PPE_ENV_%03d 账号分团 ÉCOLE\n", i)
		}
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	profile := model.Scope{Roots: []model.Root{{ID: "root", Path: root}}}
	for _, query := range []string{"ppe_env_", "账号分团", "école"} {
		result, err := SearchFiles(context.Background(), profile, query, true)
		if err != nil || result.Truncated || len(result.Matches) != 8 {
			t.Fatalf("%q: got %d matches (truncated=%v, err=%v)", query, len(result.Matches), result.Truncated, err)
		}
		for idx, match := range result.Matches {
			want := fmt.Sprintf("f-%03d.txt", idx*10)
			if match.Path != want || match.Line != 2 {
				t.Fatalf("%q[%d]: got %s:%d, want %s:2", query, idx, match.Path, match.Line, want)
			}
		}
	}
}
