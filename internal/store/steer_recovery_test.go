package store

import (
	"database/sql"
	"testing"

	"lever/internal/model"
)

func TestRecoverSteersResetsQueuedAndMarksInFlight(t *testing.T) {
	s := activityStore(t)
	ctx := t.Context()
	if err := s.Write(ctx, func(tx *sql.Tx) error {
		for _, status := range []string{"running", "queued", "steering"} {
			run := model.Run{ID: "lost", AgentID: "agent", ChatID: "chat", SessionID: "main", Operation: "main", Status: status, SteerPending: status == "running"}
			if status != "running" {
				run.ID, run.Delivery, run.SteerRunID = "lost"+status, "steer", "lost"
			}
			if err := InsertRun(tx, &run, run.ID, run.ID); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	read := func(id string) model.Run {
		t.Helper()
		run, err := Get[model.Run](ctx, s.DB, "SELECT data FROM runs WHERE id=?", id)
		if err != nil {
			t.Fatal(err)
		}
		return run
	}
	if run := read("lostqueued"); run.Status != "queued" || run.SteerRunID != "" || run.Delivery != "queue" {
		t.Fatal(run)
	}
	if run := read("loststeering"); run.Status != "steered" || run.Error == "" {
		t.Fatal(run)
	}
	if run := read("lost"); run.Status != "unknown" || run.SteerPending || run.CanSteer {
		t.Fatal(run)
	}
}

func TestOpenDropsLegacyRuntimeHostTables(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec(`
		CREATE TABLE runtime_hosts(run_id TEXT PRIMARY KEY, input TEXT NOT NULL);
		CREATE TABLE runtime_events(seq INTEGER PRIMARY KEY AUTOINCREMENT, run_id TEXT NOT NULL REFERENCES runtime_hosts(run_id) ON DELETE CASCADE, kind TEXT NOT NULL, data TEXT NOT NULL);
		CREATE TABLE runtime_commands(seq INTEGER PRIMARY KEY AUTOINCREMENT, run_id TEXT NOT NULL REFERENCES runtime_hosts(run_id) ON DELETE CASCADE, id TEXT NOT NULL UNIQUE, kind TEXT NOT NULL, data TEXT NOT NULL);
		INSERT INTO runtime_hosts(run_id, input) VALUES('legacy-run', '{}');
		INSERT INTO runtime_events(run_id, kind, data) VALUES('legacy-run', 'item', '{}');
		INSERT INTO runtime_commands(run_id, id, kind, data) VALUES('legacy-run', 'cmd-1', 'steer', '{}');
		PRAGMA user_version=5;
	`); err != nil {
		_ = s.Close()
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	var count int
	if err := reopened.DB.QueryRow(`SELECT COUNT(*) FROM sqlite_schema WHERE type='table' AND name IN ('runtime_hosts','runtime_events','runtime_commands')`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("expected retired runtime_* tables to be dropped, remaining=%d", count)
	}
}

func TestDesktopRestartBusyRespectsActiveAndPausedRuns(t *testing.T) {
	s := activityStore(t)
	ctx := t.Context()
	if busy, err := DesktopRestartBusy(s.Dir); err != nil || busy {
		t.Fatalf("empty store busy=%v err=%v", busy, err)
	}
	if err := s.Write(ctx, func(tx *sql.Tx) error {
		active := model.Run{ID: "run-1", AgentID: "agent", ChatID: "chat", SessionID: "main", Operation: "main", Status: "running"}
		return InsertRun(tx, &active, active.ID, active.ID)
	}); err != nil {
		t.Fatal(err)
	}
	if busy, err := DesktopRestartBusy(s.Dir); err != nil || !busy {
		t.Fatalf("running run should be busy: busy=%v err=%v", busy, err)
	}
	if err := s.Write(ctx, func(tx *sql.Tx) error {
		paused := model.Run{ID: "run-1", AgentID: "agent", ChatID: "chat", SessionID: "main", Operation: "main", Status: "paused"}
		if err := SaveRun(tx, paused); err != nil {
			return err
		}
		dep := model.Run{ID: "run-2", AgentID: "agent", ChatID: "chat", SessionID: "topic", Operation: "topic", Status: "queued", AfterRunIDs: []string{"run-1"}}
		if err := InsertRun(tx, &dep, dep.ID, dep.ID); err != nil {
			return err
		}
		_, err := tx.Exec("INSERT INTO run_dependencies(run_id, after_run_id) VALUES('run-2','run-1')")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if busy, err := DesktopRestartBusy(s.Dir); err != nil || busy {
		t.Fatalf("paused run + dependent queued run should not block restart: busy=%v err=%v", busy, err)
	}
}

func TestDesktopRestartBlockersReturnsActiveRunDetails(t *testing.T) {
	s := activityStore(t)
	ctx := t.Context()
	if blockers, err := DesktopRestartBlockers(s.Dir); err != nil || len(blockers) != 0 {
		t.Fatalf("empty store blockers=%+v err=%v", blockers, err)
	}
	if err := s.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec(`UPDATE agents SET data=json_set(data,'$.name','go/src') WHERE id='agent'`); err != nil {
			return err
		}
		active := model.Run{
			ID: "run-1", AgentID: "agent", ChatID: "chat", SessionID: "main", Operation: "main",
			Status: "running", StartedAt: "2026-12-02T03:52:54Z", Input: "按这个方案实现",
		}
		if err := InsertRun(tx, &active, active.ID, active.ID); err != nil {
			return err
		}
		readyQueued := model.Run{
			ID: "run-2", AgentID: "agent", ChatID: "chat", SessionID: "topic", Operation: "topic",
			Status: "queued", Input: "follow-up",
		}
		return InsertRun(tx, &readyQueued, readyQueued.ID, readyQueued.ID)
	}); err != nil {
		t.Fatal(err)
	}

	blockers, err := DesktopRestartBlockers(s.Dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(blockers) != 2 {
		t.Fatalf("expected 2 blockers, got %+v", blockers)
	}
	if blockers[0].RunID != "run-1" || blockers[0].AgentName != "go/src" || blockers[0].Status != "running" || blockers[0].StartedAt != "2026-12-02T03:52:54Z" || blockers[0].Input != "按这个方案实现" {
		t.Fatalf("unexpected first blocker: %+v", blockers[0])
	}
	if blockers[1].RunID != "run-2" || blockers[1].Status != "queued" {
		t.Fatalf("unexpected second blocker: %+v", blockers[1])
	}

	// When desktop restart is suspended, ready queued runs are no longer blockers.
	if err := s.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO settings(key,value) VALUES(?,'1') ON CONFLICT(key) DO UPDATE SET value='1'`, DesktopRestartSuspended)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	blockers, err = DesktopRestartBlockers(s.Dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(blockers) != 1 || blockers[0].RunID != "run-1" {
		t.Fatalf("expected only active run blocker while suspended, got %+v", blockers)
	}
}

func TestOpenConnectionUsesMemoryTempStore(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for name, db := range map[string]*sql.DB{"write": s.DB, "read": s.ReadDB()} {
		var tempStore int
		if err := db.QueryRow("PRAGMA temp_store").Scan(&tempStore); err != nil {
			t.Fatalf("%s PRAGMA temp_store: %v", name, err)
		}
		if tempStore != 2 {
			t.Fatalf("%s PRAGMA temp_store = %d, want 2 (MEMORY)", name, tempStore)
		}
	}
}
