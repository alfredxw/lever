package httpapi_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"lever/internal/model"
)

func TestTextGeneratorsCRUDAndSecretIsolation(t *testing.T) {
	var modelsHits atomic.Int32
	var lastAuth atomic.Value
	lastAuth.Store("")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lastAuth.Store(r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/models":
			modelsHits.Add(1)
			_, _ = w.Write([]byte(`{"data":[{"id":"fast-mini","name":"Fast Mini"}]}`))
		case "/v1/chat/completions":
			_, _ = w.Write([]byte(`{"choices":[{"finish_reason":"stop","message":{"content":"OK"}}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	altSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if auth := r.Header.Get("Authorization"); auth != "" {
			t.Errorf("saved key leaked to changed base URL: %q", auth)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"finish_reason":"stop","message":{"content":"OK"}}]}`))
	}))
	defer altSrv.Close()

	f := newFixture(t)

	// Empty initially.
	var list []model.TextGenerator
	f.request("GET", "/text-generators", nil, 200, &list)
	if len(list) != 0 {
		t.Fatalf("expected empty list, got %+v", list)
	}

	// Draft model listing works BEFORE saving any generator and does not persist anything.
	const secret = "sk-top-secret-lever-42"
	var draftModels []model.TextGeneratorModel
	f.request("POST", "/text-generators/models", model.TextGeneratorModelsInput{
		Config: &model.TextGeneratorInput{
			Name:     "Draft",
			Protocol: "openai_compatible",
			BaseURL:  srv.URL + "/v1/",
			APIKey:   secret,
			Enabled:  true,
		},
	}, 200, &draftModels)
	if len(draftModels) != 1 || draftModels[0].ID != "fast-mini" || lastAuth.Load() != "Bearer "+secret {
		t.Fatalf("unexpected draft models=%+v auth=%q", draftModels, lastAuth.Load())
	}
	f.request("GET", "/text-generators", nil, 200, &list)
	if len(list) != 0 {
		t.Fatalf("draft model listing persisted a generator: %+v", list)
	}
	modelsHits.Store(0)

	// Create generator with API key.
	var created model.TextGenerator
	f.request("POST", "/text-generators", model.TextGeneratorInput{
		Name:         "OpenRouter",
		Preset:       "openrouter",
		Protocol:     "openai_compatible",
		BaseURL:      srv.URL + "/v1/",
		APIKey:       secret,
		DefaultModel: "fast-mini",
		Enabled:      true,
	}, 200, &created)
	if created.ID != "openrouter" || !created.HasAPIKey || created.BaseURL != srv.URL+"/v1" {
		t.Fatalf("unexpected created generator: %+v", created)
	}

	// Secret must live in encrypted 0600 vault and NEVER in SQLite or plaintext on disk.
	secretPath := filepath.Join(f.a.Store.Dir, "secrets", "textgen.vault")
	info, err := os.Stat(secretPath)
	if err != nil {
		t.Fatalf("missing secret vault: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0600 {
		t.Fatalf("secret vault perm = %o, want 0600", perm)
	}
	vaultBytes, err := os.ReadFile(secretPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(vaultBytes), secret) {
		t.Fatalf("plaintext API key leaked into encrypted vault file")
	}
	var rawRow string
	if err := f.a.Store.ReadDB().QueryRow("SELECT data FROM text_generators WHERE id=?", created.ID).Scan(&rawRow); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(rawRow, secret) {
		t.Fatalf("secret leaked into SQLite row: %s", rawRow)
	}

	// Models endpoint caches until refresh=true.
	var models []model.TextGeneratorModel
	f.request("GET", "/text-generators/"+created.ID+"/models", nil, 200, &models)
	f.request("GET", "/text-generators/"+created.ID+"/models", nil, 200, &models)
	if len(models) != 1 || modelsHits.Load() != 1 {
		t.Fatalf("expected 1 cached hit, got len=%d hits=%d", len(models), modelsHits.Load())
	}
	f.request("GET", "/text-generators/"+created.ID+"/models?refresh=true", nil, 200, &models)
	if modelsHits.Load() != 2 {
		t.Fatalf("expected refresh hit, got %d", modelsHits.Load())
	}

	// Test saved generator persists probe and uses saved key.
	var testRes model.TextGeneratorTestResult
	f.request("POST", "/text-generators/test", model.TextGeneratorTestInput{ID: created.ID}, 200, &testRes)
	if !testRes.Probe.OK || testRes.Probe.LatencyMs < 1 || testRes.Generator == nil || !testRes.Generator.Probe.OK {
		t.Fatalf("unexpected test result: %+v", testRes)
	}
	if lastAuth.Load() != "Bearer "+secret {
		t.Fatalf("expected saved key on test, got %q", lastAuth.Load())
	}

	// Testing unsaved config with a DIFFERENT BaseURL refuses to carry over saved key.
	f.request("POST", "/text-generators/test", model.TextGeneratorTestInput{
		ID: created.ID,
		Config: &model.TextGeneratorInput{
			Name:         "OpenRouter",
			Protocol:     "openai_compatible",
			BaseURL:      altSrv.URL + "/v1",
			DefaultModel: "fast-mini",
			Enabled:      true,
		},
	}, 400, nil)

	// Listing models with a DIFFERENT BaseURL also refuses to carry over saved key.
	f.request("POST", "/text-generators/models", model.TextGeneratorModelsInput{
		ID: created.ID,
		Config: &model.TextGeneratorInput{
			Name:     "OpenRouter",
			Protocol: "openai_compatible",
			BaseURL:  altSrv.URL + "/v1",
			Enabled:  true,
		},
	}, 400, nil)

	// Listing models via POST with saved ID uses the cached list until refresh=true.
	hitsBeforePost := modelsHits.Load()
	f.request("POST", "/text-generators/models", model.TextGeneratorModelsInput{
		ID: created.ID,
	}, 200, &models)
	if modelsHits.Load() != hitsBeforePost || len(models) != 1 {
		t.Fatalf("expected cached hit on POST /models, hits %d->%d models=%+v", hitsBeforePost, modelsHits.Load(), models)
	}
	f.request("POST", "/text-generators/models", model.TextGeneratorModelsInput{
		ID:      created.ID,
		Refresh: true,
	}, 200, &models)
	if modelsHits.Load() != hitsBeforePost+1 {
		t.Fatalf("expected refresh hit on POST /models, hits %d->%d", hitsBeforePost, modelsHits.Load())
	}

	// Activate in settings.
	var settings model.TextGenerationSettings
	f.request("PUT", "/settings/text-generation", model.TextGenerationSettings{
		Default: model.TextModelRoute{Mode: "generator", GeneratorID: created.ID, Model: "fast-mini"},
		Title:   &model.TextModelRoute{Mode: "generator", GeneratorID: created.ID, Model: "fast-mini"},
	}, 200, &settings)
	if settings.Default.Mode != "generator" || settings.Title == nil || settings.NativeTitlePriority != "generator_first" {
		t.Fatalf("unexpected settings: %+v", settings)
	}

	// Disabling automatically resets referenced routes back to auto / inherit.
	var disabled model.TextGenerator
	f.request("PATCH", "/text-generators/"+created.ID+"/enabled", map[string]bool{"enabled": false}, 200, &disabled)
	if disabled.Enabled {
		t.Fatalf("expected disabled generator")
	}
	settings = model.TextGenerationSettings{}
	f.request("GET", "/settings/text-generation", nil, 200, &settings)
	if settings.Default.Mode != "auto" || settings.Default.GeneratorID != "" || settings.Title != nil {
		t.Fatalf("expected routes reset after disable, got %+v", settings)
	}

	// Saving with a changed BaseURL without a new API key drops the old key.
	var moved model.TextGenerator
	f.request("PUT", "/text-generators/"+created.ID, model.TextGeneratorInput{
		Name:         "Moved",
		Preset:       "custom",
		Protocol:     "openai_compatible",
		BaseURL:      altSrv.URL + "/v1",
		DefaultModel: "fast-mini",
		Enabled:      true,
	}, 200, &moved)
	if moved.HasAPIKey {
		t.Fatalf("expected old key to be dropped when BaseURL changed")
	}
	if _, err := os.Stat(secretPath); !os.IsNotExist(err) {
		t.Fatalf("expected old secret file removed, err=%v", err)
	}

	// Re-bind and delete removes generator and resets routes.
	f.request("PUT", "/settings/text-generation", model.TextGenerationSettings{
		Default: model.TextModelRoute{Mode: "generator", GeneratorID: created.ID, Model: "fast-mini"},
	}, 200, &settings)
	f.request("DELETE", "/text-generators/"+created.ID, nil, 200, nil)
	settings = model.TextGenerationSettings{}
	f.request("GET", "/settings/text-generation", nil, 200, &settings)
	if settings.Default.Mode != "auto" || settings.Default.GeneratorID != "" {
		t.Fatalf("expected auto after delete, got %+v", settings)
	}
}

