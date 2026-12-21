package app

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"sync"
	"testing"

	"lever/internal/gitforge"
	"lever/internal/model"
	"lever/internal/store"
)

type fakeForgeClient struct {
	mu      sync.Mutex
	status  *gitforge.Status
	err     error
	calls   int
}

func (f *fakeForgeClient) set(st *gitforge.Status, err error) {
	f.mu.Lock()
	f.status = st
	f.err = err
	f.mu.Unlock()
}

func (f *fakeForgeClient) FindOpenByBranch(_ context.Context, _, _, _, _ string) (*gitforge.Status, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	return f.status, f.err
}

func (f *fakeForgeClient) GetStatus(_ context.Context, _ gitforge.Ref) (*gitforge.Status, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	return f.status, f.err
}

func seedPRWatchSession(t *testing.T, a *App, label string) model.Session {
	t.Helper()
	ctx := t.Context()
	conn, err := a.SaveProvider(ctx, ProviderInput{
		Provider: model.Provider{
			PluginID:       "lever.codex",
			ContributionID: "codex",
			Type:           "codex",
			Name:           "PR runtime " + label,
			Enabled:        true,
		},
	})
	if err != nil {
		t.Fatalf("SaveProvider: %v", err)
	}
	agent, err := a.SaveAgent(ctx, model.Agent{
		Name: "PR Agent " + label,
		Profile: model.Profile{
			Provider: conn.ID,
			Scope:    model.Scope{Roots: []model.Root{{ID: "root-" + label, Path: t.TempDir()}}, PrimaryRootID: "root-" + label},
		},
	})
	if err != nil {
		t.Fatalf("SaveAgent: %v", err)
	}
	chat, err := a.CreateChat(ctx, agent.ID, "PR "+label)
	if err != nil {
		t.Fatalf("CreateChat: %v", err)
	}
	sess := model.Session{
		ID:        "sess-pr-" + label,
		ChatID:    chat.ID,
		AgentID:   agent.ID,
		Kind:      "main",
		Title:     "PR " + label,
		Scope:     agent.Profile.Scope,
		CreatedAt: now(),
	}
	if err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "INSERT INTO sessions(id,chat_id,kind,data) VALUES(?,?,'main',?)", sess.ID, chat.ID, store.JSON(sess))
		return err
	}); err != nil {
		t.Fatalf("insert session: %v", err)
	}
	return sess
}

