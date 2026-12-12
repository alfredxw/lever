package store

import (
	"database/sql"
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
