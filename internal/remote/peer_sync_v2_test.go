package remote

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"testing"
	"time"

	"lever/internal/model"
	p "lever/internal/remoteproto"
	"lever/internal/store"
)

func TestPeerSyncV2DeltaSurvivesEventRingPruningAndMutationsIdempotent(t *testing.T) {
	ctx := t.Context()
	host, actor, _ := setupPeerTestHost(t, p.AccessChat)
	st := host.App.Store

	if err := st.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT INTO chats(id,agent_id,data) VALUES('chat-v2','agent-a',?)`,
			store.JSON(model.Chat{ID: "chat-v2", AgentID: "agent-a", Title: "Sync V2 Chat"})); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO sessions(id,chat_id,kind,data,activity) VALUES('sess-v2','chat-v2','topic',?,?)`,
			store.JSON(model.Session{ID: "sess-v2", ChatID: "chat-v2", AgentID: "agent-a", Kind: "topic", Title: "Task 1"}),
			store.JSON(model.Conversation{ID: "sess-v2", ChatID: "chat-v2", AgentID: "agent-a", Kind: "topic", Title: "Task 1", UnreadSequence: 10, MessageAt: time.Now().UTC().Format(time.RFC3339Nano)})); err != nil {
			return err
		}
		return store.Event(tx, model.Event{Type: "chats", ChatID: "chat-v2"})
	}); err != nil {
		t.Fatal(err)
	}

	// 1. Initial full overview advertises FeatureSyncV2 and returns SyncCursor.
	raw := callPeer(t, host, actor, http.MethodGet, "/peer/v1/overview", nil, http.StatusOK)
	var ov p.NodeOverview
	if err := json.Unmarshal(raw, &ov); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(ov.Node.Features, p.FeatureSyncV2) {
		t.Fatalf("expected FeatureSyncV2 in descriptor features, got %+v", ov.Node.Features)
	}
	if ov.SyncCursor == nil || ov.SyncCursor.Sequence <= 0 {
		t.Fatalf("expected valid SyncCursor, got %+v", ov.SyncCursor)
	}
	initialCursor := *ov.SyncCursor

	// 2. Push >2300 high-frequency session-runtime events so the 2000-row events
	// sliding window prunes past initialCursor.Sequence, then mutate sess-v2 via
	// POST /peer/v1/sync/mutations.
	if err := st.Write(ctx, func(tx *sql.Tx) error {
		for i := 0; i < 2350; i++ {
			if err := store.Event(tx, model.Event{Type: "session-runtime", ChatID: "chat-v2", SessionID: "sess-v2"}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	mutRaw := callPeer(t, host, actor, http.MethodPost, "/peer/v1/sync/mutations", model.SyncMutationsRequest{
		Mutations: []model.SyncMutation{
			{ID: 10, Kind: "clear", SessionID: "sess-v2", Sequence: 10, MarkRead: true},
			{ID: 11, Kind: "clear", SessionID: "sess-missing", Sequence: 1},
		},
	}, http.StatusOK)
	var mutResp model.SyncMutationsResponse
	if err := json.Unmarshal(mutRaw, &mutResp); err != nil {
		t.Fatal(err)
	}
	if mutResp.LastMutationID != 11 || len(mutResp.Results) != 2 {
		t.Fatalf("unexpected sync mutations response: %+v", mutResp)
	}
	if mutResp.Results[0].Status != "applied" || mutResp.Results[1].Status != "rejected" || mutResp.Results[1].Reason != "not_found" {
		t.Fatalf("unexpected per-mutation statuses: %+v", mutResp.Results)
	}

	// 3. Incremental overview pull from initialCursor MUST succeed incrementally
	// (no Reset!) even though events table pruned >2000 rows, and must report
	// LastMutationID == 11 plus cleared+read state and SyncSeq on sess-v2.
	incPath := fmt.Sprintf("/peer/v1/overview?after=%d&epoch=%s", initialCursor.Sequence, initialCursor.Epoch)
	incRaw := callPeer(t, host, actor, http.MethodGet, incPath, nil, http.StatusOK)
	var incOv p.NodeOverview
	if err := json.Unmarshal(incRaw, &incOv); err != nil {
		t.Fatal(err)
	}
	if !incOv.Incremental || incOv.Reset {
		t.Fatalf("expected incremental non-reset overview past events ring pruning, got incremental=%v reset=%v noChanges=%v",
			incOv.Incremental, incOv.Reset, incOv.NoChanges)
	}
	if incOv.LastMutationID != 11 {
		t.Fatalf("expected LastMutationID=11, got %d", incOv.LastMutationID)
	}
	var found *model.Conversation
	for i := range incOv.Conversations {
		if incOv.Conversations[i].ID == "sess-v2" {
			found = &incOv.Conversations[i]
			break
		}
	}
	if found == nil {
		t.Fatalf("expected sess-v2 in incremental conversations, got %+v", incOv.Conversations)
	}
	if found.ClearedSequence < 10 || found.ReadSequence < 10 || found.SyncSeq <= initialCursor.Sequence {
		t.Fatalf("expected atomic cleared+read and advancing syncSeq, got %+v", *found)
	}

	// 4. Subsequent pull with no changes still returns LastMutationID == 11.
	noChangePath := fmt.Sprintf("/peer/v1/overview?after=%d&epoch=%s", incOv.SyncCursor.Sequence, incOv.SyncCursor.Epoch)
	noChangeRaw := callPeer(t, host, actor, http.MethodGet, noChangePath, nil, http.StatusOK)
	var noChangeOv p.NodeOverview
	if err := json.Unmarshal(noChangeRaw, &noChangeOv); err != nil {
		t.Fatal(err)
	}
	if !noChangeOv.Incremental || !noChangeOv.NoChanges || noChangeOv.LastMutationID != 11 {
		t.Fatalf("expected NoChanges with LastMutationID=11, got %+v", noChangeOv)
	}

	// A second controller can reuse the ID to restore the topic. Retrying a
	// lost clear receipt from the first controller must leave it restored.
	other := actor
	other.device = "ctrl-2"
	write := func(sender peerActor, kind string) {
		t.Helper()
		raw := callPeer(t, host, sender, http.MethodPost, "/peer/v1/sync/mutations", model.SyncMutationsRequest{
			Mutations: []model.SyncMutation{{ID: 10, Kind: kind, SessionID: "sess-v2", Sequence: 10, MarkRead: true}},
		}, http.StatusOK)
		var receipt model.SyncMutationsResponse
		if err := json.Unmarshal(raw, &receipt); err != nil || len(receipt.Results) != 1 || receipt.Results[0].Status != "applied" {
			t.Fatalf("%s receipt: %+v, err=%v", kind, receipt, err)
		}
	}
	write(other, "restore")
	write(actor, "clear")
	for _, tc := range []struct {
		sender peerActor
		ack    int64
	}{{actor, 11}, {other, 10}} {
		raw := callPeer(t, host, tc.sender, http.MethodGet, noChangePath, nil, http.StatusOK)
		var delta p.NodeOverview
		if err := json.Unmarshal(raw, &delta); err != nil || delta.LastMutationID != tc.ack || len(delta.Conversations) != 1 ||
			delta.Conversations[0].ClearedSequence != 0 || delta.Conversations[0].ReadSequence != 10 {
			t.Fatalf("controller %s after retry: ack=%d, topics=%+v, err=%v", tc.sender.device, delta.LastMutationID, delta.Conversations, err)
		}
	}
}

func TestPeerSyncSingleClearAmongManyTopics(t *testing.T) {
	ctx := t.Context()
	host, actor, _ := setupPeerTestHost(t, p.AccessChat)
	err := host.App.Store.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT INTO chats(id,agent_id,data) VALUES('many','agent-a','{"id":"many","agentId":"agent-a"}')`); err != nil {
			return err
		}
		_, err := tx.Exec(`WITH RECURSIVE topics(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM topics WHERE n<250)
INSERT INTO sessions(id,chat_id,kind,data,activity)
SELECT 'topic-'||n,'many','topic',json_object('id','topic-'||n,'chatId','many','kind','topic'),
json_object('id','topic-'||n,'chatId','many','kind','topic','agentId','agent-a','title','Task '||n,'unreadSequence',12)
FROM topics`)
		if err != nil {
			return err
		}
		return store.Event(tx, model.Event{Type: "chats", ChatID: "many"})
	})
	if err != nil {
		t.Fatal(err)
	}
	full := callPeer(t, host, actor, http.MethodGet, "/peer/v1/overview?progress=1", nil, http.StatusOK)
	var base p.NodeOverview
	if err := json.Unmarshal(full, &base); err != nil || len(base.Conversations) != 250 || base.SyncCursor == nil {
		t.Fatalf("initial overview: topics=%d err=%v", len(base.Conversations), err)
	}
	mark := model.SyncMutationsRequest{Mutations: []model.SyncMutation{{ID: 1, Kind: "clear", SessionID: "topic-123", Sequence: 12, MarkRead: true}}}
	callPeer(t, host, actor, http.MethodPost, "/peer/v1/sync/mutations", mark, http.StatusOK)
	path := fmt.Sprintf("/peer/v1/overview?progress=1&after=%d&epoch=%s", base.SyncCursor.Sequence, base.SyncCursor.Epoch)
	raw := callPeer(t, host, actor, http.MethodGet, path, nil, http.StatusOK)
	var delta p.NodeOverview
	if err := json.Unmarshal(raw, &delta); err != nil {
		t.Fatal(err)
	}
	t.Logf("250 topics, one clear: full=%d bytes, incremental=%d bytes, rows=%d", len(full), len(raw), len(delta.Conversations))
	if !delta.Incremental || delta.Reset || delta.LastMutationID != 1 || len(delta.Conversations) != 1 || delta.Conversations[0].ID != "topic-123" || delta.Conversations[0].ClearedSequence != 12 {
		t.Fatal("expected only the cleared topic")
	}
	if delta.AllConversationIDs != nil || delta.AllChatIDs != nil {
		t.Fatal("cursor-only update should not resend membership lists")
	}
	merged := mergeNodeOverview(base, delta)
	if len(merged.Conversations) != len(base.Conversations) || merged.LastMutationID != 1 {
		t.Fatalf("merge dropped siblings or acknowledgement: topics=%d ack=%d", len(merged.Conversations), merged.LastMutationID)
	}
	// Even a single structural event must disable the cursor-only shortcut.
	if err := host.App.Store.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec("DELETE FROM sessions WHERE id='topic-1'"); err != nil {
			return err
		}
		return store.Event(tx, model.Event{Type: "chats", ChatID: "many"})
	}); err != nil {
		t.Fatal(err)
	}
	var mixed p.NodeOverview
	raw = callPeer(t, host, actor, http.MethodGet, path, nil, http.StatusOK)
	if err := json.Unmarshal(raw, &mixed); err != nil || mixed.AllConversationIDs == nil || len(mergeNodeOverview(base, mixed).Conversations) != 249 {
		t.Fatalf("mixed delta missed removal: %v", err)
	}
}
