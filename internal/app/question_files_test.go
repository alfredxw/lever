package app

import (
	"database/sql"
	"strings"
	"testing"

	"lever/internal/model"
	"lever/internal/store"
)

func TestQuestionAttachmentScopeAndDelivery(t *testing.T) {
	ctx := t.Context()
	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	e, _ := seedWatchExecution(t, a, "files", "token", "", false)
	f, err := a.Upload(ctx, e.run.ChatID, "report.txt", strings.NewReader("ok"))
	if err != nil {
		t.Fatal(err)
	}
	req := model.Request{ID: ID(), Kind: "question", Status: "pending", ChatID: e.run.ChatID, RunID: e.run.ID, SessionID: e.run.SessionID, Questions: []model.Question{{ID: "free", AllowAttachments: true}, {ID: "fixed"}, {ID: "secret", Secret: true}}}
	if err := a.Store.Write(ctx, func(tx *sql.Tx) error { return store.SaveRequest(tx, req) }); err != nil {
		t.Fatal(err)
	}
	ch := make(chan model.Answer, 1)
	e.requests[req.ID] = ch
	ans := model.Answer{Allow: true, Answers: map[string][]string{"fixed": {"A"}, "secret": {"x"}}, AttachmentIDs: map[string][]string{"free": {f.ID}}}
	for _, key := range []string{"fixed", "secret", "unknown"} {
		ans.AttachmentIDs[key] = []string{f.ID}
		if err := a.Answer(ctx, req.ID, ans); err == nil {
			t.Fatal(key)
		}
		delete(ans.AttachmentIDs, key)
	}
	other, err := a.CreateChat(ctx, e.run.AgentID, "Other")
	if err != nil {
		t.Fatal(err)
	}
	bad, err := a.Upload(ctx, other.ID, "other.txt", strings.NewReader("bad"))
	if err != nil {
		t.Fatal(err)
	}
	ans.AttachmentIDs["free"] = []string{bad.ID}
	if err := a.Answer(ctx, req.ID, ans); err == nil {
		t.Fatal("accepted cross-chat file")
	}
	ans.AttachmentIDs["free"] = []string{f.ID}
	if err := a.Answer(ctx, req.ID, ans); err != nil {
		t.Fatal(err)
	}
	out := <-ch
	if out.Answers["free"][0] != "Attachment: "+a.AttachmentPath(f) || len(ans.Answers["free"]) != 0 {
		t.Fatal("bad attachment path")
	}
	if err := a.DeleteAttachment(ctx, f.ID); err == nil {
		t.Fatal("deleted answered attachment")
	}
}