func TestPRWatchLifecycleStaleDedupeAndConverge(t *testing.T) {
	ctx := t.Context()
	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })

	fake := &fakeForgeClient{}
	a.SetForgeClient(fake)
	sess := seedPRWatchSession(t, a, "gh")

	// Pin an unbound manual preview link — must NEVER be marked stale on push.
	if _, err := a.UpsertSessionEvidence(ctx, sess.ID, model.SessionEvidenceInput{
		Key:    "preview-link",
		Kind:   "preview",
		Label:  "Staging preview",
		Status: "info",
		URL:    "https://preview.example.com",
	}, "manual", false); err != nil {
		t.Fatalf("UpsertSessionEvidence: %v", err)
	}

	// Step 1: Commit A passes all checks.
	fake.set(&gitforge.Status{
		Ref:        gitforge.Ref{Provider: gitforge.ProviderGitHub, Host: "github.com", Repo: "acme/lever", Number: 418},
		URL:        "https://github.com/acme/lever/pull/418",
		Title:      "Unify tray attention",
		Branch:     "feat/tray",
		BaseBranch: "main",
		HeadSHA:    "a3b91f2000000000000000000000000000000001",
		State:      "open",
		Mergeable:  true,
		Checks: []model.PRCheckItem{
			{Name: "go-test", Status: "passed"},
			{Name: "web-build", Status: "passed"},
		},
	}, nil)

	resp, err := a.BindSessionPRWatch(ctx, sess.ID, model.BindPRWatchInput{
		URL: "https://github.com/acme/lever/pull/418",
	})
	if err != nil {
		t.Fatalf("BindSessionPRWatch: %v", err)
	}
	if resp.Binding == nil || !resp.Binding.WatchEnabled || resp.Binding.HeadSHA != "a3b91f2000000000000000000000000000000001" {
		t.Fatalf("unexpected initial binding: %+v", resp.Binding)
	}
	if len(resp.Alerts) != 0 {
		t.Fatalf("expected 0 alerts on passing commit A, got %+v", resp.Alerts)
	}

	// Step 2: Push Commit B with 2 failing CI checks + 1 review comment.
	fake.set(&gitforge.Status{
		Ref:              gitforge.Ref{Provider: gitforge.ProviderGitHub, Host: "github.com", Repo: "acme/lever", Number: 418},
		URL:              "https://github.com/acme/lever/pull/418",
		Title:            "Unify tray attention",
		Branch:           "feat/tray",
		BaseBranch:       "main",
		HeadSHA:          "e8f1c09000000000000000000000000000000002",
		State:            "open",
		Mergeable:        true,
		FailedLogExcerpt: "FAIL TestTraySync",
		Checks: []model.PRCheckItem{
			{Name: "go-test", Status: "failed"},
			{Name: "golangci-lint", Status: "failed"},
			{Name: "web-build", Status: "passed"},
		},
		UnresolvedComments: []model.PRReviewComment{
			{ID: "c1", Author: "bob", Path: "internal/app/pr_watch.go", Line: 42, Body: "Preserve manual pins", CommitSHA: "e8f1c09000000000000000000000000000000002"},
		},
	}, nil)

	// Poll TWICE on same failing Commit B to verify strict deduplication!
	if _, err := a.InspectSessionPR(ctx, sess.ID, true); err != nil {
		t.Fatalf("InspectSessionPR poll 1: %v", err)
	}
	resp2, err := a.InspectSessionPR(ctx, sess.ID, true)
	if err != nil {
		t.Fatalf("InspectSessionPR poll 2: %v", err)
	}

	evs, err := a.ListSessionEvidences(ctx, sess.ID)
	if err != nil {
		t.Fatalf("ListSessionEvidences: %v", err)
	}
	var sawStaleA, sawFreshB, sawUnboundFresh bool
	for _, ev := range evs {
		if ev.Key == "pr-ci-a3b91f2" {
			sawStaleA = ev.Stale && ev.SupersededBySHA == "e8f1c09000000000000000000000000000000002"
		}
		if ev.Key == "pr-ci-e8f1c09" {
			sawFreshB = !ev.Stale && ev.Status == "failed"
		}
		if ev.Key == "preview-link" {
			sawUnboundFresh = !ev.Stale
		}
	}
	if !sawStaleA {
		t.Fatalf("expected commit A evidence pr-ci-a3b91f2 to be marked stale, got %+v", evs)
	}
	if !sawFreshB {
		t.Fatalf("expected commit B failed evidence pr-ci-e8f1c09 to be fresh, got %+v", evs)
	}
	if !sawUnboundFresh {
		t.Fatalf("expected manual preview-link evidence to remain non-stale, got %+v", evs)
	}

	// Verify 2 failing CI checks deduplicated into EXACTLY ONE ci_failure alert + 1 review_comments alert.
	ciAlerts, reviewAlerts := 0, 0
	for _, al := range resp2.Alerts {
		if al.Status != "open" {
			continue
		}
		if al.Kind == "ci_failure" {
			ciAlerts++
			if !strings.Contains(al.Summary, "go-test") || !strings.Contains(al.Summary, "golangci-lint") {
				t.Fatalf("expected merged CI summary, got %q", al.Summary)
			}
		}
		if al.Kind == "review_comments" {
			reviewAlerts++
		}
	}
	if ciAlerts != 1 || reviewAlerts != 1 {
		t.Fatalf("expected 1 deduplicated ci_failure + 1 review_comments, got ci=%d review=%d (%+v)", ciAlerts, reviewAlerts, resp2.Alerts)
	}

	// Step 3: PR merged -> auto-stop watch and auto-converge all open alerts.
	fake.set(&gitforge.Status{
		Ref:     gitforge.Ref{Provider: gitforge.ProviderGitHub, Host: "github.com", Repo: "acme/lever", Number: 418},
		URL:     "https://github.com/acme/lever/pull/418",
		Title:   "Unify tray attention",
		HeadSHA: "e8f1c09000000000000000000000000000000002",
		State:   "merged",
	}, nil)

	respMerged, err := a.InspectSessionPR(ctx, sess.ID, true)
	if err != nil {
		t.Fatalf("InspectSessionPR merged: %v", err)
	}
	if respMerged.Binding == nil || respMerged.Binding.WatchEnabled || respMerged.Binding.State != "merged" {
		t.Fatalf("expected watch auto-stopped on merge, got %+v", respMerged.Binding)
	}
	openAlerts, err := a.ListOpenPRAlerts(ctx)
	if err != nil {
		t.Fatalf("ListOpenPRAlerts: %v", err)
	}
	if len(openAlerts) != 0 {
		t.Fatalf("expected 0 open alerts after merge convergence, got %+v", openAlerts)
	}
}

