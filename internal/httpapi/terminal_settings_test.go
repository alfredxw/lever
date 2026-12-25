package httpapi_test

import (
	"testing"

	"lever/internal/model"
)

func TestTerminalSettingsAPI(t *testing.T) {
	f := newFixture(t)

	var current model.TerminalSettings
	f.request("GET", "/settings/terminal", nil, 200, &current)
	if current.Shell != "" {
		t.Fatalf("expected empty default shell, got %+v", current)
	}
	if len(current.Available) == 0 || current.Resolved == "" {
		t.Fatalf("expected detected shells and resolved default, got %+v", current)
	}

	// Reject nonexistent or relative shell path.
	f.request("PUT", "/settings/terminal", model.TerminalSettings{Shell: "no-such-shell-id"}, 400, nil)

	// Save the first detected shell option and verify it persists.
	chosen := current.Available[0].ID
	var saved model.TerminalSettings
	f.request("PUT", "/settings/terminal", model.TerminalSettings{Shell: chosen}, 200, &saved)
	if saved.Shell != chosen {
		t.Fatalf("expected saved shell %q, got %+v", chosen, saved)
	}

	var reloaded model.TerminalSettings
	f.request("GET", "/settings/terminal", nil, 200, &reloaded)
	if reloaded.Shell != chosen {
		t.Fatalf("expected persisted shell %q, got %+v", chosen, reloaded)
	}

	// Reset back to auto.
	var reset model.TerminalSettings
	f.request("PUT", "/settings/terminal", model.TerminalSettings{Shell: ""}, 200, &reset)
	if reset.Shell != "" {
		t.Fatalf("expected reset shell to be empty, got %+v", reset)
	}
}
