package provider

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	acp "github.com/coder/acp-go-sdk"
	"lever/internal/model"
)

func TestAntigravityUsesOnlyAdvertisedSkillReferences(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "notes.md")
	if err := os.WriteFile(file, []byte("notes"), 0600); err != nil {
		t.Fatal(err)
	}
	review := model.Reference{Kind: "skill", Name: "review", Provider: "agy", Path: filepath.Join(dir, "review", model.SkillEntry)}
	verify := model.Reference{Kind: "skill", Name: "verify", Provider: "codex", Path: filepath.Join(dir, "verify", model.SkillEntry)}
	input := Input{
		Provider: model.Provider{ID: "agy", Type: "antigravity"}, Text: "Review this", Profile: model.Profile{Instructions: "Agent context"}, HistoryContext: "Prior turn",
		Attachments: []Attachment{{Attachment: model.Attachment{Name: "notes.md", MediaType: "text/markdown"}, Path: file}},
		References:  []model.Reference{review, verify, review, {Kind: "file", Name: "notes.md", Path: file}},
		Skills:      SkillPlan{AntigravitySkills: map[string]string{review.Path: "review-selected", verify.Path: "verify-selected"}},
	}
	for _, test := range []struct {
		name                       string
		multiRoot                  bool
		commands                   []model.NativeCommand
		wantPrefix                 string
		reviewNative, verifyNative bool
	}{
		{"both advertised", true, []model.NativeCommand{{Name: "review-selected"}, {Name: "verify-selected"}}, "/review-selected /verify-selected Agent instructions:", true, true},
		{"one advertised", true, []model.NativeCommand{{Name: "review"}, {Name: "verify-selected"}}, "/verify-selected Agent instructions:", false, true},
		{"no announcement", true, nil, "Agent instructions:", false, false},
		{"no directory support", false, []model.NativeCommand{{Name: "review-selected"}}, "Agent instructions:", false, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			blocks, err := acpPrompt(input, model.ProviderCapabilities{MultiRoot: test.multiRoot, Files: true}, test.commands)
			if err != nil || len(blocks) != 2 || blocks[1].Resource == nil {
				t.Fatalf("missing attachment: %v, %v", blocks, err)
			}
			text := blocks[0].Text.Text
			if !strings.HasPrefix(text, test.wantPrefix) || strings.Contains(text, review.Path) == test.reviewNative || strings.Contains(text, verify.Path) == test.verifyNative {
				t.Fatalf("unexpected native commands or fallback paths: %s", text)
			}
			for _, want := range []string{"Agent context", "Prior turn", "Review this", "[Attached file", "[Referenced file"} {
				if !strings.Contains(text, want) {
					t.Fatalf("lost %q from the prompt: %s", want, text)
				}
			}
		})
	}
}

