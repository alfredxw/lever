package larkx

import (
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"lever/internal/model"
)

func seedTestArchive(t *testing.T, dir string, now int64) {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(dir, ArchiveDBFile))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	schema := `
	CREATE TABLE meta (key TEXT PRIMARY KEY, value TEXT NOT NULL);
	CREATE TABLE messages (
		msg_id TEXT PRIMARY KEY, chat_id TEXT NOT NULL, chat_name TEXT NOT NULL DEFAULT '',
		chat_type TEXT NOT NULL DEFAULT 'group', thread_key TEXT NOT NULL, thread_id TEXT NOT NULL DEFAULT '',
		parent_id TEXT NOT NULL DEFAULT '', position INTEGER NOT NULL DEFAULT 0,
		sender_id TEXT NOT NULL DEFAULT '', sender_name TEXT NOT NULL DEFAULT '',
		from_bot INTEGER NOT NULL DEFAULT 0, is_mine INTEGER NOT NULL DEFAULT 0,
		is_at_me INTEGER NOT NULL DEFAULT 0, is_at_all INTEGER NOT NULL DEFAULT 0,
		msg_type INTEGER NOT NULL DEFAULT 4, text TEXT NOT NULL DEFAULT '',
		links_json TEXT NOT NULL DEFAULT '[]', app_link TEXT NOT NULL DEFAULT '',
		trigger_reason TEXT NOT NULL DEFAULT '', is_context_only INTEGER NOT NULL DEFAULT 0,
		created_at INTEGER NOT NULL DEFAULT 0, captured_at INTEGER NOT NULL DEFAULT 0
	);
	CREATE TABLE threads (
		thread_key TEXT PRIMARY KEY, chat_id TEXT NOT NULL, chat_name TEXT NOT NULL DEFAULT '',
		chat_type TEXT NOT NULL DEFAULT 'group', thread_id TEXT NOT NULL DEFAULT '',
		title TEXT NOT NULL DEFAULT '', triggers TEXT NOT NULL DEFAULT '',
		participants_json TEXT NOT NULL DEFAULT '[]', message_count INTEGER NOT NULL DEFAULT 0,
		signal_count INTEGER NOT NULL DEFAULT 0, first_msg_at INTEGER NOT NULL DEFAULT 0,
		last_msg_at INTEGER NOT NULL DEFAULT 0, last_msg_id TEXT NOT NULL DEFAULT '',
		last_signal_at INTEGER NOT NULL DEFAULT 0, last_signal_id TEXT NOT NULL DEFAULT '',
		last_sender_id TEXT NOT NULL DEFAULT '', last_sender_name TEXT NOT NULL DEFAULT '',
		last_sender_is_me INTEGER NOT NULL DEFAULT 0, last_preview TEXT NOT NULL DEFAULT '',
		my_last_reply_at INTEGER NOT NULL DEFAULT 0, other_last_msg_at INTEGER NOT NULL DEFAULT 0,
		app_link TEXT NOT NULL DEFAULT '', updated_seq INTEGER NOT NULL DEFAULT 0
	);
	CREATE TABLE watched_threads (
		chat_id TEXT NOT NULL, thread_id TEXT NOT NULL, reason TEXT NOT NULL DEFAULT '',
		updated_at INTEGER NOT NULL DEFAULT 0, expires_at INTEGER NOT NULL DEFAULT 0,
		PRIMARY KEY (chat_id, thread_id)
	);`
	if _, err := db.Exec(schema); err != nil {
		t.Fatal(err)
	}
	// Thread 1: settled mention awaiting my reply (2 hours ago), seq=1.
	if _, err := db.Exec(`INSERT INTO messages(msg_id,chat_id,chat_name,chat_type,thread_key,thread_id,sender_id,sender_name,is_at_me,text,links_json,trigger_reason,created_at)
		VALUES('101','66','研发群','group','thread:66:101','101','34','张三',1,'支付接口超时了，帮忙看下','["https://example.com/pr/1"]','mention',?)`, now-7200); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO threads(thread_key,chat_id,chat_name,chat_type,thread_id,title,triggers,participants_json,message_count,signal_count,first_msg_at,last_msg_at,last_msg_id,last_signal_at,last_signal_id,last_sender_id,last_sender_name,last_sender_is_me,last_preview,my_last_reply_at,other_last_msg_at,updated_seq)
		VALUES('thread:66:101','66','研发群','group','101','研发群 · 支付接口超时','mention','["张三"]',1,1,?,?,'101',?,'101','34','张三',0,'支付接口超时了，帮忙看下',0,?,1)`,
		now-7200, now-7200, now-7200, now-7200); err != nil {
		t.Fatal(err)
	}
	// Thread 2: DM where I sent the last message 30 hours ago (waiting_on), seq=2.
	if _, err := db.Exec(`INSERT INTO messages(msg_id,chat_id,chat_name,chat_type,thread_key,sender_id,sender_name,is_mine,text,trigger_reason,created_at)
		VALUES('201','77','李四','dm','dm:77','12','我',1,'麻烦帮忙 review 一下这个方案','dm,my_reply',?)`, now-30*3600); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO threads(thread_key,chat_id,chat_name,chat_type,title,triggers,participants_json,message_count,signal_count,first_msg_at,last_msg_at,last_msg_id,last_signal_at,last_signal_id,last_sender_id,last_sender_name,last_sender_is_me,last_preview,my_last_reply_at,other_last_msg_at,updated_seq)
		VALUES('dm:77','77','李四','dm','李四','dm,my_reply','["我"]',1,1,?,?,'201',?,'201','12','我',1,'麻烦帮忙 review 一下这个方案',?,0,2)`,
		now-30*3600, now-30*3600, now-30*3600, now-30*3600); err != nil {
		t.Fatal(err)
	}
	// Thread 3: still active (10s ago, should wait for quietSeconds=45), seq=3.
	if _, err := db.Exec(`INSERT INTO messages(msg_id,chat_id,chat_name,chat_type,thread_key,sender_id,sender_name,is_at_me,text,trigger_reason,created_at)
		VALUES('301','88','发布群','group','chat:88','56','王五',1,'正在输入第一句','mention',?)`, now-10); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO threads(thread_key,chat_id,chat_name,chat_type,title,triggers,participants_json,message_count,signal_count,first_msg_at,last_msg_at,last_msg_id,last_signal_at,last_signal_id,last_sender_id,last_sender_name,last_sender_is_me,last_preview,my_last_reply_at,other_last_msg_at,updated_seq)
		VALUES('chat:88','88','发布群','group','发布群 · 正在输入','mention','["王五"]',1,1,?,?,'301',?,'301','56','王五',0,'正在输入第一句',0,?,3)`,
		now-10, now-10, now-10, now-10); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO watched_threads(chat_id,thread_id,reason,updated_at,expires_at) VALUES('66','101','mention',?,?)`, now, now+86400); err != nil {
		t.Fatal(err)
	}
}

