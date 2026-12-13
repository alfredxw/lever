package httpapi_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"lever/internal/analytics"
	"lever/internal/model"
)

func TestAnalyticsSettingsAndEventsAPI(t *testing.T) {
	f := newFixture(t)

	// Default test/source backend starts disabled without network activity.
	var prefs model.AnalyticsPreferences
	f.request("GET", "/settings/analytics", nil, 200, &prefs)
	if prefs.Available || prefs.Enabled || !prefs.NoticeSeen {
		t.Fatalf("unexpected default analytics prefs: %+v", prefs)
	}

	var mu sync.Mutex
	var captured []map[string]any
	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload map[string]any
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		mu.Lock()
		captured = append(captured, payload)
		mu.Unlock()
		_, _ = w.Write([]byte(`{"status":"Ok"}`))
	}))
	defer collector.Close()

	f.a.StartAnalytics(analytics.Options{
		Version:  "0.3.0",
		Packaged: true,
		Endpoint: collector.URL,
		Token:    "test_token",
	})

	f.request("GET", "/settings/analytics", nil, 200, &prefs)
	if !prefs.Available || prefs.NoticeSeen {
		t.Fatalf("expected available & unseen notice, got %+v", prefs)
	}

	// Reject unknown fields and disallowed event payloads.
	f.request("PUT", "/settings/analytics", map[string]any{"enabled": true, "extra": 1}, 400, nil)
	f.request("POST", "/analytics/event", map[string]any{"type": "custom_arbitrary"}, 400, nil)
	f.request("POST", "/analytics/event", map[string]any{"type": "feature_used", "feature": "chat", "operation": "secret"}, 400, nil)
	f.request("POST", "/analytics/event", map[string]any{"type": "settings_changed", "setting": "api_key", "value": "x"}, 400, nil)
	f.request("POST", "/analytics/event", map[string]any{"type": "frontend_error", "errorKind": "raw stack"}, 400, nil)

	// Acknowledge notice and accept valid allowlisted signals.
	f.request("PUT", "/settings/analytics", map[string]any{"enabled": true}, 200, &prefs)
	if !prefs.Available || !prefs.Enabled || !prefs.NoticeSeen {
		t.Fatalf("unexpected enabled prefs: %+v", prefs)
	}

	f.request("POST", "/analytics/event", map[string]any{"type": "app_opened", "surface": "desktop"}, 204, nil)
	f.request("POST", "/analytics/event", map[string]any{"type": "feature_used", "feature": "review", "operation": "diff", "surface": "desktop"}, 204, nil)
	f.request("POST", "/analytics/event", map[string]any{"type": "settings_changed", "setting": "theme", "value": "dark"}, 204, nil)
	f.request("POST", "/analytics/event", map[string]any{"type": "frontend_error", "errorKind": "react_boundary"}, 204, nil)

	// Trigger an allowlisted API validation error (400) and confirm lever_app_error is captured.
	f.request("PUT", "/settings/permissions", map[string]string{"defaultMode": "invalid"}, 400, nil)

	var names []string
	var sawAPIError bool
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		names = names[:0]
		sawAPIError = false
		for _, item := range captured {
			name, _ := item["event"].(string)
			names = append(names, name)
			props, _ := item["properties"].(map[string]any)
			if name == "lever_app_error" && props["error_source"] == "api" && props["operation"] == "settings_update" && props["status_code"] == float64(400) {
				sawAPIError = true
			}
		}
		mu.Unlock()
		if sawAPIError {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	if !sawAPIError {
		t.Fatalf("expected lever_app_error for settings_update 400, got events: %v", names)
	}

	// Disabling stops collection and preserves noticeSeen=true.
	f.request("PUT", "/settings/analytics", map[string]any{"enabled": false}, 200, &prefs)
	if !prefs.Available || prefs.Enabled || !prefs.NoticeSeen {
		t.Fatalf("unexpected disabled prefs: %+v", prefs)
	}
}
