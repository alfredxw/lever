package store

import (
	"context"
	"database/sql"
	"reflect"
	"strings"
	"testing"
	"time"

	"lever/internal/model"
)

func activityStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	if err := s.Write(context.Background(), func(tx *sql.Tx) error {
		for _, query := range []string{
			`INSERT INTO agents(id,data) VALUES ('agent','{"id":"agent"}')`,
			`INSERT INTO chats(id,agent_id,data) VALUES ('chat','agent','{"id":"chat","agentId":"agent","title":"First message"}')`,
			`INSERT INTO sessions(id,chat_id,kind,data) VALUES ('main','chat','main','{}'),('topic','chat','topic','{}')`,
		} {
			if _, err := tx.Exec(query); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return s
}

func activity(t *testing.T, s *Store, sessionID string) model.Conversation {
	t.Helper()
	value, err := Get[model.Conversation](context.Background(), s.DB, "SELECT activity FROM sessions WHERE id=?", sessionID)
	if err != nil || value.ID == "" {
		t.Fatalf("missing session activity: %+v, %v", value, err)
	}
	return value
}

func TestActivityTracksMessagesAcrossConcurrentSessions(t *testing.T) {
	s := activityStore(t)
	ctx := context.Background()
	save := func(run *model.Run) {
		t.Helper()
		if err := s.Write(ctx, func(tx *sql.Tx) error {
			if run.Sequence == 0 {
				return InsertRun(tx, run, run.ID, run.ID)
			}
			return SaveRun(tx, *run)
		}); err != nil {
			t.Fatal(err)
		}
	}
	main := model.Run{ID: "first", AgentID: "agent", ChatID: "chat", SessionID: "main", Status: "running", Input: "First message", CreatedAt: time.Now().UTC().Format(time.RFC3339Nano)}
	save(&main)
	if got := activity(t, s, "main"); got.Preview != main.Input || got.UnreadSequence != 0 {
		t.Fatalf("initial message: %+v", got)
	}
	main.Items = []model.Item{{ID: "answer", Kind: "text", Text: "First reply"}}
	save(&main)
	topic := model.Run{ID: "second", AgentID: "agent", ChatID: "chat", SessionID: "topic", Status: "running", Input: "Newer topic", CreatedAt: time.Now().UTC().Format(time.RFC3339Nano)}
	save(&topic)
	main.Items = append(main.Items, model.Item{ID: "tool", Kind: "command", Text: "Tool output must not replace the newer message"})
	save(&main)
	if got := activity(t, s, "topic"); got.Preview != topic.Input {
		t.Fatalf("tool activity replaced the latest message: %+v", got)
	}
	// A reply with the same text is still a new assistant message.
	previous := activity(t, s, "topic")
	topic.Items = []model.Item{{ID: "answer", Kind: "text", Text: topic.Input}}
	save(&topic)
	if got := activity(t, s, "topic"); got.MessageAt <= previous.MessageAt {
		t.Fatalf("same-text reply did not advance message time: %+v", got)
	}
	main.Items = append(main.Items, model.Item{ID: "final", Kind: "text", Text: "Latest reply\n\nwith details"})
	main.Status, main.FinishedAt = "completed", time.Now().UTC().Format(time.RFC3339Nano)
	var before int64
	if err := s.DB.QueryRow("SELECT MAX(sequence) FROM events").Scan(&before); err != nil {
		t.Fatal(err)
	}
	save(&main)
	finished := activity(t, s, "main")
	if finished.Preview != "Latest reply with details" || finished.UnreadSequence <= before || finished.FinishedAt != main.FinishedAt {
		t.Fatalf("out-of-order completion missing: %+v", finished)
	}
	view, err := s.View(ctx, "chat", 0)
	if err != nil || view.Cursor < finished.UnreadSequence {
		t.Fatalf("view cannot acknowledge its result: %+v, %v", view, err)
	}
	if len(view.Runs) == 0 || view.Runs[0].UnreadSequence != finished.UnreadSequence {
		t.Fatalf("finished run unreadSequence = %+v, want %d", view.Runs, finished.UnreadSequence)
	}
	save(&main)
	if got := activity(t, s, "main"); !reflect.DeepEqual(got, finished) {
		t.Fatalf("repeated terminal snapshot generated new activity: %+v", got)
	}
	if savedRun, err := Get[model.Run](ctx, s.DB, "SELECT data FROM runs WHERE id=?", main.ID); err != nil || savedRun.UnreadSequence != finished.UnreadSequence {
		t.Fatalf("repeated terminal snapshot lost run unreadSequence: %+v, %v", savedRun, err)
	}
	events, _, err := s.Events(ctx, before)
	if err != nil || len(events) == 0 || events[0].Conversation == nil || !reflect.DeepEqual(*events[0].Conversation, finished) {
		t.Fatalf("replay omitted durable activity: %+v, %v", events, err)
	}
	topic.Status, topic.FinishedAt = "failed", time.Now().UTC().Format(time.RFC3339Nano)
	save(&topic)
	if got := activity(t, s, "topic"); got.Preview != topic.Input || got.UnreadSequence <= view.Cursor || got.FinishedAt != topic.FinishedAt {
		t.Fatalf("failure must notify without replacing the latest message: %+v", got)
	}
	if topicRuns, err := s.SessionRuns(ctx, "topic", 0); err != nil || len(topicRuns.Runs) != 1 || topicRuns.Runs[0].UnreadSequence != activity(t, s, "topic").UnreadSequence {
		t.Fatalf("failed topic run unreadSequence = %+v, %v", topicRuns, err)
	}
}

func TestQuietActivityPreservesMixedSessionsAndSurfacesAttention(t *testing.T) {
	s := activityStore(t)
	save := func(run *model.Run, status string) {
		t.Helper()
		run.Status = status
		if !model.Active(status) {
			run.FinishedAt = time.Now().UTC().Format(time.RFC3339Nano)
		}
		if err := s.Write(t.Context(), func(tx *sql.Tx) error {
			if run.Sequence == 0 {
				return InsertRun(tx, run, run.ID, run.ID)
			}
			return SaveRun(tx, *run)
		}); err != nil {
			t.Fatal(err)
		}
	}
	normal := model.Run{ID: "message", ChatID: "chat", SessionID: "main", AgentID: "agent", Input: "Human reply"}
	save(&normal, "completed")
	before := activity(t, s, "main")
	mixed := model.Run{ID: "mixed", ChatID: "chat", SessionID: "main", AgentID: "agent", Input: "Daily check", Quiet: true}
	save(&mixed, "running")
	save(&mixed, "completed")
	if got := activity(t, s, "main"); !reflect.DeepEqual(got, before) {
		t.Fatalf("quiet run overwrote a human conversation: %+v", got)
	}
	background := model.Run{ID: "background", ChatID: "chat", SessionID: "topic", AgentID: "agent", Input: "Check", Quiet: true}
	save(&background, "queued")
	save(&background, "running")
	save(&background, "completed")
	if err := s.backfillActivity(); err != nil {
		t.Fatal(err)
	}
	if v := activity(t, s, "topic"); !v.BackgroundOnly || v.UnreadSequence != 0 || v.MessageAt != "" {
		t.Fatalf("routine activity was promoted: %+v", v)
	}
	asking := model.Run{ID: "asking", ChatID: "chat", SessionID: "topic", AgentID: "agent", Input: "Check again", Quiet: true}
	save(&asking, "running")
	request := model.Request{ID: "approval", ChatID: "chat", SessionID: "topic", RunID: asking.ID, Title: "Approve the check?", Status: "pending"}
	if err := s.Write(t.Context(), func(tx *sql.Tx) error { return SaveRequest(tx, request) }); err != nil {
		t.Fatal(err)
	}
	save(&asking, "waiting_user")
	v := activity(t, s, "topic")
	if v.BackgroundOnly || v.Preview != request.Title || v.UnreadSequence == 0 {
		t.Fatalf("pending action was hidden: %+v", v)
	}
	if savedAsking, err := Get[model.Run](t.Context(), s.DB, "SELECT data FROM runs WHERE id=?", asking.ID); err != nil || savedAsking.UnreadSequence != v.UnreadSequence {
		t.Fatalf("waiting_user save lost pending request unreadSequence: %+v, %v", savedAsking, err)
	}
	if savedMixed, err := Get[model.Run](t.Context(), s.DB, "SELECT data FROM runs WHERE id=?", mixed.ID); err != nil || savedMixed.UnreadSequence != 0 {
		t.Fatalf("quiet completed run should not record unreadSequence: %+v, %v", savedMixed, err)
	}
	failed := model.Run{ID: "failed", ChatID: "chat", SessionID: "main", AgentID: "agent", Input: "Check again", Quiet: true}
	save(&failed, "running")
	failed.Error = "Connection failed"
	save(&failed, "failed")
	if v := activity(t, s, "main"); v.UnreadSequence <= before.UnreadSequence || v.Preview != failed.Error || v.MessageAt <= before.MessageAt {
		t.Fatalf("failure did not surface: %+v", v)
	}
}

func TestActivityBackfillsExistingHistoryOnce(t *testing.T) {
	s := activityStore(t)
	ctx := context.Background()
	for _, run := range []model.Run{
		{ID: "older", SessionID: "main", CreatedAt: "2026-11-06T00:00:00Z", FinishedAt: "2026-11-06T00:00:02.1Z", Items: []model.Item{{ID: "answer", Kind: "text", Text: "Finished last"}}},
		{ID: "newer", SessionID: "topic", CreatedAt: "2026-11-06T00:00:01Z", FinishedAt: "2026-11-06T00:00:02Z", Items: []model.Item{{ID: "answer", Kind: "text", Text: "Finished first"}}},
	} {
		run.AgentID, run.ChatID, run.Status = "agent", "chat", "completed"
		if err := s.Write(ctx, func(tx *sql.Tx) error { return InsertRun(tx, &run, run.ID, run.ID) }); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.DB.Exec("UPDATE sessions SET activity=NULL; PRAGMA user_version=5;"); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(s.Dir)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	got := activity(t, reopened, "main")
	if got.Preview != "Finished last" || got.UnreadSequence == 0 || got.MessageAt != "2026-11-06T00:00:02.100000000Z" {
		t.Fatalf("history backfill: %+v", got)
	}
	if err := reopened.backfillActivity(); err != nil {
		t.Fatal(err)
	}
	if again := activity(t, reopened, "main"); !reflect.DeepEqual(again, got) {
		t.Fatalf("backfill changed existing projection: %+v", again)
	}
}

func TestActivityPreviewBoundsUnicodeAndNonTextInput(t *testing.T) {
	text := strings.Repeat("你🙂", 90)
	if got := messagePreview(text); len([]rune(got)) != 161 || !strings.HasSuffix(got, "…") {
		t.Fatalf("invalid bounded preview: %q", got)
	}
	for _, run := range []model.Run{
		{Attachments: []model.Attachment{{Name: "diagram.png"}}},
		{References: []model.Reference{{Name: "diagram.png"}}},
		{Quote: &model.MessageQuote{Text: "diagram.png"}},
	} {
		if got := lastMessage(run).preview; got != "diagram.png" {
			t.Fatalf("missing attachment/reference/quote preview: %q", got)
		}
	}
}

func TestActivityStabilizesOnceStreamedPreviewIsFull(t *testing.T) {
	s := activityStore(t)
	ctx := context.Background()
	save := func(run *model.Run) {
		t.Helper()
		if err := s.Write(ctx, func(tx *sql.Tx) error {
			if run.Sequence == 0 {
				return InsertRun(tx, run, run.ID, run.ID)
			}
			return SaveRun(tx, *run)
		}); err != nil {
			t.Fatal(err)
		}
	}
	prefix := strings.Repeat("a", 170)
	run := model.Run{
		ID: "streaming", AgentID: "agent", ChatID: "chat", SessionID: "main",
		Status: "running", Input: "Prompt", CreatedAt: time.Now().UTC().Format(time.RFC3339Nano),
		Items: []model.Item{{ID: "answer", Kind: "text", Text: prefix, Status: "running"}},
	}
	save(&run)
	first := activity(t, s, "main")
	time.Sleep(time.Millisecond)
	run.Items[0].Text = prefix + " more streamed tokens"
	save(&run)
	if got := activity(t, s, "main"); !reflect.DeepEqual(got, first) {
		t.Fatalf("streamed delta past 160 runes churned sidebar activity: got %+v, want %+v", got, first)
	}
}

func TestActivityRepairsLegacyMessageTitles(t *testing.T) {
	s := activityStore(t)
	input := "[文档](https://example.com/" + strings.Repeat("long/", 40) + ") `\\[code]` \\[路径\\]"
	const label = `文档 \[code] [路径]`
	const namedTitle = `手动标题 \[名称]`
	if err := s.Write(context.Background(), func(tx *sql.Tx) error {
		if _, err := tx.Exec("INSERT INTO sessions(id,chat_id,kind,data) VALUES ('named','chat','topic',?)", JSON(model.Session{Title: namedTitle})); err != nil {
			return err
		}
		for _, sessionID := range []string{"main", "topic", "named"} {
			run := model.Run{ID: sessionID + "-run", SessionID: sessionID, ChatID: "chat", AgentID: "agent", Status: "completed", Input: input}
			if err := InsertRun(tx, &run, run.ID, run.ID); err != nil {
				return err
			}
		}
		if _, err := tx.Exec("UPDATE chats SET data=json_set(data,'$.source','user','$.title',?) WHERE id='chat'", clipChatTitle(input)); err != nil {
			return err
		}
		if _, err := tx.Exec("UPDATE sessions SET activity=json_set(activity,'$.title',?) WHERE id IN ('main','topic')", messagePreview(input)); err != nil {
			return err
		}
		_, err := tx.Exec("PRAGMA user_version=5")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	before := activity(t, s, "topic")
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(s.Dir)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	chat, err := Get[model.Chat](context.Background(), reopened.DB, "SELECT data FROM chats WHERE id='chat'")
	if err != nil || chat.Title != label {
		t.Fatalf("legacy Chat title = %q (%v), want %q", chat.Title, err, label)
	}
	before.Title = label
	if got := activity(t, reopened, "topic"); !reflect.DeepEqual(got, before) {
		t.Fatalf("Topic activity after title repair = %+v, want %+v", got, before)
	}
	if got := activity(t, reopened, "main").Title; got != label {
		t.Fatalf("legacy main session title = %q, want %q", got, label)
	}
	if got := activity(t, reopened, "named").Title; got != namedTitle {
		t.Fatalf("explicit title changed from %q to %q", namedTitle, got)
	}
}

func TestQuietLocalDelegationActivitySuppressionAndEscalation(t *testing.T) {
	s := activityStore(t)
	save := func(run *model.Run, status string) {
		t.Helper()
		run.Status = status
		if !model.Active(status) {
			run.FinishedAt = time.Now().UTC().Format(time.RFC3339Nano)
		}
		if err := s.Write(t.Context(), func(tx *sql.Tx) error {
			if run.Sequence == 0 {
				return InsertRun(tx, run, run.ID, run.ID)
			}
			return SaveRun(tx, *run)
		}); err != nil {
			t.Fatal(err)
		}
	}
	// Seed a topic session with an explicit task title.
	if err := s.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.Exec("INSERT INTO sessions(id,chat_id,kind,data) VALUES ('del-topic','chat','topic',?)", JSON(model.Session{Title: "Investigate timeout"}))
		return err
	}); err != nil {
		t.Fatal(err)
	}

	// 1. Quiet local delegation completing normally, even after an approval, keeps BackgroundOnly and UnreadSequence=0.
	run1 := model.Run{ID: "del-1", ChatID: "chat", SessionID: "del-topic", AgentID: "agent", Input: "Investigate timeout", Quiet: true, QuietFailure: true, LocalDelegation: true}
	save(&run1, "queued")
	save(&run1, "running")
	req := model.Request{ID: "del-req-1", ChatID: "chat", SessionID: "del-topic", RunID: run1.ID, Title: "Allow shell?", Status: "pending"}
	if err := s.Write(t.Context(), func(tx *sql.Tx) error { return SaveRequest(tx, req) }); err != nil {
		t.Fatal(err)
	}
	save(&run1, "waiting_user")
	req.Status = "answered"
	if err := s.Write(t.Context(), func(tx *sql.Tx) error { return SaveRequest(tx, req) }); err != nil {
		t.Fatal(err)
	}
	save(&run1, "completed")
	if v := activity(t, s, "del-topic"); !v.BackgroundOnly || v.UnreadSequence != 0 || v.Title != "Investigate timeout" {
		t.Fatalf("quiet local delegation should stay backgroundOnly without lingering unread: %+v", v)
	}

	// 2. Failure with QuietFailure=true (autoWake enabled) stays quiet because parent receives the receipt.
	run2 := model.Run{ID: "del-2", ChatID: "chat", SessionID: "del-topic", AgentID: "agent", Input: "Retry build", Quiet: true, QuietFailure: true, LocalDelegation: true}
	save(&run2, "running")
	run2.Error = "build failed"
	save(&run2, "failed")
	if v := activity(t, s, "del-topic"); !v.BackgroundOnly || v.UnreadSequence != 0 {
		t.Fatalf("quietFailure local delegation should not create unread: %+v", v)
	}

	// 3. Failure with QuietFailure=false (autoWake disabled) surfaces with unreadSequence > 0.
	run3 := model.Run{ID: "del-3", ChatID: "chat", SessionID: "del-topic", AgentID: "agent", Input: "Manual task", Quiet: true, QuietFailure: false, LocalDelegation: true}
	save(&run3, "running")
	run3.Error = "tool crashed"
	save(&run3, "failed")
	if v := activity(t, s, "del-topic"); v.BackgroundOnly || v.UnreadSequence == 0 || v.Preview != "tool crashed" {
		t.Fatalf("non-autoWake quiet delegation failure should surface: %+v", v)
	}

	// 4. Human takeover on a fresh quiet delegation topic promotes it to normal foreground.
	if err := s.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.Exec("INSERT INTO sessions(id,chat_id,kind,data) VALUES ('del-takeover','chat','topic',?)", JSON(model.Session{Title: "Takeover task"}))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	bg := model.Run{ID: "del-bg", ChatID: "chat", SessionID: "del-takeover", AgentID: "agent", Input: "Background step", Quiet: true, QuietFailure: true, LocalDelegation: true}
	save(&bg, "running")
	save(&bg, "completed")
	if v := activity(t, s, "del-takeover"); !v.BackgroundOnly || v.UnreadSequence != 0 {
		t.Fatalf("expected initial quiet delegation to be backgroundOnly: %+v", v)
	}
	human := model.Run{ID: "del-human", ChatID: "chat", SessionID: "del-takeover", AgentID: "agent", Input: "I will take it from here"}
	save(&human, "running")
	save(&human, "completed")
	if v := activity(t, s, "del-takeover"); v.BackgroundOnly || v.UnreadSequence == 0 {
		t.Fatalf("human reply should promote quiet delegation to foreground: %+v", v)
	}
}

func TestConversationQueryProjectsCreatedAt(t *testing.T) {
	s := activityStore(t)
	ctx := t.Context()
	const (
		chatCreated   = "2026-11-29T08:00:00Z"
		topic1Created = "2026-11-29T09:00:00.123456789Z"
		topic2Created = "2026-11-29T10:00:00Z"
	)
	if err := s.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec(`UPDATE chats SET data=json_set(data,'$.createdAt',?) WHERE id='chat'`, chatCreated); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO sessions(id,chat_id,kind,data,activity) VALUES
			('topic-1','chat','topic',?,?),
			('topic-2','chat','topic',?,?)`,
			JSON(model.Session{ID: "topic-1", ChatID: "chat", AgentID: "agent", Kind: "topic", Title: "Topic 1", CreatedAt: topic1Created}),
			JSON(model.Conversation{ID: "topic-1", ChatID: "chat", AgentID: "agent", Kind: "topic", Title: "Topic 1", MessageAt: "2026-11-29T11:00:00Z"}),
			JSON(model.Session{ID: "topic-2", ChatID: "chat", AgentID: "agent", Kind: "topic", Title: "Topic 2", CreatedAt: topic2Created}),
			JSON(model.Conversation{ID: "topic-2", ChatID: "chat", AgentID: "agent", Kind: "topic", Title: "Topic 2", MessageAt: "2026-11-29T10:05:00Z"}),
		); err != nil {
			return err
		}
		// Seed main activity without session.createdAt so it exercises chat.createdAt fallback.
		_, err := tx.Exec(`UPDATE sessions SET activity=? WHERE id='main'`,
			JSON(model.Conversation{ID: "main", ChatID: "chat", AgentID: "agent", Kind: "main", MessageAt: "2026-11-29T08:05:00Z"}))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	list, err := List[model.Conversation](ctx, s.DB, ConversationQuery+" WHERE s.activity IS NOT NULL")
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]model.Conversation{}
	for _, item := range list {
		byID[item.ID] = item
	}
	if got := byID["main"].CreatedAt; got != chatCreated {
		t.Fatalf("main createdAt = %q, want %q", got, chatCreated)
	}
	if got := byID["topic-1"].CreatedAt; got != topic1Created {
		t.Fatalf("topic-1 createdAt = %q, want %q", got, topic1Created)
	}
	if got := byID["topic-2"].CreatedAt; got != topic2Created {
		t.Fatalf("topic-2 createdAt = %q, want %q", got, topic2Created)
	}
}

func TestConversationQueryProjectsWorkingCopyNameAndFailedRunError(t *testing.T) {
	s := activityStore(t)
	ctx := context.Background()
	if err := s.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT INTO sessions(id,chat_id,kind,data,activity) VALUES
			('wt-topic','chat','topic',?,?),
			('plain-topic','chat','topic',?,?)`,
			JSON(model.Session{ID: "wt-topic", ChatID: "chat", AgentID: "agent", Kind: "topic", Title: "Proto A", WorkingCopyID: "wc-1", WorkingCopyName: "proto-a"}),
			JSON(model.Conversation{ID: "wt-topic", ChatID: "chat", AgentID: "agent", Kind: "topic", Title: "Proto A", MessageAt: "2026-11-29T11:00:00Z"}),
			JSON(model.Session{ID: "plain-topic", ChatID: "chat", AgentID: "agent", Kind: "topic", Title: "Plain", WorkingCopyName: "stale-name"}),
			JSON(model.Conversation{ID: "plain-topic", ChatID: "chat", AgentID: "agent", Kind: "topic", Title: "Plain", MessageAt: "2026-11-29T11:00:00Z"}),
		); err != nil {
			return err
		}
		noReply := model.Run{ID: "fail-no-reply", AgentID: "agent", ChatID: "chat", SessionID: "wt-topic", Status: "running", Input: "Run benchmark", CreatedAt: "2026-11-29T11:01:00Z"}
		if err := InsertRun(tx, &noReply, noReply.ID, noReply.ID); err != nil {
			return err
		}
		noReply.Status, noReply.Error, noReply.FinishedAt = "failed", "provider timed out", "2026-11-29T11:02:00Z"
		if err := SaveRun(tx, noReply); err != nil {
			return err
		}
		withReply := model.Run{ID: "fail-with-reply", AgentID: "agent", ChatID: "chat", SessionID: "plain-topic", Status: "running", Input: "Draft plan", CreatedAt: "2026-11-29T11:01:00Z"}
		if err := InsertRun(tx, &withReply, withReply.ID, withReply.ID); err != nil {
			return err
		}
		withReply.Items = []model.Item{{ID: "ans", Kind: "text", Text: "Partial progress saved"}}
		withReply.Status, withReply.Error, withReply.FinishedAt = "failed", "stream reset", "2026-11-29T11:02:00Z"
		return SaveRun(tx, withReply)
	}); err != nil {
		t.Fatal(err)
	}
	list, err := List[model.Conversation](ctx, s.DB, ConversationQuery+" WHERE s.id IN ('wt-topic','plain-topic')")
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]model.Conversation{}
	for _, item := range list {
		byID[item.ID] = item
	}
	wt := byID["wt-topic"]
	if wt.WorkingCopyID != "wc-1" || wt.WorkingCopyName != "proto-a" {
		t.Fatalf("wt-topic workingCopy = (%q, %q), want (wc-1, proto-a)", wt.WorkingCopyID, wt.WorkingCopyName)
	}
	if wt.Preview != "provider timed out" {
		t.Fatalf("wt-topic preview = %q, want %q", wt.Preview, "provider timed out")
	}
	plain := byID["plain-topic"]
	if plain.WorkingCopyName != "" {
		t.Fatalf("plain-topic workingCopyName = %q, want empty without workingCopyId", plain.WorkingCopyName)
	}
	if plain.Preview != "Partial progress saved" {
		t.Fatalf("plain-topic preview = %q, want assistant reply preserved", plain.Preview)
	}
}

