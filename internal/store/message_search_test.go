package store

import (
	"context"
	"database/sql"
	"fmt"
	"regexp"
	"slices"
	"testing"

	"lever/internal/model"
)

func seedSearchHierarchy(t *testing.T, s *Store, agentID, chatID, sessionID, sessionKind, sessionData string) {
	t.Helper()
	if sessionData == "" {
		sessionData = "{}"
	}
	err := s.Write(context.Background(), func(tx *sql.Tx) error {
		if _, err := tx.Exec("INSERT OR IGNORE INTO agents(id,data) VALUES(?,?)", agentID, JSON(model.Agent{ID: agentID, Name: agentID})); err != nil {
			return err
		}
		if _, err := tx.Exec("INSERT OR IGNORE INTO chats(id,agent_id,data) VALUES(?,?,?)", chatID, agentID, JSON(model.Chat{ID: chatID, AgentID: agentID, Title: chatID})); err != nil {
			return err
		}
		_, err := tx.Exec("INSERT OR IGNORE INTO sessions(id,chat_id,kind,data) VALUES(?,?,?,?)", sessionID, chatID, sessionKind, sessionData)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func assertFTSIntegrity(t *testing.T, s *Store) {
	t.Helper()
	if _, err := s.DB.Exec(`INSERT INTO run_messages_fts(run_messages_fts) VALUES('integrity-check')`); err != nil {
		t.Fatalf("FTS5 integrity-check failed: %v", err)
	}
}

func collectRunIDs(t *testing.T, s *Store, filter MessageSearchFilter) []string {
	t.Helper()
	re := regexp.MustCompile("(?i)" + regexp.QuoteMeta(filter.Query))
	var ids []string
	err := s.WalkSearchableMessages(context.Background(), filter, func(msg IndexedMessage) (bool, error) {
		if re.FindStringIndex(msg.Text) != nil {
			ids = append(ids, msg.RunID+":"+msg.ItemID)
		}
		return true, nil
	})
	if err != nil {
		t.Fatalf("WalkSearchableMessages(%+v): %v", filter, err)
	}
	return ids
}

func collectRawCandidateRunIDs(t *testing.T, s *Store, filter MessageSearchFilter) []string {
	t.Helper()
	var ids []string
	err := s.WalkSearchableMessages(context.Background(), filter, func(msg IndexedMessage) (bool, error) {
		ids = append(ids, msg.RunID+":"+msg.ItemID)
		return true, nil
	})
	if err != nil {
		t.Fatalf("WalkSearchableMessages(%+v): %v", filter, err)
	}
	return ids
}

func TestMessageSearchSyncAndQueries(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	seedSearchHierarchy(t, s, "agent-1", "chat-1", "sess-main", "main", `{}`)
	seedSearchHierarchy(t, s, "agent-1", "chat-1", "sess-topic", "topic", `{}`)
	seedSearchHierarchy(t, s, "agent-2", "chat-2", "sess-comp", "topic", `{"comparison":{"id":"cmp-1","chatId":"chat-1"}}`)

	insert := func(run model.Run) model.Run {
		t.Helper()
		err := s.Write(context.Background(), func(tx *sql.Tx) error {
			return InsertRun(tx, &run, "cmd-"+run.ID, "hash-"+run.ID)
		})
		if err != nil {
			t.Fatal(err)
		}
		return run
	}
	save := func(run model.Run) {
		t.Helper()
		err := s.Write(context.Background(), func(tx *sql.Tx) error {
			return SaveRun(tx, run)
		})
		if err != nil {
			t.Fatal(err)
		}
	}

	// Queued / steering / steered / cancelled runs must stay out of the index.
	insert(model.Run{ID: "run-queued", SessionID: "sess-main", ChatID: "chat-1", AgentID: "agent-1", Status: "queued", Input: "ppe_queued_hidden", CreatedAt: "2026-01-01T00:00:00Z"})
	insert(model.Run{ID: "run-cancelled", SessionID: "sess-main", ChatID: "chat-1", AgentID: "agent-1", Status: "cancelled", Input: "ppe_cancelled_hidden", CreatedAt: "2026-01-01T00:00:01Z"})

	// Active run streaming text: only completed items enter the index.
	r1 := insert(model.Run{
		ID: "run-1", SessionID: "sess-main", ChatID: "chat-1", AgentID: "agent-1",
		Status: "running", Input: `检查账号分团 PPE_ENV 和 "quoted" 以及 a OR b`, CreatedAt: "2026-01-01T00:00:02Z",
		Items: []model.Item{{ID: "i1", Kind: "text", Status: "running", Text: "streaming_draft_hidden"}},
	})
	if got := collectRunIDs(t, s, MessageSearchFilter{Query: "streaming_draft"}); len(got) != 0 {
		t.Fatalf("running text item should not be indexed yet: %v", got)
	}
	if got := collectRunIDs(t, s, MessageSearchFilter{Query: "ppe_"}); !slices.Equal(got, []string{"run-1:"}) {
		t.Fatalf("running run input should be searchable: %v", got)
	}

	// Complete assistant item and add steered user item, plus a tool item (which must NOT be indexed).
	r1.Status = "completed"
	r1.Items = []model.Item{
		{ID: "t1", Kind: "tool", Status: "completed", Text: "tool_only_noise_ppe_"},
		{ID: "i1", Kind: "text", Status: "completed", Text: "回复包含 needle.* col:val 长🦥长 和 ÉCOLE"},
		{ID: "u1", Kind: "user", Status: "completed", Message: &model.Message{ID: "u1", Input: "追加确认 A账 Äpfel", CreatedAt: "2026-01-01T00:00:03Z"}},
	}
	save(r1)

	r2 := insert(model.Run{
		ID: "run-2", SessionID: "sess-topic", ChatID: "chat-1", AgentID: "agent-1",
		Status: "completed", Input: "Topic ppe_env 讨论", CreatedAt: "2026-01-01T00:00:04Z",
	})
	r3 := insert(model.Run{
		ID: "run-3", SessionID: "sess-comp", ChatID: "chat-2", AgentID: "agent-2",
		ComparisonID: "cmp-1", Status: "completed", Input: "Comparison ppe_env 账号", CreatedAt: "2026-01-01T00:00:05Z",
	})

	// Tool outputs must stay out of message search.
	if got := collectRunIDs(t, s, MessageSearchFilter{Query: "tool_only_noise"}); len(got) != 0 {
		t.Fatalf("tool output leaked into message search: %v", got)
	}

	// FTS5 trigram queries (>=3 runes): verify FTS5 itself prunes non-matching rows!
	for _, tc := range []struct {
		query string
		want  []string
	}{
		{"ppe_", []string{"run-3:", "run-2:", "run-1:"}},
		{"账号分团", []string{"run-1:"}},
		{`"quoted"`, []string{"run-1:"}},
		{"a OR b", []string{"run-1:"}},
		{"needle.*", []string{"run-1:i1"}},
		{"col:val", []string{"run-1:i1"}},
		{"长🦥长", []string{"run-1:i1"}},
		{"école", []string{"run-1:i1"}},
		{"äpfel", []string{"run-1:u1"}},
	} {
		if got := collectRawCandidateRunIDs(t, s, MessageSearchFilter{Query: tc.query, IncludeComparisons: true}); !slices.Equal(got, tc.want) {
			t.Fatalf("FTS5 raw candidates for %q = %v, want %v", tc.query, got, tc.want)
		}
	}

	// Short queries (<3 runes): SQL instr prunes CJK/ASCII directly; non-ASCII cased filters cleanly in caller.
	for _, tc := range []struct {
		query string
		want  []string
	}{
		{"账号", []string{"run-3:", "run-1:"}},
		{"pp", []string{"run-3:", "run-2:", "run-1:"}},
		{"a账", []string{"run-1:u1"}},
	} {
		if got := collectRawCandidateRunIDs(t, s, MessageSearchFilter{Query: tc.query, IncludeComparisons: true}); !slices.Equal(got, tc.want) {
			t.Fatalf("short SQL-pruned query %q = %v, want %v", tc.query, got, tc.want)
		}
	}
	for _, tc := range []struct {
		query string
		want  []string
	}{
		{"ä", []string{"run-1:u1"}},
		{"é", []string{"run-1:i1"}},
	} {
		if got := collectRunIDs(t, s, MessageSearchFilter{Query: tc.query, IncludeComparisons: true}); !slices.Equal(got, tc.want) {
			t.Fatalf("short non-ASCII cased query %q = %v, want %v", tc.query, got, tc.want)
		}
	}

	// Scope & kind filters (both FTS5 and short-query paths).
	for _, q := range []string{"ppe_", "pp"} {
		if got := collectRunIDs(t, s, MessageSearchFilter{Query: q, AgentID: "agent-1", IncludeComparisons: true}); !slices.Equal(got, []string{"run-2:", "run-1:"}) {
			t.Fatalf("agent filter %q = %v", q, got)
		}
		if got := collectRunIDs(t, s, MessageSearchFilter{Query: q, ChatID: "chat-1", IncludeComparisons: true}); !slices.Equal(got, []string{"run-3:", "run-2:", "run-1:"}) {
			t.Fatalf("chat+comparisons filter %q = %v", q, got)
		}
		if got := collectRunIDs(t, s, MessageSearchFilter{Query: q, ChatID: "chat-1", IncludeComparisons: false}); !slices.Equal(got, []string{"run-2:", "run-1:"}) {
			t.Fatalf("chat-only filter %q = %v", q, got)
		}
		if got := collectRunIDs(t, s, MessageSearchFilter{Query: q, ChatID: "chat-1", ExcludeRunID: r2.ID}); !slices.Equal(got, []string{"run-1:"}) {
			t.Fatalf("excludeRunId %q = %v", q, got)
		}
		if got := collectRunIDs(t, s, MessageSearchFilter{Query: q, Kind: "main", IncludeComparisons: true}); !slices.Equal(got, []string{"run-1:"}) {
			t.Fatalf("kind=main %q = %v", q, got)
		}
		if got := collectRunIDs(t, s, MessageSearchFilter{Query: q, Kind: "topic", IncludeComparisons: true}); !slices.Equal(got, []string{"run-2:"}) {
			t.Fatalf("kind=topic %q = %v", q, got)
		}
		if got := collectRunIDs(t, s, MessageSearchFilter{Query: q, Kind: "comparison", IncludeComparisons: true}); !slices.Equal(got, []string{"run-3:"}) {
			t.Fatalf("kind=comparison %q = %v", q, got)
		}
	}

	// Superseding a run must remove it from both run_messages and FTS5.
	err = s.Write(context.Background(), func(tx *sql.Tx) error {
		sess := model.Session{ID: "sess-topic"}
		return SupersedeRuns(tx, r2, &sess)
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := collectRunIDs(t, s, MessageSearchFilter{Query: "ppe_", IncludeComparisons: true}); !slices.Equal(got, []string{"run-3:", "run-1:"}) {
		t.Fatalf("superseded run still returned: %v", got)
	}

	// Deleting a run directly must also keep FTS5 clean via trigger.
	if _, err := s.DB.Exec("DELETE FROM runs WHERE id=?", r3.ID); err != nil {
		t.Fatal(err)
	}
	if got := collectRunIDs(t, s, MessageSearchFilter{Query: "ppe_", IncludeComparisons: true}); !slices.Equal(got, []string{"run-1:"}) {
		t.Fatalf("deleted run still returned: %v", got)
	}
	assertFTSIntegrity(t, s)
}

func TestMessageSearchBackfillOnUpgradeAndConcurrentReadDB(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	seedSearchHierarchy(t, s, "agent-1", "chat-1", "sess-main", "main", `{}`)
	err = s.Write(context.Background(), func(tx *sql.Tx) error {
		for i := range 250 {
			run := model.Run{
				ID: fmt.Sprintf("r-%03d", i), SessionID: "sess-main", ChatID: "chat-1", AgentID: "agent-1",
				Status: "completed", Input: fmt.Sprintf("history turn %d", i), CreatedAt: "2026-01-01T00:00:00Z",
			}
			if i == 12 {
				run.Items = []model.Item{{ID: "a12", Kind: "text", Status: "completed", Text: "legacy ppe_backfill_target"}}
			}
			if err := InsertRun(tx, &run, fmt.Sprintf("cmd-%03d", i), fmt.Sprintf("h-%03d", i)); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	// Simulate an existing pre-index database: clear run_messages and the indexed flag.
	if _, err := s.DB.Exec(`DELETE FROM run_messages; DELETE FROM settings WHERE key=?; PRAGMA user_version=6;`, messageSearchIndexedFlag); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	// Reopening must backfill all 250 runs atomically and pass FTS5 integrity-check.
	s, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	assertFTSIntegrity(t, s)

	// Verify search uses ReadDB() concurrently without blocking on an open DB write tx!
	tx, err := s.DB.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec("INSERT INTO settings(key,value) VALUES('hold_lock','1')"); err != nil {
		t.Fatal(err)
	}
	if got := collectRunIDs(t, s, MessageSearchFilter{Query: "ppe_backfill_target"}); !slices.Equal(got, []string{"r-012:a12"}) {
		t.Fatalf("backfilled search while write tx held = %v, want [r-012:a12]", got)
	}
}
