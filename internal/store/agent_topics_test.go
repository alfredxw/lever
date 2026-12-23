package store

import (
	"context"
	"database/sql"
	"fmt"
	"testing"

	"lever/internal/model"
)

func TestAgentTopicsPagePaginatesWithFollowUpRunsPreviewsAndDelegations(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	ctx := context.Background()

	if err := s.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT INTO agents(id,data) VALUES ('agent-1','{"id":"agent-1","name":"Alpha"}'),('agent-2','{"id":"agent-2","name":"Beta"}')`); err != nil {
			return err
		}
		seq := int64(10)
		// Create 6 chats on agent-1, each with a main session and a topic session,
		// plus a delegated child chat on agent-2 for chat-0 and chat-3.
		for c := 0; c < 6; c++ {
			chatID := fmt.Sprintf("chat-%d", c)
			chat := model.Chat{ID: chatID, AgentID: "agent-1", Title: fmt.Sprintf("Chat %d", c)}
			if _, err := tx.Exec(`INSERT INTO chats(id,agent_id,data) VALUES (?,?,?)`, chatID, "agent-1", JSON(chat)); err != nil {
				return err
			}
			for _, kind := range []string{"main", "topic"} {
				sid := fmt.Sprintf("%s-%s", chatID, kind)
				sess := model.Session{ID: sid, ChatID: chatID, AgentID: "agent-1", Kind: kind}
				if kind == "topic" {
					sess.Title = fmt.Sprintf("Topic %d", c)
				}
				if _, err := tx.Exec(`INSERT INTO sessions(id,chat_id,kind,data) VALUES (?,?,?,?)`, sid, chatID, kind, JSON(sess)); err != nil {
					return err
				}
				// Leading cancelled run must NOT be picked as root.
				cancelled := model.Run{
					ID:        sid + "-cancelled",
					AgentID:   "agent-1",
					ChatID:    chatID,
					SessionID: sid,
					Sequence:  seq,
					Status:    "cancelled",
					Input:     "cancelled attempt",
				}
				seq += 2
				if _, err := tx.Exec(`INSERT INTO runs(id,session_id,chat_id,agent_id,command_id,input_hash,status,data) VALUES (?,?,?,?,?,?,?,?)`,
					cancelled.ID, sid, chatID, "agent-1", cancelled.ID, cancelled.ID, cancelled.Status, JSON(cancelled)); err != nil {
					return err
				}
				// 8 valid runs per session (1 root + 7 replies).
				for turn := 0; turn < 8; turn++ {
					run := model.Run{
						ID:        fmt.Sprintf("%s-run-%d", sid, turn),
						AgentID:   "agent-1",
						ChatID:    chatID,
						SessionID: sid,
						Sequence:  seq,
						Status:    "completed",
						Input:     fmt.Sprintf("Prompt %s #%d", sid, turn),
						Items: []model.Item{
							{ID: "txt", Kind: "text", Text: fmt.Sprintf("Reply %s #%d", sid, turn), Status: "completed"},
						},
					}
					seq += 2
					if _, err := tx.Exec(`INSERT INTO runs(id,session_id,chat_id,agent_id,command_id,input_hash,status,data) VALUES (?,?,?,?,?,?,?,?)`,
						run.ID, sid, chatID, "agent-1", run.ID, run.ID, run.Status, JSON(run)); err != nil {
						return err
					}
				}
			}
			// Add outgoing delegation on chat-0 and chat-3 to verify batched multi-chat delegations.
			if c == 0 || c == 3 {
				parentRunID := fmt.Sprintf("%s-main-run-0", chatID)
				childChatID := fmt.Sprintf("child-chat-%d", c)
				childSessID := fmt.Sprintf("child-sess-%d", c)
				childRunID := fmt.Sprintf("child-run-%d", c)
				delID := fmt.Sprintf("del-%d", c)
				childChat := model.Chat{ID: childChatID, AgentID: "agent-2", Title: fmt.Sprintf("Child %d", c)}
				childSess := model.Session{ID: childSessID, ChatID: childChatID, AgentID: "agent-2", Kind: "main", Title: fmt.Sprintf("Child %d", c)}
				childRun := model.Run{
					ID: childRunID, AgentID: "agent-2", ChatID: childChatID, SessionID: childSessID,
					Sequence: seq, Status: "completed", Input: "delegated",
					Items: []model.Item{{ID: "t", Kind: "text", Text: "delegated result", Status: "completed"}},
				}
				seq += 2
				if _, err := tx.Exec(`INSERT INTO chats(id,agent_id,data) VALUES (?,?,?)`, childChatID, "agent-2", JSON(childChat)); err != nil {
					return err
				}
				if _, err := tx.Exec(`INSERT INTO sessions(id,chat_id,kind,data) VALUES (?,?,?,?)`, childSessID, childChatID, "main", JSON(childSess)); err != nil {
					return err
				}
				if _, err := tx.Exec(`INSERT INTO runs(id,session_id,chat_id,agent_id,command_id,input_hash,status,data) VALUES (?,?,?,?,?,?,?,?)`,
					childRun.ID, childSessID, childChatID, "agent-2", childRun.ID, childRun.ID, childRun.Status, JSON(childRun)); err != nil {
					return err
				}
				if _, err := tx.Exec(`INSERT INTO delegations(id,parent_run_id,request_key,input_hash,data) VALUES (?,?,?,?,?)`,
					delID, parentRunID, "req-"+delID, "hash", `{"workspace":"agent"}`); err != nil {
					return err
				}
				if _, err := tx.Exec(`INSERT INTO delegation_runs(id,delegation_id,parent_session_id,parent_run_id,child_run_id,request_key,input_hash,turn,created_at) VALUES (?,?,?,?,?,?,?,?,?)`,
					"dr-"+delID, delID, chatID+"-main", parentRunID, childRunID, "req-"+delID, "hash", 1, "2026-12-15T00:00:00Z"); err != nil {
					return err
				}
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	opts := PageOptions{IncludeMain: true, IncludeTopicPreviews: true, LazyToolOutputs: true, LazySteps: true}
	page1, err := s.AgentTopicsPageWithOptions(ctx, "agent-1", 0, 5, opts)
	if err != nil {
		t.Fatal(err)
	}
	if len(page1.Entries) != 5 || !page1.HasMore {
		t.Fatalf("page1 entries=%d hasMore=%v, want 5 true", len(page1.Entries), page1.HasMore)
	}
	for _, entry := range page1.Entries {
		wantRoot := entry.SessionID + "-run-0"
		if entry.RunID != wantRoot {
			t.Fatalf("entry %s picked root %s, want %s (must skip cancelled)", entry.SessionID, entry.RunID, wantRoot)
		}
		if entry.ReplyCount != 7 {
			t.Fatalf("entry %s replyCount=%d, want 7", entry.SessionID, entry.ReplyCount)
		}
		previews := page1.TopicPreviews[entry.SessionID]
		if len(previews) != 5 {
			t.Fatalf("entry %s preview len=%d, want 5", entry.SessionID, len(previews))
		}
		if previews[0].ID != entry.SessionID+"-run-7" || previews[4].ID != entry.SessionID+"-run-3" {
			t.Fatalf("entry %s unexpected preview bounds: first=%s last=%s", entry.SessionID, previews[0].ID, previews[4].ID)
		}
	}

	// Page through remaining entries and verify total == 12 (6 main + 6 topic) with delegations intact.
	allEntries := append([]model.TimelineEntry(nil), page1.Entries...)
	before := page1.Entries[0].Sequence
	for page1.HasMore {
		next, err := s.AgentTopicsPageWithOptions(ctx, "agent-1", before, 5, opts)
		if err != nil {
			t.Fatal(err)
		}
		allEntries = append(next.Entries, allEntries...)
		page1.HasMore = next.HasMore
		if len(next.Entries) > 0 {
			before = next.Entries[0].Sequence
		}
	}
	if len(allEntries) != 12 {
		t.Fatalf("total paginated entries=%d, want 12", len(allEntries))
	}

	// Single page fetching all 12 entries must include batched delegations from both chat-0 and chat-3.
	full, err := s.AgentTopicsPageWithOptions(ctx, "agent-1", 0, 20, opts)
	if err != nil {
		t.Fatal(err)
	}
	if full.Delegations == nil || len(full.Delegations.Outgoing["chat-0-main-run-0"]) != 1 || len(full.Delegations.Outgoing["chat-3-main-run-0"]) != 1 {
		t.Fatalf("missing batched delegations across chats: %+v", full.Delegations)
	}
}

func BenchmarkAgentTopicsPageWithHeavyHistory(b *testing.B) {
	s, err := Open(b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { s.Close() })
	ctx := context.Background()

	if err := s.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT INTO agents(id,data) VALUES ('agent-1','{"id":"agent-1","name":"Alpha"}')`); err != nil {
			return err
		}
		seq := int64(1)
		for c := 0; c < 25; c++ {
			chatID := fmt.Sprintf("chat-%d", c)
			chat := model.Chat{ID: chatID, AgentID: "agent-1", Title: fmt.Sprintf("Chat %d", c)}
			if _, err := tx.Exec(`INSERT INTO chats(id,agent_id,data) VALUES (?,?,?)`, chatID, "agent-1", JSON(chat)); err != nil {
				return err
			}
			for tIdx := 0; tIdx < 3; tIdx++ {
				kind := "topic"
				if tIdx == 0 {
					kind = "main"
				}
				sid := fmt.Sprintf("%s-s-%d", chatID, tIdx)
				sess := model.Session{ID: sid, ChatID: chatID, AgentID: "agent-1", Kind: kind, Title: sid}
				if _, err := tx.Exec(`INSERT INTO sessions(id,chat_id,kind,data) VALUES (?,?,?,?)`, sid, chatID, kind, JSON(sess)); err != nil {
					return err
				}
				for r := 0; r < 40; r++ {
					run := model.Run{
						ID:        fmt.Sprintf("%s-r-%d", sid, r),
						AgentID:   "agent-1",
						ChatID:    chatID,
						SessionID: sid,
						Sequence:  seq,
						Status:    "completed",
						Input:     "benchmark prompt",
						Items:     []model.Item{{ID: "i1", Kind: "text", Text: "benchmark reply text", Status: "completed"}},
					}
					seq++
					if _, err := tx.Exec(`INSERT INTO runs(id,session_id,chat_id,agent_id,command_id,input_hash,status,data) VALUES (?,?,?,?,?,?,?,?)`,
						run.ID, sid, chatID, "agent-1", run.ID, run.ID, run.Status, JSON(run)); err != nil {
						return err
					}
				}
			}
		}
		return nil
	}); err != nil {
		b.Fatal(err)
	}

	opts := PageOptions{IncludeMain: true, IncludeTopicPreviews: true, LazyToolOutputs: true, LazySteps: true}
	b.ResetTimer()
	for b.Loop() {
		page, err := s.AgentTopicsPageWithOptions(ctx, "agent-1", 0, 12, opts)
		if err != nil || len(page.Entries) != 12 {
			b.Fatalf("page err=%v len=%d", err, len(page.Entries))
		}
	}
}

