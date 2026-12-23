package store

import (
	"database/sql"
	"encoding/json"
	"strings"
	"testing"

	"lever/internal/model"
)

func TestProgressIsAReadOverlayNotACommit(t *testing.T) {
	s := activityStore(t)
	item := model.Item{ID: "answer", Kind: "text", Status: "running", Text: "one"}
	run := model.Run{ID: "run", ChatID: "chat", SessionID: "main", AgentID: "agent", Status: "running", Items: []model.Item{item}}
	if err := s.Write(t.Context(), func(tx *sql.Tx) error { return InsertRun(tx, &run, run.ID, run.ID) }); err != nil {
		t.Fatal(err)
	}
	watch, stop := s.LiveText.Subscribe("chat")
	defer stop()
	other, stopOther := s.LiveText.Subscribe("private")
	defer stopOther()
	var before, after int64
	if err := s.DB.QueryRow("SELECT max(sequence) FROM events").Scan(&before); err != nil {
		t.Fatal(err)
	}
	s.LiveText.Checkpoint(run.ID, item, 11)
	s.LiveText.Publish(run, item.ID, 11, " two")
	select {
	case e := <-watch:
		if e.Sequence != 0 || e.Run != nil || e.RunID != run.ID || e.Progress.Text != "one two" || e.Progress.Base != "" || e.Progress.Append != "" {
			t.Fatal(e)
		}
	default:
		t.Fatal("missing frame")
	}
	select {
	case <-other:
		t.Fatal("unrelated chat received a frame")
	default:
	}
	current, err := s.ReadRun(t.Context(), run.ID, true)
	if err != nil || current.Items[0].Text != "one two" {
		t.Fatal(current.Items, err)
	}
	chat, err := s.ChatPage(t.Context(), "chat", 0, 40)
	if err != nil || len(chat.Runs) != 1 || chat.Runs[0].Items[0].Text != "one two" {
		t.Fatal(chat.Runs, err)
	}
	session, err := s.SessionRunPage(t.Context(), "main", 0, 40)
	if err != nil || len(session.Runs) != 1 || session.Runs[0].Items[0].Text != "one two" {
		t.Fatal(session.Runs, err)
	}
	var stored string
	if err := s.DB.QueryRow("SELECT data->>'$.items[0].text',(SELECT max(sequence) FROM events) FROM runs WHERE id=?", run.ID).Scan(&stored, &after); err != nil || stored != "one" || before != after {
		t.Fatalf("stored=%q cursor=%d/%d err=%v", stored, before, after, err)
	}
	run.Items[0].Text, run.Items[0].Status = "final", "completed"
	s.LiveText.Overlay(&run)
	if run.Items[0].Text != "final" {
		t.Fatal("late progress replaced final item")
	}
	s.LiveText.Checkpoint(run.ID, item, 12)
	s.LiveText.Publish(run, item.ID, 11, " from previous block")
	select {
	case event := <-watch:
		t.Fatal("accepted old checkpoint after reusing the same item ID and text", event)
	default:
	}
}

