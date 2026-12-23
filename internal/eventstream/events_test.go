package eventstream

import (
	"testing"

	"lever/internal/model"
)

func TestSignalPreservesClearedFields(t *testing.T) {
	in := model.Event{
		Type:                 "conversation-cleared",
		Sequence:             42,
		Epoch:                "ep-1",
		ChatID:               "chat-1",
		SessionID:            "sess-1",
		RunID:                "run-1",
		RequestID:            "req-1",
		ReadSequence:         10,
		ReadAt:               1700000001,
		ManualUnreadSequence: 11,
		ReadAheadChanged:     true,
		ClearedSequence:      40,
		ClearedAt:            1700000002,
		NodeID:               "node-1",
		TaskNoteID:           "note-1",
		TaskNoteVersion:      "v3",
		Run:                  &model.Run{ID: "run-1", Input: "secret"},
	}
	got := signal(in)
	if got.ClearedSequence != 40 || got.ClearedAt != 1700000002 {
		t.Fatalf("signal dropped cleared fields: %+v", got)
	}
	if got.ReadSequence != 10 || got.ReadAt != 1700000001 || got.ManualUnreadSequence != 11 || !got.ReadAheadChanged {
		t.Fatalf("signal dropped read fields: %+v", got)
	}
	if got.Run != nil {
		t.Fatalf("signal must strip hydrated Run payload: %+v", got.Run)
	}
}