func TestAntigravityDetectsUserCLIAndHonorsExplicitPaths(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("LEVER_ANTIGRAVITY_PATH", "")
	name := "agy"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	userBin := filepath.Join(home, ".local", "bin")
	pathBin := t.TempDir()
	for _, dir := range []string{userBin, pathBin} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte("fixture"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", pathBin)
	config := model.Provider{ID: "antigravity", Type: "antigravity", Command: "agy"}
	if path, err := Executable(context.Background(), config); err != nil || path != filepath.Join(userBin, name) {
		t.Fatal("user installation was not detected before PATH", path, err)
	}
	t.Setenv("LEVER_ANTIGRAVITY_PATH", filepath.Join(pathBin, name))
	if path, err := Executable(context.Background(), config); err != nil || path != filepath.Join(pathBin, name) {
		t.Fatal("explicit installation was ignored", path, err)
	}
	config.Command = filepath.Join(userBin, name)
	if path, err := Executable(context.Background(), config); err != nil || path != config.Command {
		t.Fatal("a configured executable was replaced", path, err)
	}
}

func TestFilterSkillCommandsRemovesKnownAndDisabledSkills(t *testing.T) {
	advertised := []model.NativeCommand{
		{Name: "goal", Description: "Set goal"},
		{Name: "compact", Description: "Compact"},
		{Name: "grill-me", Description: "Interview"},
		{Name: "agy-customizations", Description: "Built-in guide"},
		{Name: "internal-search", Description: "User skill"},
		{Name: "Project-Helper", Description: "Project skill"},
		{Name: "disabled-skill", Description: "Disabled skill"},
		{Name: "plugin:disabled-short", Description: "Disabled namespaced skill"},
	}
	got := FilterSkillCommands(
		advertised,
		[]string{"internal-search", "project-helper", "goal"},
		[]string{"disabled-skill", "disabled-short", "compact"},
	)
	names := make([]string, 0, len(got))
	for _, cmd := range got {
		names = append(names, cmd.Name)
	}
	want := []string{"goal", "compact", "grill-me", "agy-customizations"}
	if len(names) != len(want) {
		t.Fatalf("got %v, want %v", names, want)
	}
	for i := range want {
		if names[i] != want[i] {
			t.Fatalf("got %v, want %v", names, want)
		}
	}
	empty := FilterSkillCommands([]model.NativeCommand{{Name: "only-skill"}}, []string{"only-skill"}, nil)
	if empty == nil || len(empty) != 0 {
		t.Fatalf("expected non-nil empty command list, got %#v", empty)
	}
}

func TestAntigravityFiltersSignInOutput(t *testing.T) {
	valid := "https://accounts.google.com/o/oauth2/v2/auth?response_type=code&state=nonce&redirect_uri=http%3A%2F%2F127.0.0.1%3A43210%2F"
	for _, raw := range []string{valid, strings.Replace(valid, "https:", "http:", 1), strings.Replace(valid, "accounts.google.com", "evil.example", 1), strings.Replace(valid, "127.0.0.1", "localhost", 1), valid + "&state=second", strings.Replace(valid, "43210", "80", 1)} {
		err := antigravityAuthorizationURL(raw)
		if (err == nil) != (raw == valid) {
			t.Fatalf("URL validation: %s: %v", raw, err)
		}
	}
	links := []string{}
	o := &antigravityOutput{cancel: func() {}, onURL: func(link string) { links = append(links, link) }}
	reader := o.stdout(strings.NewReader(antigravityAuthPrefix + valid + "\n{\"jsonrpc\":\"2.0\",\"id\":1,\"result\":{}}\n"))
	data, err := io.ReadAll(reader)
	if err != nil || strings.Contains(string(data), "accounts.google.com") || len(links) != 1 {
		t.Fatal(string(data), links, err)
	}
	for _, part := range []string{antigravityBrowserMarker[:12], antigravityBrowserMarker[12:] + fmt.Sprintf("%q", valid) + "\n"} {
		_, _ = o.Write([]byte(part))
	}
	if len(links) != 2 {
		t.Fatal("fragmented browser callback lost", links)
	}
	blocked := &antigravityOutput{cancel: func() {}}
	_, err = io.ReadAll(blocked.stdout(strings.NewReader(antigravityAuthPrefix + valid + "\n")))
	if err == nil || blocked.failure(nil) != errAntigravitySignIn {
		t.Fatal("background discovery did not require explicit sign-in", err)
	}

	// Frames larger than the old 32 MiB bufio.Scanner limit must pass through intact.
	const over32MiB = 33 << 20
	largeJSON := append(append([]byte(`{"jsonrpc":"2.0","id":9,"result":"`), bytes.Repeat([]byte("x"), over32MiB)...), []byte("\"}\n")...)
	bigOut := &antigravityOutput{cancel: func() {}}
	bigData, err := io.ReadAll(bigOut.stdout(bytes.NewReader(largeJSON)))
	if err != nil || len(bigData) != len(largeJSON) {
		t.Fatalf("antigravityOutput.stdout failed on >32MiB frame: len=%d want=%d err=%v", len(bigData), len(largeJSON), err)
	}
}

func TestAntigravityInstallVerifiesAndPublishesBothFiles(t *testing.T) {
	var archive bytes.Buffer
	w := zip.NewWriter(&archive)
	name, harness := antigravityNames()
	for _, entry := range []string{name, harness} {
		header := &zip.FileHeader{Name: entry, Method: zip.Deflate}
		header.SetMode(0700)
		file, err := w.CreateHeader(header)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := file.Write([]byte("binary")); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	downloads := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		downloads++
		_, _ = w.Write(archive.Bytes())
	}))
	defer server.Close()
	release := antigravityRelease{
		Version: "1.5.2",
		URL:     server.URL,
		SHA256:  fmt.Sprintf("%x", sha256.Sum256(archive.Bytes())),
	}
	ctx := WithStateDir(context.Background(), t.TempDir())
	ver, updated, err := installAntigravity(ctx, release, nil)
	if err != nil || !updated || ver != "1.5.2" {
		t.Fatalf("first install = (%q, %v, %v), want (1.5.2, true, nil)", ver, updated, err)
	}
	root, _ := antigravityToolsDir(ctx)
	dir := filepath.Join(root, release.Version)
	if !antigravityInstalled(dir, release) {
		t.Fatal("incomplete runtime published")
	}
	// Repeat install of the same verified release must be a zero-download no-op.
	before := downloads
	ver, updated, err = installAntigravity(ctx, release, nil)
	if err != nil || updated || ver != "1.5.2" || downloads != before {
		t.Fatalf("repeat install = (%q, %v, %v) downloads=%d/%d", ver, updated, err, downloads, before)
	}
	// Stale older release must not downgrade a newer local version.
	older := antigravityRelease{Version: "1.4.5", URL: server.URL, SHA256: release.SHA256}
	ver, updated, err = installAntigravity(ctx, older, nil)
	if err != nil || updated || ver != "1.5.2" || downloads != before {
		t.Fatalf("downgrade guard failed: (%q, %v, %v) downloads=%d/%d", ver, updated, err, downloads, before)
	}
	if err := os.Remove(filepath.Join(dir, harness)); err != nil {
		t.Fatal(err)
	}
	bad := release
	bad.SHA256 = strings.Repeat("0", 64)
	if _, _, err := installAntigravity(ctx, bad, nil); err == nil {
		t.Fatal("unverified archive published")
	}
	if data, err := os.ReadFile(filepath.Join(dir, name)); err != nil || string(data) != "binary" {
		t.Fatal("failed installation changed existing files", err)
	}
	if _, updated, err := installAntigravity(ctx, release, nil); err != nil || !updated || !antigravityInstalled(dir, release) {
		t.Fatalf("incomplete installation was not repaired: updated=%v err=%v", updated, err)
	}
	stages, _ := filepath.Glob(filepath.Join(root, ".install-*"))
	if len(stages) > 0 {
		t.Fatal("installation left temporary files", stages)
	}
	input := filepath.Join(t.TempDir(), "runtime.zip")
	if err := os.WriteFile(input, archive.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := extractAntigravity(ctx, input, t.TempDir(), 5); err == nil {
		t.Fatal("oversized executable accepted")
	}
}

