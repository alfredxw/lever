package provider

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"lever/internal/device"
	"lever/internal/model"
)

func TestClaudeRateLimitEventFormats(t *testing.T) {
	future := time.Now().UTC().Add(3 * time.Hour).Truncate(time.Second)

	t.Run("unifiedWindows", func(t *testing.T) {
		frame := object{
			"type": "rate_limit_event",
			"rate_limit_info": object{
				"status": "allowed",
				"unifiedWindows": object{
					"five_hour": object{"utilization": 0.29, "resetsAt": float64(future.Unix())},
					"seven_day": object{"utilization": 0.145, "resetsAt": future.Add(48 * time.Hour).Format(time.RFC3339)},
				},
			},
		}
		got := claudeRateLimitEvent(frame)
		if len(got) != 2 {
			t.Fatalf("got %d windows, want 2: %+v", len(got), got)
		}
		if got[0].ID != "five_hour" || got[0].Minutes != 300 || got[0].UsedPercent != 29 || got[0].ResetsAt != future.Format(time.RFC3339) {
			t.Fatalf("unexpected five_hour window: %+v", got[0])
		}
		if got[1].ID != "seven_day" || got[1].Minutes != 10080 || got[1].UsedPercent != 14.5 {
			t.Fatalf("unexpected seven_day window: %+v", got[1])
		}
	})

	t.Run("singleWindowRateLimitType", func(t *testing.T) {
		frame := object{
			"type": "rate_limit_event",
			"rate_limit_info": object{
				"rateLimitType": "five_hour",
				"utilization":   0.625,
				"resetsAt":      float64(future.UnixMilli()),
			},
		}
		got := claudeRateLimitEvent(frame)
		if len(got) != 1 || got[0].ID != "five_hour" || got[0].UsedPercent != 62.5 || got[0].ResetsAt != future.Format(time.RFC3339) {
			t.Fatalf("unexpected single-window result: %+v", got)
		}
	})

	t.Run("scopedWeeklyRateLimitType", func(t *testing.T) {
		frame := object{"type": "rate_limit_event", "rate_limit_info": object{"rateLimitType": "seven_day_opus", "utilization": 0.5}}
		got := claudeRateLimitEvent(frame)
		if len(got) != 1 || got[0].ID != "seven_day_opus" || got[0].Group != "Opus" || got[0].Minutes != 10080 || got[0].UsedPercent != 50 {
			t.Fatalf("unexpected scoped weekly window: %+v", got)
		}
	})

	t.Run("ignoresMissingOrUnknown", func(t *testing.T) {
		for _, frame := range []object{
			{"type": "assistant"},
			{"type": "rate_limit_event", "rate_limit_info": object{"status": "allowed"}},
			{"type": "rate_limit_event", "rate_limit_info": object{"rateLimitType": "unknown_bucket", "utilization": 0.5}},
		} {
			if got := claudeRateLimitEvent(frame); len(got) != 0 {
				t.Fatalf("expected no windows for %+v, got %+v", frame, got)
			}
		}
	})
}

func TestCodexRolloutUsageReadsNewestLiveSampleAndSkipsShadowHome(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	future := now.Add(4 * time.Hour).Unix()
	past := now.Add(-1 * time.Hour).Unix()
	home := t.TempDir()
	dayDir := filepath.Join(home, "sessions", "2026", "11", "25")
	if err := os.MkdirAll(dayDir, 0700); err != nil {
		t.Fatal(err)
	}

	olderPath := filepath.Join(dayDir, "rollout-older.jsonl")
	olderLine := fmt.Sprintf(`{"timestamp":%q,"type":"event_msg","payload":{"type":"token_count","rate_limits":{"limit_id":"codex","primary":{"used_percent":35,"window_minutes":300,"resets_at":%d},"secondary":{"used_percent":12,"window_minutes":10080,"resets_at":%d}}}}`+"\n",
		now.Add(-10*time.Minute).Format(time.RFC3339Nano), future, future+86400)
	if err := os.WriteFile(olderPath, []byte(olderLine), 0600); err != nil {
		t.Fatal(err)
	}

	// Newer file with large padding (tests tail read), non-codex limit_id, expired primary, and live secondary + individual.
	newerPath := filepath.Join(dayDir, "rollout-newer.jsonl")
	var b strings.Builder
	b.WriteString(strings.Repeat(`{"type":"noise","pad":"`+strings.Repeat("x", 1024)+`"}`+"\n", 300))
	b.WriteString(fmt.Sprintf(`{"timestamp":%q,"type":"event_msg","payload":{"type":"token_count","rate_limits":{"limit_id":"codex","primary":{"used_percent":99,"window_minutes":300,"resets_at":%d},"secondary":{"used_percent":44,"window_minutes":10080,"resets_at":%d},"individual_limit":{"remaining_percent":80,"resets_at":%d}}}}`+"\n",
		now.Add(-2*time.Minute).Format(time.RFC3339Nano), past, future+86400, future+86400))
	// Trailing model-specific limit_id must be ignored in favor of the codex sample above it.
	b.WriteString(fmt.Sprintf(`{"timestamp":%q,"type":"event_msg","payload":{"type":"token_count","rate_limits":{"limit_id":"premium","primary":{"used_percent":77,"window_minutes":300,"resets_at":%d}}}}`+"\n",
		now.Add(-1*time.Minute).Format(time.RFC3339Nano), future))
	if err := os.WriteFile(newerPath, []byte(b.String()), 0600); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(olderPath, now.Add(-10*time.Minute), now.Add(-10*time.Minute))
	_ = os.Chtimes(newerPath, now.Add(-1*time.Minute), now.Add(-1*time.Minute))

	cfg := model.Provider{Type: "codex", ConfigDir: home}
	windows, sampledAt, ok := CodexRolloutUsage(cfg, now, 3*24*time.Hour)
	if !ok {
		t.Fatal("expected rollout usage sample")
	}
	if !sampledAt.Equal(now.Add(-2 * time.Minute)) {
		t.Fatalf("sampledAt = %v, want %v", sampledAt, now.Add(-2*time.Minute))
	}
	// Expired primary should be dropped, keeping secondary (44%) and individual (20% used).
	if len(windows) != 2 || windows[0].ID != "secondary" || windows[0].UsedPercent != 44 || windows[1].ID != "individual" || windows[1].UsedPercent != 20 {
		t.Fatalf("unexpected rollout windows: %+v", windows)
	}

	// Shadow homes share sessions/ with another account, so rollout fallback must be disabled.
	shadowCfg := model.Provider{Type: "codex", ConfigDir: home, ShadowHome: t.TempDir()}
	if _, _, ok := CodexRolloutUsage(shadowCfg, now, 3*24*time.Hour); ok {
		t.Fatal("shadow home must not read shared rollout files")
	}
}