func TestEventSourceDebounceAndFilters(t *testing.T) {
	dir := t.TempDir()
	baseNow := time.Unix(1_765_000_000, 0)
	seedTestArchive(t, dir, baseNow.Unix())

	currentNow := baseNow
	src := EventSource{
		Resolve: func(context.Context) (ArchiveTarget, error) {
			return ArchiveTarget{PluginID: PluginID, ArchiveDir: dir, SignedIn: true, Enabled: true}, nil
		},
		Now: func() time.Time { return currentNow },
	}

	// Empty cursor initializes to head without flooding historical items.
	initBatch, err := src.Poll(context.Background(), map[string]string{}, "", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(initBatch.Events) != 0 || initBatch.Cursor != "3" {
		t.Fatalf("unexpected initial batch: %+v", initBatch)
	}

	// Polling from "0" with quietSeconds=45 and ignoreMineOnly=true emits thread 1, skips thread 2 (mine), holds thread 3 (10s old).
	batch, err := src.Poll(context.Background(), map[string]string{
		"triggers":       "mention,dm",
		"quietSeconds":   "45",
		"ignoreMineOnly": "true",
	}, "0", 10)
	if err != nil {
		t.Fatal(err)
	}
	if batch.Cursor != "2" || len(batch.Events) != 1 || batch.Events[0].Key != "thread:66:101:101" {
		t.Fatalf("unexpected debounced batch: cursor=%q events=%d", batch.Cursor, len(batch.Events))
	}
	var payload map[string]any
	if err := json.Unmarshal(batch.Events[0].Payload, &payload); err != nil {
		t.Fatal(err)
	}
	if payload["untrusted"] != true || payload["resourceId"] != "lever.larkx/messages/thread:66:101" {
		t.Fatalf("unexpected payload metadata: %+v", payload)
	}

	// Advance clock by 60s; thread 3 settles and emits cleanly.
	currentNow = baseNow.Add(60 * time.Second)
	nextBatch, err := src.Poll(context.Background(), map[string]string{
		"triggers":     "mention,dm",
		"quietSeconds": "45",
	}, batch.Cursor, 10)
	if err != nil {
		t.Fatal(err)
	}
	if nextBatch.Cursor != "3" || len(nextBatch.Events) != 1 || nextBatch.Events[0].Key != "chat:88:301" {
		t.Fatalf("unexpected settled batch: cursor=%q events=%+v", nextBatch.Cursor, nextBatch.Events)
	}
}

func TestResourceSourceQueryCJKStatesAndPaging(t *testing.T) {
	dir := t.TempDir()
	baseNow := time.Unix(1_765_000_000, 0)
	seedTestArchive(t, dir, baseNow.Unix())

	src := ResourceSource{
		Resolve: func(context.Context) (ArchiveTarget, error) {
			return ArchiveTarget{PluginID: PluginID, ArchiveDir: dir, SignedIn: true, Enabled: true}, nil
		},
		Now: func() time.Time { return baseNow },
	}
	ready, _, stats := src.Info(context.Background())
	if !ready || stats["messages"].(int64) != 3 || stats["threads"].(int64) != 3 {
		t.Fatalf("unexpected Info: ready=%v stats=%+v", ready, stats)
	}

	// 2-char CJK substring search must match message body.
	cjk, err := src.Query(context.Background(), model.ResourceQueryInput{Query: "超时"})
	if err != nil || len(cjk.Items) != 1 || cjk.Items[0].ItemID != "thread:66:101" {
		t.Fatalf("expected CJK hit thread:66:101, got %+v err=%v", cjk, err)
	}

	// waiting_on + minAge=24h catches DM sent 30h ago.
	waiting, err := src.Query(context.Background(), model.ResourceQueryInput{
		Params: map[string]any{"state": "waiting_on", "minAge": "24h"},
	})
	if err != nil || len(waiting.Items) != 1 || waiting.Items[0].ItemID != "dm:77" {
		t.Fatalf("expected waiting_on hit dm:77, got %+v err=%v", waiting, err)
	}

	// awaiting_me returns threads 1 and 3.
	awaiting, err := src.Query(context.Background(), model.ResourceQueryInput{
		Params: map[string]any{"state": "awaiting_me"},
	})
	if err != nil || len(awaiting.Items) != 2 {
		t.Fatalf("expected 2 awaiting_me hits, got %+v err=%v", awaiting, err)
	}

	// UTF-8 byte pagination returns full text without cutting multi-byte runes.
	first, err := src.Read(context.Background(), "thread:66:101", 0, 80)
	if err != nil || first.NextOffset == 0 || !first.Untrusted {
		t.Fatalf("unexpected first page: %+v err=%v", first, err)
	}
	rest, err := src.Read(context.Background(), "thread:66:101", first.NextOffset, 4096)
	if err != nil || rest.NextOffset != 0 {
		t.Fatalf("unexpected second page: %+v err=%v", rest, err)
	}
	if full := first.Text + rest.Text; len(full) == 0 {
		t.Fatal("expected non-empty combined document")
	}

	// Stats & clear files helper.
	st := ReadArchiveStats(context.Background(), dir, true)
	if st.Messages != 3 || st.Threads != 3 || st.SizeBytes <= 0 {
		t.Fatalf("unexpected stats: %+v", st)
	}
	if err := ClearArchiveFiles(dir); err != nil {
		t.Fatal(err)
	}
	after := ReadArchiveStats(context.Background(), dir, true)
	if after.Messages != 0 || after.Threads != 0 {
		t.Fatalf("expected cleared stats, got %+v", after)
	}
}

func seedTestArchiveWithReactions(t *testing.T, dir string, now int64) {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(dir, ArchiveDBFile))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	schema := `
	CREATE TABLE meta (key TEXT PRIMARY KEY, value TEXT NOT NULL);
	CREATE TABLE messages (
		msg_id TEXT PRIMARY KEY, chat_id TEXT NOT NULL, chat_name TEXT NOT NULL DEFAULT '',
		chat_type TEXT NOT NULL DEFAULT 'group', thread_key TEXT NOT NULL, thread_id TEXT NOT NULL DEFAULT '',
		parent_id TEXT NOT NULL DEFAULT '', position INTEGER NOT NULL DEFAULT 0,
		sender_id TEXT NOT NULL DEFAULT '', sender_name TEXT NOT NULL DEFAULT '',
		from_bot INTEGER NOT NULL DEFAULT 0, is_mine INTEGER NOT NULL DEFAULT 0,
		is_at_me INTEGER NOT NULL DEFAULT 0, is_at_all INTEGER NOT NULL DEFAULT 0,
		msg_type INTEGER NOT NULL DEFAULT 4, text TEXT NOT NULL DEFAULT '',
		links_json TEXT NOT NULL DEFAULT '[]', app_link TEXT NOT NULL DEFAULT '',
		trigger_reason TEXT NOT NULL DEFAULT '', is_context_only INTEGER NOT NULL DEFAULT 0,
		created_at INTEGER NOT NULL DEFAULT 0, captured_at INTEGER NOT NULL DEFAULT 0
	);
	CREATE TABLE threads (
		thread_key TEXT PRIMARY KEY, chat_id TEXT NOT NULL, chat_name TEXT NOT NULL DEFAULT '',
		chat_type TEXT NOT NULL DEFAULT 'group', thread_id TEXT NOT NULL DEFAULT '',
		title TEXT NOT NULL DEFAULT '', triggers TEXT NOT NULL DEFAULT '',
		participants_json TEXT NOT NULL DEFAULT '[]', message_count INTEGER NOT NULL DEFAULT 0,
		signal_count INTEGER NOT NULL DEFAULT 0, first_msg_at INTEGER NOT NULL DEFAULT 0,
		last_msg_at INTEGER NOT NULL DEFAULT 0, last_msg_id TEXT NOT NULL DEFAULT '',
		last_signal_at INTEGER NOT NULL DEFAULT 0, last_signal_id TEXT NOT NULL DEFAULT '',
		last_sender_id TEXT NOT NULL DEFAULT '', last_sender_name TEXT NOT NULL DEFAULT '',
		last_sender_is_me INTEGER NOT NULL DEFAULT 0, last_preview TEXT NOT NULL DEFAULT '',
		my_last_reply_at INTEGER NOT NULL DEFAULT 0, other_last_msg_at INTEGER NOT NULL DEFAULT 0,
		my_last_reaction_at INTEGER NOT NULL DEFAULT 0, other_last_reaction_at INTEGER NOT NULL DEFAULT 0,
		my_acked_latest_other INTEGER NOT NULL DEFAULT 0, other_acked_latest_mine INTEGER NOT NULL DEFAULT 0,
		last_reaction_at INTEGER NOT NULL DEFAULT 0, last_reactions_json TEXT NOT NULL DEFAULT '[]',
		app_link TEXT NOT NULL DEFAULT '', updated_seq INTEGER NOT NULL DEFAULT 0
	);
	CREATE TABLE message_reactions (
		msg_id TEXT NOT NULL, reaction_type TEXT NOT NULL, user_id TEXT NOT NULL,
		user_name TEXT NOT NULL DEFAULT '', is_mine INTEGER NOT NULL DEFAULT 0,
		updated_at INTEGER NOT NULL DEFAULT 0,
		PRIMARY KEY (msg_id, reaction_type, user_id)
	);
	CREATE TABLE watched_threads (
		chat_id TEXT NOT NULL, thread_id TEXT NOT NULL, reason TEXT NOT NULL DEFAULT '',
		updated_at INTEGER NOT NULL DEFAULT 0, expires_at INTEGER NOT NULL DEFAULT 0,
		PRIMARY KEY (chat_id, thread_id)
	);`
	if _, err := db.Exec(schema); err != nil {
		t.Fatal(err)
	}
	// Thread 1: DM from colleague, I clicked OK -> NOT awaiting_me, IS has_my_reply, reaction updated at now-60.
	if _, err := db.Exec(`INSERT INTO messages(msg_id,chat_id,chat_name,chat_type,thread_key,sender_id,sender_name,text,trigger_reason,created_at)
		VALUES('101','61','邓波','dm','dm:61','31','邓波','这个字段帮确认一下','dm',?)`, now-3600); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO message_reactions(msg_id,reaction_type,user_id,user_name,is_mine,updated_at)
		VALUES('101','OK','12','','1',?)`, now-60); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO threads(thread_key,chat_id,chat_name,chat_type,title,triggers,participants_json,message_count,signal_count,first_msg_at,last_msg_at,last_msg_id,last_signal_at,last_signal_id,last_sender_id,last_sender_name,last_sender_is_me,last_preview,my_last_reply_at,other_last_msg_at,my_last_reaction_at,my_acked_latest_other,last_reaction_at,last_reactions_json,updated_seq)
		VALUES('dm:61','61','邓波','dm','邓波','dm','["邓波"]',1,1,?,?,'101',?,'101','31','邓波',0,'这个字段帮确认一下',0,?,?,1,?,'[{"type":"OK","count":1,"users":["我"],"hasMine":true}]',1)`,
		now-3600, now-3600, now-3600, now-3600, now-60, now-60); err != nil {
		t.Fatal(err)
	}

	// Thread 2: DM from me, colleague clicked OK -> NOT waiting_on.
	if _, err := db.Exec(`INSERT INTO messages(msg_id,chat_id,chat_name,chat_type,thread_key,sender_id,sender_name,is_mine,text,trigger_reason,created_at)
		VALUES('201','62','王小松','dm','dm:62','12','我',1,'风神数据集加 sub_skill 字段','dm,my_reply',?)`, now-30*3600); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO message_reactions(msg_id,reaction_type,user_id,user_name,is_mine,updated_at)
		VALUES('201','OK','32','王小松',0,?)`, now-30*3600+720); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO threads(thread_key,chat_id,chat_name,chat_type,title,triggers,participants_json,message_count,signal_count,first_msg_at,last_msg_at,last_msg_id,last_signal_at,last_signal_id,last_sender_id,last_sender_name,last_sender_is_me,last_preview,my_last_reply_at,other_last_msg_at,other_last_reaction_at,other_acked_latest_mine,last_reaction_at,last_reactions_json,updated_seq)
		VALUES('dm:62','62','王小松','dm','王小松','dm,my_reply','["我"]',1,1,?,?,'201',?,'201','12','我',1,'风神数据集加 sub_skill 字段',?,0,?,1,?,'[{"type":"OK","count":1,"users":["王小松"],"hasMine":false}]',2)`,
		now-30*3600, now-30*3600, now-30*3600, now-30*3600, now-30*3600+720, now-30*3600+720); err != nil {
		t.Fatal(err)
	}

	// Thread 3: Unacked @me mention -> IS awaiting_me.
	if _, err := db.Exec(`INSERT INTO messages(msg_id,chat_id,chat_name,chat_type,thread_key,sender_id,sender_name,is_at_me,text,trigger_reason,created_at)
		VALUES('301','63','研发群','group','chat:63','33','李婷婷',1,'@你 帮忙看下这个工单','mention',?)`, now-600); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO threads(thread_key,chat_id,chat_name,chat_type,title,triggers,participants_json,message_count,signal_count,first_msg_at,last_msg_at,last_msg_id,last_signal_at,last_signal_id,last_sender_id,last_sender_name,last_sender_is_me,last_preview,my_last_reply_at,other_last_msg_at,updated_seq)
		VALUES('chat:63','63','研发群','group','研发群 · 帮忙看下这个工单','mention','["李婷婷"]',1,1,?,?,'301',?,'301','33','李婷婷',0,'@你 帮忙看下这个工单',0,?,3)`,
		now-600, now-600, now-600, now-600); err != nil {
		t.Fatal(err)
	}

	// Thread 4: Unacked DM from me -> IS waiting_on.
	if _, err := db.Exec(`INSERT INTO messages(msg_id,chat_id,chat_name,chat_type,thread_key,sender_id,sender_name,is_mine,text,trigger_reason,created_at)
		VALUES('401','64','付培玉','dm','dm:64','12','我',1,'麻烦确认一下排期','dm,my_reply',?)`, now-28*3600); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO threads(thread_key,chat_id,chat_name,chat_type,title,triggers,participants_json,message_count,signal_count,first_msg_at,last_msg_at,last_msg_id,last_signal_at,last_signal_id,last_sender_id,last_sender_name,last_sender_is_me,last_preview,my_last_reply_at,other_last_msg_at,updated_seq)
		VALUES('dm:64','64','付培玉','dm','付培玉','dm,my_reply','["我"]',1,1,?,?,'401',?,'401','12','我',1,'麻烦确认一下排期',?,0,4)`,
		now-28*3600, now-28*3600, now-28*3600, now-28*3600); err != nil {
		t.Fatal(err)
	}
}