func TestAntigravityParseReleaseAndDiscovery(t *testing.T) {
	sha := strings.Repeat("aB", 32)
	validJSON := fmt.Sprintf(`{"agents":[{"id":"antigravity-acp","version":"1.5.2","distribution":{"binary":{"darwin-aarch64":{"archive":"https://dl.google.com/agy-extensions/releases/macos/agy-acp-server-1.5.2-darwin-arm64.zip","sha256":%q}}}}]}`, sha)
	rel, err := parseAntigravityRelease([]byte(validJSON), "darwin", "arm64")
	if err != nil || rel.Version != "1.5.2" || rel.SHA256 != strings.ToLower(sha) {
		t.Fatalf("parseAntigravityRelease(valid) = (%+v, %v)", rel, err)
	}
	badURL := strings.ReplaceAll(validJSON, "https://dl.google.com/agy-extensions/releases/", "https://evil.example/releases/")
	if _, err := parseAntigravityRelease([]byte(badURL), "darwin", "arm64"); err == nil {
		t.Fatal("expected untrusted download URL to be rejected")
	}
	badVer := strings.ReplaceAll(validJSON, "1.5.2", "../1.5.2")
	if _, err := parseAntigravityRelease([]byte(badVer), "darwin", "arm64"); err == nil {
		t.Fatal("expected invalid version to be rejected")
	}
	badSHA := strings.ReplaceAll(validJSON, sha, "not-a-sha")
	if _, err := parseAntigravityRelease([]byte(badSHA), "darwin", "arm64"); err == nil {
		t.Fatal("expected invalid SHA-256 to be rejected")
	}

	// Legacy install without .install-complete.json must keep working, and numeric semver picks highest.
	ctx := WithStateDir(context.Background(), t.TempDir())
	root, _ := antigravityToolsDir(ctx)
	name, harness := antigravityNames()
	writeLegacy := func(ver string) string {
		d := filepath.Join(root, ver)
		if err := os.MkdirAll(d, 0700); err != nil {
			t.Fatal(err)
		}
		for _, f := range []string{name, harness} {
			if err := os.WriteFile(filepath.Join(d, f), []byte("ok"), 0700); err != nil {
				t.Fatal(err)
			}
		}
		return filepath.Join(d, name)
	}
	legacy := writeLegacy("1.4.5")
	got, err := antigravityExecutable(ctx, model.Provider{Type: "antigravity"})
	if err != nil || got != legacy || antigravityManagedVersion(ctx, got) != "1.4.5" {
		t.Fatalf("legacy discovery = (%q, %v), want %q", got, err, legacy)
	}
	writeLegacy("1.5.2")
	newest := writeLegacy("1.10.0")
	got, err = antigravityExecutable(ctx, model.Provider{Type: "antigravity"})
	if err != nil || got != newest || antigravityManagedVersion(ctx, got) != "1.10.0" {
		t.Fatalf("semver discovery = (%q, %v), want %q", got, err, newest)
	}
}