func TestLiveUsageWindowsFiltersExpired(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	windows := []model.UsageWindow{
		{ID: "expired", UsedPercent: 90, ResetsAt: now.Add(-time.Minute).Format(time.RFC3339)},
		{ID: "boundary", UsedPercent: 80, ResetsAt: now.Format(time.RFC3339)},
		{ID: "active", UsedPercent: 30, ResetsAt: now.Add(time.Hour).Format(time.RFC3339)},
		{ID: "no-reset", UsedPercent: 10},
	}
	live := LiveUsageWindows(windows, now)
	if len(live) != 2 || live[0].ID != "active" || live[1].ID != "no-reset" {
		t.Fatalf("unexpected live windows: %+v", live)
	}
}

func TestAntigravityUsageArgsAndHelpers(t *testing.T) {
	if got := antigravityUsageArgs("1.5.22"); !slices.Equal(got, []string{"usage", "--json"}) {
		t.Fatalf("1.5.22 args = %v, want [usage --json]", got)
	}
	if got := antigravityUsageArgs("1.5.23"); !slices.Equal(got, []string{"usage", "--json"}) {
		t.Fatalf("1.5.23 args = %v, want [usage --json]", got)
	}
	if got := antigravityUsageArgs("1.5.21"); !slices.Equal(got, []string{"--print", "/usage", "--output-format", "json"}) {
		t.Fatalf("1.5.21 args = %v, want legacy print args", got)
	}
	if got := antigravityUsageArgs("1.1.11"); !slices.Equal(got, []string{"--print", "/usage", "--output-format", "json"}) {
		t.Fatalf("1.1.11 args = %v, want legacy print args", got)
	}

	// Untouched agy buckets report Unix epoch 0; usageISOTime must treat that as unset so LiveUsageWindows keeps them.
	if got := usageISOTime("1970-01-01T00:00:00Z"); got != "" {
		t.Fatalf("epoch reset_time = %q, want empty", got)
	}
	if got := usageISOTime("2026-12-08T06:09:43Z"); got != "2026-12-08T06:09:43Z" {
		t.Fatalf("valid reset_time = %q", got)
	}

	if got := antigravityUsageFailureDetail([]byte(`{"status":"ERROR","error":"Eligibility check failed"}`), errors.New("exit status 1")); got != "Eligibility check failed" {
		t.Fatalf("json error detail = %q", got)
	}
	if got := antigravityUsageFailureDetail(nil, &device.OutputError{Err: errors.New("exit status 1"), Stderr: "proxy refused\n"}); got != "proxy refused" {
		t.Fatalf("stderr detail = %q", got)
	}
}

