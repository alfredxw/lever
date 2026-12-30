package remote

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	cgo "github.com/centrifugal/centrifuge-go"

	"lever/internal/cloudclient"
	"lever/internal/model"
	"lever/internal/realtime"
	"lever/internal/relay"
	p "lever/internal/remoteproto"
	"lever/internal/store"
	"lever/internal/workspace"
)

func TestPeerOverviewVisibilityResetAgentOrderProjectsAndClearedPausedRuns(t *testing.T) {
	ctx := t.Context()
	host, actor, rootDir := setupPeerTestHost(t, p.AccessWorkspace)
	st := host.App.Store

	// Add a second agent with an earlier createdAt so ordering by createdAt, id
	// differs from lexicographical id ordering.
	agentEarly := model.Agent{ID: "agent-z-early", Name: "Zero Early", CreatedAt: "2026-01-01T00:00:00Z"}
	agentLate := model.Agent{ID: "agent-a-late", Name: "Alpha Late", CreatedAt: "2026-06-01T00:00:00Z"}
	projDir := filepath.Join(rootDir, "proj-1")
	if err := os.MkdirAll(projDir, 0o700); err != nil {
		t.Fatal(err)
	}
	canonProjDir, err := workspace.Canonical(projDir)
	if err != nil {
		t.Fatal(err)
	}
	proj := model.Project{
		ID:        "proj-1",
		Name:      "Project One",
		Scope:     model.Scope{Roots: []model.Root{{ID: "r1", Path: canonProjDir}}, PrimaryRootID: "r1"},
		CreatedAt: "2026-02-01T00:00:00Z",
		WorktreeSetup: map[string]string{
			"/git": "echo secret",
		},
	}

	if err := st.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec("DELETE FROM agents"); err != nil {
			return err
		}
		if _, err := tx.Exec("UPDATE remote_memberships SET expose_all=1 WHERE hub=? AND space=?", actor.scope.HubID, actor.scope.SpaceID); err != nil {
			return err
		}
		for _, a := range []model.Agent{agentLate, agentEarly} {
			if _, err := tx.Exec("INSERT INTO agents(id,data) VALUES(?,?)", a.ID, store.JSON(a)); err != nil {
				return err
			}
		}
		if _, err := tx.Exec("INSERT INTO projects(id,data) VALUES(?,?)", proj.ID, store.JSON(proj)); err != nil {
			return err
		}
		if _, err := tx.Exec("INSERT INTO chats(id,agent_id,data) VALUES('c-cleared',?,?),('c-pinned',?,?)",
			agentEarly.ID, store.JSON(model.Chat{ID: "c-cleared", AgentID: agentEarly.ID, Title: "Cleared"}),
			agentEarly.ID, store.JSON(model.Chat{ID: "c-pinned", AgentID: agentEarly.ID, Title: "Pinned"})); err != nil {
			return err
		}
		if _, err := tx.Exec("INSERT INTO sessions(id,chat_id,kind,data) VALUES('s-cleared','c-cleared','main',?),('s-pinned','c-pinned','main',?)",
			store.JSON(model.Session{ID: "s-cleared", ChatID: "c-cleared", AgentID: agentEarly.ID, Kind: "main"}),
			store.JSON(model.Session{ID: "s-pinned", ChatID: "c-pinned", AgentID: agentEarly.ID, Kind: "main"})); err != nil {
			return err
		}
		rCleared := model.Run{ID: "r-paused-cleared", AgentID: agentEarly.ID, ChatID: "c-cleared", SessionID: "s-cleared", Status: "paused"}
		rPinned := model.Run{ID: "r-paused-pinned", AgentID: agentEarly.ID, ChatID: "c-pinned", SessionID: "s-pinned", Status: "paused"}
		if err := store.InsertRun(tx, &rCleared, rCleared.ID, rCleared.ID); err != nil {
			return err
		}
		if err := store.InsertRun(tx, &rPinned, rPinned.ID, rPinned.ID); err != nil {
			return err
		}
		clearedAct := `{"unreadSequence":10,"clearedSequence":10,"clearedAt":1700000000}`
		pinnedAct := `{"unreadSequence":10,"clearedSequence":10,"clearedAt":1700000000,"pinnedAt":1700000001}`
		if _, err := tx.Exec("UPDATE sessions SET activity=? WHERE id='s-cleared'", clearedAct); err != nil {
			return err
		}
		_, err := tx.Exec("UPDATE sessions SET activity=? WHERE id='s-pinned'", pinnedAct)
		return err
	}); err != nil {
		t.Fatal(err)
	}

	// 1. Full overview: agents ordered by createdAt, Projects included for AccessWorkspace,
	// and cleared unpinned paused run excluded from Runs.
	raw := callPeer(t, host, actor, http.MethodGet, "/peer/v1/overview?runs=1", nil, 200)
	var ov p.NodeOverview
	if err := json.Unmarshal(raw, &ov); err != nil {
		t.Fatal(err)
	}
	if len(ov.Agents) != 2 || ov.Agents[0].ID != agentEarly.ID || ov.Agents[1].ID != agentLate.ID {
		t.Fatalf("expected agents ordered by createdAt [%s, %s], got %+v", agentEarly.ID, agentLate.ID, ov.Agents)
	}
	if len(ov.ProjectList()) != 1 || ov.ProjectList()[0].ID != proj.ID || len(ov.ProjectList()[0].WorktreeSetup) != 0 {
		t.Fatalf("expected sanitized project in workspace overview, got %+v", ov.ProjectList())
	}
	if len(ov.RunList()) != 1 || ov.RunList()[0].ID != "r-paused-pinned" {
		t.Fatalf("expected cleared unpinned paused run excluded from overview?runs=1, got %+v", ov.RunList())
	}

	// 2. GET /peer/v1/projects allowed under AccessWorkspace.
	projRaw := callPeer(t, host, actor, http.MethodGet, "/peer/v1/projects", nil, 200)
	if !bytes.Contains(projRaw, []byte("Project One")) {
		t.Fatalf("expected GET /peer/v1/projects under AccessWorkspace, got %s", projRaw)
	}

	// 3. Visibility mutations via Manage() emit peer-visibility and force incremental
	// overview to fall back to full Reset instead of NoChanges.
	assertResetAfter := func(name string, cur *model.SyncCursor, mutate func() error) *model.SyncCursor {
		t.Helper()
		if err := mutate(); err != nil {
			t.Fatalf("%s mutate: %v", name, err)
		}
		incPath := fmt.Sprintf("/peer/v1/overview?after=%d&epoch=%s", cur.Sequence, cur.Epoch)
		body := callPeer(t, host, actor, http.MethodGet, incPath, nil, 200)
		var res p.NodeOverview
		if err := json.Unmarshal(body, &res); err != nil {
			t.Fatal(err)
		}
		if res.Incremental || res.NoChanges || !res.Reset {
			t.Fatalf("%s: expected full reset overview, got incremental=%v noChanges=%v reset=%v", name, res.Incremental, res.NoChanges, res.Reset)
		}
		return res.SyncCursor
	}

	cur := ov.SyncCursor
	cur = assertResetAfter("local_only chat", cur, func() error {
		_, err := host.Manage(ctx, Management{Action: "local_only", Operation: "chat", ID: "c-cleared", Enabled: true})
		return err
	})
	cur = assertResetAfter("allow_delegation", cur, func() error {
		_, err := host.Manage(ctx, Management{Action: "allow_delegation", Scope: actor.scope, Enabled: false})
		return err
	})
	cur = assertResetAfter("expose_all", cur, func() error {
		_, err := host.Manage(ctx, Management{Action: "expose_all", Scope: actor.scope, Enabled: false})
		return err
	})
	cur = assertResetAfter("expose", cur, func() error {
		_, err := host.Manage(ctx, Management{Action: "expose", Scope: actor.scope, AgentID: agentEarly.ID})
		return err
	})
	cur = assertResetAfter("hide", cur, func() error {
		_, err := host.Manage(ctx, Management{Action: "hide", Scope: actor.scope, AgentID: agentEarly.ID})
		return err
	})
	cur = assertResetAfter("access", cur, func() error {
		_, err := host.Manage(ctx, Management{Action: "access", Scope: actor.scope, AccessLevel: p.AccessWorkspace})
		return err
	})
	extraRoot := filepath.Join(rootDir, "browse-extra")
	if err := os.MkdirAll(extraRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	cur = assertResetAfter("add_browse_root", cur, func() error {
		_, err := host.Manage(ctx, Management{Action: "add_browse_root", Path: extraRoot})
		return err
	})
	roots, err := host.browseRoots(ctx)
	if err != nil || len(roots) == 0 {
		t.Fatalf("browseRoots: %+v err=%v", roots, err)
	}
	_ = assertResetAfter("remove_browse_root", cur, func() error {
		_, err := host.Manage(ctx, Management{Action: "remove_browse_root", ID: roots[0].ID})
		return err
	})

	// 4. AccessChat must omit Projects from NodeOverview.
	if _, err := st.DB.ExecContext(ctx, "UPDATE remote_access SET level='chat' WHERE hub=? AND space=?", actor.scope.HubID, actor.scope.SpaceID); err != nil {
		t.Fatal(err)
	}
	chatRaw := callPeer(t, host, actor, http.MethodGet, "/peer/v1/overview", nil, 200)
	var chatOv p.NodeOverview
	if err := json.Unmarshal(chatRaw, &chatOv); err != nil {
		t.Fatal(err)
	}
	if chatOv.Projects != nil {
		t.Fatalf("AccessChat overview must omit Projects, got %+v", chatOv.Projects)
	}
}