func TestResourceAndEventSourceWithReactions(t *testing.T) {
	dir := t.TempDir()
	baseNow := time.Unix(1_765_000_000, 0)
	seedTestArchiveWithReactions(t, dir, baseNow.Unix())

	resolve := func(context.Context) (ArchiveTarget, error) {
		return ArchiveTarget{PluginID: PluginID, ArchiveDir: dir, SignedIn: true, Enabled: true}, nil
	}
	src := ResourceSource{Resolve: resolve, Now: func() time.Time { return baseNow }}

	// awaiting_me excludes dm:61 (acked by my OK) and returns only chat:63.
	awaiting, err := src.Query(context.Background(), model.ResourceQueryInput{
		Params: map[string]any{"state": "awaiting_me"},
	})
	if err != nil || len(awaiting.Items) != 1 || awaiting.Items[0].ItemID != "chat:63" {
		t.Fatalf("expected only chat:63 in awaiting_me, got %+v err=%v", awaiting.Items, err)
	}

	// waiting_on excludes dm:62 (acked by colleague OK) and returns only dm:64.
	waiting, err := src.Query(context.Background(), model.ResourceQueryInput{
		Params: map[string]any{"state": "waiting_on", "minAge": "24h"},
	})
	if err != nil || len(waiting.Items) != 1 || waiting.Items[0].ItemID != "dm:64" {
		t.Fatalf("expected only dm:64 in waiting_on, got %+v err=%v", waiting.Items, err)
	}

	// has_my_reply includes dm:61 (via my reaction), dm:62, and dm:64.
	replied, err := src.Query(context.Background(), model.ResourceQueryInput{
		Params: map[string]any{"state": "has_my_reply"},
	})
	if err != nil || len(replied.Items) != 3 {
		t.Fatalf("expected 3 has_my_reply items, got %+v err=%v", replied.Items, err)
	}

	// includeReactionActivity catches dm:61 whose message was 1h ago but reaction was 60s ago.
	recentActivity, err := src.Query(context.Background(), model.ResourceQueryInput{
		Params: map[string]any{
			"since":                   time.Unix(baseNow.Unix()-120, 0).UTC().Format(time.RFC3339),
			"until":                   baseNow.UTC().Format(time.RFC3339),
			"includeReactionActivity": "true",
		},
	})
	if err != nil || len(recentActivity.Items) != 1 || recentActivity.Items[0].ItemID != "dm:61" {
		t.Fatalf("expected dm:61 via includeReactionActivity, got %+v err=%v", recentActivity.Items, err)
	}
	if recentActivity.Items[0].Meta["myAckedLatestOther"] != true {
		t.Fatalf("expected myAckedLatestOther=true in query meta: %+v", recentActivity.Items[0].Meta)
	}
	if !strings.Contains(recentActivity.Items[0].Description, "OK(我)") {
		t.Fatalf("expected compact reaction hint in Description, got %q", recentActivity.Items[0].Description)
	}

	// Read renders Reactions line cleanly for both owner and colleague reactions.
	doc1, err := src.Read(context.Background(), "dm:61", 0, 4096)
	if err != nil || !strings.Contains(doc1.Text, "Reactions: OK (我") || doc1.Meta["myAckedLatestOther"] != true {
		t.Fatalf("expected Reactions line for dm:61, got text=%q meta=%+v err=%v", doc1.Text, doc1.Meta, err)
	}
	doc2, err := src.Read(context.Background(), "dm:62", 0, 4096)
	if err != nil || !strings.Contains(doc2.Text, "Reactions: OK (王小松") || doc2.Meta["otherAckedLatestMine"] != true {
		t.Fatalf("expected Reactions line for dm:62, got text=%q meta=%+v err=%v", doc2.Text, doc2.Meta, err)
	}

	// EventSource with ignoreMineOnly=true skips dm:61 (my_acked_latest_other=1) and dm:62/dm:64 (mine), emitting only chat:63.
	evSrc := EventSource{Resolve: resolve, Now: func() time.Time { return baseNow }}
	batch, err := evSrc.Poll(context.Background(), map[string]string{
		"triggers":       "mention,dm",
		"quietSeconds":   "45",
		"ignoreMineOnly": "true",
	}, "0", 10)
	if err != nil || len(batch.Events) != 1 || batch.Events[0].Key != "chat:63:301" {
		t.Fatalf("expected only chat:63 event when ignoreMineOnly=true, got %+v err=%v", batch.Events, err)
	}

	// EventSource with ignoreMineOnly=false includes reactions inside message payloads.
	allBatch, err := evSrc.Poll(context.Background(), map[string]string{
		"triggers":     "dm",
		"quietSeconds": "45",
	}, "0", 10)
	if err != nil || len(allBatch.Events) < 2 {
		t.Fatalf("expected DM events, got %+v err=%v", allBatch.Events, err)
	}
	var evPayload map[string]any
	if err := json.Unmarshal(allBatch.Events[0].Payload, &evPayload); err != nil {
		t.Fatal(err)
	}
	if evPayload["myAckedLatestOther"] != true {
		t.Fatalf("expected myAckedLatestOther=true in event payload: %+v", evPayload)
	}
	msgs, _ := evPayload["messages"].([]any)
	if len(msgs) != 1 {
		t.Fatalf("expected 1 message in event payload: %+v", evPayload)
	}
	firstMsg, _ := msgs[0].(map[string]any)
	if _, ok := firstMsg["reactions"]; !ok {
		t.Fatalf("expected reactions array in event message payload: %+v", firstMsg)
	}
}
