package realtime

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	cgo "github.com/centrifugal/centrifuge-go"
	"lever/internal/model"
	"lever/internal/store"
)

func TestBrokerPubSubRecoveryOverflowAndEphemeralLive(t *testing.T) {
	broker, err := New(Config{
		HistorySize: 4,
		HistoryTTL:  time.Minute,
		Authorize: func(_ context.Context, userID, channel string) bool {
			return userID == "user-1" && !strings.HasPrefix(channel, "forbidden:")
		},
		CheckOrigin: func(*http.Request) bool { return true },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer broker.Close(context.Background())

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		broker.ServeClient(w, r, r.Header.Get("X-Test-User"))
	}))
	defer srv.Close()
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")

	client := cgo.NewJsonClient(wsURL, cgo.Config{
		Header:            http.Header{"X-Test-User": {"user-1"}},
		MinReconnectDelay: 20 * time.Millisecond,
		MaxReconnectDelay: 100 * time.Millisecond,
	})
	defer client.Close()

	disconnected := make(chan struct{}, 8)
	client.OnDisconnected(func(cgo.DisconnectedEvent) {
		select {
		case disconnected <- struct{}{}:
		default:
		}
	})
	disconnectAndWait := func() {
		t.Helper()
		for {
			select {
			case <-disconnected:
			default:
				goto drained
			}
		}
	drained:
		if err := client.Disconnect(); err != nil {
			t.Fatal(err)
		}
		select {
		case <-disconnected:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for client disconnect")
		}
		deadline := time.Now().Add(3 * time.Second)
		for broker.NumClients() > 0 && time.Now().Before(deadline) {
			time.Sleep(5 * time.Millisecond)
		}
		if got := broker.NumClients(); got != 0 {
			t.Fatalf("expected broker NumClients=0 after disconnect, got %d", got)
		}
	}

	// 1. Unauthorized channel must be rejected.
	if err := client.Connect(); err != nil {
		t.Fatal(err)
	}
	forbidSub, err := client.NewSubscription("forbidden:secret")
	if err != nil {
		t.Fatal(err)
	}
	subErrCh := make(chan error, 1)
	forbidSub.OnError(func(e cgo.SubscriptionErrorEvent) {
		select {
		case subErrCh <- e.Error:
		default:
		}
	})
	forbidSub.OnUnsubscribed(func(e cgo.UnsubscribedEvent) {
		if e.Code != 0 {
			select {
			case subErrCh <- context.Canceled:
			default:
			}
		}
	})
	_ = forbidSub.Subscribe()
	select {
	case <-subErrCh:
	case <-time.After(3 * time.Second):
		t.Fatal("expected unauthorized subscription to fail")
	}

	// 2. Persisted chat channel delivers live events AND recovers missed events after disconnect.
	chatChannel := LocalChatChannel("chat-1")
	sub, err := client.NewSubscription(chatChannel)
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var received []model.Event
	subEvents := make(chan cgo.SubscribedEvent, 8)
	pubNotify := make(chan model.Event, 16)
	sub.OnSubscribed(func(e cgo.SubscribedEvent) {
		subEvents <- e
	})
	sub.OnPublication(func(e cgo.PublicationEvent) {
		var ev model.Event
		if json.Unmarshal(e.Data, &ev) == nil {
			mu.Lock()
			received = append(received, ev)
			mu.Unlock()
			pubNotify <- ev
		}
	})
	if err := sub.Subscribe(); err != nil {
		t.Fatal(err)
	}
	select {
	case first := <-subEvents:
		if !first.Recoverable || !first.Positioned {
			t.Fatalf("expected recoverable+positioned chat channel, got %+v", first)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for initial subscribe")
	}

	if _, err := broker.Publish(chatChannel, model.Event{Type: "run", Sequence: 1, ChatID: "chat-1", RunID: "r1"}); err != nil {
		t.Fatal(err)
	}
	select {
	case ev := <-pubNotify:
		if ev.Sequence != 1 || ev.RunID != "r1" {
			t.Fatalf("unexpected first event: %+v", ev)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for first publication")
	}

	// Disconnect, publish 2 events (within HistorySize=4), reconnect -> automatic recovery!
	disconnectAndWait()
	if _, err := broker.Publish(chatChannel, model.Event{Type: "run", Sequence: 2, ChatID: "chat-1", RunID: "r2"}); err != nil {
		t.Fatal(err)
	}
	if _, err := broker.Publish(chatChannel, model.Event{Type: "run", Sequence: 3, ChatID: "chat-1", RunID: "r3"}); err != nil {
		t.Fatal(err)
	}
	if err := client.Connect(); err != nil {
		t.Fatal(err)
	}
	select {
	case rec := <-subEvents:
		if !rec.WasRecovering || !rec.Recovered {
			t.Fatalf("expected automatic recovery within history ring, got %+v", rec)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for recovered subscribe")
	}
	for _, wantSeq := range []int64{2, 3} {
		select {
		case ev := <-pubNotify:
			if ev.Sequence != wantSeq {
				t.Fatalf("recovered out-of-order seq=%d want=%d", ev.Sequence, wantSeq)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("timed out waiting for recovered seq=%d", wantSeq)
		}
	}

	// 3. Overflow HistorySize=4 while disconnected -> reconnect reports WasRecovering=true, Recovered=false!
	disconnectAndWait()
	for seq := int64(4); seq <= 12; seq++ {
		if _, err := broker.Publish(chatChannel, model.Event{Type: "run", Sequence: seq, ChatID: "chat-1"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := client.Connect(); err != nil {
		t.Fatal(err)
	}
	select {
	case gap := <-subEvents:
		if !gap.WasRecovering || gap.Recovered {
			t.Fatalf("expected unrecovered gap after history overflow, got %+v", gap)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for post-overflow subscribe")
	}

	// 4. Ephemeral :live: channel has Recoverable=false and delivers latest-wins frames cleanly.
	liveChannel := LocalLiveChannel("chat-1")
	liveSub, err := client.NewSubscription(liveChannel)
	if err != nil {
		t.Fatal(err)
	}
	liveSubCh := make(chan cgo.SubscribedEvent, 2)
	livePubCh := make(chan model.Event, 4)
	liveSub.OnSubscribed(func(e cgo.SubscribedEvent) { liveSubCh <- e })
	liveSub.OnPublication(func(e cgo.PublicationEvent) {
		var ev model.Event
		if json.Unmarshal(e.Data, &ev) == nil {
			livePubCh <- ev
		}
	})
	if err := liveSub.Subscribe(); err != nil {
		t.Fatal(err)
	}
	select {
	case ls := <-liveSubCh:
		if ls.Recoverable {
			t.Fatalf("expected ephemeral :live: channel to disable recovery, got %+v", ls)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for live subscribe")
	}
	subDeadline := time.Now().Add(3 * time.Second)
	for broker.node.Hub().NumSubscribers(liveChannel) == 0 && time.Now().Before(subDeadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if got := broker.node.Hub().NumSubscribers(liveChannel); got == 0 {
		t.Fatal("expected broker hub to register live subscriber")
	}
	if _, err := broker.Publish(liveChannel, model.Event{
		Type:     "run-progress",
		ChatID:   "chat-1",
		RunID:    "r-live",
		Progress: &model.TextProgress{ID: "txt", Kind: "text", Rev: 9, Text: "streaming hello"},
	}); err != nil {
		t.Fatal(err)
	}
	select {
	case ev := <-livePubCh:
		if ev.Progress == nil || ev.Progress.Rev != 9 || ev.Progress.Text != "streaming hello" {
			t.Fatalf("unexpected live event: %+v", ev)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for live event")
	}
}

func TestLANTokenSignParseVerify(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	otherPub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := SignLANToken("grant-payload.sig", priv)
	if err != nil {
		t.Fatal(err)
	}
	tok, err := ParseLANToken(encoded)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if !tok.Verify(pub, now) {
		t.Fatal("expected valid LANToken to verify")
	}
	if tok.Verify(otherPub, now) {
		t.Fatal("expected wrong public key to fail verification")
	}
	if tok.Verify(pub, now.Add(2*time.Minute)) {
		t.Fatal("expected skewed timestamp to fail verification")
	}
	tok.Grant = "tampered"
	if tok.Verify(pub, now) {
		t.Fatal("expected tampered grant to fail verification")
	}
}

func TestHydrateEventsSkipsDeletedRunAndKeepsSibling(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := t.Context()

	if err := st.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec("INSERT INTO agents(id,data) VALUES('a1',?)", store.JSON(model.Agent{ID: "a1", Name: "A1"})); err != nil {
			return err
		}
		if _, err := tx.Exec("INSERT INTO chats(id,agent_id,data) VALUES('c1','a1',?)", store.JSON(model.Chat{ID: "c1", AgentID: "a1", Title: "C1"})); err != nil {
			return err
		}
		if _, err := tx.Exec("INSERT INTO sessions(id,chat_id,kind,data) VALUES('s1','c1','main',?)", store.JSON(model.Session{ID: "s1", ChatID: "c1", AgentID: "a1", Kind: "main"})); err != nil {
			return err
		}
		r := model.Run{ID: "run-live", AgentID: "a1", ChatID: "c1", SessionID: "s1", Status: "completed"}
		return store.InsertRun(tx, &r, "cmd-1", "hash-1")
	}); err != nil {
		t.Fatal(err)
	}

	in := []model.Event{
		{Type: "run", Sequence: 1, ChatID: "c1", RunID: "run-deleted"},
		{Type: "run", Sequence: 2, ChatID: "c1", RunID: "run-live"},
	}
	got, err := st.HydrateEvents(ctx, in, true)
	if err != nil {
		t.Fatalf("HydrateEvents should skip deleted run instead of failing batch: %v", err)
	}
	if len(got) != 1 || got[0].RunID != "run-live" || got[0].Run == nil {
		t.Fatalf("unexpected hydrated events: %+v", got)
	}
}

func TestOverviewSignalPreservesScriptNotificationAndHydratesConversation(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := t.Context()

	if err := st.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec("INSERT INTO agents(id,data) VALUES('a1',?)", store.JSON(model.Agent{ID: "a1", Name: "Ops"})); err != nil {
			return err
		}
		if _, err := tx.Exec("INSERT INTO chats(id,agent_id,data) VALUES('c1','a1',?)", store.JSON(model.Chat{ID: "c1", AgentID: "a1", Title: "Deploy"})); err != nil {
			return err
		}
		_, err := tx.Exec("INSERT INTO sessions(id,chat_id,kind,data,activity) VALUES('t1','c1','topic',?,?)",
			store.JSON(model.Session{ID: "t1", ChatID: "c1", AgentID: "a1", Kind: "topic", Title: "Canary"}),
			store.JSON(model.Conversation{ID: "t1", ChatID: "c1", AgentID: "a1", Kind: "topic", Title: "Canary"}))
		return err
	}); err != nil {
		t.Fatal(err)
	}

	longBody := strings.Repeat("x", 500)
	longDraft := strings.Repeat("d", 700)
	hydrated, err := st.HydrateEvents(ctx, []model.Event{{
		Type:      "script-notification",
		Sequence:  7,
		ChatID:    "c1",
		SessionID: "t1",
		ScriptNotification: &model.ScriptNotification{
			ID:       "n-1",
			Title:    "Canary stalled",
			Body:     longBody,
			Badge:    "Canary",
			Meta:     []string{"m1", "m2", "m3", "m4", "m5"},
			Payload:  &model.NotificationPayload{Label: "Draft", Text: "Short reply"},
			Actions:  []model.NotificationAction{{ID: "send", Label: "Send", Reply: "secret prompt instruction", Style: "primary"}},
			Severity: "error",
		},
	}}, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(hydrated) != 1 || hydrated[0].Conversation == nil || hydrated[0].Conversation.Kind != "topic" {
		t.Fatalf("expected hydrated topic conversation on script-notification, got %+v", hydrated)
	}

	sig := overviewSignal(hydrated[0])
	if sig.ScriptNotification == nil || sig.ScriptNotification.ID != "n-1" || sig.ScriptNotification.Title != "Canary stalled" || sig.ScriptNotification.Severity != "error" {
		t.Fatalf("expected overviewSignal to preserve ScriptNotification, got %+v", sig.ScriptNotification)
	}
	if len([]rune(sig.ScriptNotification.Body)) != 400 || !strings.HasSuffix(sig.ScriptNotification.Body, "…") {
		t.Fatalf("expected overviewSignal body clipped to 400 runes, got len=%d", len([]rune(sig.ScriptNotification.Body)))
	}
	if len([]rune(hydrated[0].ScriptNotification.Body)) != 500 {
		t.Fatalf("expected original event body untouched, got len=%d", len([]rune(hydrated[0].ScriptNotification.Body)))
	}
	if len(sig.ScriptNotification.Meta) != 4 || sig.ScriptNotification.Meta[0] != "m1" {
		t.Fatalf("expected overviewSignal meta capped at 4 entries, got %+v", sig.ScriptNotification.Meta)
	}
	if len(sig.ScriptNotification.Actions) != 1 || sig.ScriptNotification.Actions[0].ID != "send" || sig.ScriptNotification.Actions[0].Label != "Send" || sig.ScriptNotification.Actions[0].Style != "primary" || sig.ScriptNotification.Actions[0].Reply != "" {
		t.Fatalf("expected overviewSignal actions without reply prompt, got %+v", sig.ScriptNotification.Actions)
	}
	if sig.ScriptNotification.Payload == nil || sig.ScriptNotification.Payload.Text != "Short reply" {
		t.Fatalf("expected short payload preserved on overviewSignal, got %+v", sig.ScriptNotification.Payload)
	}

	// Long payload (>600 runes) keeps label as placeholder with empty text so clients hydrate before submitting.
	longSig := overviewSignal(model.Event{
		Type: "script-notification",
		ScriptNotification: &model.ScriptNotification{
			ID:      "n-long",
			Title:   "Long draft",
			Payload: &model.NotificationPayload{Label: "Reply draft", Text: longDraft},
		},
	})
	if longSig.ScriptNotification.Payload == nil || longSig.ScriptNotification.Payload.Label != "Reply draft" || longSig.ScriptNotification.Payload.Text != "" {
		t.Fatalf("expected long payload text omitted as hydration marker, got %+v", longSig.ScriptNotification.Payload)
	}
}

func TestClearHistoryPrefixForcesUnrecoveredResyncAfterZeroClientSkip(t *testing.T) {
	broker, err := New(Config{
		HistorySize: 16,
		HistoryTTL:  time.Minute,
		CheckOrigin: func(*http.Request) bool { return true },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer broker.Close(context.Background())

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		broker.ServeClient(w, r, "user-1")
	}))
	defer srv.Close()
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")

	client := cgo.NewJsonClient(wsURL, cgo.Config{
		MinReconnectDelay: 20 * time.Millisecond,
		MaxReconnectDelay: 100 * time.Millisecond,
	})
	defer client.Close()
	if err := client.Connect(); err != nil {
		t.Fatal(err)
	}

	ch := NodeChatChannel("node-1", "chat-1")
	sub, err := client.NewSubscription(ch)
	if err != nil {
		t.Fatal(err)
	}
	subEvents := make(chan cgo.SubscribedEvent, 8)
	pubNotify := make(chan model.Event, 8)
	sub.OnSubscribed(func(e cgo.SubscribedEvent) { subEvents <- e })
	sub.OnPublication(func(e cgo.PublicationEvent) {
		var ev model.Event
		if json.Unmarshal(e.Data, &ev) == nil {
			pubNotify <- ev
		}
	})
	if err := sub.Subscribe(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-subEvents:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for initial subscribe")
	}

	if _, err := broker.Publish(ch, model.Event{Type: "run", Sequence: 1, ChatID: "chat-1", RunID: "r1"}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-pubNotify:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for initial publication")
	}

	// Simulate sole client disconnecting, then WatchStore skipping committed events
	// while NumClients()==0 and invoking ClearHistoryPrefix.
	if err := client.Disconnect(); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline) && broker.NumClients() > 0; {
		time.Sleep(10 * time.Millisecond)
	}
	broker.MarkRecoveryGapPrefix("node:node-1:")

	if err := client.Connect(); err != nil {
		t.Fatal(err)
	}
	select {
	case rec := <-subEvents:
		if !rec.WasRecovering || rec.Recovered {
			t.Fatalf("expected WasRecovering=true, Recovered=false after recovery gap, got %+v", rec)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for reconnect subscribe")
	}

	// Subsequent publications after reconnect must still deliver and recover normally.
	if _, err := broker.Publish(ch, model.Event{Type: "run", Sequence: 2, ChatID: "chat-1", RunID: "r2"}); err != nil {
		t.Fatal(err)
	}
	select {
	case ev := <-pubNotify:
		if ev.Sequence != 2 || ev.RunID != "r2" {
			t.Fatalf("unexpected post-gap publication: %+v", ev)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for post-gap publication")
	}
}

func TestRouteRemoteEventRoutesProviderUsageToOverviewWithoutHistory(t *testing.T) {
	type emitted struct {
		channel string
		ev      model.Event
		retain  bool
	}
	var got []emitted
	RouteRemoteEventTo("node-ssh-1", model.Event{Type: "provider-usage"}, func(channel string, ev model.Event, retain bool) {
		got = append(got, emitted{channel: channel, ev: ev, retain: retain})
	})
	if len(got) != 1 {
		t.Fatalf("expected 1 routed channel, got %d: %+v", len(got), got)
	}
	if got[0].channel != NodeOverviewChannel("node-ssh-1") || got[0].retain || got[0].ev.NodeID != "node-ssh-1" {
		t.Fatalf("unexpected provider-usage routing: %+v", got[0])
	}
}

func TestOverviewSignalModelQueue(t *testing.T) {
	position := 706
	run := &model.Run{Status: "running", ModelQueuePosition: &position}
	event := model.Event{Type: "run", Run: run}
	if got := overviewSignal(event); got.RunModelQueuePosition == nil || *got.RunModelQueuePosition != position || got.RunWaiting {
		t.Fatalf("queue position lost or mistaken for a user request: %+v", got)
	}
	run.ModelQueuePosition = nil
	if overviewSignal(event).RunModelQueuePosition != nil {
		t.Fatal("ready run still in queue")
	}
}

func TestOverviewSignalConversationReadFields(t *testing.T) {
	ev := model.Event{
		Type:                 "conversation-read",
		AgentID:              "agent-1",
		ChatID:               "chat-1",
		SessionID:            "sess-1",
		ReadSequence:         42,
		ReadAt:               1734700000000,
		ManualUnreadSequence: 42,
		ReadAheadChanged:     true,
	}
	got := overviewSignal(ev)
	if got.AgentID != "agent-1" || got.ReadSequence != 42 || got.ReadAt != 1734700000000 || got.ManualUnreadSequence != 42 || !got.ReadAheadChanged {
		t.Fatalf("overviewSignal dropped conversation-read/agentId metadata: %+v", got)
	}
}

func TestSessionRuntimeRoutesOnlyToChatNotOverview(t *testing.T) {
	type emitted struct {
		channel string
		ev      model.Event
		retain  bool
	}
	var got []emitted
	rt := &model.SessionRuntime{Context: &model.ContextUsage{Used: 12000, Window: 200000}}
	RouteRemoteEventTo("node-1", model.Event{
		Type:      "session-runtime",
		AgentID:   "agent-1",
		ChatID:    "chat-1",
		SessionID: "sess-1",
		Runtime:   rt,
	}, func(channel string, ev model.Event, retain bool) {
		got = append(got, emitted{channel: channel, ev: ev, retain: retain})
	})
	if len(got) != 1 {
		t.Fatalf("expected session-runtime routed to chat channel only, got %d: %+v", len(got), got)
	}
	if got[0].channel != NodeChatChannel("node-1", "chat-1") || !got[0].retain || got[0].ev.Runtime == nil {
		t.Fatalf("unexpected session-runtime routing: %+v", got[0])
	}

	// Rare manual session-context-reset still notifies both chat and overview with AgentID intact.
	got = nil
	RouteRemoteEventTo("node-1", model.Event{
		Type:      "session-context-reset",
		AgentID:   "agent-1",
		ChatID:    "chat-1",
		SessionID: "sess-1",
	}, func(channel string, ev model.Event, retain bool) {
		got = append(got, emitted{channel: channel, ev: ev, retain: retain})
	})
	if len(got) != 2 {
		t.Fatalf("expected session-context-reset on chat + overview, got %d: %+v", len(got), got)
	}
	if got[0].channel != NodeChatChannel("node-1", "chat-1") || got[1].channel != NodeOverviewChannel("node-1") || got[1].ev.AgentID != "agent-1" {
		t.Fatalf("unexpected session-context-reset routing: %+v", got)
	}
}

func TestDefaultCheckOriginStrictHostMatch(t *testing.T) {
	broker, err := New(Config{})
	if err != nil {
		t.Fatal(err)
	}
	defer broker.Close(context.Background())

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		broker.ServeClient(w, r, "user-1")
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	host := strings.TrimPrefix(srv.URL, "http://")

	// Valid exact-host origin must be accepted.
	okClient := cgo.NewJsonClient(wsURL, cgo.Config{
		Header: http.Header{"Origin": {"http://" + host}},
	})
	connected := make(chan struct{}, 1)
	okClient.OnConnected(func(cgo.ConnectedEvent) {
		select {
		case connected <- struct{}{}:
		default:
		}
	})
	if err := okClient.Connect(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-connected:
	case <-time.After(2 * time.Second):
		t.Fatal("expected exact-host origin to connect")
	}
	okClient.Close()

	// Spoofed origins containing host as a substring must be rejected (HTTP 403).
	badOrigins := []string{
		"http://" + host + ".evil.com",
		"https://evil.com/?" + host,
		"https://" + host + "@evil.com",
		"javascript://" + host,
	}
	for _, origin := range badOrigins {
		req, err := http.NewRequest(http.MethodGet, srv.URL, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Origin", origin)
		req.Header.Set("Connection", "Upgrade")
		req.Header.Set("Upgrade", "websocket")
		req.Header.Set("Sec-WebSocket-Version", "13")
		req.Header.Set("Sec-WebSocket-Key", "dGhlIHNhbXBsZSBub25jZQ==")
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatalf("request with origin %q failed: %v", origin, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("expected 403 for spoofed origin %q, got %d", origin, resp.StatusCode)
		}
	}
}

func TestRouteRemoteEventOverviewAndWorksAllowlists(t *testing.T) {
	if !IsWorksEvent("task-reminder") {
		t.Fatal("expected task-reminder to be classified as WorksEvent")
	}

	overviewRetained := []string{
		"agents", "projects", "worktrees", "providers", "skills", "agent-skills",
		"delegation-settings", "permission-settings", "change-actions-settings",
		"starred-models", "peer-visibility",
	}
	for _, typ := range overviewRetained {
		var channels []string
		var retained []bool
		RouteRemoteEventTo("node-1", model.Event{Type: typ}, func(channel string, _ model.Event, retain bool) {
			channels = append(channels, channel)
			retained = append(retained, retain)
		})
		if len(channels) != 1 || channels[0] != NodeOverviewChannel("node-1") || !retained[0] {
			t.Fatalf("event %q routed to (%v, retain=%v), want [%s] retain=true", typ, channels, retained, NodeOverviewChannel("node-1"))
		}
	}

	overviewNoHistory := []string{"provider-usage", "node-overview"}
	for _, typ := range overviewNoHistory {
		var channels []string
		var retained []bool
		RouteRemoteEventTo("node-1", model.Event{Type: typ}, func(channel string, _ model.Event, retain bool) {
			channels = append(channels, channel)
			retained = append(retained, retain)
		})
		if len(channels) != 1 || channels[0] != NodeOverviewChannel("node-1") || retained[0] {
			t.Fatalf("event %q routed to (%v, retain=%v), want [%s] retain=false", typ, channels, retained, NodeOverviewChannel("node-1"))
		}
	}

	worksOnly := []string{
		"task-reminder", "work-items", "issues", "script-decision", "pr-alert",
		"agent-memory", "mcp-servers", "plugins", "auto-retry-settings",
		"guardrail-settings", "keep-awake-settings", "terminal-settings", "question-settings",
		"text-generators", "text-generation-settings",
	}
	for _, typ := range worksOnly {
		var channels []string
		RouteRemoteEventTo("node-1", model.Event{Type: typ}, func(channel string, _ model.Event, _ bool) {
			channels = append(channels, channel)
		})
		if len(channels) != 1 || channels[0] != NodeWorksChannel("node-1") {
			t.Fatalf("workspace/admin event %q routed to %v, want strictly [%s]", typ, channels, NodeWorksChannel("node-1"))
		}
	}
}
