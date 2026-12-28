package httpapi_test

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"lever/internal/model"
	"lever/internal/store"
)

func TestSessionRecapEnsureCacheAndDismiss(t *testing.T) {
	f := newFixture(t)
	agent := f.agent("codex")
	chat := f.chat(agent)
	sessID := "sess-recap-1"
	oldTime := time.Now().Add(-15 * time.Minute).UTC().Format(time.RFC3339Nano)

	if err := f.a.Store.Write(t.Context(), func(tx *sql.Tx) error {
		sess := model.Session{ID: sessID, ChatID: chat.ID, AgentID: agent.ID, Kind: "topic", CreatedAt: oldTime}
		if _, err := tx.Exec(`INSERT INTO sessions(id,chat_id,kind,data) VALUES(?,?,?,?)`, sess.ID, sess.ChatID, sess.Kind, store.JSON(sess)); err != nil {
			return err
		}
		run := model.Run{
			ID:         "run-recap-1",
			SessionID:  sessID,
			ChatID:     chat.ID,
			AgentID:    agent.ID,
			Input:      "Investigate why reconnect dropped pending sends",
			Status:     "completed",
			Items:      []model.Item{{ID: "i1", Kind: "text", Status: "completed", Text: "Fixed immediate reconnect flush and verified all tests pass."}},
			CreatedAt:  oldTime,
			StartedAt:  oldTime,
			FinishedAt: oldTime,
		}
		return store.InsertRun(tx, &run, "cmd-recap-1", "hash-recap-1")
	}); err != nil {
		t.Fatalf("seed session: %v", err)
	}

	// Without any configured auxiliary text generator, ensure silently skips.
	var noGen model.SessionRecapEnsureResult
	f.request("POST", "/sessions/"+sessID+"/recap/ensure", nil, 200, &noGen)
	if noGen.Generating || noGen.Recap != nil {
		t.Fatalf("expected silent skip without text generator, got %+v", noGen)
	}

	// Spin up a fake OpenAI-compatible auxiliary text model server.
	calls := 0
	mockLLM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{
					"message": map[string]any{
						"content": `{"ask":"Investigate reconnect pending sends","recap":"Immediate reconnect flush is fixed and tests pass; ready to review."}`,
					},
				},
			},
		})
	}))
	defer mockLLM.Close()

	var gen model.TextGenerator
	f.request("POST", "/text-generators", model.TextGeneratorInput{
		Name:         "Mock Local",
		Protocol:     "openai_compatible",
		BaseURL:      mockLLM.URL + "/v1",
		DefaultModel: "fast-mini",
		Enabled:      true,
	}, 200, &gen)

	var savedSettings model.TextGenerationSettings
	f.request("PUT", "/settings/text-generation", model.TextGenerationSettings{
		Default: model.TextModelRoute{Mode: "generator", GeneratorID: gen.ID, Model: "fast-mini"},
	}, 200, &savedSettings)

	var started model.SessionRecapEnsureResult
	f.request("POST", "/sessions/"+sessID+"/recap/ensure", nil, 200, &started)
	if !started.Generating {
		t.Fatalf("expected generating=true on first ensure, got %+v", started)
	}

	// Wait briefly for the async recap to persist.
	deadline := time.Now().Add(5 * time.Second)
	var view model.SessionView
	for time.Now().Before(deadline) {
		f.request("GET", "/sessions/"+sessID, nil, 200, &view)
		if view.Recap != nil {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if view.Recap == nil {
		var gens []model.TextGenerator
		f.request("GET", "/text-generators", nil, 200, &gens)
		var count int
		_ = f.a.Store.ReadDB().QueryRow("SELECT COUNT(*) FROM session_recaps").Scan(&count)
		t.Fatalf("expected recap to populate on SessionView (calls=%d rows=%d gens=%+v)", calls, count, gens)
	}
	if view.Recap.Ask != "Investigate reconnect pending sends" || view.Recap.AfterRunID != "run-recap-1" {
		t.Fatalf("unexpected recap: %+v", view.Recap)
	}

	// Calling ensure again hits cache and never calls the LLM a second time.
	var cached model.SessionRecapEnsureResult
	f.request("POST", "/sessions/"+sessID+"/recap/ensure", nil, 200, &cached)
	if cached.Generating || cached.Recap == nil || calls != 1 {
		t.Fatalf("expected cached hit with calls=1, got %+v calls=%d", cached, calls)
	}

	// Dismiss hides the recap and prevents regeneration for the same run.
	f.request("POST", "/sessions/"+sessID+"/recap/dismiss", nil, 200, nil)
	f.request("GET", "/sessions/"+sessID, nil, 200, &view)
	if view.Recap != nil {
		t.Fatalf("expected recap hidden after dismiss, got %+v", view.Recap)
	}
	f.request("POST", "/sessions/"+sessID+"/recap/ensure", nil, 200, &cached)
	if cached.Generating || cached.Recap != nil || calls != 1 {
		t.Fatalf("expected dismissed recap not to regenerate, got %+v calls=%d", cached, calls)
	}
}