func TestReplayPageCoalescesInterleavedRunsInSequenceOrder(t *testing.T) {
	s := activityStore(t)
	err := s.Write(t.Context(), func(tx *sql.Tx) error {
		events := []model.Event{
			{Type: "run", ChatID: "c1", RunID: "r1"},
			{Type: "run", ChatID: "c2", RunID: "r2"},
			{Type: "run", ChatID: "c1", RunID: "r1"},
			{Type: "request", ChatID: "c1", RunID: "r1", RequestID: "req1"},
			{Type: "run", ChatID: "c2", RunID: "r2"},
			{Type: "run", ChatID: "c1", RunID: "r1"},
		}
		for _, e := range events {
			if err := Event(tx, e); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	page, err := s.ReplayPage(t.Context(), 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Events) != 3 {
		t.Fatalf("expected 3 coalesced events, got %d: %+v", len(page.Events), page.Events)
	}
	if page.Events[0].Type != "request" || page.Events[1].RunID != "r2" || page.Events[2].RunID != "r1" {
		t.Fatalf("unexpected coalesced order: %+v", page.Events)
	}
	if !(page.Events[0].Sequence < page.Events[1].Sequence && page.Events[1].Sequence < page.Events[2].Sequence) {
		t.Fatalf("sequences not strictly ascending: %+v", page.Events)
	}
}

func TestMessagePreviewCollapsesWhitespaceAndStopsAt160Runes(t *testing.T) {
	got := messagePreview("  hello\t\n  world   ")
	if got != "hello world" {
		t.Fatalf("got %q", got)
	}
	long := ""
	for range 200 {
		long += "中"
	}
	trimmed := messagePreview(" \n " + long)
	runes := []rune(trimmed)
	if len(runes) != 161 || runes[160] != '…' {
		t.Fatalf("expected 160 runes + ellipsis, got len=%d tail=%q", len(runes), string(runes[len(runes)-1]))
	}
}

func TestLiveTextCheckpointAnchoredDeltaForLargeBase(t *testing.T) {
	s := activityStore(t)
	// Base >= 2 KiB containing ASCII, CJK (3 UTF-8 bytes / 1 UTF-16 code unit),
	// and emoji (4 UTF-8 bytes / 2 UTF-16 code units) so UTF-8 len != UTF-16 len.
	base1 := strings.Repeat("a中🌱", 400) // 400 * (1+3+4) = 3200 UTF-8 bytes; 400 * (1+1+2) = 1600 UTF-16 units
	wantOffset := model.UTF16Len(base1)
	if wantOffset != 1600 {
		t.Fatalf("UTF16Len = %d, want 1600", wantOffset)
	}
	item := model.Item{ID: "answer", Kind: "text", Status: "running", Text: base1}
	run := model.Run{ID: "run-large", ChatID: "chat", SessionID: "main", AgentID: "agent", Status: "running", Items: []model.Item{item}}
	if err := s.Write(t.Context(), func(tx *sql.Tx) error { return InsertRun(tx, &run, run.ID, run.ID) }); err != nil {
		t.Fatal(err)
	}
	watch, stop := s.LiveText.Subscribe("chat")
	defer stop()

	// 1. First large checkpoint has no previous durable base >= 2 KiB yet, so it
	// must emit full Text instead of an offset that could race ahead of :chat:.
	s.LiveText.Checkpoint(run.ID, item, 1)
	s.LiveText.Publish(run, item.ID, 1, "增量1")
	select {
	case ev := <-watch:
		if ev.Progress == nil {
			t.Fatal("missing progress")
		}
		if ev.Progress.Offset != 0 || ev.Progress.Delta != "" || ev.Progress.Text != base1+"增量1" || ev.Progress.Rev != 1 {
			t.Fatalf("expected full text on first large checkpoint to prevent offset-ahead race, got %+v", ev.Progress)
		}
	default:
		t.Fatal("missing first frame")
	}

	// 2. Subsequent checkpoint advances base to base2 (prefixing base1). Deltas
	// must anchor to prevBase (base1) and carry (base2-base1) + append, staying
	// O(window) while never referencing an offset ahead of base1.
	base2 := base1 + "第二段"
	item2 := model.Item{ID: "answer", Kind: "text", Status: "running", Text: base2}
	run.Items = []model.Item{item2}
	if err := s.Write(t.Context(), func(tx *sql.Tx) error { return SaveRun(tx, run) }); err != nil {
		t.Fatal(err)
	}
	s.LiveText.Checkpoint(run.ID, item2, 2)
	s.LiveText.Publish(run, item2.ID, 2, "增量2")
	select {
	case ev := <-watch:
		if ev.Progress == nil {
			t.Fatal("missing progress")
		}
		if ev.Progress.Text != "" || ev.Progress.Offset != wantOffset || ev.Progress.Delta != "第二段增量2" || ev.Progress.Rev != 2 {
			t.Fatalf("expected prevBase-anchored delta, got %+v", ev.Progress)
		}
		// Wire JSON must not repeat the 3200-byte base1.
		wire := JSON(ev)
		if len(wire) >= 512 {
			t.Fatalf("expected compact delta wire frame, got %d bytes", len(wire))
		}
	default:
		t.Fatal("missing delta frame")
	}

	// Overlay for HTTP reads must still return the full stitched text.
	current, err := s.ReadRun(t.Context(), run.ID, true)
	if err != nil || current.Items[0].Text != base2+"增量2" {
		t.Fatalf("overlay mismatch: len=%d err=%v", len(current.Items[0].Text), err)
	}

	// Latest() must preserve the prevBase-anchored delta contract.
	probe := model.Event{RunID: run.ID, Progress: &model.TextProgress{ID: item2.ID}}
	if !s.LiveText.Latest(&probe) || probe.Progress.Offset != wantOffset || probe.Progress.Delta != "第二段增量2" || probe.Progress.Text != "" {
		t.Fatalf("unexpected Latest progress: %+v", probe.Progress)
	}

	// 3. Rewritten checkpoint text that does not extend prevBase falls back to full Text.
	rewritten := strings.Repeat("b", 2400)
	item3 := model.Item{ID: "answer", Kind: "text", Status: "running", Text: rewritten}
	s.LiveText.Checkpoint(run.ID, item3, 3)
	s.LiveText.Publish(run, item3.ID, 3, "!")
	select {
	case ev := <-watch:
		if ev.Progress == nil || ev.Progress.Offset != 0 || ev.Progress.Delta != "" || ev.Progress.Text != rewritten+"!" {
			t.Fatalf("expected fallback to full text after non-prefix rewrite, got %+v", ev.Progress)
		}
	default:
		t.Fatal("missing rewrite frame")
	}
}

func TestLiveTextSubscribeBuffersConcurrentRuns(t *testing.T) {
	s := activityStore(t)
	watch, stop := s.LiveText.Subscribe("")
	defer stop()

	const numRuns = 16
	for i := range numRuns {
		rid := "run-" + string(rune('a'+i))
		cid := "chat-" + string(rune('a'+i))
		item := model.Item{ID: "answer", Kind: "text", Status: "running", Text: "start "}
		run := model.Run{ID: rid, ChatID: cid, SessionID: "sess-" + rid, AgentID: "agent", Status: "running", Items: []model.Item{item}}
		s.LiveText.Checkpoint(rid, item, 1)
		s.LiveText.Publish(run, item.ID, 1, "chunk")
	}
	got := 0
	for {
		select {
		case <-watch:
			got++
		default:
			if got != numRuns {
				t.Fatalf("expected all %d concurrent run-progress frames buffered without drops, got %d", numRuns, got)
			}
			return
		}
	}
}

func TestHydrateSessionRuntimeStripsInternalAndCoalesces(t *testing.T) {
	s := activityStore(t)
	rt := model.SessionRuntime{
		Context:        &model.ContextUsage{Used: 42000, Window: 200000, PromptCacheExpiresAt: 1893456000000},
		PromptedAt:     "2026-12-22T00:00:00Z",
		MemoryInjected: true,
	}
	if err := s.Write(t.Context(), func(tx *sql.Tx) error {
		if _, err := tx.Exec("UPDATE sessions SET data=json_set(data,'$.runtime',json(?)) WHERE id='main'", JSON(rt)); err != nil {
			return err
		}
		for range 3 {
			if err := Event(tx, model.Event{Type: "session-runtime", ChatID: "chat", SessionID: "main", Runtime: &rt}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// Stored events must not persist inline runtime blobs.
	var storedRaw string
	if err := s.ReadDB().QueryRow("SELECT data FROM events ORDER BY sequence DESC LIMIT 1").Scan(&storedRaw); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(storedRaw, "promptCacheExpiresAt") {
		t.Fatalf("events table should not store raw runtime payload: %s", storedRaw)
	}

	// ReplayPage must coalesce multiple session-runtime events for the same session.
	page, err := s.ReplayPage(t.Context(), 0)
	if err != nil {
		t.Fatal(err)
	}
	rtEvents := 0
	for _, ev := range page.Events {
		if ev.Type == "session-runtime" {
			rtEvents++
		}
	}
	if rtEvents != 1 {
		t.Fatalf("expected 1 coalesced session-runtime event, got %d: %+v", rtEvents, page.Events)
	}

	// HydrateEvents must attach sanitized Runtime and populate missing AgentID.
	hydrated, err := s.HydrateEvents(t.Context(), page.Events, true)
	if err != nil {
		t.Fatal(err)
	}
	var got model.Event
	for _, ev := range hydrated {
		if ev.Type == "session-runtime" {
			got = ev
		}
	}
	if got.AgentID != "agent" {
		t.Fatalf("expected AgentID hydrated from session, got %q", got.AgentID)
	}
	if got.Runtime == nil || got.Runtime.Context == nil || got.Runtime.Context.Used != 42000 {
		t.Fatalf("expected hydrated Context, got %+v", got.Runtime)
	}
	if got.Runtime.PromptedAt != "" || got.Runtime.MemoryInjected {
		t.Fatalf("expected internal runtime fields stripped, got %+v", got.Runtime)
	}

	// Clearing runtime to null must hydrate as non-nil empty struct so JSON carries "runtime":{}.
	if err := s.Write(t.Context(), func(tx *sql.Tx) error {
		if _, err := tx.Exec("UPDATE sessions SET data=json_remove(data,'$.runtime') WHERE id='main'"); err != nil {
			return err
		}
		return Event(tx, model.Event{Type: "session-runtime", ChatID: "chat", SessionID: "main"})
	}); err != nil {
		t.Fatal(err)
	}
	page2, err := s.ReplayPage(t.Context(), page.Cursor)
	if err != nil {
		t.Fatal(err)
	}
	hydrated2, err := s.HydrateEvents(t.Context(), page2.Events, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(hydrated2) != 1 || hydrated2[0].Runtime == nil {
		t.Fatalf("expected non-nil empty runtime on cleared session, got %+v", hydrated2)
	}
	var rawMap map[string]any
	if err := json.Unmarshal([]byte(JSON(hydrated2[0])), &rawMap); err != nil {
		t.Fatal(err)
	}
	if _, ok := rawMap["runtime"]; !ok {
		t.Fatalf("expected explicit empty runtime key in JSON: %v", rawMap)
	}
}
