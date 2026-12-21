package app

import (
	"context"
	"database/sql"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"lever/internal/model"
	"lever/internal/plugin"
	"lever/internal/store"
)

func TestFeishuInboundDefersUserCacheAndHydrationUntilAuthorized(t *testing.T) {
	ctx := context.Background()
	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Shutdown() })

	rtCtx, rtCancel := context.WithCancel(ctx)
	defer rtCancel()

	const botID = "bot-auth-bounds"
	settings := defaultFeishuSettings()
	settings.AgentID = "agent-1"
	settings.DMAccess = "admin"
	settings.Admins = []string{"ou_admin"}
	settings.GroupEnabled = true
	settings.GroupAccess = "whitelist"
	settings.ChatOverrides = []model.FeishuChatOverride{
		{ID: "ov-1", ChatID: "oc_allowed_group", Enabled: true, GroupMention: "at_only"},
	}

	rt := &channelRuntime{
		botID:   botID,
		appID:   "cli_test",
		ctx:     rtCtx,
		cancel:  rtCancel,
		streams: newFeishuStreamManager(),
		state:   "online",
	}

	var hydratedMu sync.Mutex
	hydratedIDs := map[string]int{}
	a.mu.Lock()
	a.feishu.enabled = true
	a.feishu.bots = []feishuBotConfig{{
		ID:        botID,
		AppID:     "cli_test",
		BotOpenID: "ou_bot",
		Enabled:   true,
		Settings:  settings,
	}}
	a.feishu.runtimes = map[string]*channelRuntime{botID: rt}
	a.feishu.hydrateGetUser = func(_ context.Context, _ *channelRuntime, openID string) (model.FeishuContact, error) {
		hydratedMu.Lock()
		hydratedIDs[openID]++
		hydratedMu.Unlock()
		return model.FeishuContact{OpenID: openID, Name: "User " + openID, AvatarURL: "https://example.com/a.png"}, nil
	}
	a.mu.Unlock()

	waitHydrationIdle := func() {
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			a.mu.Lock()
			busy := a.feishu.hydrateWorkers > 0 || len(a.feishu.hydrateQueue) > 0
			a.mu.Unlock()
			if !busy {
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatal("timed out waiting for hydration workers to drain")
	}

	// 1. Unauthorized group message (not in whitelist) must NOT remember sender/mentions or hydrate.
	if err := a.receiveChannelMessage(ctx, rt, plugin.ChannelMessage{
		ID:         "om_unauth_group_1",
		ChatID:     "oc_unauth_group",
		ChatType:   "group",
		UserID:     "ou_unauth_group_sender",
		SenderType: "user",
		Text:       "hello @_user_1",
		Mentions: []plugin.ChannelMention{
			{Key: "@_user_1", OpenID: "ou_unauth_mention", Name: "Mentioned"},
		},
	}); err != nil {
		t.Fatalf("receiveChannelMessage(unauth group): %v", err)
	}
	waitHydrationIdle()

	a.mu.Lock()
	if n := len(a.feishu.userCache[botID]); n != 0 {
		a.mu.Unlock()
		t.Fatalf("expected 0 cached users after unauthorized group message, got %d", n)
	}
	a.mu.Unlock()
	hydratedMu.Lock()
	if len(hydratedIDs) != 0 {
		hydratedMu.Unlock()
		t.Fatalf("expected 0 hydration calls after unauthorized group message, got %v", hydratedIDs)
	}
	hydratedMu.Unlock()

	// 2. Unauthorized DM flood: only the first feishuMaxAccessRequests (20) are admitted,
	//    remembered, and hydrated; 21..25 are dropped without growing userCache or triggering hydration,
	//    and mentions inside unauthorized DMs are never remembered.
	for i := 1; i <= feishuMaxAccessRequests+5; i++ {
		uid := fmt.Sprintf("ou_stranger_%02d", i)
		if err := a.receiveChannelMessage(ctx, rt, plugin.ChannelMessage{
			ID:         fmt.Sprintf("om_dm_%02d", i),
			ChatID:     fmt.Sprintf("oc_dm_%02d", i),
			ChatType:   "p2p",
			UserID:     uid,
			SenderType: "user",
			Text:       "please let me in @_user_1",
			Mentions: []plugin.ChannelMention{
				{Key: "@_user_1", OpenID: fmt.Sprintf("ou_dm_mention_%02d", i), Name: "Fake"},
			},
		}); err != nil {
			t.Fatalf("receiveChannelMessage(stranger %d): %v", i, err)
		}
	}
	waitHydrationIdle()

	a.mu.Lock()
	reqCount := len(a.feishu.accessRequests[botID])
	cacheCount := len(a.feishu.userCache[botID])
	_, overflowCached := a.feishu.userCache[botID]["ou_stranger_21"]
	_, mentionCached := a.feishu.userCache[botID]["ou_dm_mention_01"]
	a.mu.Unlock()

	if reqCount != feishuMaxAccessRequests {
		t.Fatalf("expected %d access requests, got %d", feishuMaxAccessRequests, reqCount)
	}
	if cacheCount != feishuMaxAccessRequests {
		t.Fatalf("expected exactly %d cached users (admitted requesters only), got %d", feishuMaxAccessRequests, cacheCount)
	}
	if overflowCached {
		t.Fatal("overflow unauthorized DM sender ou_stranger_21 must not be cached")
	}
	if mentionCached {
		t.Fatal("mention inside unauthorized DM must not be cached")
	}
	hydratedMu.Lock()
	if len(hydratedIDs) != feishuMaxAccessRequests {
		hydratedMu.Unlock()
		t.Fatalf("expected %d hydration calls for admitted DM requesters, got %d", feishuMaxAccessRequests, len(hydratedIDs))
	}
	if hydratedIDs["ou_stranger_21"] != 0 {
		hydratedMu.Unlock()
		t.Fatal("overflow unauthorized DM sender ou_stranger_21 must not be hydrated")
	}
	hydratedMu.Unlock()

	// 3. Authorized group message (in whitelist, even without @mention triggering a run)
	//    remembers sender + mentions and schedules hydration normally.
	if err := a.receiveChannelMessage(ctx, rt, plugin.ChannelMessage{
		ID:         "om_auth_group_1",
		ChatID:     "oc_allowed_group",
		ChatType:   "group",
		UserID:     "ou_allowed_member",
		SenderType: "user",
		Text:       "fyi @_user_1",
		Mentions: []plugin.ChannelMention{
			{Key: "@_user_1", OpenID: "ou_allowed_mention", Name: "Alice"},
		},
	}); err != nil {
		t.Fatalf("receiveChannelMessage(auth group): %v", err)
	}
	waitHydrationIdle()

	a.mu.Lock()
	memberName := a.cachedFeishuUserNameLocked(botID, "ou_allowed_member")
	mentionName := a.cachedFeishuUserNameLocked(botID, "ou_allowed_mention")
	a.mu.Unlock()
	if memberName != "User ou_allowed_member" || mentionName != "Alice" {
		t.Fatalf("expected authorized group sender+mention cached, got member=%q mention=%q", memberName, mentionName)
	}
}