func TestTextGeneratorConversationTitlesAcrossRuntimes(t *testing.T) {
	var failAPI atomic.Bool
	var apiHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		apiHits.Add(1)
		if failAPI.Load() {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":{"message":"ollama down"}}`))
			return
		}
		var body struct {
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		userText := ""
		for _, m := range body.Messages {
			if m.Role == "user" {
				userText = m.Content
			}
		}
		w.Header().Set("Content-Type", "application/json")
		reply, _ := json.Marshal(map[string]string{"title": "TG:" + strings.TrimSpace(userText)})
		resp, _ := json.Marshal(map[string]any{
			"choices": []map[string]any{
				{"finish_reason": "stop", "message": map[string]string{"content": string(reply)}},
			},
		})
		_, _ = w.Write(resp)
	}))
	defer srv.Close()

	f := newFixture(t).withLocalProviders()
	var gen model.TextGenerator
	f.request("POST", "/text-generators", model.TextGeneratorInput{
		Name:         "FastLocal",
		Preset:       "ollama",
		Protocol:     "openai_compatible",
		BaseURL:      srv.URL + "/v1",
		DefaultModel: "qwen2.5:7b",
		Enabled:      true,
	}, 200, &gen)

	f.request("PUT", "/settings/text-generation", model.TextGenerationSettings{
		Default:             model.TextModelRoute{Mode: "generator", GeneratorID: gen.ID, Model: "qwen2.5:7b"},
		NativeTitlePriority: "generator_first",
		FallbackToRuntime:   false,
	}, 200, nil)

	// 1. Codex uses HTTP TextGenerator without spawning CLI title process.
	codexChat := f.chat(f.agent("codex"))
	f.wait(f.send(codexChat.ID, "main", "", "Title fixture: 原生Codex").ID, "completed")
	waitForTitle(t, func() bool {
		var view model.ChatView
		f.request("GET", "/chats/"+codexChat.ID, nil, 200, &view)
		return view.Chat.Title == "TG:Title fixture: 原生Codex"
	})
	if _, err := os.Stat(filepath.Join(f.root, "title-requested")); !os.IsNotExist(err) {
		t.Fatalf("expected Codex CLI title process NOT to be spawned when TextGenerator is active")
	}

	// 2. Pi (previously had no auto-title at all) now gets fast automatic titles for chat and topic!
	piChat := f.chat(f.agent("pi"))
	f.wait(f.send(piChat.ID, "main", "", "Pi 首个问题").ID, "completed")
	waitForTitle(t, func() bool {
		var view model.ChatView
		f.request("GET", "/chats/"+piChat.ID, nil, 200, &view)
		return view.Chat.Title == "TG:Pi 首个问题"
	})
	piTopic := f.wait(f.send(piChat.ID, "topic", "", "Pi 子话题").ID, "completed")
	waitForTitle(t, func() bool {
		var view model.SessionView
		f.request("GET", "/sessions/"+piTopic.SessionID, nil, 200, &view)
		return view.Session.Title == "TG:Pi 子话题"
	})

	// 3. Antigravity: generator_first prefers TextGenerator over native ACP title push.
	agyAgent := f.acpAgent(model.Provider{ID: "antigravity", Name: "Antigravity"})
	agyChat := f.chat(agyAgent)
	f.wait(f.send(agyChat.ID, "main", "", "Title fixture: AGY原生").ID, "completed")
	waitForTitle(t, func() bool {
		var view model.ChatView
		f.request("GET", "/chats/"+agyChat.ID, nil, 200, &view)
		return view.Chat.Title == "TG:Title fixture: AGY原生"
	})

	// 4. Antigravity: native_first uses zero-cost native title push without calling TextGenerator.
	f.request("PUT", "/settings/text-generation", model.TextGenerationSettings{
		Default:             model.TextModelRoute{Mode: "generator", GeneratorID: gen.ID, Model: "qwen2.5:7b"},
		NativeTitlePriority: "native_first",
		FallbackToRuntime:   false,
	}, 200, nil)
	hitsBefore := apiHits.Load()
	agyNativeChat := f.chat(agyAgent)
	f.wait(f.send(agyNativeChat.ID, "main", "", "Title fixture: 免费原生标题").ID, "completed")
	waitForTitle(t, func() bool {
		var view model.ChatView
		f.request("GET", "/chats/"+agyNativeChat.ID, nil, 200, &view)
		return view.Chat.Title == "免费原生标题"
	})
	if apiHits.Load() != hitsBefore {
		t.Fatalf("native_first called TextGenerator unexpectedly (%d -> %d)", hitsBefore, apiHits.Load())
	}

	// 5. Failure with FallbackToRuntime=false keeps placeholder and records probe error (no CLI spawn).
	failAPI.Store(true)
	f.request("PUT", "/settings/text-generation", model.TextGenerationSettings{
		Default:             model.TextModelRoute{Mode: "generator", GeneratorID: gen.ID, Model: "qwen2.5:7b"},
		NativeTitlePriority: "generator_first",
		FallbackToRuntime:   false,
	}, 200, nil)
	codexFailChat := f.chat(f.agent("codex"))
	failRun := f.wait(f.send(codexFailChat.ID, "main", "", "Title fixture: 失败不回退").ID, "completed")
	waitForTitle(t, func() bool {
		var gens []model.TextGenerator
		f.request("GET", "/text-generators", nil, 200, &gens)
		return len(gens) == 1 && gens[0].Probe != nil && !gens[0].Probe.OK
	})
	var failView model.ChatView
	f.request("GET", "/chats/"+codexFailChat.ID, nil, 200, &failView)
	if failView.Chat.Title != failRun.Input {
		t.Fatalf("expected placeholder title on failure without fallback, got %q", failView.Chat.Title)
	}
	if _, err := os.Stat(filepath.Join(f.root, "title-requested")); !os.IsNotExist(err) {
		t.Fatalf("expected no CLI fallback when FallbackToRuntime=false")
	}

	// 6. Failure with FallbackToRuntime=true falls back to runtime CLI title.
	f.request("PUT", "/settings/text-generation", model.TextGenerationSettings{
		Default:             model.TextModelRoute{Mode: "generator", GeneratorID: gen.ID, Model: "qwen2.5:7b"},
		NativeTitlePriority: "generator_first",
		FallbackToRuntime:   true,
	}, 200, nil)
	codexFallbackChat := f.chat(f.agent("codex"))
	f.wait(f.send(codexFallbackChat.ID, "main", "", "Title fixture: 失败回退成功").ID, "completed")
	waitForTitle(t, func() bool {
		var view model.ChatView
		f.request("GET", "/chats/"+codexFallbackChat.ID, nil, 200, &view)
		return view.Chat.Title == "失败回退成功"
	})

	// 7. Mode "off" suppresses automatic native titles as well.
	f.request("PUT", "/settings/text-generation", model.TextGenerationSettings{
		Default: model.TextModelRoute{Mode: "off"},
	}, 200, nil)
	agyOffChat := f.chat(agyAgent)
	offRun := f.wait(f.send(agyOffChat.ID, "main", "", "Title fixture: 已关闭标题").ID, "completed")
	var offView model.ChatView
	f.request("GET", "/chats/"+agyOffChat.ID, nil, 200, &offView)
	if offView.Chat.Title != offRun.Input {
		t.Fatalf("mode=off overwrote title: got %q, want %q", offView.Chat.Title, offRun.Input)
	}
}
