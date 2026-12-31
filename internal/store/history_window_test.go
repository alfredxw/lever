package store

import (
	"database/sql"
	"fmt"
	"slices"
	"testing"

	"lever/internal/model"
)

func TestHistoryWindowPaginatesBothDirectionsWithoutGaps(t *testing.T) {
	db := activityStore(t)
	ctx := t.Context()
	var want []int64
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		for ordinal := 1; ordinal <= 480; ordinal++ {
			run := model.Run{ID: fmt.Sprintf("run-%d", ordinal), AgentID: "agent", ChatID: "chat", SessionID: "main", Sequence: int64(ordinal * 3), Status: "completed"}
			if ordinal%7 == 0 {
				run.Status = "cancelled"
			} else {
				want = append(want, run.Sequence)
			}
			if _, err := tx.Exec(`INSERT INTO runs(id,session_id,chat_id,agent_id,command_id,input_hash,status,data)
VALUES(?,?,?,?,?,?,?,?)`, run.ID, run.SessionID, run.ChatID, run.AgentID, run.ID, run.ID, run.Status, JSON(run)); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, scope := range []string{"chat", "session"} {
		t.Run(scope, func(t *testing.T) {
			read := func(before, after int64, target string) ([]int64, int64, int64) {
				t.Helper()
				opts := PageOptions{After: after, ThroughID: target, LazyToolOutputs: true}
				var positions []int64
				if scope == "chat" {
					page, err := db.ChatPageWithOptions(ctx, "chat", before, 40, opts)
					if err != nil {
						t.Fatal(err)
					}
					for _, entry := range page.Entries {
						positions = append(positions, entry.Sequence)
					}
					var older int64
					if page.HasMore {
						older = positions[0]
					}
					return positions, older, page.NextAfter
				}
				page, err := db.SessionRunPageWithOptions(ctx, "main", before, 40, opts)
				if err != nil {
					t.Fatal(err)
				}
				for _, run := range page.Runs {
					positions = append(positions, run.Sequence)
				}
				slices.Reverse(positions)
				return positions, page.NextBefore, page.NextAfter
			}
			positions, older, newer := read(0, 0, "run-57")
			if len(positions) != 40 || !slices.Contains(positions, 57*3) || older == 0 || newer == 0 {
				t.Fatalf("invalid bounded anchor: %v, cursors %d/%d", positions, older, newer)
			}
			for older > 0 {
				part, next, _ := read(older, 0, "")
				if len(part) == 0 || part[len(part)-1] >= older || next >= older {
					t.Fatalf("older cursor stalled at %d", older)
				}
				positions, older = append(part, positions...), next
			}
			for newer > 0 {
				part, _, next := read(0, newer, "")
				if len(part) == 0 || len(part) > 40 || part[0] <= newer || (next != 0 && next <= newer) {
					t.Fatalf("newer cursor stalled at %d", newer)
				}
				positions, newer = append(positions, part...), next
			}
			if !slices.Equal(positions, want) {
				t.Fatalf("got %d positions, want %d in sequence", len(positions), len(want))
			}
			missing, _, newer := read(0, 0, "missing")
			if !slices.Equal(missing, want[len(want)-40:]) || newer != 0 {
				t.Fatal("unknown target should fall back to the latest page")
			}
		})
	}
}

func TestUnmarshalRunLazyStepsRetainsFinalPhaseReplies(t *testing.T) {
	run := model.Run{
		ID:     "run-lazy-final",
		Status: "completed",
		Items: []model.Item{
			{ID: "intro", Kind: "text", Phase: model.ItemPhaseCommentary, Text: "Scanning repo...", Status: "completed"},
			{ID: "tool-1", Kind: "tool", Title: "Scan", Text: "ok", Status: "completed"},
			{ID: "checklist", Kind: "text", Phase: model.ItemPhaseFinal, Text: "TestFlight checklist", Status: "completed"},
			{ID: "tool-2", Kind: "tool", Title: "Background scan", Text: "ok", Status: "completed"},
			{ID: "closing", Kind: "text", Phase: model.ItemPhaseFinal, Text: "Background scan done.", Status: "completed"},
		},
	}
	projected, err := unmarshalRun(JSON(run), true)
	if err != nil {
		t.Fatalf("unmarshalRun() error = %v", err)
	}
	want := run
	want.DeferCompletedSteps()
	if projected.StepCount != want.StepCount || len(projected.Items) != len(want.Items) {
		t.Fatalf("lazy projection mismatch: got items=%+v stepCount=%d, want items=%+v stepCount=%d", projected.Items, projected.StepCount, want.Items, want.StepCount)
	}
	if projected.StepCount != 3 || projected.Items[0].ID != "checklist" || projected.Items[1].ID != "closing" {
		t.Fatalf("expected final replies retained on lazy decode, got items=%+v stepCount=%d", projected.Items, projected.StepCount)
	}
}

func TestUnmarshalRunLazyStepsRetainsSubstantiveNonFinalAndImageReplies(t *testing.T) {
	run := model.Run{
		ID:     "run-lazy-substantive",
		Status: "completed",
		Items: []model.Item{
			{ID: "narration", Kind: "text", Text: "已完成抓取，接下来整理日报。", Status: "completed"},
			{ID: "tool-1", Kind: "tool", Title: "Read", Text: "ok", Status: "completed"},
			{ID: "report", Kind: "text", Text: "### 投资趋势日报\n\n核心结论与估值表。", Status: "completed"},
			{ID: "img-note", Kind: "text", Text: "附图如下。", ImageFiles: []model.ImageFile{{Path: "/tmp/a.png", Name: "a.png"}}, Status: "completed"},
			{ID: "tool-2", Kind: "tool", Title: "Write daily.md", Text: "ok", Status: "completed"},
			{ID: "closing", Kind: "text", Phase: model.ItemPhaseFinal, Text: "所有步骤已完成，文件已保存。", Status: "completed"},
		},
	}
	projected, err := unmarshalRun(JSON(run), true)
	if err != nil {
		t.Fatalf("unmarshalRun() error = %v", err)
	}
	want := run
	want.DeferCompletedSteps()
	if projected.StepCount != want.StepCount || len(projected.Items) != len(want.Items) {
		t.Fatalf("lazy projection mismatch: got items=%+v stepCount=%d, want items=%+v stepCount=%d", projected.Items, projected.StepCount, want.Items, want.StepCount)
	}
	if projected.StepCount != 3 || projected.Items[0].ID != "report" || projected.Items[1].ID != "img-note" || projected.Items[2].ID != "closing" {
		t.Fatalf("expected substantive + image + closing replies retained, got items=%+v stepCount=%d", projected.Items, projected.StepCount)
	}
}

func TestSessionRunPageWithIncludeSessionCoalescesSessionView(t *testing.T) {
	db := activityStore(t)
	ctx := t.Context()
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		session := model.Session{ID: "main", ChatID: "chat", AgentID: "agent", Kind: "main", Title: "Main Chat"}
		if _, err := tx.Exec(`UPDATE sessions SET data=? WHERE id=?`, JSON(session), session.ID); err != nil {
			return err
		}
		for ordinal := 1; ordinal <= 3; ordinal++ {
			run := model.Run{
				ID:        fmt.Sprintf("inc-run-%d", ordinal),
				AgentID:   "agent",
				ChatID:    "chat",
				SessionID: "main",
				Sequence:  int64(ordinal),
				Input:     fmt.Sprintf("turn %d", ordinal),
				Status:    "completed",
			}
			if _, err := tx.Exec(`INSERT INTO runs(id,session_id,chat_id,agent_id,command_id,input_hash,status,data)
VALUES(?,?,?,?,?,?,?,?)`, run.ID, run.SessionID, run.ChatID, run.AgentID, run.ID, run.ID, run.Status, JSON(run)); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	without, err := db.SessionRunPageWithOptions(ctx, "main", 0, 12, PageOptions{LazyToolOutputs: true, LazySteps: true})
	if err != nil {
		t.Fatalf("SessionRunPageWithOptions(without) error = %v", err)
	}
	if without.SessionView != nil {
		t.Fatalf("expected nil SessionView when IncludeSession=false, got %+v", without.SessionView)
	}

	with, err := db.SessionRunPageWithOptions(ctx, "main", 0, 12, PageOptions{LazyToolOutputs: true, LazySteps: true, IncludeSession: true})
	if err != nil {
		t.Fatalf("SessionRunPageWithOptions(with) error = %v", err)
	}
	if with.SessionView == nil || with.SessionView.Session.ID != "main" {
		t.Fatalf("expected coalesced SessionView for main, got %+v", with.SessionView)
	}
	if with.SessionView.Root == nil || with.SessionView.Root.ID != "inc-run-1" {
		t.Fatalf("expected earliest root run inc-run-1, got %+v", with.SessionView.Root)
	}
	if len(with.Runs) != 3 {
		t.Fatalf("expected 3 runs, got %d", len(with.Runs))
	}

	missing, err := db.SessionRunPageWithOptions(ctx, "nonexistent", 0, 12, PageOptions{IncludeSession: true})
	if err != nil {
		t.Fatalf("missing session should not error /runs: %v", err)
	}
	if missing.SessionView != nil || len(missing.Runs) != 0 {
		t.Fatalf("expected empty result for nonexistent session, got %+v", missing)
	}
}