func TestFeishuCachesBoundedSizeAndTTLEviction(t *testing.T) {
	a := &App{}
	const botID = "bot-bounds"
	t0 := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

	// 1. userCache enforces feishuMaxCachedUsersPerBot (2000) and evicts oldest entries.
	for i := 0; i < feishuMaxCachedUsersPerBot+50; i++ {
		uid := fmt.Sprintf("ou_u_%04d", i)
		a.rememberFeishuUserAtLocked(botID, model.FeishuContact{
			OpenID: uid,
			Name:   fmt.Sprintf("User %d", i),
		}, t0.Add(time.Duration(i)*time.Second))
	}
	if got := len(a.feishu.userCache[botID]); got != feishuMaxCachedUsersPerBot {
		t.Fatalf("expected userCache capped at %d, got %d", feishuMaxCachedUsersPerBot, got)
	}
	if _, ok := a.feishu.userCache[botID]["ou_u_0000"]; ok {
		t.Fatal("expected oldest user ou_u_0000 to be evicted")
	}
	if _, ok := a.feishu.userCache[botID][fmt.Sprintf("ou_u_%04d", feishuMaxCachedUsersPerBot+49)]; !ok {
		t.Fatal("expected newest user to remain in userCache")
	}

	// TTL eviction drops stale users once past feishuUserCacheTTL.
	expiredTime := t0.Add(feishuUserCacheTTL + time.Hour)
	a.rememberFeishuUserAtLocked(botID, model.FeishuContact{OpenID: "ou_fresh", Name: "Fresh"}, expiredTime)
	if _, ok := a.cachedFeishuUserLocked(botID, fmt.Sprintf("ou_u_%04d", feishuMaxCachedUsersPerBot+49), expiredTime); ok {
		t.Fatal("expected expired cached user to be evicted by TTL")
	}
	if c, ok := a.cachedFeishuUserLocked(botID, "ou_fresh", expiredTime); !ok || c.Name != "Fresh" {
		t.Fatalf("expected fresh user preserved, got ok=%v contact=%+v", ok, c)
	}

	// 2. chatMembersFetched enforces feishuMaxChatMembersTracked (500) and TTL eviction.
	for i := 0; i < feishuMaxChatMembersTracked+80; i++ {
		cid := fmt.Sprintf("oc_chat_%04d", i)
		if !a.shouldFetchFeishuChatMembersAtLocked(botID, cid, t0.Add(time.Duration(i)*time.Millisecond)) {
			t.Fatalf("expected first fetch for %s to be allowed", cid)
		}
	}
	if got := len(a.feishu.chatMembersFetched[botID]); got != feishuMaxChatMembersTracked {
		t.Fatalf("expected chatMembersFetched capped at %d, got %d", feishuMaxChatMembersTracked, got)
	}
	if _, ok := a.feishu.chatMembersFetched[botID]["oc_chat_0000"]; ok {
		t.Fatal("expected oldest chat oc_chat_0000 to be evicted")
	}
	// After TTL passes, previously fetched chat is eligible again and expired entries are swept.
	afterTTL := t0.Add(feishuChatMembersTTL + time.Second)
	if !a.shouldFetchFeishuChatMembersAtLocked(botID, fmt.Sprintf("oc_chat_%04d", feishuMaxChatMembersTracked+79), afterTTL) {
		t.Fatal("expected chat to be fetchable again after feishuChatMembersTTL")
	}
	if got := len(a.feishu.chatMembersFetched[botID]); got != 1 {
		t.Fatalf("expected expired chatMembersFetched entries swept to 1, got %d", got)
	}

	// 3. pruneTimestampMap bounds hydrating map cleanly.
	hydrating := map[string]time.Time{}
	for i := 0; i < feishuMaxHydratingPerBot+25; i++ {
		hydrating[fmt.Sprintf("ou_h_%04d", i)] = t0.Add(time.Duration(i) * time.Millisecond)
	}
	pruneTimestampMap(hydrating, t0.Add(time.Second), feishuUserHydrateCooldown, feishuMaxHydratingPerBot)
	if got := len(hydrating); got != feishuMaxHydratingPerBot {
		t.Fatalf("expected hydrating capped at %d, got %d", feishuMaxHydratingPerBot, got)
	}
	if _, ok := hydrating["ou_h_0000"]; ok {
		t.Fatal("expected oldest hydrating entry evicted")
	}
}