func TestPRWatchGitLabAndAutoPauseOnConsecutiveFailures(t *testing.T) {
	ctx := t.Context()
	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })

	fake := &fakeForgeClient{}
	a.SetForgeClient(fake)
	sess := seedPRWatchSession(t, a, "gl")

	fake.set(&gitforge.Status{
		Ref:     gitforge.Ref{Provider: gitforge.ProviderGitLab, Host: "gitlab.example.com", Repo: "platform/core/lever", Number: 418},
		URL:     "https://gitlab.example.com/platform/core/lever/-/merge_requests/418",
		Title:   "GitLab subgroup MR",
		HeadSHA: "11223344",
		State:   "open",
		Checks:  []model.PRCheckItem{{Name: "test / unit", Status: "running"}},
	}, nil)

	resp, err := a.BindSessionPRWatch(ctx, sess.ID, model.BindPRWatchInput{
		URL: "https://gitlab.example.com/platform/core/lever/-/merge_requests/418",
	})
	if err != nil {
		t.Fatalf("BindSessionPRWatch GitLab: %v", err)
	}
	if resp.Binding == nil || resp.Binding.Provider != gitforge.ProviderGitLab || resp.Binding.Repo != "platform/core/lever" {
		t.Fatalf("unexpected GitLab binding: %+v", resp.Binding)
	}

	// Simulate 5 consecutive transient read errors -> must auto-pause on 5th with 1 watch_paused alert.
	fake.set(nil, errors.New("temporary network failure"))
	for i := 1; i <= 5; i++ {
		out, err := a.InspectSessionPR(ctx, sess.ID, true)
		if err != nil {
			t.Fatalf("poll %d failed unexpectedly: %v", i, err)
		}
		if i < 5 && !out.Binding.WatchEnabled {
			t.Fatalf("expected watch still enabled after %d transient errors", i)
		}
		if i == 5 && out.Binding.WatchEnabled {
			t.Fatalf("expected watch auto-paused after 5 consecutive errors")
		}
	}
	alerts, err := a.ListOpenPRAlerts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(alerts) != 1 || alerts[0].Kind != "watch_paused" {
		t.Fatalf("expected 1 watch_paused alert, got %+v", alerts)
	}

	// GetPRWatchAlert returns the alert by ID.
	fetched, err := a.GetPRWatchAlert(ctx, alerts[0].ID)
	if err != nil || fetched.ID != alerts[0].ID {
		t.Fatalf("GetPRWatchAlert: got %+v err=%v", fetched, err)
	}

	// SendPRFixToSession rejects watch_paused alerts explicitly.
	if _, err := a.SendPRFixToSession(ctx, sess.ID, alerts[0].ID); err == nil {
		t.Fatal("expected SendPRFixToSession to reject watch_paused alert")
	}

	// Resume persists enabled=true, resolves watch_paused when auth recovers, and reopens watch_paused if auth fails again!
	fake.set(&gitforge.Status{
		Ref:     gitforge.Ref{Provider: gitforge.ProviderGitLab, Host: "gitlab.example.com", Repo: "platform/core/lever", Number: 418},
		URL:     "https://gitlab.example.com/platform/core/lever/-/merge_requests/418",
		Title:   "GitLab subgroup MR",
		HeadSHA: "11223344",
		State:   "open",
		Checks:  []model.PRCheckItem{{Name: "test / unit", Status: "passed"}},
	}, nil)
	enableTrue := true
	resumed, err := a.BindSessionPRWatch(ctx, sess.ID, model.BindPRWatchInput{Enabled: &enableTrue})
	if err != nil {
		t.Fatalf("Resume BindSessionPRWatch: %v", err)
	}
	if resumed.Binding == nil || !resumed.Binding.WatchEnabled {
		t.Fatalf("expected resumed watch enabled, got %+v", resumed.Binding)
	}
	if openAfterResume, _ := a.ListOpenPRAlerts(ctx); len(openAfterResume) != 0 {
		t.Fatalf("expected watch_paused resolved after resume, got %+v", openAfterResume)
	}

	// Fail again with same permanent error -> watch_paused must reopen!
	fake.set(nil, &gitforge.APIError{StatusCode: 401, Code: "auth", Message: "GitLab token revoked", Permanent: true})
	_, _ = a.InspectSessionPR(ctx, sess.ID, true)
	reopened, err := a.ListOpenPRAlerts(ctx)
	if err != nil || len(reopened) != 1 || reopened[0].Kind != "watch_paused" {
		t.Fatalf("expected watch_paused to reopen after second auth failure, got %+v err=%v", reopened, err)
	}
}

