package httpapi_test

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"lever/internal/model"
)

func TestPluginSourcesGitMonorepoScanAndInstall(t *testing.T) {
	t.Setenv("LEVER_PLUGIN_MARKET_URL", "off")
	f := newFixture(t)
	repo := newPluginRepository(t)

	alphaManifest := model.PluginManifest{
		ManifestVersion: 1,
		ID:              "team.alpha",
		Name:            "Team Alpha",
		Version:         "1.0.0",
		Description:     "First monorepo plugin",
		Contributes: model.PluginContributions{
			Providers: []model.ProviderContribution{{
				ID:      "alpha",
				Name:    "Alpha Runtime",
				Driver:  "acp",
				Command: "bin/alpha",
			}},
		},
	}
	betaManifest := model.PluginManifest{
		ManifestVersion: 1,
		ID:              "team.beta",
		Name:            "Team Beta",
		Version:         "0.2.0",
		Description:     "Second monorepo plugin",
		Contributes: model.PluginContributions{
			TaskSources: []model.TaskSourceContribution{{
				ID:      "beta-tasks",
				Name:    "Beta Tasks",
				Driver:  "task-stdio-v1",
				Command: "bin/beta",
			}},
		},
	}
	writeJSON := func(path string, v any) {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		repo.write(path, string(b), 0600)
	}
	writeJSON("alpha/lever-plugin.json", alphaManifest)
	repo.write("alpha/bin/alpha", "#!/bin/sh\necho ok\n", 0700)
	repo.write("alpha/README.md", "# Alpha\n\nAlpha automates team workflows.\n", 0600)
	writeJSON("beta/lever-plugin.json", betaManifest)
	repo.write("beta/bin/beta", "#!/bin/sh\necho ok\n", 0700)
	repo.commit("initial monorepo")

	var added model.PluginSource
	f.request("POST", "/plugin-sources", map[string]any{
		"spec": pluginRepoURL,
		"name": "Team Monorepo",
	}, 200, &added)
	if added.Kind != "git" || added.PluginCount != 2 || added.AuthMode != "git" {
		t.Fatalf("unexpected added git source: %+v", added)
	}

	// Duplicate source is rejected.
	f.request("POST", "/plugin-sources", map[string]any{
		"spec": pluginRepoURL,
	}, 409, nil)

	var market model.PluginMarketCatalog
	f.request("GET", "/plugin-market", nil, 200, &market)
	var alphaItem, betaItem *model.PluginCatalogItem
	for i := range market.Items {
		it := &market.Items[i]
		if it.SourceID != added.ID {
			continue
		}
		switch it.ID {
		case "team.alpha":
			alphaItem = it
		case "team.beta":
			betaItem = it
		}
	}
	if alphaItem == nil || betaItem == nil {
		t.Fatalf("expected alpha and beta in market items, got %+v", market.Items)
	}
	if alphaItem.Path != "alpha" || alphaItem.Tree == "" || !strings.Contains(alphaItem.ReadmeSummary, "Alpha automates") {
		t.Fatalf("unexpected alpha catalog item: %+v", alphaItem)
	}

	// Install alpha directly using catalog coordinates through Lever's standard preview+apply gate.
	pv := f.previewPackage(model.Plugin{}, map[string]any{
		"url":  alphaItem.RepoURL,
		"path": alphaItem.Path,
		"ref":  alphaItem.Ref,
	})
	installed := f.applyPackage(pv, 200)
	if installed.Manifest.ID != "team.alpha" || installed.Current == nil || installed.Current.Tree != alphaItem.Tree {
		t.Fatalf("installed alpha mismatch: %+v", installed)
	}

	// Modify only beta and refresh source: beta's tree changes, alpha's tree stays identical.
	betaManifest.Version = "0.3.0"
	writeJSON("beta/lever-plugin.json", betaManifest)
	repo.commit("bump beta only")

	var refreshed model.PluginSource
	f.request("POST", "/plugin-sources/"+added.ID+"/refresh", nil, 200, &refreshed)
	if refreshed.LastError != "" || refreshed.PluginCount != 2 {
		t.Fatalf("unexpected refresh result: %+v", refreshed)
	}

	var marketAfter model.PluginMarketCatalog
	f.request("GET", "/plugin-market", nil, 200, &marketAfter)
	for _, it := range marketAfter.Items {
		if it.SourceID != added.ID {
			continue
		}
		if it.ID == "team.alpha" && it.Tree != alphaItem.Tree {
			t.Fatalf("alpha subtree changed unexpectedly: %s vs %s", it.Tree, alphaItem.Tree)
		}
		if it.ID == "team.beta" && (it.Tree == betaItem.Tree || it.Version != "0.3.0") {
			t.Fatalf("expected beta update after refresh, got %+v", it)
		}
	}

	// Built-in sources cannot be deleted; custom sources can.
	f.request("DELETE", "/plugin-sources/official", nil, 409, nil)
	f.request("DELETE", "/plugin-sources/"+added.ID, nil, 200, nil)
}

