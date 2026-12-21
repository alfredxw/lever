package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"lever/internal/gitforge"
	"lever/internal/model"
	"lever/internal/workspace"
)

func TestValidateGitForgeManifestAndHostPatterns(t *testing.T) {
	valid := model.PluginManifest{
		ManifestVersion: 1,
		ID:              "inhouse.codebase",
		Name:            "Codebase",
		Version:         "1.0.0",
		Contributes: model.PluginContributions{
			GitForges: []model.GitForgeContribution{
				{
					ID:      "codebase",
					Name:    "Codebase",
					Driver:  GitForgeStdioDriver,
					Command: "bin/forge",
					Hosts:   []string{"code.example.org", "*.example.org", "code-tx.example.org:8443"},
					Kind:    GitForgeKindGitLab,
				},
				{
					ID:      "ghe-custom",
					Name:    "Custom GH",
					Driver:  GitForgeStdioDriver,
					Command: "bin/forge",
					Hosts:   []string{"gh.internal.example"},
					Kind:    GitForgeKindGitHub,
				},
				{
					ID:      "default-kind",
					Name:    "Default Kind",
					Driver:  GitForgeStdioDriver,
					Command: "bin/forge",
					Hosts:   []string{"git.internal.example"},
				},
			},
		},
	}
	if err := Validate(valid); err != nil {
		t.Fatalf("expected valid git forge manifest, got %v", err)
	}
	if GitForgeEffectiveKind("") != GitForgeKindGitLab || GitForgeEffectiveKind("github") != GitForgeKindGitHub {
		t.Fatal("unexpected GitForgeEffectiveKind behavior")
	}

	invalidCases := []struct {
		name   string
		mutate func(*model.PluginManifest)
	}{
		{"bad driver", func(m *model.PluginManifest) { m.Contributes.GitForges[0].Driver = "http-v1" }},
		{"empty command", func(m *model.PluginManifest) { m.Contributes.GitForges[0].Command = "" }},
		{"escaping command", func(m *model.PluginManifest) { m.Contributes.GitForges[0].Command = "../forge" }},
		{"bad kind", func(m *model.PluginManifest) { m.Contributes.GitForges[0].Kind = "bitbucket" }},
		{"empty hosts", func(m *model.PluginManifest) { m.Contributes.GitForges[0].Hosts = nil }},
		{"duplicate host case-insensitive", func(m *model.PluginManifest) {
			m.Contributes.GitForges[0].Hosts = []string{"code.example.org", "CODE.EXAMPLE.ORG"}
		}},
		{"duplicate forge id", func(m *model.PluginManifest) {
			m.Contributes.GitForges[1].ID = m.Contributes.GitForges[0].ID
		}},
		{"too many hosts", func(m *model.PluginManifest) {
			hosts := make([]string, 0, MaxGitForgeHosts+1)
			for i := 0; i <= MaxGitForgeHosts; i++ {
				hosts = append(hosts, "h"+string(rune('a'+i%26))+string(rune('0'+i/26))+".example.org")
			}
			m.Contributes.GitForges[0].Hosts = hosts
		}},
		{"too many git forges", func(m *model.PluginManifest) {
			list := make([]model.GitForgeContribution, 0, MaxGitForgeContributions+1)
			for i := 0; i <= MaxGitForgeContributions; i++ {
				list = append(list, model.GitForgeContribution{
					ID:      "forge-" + string(rune('a'+i)),
					Name:    "Forge",
					Driver:  GitForgeStdioDriver,
					Command: "bin/forge",
					Hosts:   []string{"code.example.org"},
				})
			}
			m.Contributes.GitForges = list
		}},
		{"host with scheme", func(m *model.PluginManifest) { m.Contributes.GitForges[0].Hosts = []string{"https://code.example.org"} }},
		{"host with path", func(m *model.PluginManifest) { m.Contributes.GitForges[0].Hosts = []string{"code.example.org/group"} }},
		{"host with credentials", func(m *model.PluginManifest) { m.Contributes.GitForges[0].Hosts = []string{"user@code.example.org"} }},
		{"host with query", func(m *model.PluginManifest) { m.Contributes.GitForges[0].Hosts = []string{"code.example.org?x=1"} }},
		{"host with fragment", func(m *model.PluginManifest) { m.Contributes.GitForges[0].Hosts = []string{"code.example.org#a"} }},
		{"host with whitespace", func(m *model.PluginManifest) { m.Contributes.GitForges[0].Hosts = []string{" code.example.org"} }},
		{"bare wildcard", func(m *model.PluginManifest) { m.Contributes.GitForges[0].Hosts = []string{"*"} }},
		{"single-label wildcard", func(m *model.PluginManifest) { m.Contributes.GitForges[0].Hosts = []string{"*.org"} }},
		{"double wildcard", func(m *model.PluginManifest) { m.Contributes.GitForges[0].Hosts = []string{"*.*.example.org"} }},
		{"mid wildcard", func(m *model.PluginManifest) { m.Contributes.GitForges[0].Hosts = []string{"code.*.example.org"} }},
		{"ip wildcard", func(m *model.PluginManifest) { m.Contributes.GitForges[0].Hosts = []string{"*.127.0.0.1"} }},
		{"leading dash", func(m *model.PluginManifest) { m.Contributes.GitForges[0].Hosts = []string{"-code.example.org"} }},
	}

	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			raw, _ := json.Marshal(valid)
			var m model.PluginManifest
			_ = json.Unmarshal(raw, &m)
			tc.mutate(&m)
			if err := Validate(m); err == nil {
				t.Fatalf("expected validation failure for %s", tc.name)
			}
		})
	}
}