func TestAntigravityOutcomeIgnoresOldErrorsAndFailsNewErrors(t *testing.T) {
	dir := t.TempDir()
	config := model.Provider{ID: "account", Type: "antigravity"}
	path := filepath.Join(antigravityProfileDir(dir, config.ID), "antigravity-acp", "conversations", "native.db")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("CREATE TABLE steps(idx INTEGER,step_type INTEGER); INSERT INTO steps VALUES(0,17)"); err != nil {
		t.Fatal(err)
	}
	ctx := WithStateDir(context.Background(), dir)
	watch := watchAntigravityOutcome(ctx, config, "native")
	if _, err := db.Exec("INSERT INTO steps VALUES(1,2)"); err != nil {
		t.Fatal(err)
	}
	if err := watch(acp.StopReasonEndTurn); err != nil {
		t.Fatal("old provider error poisoned a successful turn", err)
	}
	watch = watchAntigravityOutcome(ctx, config, "native")
	if _, err := db.Exec("INSERT INTO steps VALUES(2,17)"); err != nil {
		t.Fatal(err)
	}
	if err := watch(acp.StopReasonEndTurn); err == nil {
		t.Fatal("upstream failure marked completed")
	}
	if err := watchAntigravityOutcome(ctx, config, "../foreign")(acp.StopReasonRefusal); err == nil {
		t.Fatal("refusal marked completed")
	}
}

func TestAntigravityErrorStepPreservesOnlyStatus(t *testing.T) {
	for _, tt := range []struct{ name, payload, want string }{
		{"credentials", "\x00UNAUTHENTICATED (code 401): Request had invalid authentication credentials.\nHeaders: private", "Antigravity returned UNAUTHENTICATED (HTTP 401)."},
		{"wire length", "\x12\x41UNAVAILABLE (code 503): temporarily unavailable", "Antigravity returned UNAVAILABLE (HTTP 503)."},
		{"legacy", "Error 503, Message: internal detail, Status: UNAVAILABLE\nprivate stack", "Antigravity returned UNAVAILABLE (HTTP 503)."},
		{"unknown", "unknown private failure", errAntigravityProvider.Error()},
		{"outside prefix", strings.Repeat(" ", 16384) + "UNAUTHENTICATED (code 401): private", errAntigravityProvider.Error()},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newAntigravityChildFixture(t)
			watch := watchAntigravityOutcomeDB(t.Context(), f.store)
			probe := f.store.watchSubagents("test-session")
			f.declare(1, "launch", "child", "SUBAGENT_STATE_ALIVE")
			f.step(2, 17, nil, []byte(tt.payload))
			_, backgroundErr := probe(t.Context(), map[string]int{"launch": 1})
			for _, err := range []error{watch(acp.StopReasonEndTurn), backgroundErr} {
				if err == nil || err.Error() != tt.want {
					t.Errorf("got %v, want %s", err, tt.want)
				}
			}
			if tt.name == "credentials" {
				if err := watch(acp.StopReasonRefusal); err == nil || err.Error() != tt.want {
					t.Errorf("typed stop reason hid the upstream status: %v", err)
				}
			}
		})
	}
}