func TestUsageAccountKeyDerivation(t *testing.T) {
	// Codex prefers authoritative accountId / chatgptAccountId over userId and email,
	// producing deterministic opaque fingerprints without leaking raw PII.
	k1 := codexAccountKey(
		object{
			"userId":           "user-abc",
			"account":          object{"type": "chatgpt", "email": "alice@example.com", "planType": "plus"},
			"workspaceRouting": object{"chatgptAccountId": "acct-personal-1"},
		},
		object{"accountId": "acct-personal-1"},
	)
	k2 := codexAccountKey(
		object{
			"workspaceRouting": object{"chatgptAccountId": "acct-personal-1"},
		},
		object{},
	)
	kTeam := codexAccountKey(
		object{
			"userId":           "user-abc",
			"account":          object{"type": "chatgpt", "email": "alice@example.com", "planType": "team"},
			"workspaceRouting": object{"chatgptAccountId": "acct-team-2"},
		},
		object{"accountId": "acct-team-2"},
	)
	if !strings.HasPrefix(k1, "codex:acct:") || k1 != k2 {
		t.Fatalf("expected deterministic codex:acct key, got k1=%q k2=%q", k1, k2)
	}
	if k1 == kTeam {
		t.Fatalf("personal and team workspaces under same email must produce distinct keys: %q", k1)
	}
	if strings.Contains(k1, "alice") || strings.Contains(k1, "acct-personal-1") {
		t.Fatalf("accountKey must not leak raw email or account ID: %q", k1)
	}

	// Email fallback normalizes case and includes planType.
	kEmailA := codexAccountKey(object{"account": object{"email": "Alice@Example.com", "planType": "Plus"}}, object{})
	kEmailB := codexAccountKey(object{"account": object{"email": "alice@example.com", "planType": "plus"}}, object{})
	kEmailTeam := codexAccountKey(object{"account": object{"email": "alice@example.com", "planType": "team"}}, object{})
	if !strings.HasPrefix(kEmailA, "codex:email:") || kEmailA != kEmailB || kEmailA == kEmailTeam {
		t.Fatalf("unexpected codex email fallback keys: a=%q b=%q team=%q", kEmailA, kEmailB, kEmailTeam)
	}

	// Claude derives opaque fingerprint from initialize.account user/org fields,
	// while refusing to hash generic API-key fields like tokenSource/apiProvider.
	cApiKey := claudeAccountKey(object{"account": object{"tokenSource": "env", "apiProvider": "firstParty"}})
	if cApiKey != "" {
		t.Fatalf("expected empty accountKey for API-key-only Claude account, got %q", cApiKey)
	}
	cAliceOrg1 := claudeAccountKey(object{"account": object{"organizationUuid": "org-1", "email": "Alice@Example.com"}})
	cAliceOrg1Dup := claudeAccountKey(object{"account": object{"orgId": "org-1", "email": "alice@example.com"}})
	cBobOrg1 := claudeAccountKey(object{"account": object{"organizationUuid": "org-1", "email": "bob@example.com"}})
	cAliceOrg2 := claudeAccountKey(object{"account": object{"organizationUuid": "org-2", "email": "alice@example.com"}})
	if !strings.HasPrefix(cAliceOrg1, "claude:acct:") || cAliceOrg1 != cAliceOrg1Dup {
		t.Fatalf("expected deterministic claude:acct key, got %q vs %q", cAliceOrg1, cAliceOrg1Dup)
	}
	if cAliceOrg1 == cBobOrg1 || cAliceOrg1 == cAliceOrg2 {
		t.Fatalf("distinct Claude seats/orgs must not collide: alice1=%q bob1=%q alice2=%q", cAliceOrg1, cBobOrg1, cAliceOrg2)
	}
	if strings.Contains(cAliceOrg1, "alice") || strings.Contains(cAliceOrg1, "org-1") {
		t.Fatalf("claude accountKey must not leak raw PII: %q", cAliceOrg1)
	}
}

func TestUsageAccountMetaExtraction(t *testing.T) {
	label, plan := codexAccountMeta(
		object{"account": object{"type": "chatgpt", "email": "  alice@example.com\n", "planType": "prolite"}},
		object{"rateLimits": object{"planType": "pro"}},
	)
	if label != "alice@example.com" || plan != "Pro" {
		t.Fatalf("codexAccountMeta = (%q, %q), want (alice@example.com, Pro)", label, plan)
	}

	label, plan = codexAccountMeta(
		object{"account": object{"email": "bob@example.org", "planType": "prolite"}},
		object{},
	)
	if label != "bob@example.org" || plan != "Pro Lite" {
		t.Fatalf("codexAccountMeta fallback = (%q, %q), want (bob@example.org, Pro Lite)", label, plan)
	}

	cLabel, cPlan := claudeAccountMeta(
		object{"account": object{"email": "carol@example.net", "organization": "Example Org"}},
		object{"subscription_type": "claude_max_20x"},
	)
	if cLabel != "carol@example.net" || cPlan != "Max 20x" {
		t.Fatalf("claudeAccountMeta = (%q, %q), want (carol@example.net, Max 20x)", cLabel, cPlan)
	}

	if got := normalizeUsagePlan("chatgpt_plus"); got != "Plus" {
		t.Fatalf("normalizeUsagePlan(chatgpt_plus) = %q, want Plus", got)
	}
	if got := normalizeUsagePlan("claude_pro"); got != "Pro" {
		t.Fatalf("normalizeUsagePlan(claude_pro) = %q, want Pro", got)
	}
}