func TestPeerEventVisibilityUnifiedAndStarredModelsEvent(t *testing.T) {
	ctx := t.Context()
	host, actor, _ := setupPeerTestHost(t, p.AccessWorkspace)

	// Overview-safe events are visible even when allowWorks=false (AccessChat).
	for _, typ := range []string{"agents", "projects", "worktrees", "starred-models", "peer-visibility", "providers", "skills"} {
		ev := model.Event{Type: typ}
		vis, err := host.peerEventVisible(ctx, actor.scope, false, "", &ev)
		if err != nil || !vis {
			t.Fatalf("expected overview-safe event %q visible for AccessChat, got vis=%v err=%v", typ, vis, err)
		}
	}

	// Workspace/admin events must be hidden when allowWorks=false and visible when allowWorks=true.
	for _, typ := range []string{"task-reminder", "script-decision", "pr-alert", "mcp-servers", "plugins", "auto-retry-settings"} {
		evDenied := model.Event{Type: typ}
		if vis, err := host.peerEventVisible(ctx, actor.scope, false, "", &evDenied); err != nil || vis {
			t.Fatalf("workspace event %q leaked to AccessChat: vis=%v err=%v", typ, vis, err)
		}
		evOK := model.Event{Type: typ}
		if vis, err := host.peerEventVisible(ctx, actor.scope, true, "", &evOK); err != nil || !vis {
			t.Fatalf("workspace event %q hidden from AccessWorkspace: vis=%v err=%v", typ, vis, err)
		}
	}

	// agent-memory enforces peer_agents visibility when AgentID is present.
	visMem := model.Event{Type: "agent-memory", AgentID: "agent-a"}
	if vis, err := host.peerEventVisible(ctx, actor.scope, true, "", &visMem); err != nil || !vis {
		t.Fatalf("expected exposed agent-memory visible, got vis=%v err=%v", vis, err)
	}
	hiddenMem := model.Event{Type: "agent-memory", AgentID: "agent-hidden"}
	if vis, err := host.peerEventVisible(ctx, actor.scope, true, "", &hiddenMem); err != nil || vis {
		t.Fatalf("hidden agent-memory leaked: vis=%v err=%v", vis, err)
	}

	// PUT /peer/v1/settings/starred-models emits starred-models event.
	beforeSeq, _ := host.App.Store.LatestEventSequence(ctx)
	callPeer(t, host, actor, http.MethodPut, "/peer/v1/settings/starred-models", map[string][]string{"codex": {"gpt-5"}}, 200)
	page, err := host.App.Store.ReplayPage(ctx, beforeSeq)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, ev := range page.Events {
		if ev.Type == "starred-models" {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected starred-models event after PUT /peer/v1/settings/starred-models, got %+v", page.Events)
	}
}

func TestPeerRealtimeInvalidateMarksRecoveryGapNotFalsePositive(t *testing.T) {
	host, actor, _ := setupPeerTestHost(t, p.AccessChat)
	seedPeerRealtimeChat(t, host, "chat-gap", "sess-gap", "agent-a")
	srv, broker := startPeerRealtimeServer(t, host, actor)
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")

	client := cgo.NewJsonClient(wsURL, cgo.Config{})
	defer client.Close()

	subEvents := make(chan cgo.SubscribedEvent, 8)
	pubEvents := make(chan model.Event, 16)
	sub, err := client.NewSubscription(realtime.NodeOverviewChannel(host.App.Store.DeviceID), cgo.SubscriptionConfig{
		Positioned:  true,
		Recoverable: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	sub.OnSubscribed(func(e cgo.SubscribedEvent) { subEvents <- e })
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

	// Publish one event so the client holds a non-zero stream offset.
	if err := host.App.Store.Write(t.Context(), func(tx *sql.Tx) error {
		return store.Event(tx, model.Event{Type: "agents"})
	}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-pubEvents:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for initial overview event")
	}

	// Disconnect client, then invalidate scope. When client reconnects and tries to
	// recover from its old offset, Centrifuge MUST report WasRecovering=true, Recovered=false.
	if err := client.Disconnect(); err != nil {
		t.Fatal(err)
	}
	waitForBrokerClients(t, broker, 0)

	host.invalidatePeerRealtimeScope(actor.scope, false)

	if err := client.Connect(); err != nil {
		t.Fatal(err)
	}
	select {
	case rec := <-subEvents:
		if !rec.WasRecovering || rec.Recovered {
			t.Fatalf("expected WasRecovering=true, Recovered=false after invalidatePeerRealtimeScope, got %+v", rec)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for post-invalidation reconnect subscribe")
	}
}

func TestCloudDevicesDigestAndDropboxPoisonPinAndLeaseRefresh(t *testing.T) {
	// 1. cloudDevicesDigest reflects Draining and Online transitions.
	base := []CloudDeviceView{{Device: cloudclient.Device{ID: "d1", Name: "Mac", Online: true, Draining: false}, VerifiedEndorsed: true}}
	draining := []CloudDeviceView{{Device: cloudclient.Device{ID: "d1", Name: "Mac", Online: true, Draining: true}, VerifiedEndorsed: true}}
	offline := []CloudDeviceView{{Device: cloudclient.Device{ID: "d1", Name: "Mac", Online: false, Draining: false}, VerifiedEndorsed: true}}
	if cloudDevicesDigest(base) == cloudDevicesDigest(draining) {
		t.Fatal("cloudDevicesDigest did not change on Draining transition")
	}
	if cloudDevicesDigest(base) == cloudDevicesDigest(offline) {
		t.Fatal("cloudDevicesDigest did not change on Online transition")
	}

	// 2. Dropbox drain: serializes concurrent runs, deletes poison corrupt/invalid-JSON
	// items after sender key verification, and applies /sessions/pinned cursor marks.
	ctx := t.Context()
	host, _, _ := setupPeerTestHost(t, p.AccessChat)
	host.ctx = ctx
	m := newRelayCloudManager(host)
	host.relayCloud = m

	hostID, _, hostPub, err := m.hostIdentity(ctx)
	if err != nil {
		t.Fatal(err)
	}
	senderPub, senderPriv, _ := ed25519.GenerateKey(rand.Reader)
	senderID := p.NewID()
	scope, _, err := host.ensureDirectScope(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := host.App.Store.Write(ctx, func(tx *sql.Tx) error {
		if err := saveLANController(tx, scope, p.Identity{ID: senderID, PublicKey: senderPub}, "Phone", false); err != nil {
			return err
		}
		if _, err := tx.Exec("INSERT INTO chats(id,agent_id,data) VALUES('chat-pin','agent-a',?)", store.JSON(model.Chat{ID: "chat-pin", AgentID: "agent-a"})); err != nil {
			return err
		}
		_, err := tx.Exec("INSERT INTO sessions(id,chat_id,kind,data,activity) VALUES('sess-pin','chat-pin','main',?,'{}')",
			store.JSON(model.Session{ID: "sess-pin", ChatID: "chat-pin", AgentID: "agent-a", Kind: "main"}))
		return err
	}); err != nil {
		t.Fatal(err)
	}

	// Prepare 3 items: (1) corrupt ciphertext poison, (2) valid AEAD but invalid JSON poison,
	// (3) valid cursor envelope pinning sess-pin.
	aadCursor := []byte(senderID + "->" + hostID + ":cursor")
	badJSONCipher, err := cloudclient.SealDropboxPayload(senderPriv, hostPub, aadCursor, []byte("{not-json"))
	if err != nil {
		t.Fatal(err)
	}
	pinEnv := DropboxEnvelope{
		MessageID: "msg-pin-1",
		Kind:      "cursor",
		PinMarks:  []model.PinMark{{SessionID: "sess-pin", PinnedAt: 1735000000}},
		Timestamp: time.Now().UTC().Unix(),
	}
	pinPlain, _ := json.Marshal(pinEnv)
	pinCipher, err := cloudclient.SealDropboxPayload(senderPriv, hostPub, aadCursor, pinPlain)
	if err != nil {
		t.Fatal(err)
	}

	var (
		mu          sync.Mutex
		deleted     = map[string]bool{}
		inFlight    atomic.Int32
		maxInFlight atomic.Int32
	)
	items := map[string][]byte{
		"item-bad-aead": []byte("corrupt-ciphertext"),
		"item-bad-json": badJSONCipher,
		"item-pin":      pinCipher,
	}
	relaySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/relay/v1/dropbox":
			cur := inFlight.Add(1)
			for {
				prev := maxInFlight.Load()
				if cur <= prev || maxInFlight.CompareAndSwap(prev, cur) {
					break
				}
			}
			time.Sleep(40 * time.Millisecond)
			inFlight.Add(-1)
			mu.Lock()
			list := make([]relay.DropboxItem, 0, len(items))
			for id := range items {
				if deleted[id] {
					continue
				}
				list = append(list, relay.DropboxItem{ID: id, SenderDeviceID: senderID, Kind: "cursor"})
			}
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"items": list})
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/relay/v1/dropbox/"):
			id := strings.TrimPrefix(r.URL.Path, "/relay/v1/dropbox/")
			mu.Lock()
			raw, ok := items[id]
			del := deleted[id]
			mu.Unlock()
			if !ok || del {
				http.NotFound(w, r)
				return
			}
			_, _ = w.Write(raw)
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/relay/v1/dropbox/"):
			id := strings.TrimPrefix(r.URL.Path, "/relay/v1/dropbox/")
			mu.Lock()
			deleted[id] = true
			mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	defer relaySrv.Close()

	// Fire two concurrent drainDropbox calls; dropboxExecMu must serialize them.
	var wg sync.WaitGroup
	wg.Add(2)
	for range 2 {
		go func() {
			defer wg.Done()
			m.drainDropbox(ctx, relaySrv.URL, "", "tok", hostID)
		}()
	}
	wg.Wait()

	if maxInFlight.Load() > 1 {
		t.Fatalf("expected serialized drainDropbox, observed maxInFlight=%d", maxInFlight.Load())
	}
	mu.Lock()
	for _, id := range []string{"item-bad-aead", "item-bad-json", "item-pin"} {
		if !deleted[id] {
			mu.Unlock()
			t.Fatalf("expected dropbox item %q to be deleted (poison or applied), deleted=%v", id, deleted)
		}
	}
	mu.Unlock()

	var pinnedAt int64
	if err := host.App.Store.DB.QueryRowContext(ctx, "SELECT COALESCE(json_extract(activity,'$.pinnedAt'),0) FROM sessions WHERE id='sess-pin'").Scan(&pinnedAt); err != nil || pinnedAt != 1735000000 {
		t.Fatalf("expected sess-pin pinnedAt=1735000000 via dropbox cursor, got %d (err=%v)", pinnedAt, err)
	}

	// 3. Dropbox upload refreshes cached Connect Lease on HTTP 401 and retries.
	targetID := p.NewID()
	targetPub, _, _ := ed25519.GenerateKey(rand.Reader)
	var mintCalls atomic.Int32
	var uploadCalls atomic.Int32
	var uploadRelaySrv *httptest.Server
	uploadRelaySrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := uploadCalls.Add(1)
		_, _ = io.Copy(io.Discard, r.Body)
		if r.Header.Get("Authorization") == "Bearer stale-ticket" {
			http.Error(w, "expired", http.StatusUnauthorized)
			return
		}
		if r.Header.Get("Authorization") != "Bearer fresh-ticket" {
			http.Error(w, fmt.Sprintf("unexpected auth on call %d", n), http.StatusForbidden)
			return
		}
		w.WriteHeader(http.StatusAccepted)
	}))
	defer uploadRelaySrv.Close()

	cloudSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/relay/connect-ticket" {
			mintCalls.Add(1)
			_ = json.NewEncoder(w).Encode(cloudclient.ConnectTicket{
				Ticket:    "fresh-ticket",
				Reusable:  true,
				ExpiresAt: time.Now().Add(time.Hour),
				Relay:     cloudclient.RelayNode{ID: "r1", Endpoint: uploadRelaySrv.URL},
			})
			return
		}
		http.NotFound(w, r)
	}))
	defer cloudSrv.Close()

	if err := m.saveCloudConfig(ctx, CloudConfig{
		Enabled:         true,
		ControlPlaneURL: cloudSrv.URL,
		AccountID:       "acc-1",
		AccessToken:     "tok-1",
		Registered:      true,
		Endorsed:        true,
	}); err != nil {
		t.Fatal(err)
	}
	m.leaseMu.Lock()
	m.connectLeases[targetID] = &connectLeaseSlot{
		ticket: cloudclient.ConnectTicket{
			Ticket:    "stale-ticket",
			Reusable:  true,
			ExpiresAt: time.Now().Add(time.Hour),
			Relay:     cloudclient.RelayNode{ID: "r1", Endpoint: uploadRelaySrv.URL},
		},
		verifiedAt: time.Now(),
	}
	m.leaseMu.Unlock()

	if err := m.EnqueueDropbox(ctx, targetID, targetPub, DropboxEnvelope{
		Kind:     "cursor",
		PinMarks: []model.PinMark{{SessionID: "s1", PinnedAt: 1}},
	}); err != nil {
		t.Fatalf("EnqueueDropbox did not recover from 401 stale connect lease: %v", err)
	}
	if mintCalls.Load() != 1 || uploadCalls.Load() != 2 {
		t.Fatalf("expected 1 lease refresh mint and 2 upload attempts, got mint=%d upload=%d", mintCalls.Load(), uploadCalls.Load())
	}
}

