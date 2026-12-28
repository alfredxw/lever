package httpapi_test

import (
	"encoding/json"
	"strings"
	"testing"

	"lever/internal/footprint"
)

func TestDiagnosticFootprintsHTTPAndCLI(t *testing.T) {
	f, run := workspaceFixture(t)
	f.a.Footprints().Begin("run-diag-1", "run-diag-1", "turn", footprint.ProviderWaypoint("codex"))
	f.a.Footprints().Mark("run-diag-1", "approval", footprint.OutcomeOK)
	f.a.Footprints().Finish("run-diag-1", footprint.OutcomeOK)

	var snap footprint.Snapshot
	f.request("GET", "/diagnostics/footprints?limit=10", nil, 200, &snap)
	if snap.Total != 1 || snap.Counts.OK != 1 {
		t.Fatalf("unexpected footprints snapshot: %+v", snap)
	}
	if !strings.Contains(snap.ExportText, "turn>provider:codex>approval  ✓") {
		t.Fatalf("unexpected export text: %q", snap.ExportText)
	}

	rawDoc := run(0, "doctor", "--footprints")
	var doc map[string]any
	if err := json.Unmarshal([]byte(rawDoc), &doc); err != nil {
		t.Fatalf("decode doctor: %v (%s)", err, rawDoc)
	}
	if _, ok := doc["footprints"]; !ok {
		t.Fatalf("expected footprints in doctor response: %+v", doc)
	}

	rawText := run(0, "diagnostics", "footprints", "--limit", "10", "--output", "text")
	if !strings.Contains(rawText, "turn>provider:codex>approval  ✓") {
		t.Fatalf("unexpected cli diagnostics text output: %q", rawText)
	}

	var cleared map[string]bool
	f.request("POST", "/diagnostics/footprints/clear", nil, 200, &cleared)
	if !cleared["ok"] {
		t.Fatalf("expected clear ok=true")
	}
	f.request("GET", "/diagnostics/footprints?limit=10", nil, 200, &snap)
	if snap.Total != 0 {
		t.Fatalf("expected 0 entries after clear, got %d", snap.Total)
	}
}
