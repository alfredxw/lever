package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

func TestFreshStoreHasNoLegacyWorksGhostTables(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	for _, table := range []string{"issues"} {
		ok, err := TableExists(s.DB, table)
		if err != nil || !ok {
			t.Fatalf("expected %s table to exist, ok=%v err=%v", table, ok, err)
		}
	}
	for _, ghost := range []string{"work_items", "external_tasks", "task_triage", "task_deadlines", "task_queue", "issue_queue"} {
		ok, err := TableExists(s.DB, ghost)
		if err != nil || ok {
			t.Fatalf("fresh DB must not create ghost table %s: ok=%v err=%v", ghost, ok, err)
		}
	}
}

func TestLegacyV03WorksMigrationAndCleanup(t *testing.T) {
	dir := t.TempDir()

	// Seed a database with the base schema, delete migration flags, and populate
	// all 5 legacy v0.3.x Works tables before reopening through Store.Open.
	seed, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	const (
		agentID  = "11111111-1111-4111-8111-111111111111"
		sourceID = "22222222-2222-4222-8222-222222222222"
		manualID = "33333333-3333-4333-8333-333333333333"
		extID    = "44444444-4444-4444-8444-444444444444"
		delExtID = "55555555-5555-4555-8555-555555555555"
		queueID  = "66666666-6666-4666-8666-666666666666"
	)
	if err := seed.Write(context.Background(), func(tx *sql.Tx) error {
		stmts := []string{
			`PRAGMA user_version=6`,
			`DROP TABLE IF EXISTS issue_queue`,
			`DROP TABLE issues`,
			`DELETE FROM settings WHERE key IN ('` + WorksIssuesMigratedKey + `','` + WorksNoteIssuesMigratedKey + `')`,
			`INSERT INTO plugins(id,data) VALUES('lever.github','{"id":"lever.github"}')`,
			`INSERT INTO agents(id,data) VALUES('` + agentID + `','{"id":"` + agentID + `","name":"Codex"}')`,
			`INSERT INTO task_sources(id,plugin_id,contribution_id,target_id,name,intake_mode,default_agent_id)
VALUES('` + sourceID + `','lever.github','github','example/repo','example/repo','triage','` + agentID + `')`,
			`CREATE TABLE work_items(id TEXT PRIMARY KEY, request_scope TEXT NOT NULL, request_key TEXT NOT NULL, input_hash TEXT NOT NULL, data TEXT NOT NULL)`,
			`CREATE TABLE external_tasks(id TEXT PRIMARY KEY, source_id TEXT NOT NULL, external_id TEXT NOT NULL, in_scope INTEGER NOT NULL DEFAULT 1, done INTEGER NOT NULL DEFAULT 0, data TEXT NOT NULL)`,
			`CREATE TABLE task_triage(task_id TEXT PRIMARY KEY, accepted INTEGER NOT NULL DEFAULT 0, closed INTEGER NOT NULL DEFAULT 0, disposition TEXT NOT NULL DEFAULT '', snoozed_until INTEGER NOT NULL DEFAULT 0)`,
			`CREATE TABLE task_deadlines(task_id TEXT PRIMARY KEY, due_at INTEGER NOT NULL DEFAULT 0, due_date TEXT NOT NULL DEFAULT '', remind_offsets_json TEXT, fired_due_at INTEGER NOT NULL DEFAULT 0, fired_offsets_json TEXT NOT NULL DEFAULT '[]', snoozed_until INTEGER NOT NULL DEFAULT 0)`,
			`CREATE TABLE task_queue(id TEXT PRIMARY KEY, task_id TEXT NOT NULL, agent_id TEXT NOT NULL, input_hash TEXT NOT NULL, position INTEGER NOT NULL, data TEXT NOT NULL, state TEXT NOT NULL, error TEXT NOT NULL DEFAULT '', started_at INTEGER NOT NULL DEFAULT 0, run_id TEXT)`,
			`INSERT INTO work_items(id,request_scope,request_key,input_hash,data)
VALUES('` + manualID + `','user','k1','h1','{"id":"` + manualID + `","title":"Legacy manual","body":"Body text","project":"lever","priority":"high","assigneeAgentId":"` + agentID + `","createdAt":"2026-01-01T00:00:00Z"}')`,
			`INSERT INTO external_tasks(id,source_id,external_id,in_scope,done,data)
VALUES('` + extID + `','` + sourceID + `','gh-1',1,0,'{"id":"` + extID + `","reference":"#1","url":"https://example.invalid/1","kind":"issue","state":"open","title":"Legacy external","body":"Ext body"}')`,
			`INSERT INTO external_tasks(id,source_id,external_id,in_scope,done,data)
VALUES('` + delExtID + `','` + sourceID + `','gh-2',1,0,'{"id":"` + delExtID + `","reference":"#2","url":"https://example.invalid/2","kind":"pr","state":"closed","title":"Deleted external"}')`,
			`INSERT INTO task_triage(task_id,accepted,closed,disposition,snoozed_until) VALUES('` + extID + `',1,0,'',1900000000000)`,
			`INSERT INTO task_triage(task_id,accepted,closed,disposition,snoozed_until) VALUES('` + delExtID + `',0,1,'deleted',0)`,
			`INSERT INTO task_deadlines(task_id,due_at,due_date,remind_offsets_json,fired_due_at,fired_offsets_json,snoozed_until)
VALUES('` + manualID + `',1900003600000,'2030-03-19','[30,10]',0,'[]',0)`,
			`INSERT INTO task_queue(id,task_id,agent_id,input_hash,position,data,state,error,started_at,run_id)
VALUES('` + queueID + `','` + manualID + `','` + agentID + `','qh1',1,'{}','queued','',0,NULL)`,
		}
		for _, stmt := range stmts {
			if _, err := tx.Exec(stmt); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := seed.Close(); err != nil {
		t.Fatal(err)
	}

	// Reopening runs migrateWorksToUnifiedIssues.
	reopened, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()

	// Verify migrated manual issue + deadline (legacy queued item cleanly lands in todo with assignee preserved).
	var title, priority, status, dueDate, assignee string
	var dueAt int64
	if err := reopened.DB.QueryRow(`SELECT title, priority, status, COALESCE(assignee_agent_id,''), due_at, due_date FROM issues WHERE id=?`, manualID).
		Scan(&title, &priority, &status, &assignee, &dueAt, &dueDate); err != nil {
		t.Fatalf("manual issue not migrated: %v", err)
	}
	if title != "Legacy manual" || priority != "high" || status != "todo" || assignee != agentID || dueAt != 1900003600000 || dueDate != "2030-03-19" {
		t.Fatalf("unexpected migrated manual issue: title=%q priority=%q status=%q assignee=%q dueAt=%d dueDate=%q", title, priority, status, assignee, dueAt, dueDate)
	}

	// Verify external issue (accepted + snoozed) and deleted tombstone preserved.
	var extStatus string
	var extAccepted int
	var extSnooze int64
	if err := reopened.DB.QueryRow(`SELECT status, accepted, snoozed_until FROM issues WHERE id=?`, extID).
		Scan(&extStatus, &extAccepted, &extSnooze); err != nil {
		t.Fatalf("external issue not migrated: %v", err)
	}
	if extStatus != "todo" || extAccepted != 1 || extSnooze != 1900000000000 {
		t.Fatalf("unexpected external issue migration: status=%q accepted=%d snooze=%d", extStatus, extAccepted, extSnooze)
	}
	var delFlag int
	if err := reopened.DB.QueryRow(`SELECT deleted FROM issues WHERE id=?`, delExtID).Scan(&delFlag); err != nil || delFlag != 1 {
		t.Fatalf("deleted tombstone lost: deleted=%d err=%v", delFlag, err)
	}

	// work_items and external_tasks are dropped immediately by store migration;
	// DropLegacyWorksTables removes the remaining 3 tables after note migration.
	for _, dropped := range []string{"work_items", "external_tasks"} {
		ok, err := TableExists(reopened.DB, dropped)
		if err != nil || ok {
			t.Fatalf("expected %s dropped during store migration: ok=%v err=%v", dropped, ok, err)
		}
	}
	if err := reopened.DropLegacyWorksTables(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, ghost := range []string{"work_items", "external_tasks", "task_triage", "task_deadlines", "task_queue"} {
		ok, err := TableExists(reopened.DB, ghost)
		if err != nil || ok {
			t.Fatalf("expected %s dropped after DropLegacyWorksTables: ok=%v err=%v", ghost, ok, err)
		}
	}
	if filepath.Base(reopened.Dir) == "" {
		t.Fatal("unexpected store dir")
	}
}

func TestReconcileRemovedIssueQueueReturnsQueuedIssuesToTodo(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	const (
		agentID = "11111111-1111-4111-8111-111111111112"
		issueID = "33333333-3333-4333-8333-333333333334"
	)
	if err := s.Write(context.Background(), func(tx *sql.Tx) error {
		for _, stmt := range []string{
			`PRAGMA user_version=15`,
			`INSERT INTO agents(id,data) VALUES('` + agentID + `','{"id":"` + agentID + `","name":"Codex"}')`,
			`INSERT INTO issues(id,source_kind,title,status,accepted,created_at,updated_at) VALUES('` + issueID + `','manual','Queued before upgrade','in_progress',1,'2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`,
			`CREATE TABLE issue_queue(id TEXT PRIMARY KEY, issue_id TEXT NOT NULL, agent_id TEXT NOT NULL, state TEXT NOT NULL)`,
			`INSERT INTO issue_queue(id,issue_id,agent_id,state) VALUES('q1','` + issueID + `','` + agentID + `','queued')`,
		} {
			if _, err := tx.Exec(stmt); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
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

	var status, assignee string
	if err := reopened.DB.QueryRow(`SELECT status, COALESCE(assignee_agent_id,'') FROM issues WHERE id=?`, issueID).Scan(&status, &assignee); err != nil {
		t.Fatal(err)
	}
	if status != "todo" || assignee != agentID {
		t.Fatalf("expected queued issue returned to todo with assignee preserved, got status=%q assignee=%q", status, assignee)
	}
	if ok, err := TableExists(reopened.DB, "issue_queue"); err != nil || ok {
		t.Fatalf("expected issue_queue dropped after upgrade: ok=%v err=%v", ok, err)
	}
}