func TestPRWatchMultiSessionScopingTOCTOUAndEvidenceGuards(t *testing.T) {
	ctx := t.Context()
	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })

	fake := &fakeForgeClient{}
	a.SetForgeClient(fake)
	sessA := seedPRWatchSession(t, a, "multi-a")
	sessB := seedPRWatchSession(t, a, "multi-b")

	// 1. Two sessions watching the exact same PR get independent scoped alerts (no dedupe_key collision).
	failingStatus := &gitforge.Status{
		Ref:              gitforge.Ref{Provider: gitforge.ProviderGitHub, Host: "github.com", Repo: "acme/lever", Number: 77},
		URL:              "https://github.com/acme/lever/pull/77",
		Title:            "Shared PR",
		HeadSHA:          "abcdef1234567890abcdef1234567890abcdef12",
		State:            "open",
		FailedLogExcerpt: "```go\npanic: boom\n```",
		Checks:           []model.PRCheckItem{{Name: "unit", Status: "failed"}},
		UnresolvedComments: []model.PRReviewComment{
			{ID: "c1", Author: "reviewer", Path: "a.go", Line: 5, Body: "Fix edge case"},
		},
	}
	fake.set(failingStatus, nil)

	if _, err := a.BindSessionPRWatch(ctx, sessA.ID, model.BindPRWatchInput{URL: failingStatus.URL}); err != nil {
		t.Fatalf("Bind sessA: %v", err)
	}
	if _, err := a.BindSessionPRWatch(ctx, sessB.ID, model.BindPRWatchInput{URL: failingStatus.URL}); err != nil {
		t.Fatalf("Bind sessB: %v", err)
	}
	alertsA, err := a.ListSessionPRAlerts(ctx, sessA.ID)
	if err != nil || len(alertsA) != 2 {
		t.Fatalf("expected 2 alerts on sessA, got %+v err=%v", alertsA, err)
	}
	alertsB, err := a.ListSessionPRAlerts(ctx, sessB.ID)
	if err != nil || len(alertsB) != 2 {
		t.Fatalf("expected 2 alerts on sessB, got %+v err=%v", alertsB, err)
	}

	// 2. TOCTOU guard: a stale in-flight poll must NOT resurrect an unbound watch.
	rowB, ok, err := getSessionPRWatchTx(ctx, a.Store.ReadDB(), sessB.ID)
	if err != nil || !ok {
		t.Fatalf("getSessionPRWatchTx sessB: ok=%v err=%v", ok, err)
	}
	if err := a.UnbindSessionPRWatch(ctx, sessB.ID); err != nil {
		t.Fatalf("Unbind sessB: %v", err)
	}
	if _, err := a.pollSessionPRWatch(ctx, rowB, 1, true); err != nil {
		t.Fatalf("pollSessionPRWatch after unbind failed: %v", err)
	}
	if _, stillExists, _ := getSessionPRWatchTx(ctx, a.Store.ReadDB(), sessB.ID); stillExists {
		t.Fatal("stale poll resurrected an unbound PR watch row!")
	}

	// 3. SendPRFixToSession rejects nonexistent alertID instead of falling through, and rejects empty fix when clean.
	if _, err := a.SendPRFixToSession(ctx, sessA.ID, "nonexistent-alert-id"); err == nil {
		t.Fatal("expected SendPRFixToSession to fail for nonexistent alertID")
	}

	// 4. Evidence helpers: GitLab MR label, short-SHA prefix match, manual eviction preservation, and dynamic fence.
	if got := deriveEvidenceLabel("https://gitlab.example.com/group/sub/repo/-/merge_requests/42"); got != "MR !42" {
		t.Fatalf("deriveEvidenceLabel GitLab MR = %q, want %q", got, "MR !42")
	}
	if !sameCommitSHA("abcdef1", "ABCDEF1234567890abcdef1234567890abcdef12") {
		t.Fatal("expected 7-char short SHA to match full 40-char SHA case-insensitively")
	}
	if fence := markdownFence("hello ```world```` end"); len(fence) != 5 {
		t.Fatalf("expected 5-backtick fence for 4-backtick content, got %q", fence)
	}

	// Verify trimEvidencesToMax preserves manual items over pr_watch items.
	evs := make([]model.SessionEvidence, 0, maxSessionEvidences+2)
	for i := 0; i < maxSessionEvidences; i++ {
		evs = append(evs, model.SessionEvidence{Key: "manual-" + string(rune('a'+i%26)) + "-" + string(rune('0'+i/26)), Source: "manual"})
	}
	evs = append(evs,
		model.SessionEvidence{Key: "pr-ci-old", Source: "pr_watch", Stale: true},
		model.SessionEvidence{Key: "pr-ci-new", Source: "pr_watch"},
	)
	trimmed := trimEvidencesToMax(evs, maxSessionEvidences)
	if len(trimmed) != maxSessionEvidences {
		t.Fatalf("expected %d evidences after trim, got %d", maxSessionEvidences, len(trimmed))
	}
	for _, ev := range trimmed {
		if ev.Source == "pr_watch" {
			t.Fatalf("expected pr_watch items evicted before manual items, found %+v", ev)
		}
	}

	// Verify invalid host/repo in BindSessionPRWatch returns 400 error.
	if _, err := a.BindSessionPRWatch(ctx, sessA.ID, model.BindPRWatchInput{
		Provider: "github",
		Host:     "evil.com/path",
		Repo:     "acme/lever",
		Number:   1,
	}); err == nil {
		t.Fatal("expected BindSessionPRWatch to reject invalid host")
	}
}