func TestMatchGitForgeHostAndSpecificity(t *testing.T) {
	cases := []struct {
		pattern string
		host    string
		want    bool
	}{
		{"code.example.org", "code.example.org", true},
		{"code.example.org", "CODE.EXAMPLE.ORG", true},
		{"code.example.org", "code-tx.example.org", false},
		{"code.example.org", "code.example.org:8443", false},
		{"code.example.org:8443", "code.example.org:8443", true},
		{"code.example.org:8443", "code.example.org", false},
		{"*.example.org", "code.example.org", true},
		{"*.example.org", "code-tx.example.org", true},
		{"*.example.org", "a.b.example.org", true},
		{"*.example.org", "example.org", false},
		{"*.example.org", "evilexample.org", false},
		{"*.example.org", "code.example.org:8443", false},
		{"*.example.org:8443", "code.example.org:8443", true},
	}
	for _, tc := range cases {
		if got := MatchGitForgeHost(tc.pattern, tc.host); got != tc.want {
			t.Errorf("MatchGitForgeHost(%q, %q) = %v, want %v", tc.pattern, tc.host, got, tc.want)
		}
	}

	exactScore := GitForgeHostMatchScore("code.example.org", "code.example.org")
	deepWildcard := GitForgeHostMatchScore("*.sub.example.org", "a.sub.example.org")
	broadWildcard := GitForgeHostMatchScore("*.example.org", "a.sub.example.org")
	if !(exactScore > deepWildcard && deepWildcard > broadWildcard && broadWildcard > 0) {
		t.Fatalf("unexpected specificity ordering: exact=%d deep=%d broad=%d", exactScore, deepWildcard, broadWildcard)
	}
}