func TestAgentTopicsPageEnforcesPeerChatsVisibility(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	ctx := context.Background()

	scopeA := model.SharedScope{HubID: "hub-a", SpaceID: "space-a"}
	scopeB := model.SharedScope{HubID: "hub-b", SpaceID: "space-b"}

	if err := s.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT INTO agents(id,data) VALUES ('agent-1','{"id":"agent-1","name":"Alpha"}')`); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO remote_memberships(hub,space,origin,credential,epoch,lan,policy,expose_all) VALUES ('hub-a','space-a','','{}','',1,1,1)`); err != nil {
			return err
		}
		chats := []model.Chat{
			{ID: "chat-public", AgentID: "agent-1", Title: "Public"},
			{ID: "chat-scope-a", AgentID: "agent-1", Title: "Scope A", SharedScope: &scopeA},
			{ID: "chat-local", AgentID: "agent-1", Title: "Secret Local", LocalOnly: true},
			{ID: "chat-scope-b", AgentID: "agent-1", Title: "Foreign Scope B", SharedScope: &scopeB},
		}
		seq := int64(10)
		for _, ch := range chats {
			if _, err := tx.Exec(`INSERT INTO chats(id,agent_id,data) VALUES (?,?,?)`, ch.ID, ch.AgentID, JSON(ch)); err != nil {
				return err
			}
			sid := ch.ID + "-topic"
			sess := model.Session{ID: sid, ChatID: ch.ID, AgentID: ch.AgentID, Kind: "topic", Title: ch.Title}
			if _, err := tx.Exec(`INSERT INTO sessions(id,chat_id,kind,data) VALUES (?,?,?,?)`, sid, ch.ID, "topic", JSON(sess)); err != nil {
				return err
			}
			for turn := 0; turn < 2; turn++ {
				run := model.Run{
					ID:        fmt.Sprintf("%s-run-%d", ch.ID, turn),
					AgentID:   ch.AgentID,
					ChatID:    ch.ID,
					SessionID: sid,
					Sequence:  seq,
					Status:    "completed",
					Input:     "prompt " + ch.ID,
				}
				seq += 2
				if _, err := tx.Exec(`INSERT INTO runs(id,session_id,chat_id,agent_id,command_id,input_hash,status,data) VALUES (?,?,?,?,?,?,?,?)`,
					run.ID, sid, ch.ID, ch.AgentID, run.ID, run.ID, run.Status, JSON(run)); err != nil {
					return err
				}
			}
			req := model.Request{
				ID:        "req-" + ch.ID,
				RunID:     ch.ID + "-run-0",
				ChatID:    ch.ID,
				SessionID: sid,
				Status:    "pending",
			}
			if _, err := tx.Exec(`INSERT INTO requests(id,run_id,chat_id,status,data) VALUES (?,?,?,?,?)`,
				req.ID, req.RunID, ch.ID, req.Status, JSON(req)); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// Local caller (PeerScope == nil) sees all 4 chats & 4 pending requests.
	localPage, err := s.AgentTopicsPageWithOptions(ctx, "agent-1", 0, 20, PageOptions{
		IncludeMain:          true,
		IncludeTopicPreviews: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(localPage.Entries) != 4 || len(localPage.Requests) != 4 {
		t.Fatalf("local page entries=%d requests=%d, want 4/4", len(localPage.Entries), len(localPage.Requests))
	}

	// Peer caller in scopeA must ONLY see chat-public and chat-scope-a.
	peerPage, err := s.AgentTopicsPageWithOptions(ctx, "agent-1", 0, 20, PageOptions{
		IncludeMain:          true,
		IncludeTopicPreviews: true,
		ThroughID:            "chat-local-topic",
		PeerScope:            &scopeA,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(peerPage.Entries) != 2 || len(peerPage.Chats) != 2 || len(peerPage.Requests) != 2 {
		t.Fatalf("peer page entries=%d chats=%d requests=%d, want 2/2/2",
			len(peerPage.Entries), len(peerPage.Chats), len(peerPage.Requests))
	}
	for _, ch := range peerPage.Chats {
		if ch.ID == "chat-local" || ch.ID == "chat-scope-b" {
			t.Fatalf("leaked restricted chat %q to peer scopeA", ch.ID)
		}
	}
	for _, req := range peerPage.Requests {
		if req.ChatID == "chat-local" || req.ChatID == "chat-scope-b" {
			t.Fatalf("leaked restricted pending request %q (chat %q) to peer scopeA", req.ID, req.ChatID)
		}
	}
	for sid := range peerPage.TopicPreviews {
		if sid == "chat-local-topic" || sid == "chat-scope-b-topic" {
			t.Fatalf("leaked restricted topic preview %q to peer scopeA", sid)
		}
	}
}

func TestAgentTopicsPeerScopeWithThroughAndAfter(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	ctx := context.Background()

	scopeA := model.SharedScope{HubID: "hub-a", SpaceID: "space-a"}
	if err := s.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT INTO agents(id,data) VALUES ('agent-1','{"id":"agent-1","name":"Alpha"}')`); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO remote_memberships(hub,space,origin,credential,epoch,lan,policy,expose_all)
			VALUES ('hub-a','space-a','','{"role":"workstation"}','ep-1',1,1,1)`); err != nil {
			return err
		}
		seq := int64(10)
		// Insert 6 visible chats and 2 interleaved localOnly chats so PeerScope
		// exercises ?5/?6 SQL binding in readHistoryWindow's EXISTS check.
		for i := 0; i < 8; i++ {
			chatID := fmt.Sprintf("chat-%d", i)
			ch := model.Chat{ID: chatID, AgentID: "agent-1", Title: chatID, LocalOnly: i == 2 || i == 5}
			if _, err := tx.Exec(`INSERT INTO chats(id,agent_id,data) VALUES (?,?,?)`, ch.ID, ch.AgentID, JSON(ch)); err != nil {
				return err
			}
			sid := chatID + "-topic"
			sess := model.Session{ID: sid, ChatID: chatID, AgentID: "agent-1", Kind: "topic", Title: sid}
			if _, err := tx.Exec(`INSERT INTO sessions(id,chat_id,kind,data) VALUES (?,?,?,?)`, sid, chatID, "topic", JSON(sess)); err != nil {
				return err
			}
			run := model.Run{
				ID:        chatID + "-run-0",
				AgentID:   "agent-1",
				ChatID:    chatID,
				SessionID: sid,
				Sequence:  seq,
				Status:    "completed",
				Input:     "prompt " + chatID,
			}
			seq += 2
			if _, err := tx.Exec(`INSERT INTO runs(id,session_id,chat_id,agent_id,command_id,input_hash,status,data) VALUES (?,?,?,?,?,?,?,?)`,
				run.ID, sid, chatID, "agent-1", run.ID, run.ID, run.Status, JSON(run)); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// 1. Reveal an older visible topic with ThroughID + small limit so
	// readHistoryWindow enters the EXISTS(positions) branch with PeerScope extraArgs.
	throughPage, err := s.AgentTopicsPageWithOptions(ctx, "agent-1", 0, 2, PageOptions{
		IncludeMain: true,
		ThroughID:   "chat-1-topic",
		PeerScope:   &scopeA,
	})
	if err != nil {
		t.Fatalf("AgentTopicsPageWithOptions(PeerScope + ThroughID): %v", err)
	}
	if len(throughPage.Entries) != 2 {
		t.Fatalf("expected 2 entries around chat-1-topic, got %d: %+v", len(throughPage.Entries), throughPage.Entries)
	}
	if throughPage.NextAfter == 0 {
		t.Fatalf("expected non-zero NextAfter when newer visible topics exist, got %+v", throughPage)
	}
	for _, ch := range throughPage.Chats {
		if ch.LocalOnly {
			t.Fatalf("leaked localOnly chat %q in ThroughID page", ch.ID)
		}
	}

	// 2. Forward pagination using After + PeerScope (also enters EXISTS branch).
	fwdPage, err := s.AgentTopicsPageWithOptions(ctx, "agent-1", 0, 2, PageOptions{
		IncludeMain: true,
		After:       throughPage.NextAfter,
		PeerScope:   &scopeA,
	})
	if err != nil {
		t.Fatalf("AgentTopicsPageWithOptions(PeerScope + After): %v", err)
	}
	if len(fwdPage.Entries) != 2 || !fwdPage.HasMore {
		t.Fatalf("expected 2 forward entries with HasMore=true, got entries=%d hasMore=%v", len(fwdPage.Entries), fwdPage.HasMore)
	}
	for _, ch := range fwdPage.Chats {
		if ch.LocalOnly {
			t.Fatalf("leaked localOnly chat %q in After page", ch.ID)
		}
	}
}
