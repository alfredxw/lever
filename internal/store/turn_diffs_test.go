package store

import (
	"database/sql"
	"strings"
	"testing"

	"lever/internal/model"
)

func TestPerfIndexesPresentWithoutSchemaBump(t *testing.T) {
	if CurrentSchemaVersion != 21 {
		t.Fatalf("CurrentSchemaVersion = %d, want 21", CurrentSchemaVersion)
	}
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	for _, idx := range []string{"chats_agent", "sessions_activity", "issues_session", "issues_origin_run"} {
		var name string
		err := s.ReadDB().QueryRow("SELECT name FROM sqlite_master WHERE type='index' AND name=?", idx).Scan(&name)
		if err != nil || name != idx {
			t.Fatalf("expected index %s to exist, got (%q, %v)", idx, name, err)
		}
	}
}

func TestPruneRunTurnDiffsRemovesOldestOverBudget(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	ctx := t.Context()
	if err := s.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT INTO agents(id,data) VALUES('a1','{"id":"a1","name":"A"}')`); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO chats(id,agent_id,data) VALUES('c1','a1','{"id":"c1","agentId":"a1"}')`); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO sessions(id,chat_id,kind,data) VALUES('s1','c1','main','{"id":"s1","chatId":"c1","agentId":"a1","kind":"main"}')`); err != nil {
			return err
		}
		for _, id := range []string{"r1", "r2", "r3"} {
			r := model.Run{ID: id, SessionID: "s1", ChatID: "c1", AgentID: "a1", Status: "completed"}
			if err := InsertRun(tx, &r, "cmd-"+id, "hash-"+id); err != nil {
				return err
			}
			// 100 bytes each (multi-byte UTF-8 rune check included).
			patch := strings.Repeat("a", 97) + "中" // 97 + 3 = 100 bytes
			if _, err := tx.Exec("INSERT INTO run_turn_diffs(run_id,patch) VALUES(?,?)", id, patch); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// Under budget: nothing pruned.
	pruned, err := s.PruneRunTurnDiffs(ctx, 300)
	if err != nil || pruned != 0 {
		t.Fatalf("PruneRunTurnDiffs(300) = (%d, %v), want (0, nil)", pruned, err)
	}

	// Budget of 150 bytes with 3x100B patches must prune the 2 oldest (r1, r2), keeping r3.
	pruned, err = s.PruneRunTurnDiffs(ctx, 150)
	if err != nil || pruned != 2 {
		t.Fatalf("PruneRunTurnDiffs(150) = (%d, %v), want (2, nil)", pruned, err)
	}

	rows, err := s.ReadDB().QueryContext(ctx, "SELECT run_id FROM run_turn_diffs ORDER BY run_id")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var remaining []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		remaining = append(remaining, id)
	}
	if len(remaining) != 1 || remaining[0] != "r3" {
		t.Fatalf("remaining run_turn_diffs = %v, want [r3]", remaining)
	}
}