func TestMergeNodeOverviewIncrementalDeltaAndReset(t *testing.T) {
	node := p.NodeDescriptor{NodeID: "node-a", Name: "Studio"}
	base := NodeOverview{
		Node: node,
		Agents: []model.Agent{
			{ID: "a1", Name: "Alpha"},
		},
		Chats: []model.Chat{
			{ID: "c1", AgentID: "a1", Title: "One", UpdatedAt: "2026-12-23T01:00:00Z"},
			{ID: "c2", AgentID: "a1", Title: "Two", UpdatedAt: "2026-12-23T02:00:00Z"},
		},
		Conversations: []model.Conversation{
			{ID: "s1", ChatID: "c1", AgentID: "a1", Preview: "old", MessageAt: "2026-12-23T01:00:00Z"},
			{ID: "s2", ChatID: "c2", AgentID: "a1", Preview: "two", MessageAt: "2026-12-23T02:00:00Z"},
		},
		Cursor:     10,
		SyncCursor: &model.SyncCursor{Epoch: "ep-1", Sequence: 10},
	}

	// 1. NoChanges preserves agents/chats/conversations while advancing cursor and updating runs.
	noChange := mergeNodeOverview(base, NodeOverview{
		Node:        node,
		Incremental: true,
		NoChanges:   true,
		Runs:        p.SlicePtr([]model.Run{{ID: "r1", Status: "running"}}),
		Requests:    p.SlicePtr([]model.Request{{ID: "req1", Status: "pending"}}),
		Cursor:      11,
		SyncCursor:  &model.SyncCursor{Epoch: "ep-1", Sequence: 11},
	})
	if len(noChange.Agents) != 1 || len(noChange.Chats) != 2 || len(noChange.RunList()) != 1 || len(noChange.RequestList()) != 1 || noChange.Cursor != 11 {
		t.Fatalf("noChanges merge unexpected: %+v", noChange)
	}

	// 1b. NoChanges with explicit empty Runs/Requests clears stale live state across JSON round-trip.
	clearWire, err := json.Marshal(NodeOverview{
		Node:        node,
		Incremental: true,
		NoChanges:   true,
		Runs:        p.SlicePtr([]model.Run{}),
		Requests:    p.SlicePtr([]model.Request{}),
		Cursor:      12,
		SyncCursor:  &model.SyncCursor{Epoch: "ep-1", Sequence: 12},
	})
	if err != nil {
		t.Fatal(err)
	}
	var clearDelta NodeOverview
	if err := json.Unmarshal(clearWire, &clearDelta); err != nil {
		t.Fatal(err)
	}
	clearedLive := mergeNodeOverview(noChange, clearDelta)
	if clearedLive.Runs == nil || len(clearedLive.RunList()) != 0 || clearedLive.Requests == nil || len(clearedLive.RequestList()) != 0 {
		t.Fatalf("expected explicit empty runs/requests to clear prior live state, got runs=%+v requests=%+v", clearedLive.Runs, clearedLive.Requests)
	}

	// 2. Delta updates c1/s1, removes c2/s2 via AllChatIDs/AllConversationIDs, keeps agents untouched.
	delta := mergeNodeOverview(clearedLive, NodeOverview{
		Node:               node,
		Incremental:        true,
		AllChatIDs:         p.SlicePtr([]string{"c1", "c3"}),
		AllConversationIDs: p.SlicePtr([]string{"s1"}),
		Chats: []model.Chat{
			{ID: "c1", AgentID: "a1", Title: "One Updated", UpdatedAt: "2026-12-23T03:00:00Z"},
			{ID: "c3", AgentID: "a1", Title: "Three", UpdatedAt: "2026-12-23T04:00:00Z"},
		},
		Conversations: []model.Conversation{
			{ID: "s1", ChatID: "c1", AgentID: "a1", Preview: "fresh", MessageAt: "2026-12-23T03:00:00Z"},
		},
		Cursor:     15,
		SyncCursor: &model.SyncCursor{Epoch: "ep-1", Sequence: 15},
	})
	if len(delta.Agents) != 1 || delta.Agents[0].ID != "a1" {
		t.Fatalf("expected existing agents preserved, got %+v", delta.Agents)
	}
	if len(delta.Chats) != 2 || delta.Chats[0].ID != "c3" || delta.Chats[1].ID != "c1" || delta.Chats[1].Title != "One Updated" {
		t.Fatalf("unexpected merged chats: %+v", delta.Chats)
	}
	if len(delta.Conversations) != 1 || delta.Conversations[0].Preview != "fresh" || delta.Conversations[0].NodeID != "node-a" {
		t.Fatalf("unexpected merged conversations: %+v", delta.Conversations)
	}

	// 2b. Deleting the last agent, project, chat, and conversation via JSON round-trip
	// must emit explicit empty arrays and prune every cached entity to empty.
	emptyDeltaWire, err := json.Marshal(NodeOverview{
		Node:               node,
		Incremental:        true,
		Agents:             []model.Agent{},
		Projects:           p.SlicePtr([]model.Project{}),
		AgentGroups:        p.MapPtr(map[string][]p.Group{}),
		AllAgentIDs:        p.SlicePtr([]string{}),
		AllChatIDs:         p.SlicePtr([]string{}),
		AllConversationIDs: p.SlicePtr([]string{}),
		Chats:              []model.Chat{},
		Conversations:      []model.Conversation{},
		Runs:               p.SlicePtr([]model.Run{}),
		Requests:           p.SlicePtr([]model.Request{}),
		Cursor:             16,
		SyncCursor:         &model.SyncCursor{Epoch: "ep-1", Sequence: 16},
	})
	if err != nil {
		t.Fatal(err)
	}
	var emptyDelta NodeOverview
	if err := json.Unmarshal(emptyDeltaWire, &emptyDelta); err != nil {
		t.Fatal(err)
	}
	emptied := mergeNodeOverview(delta, emptyDelta)
	if len(emptied.Agents) != 0 || len(emptied.Chats) != 0 || len(emptied.Conversations) != 0 ||
		emptied.Projects == nil || len(emptied.ProjectList()) != 0 ||
		emptied.AgentGroups == nil || len(emptied.AgentGroupMap()) != 0 ||
		emptied.Runs == nil || len(emptied.RunList()) != 0 ||
		emptied.Requests == nil || len(emptied.RequestList()) != 0 {
		t.Fatalf("expected empty keep-sets to prune all entities, got %+v", emptied)
	}

	// 3. Reset replaces state wholesale.
	reset := mergeNodeOverview(emptied, NodeOverview{
		Node:       node,
		Reset:      true,
		Agents:     []model.Agent{{ID: "a2", Name: "Beta"}},
		Chats:      []model.Chat{},
		Cursor:     1,
		SyncCursor: &model.SyncCursor{Epoch: "ep-2", Sequence: 1},
	})
	if len(reset.Agents) != 1 || reset.Agents[0].ID != "a2" || len(reset.Chats) != 0 {
		t.Fatalf("reset merge unexpected: %+v", reset)
	}
}