func TestFeishuHydrationConcurrencyBounded(t *testing.T) {
	ctx := context.Background()
	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Shutdown() })

	rtCtx, rtCancel := context.WithCancel(ctx)
	defer rtCancel()
	const botID = "bot-hydrate-sem"
	rt := &channelRuntime{
		botID:   botID,
		ctx:     rtCtx,
		cancel:  rtCancel,
		streams: newFeishuStreamManager(),
	}

	var inFlight atomic.Int32
	var maxInFlight atomic.Int32
	var completed atomic.Int32

	a.mu.Lock()
	a.feishu.runtimes = map[string]*channelRuntime{botID: rt}
	a.feishu.hydrateGetUser = func(_ context.Context, _ *channelRuntime, openID string) (model.FeishuContact, error) {
		cur := inFlight.Add(1)
		for {
			prev := maxInFlight.Load()
			if cur <= prev || maxInFlight.CompareAndSwap(prev, cur) {
				break
			}
		}
		time.Sleep(15 * time.Millisecond)
		inFlight.Add(-1)
		completed.Add(1)
		return model.FeishuContact{OpenID: openID, Name: "N-" + openID, AvatarURL: "https://example.com/u.png"}, nil
	}
	const totalUsers = 24
	ids := make([]string, 0, totalUsers)
	for i := 0; i < totalUsers; i++ {
		ids = append(ids, fmt.Sprintf("ou_conc_%02d", i))
	}
	a.scheduleFeishuUserHydrationLocked(rt, ids)
	a.mu.Unlock()

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if completed.Load() == totalUsers {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := completed.Load(); got != totalUsers {
		t.Fatalf("expected all %d hydrations to finish, got %d", totalUsers, got)
	}
	if peak := maxInFlight.Load(); peak > feishuMaxHydrateConcurrency {
		t.Fatalf("concurrent GetUser hydrations exceeded limit %d: peak=%d", feishuMaxHydrateConcurrency, peak)
	}
	if peak := maxInFlight.Load(); peak < 2 {
		t.Fatalf("expected parallel hydration workers up to %d, got peak=%d", feishuMaxHydrateConcurrency, peak)
	}
}