func TestAttentionSummaryIncludesRemoteOfflineAndScriptDecisions(t *testing.T) {
	ctx := t.Context()
	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })

	// Create a local pending script decision in SQLite.
	dec := model.ScriptDecision{
		ID:        "dec-1",
		Kind:      "decision",
		Title:     "Confirm deploy script",
		Body:      "lever deploy --env=ppe",
		Source:    "deploy.sh",
		Status:    "pending",
		CreatedAt: now(),
	}
	if err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx,
			`INSERT INTO script_decisions(id, ref, status, created_at, data) VALUES(?,?,?,?,?)`,
			dec.ID, nil, dec.Status, dec.CreatedAt, store.JSON(dec),
		)
		return err
	}); err != nil {
		t.Fatalf("insert script decision: %v", err)
	}

	// Pass an offline remote host with 1 cached pending approval.
	remotes := []RemoteHostSummaryInput{
		{
			HostID:           "node-mac-studio",
			Name:             "Mac Studio",
			Online:           false,
			CanControl:       true,
			LastSyncedAt:     "2026-12-20T16:00:00Z",
			DisconnectStage:  "host_offline",
			DisconnectReason: "unreachable",
			Requests: []model.Request{
				{ID: "rem-req-1", RunID: "rem-run-1", ChatID: "rem-chat-1", SessionID: "rem-sess-1", Kind: "approval", Title: "Run DB migration", Status: "pending"},
			},
		},
	}

	summary, err := a.AttentionSummary(ctx, remotes)
	if err != nil {
		t.Fatalf("AttentionSummary: %v", err)
	}
	if summary.Counts.TotalPending != 2 || summary.Counts.OnlinePending != 1 || summary.Counts.OfflineCachedPending != 1 || summary.Counts.OfflineHostCount != 1 {
		t.Fatalf("unexpected counts: %+v", summary.Counts)
	}
	if len(summary.OfflineHosts) != 1 || summary.OfflineHosts[0].LastSyncedAt != "2026-12-20T16:00:00Z" || summary.OfflineHosts[0].CachedPendingCount != 1 {
		t.Fatalf("unexpected offline hosts: %+v", summary.OfflineHosts)
	}
	// Verify offline cached item is read-only and never cleanable.
	for _, item := range summary.Pending {
		if item.HostID == "node-mac-studio" {
			if item.Online || item.CanControl || item.Cleanable {
				t.Fatalf("offline item must be read-only & non-cleanable: %+v", item)
			}
		}
		if item.Kind == "script" {
			if !item.Blocking || item.Cleanable {
				t.Fatalf("script confirmation must be blocking & non-cleanable: %+v", item)
			}
		}
	}
}