func TestStdioGitForgeProtocolAndErrors(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell fixture")
	}
	dir, err := workspace.Canonical(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dataDir := filepath.Join(t.TempDir(), "plugin-data")
	cacheDir := filepath.Join(t.TempDir(), "forge-cache")
	envFile := filepath.Join(t.TempDir(), "env.txt")
	stdinFile := filepath.Join(t.TempDir(), "stdin.json")

	writeScript := func(name, body string) string {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body), 0700); err != nil {
			t.Fatal(err)
		}
		return name
	}

	cmdPath := writeScript("bin/forge", `
set -eu
input="$(cat)"
printf '%s' "$input" > "$TEST_STDIN_FILE"
printf '%s\n%s\n%s\n%s\n' "$LEVER_PLUGIN_DIR" "$LEVER_PLUGIN_DATA_DIR" "$LEVER_PLUGIN_CACHE_DIR" "${LEVER_EXECUTION_TOKEN:-}" > "$TEST_ENV_FILE"
case "$input" in
  *'"action":"find_open_by_branch"'*'"branch":"none"'*)
    printf '{"status":null}\n'
    ;;
  *'"action":"find_open_by_branch"'*|*'"action":"get_status"'*)
    printf '{"status":{"number":42,"url":"https://code.example.org/ee/sub/lever/merge_requests/42","title":"Add forge extension","branch":"feat/forge","baseBranch":"main","headSha":"abcdef1234567890","state":"open","mergeable":true,"hasConflicts":false,"mergeStatus":"can_be_merged","approved":true,"updatedAt":"2026-12-21T10:00:00Z","failedLogExcerpt":"\\u001b[31mFAIL TestSomething\\u001b[0m","checks":[{"name":"ci/unit","status":"failed","url":"https://code.example.org/runs/77","summary":"1 test failed","jobId":"run-77","operations":[{"id":"retry","label":"Retry check","description":"Re-run failed job"}]},{"name":"bad-url","status":"passed","url":"javascript:alert(1)"}],"unresolvedComments":[{"id":"c1","author":"alice","path":"main.go","line":12,"body":"Nitpick","url":"https://code.example.org/c/1","commitSha":"abcdef1","createdAt":"2026-12-21T09:59:00Z"}]}}\n'
    ;;
  *'"action":"operate_check"'*)
    printf '{"ok":true,"message":"Triggered retry for run-77"}\n'
    ;;
  *)
    printf '{"error":{"code":"response","message":"unexpected request","status":400,"permanent":true}}\n' >&2
    exit 1
    ;;
esac
`)

	t.Setenv("TEST_ENV_FILE", envFile)
	t.Setenv("TEST_STDIN_FILE", stdinFile)
	t.Setenv("LEVER_EXECUTION_TOKEN", "must-be-stripped")

	forge := StdioGitForge{
		PluginID:       "inhouse.codebase",
		Directory:      dir,
		ContributionID: "codebase",
		Name:           "Codebase",
		Kind:           GitForgeKindGitLab,
		Command:        cmdPath,
		DataDir:        dataDir,
		CacheDir:       cacheDir,
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// 1. find_open_by_branch returning null
	noneStatus, err := forge.FindOpenByBranch(ctx, "code.example.org", "ee/sub/lever", "none")
	if err != nil || noneStatus != nil {
		t.Fatalf("expected nil status on empty branch, got (%+v, %v)", noneStatus, err)
	}

	// 2. find_open_by_branch returning full status + env verification
	st, err := forge.FindOpenByBranch(ctx, "code.example.org", "ee/sub/lever", "feat/forge")
	if err != nil || st == nil {
		t.Fatalf("FindOpenByBranch failed: %+v err=%v", st, err)
	}
	if st.Ref.Provider != "inhouse.codebase/codebase" || st.Ref.Number != 42 || st.Ref.Repo != "ee/sub/lever" {
		t.Fatalf("unexpected Ref: %+v", st.Ref)
	}
	if len(st.Checks) != 2 || len(st.Checks[0].Operations) != 1 || st.Checks[0].Operations[0].ID != "retry" {
		t.Fatalf("unexpected checks/operations: %+v", st.Checks)
	}
	if st.Checks[1].URL != "" {
		t.Fatalf("expected javascript: check URL sanitized out, got %q", st.Checks[1].URL)
	}
	if strings.Contains(st.FailedLogExcerpt, "\033[") || !strings.Contains(st.FailedLogExcerpt, "FAIL TestSomething") {
		t.Fatalf("expected ANSI stripped from failedLogExcerpt, got %q", st.FailedLogExcerpt)
	}

	envRaw, err := os.ReadFile(envFile)
	if err != nil {
		t.Fatal(err)
	}
	envLines := strings.Split(strings.TrimRight(string(envRaw), "\n"), "\n")
	if len(envLines) < 3 || envLines[0] != dir || envLines[1] != dataDir || envLines[2] != cacheDir {
		t.Fatalf("unexpected plugin env: %q", string(envRaw))
	}
	if len(envLines) >= 4 && envLines[3] != "" {
		t.Fatalf("expected LEVER_EXECUTION_TOKEN stripped, got %q", envLines[3])
	}

	// 3. get_status
	st2, err := forge.GetStatus(ctx, gitforge.Ref{
		Provider: "inhouse.codebase/codebase",
		Host:     "code.example.org",
		Repo:     "ee/sub/lever",
		Number:   42,
	})
	if err != nil || st2 == nil || st2.Title != "Add forge extension" || len(st2.UnresolvedComments) != 1 {
		t.Fatalf("unexpected get_status result: %+v err=%v", st2, err)
	}

	// 4. operate_check
	opRes, err := forge.OperateCheck(ctx, st2.Ref, "run-77", "retry")
	if err != nil || !opRes.OK || !strings.Contains(opRes.Message, "run-77") {
		t.Fatalf("unexpected operate_check result: %+v err=%v", opRes, err)
	}
	gotStdin, _ := os.ReadFile(stdinFile)
	var opReq gitForgeStdioRequest
	if err := json.Unmarshal(gotStdin, &opReq); err != nil {
		t.Fatal(err)
	}
	if opReq.ProtocolVersion != 1 || opReq.Forge != "codebase" || opReq.Action != "operate_check" ||
		opReq.CheckRunID != "run-77" || opReq.OperationID != "retry" || opReq.Number != 42 {
		t.Fatalf("unexpected operate_check stdin payload: %+v", opReq)
	}

	// 5. Structured stderr error mapping (rate_limit with retryAt + permanent auth)
	rateErrCmd := writeScript("bin/rate-err", `
printf '{"error":{"code":"rate_limit","message":"Slow down","status":429,"retryAt":1900000000,"permanent":false}}\n' >&2
exit 1
`)
	rateForge := forge
	rateForge.Command = rateErrCmd
	_, err = rateForge.GetStatus(ctx, st2.Ref)
	var apiErr *gitforge.APIError
	if !errors.As(err, &apiErr) || apiErr.Code != "rate_limit" || apiErr.StatusCode != 429 || apiErr.Permanent {
		t.Fatalf("expected rate_limit APIError, got %#v (%v)", apiErr, err)
	}
	if retryAt, ok := gitforge.RateLimitRetryAt(err); !ok || retryAt.Unix() != 1900000000 {
		t.Fatalf("expected RateLimitRetryAt 1900000000, got (%v, %v)", retryAt, ok)
	}

	authErrCmd := writeScript("bin/auth-err", `
printf 'warning line\n{"error":{"code":"auth","message":"Token expired","status":401,"retryAt":"2027-01-01T00:00:00Z","permanent":true}}\n' >&2
exit 1
`)
	authForge := forge
	authForge.Command = authErrCmd
	_, err = authForge.GetStatus(ctx, st2.Ref)
	if !gitforge.IsPermanentError(err) {
		t.Fatalf("expected permanent APIError, got %#v", err)
	}
	var authAPI *gitforge.APIError
	if !errors.As(err, &authAPI) || authAPI.StatusCode != 401 || authAPI.Code != "auth" || authAPI.RetryAt.Year() != 2027 {
		t.Fatalf("unexpected auth APIError: %#v", authAPI)
	}

	// 6. Read package validates gitForges executable
	manifest := model.PluginManifest{
		ManifestVersion: 1,
		ID:              "inhouse.codebase",
		Name:            "Codebase",
		Version:         "1.0.0",
		Contributes: model.PluginContributions{
			GitForges: []model.GitForgeContribution{{
				ID:      "codebase",
				Name:    "Codebase",
				Driver:  GitForgeStdioDriver,
				Command: cmdPath,
				Hosts:   []string{"code.example.org"},
			}},
		},
	}
	raw, _ := json.Marshal(manifest)
	if err := os.WriteFile(filepath.Join(dir, ManifestFile), raw, 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Read(dir); err != nil {
		t.Fatalf("Read rejected valid gitForge package: %v", err)
	}
}