func TestFeishuStreamPruneOrphanGraceAndUnbindDM(t *testing.T) {
	// Part A: pruneExceptAt keeps unsettled opened streams during grace window and drops orphans after grace.
	m := newFeishuStreamManager()
	t0 := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

	s := m.getOrAttach("run-orphan", "om_orig", feishuDeliveryMeta{
		RemoteChatID:    "oc_chat_1",
		StreamMessageID: "om_card_1",
	})
	if s == nil || !m.hasTrackedRun("run-orphan") {
		t.Fatal("expected run-orphan to be tracked")
	}

	// First prune outside keep starts the grace clock without dropping (preserves takeForFinal handoff).
	m.pruneExceptAt(map[string]bool{}, t0, feishuStreamOrphanGrace)
	if !m.hasTrackedRun("run-orphan") {
		t.Fatal("expected unsettled stream preserved during handoff grace period")
	}

	// Still within grace period -> preserved.
	m.pruneExceptAt(map[string]bool{}, t0.Add(feishuStreamOrphanGrace-time.Second), feishuStreamOrphanGrace)
	if !m.hasTrackedRun("run-orphan") {
		t.Fatal("expected unsettled stream preserved before grace period expires")
	}

	// If run becomes active again before grace expires, grace timer resets.
	m.pruneExceptAt(map[string]bool{"run-orphan": true}, t0.Add(feishuStreamOrphanGrace), feishuStreamOrphanGrace)
	m.pruneExceptAt(map[string]bool{}, t0.Add(feishuStreamOrphanGrace+time.Second), feishuStreamOrphanGrace)
	if !m.hasTrackedRun("run-orphan") {
		t.Fatal("expected grace timer to reset when run re-entered keep set")
	}

	// Once continuously absent for >= orphanGrace, orphan entry is cleaned up.
	m.pruneExceptAt(map[string]bool{}, t0.Add(2*feishuStreamOrphanGrace+time.Second), feishuStreamOrphanGrace)
	if m.hasTrackedRun("run-orphan") {
		t.Fatal("expected orphaned unsettled stream to be evicted after grace period")
	}

	// Part B: UnbindFeishuBotDM immediately cleans up DM stream entries while keeping group streams intact.
	ctx := context.Background()
	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Shutdown() })

	const botID = "bot-unbind"
	rtCtx, rtCancel := context.WithCancel(ctx)
	defer rtCancel()
	rt := &channelRuntime{
		botID:   botID,
		ctx:     rtCtx,
		cancel:  rtCancel,
		streams: newFeishuStreamManager(),
		state:   "online",
	}

	dmStream := rt.streams.getOrAttach("run-dm-1", "om_dm_orig", feishuDeliveryMeta{
		BotID:           botID,
		RemoteChatID:    "oc_dm_bound",
		ChatType:        "p2p",
		ReplyStyle:      "card",
		StreamMessageID: "om_dm_stream_card",
	})
	groupStream := rt.streams.getOrAttach("run-grp-1", "om_grp_orig", feishuDeliveryMeta{
		BotID:           botID,
		RemoteChatID:    "oc_group_other",
		ChatType:        "group",
		ReplyStyle:      "card",
		StreamMessageID: "om_grp_stream_card",
	})
	if dmStream == nil || groupStream == nil {
		t.Fatal("expected both DM and group streams attached")
	}

	if err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		ts := now()
		ag := model.Agent{ID: "ag-unbind", Name: "Agent", CreatedAt: ts, UpdatedAt: ts}
		if _, err := tx.ExecContext(ctx, "INSERT INTO agents(id,data) VALUES(?,?)", ag.ID, store.JSON(ag)); err != nil {
			return err
		}
		ch := model.Chat{ID: "chat-unbind", AgentID: ag.ID, Title: "Feishu", Source: "channel", CreatedAt: ts, UpdatedAt: ts}
		if _, err := tx.ExecContext(ctx, "INSERT INTO chats(id,agent_id,data) VALUES(?,?,?)", ch.ID, ag.ID, store.JSON(ch)); err != nil {
			return err
		}
		sess := model.Session{ID: "sess-unbind", ChatID: ch.ID, AgentID: ag.ID, Kind: "main", CreatedAt: ts}
		if _, err := tx.ExecContext(ctx, "INSERT INTO sessions(id,chat_id,kind,data) VALUES(?,?,?,?)", sess.ID, ch.ID, sess.Kind, store.JSON(sess)); err != nil {
			return err
		}
		dmRun := model.Run{ID: "run-dm-1", SessionID: sess.ID, ChatID: ch.ID, AgentID: ag.ID, Status: "running", CreatedAt: ts}
		if err := store.InsertRun(tx, &dmRun, "cmd-dm-1", "hash-dm-1"); err != nil {
			return err
		}
		grpRun := model.Run{ID: "run-grp-1", SessionID: sess.ID, ChatID: ch.ID, AgentID: ag.ID, Status: "running", CreatedAt: ts}
		if err := store.InsertRun(tx, &grpRun, "cmd-grp-1", "hash-grp-1"); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx,
			"INSERT INTO channel_deliveries(run_id,binding_id,message_id,part,status) VALUES(?,?,?,'answer','pending')",
			"run-dm-1", botID, "om_dm_orig"); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx,
			"INSERT INTO feishu_delivery_meta(run_id,data) VALUES(?,?)",
			"run-dm-1", store.JSON(feishuDeliveryMeta{BotID: botID, RemoteChatID: "oc_dm_bound", ChatType: "p2p"})); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx,
			"INSERT INTO channel_deliveries(run_id,binding_id,message_id,part,status) VALUES(?,?,?,'answer','pending')",
			"run-grp-1", botID, "om_grp_orig"); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx,
			"INSERT INTO feishu_delivery_meta(run_id,data) VALUES(?,?)",
			"run-grp-1", store.JSON(feishuDeliveryMeta{BotID: botID, RemoteChatID: "oc_group_other", ChatType: "group"})); err != nil {
			return err
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	a.mu.Lock()
	a.feishu.enabled = true
	a.feishu.bots = []feishuBotConfig{{
		ID:      botID,
		AppID:   "cli_unbind",
		Enabled: true,
		Binding: channelBinding{
			ID:     "bind-1",
			UserID: "ou_owner",
			ChatID: "oc_dm_bound",
		},
		Settings: defaultFeishuSettings(),
	}}
	a.feishu.runtimes = map[string]*channelRuntime{botID: rt}
	a.mu.Unlock()

	if _, err := a.UnbindFeishuBotDM(ctx, botID); err != nil {
		t.Fatalf("UnbindFeishuBotDM: %v", err)
	}

	if rt.streams.hasTrackedRun("run-dm-1") {
		t.Fatal("expected DM stream run-dm-1 removed immediately on UnbindFeishuBotDM")
	}
	dmStream.mu.Lock()
	dmSettled := dmStream.settled
	dmStream.mu.Unlock()
	if !dmSettled {
		t.Fatal("expected DM stream marked settled on UnbindFeishuBotDM")
	}
	if !rt.streams.hasTrackedRun("run-grp-1") {
		t.Fatal("expected unrelated group stream run-grp-1 to remain tracked after UnbindFeishuBotDM")
	}
}

