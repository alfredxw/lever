package remote

import (
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"lever/internal/app"
	"lever/internal/model"
	"lever/internal/store"
)

func TestPeerSearchVisibilityPushdownAndConversationFind(t *testing.T) {
	a, err := app.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()

	exposedAgent := model.Agent{ID: "ag-exposed", Name: "Exposed"}
	privateAgent := model.Agent{ID: "ag-private", Name: "Private"}
	exposedChat := model.Chat{ID: "chat-exposed", AgentID: exposedAgent.ID, Title: "Public Chat"}
	privateChat := model.Chat{ID: "chat-private", AgentID: privateAgent.ID, Title: "Private Chat", LocalOnly: true}

	if err := a.Store.Write(t.Context(), func(tx *sql.Tx) error {
		for _, ag := range []model.Agent{exposedAgent, privateAgent} {
			if _, err := tx.Exec("INSERT INTO agents(id,data) VALUES(?,?)", ag.ID, store.JSON(ag)); err != nil {
				return err
			}
		}
		for _, c := range []model.Chat{exposedChat, privateChat} {
			if _, err := tx.Exec("INSERT INTO chats(id,agent_id,data) VALUES(?,?,?)", c.ID, c.AgentID, store.JSON(c)); err != nil {
				return err
			}
		}
		if _, err := tx.Exec("INSERT INTO sessions(id,chat_id,kind,data) VALUES(?,?,?,?)", "sess-exposed", exposedChat.ID, "main", `{}`); err != nil {
			return err
		}
		if _, err := tx.Exec("INSERT INTO sessions(id,chat_id,kind,data) VALUES(?,?,?,?)", "sess-private", privateChat.ID, "main", `{}`); err != nil {
			return err
		}
		if _, err := tx.Exec("INSERT INTO remote_memberships(hub,space,origin,credential,epoch,expose_all) VALUES(?,?,?,?,?,?)",
			"hub-1", "space-1", "https://hub.example", "cred", "ep-1", 1); err != nil {
			return err
		}
		// Seed 1 older exposed hit followed by 45 newer private (localOnly) hits.
		expRun := model.Run{
			ID: "run-exposed", SessionID: "sess-exposed", ChatID: exposedChat.ID, AgentID: exposedAgent.ID,
			Status: "completed", Input: "QUIC 隧道恢复正常后自动重连", CreatedAt: "2026-02-01T00:00:01Z",
		}
		if err := store.InsertRun(tx, &expRun, "cmd-exp", "h-exp"); err != nil {
			return err
		}
		for i := range 45 {
			r := model.Run{
				ID: fmt.Sprintf("run-priv-%02d", i), SessionID: "sess-private", ChatID: privateChat.ID, AgentID: privateAgent.ID,
				Status: "completed", Input: fmt.Sprintf("私密对话 #%d QUIC 重连", i),
				CreatedAt: fmt.Sprintf("2026-02-02T00:00:%02dZ", i),
			}
			if err := store.InsertRun(tx, &r, fmt.Sprintf("cmd-priv-%d", i), fmt.Sprintf("h-priv-%d", i)); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	q := &peerRequest{
		host:  &Host{App: a},
		actor: peerActor{scope: model.SharedScope{HubID: "hub-1", SpaceID: "space-1"}},
	}

	// Pre-truncation visibility pushdown must still return the older exposed match
	// despite 45 newer localOnly hits sitting ahead of it.
	req := httptest.NewRequest(http.MethodGet, "/peer/v1/search/messages?query=QUIC+%E9%87%8D%E8%BF%9E", nil)
	res, err := q.searchMessages(httptest.NewRecorder(), req)
	if err != nil {
		t.Fatalf("peer searchMessages failed: %v", err)
	}
	matches := res.([]model.MessageMatch)
	if len(matches) != 1 || matches[0].RunID != "run-exposed" {
		t.Fatalf("expected [run-exposed] despite 45 newer localOnly hits, got %+v", matches)
	}

	// Remote conversation find succeeds for exposed chat/session...
	convReq := httptest.NewRequest(http.MethodGet, "/peer/v1/search/conversation?chatId="+exposedChat.ID+"&query=%E9%87%8D%E8%BF%9E", nil)
	convRes, err := q.findConversation(httptest.NewRecorder(), convReq)
	if err != nil {
		t.Fatalf("peer findConversation(exposed) failed: %v", err)
	}
	convMatches := convRes.([]model.ConversationFindMatch)
	if len(convMatches) != 1 || convMatches[0].EntryID != "run-exposed" || convMatches[0].Count != 1 {
		t.Fatalf("unexpected exposed conversation find matches: %+v", convMatches)
	}

	// ...and returns empty for unexposed localOnly chat/session.
	privReq := httptest.NewRequest(http.MethodGet, "/peer/v1/search/conversation?chatId="+privateChat.ID+"&query=%E9%87%8D%E8%BF%9E", nil)
	privRes, err := q.findConversation(httptest.NewRecorder(), privReq)
	if err != nil {
		t.Fatalf("peer findConversation(private) failed: %v", err)
	}
	if len(privRes.([]model.ConversationFindMatch)) != 0 {
		t.Fatalf("expected private conversation find to return 0 hits, got %+v", privRes)
	}
}
