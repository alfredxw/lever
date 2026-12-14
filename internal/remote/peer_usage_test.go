package remote

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"lever/internal/model"
	p "lever/internal/remoteproto"
	"lever/internal/store"
)

func TestDeduplicateUsageSources(t *testing.T) {
	items := []model.ProviderInfo{
		{
			Provider:     model.Provider{ID: "claude", Name: "Claude", Type: "claude", Enabled: true},
			Available:    true,
			Installed:    true,
			ReportsUsage: true,
			Path:         "/usr/local/bin/claude",
			ConfigPath:   "/opt/example/.claude",
		},
		{
			Provider:     model.Provider{ID: "claude-work", Name: "Claude Work", Type: "claude", Enabled: true},
			Available:    true,
			Installed:    true,
			ReportsUsage: true,
			Path:         "/usr/local/bin/claude",
			ConfigPath:   "/opt/example/.claude",
		},
		{
			Provider:     model.Provider{ID: "codex", Name: "Codex", Type: "codex", Enabled: true},
			Available:    true,
			Installed:    true,
			ReportsUsage: true,
			Path:         "/usr/local/bin/codex",
			ConfigPath:   "/opt/example/.codex",
		},
		{
			Provider:     model.Provider{ID: "pi", Name: "Pi", Type: "pi", Enabled: true},
			Available:    true,
			Installed:    true,
			ReportsUsage: false,
		},
		{
			Provider:     model.Provider{ID: "claude-disabled", Name: "Claude Off", Type: "claude", Enabled: false},
			Available:    false,
			Installed:    true,
			ReportsUsage: true,
			Path:         "/usr/local/bin/claude",
		},
	}

	got := deduplicateUsageSources(items)
	if len(got) != 2 {
		t.Fatalf("deduplicateUsageSources len = %d, want 2: %+v", len(got), got)
	}
	if got[0].primary.ID != "claude" || !slices.Equal(got[0].providerIDs, []string{"claude", "claude-work"}) {
		t.Fatalf("unexpected claude group: %+v", got[0])
	}
	if got[1].primary.ID != "codex" || !slices.Equal(got[1].providerIDs, []string{"codex"}) {
		t.Fatalf("unexpected codex group: %+v", got[1])
	}
}

func TestPeerUsageOverviewRoute(t *testing.T) {
	// Verify AccessChat is sufficient (does not require AccessAdmin) and FeatureUsage is advertised.
	host, actor, _ := setupPeerTestHost(t, p.AccessChat)

	// Confirm FeatureUsage is included in NodeDescriptor.
	cred, err := store.Get[p.Membership](t.Context(), host.App.Store.ReadDB(), "SELECT credential FROM remote_memberships WHERE hub=? AND space=?", actor.scope.HubID, actor.scope.SpaceID)
	if err != nil {
		t.Fatal(err)
	}
	desc, err := host.descriptor(t.Context(), cred)
	if err != nil {
		t.Fatal(err)
	}
	if !desc.Supports(p.FeatureUsage) {
		t.Fatalf("expected descriptor features %v to include %q", desc.Features, p.FeatureUsage)
	}

	// Seed a cached provider_usage record for codex so even without a real CLI binary, we exercise the route cleanly.
	now := time.Now().UTC()
	futureReset := now.Add(2 * time.Hour).Format(time.RFC3339)
	if err := host.App.Store.Write(t.Context(), func(tx *sql.Tx) error {
		payload := map[string]any{
			"windows": []model.UsageWindow{
				{ID: "primary", Minutes: 300, UsedPercent: 32, ResetsAt: futureReset},
			},
			"sampledAt": now.Format(time.RFC3339),
		}
		_, err := tx.Exec("INSERT OR REPLACE INTO provider_usage(provider_id,config_dir,data) VALUES(?,?,?)", "codex", "", store.JSON(payload))
		return err
	}); err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodGet, "/peer/v1/usage/overview?tz=UTC", nil)
	rec := httptest.NewRecorder()
	host.servePeer(rec, req, actor)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /peer/v1/usage/overview status = %d, body = %s", rec.Code, rec.Body.String())
	}

	var out PeerUsageOverview
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode usage overview: %v (body=%s)", err, rec.Body.String())
	}
	if out.Subscriptions == nil {
		t.Fatal("expected non-nil subscriptions slice")
	}
	if out.FetchedAt == "" {
		t.Fatal("expected non-empty fetchedAt")
	}
	if out.Local == nil {
		t.Fatal("expected non-nil local quick summary")
	}

	// Verify provider-usage events are visible on chat-less peer streams (AccessChat)
	// and filtered out on chat-scoped streams.
	ev := model.Event{Type: "provider-usage"}
	visible, err := host.peerEventVisible(t.Context(), actor.scope, false, "", &ev)
	if err != nil || !visible || ev.NodeID != host.App.Store.DeviceID {
		t.Fatalf("expected chat-less provider-usage event to be visible with nodeId, got visible=%t nodeId=%q err=%v", visible, ev.NodeID, err)
	}
	chatScopedEv := model.Event{Type: "provider-usage"}
	visibleScoped, err := host.peerEventVisible(t.Context(), actor.scope, false, "chat-1", &chatScopedEv)
	if err != nil || visibleScoped {
		t.Fatalf("expected chat-scoped stream to skip provider-usage, got visible=%t err=%v", visibleScoped, err)
	}
}