func TestPluginSourcesSignedHTTPSAndGitHubRateLimit(t *testing.T) {
	t.Setenv("LEVER_PLUGIN_MARKET_URL", "off")
	f := newFixture(t)

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pubKeyStr := "ed25519:" + base64.StdEncoding.EncodeToString(pub)

	payloadJSON := `{"schemaVersion":1,"name":"Private Signed Index","plugins":[{"id":"org.signed-view","name":"Signed View","version":"1.2.0","description":"Signed intranet plugin","capabilities":["views"],"repoUrl":"https://git.example.test/org/signed-view.git","ref":"main"}]}`
	sig := ed25519.Sign(priv, []byte(payloadJSON))
	validEnvelope, _ := json.Marshal(map[string]string{
		"payload":   payloadJSON,
		"signature": "ed25519:" + base64.StdEncoding.EncodeToString(sig),
	})

	var mode atomic.Int32 // 0 = valid, 1 = tampered signature, 2 = 500 error
	const wantToken = "private-readonly-token-xyz"
	httpsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+wantToken {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		switch mode.Load() {
		case 1:
			_, _ = w.Write([]byte(`{"payload":"{\"schemaVersion\":1,\"plugins\":[]}","signature":"ed25519:` + base64.StdEncoding.EncodeToString(sig) + `"}`))
		case 2:
			http.Error(w, "upstream down", http.StatusInternalServerError)
		default:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(validEnvelope)
		}
	}))
	defer httpsSrv.Close()

	indexURL := httpsSrv.URL + "/index.json"

	// Without token -> rejected.
	f.request("POST", "/plugin-sources", map[string]any{
		"spec":      indexURL,
		"publicKey": pubKeyStr,
	}, 400, nil)

	// With token + valid Ed25519 key -> verified and cached.
	var added model.PluginSource
	f.request("POST", "/plugin-sources", map[string]any{
		"spec":      indexURL,
		"token":     wantToken,
		"publicKey": pubKeyStr,
	}, 200, &added)
	if added.SignedState != "verified" || !added.HasToken || added.Name != "Private Signed Index" || added.PluginCount != 1 {
		t.Fatalf("unexpected signed source: %+v", added)
	}

	// Token must never leak in API responses.
	var market model.PluginMarketCatalog
	f.request("GET", "/plugin-market", nil, 200, &market)
	rawMarket, _ := json.Marshal(market)
	if strings.Contains(string(rawMarket), wantToken) {
		t.Fatal("write-only source token leaked in plugin-market response")
	}

	// Tampered signature must fail verification and preserve previously cached items.
	mode.Store(1)
	var afterTamper model.PluginSource
	f.request("POST", "/plugin-sources/"+added.ID+"/refresh", nil, 200, &afterTamper)
	if afterTamper.SignedState != "invalid" || afterTamper.ErrorKind != "invalid" || afterTamper.LastError == "" {
		t.Fatalf("expected signature verification failure, got %+v", afterTamper)
	}
	var cachedAfterFail model.PluginMarketCatalog
	f.request("GET", "/plugin-market", nil, 200, &cachedAfterFail)
	foundCached := false
	for _, it := range cachedAfterFail.Items {
		if it.SourceID == added.ID && it.ID == "org.signed-view" && it.Trust == "verified" {
			foundCached = true
		}
	}
	if !foundCached {
		t.Fatalf("expected previously verified cached item to remain after failed refresh: %+v", cachedAfterFail.Items)
	}

	// GitHub topic discovery: rate-limit without token -> recovers once token is configured.
	const ghToken = "gh-readonly-test-token"
	ghSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/search/repositories") {
			if r.Header.Get("Authorization") != "Bearer "+ghToken {
				w.Header().Set("X-RateLimit-Remaining", "0")
				http.Error(w, `{"message":"API rate limit exceeded"}`, http.StatusForbidden)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"items":[{"full_name":"acme/lever-hello","html_url":"https://github.com/acme/lever-hello","description":"Community hello plugin","stargazers_count":42,"default_branch":"main","pushed_at":"2026-12-20T00:00:00Z","owner":{"login":"acme"}}]}`))
			return
		}
		if r.URL.Path == "/acme/lever-hello/main/lever-plugin.json" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"manifestVersion":1,"id":"acme.hello","name":"Acme Hello","version":"0.1.0","contributes":{"providers":[{"id":"hello","name":"Hello","driver":"acp","command":"hello-acp"}]}}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer ghSrv.Close()
	t.Setenv("LEVER_GITHUB_API_URL", ghSrv.URL)
	t.Setenv("LEVER_GITHUB_RAW_URL", ghSrv.URL)
	t.Setenv("GITHUB_TOKEN", "")
	t.Setenv("GH_TOKEN", "")

	var limited model.PluginSource
	f.request("POST", "/plugin-sources/github-topic/refresh", nil, 200, &limited)
	if limited.ErrorKind != "rate_limit" || limited.LastError == "" {
		t.Fatalf("expected rate_limit error, got %+v", limited)
	}

	var recovered model.PluginSource
	f.request("PUT", "/plugin-sources/github-topic", map[string]any{
		"token": ghToken,
	}, 200, &recovered)
	if recovered.LastError != "" || !recovered.HasToken || recovered.PluginCount != 1 {
		t.Fatalf("expected GitHub topic source to recover after setting token, got %+v", recovered)
	}

	var ghMarket model.PluginMarketCatalog
	f.request("GET", "/plugin-market", nil, 200, &ghMarket)
	foundGH := false
	for _, it := range ghMarket.Items {
		if it.SourceID == "github-topic" && it.ID == "acme.hello" && it.Trust == "community" && it.Stars != nil && *it.Stars == 42 {
			foundGH = true
		}
	}
	if !foundGH {
		t.Fatalf("expected community discovered plugin in market, got %+v", ghMarket.Items)
	}

	// Market settings update persists cleanly.
	var savedSettings model.PluginMarketSettings
	f.request("PUT", "/plugin-market-settings", map[string]any{
		"chinaMirror":  true,
		"syncInterval": "1h",
	}, 200, &savedSettings)
	if !savedSettings.ChinaMirror || savedSettings.SyncInterval != "1h" {
		t.Fatalf("unexpected saved market settings: %+v", savedSettings)
	}
}