func TestFeishuAccessRequestsExpireAndUnbindDMHasNoLockOrderDeadlock(t *testing.T) {
	ctx := context.Background()
	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Shutdown() })

	const botID = "bot-expiry-race"
	rtCtx, rtCancel := context.WithCancel(ctx)
	defer rtCancel()
	rt := &channelRuntime{
		botID:   botID,
		ctx:     rtCtx,
		cancel:  rtCancel,
		streams: newFeishuStreamManager(),
		state:   "online",
	}

	expiredAt := time.Now().UTC().Add(-(feishuAccessRequestTTL + time.Hour)).Format(time.RFC3339)
	freshAt := time.Now().UTC().Format(time.RFC3339)

	a.mu.Lock()
	a.feishu.enabled = true
	a.feishu.bots = []feishuBotConfig{{
		ID:      botID,
		AppID:   "cli_race",
		Enabled: true,
		Binding: channelBinding{
			ID:     "bind-race-1",
			UserID: "ou_owner",
			ChatID: "oc_dm_race",
		},
		Settings: defaultFeishuSettings(),
	}}
	a.feishu.runtimes = map[string]*channelRuntime{botID: rt}
	a.feishu.accessRequests = map[string][]feishuAccessReqRecord{
		botID: {
			{OpenID: "ou_expired", Name: "Expired", RequestedAt: expiredAt},
			{OpenID: "ou_fresh", Name: "Fresh", RequestedAt: freshAt},
		},
	}
	pending := a.pendingRequestsForBotLocked(botID)
	a.mu.Unlock()

	if len(pending) != 1 || pending[0].OpenID != "ou_fresh" {
		t.Fatalf("expected expired access request filtered out, got %+v", pending)
	}
	searchRes, err := a.SearchFeishuBotContacts(ctx, botID, "", false)
	if err != nil {
		t.Fatalf("SearchFeishuBotContacts: %v", err)
	}
	for _, c := range searchRes.Contacts {
		if c.OpenID == "ou_expired" {
			t.Fatal("expired access requester unexpectedly surfaced in SearchFeishuBotContacts")
		}
	}

	// Regression test for AB-BA deadlock: stream ticker holds s.mu while acquiring a.mu,
	// concurrently with UnbindFeishuBotDM calling cancelRuns/cancelRemoteChat.
	stream := rt.streams.getOrAttach("run-race-dm", "om_orig", feishuDeliveryMeta{
		BotID:           botID,
		RemoteChatID:    "oc_dm_race",
		ChatType:        "p2p",
		ReplyStyle:      "card",
		StreamMessageID: "om_card_race",
	})
	if stream == nil {
		t.Fatal("expected stream attached")
	}

	locked := make(chan struct{})
	release := make(chan struct{})
	tickDone := make(chan struct{})
	go func() {
		defer close(tickDone)
		stream.mu.Lock()
		close(locked)
		<-release
		// Simulate stream tick accessing App state under a.mu while holding stream.mu.
		a.mu.Lock()
		_ = a.feishu.enabled
		a.mu.Unlock()
		stream.mu.Unlock()
	}()

	<-locked
	unbindDone := make(chan error, 1)
	go func() {
		_, uerr := a.UnbindFeishuBotDM(ctx, botID)
		unbindDone <- uerr
	}()

	// Let UnbindFeishuBotDM acquire and release a.mu before releasing the stream tick.
	time.Sleep(30 * time.Millisecond)
	close(release)

	select {
	case uerr := <-unbindDone:
		if uerr != nil {
			t.Fatalf("UnbindFeishuBotDM failed: %v", uerr)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("deadlock detected between UnbindFeishuBotDM and stream tick (a.mu <-> stream.mu)")
	}
	<-tickDone
}
