package footprint

import (
	"strings"
	"testing"
	"time"
)

func TestLedgerClosedVocabularyMonotonicOutcomesAndSanitizedExport(t *testing.T) {
	now := time.Date(2026, 12, 28, 6, 40, 53, 0, time.UTC)
	l := openWithClock(t.TempDir()+"/footprints.jsonl", func() time.Time { return now })
	defer l.Close()

	// Begin with valid + disallowed waypoints; disallowed values must be dropped fail-closed.
	l.Begin("run-1", "run-1-secret-ref", "turn", ProviderWaypoint("codex"), "/repo/private/secret.go", "my-custom-mcp")
	l.Mark("run-1", "approval", OutcomeOK)
	l.Mark("run-1", "mcp", OutcomeFail)
	l.Mark("run-1", "mcp", OutcomeOK) // Retry success must not erase failure mark.
	l.Mark("run-1", "secret_prompt_text", OutcomeOK)
	l.Finish("run-1", OutcomeOK) // Trace cannot upgrade back to ✓ after !.

	// Second clean completed trace.
	now = now.Add(2 * time.Minute)
	l.Begin("run-2", "run-2-ref", "turn", ProviderWaypoint("claude"), "worktree")
	l.Mark("run-2", "snapshot", OutcomeOK)
	l.Finish("run-2", OutcomeOK)

	// Stale open trace must close honestly as ?.
	l.Begin("run-stale", "run-stale-ref", "turn", ProviderWaypoint("unknown-runtime"))
	now = now.Add(65 * time.Minute)
	flushed := l.FlushStale(60 * time.Minute)
	if flushed != 1 {
		t.Fatalf("expected 1 stale trace flushed, got %d", flushed)
	}

	snap := l.Snapshot(20)
	if snap.Total != 3 {
		t.Fatalf("expected 3 entries, got %d", snap.Total)
	}
	if snap.Counts.OK != 1 || snap.Counts.Fail != 1 || snap.Counts.Unknown != 1 {
		t.Fatalf("unexpected counts: %+v", snap.Counts)
	}
	if strings.Contains(snap.ExportText, "secret") || strings.Contains(snap.ExportText, "alice") || strings.Contains(snap.ExportText, "run-1") {
		t.Fatalf("export leaked non-vocabulary data:\n%s", snap.ExportText)
	}
	lines := strings.Split(snap.ExportText, "\n")
	if len(lines) != 3 {
		t.Fatalf("expected 3 exported lines, got %d:\n%s", len(lines), snap.ExportText)
	}
	// Verify minute-level truncation (seconds stripped) and monotonic marks.
	if !strings.HasPrefix(lines[0], "2026-12-28T06:40Z  fp_") || !strings.Contains(lines[0], "turn>provider:codex>approval>mcp!  !") {
		t.Fatalf("unexpected line 0: %q", lines[0])
	}
	if !strings.HasPrefix(lines[1], "2026-12-28T06:42Z  fp_") || !strings.Contains(lines[1], "turn>provider:claude>worktree>snapshot  ✓") {
		t.Fatalf("unexpected line 1: %q", lines[1])
	}
	if !strings.Contains(lines[2], "turn>provider:other  ?") {
		t.Fatalf("unexpected stale line 2: %q", lines[2])
	}

	if err := l.Clear(); err != nil {
		t.Fatalf("clear: %v", err)
	}
	if after := l.Snapshot(20); after.Total != 0 {
		t.Fatalf("expected empty snapshot after clear, got %d", after.Total)
	}
}
