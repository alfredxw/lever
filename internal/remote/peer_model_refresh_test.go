package remote

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"

	"lever/internal/model"
	"lever/internal/provider"
	p "lever/internal/remoteproto"
	"lever/internal/store"
)

func TestPeerModelRefreshFeatureAndFreshnessOrdering(t *testing.T) {
	host, actor, rootDir := setupPeerTestHost(t, p.AccessChat)

	// Confirm FeatureModelRefresh is advertised on NodeDescriptor for Chat controllers.
	cred, err := store.Get[p.Membership](t.Context(), host.App.Store.ReadDB(), "SELECT credential FROM remote_memberships WHERE hub=? AND space=?", actor.scope.HubID, actor.scope.SpaceID)
	if err != nil {
		t.Fatal(err)
	}
	desc, err := host.descriptor(t.Context(), cred)
	if err != nil {
		t.Fatal(err)
	}
	if !desc.Supports(p.FeatureModelRefresh) {
		t.Fatalf("expected descriptor features %v to include %q", desc.Features, p.FeatureModelRefresh)
	}

	// Seed an older but much longer catalog in another cwd, plus a newer smaller catalog.
	// composerMeta must prefer the newer updated_at row rather than ORDER BY length(data) DESC.
	prov, err := store.Get[model.Provider](t.Context(), host.App.Store.ReadDB(), "SELECT data FROM providers WHERE id='codex'")
	if err != nil {
		t.Fatal(err)
	}
	cfgDir := provider.ConfigurationDirectory(prov)
	staleLongCat := model.Catalog{
		Provider: "codex",
		Models: []model.ModelInfo{
			{ID: "stale-old-model-1", Name: "Stale Old Model 1", Default: true},
			{ID: "stale-old-model-2", Name: "Stale Old Model 2"},
			{ID: "stale-old-model-3", Name: "Stale Old Model 3"},
		},
		Commands: []model.NativeCommand{
			{Name: "very-long-command-one", Description: "long description padding to exceed length of newer catalog row"},
			{Name: "very-long-command-two", Description: "more padding so length(data) is strictly bigger than fresh row"},
		},
	}
	freshShortCat := model.Catalog{
		Provider: "codex",
		Models: []model.ModelInfo{
			{ID: "brand-new-model", Name: "Brand New Model", Default: true},
		},
	}
	if err := host.App.Store.Write(t.Context(), func(tx *sql.Tx) error {
		if _, err := tx.Exec(`DELETE FROM provider_catalogs WHERE provider_id='codex'`); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO provider_catalogs(provider_id,config_dir,cwd,data,updated_at) VALUES(?,?,?,?,?)`,
			"codex", cfgDir, filepath.Join(rootDir, "other-repo"), store.JSON(staleLongCat), 1000); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO provider_catalogs(provider_id,config_dir,cwd,data,updated_at) VALUES(?,?,?,?,?)`,
			"codex", cfgDir, rootDir, store.JSON(freshShortCat), 2000); err != nil {
			return err
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	var meta p.ComposerMeta
	raw := callPeer(t, host, actor, http.MethodGet, "/peer/v1/agents/agent-a/composer", nil, http.StatusOK)
	if err := json.Unmarshal(raw, &meta); err != nil {
		t.Fatalf("decode composer meta: %v", err)
	}
	idx := slices.IndexFunc(meta.Providers, func(pc p.ProviderCatalog) bool { return pc.ID == "codex" })
	if idx < 0 {
		t.Fatalf("missing codex provider in %+v", meta.Providers)
	}
	if len(meta.Providers[idx].Models) != 1 || meta.Providers[idx].Models[0].ID != "brand-new-model" {
		t.Fatalf("expected freshest catalog models [brand-new-model], got %+v", meta.Providers[idx].Models)
	}
}

func TestPeerComposerAndAdminModelLiveRefresh(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script fixture requires POSIX sh")
	}
	host, chatActor, _ := setupPeerTestHost(t, p.AccessChat)

	scriptDir := t.TempDir()
	modeFile := filepath.Join(scriptDir, "mode.txt")
	if err := os.WriteFile(modeFile, []byte("v1"), 0o600); err != nil {
		t.Fatal(err)
	}
	fakeClaude := filepath.Join(scriptDir, "fake-claude.sh")
	scriptBody := `#!/bin/sh
if [ "$1" = "--version" ]; then
  echo "2.1.350"
  exit 0
fi
mode=$(cat "` + modeFile + `")
if [ "$mode" = "fail" ]; then
  echo "simulated failure" >&2
  exit 1
fi
while IFS= read -r line; do
  case "$line" in
    *'"type":"control_request"'*)
      id=$(printf '%s\n' "$line" | sed -n 's/.*"request_id":"\([^"]*\)".*/\1/p')
      if [ "$mode" = "v2" ]; then
        printf '{"type":"control_response","response":{"subtype":"success","request_id":"%s","response":{"models":[{"value":"claude-future-2","displayName":"Claude Future 2","supportedEffortLevels":["low","high"]}]}}}\n' "$id"
      else
        printf '{"type":"control_response","response":{"subtype":"success","request_id":"%s","response":{"models":[{"value":"claude-future-1","displayName":"Claude Future 1","supportedEffortLevels":["low","high"]}]}}}\n' "$id"
      fi
      exit 0
      ;;
  esac
done
`
	if err := os.WriteFile(fakeClaude, []byte(scriptBody), 0o700); err != nil {
		t.Fatal(err)
	}

	claudeProv := model.Provider{
		ID:             "claude",
		PluginID:       "lever.claude",
		ContributionID: "claude",
		Type:           "claude",
		Name:           "Claude Code",
		Command:        fakeClaude,
		Enabled:        true,
	}
	if err := host.App.Store.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT OR REPLACE INTO providers(id,data) VALUES(?,?)`, claudeProv.ID, store.JSON(claudeProv))
		return err
	}); err != nil {
		t.Fatal(err)
	}

	// 1. Live single-provider refresh via Chat-scoped composer endpoint discovers v1 model.
	var meta1 p.ComposerMeta
	raw := callPeer(t, host, chatActor, http.MethodGet, "/peer/v1/agents/agent-a/composer?provider=claude&refresh=true", nil, http.StatusOK)
	if err := json.Unmarshal(raw, &meta1); err != nil {
		t.Fatalf("decode meta1: %v", err)
	}
	findModels := func(meta p.ComposerMeta, providerID string) []string {
		for _, pc := range meta.Providers {
			if pc.ID == providerID {
				ids := make([]string, 0, len(pc.Models))
				for _, m := range pc.Models {
					ids = append(ids, m.ID)
				}
				return ids
			}
		}
		return nil
	}
	if ids := findModels(meta1, "claude"); !slices.Contains(ids, "claude-future-1") {
		t.Fatalf("expected claude-future-1 after first refresh, got %v", ids)
	}

	// 2. Provider releases a new model (v2). Regular non-refresh still sees cached v1;
	//    refresh=true discovers and returns v2 immediately!
	if err := os.WriteFile(modeFile, []byte("v2"), 0o600); err != nil {
		t.Fatal(err)
	}
	var cachedMeta p.ComposerMeta
	raw = callPeer(t, host, chatActor, http.MethodGet, "/peer/v1/agents/agent-a/composer", nil, http.StatusOK)
	if err := json.Unmarshal(raw, &cachedMeta); err != nil {
		t.Fatalf("decode cachedMeta: %v", err)
	}
	if ids := findModels(cachedMeta, "claude"); !slices.Contains(ids, "claude-future-1") || slices.Contains(ids, "claude-future-2") {
		t.Fatalf("expected cached composer meta to still hold v1 before refresh, got %v", ids)
	}

	var meta2 p.ComposerMeta
	raw = callPeer(t, host, chatActor, http.MethodGet, "/peer/v1/agents/agent-a/composer?provider=claude&refresh=true", nil, http.StatusOK)
	if err := json.Unmarshal(raw, &meta2); err != nil {
		t.Fatalf("decode meta2: %v", err)
	}
	if ids := findModels(meta2, "claude"); !slices.Contains(ids, "claude-future-2") {
		t.Fatalf("expected claude-future-2 after live refresh, got %v", ids)
	}

	// 3. When single-provider refresh fails, composer?provider=claude&refresh=true returns
	//    a sanitized 502 error instead of silently claiming success with stale models,
	//    while non-refresh composer still serves the preserved v2 cached models.
	if err := os.WriteFile(modeFile, []byte("fail"), 0o600); err != nil {
		t.Fatal(err)
	}
	reqFail := httptest.NewRequest(http.MethodGet, "/peer/v1/agents/agent-a/composer?provider=claude&refresh=true", nil)
	recFail := httptest.NewRecorder()
	host.servePeer(recFail, reqFail, chatActor)
	if recFail.Code != http.StatusBadGateway {
		t.Fatalf("expected 502 on failed single-provider refresh, got %d (%s)", recFail.Code, recFail.Body.String())
	}
	var preserved p.ComposerMeta
	raw = callPeer(t, host, chatActor, http.MethodGet, "/peer/v1/agents/agent-a/composer", nil, http.StatusOK)
	if err := json.Unmarshal(raw, &preserved); err != nil {
		t.Fatalf("decode preserved: %v", err)
	}
	if ids := findModels(preserved, "claude"); !slices.Contains(ids, "claude-future-2") {
		t.Fatalf("expected preserved v2 models after failed refresh, got %v", ids)
	}

	// 4. All-provider refresh (no provider query param) returns HTTP 200 with ProviderErrors populated.
	var metaAll p.ComposerMeta
	raw = callPeer(t, host, chatActor, http.MethodGet, "/peer/v1/agents/agent-a/composer?refresh=true", nil, http.StatusOK)
	if err := json.Unmarshal(raw, &metaAll); err != nil {
		t.Fatalf("decode metaAll: %v", err)
	}
	if metaAll.ProviderErrors["claude"] == "" {
		t.Fatalf("expected ProviderErrors[claude] to be populated on all-provider refresh failure, got %+v", metaAll.ProviderErrors)
	}

	// 5. Admin /providers/{id}/models?refresh=true also performs live refresh.
	if err := os.WriteFile(modeFile, []byte("v2"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := host.App.Store.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE remote_access SET level=? WHERE hub=? AND space=?`, p.AccessAdmin, chatActor.scope.HubID, chatActor.scope.SpaceID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	var adminModels []model.ModelInfo
	raw = callPeer(t, host, chatActor, http.MethodGet, "/peer/v1/providers/claude/models?refresh=true", nil, http.StatusOK)
	if err := json.Unmarshal(raw, &adminModels); err != nil {
		t.Fatalf("decode adminModels: %v", err)
	}
	if !slices.ContainsFunc(adminModels, func(m model.ModelInfo) bool { return m.ID == "claude-future-2" }) {
		t.Fatalf("expected claude-future-2 in admin models refresh, got %+v", adminModels)
	}
}

func TestPeerComposerBackgroundWarmOnStaleCatalog(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script fixture requires POSIX sh")
	}
	host, chatActor, rootDir := setupPeerTestHost(t, p.AccessChat)

	scriptDir := t.TempDir()
	fakeClaude := filepath.Join(scriptDir, "fake-claude.sh")
	scriptBody := `#!/bin/sh
if [ "$1" = "--version" ]; then
  echo "2.1.350"
  exit 0
fi
while IFS= read -r line; do
  case "$line" in
    *'"type":"control_request"'*)
      id=$(printf '%s\n' "$line" | sed -n 's/.*"request_id":"\([^"]*\)".*/\1/p')
      printf '{"type":"control_response","response":{"subtype":"success","request_id":"%s","response":{"models":[{"value":"claude-auto-warmed","displayName":"Claude Auto Warmed","supportedEffortLevels":["low","high"]}]}}}\n' "$id"
      exit 0
      ;;
  esac
done
`
	if err := os.WriteFile(fakeClaude, []byte(scriptBody), 0o700); err != nil {
		t.Fatal(err)
	}

	claudeProv := model.Provider{
		ID:             "claude",
		PluginID:       "lever.claude",
		ContributionID: "claude",
		Type:           "claude",
		Name:           "Claude Code",
		Command:        fakeClaude,
		Enabled:        true,
	}
	staleCat := model.Catalog{
		Provider: "claude",
		Models:   []model.ModelInfo{{ID: "claude-stale-cached", Name: "Claude Stale Cached", Default: true}},
	}
	if err := host.App.Store.Write(t.Context(), func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT OR REPLACE INTO providers(id,data) VALUES(?,?)`, claudeProv.ID, store.JSON(claudeProv)); err != nil {
			return err
		}
		_, err := tx.Exec(`INSERT OR REPLACE INTO provider_catalogs(provider_id,config_dir,cwd,data,updated_at) VALUES(?,?,?,?,?)`,
			claudeProv.ID, provider.ConfigurationDirectory(claudeProv), rootDir, store.JSON(staleCat), 1000)
		return err
	}); err != nil {
		t.Fatal(err)
	}

	findModels := func(meta p.ComposerMeta, providerID string) []string {
		for _, pc := range meta.Providers {
			if pc.ID == providerID {
				ids := make([]string, 0, len(pc.Models))
				for _, m := range pc.Models {
					ids = append(ids, m.ID)
				}
				return ids
			}
		}
		return nil
	}

	// Simulate an older mobile app calling plain GET /composer (without refresh=true).
	// First call returns cached models immediately while kicking off background refresh.
	var first p.ComposerMeta
	raw := callPeer(t, host, chatActor, http.MethodGet, "/peer/v1/agents/agent-a/composer", nil, http.StatusOK)
	if err := json.Unmarshal(raw, &first); err != nil {
		t.Fatalf("decode first: %v", err)
	}
	if ids := findModels(first, "claude"); !slices.Contains(ids, "claude-stale-cached") {
		t.Fatalf("expected initial cached model on first non-blocking read, got %v", ids)
	}

	// Subsequent plain GET /composer calls automatically receive the background-refreshed model.
	deadline := time.Now().Add(5 * time.Second)
	for {
		var next p.ComposerMeta
		raw := callPeer(t, host, chatActor, http.MethodGet, "/peer/v1/agents/agent-a/composer", nil, http.StatusOK)
		if err := json.Unmarshal(raw, &next); err != nil {
			t.Fatalf("decode next: %v", err)
		}
		if ids := findModels(next, "claude"); slices.Contains(ids, "claude-auto-warmed") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("background stale-while-revalidate did not publish claude-auto-warmed; got %+v", findModels(next, "claude"))
		}
		time.Sleep(20 * time.Millisecond)
	}
}
