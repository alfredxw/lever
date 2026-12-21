package gitforge

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestGitHubClientGetStatusAndFailedLogs(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/acme/lever/pulls/418":
			_, _ = w.Write([]byte(`{
				"number": 418,
				"title": "Unify tray attention",
				"html_url": "https://github.com/acme/lever/pull/418",
				"state": "open",
				"draft": false,
				"merged": false,
				"mergeable": true,
				"mergeable_state": "unstable",
				"updated_at": "2026-12-20T16:00:00Z",
				"head": {"ref": "feat/tray", "sha": "e8f1c09aaaa"},
				"base": {"ref": "main"}
			}`))
		case "/repos/acme/lever/commits/e8f1c09aaaa/check-runs":
			_, _ = w.Write([]byte(`{"check_runs":[
				{"id": 9001, "name": "go-test", "status": "completed", "conclusion": "failure", "html_url": "https://github.com/acme/lever/actions/runs/1/job/9001", "output": {"title": "TestPRWatch failed"}},
				{"id": 9002, "name": "lint", "status": "completed", "conclusion": "success"}
			]}`))
		case "/repos/acme/lever/commits/e8f1c09aaaa/status":
			_, _ = w.Write([]byte(`{"statuses":[]}`))
		case "/repos/acme/lever/actions/jobs/9001/logs":
			_, _ = w.Write([]byte("line1\n\x1b[31mFAIL TestPRWatchStaleOnPush\x1b[0m\n"))
		case "/repos/acme/lever/pulls/418/reviews":
			_, _ = w.Write([]byte(`[{"id":7,"state":"CHANGES_REQUESTED","body":"Please keep manual links","commit_id":"e8f1c09aaaa","user":{"login":"bob","type":"User"}}]`))
		case "/repos/acme/lever/pulls/418/comments":
			_, _ = w.Write([]byte(`[]`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client := NewGitHubClient(srv.Client())
	client.BaseURL = srv.URL
	client.TokenResolve = func(context.Context, string) string { return "test-tok" }

	st, err := client.GetStatus(context.Background(), Ref{
		Provider: ProviderGitHub,
		Host:     "github.com",
		Repo:     "acme/lever",
		Number:   418,
	})
	if err != nil {
		t.Fatalf("GetStatus failed: %v", err)
	}
	if st.HeadSHA != "e8f1c09aaaa" || st.State != "open" {
		t.Fatalf("unexpected status: %+v", st)
	}
	if len(st.Checks) != 2 || st.Checks[0].Status != "failed" || st.Checks[1].Status != "passed" {
		t.Fatalf("unexpected checks: %+v", st.Checks)
	}
	if !strings.Contains(st.FailedLogExcerpt, "FAIL TestPRWatchStaleOnPush") || strings.Contains(st.FailedLogExcerpt, "\x1b") {
		t.Fatalf("unexpected log excerpt: %q", st.FailedLogExcerpt)
	}
	if len(st.UnresolvedComments) != 1 || st.UnresolvedComments[0].Author != "bob" {
		t.Fatalf("unexpected review comments: %+v", st.UnresolvedComments)
	}
}

func TestGitLabClientSubgroupMRAndDiscussions(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw := r.URL.EscapedPath()
		switch raw {
		case "/projects/platform%2Fcore%2Flever/merge_requests/418":
			_, _ = w.Write([]byte(`{
				"iid": 418,
				"title": "Unify tray and MR watch",
				"web_url": "https://gitlab.example.com/platform/core/lever/-/merge_requests/418",
				"state": "opened",
				"draft": false,
				"source_branch": "feat/tray",
				"target_branch": "main",
				"sha": "e8f1c09bbbb",
				"has_conflicts": true,
				"detailed_merge_status": "conflict",
				"updated_at": "2026-12-20T16:05:00Z",
				"diff_refs": {"head_sha": "e8f1c09bbbb"},
				"head_pipeline": {"id": 55, "sha": "e8f1c09bbbb", "status": "failed", "web_url": "https://gitlab.example.com/p/55"}
			}`))
		case "/projects/platform%2Fcore%2Flever/pipelines/55/jobs":
			_, _ = w.Write([]byte(`[
				{"id": 801, "name": "go-unit", "stage": "test", "status": "failed", "web_url": "https://gitlab.example.com/j/801"},
				{"id": 802, "name": "web-lint", "stage": "lint", "status": "success", "web_url": "https://gitlab.example.com/j/802"}
			]`))
		case "/projects/platform%2Fcore%2Flever/jobs/801/trace":
			_, _ = w.Write([]byte("running tests...\nFAIL TestMRWatchStaleOnPush\n"))
		case "/projects/platform%2Fcore%2Flever/merge_requests/418/discussions":
			_, _ = w.Write([]byte(`[
				{"id": "d1", "notes": [{"id": 11, "body": "Encode subgroup path", "system": false, "resolvable": true, "resolved": false, "author": {"username": "zhangsan"}, "position": {"new_path": "internal/gitforge/gitlab.go", "new_line": 220, "head_sha": "e8f1c09bbbb"}}]},
				{"id": "d2", "notes": [{"id": 12, "body": "Already fixed", "system": false, "resolvable": true, "resolved": true, "author": {"username": "lisi"}}]}
			]`))
		case "/projects/platform%2Fcore%2Flever/merge_requests/418/approvals":
			_, _ = w.Write([]byte(`{"approved": false, "approved_by": []}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client := NewGitLabClient(srv.Client())
	client.BaseURL = srv.URL
	client.TokenResolve = func(context.Context, string) string { return "gl-tok" }

	st, err := client.GetStatus(context.Background(), Ref{
		Provider: ProviderGitLab,
		Host:     "gitlab.corp.internal",
		Repo:     "platform/core/lever",
		Number:   418,
	})
	if err != nil {
		t.Fatalf("GitLab GetStatus failed: %v", err)
	}
	if !st.HasConflicts || st.Mergeable || st.HeadSHA != "e8f1c09bbbb" {
		t.Fatalf("unexpected GitLab status: %+v", st)
	}
	if len(st.Checks) != 2 || st.Checks[0].Name != "test / go-unit" || st.Checks[0].Status != "failed" {
		t.Fatalf("unexpected GitLab checks: %+v", st.Checks)
	}
	if !strings.Contains(st.FailedLogExcerpt, "FAIL TestMRWatchStaleOnPush") {
		t.Fatalf("unexpected GitLab log excerpt: %q", st.FailedLogExcerpt)
	}
	if len(st.UnresolvedComments) != 1 || st.UnresolvedComments[0].Author != "zhangsan" || st.UnresolvedComments[0].Line != 220 {
		t.Fatalf("unexpected GitLab discussions: %+v", st.UnresolvedComments)
	}
}

func TestParseGlabConfigToken(t *testing.T) {
	dir := t.TempDir()
	cfg := filepath.Join(dir, "config.yml")
	content := `
git_protocol: ssh
hosts:
    gitlab.com:
        token: glpat-public-123
    gitlab.corp.internal:
        token: "glpat-corp-456"
        api_host: gitlab.corp.internal
`
	if err := os.WriteFile(cfg, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	if got := parseGlabConfigToken(cfg, "gitlab.corp.internal"); got != "glpat-corp-456" {
		t.Fatalf("got %q, want glpat-corp-456", got)
	}
	if got := parseGlabConfigToken(cfg, "gitlab.com"); got != "glpat-public-123" {
		t.Fatalf("got %q, want glpat-public-123", got)
	}
}

func TestValidateHostAndRepo(t *testing.T) {
	validHosts := []string{"github.com", "gitlab.corp.example.com", "gitlab.corp.example.com:8443", "localhost", "localhost:8080", "127.0.0.1:8443"}
	for _, h := range validHosts {
		if err := ValidateHost(h); err != nil {
			t.Errorf("ValidateHost(%q) unexpectedly failed: %v", h, err)
		}
	}
	invalidHosts := []string{
		"", "  ", "-evil.com", "github.com/evil", "github.com?x=1", "github.com#frag",
		"user@host.example.com", "evil..com", "bad host.com", "github.com:99999", "notahost",
		"github.com\r\nX-Injected: 1",
	}
	for _, h := range invalidHosts {
		if err := ValidateHost(h); err == nil {
			t.Errorf("ValidateHost(%q) should have failed", h)
		}
	}

	if err := ValidateRepo(ProviderGitHub, "acme/lever"); err != nil {
		t.Errorf("ValidateRepo github valid failed: %v", err)
	}
	if err := ValidateRepo(ProviderGitLab, "platform/core/lever"); err != nil {
		t.Errorf("ValidateRepo gitlab subgroup valid failed: %v", err)
	}
	if err := ValidateRepo("inhouse.codebase/codebase", "ee/platform/core/lever"); err != nil {
		t.Errorf("ValidateRepo plugin forge multi-level path valid failed: %v", err)
	}
	invalidRepos := []struct{ prov, repo string }{
		{ProviderGitHub, ""},
		{ProviderGitHub, "onlyowner"},
		{ProviderGitHub, "a/b/c"},
		{ProviderGitHub, "../evil"},
		{ProviderGitHub, "acme/.."},
		{ProviderGitHub, "acme/repo?x=1"},
		{ProviderGitHub, "-acme/repo"},
		{ProviderGitLab, "group/sub#frag"},
		{ProviderGitLab, "group//project"},
	}
	for _, tc := range invalidRepos {
		if err := ValidateRepo(tc.prov, tc.repo); err == nil {
			t.Errorf("ValidateRepo(%q, %q) should have failed", tc.prov, tc.repo)
		}
	}
}

func TestHostScopedEnvTokenResolution(t *testing.T) {
	t.Setenv("GH_TOKEN", "ghp-public-secret")
	t.Setenv("GITHUB_TOKEN", "")
	t.Setenv("GH_HOST", "ghe.corp.example.com")
	t.Setenv("GH_ENTERPRISE_TOKEN", "ghp-corp-secret")
	t.Setenv("GH_CONFIG_DIR", t.TempDir())

	if got := resolveGitHubToken(context.Background(), "github.com"); got != "ghp-public-secret" {
		t.Fatalf("github.com token = %q, want ghp-public-secret", got)
	}
	if got := resolveGitHubToken(context.Background(), "ghe.corp.example.com"); got != "ghp-corp-secret" {
		t.Fatalf("ghe.corp.example.com token = %q, want ghp-corp-secret", got)
	}
	if got := resolveGitHubToken(context.Background(), "evil.attacker.test"); got != "" {
		t.Fatalf("attacker host unexpectedly received GitHub token %q", got)
	}

	t.Setenv("GITLAB_TOKEN", "glpat-default-secret")
	t.Setenv("GL_TOKEN", "")
	t.Setenv("GITLAB_HOST", "")
	t.Setenv("GLAB_CONFIG_DIR", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())

	if got := resolveGitLabToken(context.Background(), "gitlab.com"); got != "glpat-default-secret" {
		t.Fatalf("gitlab.com token = %q, want glpat-default-secret", got)
	}
	if got := resolveGitLabToken(context.Background(), "evil.attacker.test"); got != "" {
		t.Fatalf("attacker host unexpectedly received GitLab token %q", got)
	}

	t.Setenv("GITLAB_HOST", "https://gitlab.corp.example.com:8443/")
	if got := resolveGitLabToken(context.Background(), "gitlab.corp.example.com:8443"); got != "glpat-default-secret" {
		t.Fatalf("matching GITLAB_HOST token = %q, want glpat-default-secret", got)
	}
	if got := resolveGitLabToken(context.Background(), "gitlab.com"); got != "" {
		t.Fatalf("non-matching gitlab.com unexpectedly received scoped GITLAB_TOKEN %q", got)
	}
}

func TestDefaultHTTPClientRedirectHardening(t *testing.T) {
	var targetAuth, targetGL string
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetAuth = r.Header.Get("Authorization")
		targetGL = r.Header.Get("PRIVATE-TOKEN")
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()

	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/dest", http.StatusFound)
	}))
	defer origin.Close()

	client := defaultHTTPClient()
	req, _ := http.NewRequest(http.MethodGet, origin.URL+"/start", nil)
	req.Header.Set("Authorization", "Bearer top-secret")
	req.Header.Set("PRIVATE-TOKEN", "glpat-top-secret")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("cross-origin redirect failed: %v", err)
	}
	_ = resp.Body.Close()
	if targetAuth != "" || targetGL != "" {
		t.Fatalf("cross-origin redirect leaked credentials: auth=%q gl=%q", targetAuth, targetGL)
	}

	// Verify https -> http downgrade is rejected by CheckRedirect.
	httpsReq, _ := http.NewRequest(http.MethodGet, "https://api.github.com/repos/a/b", nil)
	httpReq, _ := http.NewRequest(http.MethodGet, "http://api.github.com/repos/a/b", nil)
	if err := client.CheckRedirect(httpReq, []*http.Request{httpsReq}); err == nil {
		t.Fatal("expected https -> http redirect downgrade to be rejected")
	}
}

func TestUTF8SafeTruncation(t *testing.T) {
	// No newlines, multi-byte CJK runes: cutting mid-rune must stay valid UTF-8.
	longCJK := strings.Repeat("中文日志测试", 500)
	excerpt := tailLogExcerpt(longCJK, 100)
	if !utf8.ValidString(excerpt) {
		t.Fatalf("tailLogExcerpt produced invalid UTF-8: %q", excerpt)
	}
	clipped := clipTextRunes(longCJK, 20)
	if !utf8.ValidString(clipped) || !strings.HasSuffix(clipped, "…") {
		t.Fatalf("clipTextRunes produced invalid result: %q", clipped)
	}
}

func TestGitHubClientAccuracySubErrorsAndXSSSanitization(t *testing.T) {
	var failReviews bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/acme/lever/pulls/50":
			_, _ = w.Write([]byte(`{
				"number": 50,
				"title": "PR accuracy test",
				"html_url": "javascript:alert(1)",
				"state": "open",
				"user": {"login": "alice"},
				"head": {"ref": "feat/a", "sha": "abc1234"},
				"base": {"ref": "main"}
			}`))
		case "/repos/acme/lever/commits/abc1234/check-runs":
			// Older failed run (ID 100) superseded by newer passing re-run (ID 200).
			_, _ = w.Write([]byte(`{"check_runs":[
				{"id": 100, "name": "ci-test", "status": "completed", "conclusion": "failure", "html_url": "javascript:evil()"},
				{"id": 200, "name": "ci-test", "status": "completed", "conclusion": "success", "html_url": "https://github.com/acme/lever/runs/200"}
			]}`))
		case "/repos/acme/lever/commits/abc1234/status":
			_, _ = w.Write([]byte(`{"statuses":[]}`))
		case "/repos/acme/lever/pulls/50/reviews":
			if failReviews {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			// bob requested changes then later approved -> must NOT remain in UnresolvedComments!
			// carol requested changes and stayed changes_requested -> MUST remain!
			_, _ = w.Write([]byte(`[
				{"id": 1, "state": "CHANGES_REQUESTED", "body": "old bob objection", "commit_id": "abc1234", "html_url": "https://github.com/r/1", "user": {"login": "bob", "type": "User"}},
				{"id": 2, "state": "APPROVED", "body": "LGTM now", "commit_id": "abc1234", "html_url": "https://github.com/r/2", "user": {"login": "bob", "type": "User"}},
				{"id": 3, "state": "CHANGES_REQUESTED", "body": "carol still blocking", "commit_id": "abc1234", "html_url": "javascript:xss", "user": {"login": "carol", "type": "User"}}
			]`))
		case "/repos/acme/lever/pulls/50/comments":
			// alice is the PR author -> her own reply must be ignored; dave's comment kept.
			_, _ = w.Write([]byte(`[
				{"id": 10, "path": "a.go", "line": 12, "position": 1, "body": "author self-reply", "commit_id": "abc1234", "html_url": "https://github.com/c/10", "user": {"login": "alice", "type": "User"}},
				{"id": 11, "path": "a.go", "line": 12, "position": 1, "body": "reviewer feedback", "commit_id": "abc1234", "html_url": "https://github.com/c/11", "user": {"login": "dave", "type": "User"}}
			]`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client := NewGitHubClient(srv.Client())
	client.BaseURL = srv.URL
	client.TokenResolve = func(context.Context, string) string { return "tok" }

	st, err := client.GetStatus(context.Background(), Ref{Provider: ProviderGitHub, Host: "github.com", Repo: "acme/lever", Number: 50})
	if err != nil {
		t.Fatalf("GetStatus failed: %v", err)
	}
	if st.URL != "" {
		t.Fatalf("expected javascript: PR URL to be cleared, got %q", st.URL)
	}
	if len(st.Checks) != 1 || st.Checks[0].Status != "passed" || st.Checks[0].JobID != "200" {
		t.Fatalf("expected deduplicated newer passing check run 200, got %+v", st.Checks)
	}
	if len(st.UnresolvedComments) != 2 {
		t.Fatalf("expected carol review + dave inline comment (excluding bob's approved review & alice's self-reply), got %+v", st.UnresolvedComments)
	}
	if st.UnresolvedComments[0].Author != "carol" || st.UnresolvedComments[0].URL != "" {
		t.Fatalf("unexpected carol review comment: %+v", st.UnresolvedComments[0])
	}
	if st.UnresolvedComments[1].Author != "dave" {
		t.Fatalf("unexpected inline comment: %+v", st.UnresolvedComments[1])
	}

	// Sub-request 500 error MUST propagate so active alerts are not falsely resolved.
	failReviews = true
	if _, err := client.GetStatus(context.Background(), Ref{Provider: ProviderGitHub, Host: "github.com", Repo: "acme/lever", Number: 50}); err == nil {
		t.Fatal("expected 500 from /reviews sub-request to propagate")
	}
}

func TestGitLabClientMergedResultsPipelineRetryOrderAndAllowFailure(t *testing.T) {
	var failJobs bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.EscapedPath() {
		case "/projects/team%2Fapp/merge_requests/9":
			// Merged Results Pipeline has a different SHA (merge commit) than diff_refs.head_sha,
			// and detailed_merge_status is "not_approved" (not mergeable).
			_, _ = w.Write([]byte(`{
				"iid": 9,
				"title": "Merged results MR",
				"web_url": "https://gitlab.example.com/team/app/-/merge_requests/9",
				"state": "opened",
				"source_branch": "feat/mrp",
				"target_branch": "main",
				"sha": "headsha111",
				"has_conflicts": false,
				"detailed_merge_status": "not_approved",
				"diff_refs": {"head_sha": "headsha111"},
				"head_pipeline": {"id": 77, "sha": "mergedcommit999", "ref": "refs/merge-requests/9/merge", "source": "merge_request_event", "status": "success"}
			}`))
		case "/projects/team%2Fapp/pipelines/77/jobs":
			if failJobs {
				w.WriteHeader(http.StatusTooManyRequests)
				return
			}
			// Newest-first order: ID 902 (success) appears BEFORE older ID 901 (failed)!
			// Also ID 903 failed with allow_failure=true -> must map to neutral.
			_, _ = w.Write([]byte(`[
				{"id": 902, "name": "unit", "stage": "test", "status": "success", "allow_failure": false, "web_url": "https://gitlab.example.com/j/902"},
				{"id": 901, "name": "unit", "stage": "test", "status": "failed", "allow_failure": false, "web_url": "https://gitlab.example.com/j/901"},
				{"id": 903, "name": "flaky-bench", "stage": "bench", "status": "failed", "allow_failure": true, "web_url": "javascript:alert(1)"}
			]`))
		case "/projects/team%2Fapp/merge_requests/9/discussions":
			_, _ = w.Write([]byte(`[]`))
		case "/projects/team%2Fapp/merge_requests/9/approvals":
			w.WriteHeader(http.StatusNotFound) // best-effort CE fallback
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client := NewGitLabClient(srv.Client())
	client.BaseURL = srv.URL
	client.TokenResolve = func(context.Context, string) string { return "tok" }

	st, err := client.GetStatus(context.Background(), Ref{Provider: ProviderGitLab, Host: "gitlab.example.com", Repo: "team/app", Number: 9})
	if err != nil {
		t.Fatalf("GitLab GetStatus failed: %v", err)
	}
	if st.Mergeable {
		t.Fatal("expected detailed_merge_status=not_approved to set Mergeable=false")
	}
	if len(st.Checks) != 2 {
		t.Fatalf("expected 2 deduplicated jobs from merged results pipeline, got %+v", st.Checks)
	}
	if st.Checks[0].JobID != "902" || st.Checks[0].Status != "passed" {
		t.Fatalf("expected highest job ID 902 (passed) to win over older failed 901, got %+v", st.Checks[0])
	}
	if st.Checks[1].Status != "neutral" || st.Checks[1].URL != "" {
		t.Fatalf("expected allow_failure failed job to map to neutral with sanitized URL, got %+v", st.Checks[1])
	}

	failJobs = true
	if _, err := client.GetStatus(context.Background(), Ref{Provider: ProviderGitLab, Host: "gitlab.example.com", Repo: "team/app", Number: 9}); err == nil {
		t.Fatal("expected 429 from /pipelines/{id}/jobs to propagate")
	}
}