func TestCancelFirstRunPreservesOpeningTopicActivity(t *testing.T) {
	s := activityStore(t)
	ctx := t.Context()
	openingTopic := model.Session{
		ID:      "opening-topic",
		ChatID:  "chat",
		AgentID: "agent",
		Kind:    "topic",
		Title:   "Option A",
		Opening: &model.TopicOpening{Brief: "Explore **Option A** tradeoffs."},
	}
	if err := s.Write(ctx, func(tx *sql.Tx) error {
		if err := InsertTopic(tx, openingTopic, openingTopic.Opening.Brief); err != nil {
			return err
		}
		run := model.Run{ID: "r-open", AgentID: "agent", ChatID: "chat", SessionID: openingTopic.ID, Status: "running", Input: "Start working"}
		if err := InsertRun(tx, &run, run.ID, run.ID); err != nil {
			return err
		}
		run.Status = "cancelled"
		if err := SaveRun(tx, run); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO sessions(id,chat_id,kind,data) VALUES ('plain-cancel','chat','topic',?)`, JSON(model.Session{ID: "plain-cancel", ChatID: "chat", AgentID: "agent", Kind: "topic"})); err != nil {
			return err
		}
		plainRun := model.Run{ID: "r-plain", AgentID: "agent", ChatID: "chat", SessionID: "plain-cancel", Status: "running", Input: "Draft"}
		if err := InsertRun(tx, &plainRun, plainRun.ID, plainRun.ID); err != nil {
			return err
		}
		plainRun.Status = "cancelled"
		return SaveRun(tx, plainRun)
	}); err != nil {
		t.Fatal(err)
	}

	got := activity(t, s, openingTopic.ID)
	if got.ID != openingTopic.ID || got.Title != "Option A" || got.Preview != "Explore **Option A** tradeoffs." || got.UnreadSequence != 0 {
		t.Fatalf("opening topic activity after cancel = %+v, want preserved title and brief preview", got)
	}
	var plainActivity sql.NullString
	if err := s.DB.QueryRowContext(ctx, "SELECT activity FROM sessions WHERE id='plain-cancel'").Scan(&plainActivity); err != nil {
		t.Fatal(err)
	}
	if plainActivity.Valid {
		t.Fatalf("plain topic activity after cancel = %q, want NULL", plainActivity.String)
	}
}

func TestUpdatingPendingRequestPreservesUnreadSequenceAndEventSessionID(t *testing.T) {
	s := activityStore(t)
	ctx := t.Context()

	run := model.Run{ID: "r-ask", AgentID: "agent", ChatID: "chat", SessionID: "topic", Status: "running", Input: "Daily debt check"}
	req := model.Request{
		ID:        "req-1",
		RunID:     run.ID,
		ChatID:    "chat",
		SessionID: "topic",
		Kind:      "question",
		Title:     "Pick cleanup scope",
		Status:    "pending",
		ExpiresAt: "2026-12-07T03:00:00Z",
	}
	if err := s.Write(ctx, func(tx *sql.Tx) error {
		if err := InsertRun(tx, &run, run.ID, run.ID); err != nil {
			return err
		}
		return SaveRequest(tx, req)
	}); err != nil {
		t.Fatal(err)
	}

	initial := activity(t, s, "topic")
	if initial.UnreadSequence == 0 || initial.Preview != req.Title {
		t.Fatalf("initial pending activity = %+v, want non-zero unreadSequence and title preview", initial)
	}

	// Clearing expiresAt (cancel-timeout) and appending clarifications keep the request pending
	// and must not advance unreadSequence after the user has opened the conversation.
	req.ExpiresAt = ""
	req.Clarifications = []model.RequestClarification{{ID: "c1", Question: "Which files?", Status: "pending"}}
	if err := s.Write(ctx, func(tx *sql.Tx) error { return SaveRequest(tx, req) }); err != nil {
		t.Fatal(err)
	}
	afterUpdate := activity(t, s, "topic")
	if afterUpdate.UnreadSequence != initial.UnreadSequence || afterUpdate.MessageAt != initial.MessageAt || afterUpdate.Preview != initial.Preview {
		t.Fatalf("pending request update mutated activity: got %+v, want %+v", afterUpdate, initial)
	}
	savedRun, err := Get[model.Run](ctx, s.DB, "SELECT data FROM runs WHERE id=?", run.ID)
	if err != nil || savedRun.UnreadSequence != initial.UnreadSequence {
		t.Fatalf("run unreadSequence after pending update = %d (%v), want %d", savedRun.UnreadSequence, err, initial.UnreadSequence)
	}

	events, _, err := s.Events(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	sawRun, sawReq := false, false
	for _, ev := range events {
		if ev.Type == "run" && ev.RunID == run.ID {
			sawRun = true
			if ev.SessionID != "topic" {
				t.Fatalf("run event SessionID = %q, want %q", ev.SessionID, "topic")
			}
		}
		if ev.Type == "request" && ev.RequestID == req.ID {
			sawReq = true
			if ev.SessionID != "topic" {
				t.Fatalf("request event SessionID = %q, want %q", ev.SessionID, "topic")
			}
		}
	}
	if !sawRun || !sawReq {
		t.Fatalf("missing events: sawRun=%v sawReq=%v", sawRun, sawReq)
	}

	// Legacy persisted events without sessionId still backfill SessionID during hydration.
	hydrated, err := s.HydrateEvents(ctx, []model.Event{{Type: "request", ChatID: "chat", RequestID: req.ID}}, true)
	if err != nil || len(hydrated) != 1 || hydrated[0].SessionID != "topic" {
		t.Fatalf("hydrated legacy request event = %+v (%v), want SessionID=topic", hydrated, err)
	}
}

func TestPromotingQuietRunMidFlightUpdatesActivityImmediately(t *testing.T) {
	s := activityStore(t)
	ctx := t.Context()

	run := model.Run{
		ID:        "r-actionable",
		AgentID:   "agent",
		ChatID:    "chat",
		SessionID: "topic",
		Status:    "running",
		Input:     "Check Feishu waiting-on threads",
		Quiet:     true,
		Items:     []model.Item{{ID: "i1", Kind: "text", Text: "Found 3 pending threads"}},
	}
	if err := s.Write(ctx, func(tx *sql.Tx) error {
		return InsertRun(tx, &run, run.ID, run.ID)
	}); err != nil {
		t.Fatal(err)
	}
	before := activity(t, s, "topic")
	if !before.BackgroundOnly || before.MessageAt != "" {
		t.Fatalf("initial quiet run activity = %+v, want backgroundOnly without messageAt", before)
	}

	// Promoting Quiet=true -> false mid-run (e.g. via lever run notify) with no
	// message text change must immediately clear backgroundOnly and populate activity.
	run.Quiet = false
	if err := s.Write(ctx, func(tx *sql.Tx) error {
		return SaveRun(tx, run)
	}); err != nil {
		t.Fatal(err)
	}
	after := activity(t, s, "topic")
	if after.BackgroundOnly || after.MessageAt == "" || after.Preview != "Found 3 pending threads" || after.Title == "" {
		t.Fatalf("promoted mid-run activity = %+v, want foreground activity with preview/title/messageAt", after)
	}
}
