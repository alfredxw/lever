package remote

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	cgo "github.com/centrifugal/centrifuge-go"
	"lever/internal/model"
	"lever/internal/realtime"
	p "lever/internal/remoteproto"
	"lever/internal/store"
)

func seedPeerRealtimeChat(t *testing.T, host *Host, chatID, sessionID, agentID string) {
	t.Helper()
	chat := model.Chat{ID: chatID, AgentID: agentID}
	sess := model.Session{ID: sessionID, ChatID: chatID, AgentID: agentID, Kind: "main"}
	if err := host.App.Store.Write(t.Context(), func(tx *sql.Tx) error {
		if _, err := tx.Exec("INSERT INTO chats(id,agent_id,data) VALUES(?,?,?)", chat.ID, chat.AgentID, store.JSON(chat)); err != nil {
			return err
		}
		_, err := tx.Exec("INSERT INTO sessions(id,chat_id,kind,data) VALUES(?,?,?,?)", sess.ID, sess.ChatID, sess.Kind, store.JSON(sess))
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func startPeerRealtimeServer(t *testing.T, host *Host, actor peerActor) (*httptest.Server, *realtime.Broker) {
	t.Helper()
	broker := host.ensurePeerRealtime(actor.scope)
	if broker == nil {
		t.Fatal("failed to initialize peer realtime broker")
	}
	t.Cleanup(host.closePeerRealtime)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b := host.ensurePeerRealtime(actor.scope)
		if b == nil {
			http.Error(w, "realtime unavailable", http.StatusServiceUnavailable)
			return
		}
		uid := peerRealtimeUserID(actor.scope.HubID, actor.scope.SpaceID, actor.device)
		b.ServeClient(w, r, uid)
	}))
	t.Cleanup(srv.Close)
	return srv, broker
}

func waitForBrokerClients(t *testing.T, broker *realtime.Broker, want int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if broker.NumClients() == want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for broker.NumClients()==%d, got %d", want, broker.NumClients())
}

func TestPeerRealtimeLiveTextConcurrentPublishNoRace(t *testing.T) {
	host, actor, _ := setupPeerTestHost(t, p.AccessChat)
	seedPeerRealtimeChat(t, host, "chat-live-1", "sess-live-1", "agent-a")
	seedPeerRealtimeChat(t, host, "chat-live-2", "sess-live-2", "agent-b")

	srv, broker := startPeerRealtimeServer(t, host, actor)
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")

	client := cgo.NewJsonClient(wsURL, cgo.Config{})
	defer client.Close()

	subReady := make(chan struct{}, 2)
	liveFrames := make(chan model.Event, 64)
	for _, chatID := range []string{"chat-live-1", "chat-live-2"} {
		sub, err := client.NewSubscription(realtime.NodeLiveChannel(host.App.Store.DeviceID, chatID))
		if err != nil {
			t.Fatal(err)
		}
		sub.OnSubscribed(func(_ cgo.SubscribedEvent) {
			subReady <- struct{}{}
		})
		sub.OnPublication(func(e cgo.PublicationEvent) {
			var ev model.Event
			if json.Unmarshal(e.Data, &ev) == nil {
				select {
				case liveFrames <- ev:
				default:
				}
			}
		})
		if err := sub.Subscribe(); err != nil {
			t.Fatal(err)
		}
	}
	if err := client.Connect(); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		select {
		case <-subReady:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for live subscription")
		}
	}
	waitForBrokerClients(t, broker, 1)

	// Hammer LiveText.Publish concurrently from multiple goroutines and items
	// while bumping policyVersion to exercise liveVisCache writes alongside
	// coalesced time.AfterFunc flushes. Under `go test -race`, unsynchronized
	// map access crashes or fails immediately.
	const workers = 6
	var wg sync.WaitGroup
	for w := range workers {
		chatID := "chat-live-1"
		sessID := "sess-live-1"
		if w%2 == 1 {
			chatID = "chat-live-2"
			sessID = "sess-live-2"
		}
		run := model.Run{
			ID:        fmt.Sprintf("run-%d", w),
			ChatID:    chatID,
			SessionID: sessID,
			Status:    "running",
		}
		itemID := fmt.Sprintf("item-%d", w)
		host.App.Store.LiveText.Checkpoint(run.ID, model.Item{ID: itemID, Kind: "text", Status: "running"}, 1)
		wg.Add(1)
		go func(r model.Run, id string) {
			defer wg.Done()
			var sb strings.Builder
			for i := range 25 {
				sb.WriteString("chunk-")
				host.App.Store.LiveText.Publish(r, id, 1, sb.String())
				if i%5 == 0 {
					host.policyVersion.Add(1)
				}
				time.Sleep(5 * time.Millisecond)
			}
		}(run, itemID)
	}
	wg.Wait()

	seenChats := map[string]bool{}
	deadline := time.After(3 * time.Second)
	for len(seenChats) < 2 {
		select {
		case ev := <-liveFrames:
			if ev.Type != "run-progress" || ev.Progress == nil || ev.Progress.Text == "" {
				t.Fatalf("unexpected live event: %+v", ev)
			}
			seenChats[ev.ChatID] = true
		case <-deadline:
			t.Fatalf("timed out waiting for concurrent live progress frames on both chats, saw %v", seenChats)
		}
	}
}