func TestPeerOverviewEmptyCollectionsWireContract(t *testing.T) {
	ctx := t.Context()
	host, actor, rootDir := setupPeerTestHost(t, p.AccessWorkspace)
	st := host.App.Store

	projDir := filepath.Join(rootDir, "solo-proj")
	if err := os.MkdirAll(projDir, 0o700); err != nil {
		t.Fatal(err)
	}
	canonProjDir, err := workspace.Canonical(projDir)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	agent := model.Agent{
		ID:        "agent-solo",
		Name:      "Solo Agent",
		CreatedAt: now,
		Profile:   model.Profile{Roots: []model.Root{{ID: "r1", Path: canonProjDir}}},
	}
	proj := model.Project{
		ID:        "proj-solo",
		Name:      "Solo Project",
		Scope:     model.Scope{Roots: []model.Root{{ID: "r1", Path: canonProjDir}}, PrimaryRootID: "r1"},
		CreatedAt: now,
	}
	chat := model.Chat{ID: "c-solo", AgentID: agent.ID, Title: "Solo Chat", UpdatedAt: now}
	sess := model.Session{ID: "s-solo", ChatID: chat.ID, AgentID: agent.ID, Kind: "main", Title: "Solo Chat"}
	run := model.Run{ID: "r-solo", ChatID: chat.ID, SessionID: sess.ID, AgentID: agent.ID, Status: "running", CreatedAt: now}
	req := model.Request{ID: "req-solo", RunID: run.ID, ChatID: chat.ID, SessionID: sess.ID, Status: "pending", Title: "Approve"}
	if err := st.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec("DELETE FROM agents"); err != nil {
			return err
		}
		if _, err := tx.Exec("UPDATE remote_memberships SET expose_all=1 WHERE hub=? AND space=?", actor.scope.HubID, actor.scope.SpaceID); err != nil {
			return err
		}
		if _, err := tx.Exec("INSERT INTO agents(id,data) VALUES(?,?)", agent.ID, store.JSON(agent)); err != nil {
			return err
		}
		if _, err := tx.Exec("INSERT INTO projects(id,data) VALUES(?,?)", proj.ID, store.JSON(proj)); err != nil {
			return err
		}
		if _, err := tx.Exec("INSERT INTO chats(id,agent_id,data) VALUES(?,?,?)", chat.ID, chat.AgentID, store.JSON(chat)); err != nil {
			return err
		}
		if _, err := tx.Exec("INSERT INTO sessions(id,chat_id,kind,data,activity) VALUES(?,?,?,?,?)", sess.ID, sess.ChatID, sess.Kind, store.JSON(sess), `{"messageAt":"`+now+`"}`); err != nil {
			return err
		}
		if err := store.InsertRun(tx, &run, run.ID, run.ID); err != nil {
			return err
		}
		_, err := tx.Exec("INSERT INTO requests(id,run_id,chat_id,status,data) VALUES(?,?,?,?,?)", req.ID, req.RunID, req.ChatID, req.Status, store.JSON(req))
		return err
	}); err != nil {
		t.Fatal(err)
	}

	assertRawJSONKey := func(t *testing.T, body []byte, key, want string) {
		t.Helper()
		var rawMap map[string]json.RawMessage
		if err := json.Unmarshal(body, &rawMap); err != nil {
			t.Fatalf("decode raw map: %v", err)
		}
		got, ok := rawMap[key]
		if want == "" {
			if ok {
				t.Fatalf("expected key %q to be omitted, got %s", key, string(got))
			}
			return
		}
		if !ok {
			t.Fatalf("expected key %q=%s in wire JSON, but key was omitted: %s", key, want, string(body))
		}
		if string(bytes.TrimSpace(got)) != want {
			t.Fatalf("wire JSON key %q = %s, want %s", key, string(got), want)
		}
	}

	// 1. Cold full overview with active run + pending request + project + chat.
	initialRaw := callPeer(t, host, actor, http.MethodGet, "/peer/v1/overview?runs=1&requests=1", nil, 200)
	var prev NodeOverview
	if err := json.Unmarshal(initialRaw, &prev); err != nil {
		t.Fatal(err)
	}
	if len(prev.RunList()) != 1 || len(prev.RequestList()) != 1 || len(prev.ProjectList()) != 1 || len(prev.Chats) != 1 || len(prev.Conversations) != 1 {
		t.Fatalf("unexpected initial overview: %+v", prev)
	}

	// 2. Finish the last run and answer the last pending request -> wire JSON MUST explicitly emit
	// "runs":[] and "requests":[] (never omitted by Go omitempty!), and merging clears prev state.
	run.Status = "completed"
	req.Status = "answered"
	if err := st.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec("UPDATE runs SET status='completed', data=? WHERE id=?", store.JSON(run), run.ID); err != nil {
			return err
		}
		if _, err := tx.Exec("UPDATE requests SET status='answered', data=? WHERE id=?", store.JSON(req), req.ID); err != nil {
			return err
		}
		return store.Event(tx, model.Event{Type: "run", ChatID: chat.ID, SessionID: sess.ID, RunID: run.ID, RunStatus: "completed"})
	}); err != nil {
		t.Fatal(err)
	}
	settledPath := fmt.Sprintf("/peer/v1/overview?runs=1&requests=1&after=%d&epoch=%s", prev.SyncCursor.Sequence, prev.SyncCursor.Epoch)
	settledRaw := callPeer(t, host, actor, http.MethodGet, settledPath, nil, 200)
	assertRawJSONKey(t, settledRaw, "runs", "[]")
	assertRawJSONKey(t, settledRaw, "requests", "[]")
	// agentsDirty is false on chat-only run completion -> allAgentIds/projects must be omitted.
	assertRawJSONKey(t, settledRaw, "allAgentIds", "")
	assertRawJSONKey(t, settledRaw, "projects", "")
	var settledDelta NodeOverview
	if err := json.Unmarshal(settledRaw, &settledDelta); err != nil {
		t.Fatal(err)
	}
	afterSettle := mergeNodeOverview(prev, settledDelta)
	if afterSettle.Runs == nil || len(afterSettle.RunList()) != 0 || afterSettle.Requests == nil || len(afterSettle.RequestList()) != 0 {
		t.Fatalf("expected merged overview runs/requests cleared, got runs=%+v requests=%+v", afterSettle.Runs, afterSettle.Requests)
	}
	// Re-marshaling through NodeView (/api/nodes) must also keep explicit empty arrays.
	nodeViewRaw, err := json.Marshal(NodeView{NodeOverview: afterSettle})
	if err != nil {
		t.Fatal(err)
	}
	assertRawJSONKey(t, nodeViewRaw, "runs", "[]")
	assertRawJSONKey(t, nodeViewRaw, "requests", "[]")

	// 3. Delete the last chat, conversation, and project -> incremental overview must explicitly emit
	// "allChatIds":[], "allConversationIds":[], "projects":[], and merging must leave zero ghosts.
	if err := st.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec("DELETE FROM requests"); err != nil {
			return err
		}
		if _, err := tx.Exec("DELETE FROM runs"); err != nil {
			return err
		}
		if _, err := tx.Exec("DELETE FROM sessions WHERE id=?", sess.ID); err != nil {
			return err
		}
		if _, err := tx.Exec("DELETE FROM chats WHERE id=?", chat.ID); err != nil {
			return err
		}
		if _, err := tx.Exec("DELETE FROM projects WHERE id=?", proj.ID); err != nil {
			return err
		}
		if err := store.Event(tx, model.Event{Type: "chats", ChatID: chat.ID}); err != nil {
			return err
		}
		return store.Event(tx, model.Event{Type: "projects"})
	}); err != nil {
		t.Fatal(err)
	}
	deletedPath := fmt.Sprintf("/peer/v1/overview?runs=1&requests=1&after=%d&epoch=%s", afterSettle.SyncCursor.Sequence, afterSettle.SyncCursor.Epoch)
	deletedRaw := callPeer(t, host, actor, http.MethodGet, deletedPath, nil, 200)
	assertRawJSONKey(t, deletedRaw, "allChatIds", "[]")
	assertRawJSONKey(t, deletedRaw, "allConversationIds", "[]")
	assertRawJSONKey(t, deletedRaw, "projects", "[]")
	assertRawJSONKey(t, deletedRaw, "agentGroups", "{}")
	assertRawJSONKey(t, deletedRaw, "runs", "[]")
	assertRawJSONKey(t, deletedRaw, "requests", "[]")
	var deletedDelta NodeOverview
	if err := json.Unmarshal(deletedRaw, &deletedDelta); err != nil {
		t.Fatal(err)
	}
	afterDelete := mergeNodeOverview(afterSettle, deletedDelta)
	if len(afterDelete.Chats) != 0 || len(afterDelete.Conversations) != 0 || len(afterDelete.ProjectList()) != 0 {
		t.Fatalf("expected ghost-free empty chats/conversations/projects after last delete, got chats=%+v convs=%+v projects=%+v",
			afterDelete.Chats, afterDelete.Conversations, afterDelete.ProjectList())
	}

	// 4. Delete the last agent -> incremental overview must explicitly emit "allAgentIds":[]
	// and merging must clear agents to empty.
	if err := st.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec("DELETE FROM agents WHERE id=?", agent.ID); err != nil {
			return err
		}
		return store.Event(tx, model.Event{Type: "agents", AgentID: agent.ID})
	}); err != nil {
		t.Fatal(err)
	}
	noAgentPath := fmt.Sprintf("/peer/v1/overview?runs=1&requests=1&after=%d&epoch=%s", afterDelete.SyncCursor.Sequence, afterDelete.SyncCursor.Epoch)
	noAgentRaw := callPeer(t, host, actor, http.MethodGet, noAgentPath, nil, 200)
	assertRawJSONKey(t, noAgentRaw, "allAgentIds", "[]")
	var noAgentDelta NodeOverview
	if err := json.Unmarshal(noAgentRaw, &noAgentDelta); err != nil {
		t.Fatal(err)
	}
	afterAgentDelete := mergeNodeOverview(afterDelete, noAgentDelta)
	if len(afterAgentDelete.Agents) != 0 {
		t.Fatalf("expected 0 agents after deleting last agent, got %+v", afterAgentDelete.Agents)
	}

	// 5. Bare /peer/v1/overview (no runs=1 / requests=1) under AccessChat must omit runs, requests, and projects.
	if _, err := st.DB.ExecContext(ctx, "UPDATE remote_access SET level='chat' WHERE hub=? AND space=?", actor.scope.HubID, actor.scope.SpaceID); err != nil {
		t.Fatal(err)
	}
	bareRaw := callPeer(t, host, actor, http.MethodGet, "/peer/v1/overview", nil, 200)
	assertRawJSONKey(t, bareRaw, "runs", "")
	assertRawJSONKey(t, bareRaw, "requests", "")
	assertRawJSONKey(t, bareRaw, "projects", "")
	assertRawJSONKey(t, bareRaw, "activeRuns", "")

	// 6. Legacy v0.7.0 host compatibility: omitted runs/requests on followNode's
	// /overview?requests=1&runs=1 response normalize to explicit [] and clear stale n.view.
	var legacyDelta NodeOverview
	if err := json.Unmarshal([]byte(`{"node":{"nodeId":"`+prev.Node.NodeID+`"},"incremental":true,"noChanges":true,"agents":[],"chats":[],"conversations":[],"cursor":99,"syncCursor":{"epoch":"`+prev.SyncCursor.Epoch+`","sequence":99}}`), &legacyDelta); err != nil {
		t.Fatal(err)
	}
	normalizeFollowedOverview(&legacyDelta, p.AccessWorkspace)
	clearedLegacy := mergeNodeOverview(prev, legacyDelta)
	if clearedLegacy.Runs == nil || len(clearedLegacy.RunList()) != 0 || clearedLegacy.Requests == nil || len(clearedLegacy.RequestList()) != 0 {
		t.Fatalf("expected legacy v0.7.0 omitted runs/requests to clear n.view, got runs=%+v requests=%+v", clearedLegacy.Runs, clearedLegacy.Requests)
	}
	if len(clearedLegacy.ProjectList()) != 1 {
		t.Fatalf("expected noChanges legacy delta to preserve cached projects, got %+v", clearedLegacy.ProjectList())
	}
	legacyNodeViewRaw, err := json.Marshal(NodeView{NodeOverview: clearedLegacy})
	if err != nil {
		t.Fatal(err)
	}
	assertRawJSONKey(t, legacyNodeViewRaw, "runs", "[]")
	assertRawJSONKey(t, legacyNodeViewRaw, "requests", "[]")
}