func TestPeerRealtimeReconnectWithinAndAfterGracePeriod(t *testing.T) {
	host, actor, _ := setupPeerTestHost(t, p.AccessChat)
	const (
		chatID    = "chat-grace"
		sessionID = "sess-grace"
	)
	seedPeerRealtimeChat(t, host, chatID, sessionID, "agent-a")

	srv, broker := startPeerRealtimeServer(t, host, actor)
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")

	client := cgo.NewJsonClient(wsURL, cgo.Config{})
	defer client.Close()

	chatCh := realtime.NodeChatChannel(host.App.Store.DeviceID, chatID)
	subEvents := make(chan cgo.SubscribedEvent, 8)
	pubEvents := make(chan model.Event, 16)
	sub, err := client.NewSubscription(chatCh, cgo.SubscriptionConfig{
		Positioned:  true,
		Recoverable: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	sub.OnSubscribed(func(e cgo.SubscribedEvent) {
		subEvents <- e
	})
	sub.OnPublication(func(e cgo.PublicationEvent) {
		var ev model.Event
		if json.Unmarshal(e.Data, &ev) == nil {
			pubEvents <- ev
		}
	})
	if err := sub.Subscribe(); err != nil {
		t.Fatal(err)
	}
	if err := client.Connect(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-subEvents:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for initial subscribe")
	}
	waitForBrokerClients(t, broker, 1)

	commitRun := func(runID string) {
		t.Helper()
		run := model.Run{
			ID:        runID,
			AgentID:   "agent-a",
			ChatID:    chatID,
			SessionID: sessionID,
			Status:    "completed",
			Items:     []model.Item{{ID: "ans-" + runID, Kind: "text", Text: "done " + runID, Status: "completed"}},
		}
		if err := host.App.Store.Write(t.Context(), func(tx *sql.Tx) error {
			if err := store.InsertRun(tx, &run, run.ID, run.ID); err != nil {
				return err
			}
			return store.Event(tx, model.Event{Type: "run", ChatID: chatID, SessionID: sessionID, RunID: run.ID})
		}); err != nil {
			t.Fatal(err)
		}
	}

	// 1. Initial live event while connected establishes a non-zero stream offset.
	commitRun("run-1")
	select {
	case ev := <-pubEvents:
		if ev.RunID != "run-1" {
			t.Fatalf("expected run-1, got %+v", ev)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for initial committed event")
	}

	// 2. Sole client disconnects; commit run-2 within the 3-minute grace window.
	// Broker must keep publishing committed events into its recovery ring so
	// reconnect recovers run-2 instead of false-positive Recovered=true with [].
	if err := client.Disconnect(); err != nil {
		t.Fatal(err)
	}
	waitForBrokerClients(t, broker, 0)

	commitRun("run-2")
	time.Sleep(150 * time.Millisecond)

	if err := client.Connect(); err != nil {
		t.Fatal(err)
	}
	select {
	case rec := <-subEvents:
		if !rec.WasRecovering || !rec.Recovered {
			t.Fatalf("expected seamless recovery within grace period, got %+v", rec)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for in-grace reconnect subscribe")
	}
	select {
	case ev := <-pubEvents:
		if ev.RunID != "run-2" {
			t.Fatalf("expected recovered run-2 after in-grace reconnect, got %+v", ev)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("in-grace reconnect silently dropped run-2 (false-positive recovery)")
	}

	// 3. Disconnect again and expire the 3-minute grace window. Committing run-3
	// must mark a recovery gap so reconnect receives Recovered=false.
	if err := client.Disconnect(); err != nil {
		t.Fatal(err)
	}
	waitForBrokerClients(t, broker, 0)

	host.rtMu.Lock()
	host.rtLastActive[actor.scope] = time.Now().Add(-peerRealtimeRecoveryGrace - time.Second)
	host.rtMu.Unlock()

	commitRun("run-3")
	time.Sleep(150 * time.Millisecond)

	// Idle zero-client broker past peerRealtimeRecoveryGrace must be evicted from rtByScope.
	host.rtMu.Lock()
	_, stillPresent := host.rtByScope[actor.scope]
	host.rtMu.Unlock()
	if stillPresent {
		t.Fatal("expected idle zero-client broker to be evicted from rtByScope after grace expiry")
	}

	if err := client.Connect(); err != nil {
		t.Fatal(err)
	}
	select {
	case rec := <-subEvents:
		if !rec.WasRecovering || rec.Recovered {
			t.Fatalf("expected WasRecovering=true, Recovered=false after grace expiry, got %+v", rec)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for post-grace reconnect subscribe")
	}
}

func TestServeLANRealtimeGuardsAgainstUnauthenticatedBrokerLeak(t *testing.T) {
	host, actor, _ := setupPeerTestHost(t, p.AccessChat)
	t.Cleanup(host.closePeerRealtime)

	brokerCount := func() int {
		host.rtMu.Lock()
		defer host.rtMu.Unlock()
		return len(host.rtByScope)
	}

	// 1. Plain HTTP GET without Upgrade: websocket must be rejected without allocating a broker.
	reqPlain := httptest.NewRequest(http.MethodGet, "/peer/v1/realtime?hub="+actor.scope.HubID+"&space="+actor.scope.SpaceID, nil)
	recPlain := httptest.NewRecorder()
	host.serveLANRealtime(recPlain, reqPlain)
	if recPlain.Code != http.StatusUpgradeRequired || brokerCount() != 0 {
		t.Fatalf("plain HTTP realtime: code=%d brokers=%d, want 426 and 0", recPlain.Code, brokerCount())
	}

	// 2. WebSocket upgrade targeting arbitrary forged hub/space must return 403 and allocate 0 brokers.
	for i := range 5 {
		reqForged := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/peer/v1/realtime?hub=forged-%d&space=forged-%d", i, i), nil)
		reqForged.Header.Set("Upgrade", "websocket")
		reqForged.Header.Set("Connection", "Upgrade")
		recForged := httptest.NewRecorder()
		host.serveLANRealtime(recForged, reqForged)
		if recForged.Code != http.StatusForbidden {
			t.Fatalf("forged scope %d: code=%d, want 403", i, recForged.Code)
		}
	}
	if brokerCount() != 0 {
		t.Fatalf("forged LAN realtime requests leaked %d brokers", brokerCount())
	}

	// 3. Existing scope with lan=0 must also return 403 and allocate 0 brokers.
	if _, err := host.App.Store.DB.ExecContext(t.Context(), "UPDATE remote_memberships SET lan=0 WHERE hub=? AND space=?", actor.scope.HubID, actor.scope.SpaceID); err != nil {
		t.Fatal(err)
	}
	reqDisabled := httptest.NewRequest(http.MethodGet, "/peer/v1/realtime?hub="+actor.scope.HubID+"&space="+actor.scope.SpaceID, nil)
	reqDisabled.Header.Set("Upgrade", "websocket")
	recDisabled := httptest.NewRecorder()
	host.serveLANRealtime(recDisabled, reqDisabled)
	if recDisabled.Code != http.StatusForbidden || brokerCount() != 0 {
		t.Fatalf("lan=0 realtime: code=%d brokers=%d, want 403 and 0", recDisabled.Code, brokerCount())
	}

	// 4. Re-enabling lan=1 allows legitimate LAN realtime broker creation.
	if _, err := host.App.Store.DB.ExecContext(t.Context(), "UPDATE remote_memberships SET lan=1 WHERE hub=? AND space=?", actor.scope.HubID, actor.scope.SpaceID); err != nil {
		t.Fatal(err)
	}
	reqValid := httptest.NewRequest(http.MethodGet, "/peer/v1/realtime?hub="+actor.scope.HubID+"&space="+actor.scope.SpaceID, nil)
	reqValid.Header.Set("Upgrade", "websocket")
	recValid := httptest.NewRecorder()
	host.serveLANRealtime(recValid, reqValid)
	if recValid.Code == http.StatusForbidden || recValid.Code == http.StatusUpgradeRequired {
		t.Fatalf("valid lan=1 realtime was unexpectedly rejected: %d", recValid.Code)
	}
	if brokerCount() != 1 {
		t.Fatalf("expected 1 broker for valid lan=1 scope, got %d", brokerCount())
	}
}
