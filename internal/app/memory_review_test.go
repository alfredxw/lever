package app

import (
	"database/sql"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"lever/internal/model"
	"lever/internal/store"
)

func insertTestSessionRun(t *testing.T, a *App, chat model.Chat, session model.Session, run model.Run) int64 {
	t.Helper()
	ctx := t.Context()
	if err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec("INSERT OR IGNORE INTO chats(id,agent_id,data) VALUES(?,?,?)", chat.ID, chat.AgentID, store.JSON(chat)); err != nil {
			return err
		}
		if _, err := tx.Exec("INSERT OR IGNORE INTO sessions(id,chat_id,kind,data) VALUES(?,?,?,?)", session.ID, chat.ID, session.Kind, store.JSON(session)); err != nil {
			return err
		}
		if run.CreatedAt == "" {
			run.CreatedAt = now()
		}
		if run.Attachments == nil {
			run.Attachments = []model.Attachment{}
		}
		if run.Items == nil {
			run.Items = []model.Item{}
		}
		return store.InsertRun(tx, &run, "cmd-"+run.ID, "hash-"+run.ID)
	}); err != nil {
		t.Fatal(err)
	}
	return run.Sequence
}

func TestMemoryReviewSuggestionsTombstonesAndAutoUnignore(t *testing.T) {
	a, agent := openMemoryTestApp(t)
	ctx := t.Context()

	metaPath, err := a.agentMemoryMetaPath(agent.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(metaPath); !os.IsNotExist(err) {
		t.Fatalf("expected lazy memory-meta.json, stat err=%v", err)
	}

	chat := model.Chat{ID: "c-origin", AgentID: agent.ID, Title: "Main Chat", Source: "local"}
	sess := model.Session{ID: "s-origin", ChatID: chat.ID, AgentID: agent.ID, Kind: "topic", Title: "SQLite Locking"}
	insertTestSessionRun(t, a, chat, sess, model.Run{
		ID: "r-origin-1", SessionID: sess.ID, ChatID: chat.ID, AgentID: agent.ID,
		Input: "Use t.TempDir() in Go tests", Status: "completed",
	})

	// Secret suggestion is dropped silently without creating sidecar state.
	fakeKey := "sk-" + strings.Repeat("a", 24)
	secOut, err := a.proposeAgentMemorySuggestion(ctx, agent.ID, MemorySuggestInput{
		Action: "add",
		Text:   "Use token " + fakeKey + " for staging",
	})
	if err != nil || secOut.Status != "skipped" {
		t.Fatalf("expected secret suggestion skipped, got %+v err=%v", secOut, err)
	}

	// Queue valid suggestion with origin metadata.
	q1, err := a.proposeAgentMemorySuggestion(ctx, agent.ID, MemorySuggestInput{
		Action:    "add",
		Text:      "Prefer t.TempDir() in Go tests instead of /tmp",
		Reason:    "User corrected hardcoded temp path",
		SessionID: sess.ID,
		RunID:     "r-origin-1",
	})
	if err != nil || q1.Status != "queued" || q1.ID == "" {
		t.Fatalf("expected queued suggestion, got %+v err=%v", q1, err)
	}

	// Duplicate phrasing (different punctuation/bullet/case) is skipped via LessonKey.
	dup, err := a.proposeAgentMemorySuggestion(ctx, agent.ID, MemorySuggestInput{
		Action: "add",
		Text:   "- prefer t tempdir in go tests instead of tmp!",
	})
	if err != nil || dup.Status != "skipped" {
		t.Fatalf("expected duplicate suggestion skipped, got %+v err=%v", dup, err)
	}

	mem, err := a.AgentMemory(ctx, agent.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(mem.Pending) != 1 || mem.Pending[0].ChatID != chat.ID || mem.Pending[0].SessionTitle != "SQLite Locking" {
		t.Fatalf("unexpected pending suggestion view: %+v", mem.Pending)
	}

	// Dismissing records a tombstone and blocks re-suggestion.
	mem, err = a.ResolveAgentMemorySuggestion(ctx, agent.ID, q1.ID, model.MemorySuggestionAction{Action: "dismiss"})
	if err != nil {
		t.Fatal(err)
	}
	if len(mem.Pending) != 0 || len(mem.Ignored) != 1 {
		t.Fatalf("expected tombstone after dismiss, got pending=%v ignored=%v", mem.Pending, mem.Ignored)
	}
	blocked, err := a.proposeAgentMemorySuggestion(ctx, agent.ID, MemorySuggestInput{
		Action: "add",
		Text:   "prefer t.tempdir() in go tests instead of /tmp",
	})
	if err != nil || blocked.Status != "skipped" {
		t.Fatalf("expected tombstoned suggestion skipped, got %+v err=%v", blocked, err)
	}

	// Explicit user save overrides and clears matching tombstone.
	mem, err = a.SaveAgentMemory(ctx, agent.ID, "- Prefer t.TempDir() in Go tests instead of /tmp\n")
	if err != nil {
		t.Fatal(err)
	}
	if len(mem.Ignored) != 0 {
		t.Fatalf("expected manual save to clear matching tombstone, got %+v", mem.Ignored)
	}

	// Dismissing a pure deletion suggestion must NOT add the kept rule to ignored.
	delSug, err := a.proposeAgentMemorySuggestion(ctx, agent.ID, MemorySuggestInput{
		Action:  "replace",
		OldText: "- Prefer t.TempDir() in Go tests instead of /tmp",
		Text:    "",
	})
	if err != nil || delSug.Status != "queued" {
		t.Fatalf("expected delete suggestion queued, got %+v err=%v", delSug, err)
	}
	mem, err = a.ResolveAgentMemorySuggestion(ctx, agent.ID, delSug.ID, model.MemorySuggestionAction{Action: "dismiss"})
	if err != nil {
		t.Fatal(err)
	}
	if len(mem.Ignored) != 0 {
		t.Fatalf("dismissing deletion should not tombstone kept entry, got %+v", mem.Ignored)
	}

	// Accept suggestion with edited text and remove ignored entry manually.
	q2, err := a.proposeAgentMemorySuggestion(ctx, agent.ID, MemorySuggestInput{
		Action: "add",
		Text:   "Avoid mocking SQLite in integration tests",
	})
	if err != nil || q2.Status != "queued" {
		t.Fatal(err)
	}
	edited := "Use real SQLite instead of mocks in backend tests"
	mem, err = a.ResolveAgentMemorySuggestion(ctx, agent.ID, q2.ID, model.MemorySuggestionAction{
		Action: "accept",
		Text:   &edited,
	})
	if err != nil || !strings.Contains(mem.Content, "- "+edited) || len(mem.Pending) != 0 {
		t.Fatalf("unexpected memory after edited accept: %+v err=%v", mem, err)
	}

	// Queue & dismiss another, then unblock via RemoveAgentMemoryIgnored -> sidecar removed when empty.
	q3, _ := a.proposeAgentMemorySuggestion(ctx, agent.ID, MemorySuggestInput{Action: "add", Text: "Run full E2E on every typo fix"})
	_, err = a.ResolveAgentMemorySuggestion(ctx, agent.ID, q3.ID, model.MemorySuggestionAction{Action: "dismiss"})
	if err != nil {
		t.Fatal(err)
	}
	mem, err = a.RemoveAgentMemoryIgnored(ctx, agent.ID, "Run full E2E on every typo fix")
	if err != nil || len(mem.Ignored) != 0 {
		t.Fatalf("expected ignored cleared, got %+v err=%v", mem.Ignored, err)
	}
	if _, err := os.Stat(metaPath); !os.IsNotExist(err) {
		t.Fatalf("expected empty memory-meta.json deleted, stat err=%v", err)
	}
}

func TestMemoryReviewCLIModesAndAutoUndo(t *testing.T) {
	a, agent := openMemoryTestApp(t)
	ctx := t.Context()

	if _, err := a.SaveAgentMemory(ctx, agent.ID, "- Existing rule\n"); err != nil {
		t.Fatal(err)
	}
	// Seed one ignored rule.
	sug, _ := a.proposeAgentMemorySuggestion(ctx, agent.ID, MemorySuggestInput{Action: "add", Text: "Always reply in French"})
	if _, err := a.ResolveAgentMemorySuggestion(ctx, agent.ID, sug.ID, model.MemorySuggestionAction{Action: "dismiss"}); err != nil {
		t.Fatal(err)
	}

	autoChat := model.Chat{ID: "c-auto", AgentID: agent.ID, Title: "Weekly Review", Source: "automation"}
	autoSess := model.Session{ID: "s-auto", ChatID: autoChat.ID, AgentID: agent.ID, Kind: "topic"}
	insertTestSessionRun(t, a, autoChat, autoSess, model.Run{
		ID: "r-seed", SessionID: autoSess.ID, ChatID: autoChat.ID, AgentID: agent.ID,
		Input: "seed", Status: "completed", AutomationID: "auto-1",
	})

	registerOwner := func(owner *execution) (string, func()) {
		a.mu.Lock()
		a.active[owner.run.ID] = owner
		a.mu.Unlock()
		return "Bearer " + owner.contextToken, func() {
			a.mu.Lock()
			delete(a.active, owner.run.ID)
			a.mu.Unlock()
		}
	}

	// 1. Review mode in read_only workspace: memory write blocked, memory suggest allowed, memory read includes ignored.
	reviewOwner := &execution{
		app: a, ctx: ctx, contextToken: "tok-review", profile: agent.Profile, session: autoSess,
		run: model.Run{
			ID: "r-review", ChatID: autoChat.ID, SessionID: autoSess.ID, AgentID: agent.ID,
			AutomationID: "auto-1", MemoryReview: "review",
			Selection: model.Selection{Permission: "read_only"},
		},
	}
	reviewAuth, closeReview := registerOwner(reviewOwner)
	defer closeReview()

	readOut, err := a.MemoryReadCLI(ctx, reviewAuth, "", "", "")
	if err != nil {
		t.Fatalf("MemoryReadCLI failed: %v", err)
	}
	rawRead, _ := json.Marshal(readOut)
	if !strings.Contains(string(rawRead), "Always reply in French") {
		t.Fatalf("expected ignored tombstones in review MemoryReadCLI: %s", rawRead)
	}

	if _, err := a.MemoryWriteCLI(ctx, reviewAuth, MemoryWriteInput{Action: "append", Text: "Should fail in review mode"}); err == nil {
		t.Fatal("expected MemoryWriteCLI rejected in review mode")
	}

	if _, err := a.MemorySuggestCLI(ctx, reviewAuth, MemorySuggestInput{Action: "add", Text: "Use pnpm instead of npm"}); err != nil {
		t.Fatalf("expected MemorySuggestCLI allowed in read_only review mode: %v", err)
	}

	// 2. Auto mode in read_only workspace: memory write allowed, blocks tombstones & secrets, tracks cumulative snapshot.
	autoOwner := &execution{
		app: a, ctx: ctx, contextToken: "tok-auto", profile: agent.Profile, session: autoSess,
		run: model.Run{
			ID: "r-auto-write", ChatID: autoChat.ID, SessionID: autoSess.ID, AgentID: agent.ID,
			AutomationID: "auto-1", MemoryReview: "auto",
			Selection: model.Selection{Permission: "read_only"},
		},
	}
	autoAuth, closeAuto := registerOwner(autoOwner)
	defer closeAuto()

	if _, err := a.MemoryWriteCLI(ctx, autoAuth, MemoryWriteInput{Action: "append", Text: "always reply in french!"}); err == nil {
		t.Fatal("expected auto MemoryWriteCLI to reject tombstoned line")
	}
	if _, err := a.MemoryWriteCLI(ctx, autoAuth, MemoryWriteInput{Action: "append", Text: "Bearer " + strings.Repeat("b", 24)}); err == nil {
		t.Fatal("expected auto MemoryWriteCLI to reject secret")
	}
	if _, err := a.MemorySuggestCLI(ctx, autoAuth, MemorySuggestInput{Action: "add", Text: "Not allowed in auto mode"}); err == nil {
		t.Fatal("expected MemorySuggestCLI rejected in auto mode")
	}

	for _, line := range []string{"Run go test -race before finishing", "Keep UI monochrome with neutral grays"} {
		if _, err := a.MemoryWriteCLI(ctx, autoAuth, MemoryWriteInput{Action: "append", Text: line}); err != nil {
			t.Fatalf("auto MemoryWriteCLI failed for %q: %v", line, err)
		}
	}

	mem, err := a.AgentMemory(ctx, agent.ID)
	if err != nil || mem.LastAutoUpdate == nil {
		t.Fatalf("expected LastAutoUpdate snapshot, got %+v err=%v", mem, err)
	}
	if mem.LastAutoUpdate.PreviousContent != "- Existing rule\n" || len(mem.LastAutoUpdate.AddedLines) != 2 {
		t.Fatalf("expected cumulative baseline from start of run, got %+v", mem.LastAutoUpdate)
	}

	// Remove one added line with ignore=true -> removes from MEMORY.md and adds tombstone.
	mem, err = a.ActOnAgentMemoryAutoUpdate(ctx, agent.ID, model.MemoryAutoUpdateAction{
		Action: "remove_line",
		Line:   "Keep UI monochrome with neutral grays",
		Ignore: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(mem.Content, "monochrome") || len(mem.Ignored) != 2 {
		t.Fatalf("expected line removed and ignored, content=%q ignored=%v", mem.Content, mem.Ignored)
	}

	// Undo restores the original pre-run snapshot.
	mem, err = a.ActOnAgentMemoryAutoUpdate(ctx, agent.ID, model.MemoryAutoUpdateAction{Action: "undo"})
	if err != nil {
		t.Fatal(err)
	}
	if mem.Content != "- Existing rule\n" || mem.LastAutoUpdate != nil {
		t.Fatalf("expected full undo to baseline, got content=%q lastAuto=%+v", mem.Content, mem.LastAutoUpdate)
	}
}

func TestMemoryReviewUtterancesCrossChatReadAndEmptySkip(t *testing.T) {
	a, agent := openMemoryTestApp(t)
	ctx := t.Context()

	// Create a second agent to verify strict cross-agent isolation.
	otherAgent, err := a.SaveAgent(ctx, model.Agent{
		Name:    "Other Agent",
		Profile: agent.Profile,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Empty-period scheduled memory review automation skips silently without launching a run.
	plan, err := a.SaveAutomation(ctx, "", model.AutomationInput{
		Name:         "Weekly memory review",
		Prompt:       "Review recent conversations.",
		Trigger:      model.AutomationTrigger{Kind: "schedule", Schedule: &model.AutomationSchedule{Time: "09:00", Weekdays: []int{1}, Timezone: "UTC"}},
		Destination:  model.AutomationDestination{Mode: "topic", AgentID: agent.ID},
		NotifyPolicy: "actionable",
		DeliveryMode: "propose",
		MemoryReview: "review",
	})
	if err != nil {
		t.Fatal(err)
	}
	dueAt := time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)
	if err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec("UPDATE automations SET next_at=? WHERE id=?", dueAt.Unix(), plan.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := a.dispatchDueAutomations(ctx, dueAt.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	var runCount int
	if err := a.Store.ReadDB().QueryRowContext(ctx, "SELECT COUNT(*) FROM automation_runs WHERE automation_id=?", plan.ID).Scan(&runCount); err != nil {
		t.Fatal(err)
	}
	if runCount != 0 {
		t.Fatalf("expected 0 automation_runs when there are no new user utterances, got %d", runCount)
	}
	updatedPlan, err := a.Automation(ctx, plan.ID)
	if err != nil || updatedPlan.NextAt <= dueAt.Unix() {
		t.Fatalf("expected next_at advanced after silent skip, got %+v err=%v", updatedPlan, err)
	}

	// Populate private chat, external channel chat, automation chat, slash command, and other agent's chat.
	privChat := model.Chat{ID: "c-priv", AgentID: agent.ID, Title: "Backend Work", Source: "local"}
	privSess := model.Session{ID: "s-priv", ChatID: privChat.ID, AgentID: agent.ID, Kind: "topic", Title: "Fix API"}
	insertTestSessionRun(t, a, privChat, privSess, model.Run{
		ID: "r-slash", SessionID: privSess.ID, ChatID: privChat.ID, AgentID: agent.ID,
		Input: "/remember already saved", Status: "completed",
	})
	insertTestSessionRun(t, a, privChat, privSess, model.Run{
		ID: "r-normal", SessionID: privSess.ID, ChatID: privChat.ID, AgentID: agent.ID,
		Input: "Please update the handler", Status: "completed",
		Items: []model.Item{{ID: "i-1", Kind: "text", Status: "completed", Text: "I used a mock database."}},
	})
	insertTestSessionRun(t, a, privChat, privSess, model.Run{
		ID: "r-steer", SessionID: privSess.ID, ChatID: privChat.ID, AgentID: agent.ID,
		Input: "No, never mock SQLite here", Status: "steered", Delivery: "steer",
	})
	// Personal channel topic under the user's chat must be included (owner-triggered).
	personalSess := model.Session{
		ID: "s-personal", ChatID: privChat.ID, AgentID: agent.ID, Kind: "topic", Source: "channel",
		Title:   "Work Group · /ai",
		Channel: &model.ChannelOrigin{Channel: "lever.larkx", ChatID: "grp-1", Kind: "group", Command: "/ai"},
	}
	personalSeq := insertTestSessionRun(t, a, privChat, personalSess, model.Run{
		ID: "r-personal", SessionID: personalSess.ID, ChatID: privChat.ID, AgentID: agent.ID,
		Input: "Remember not to wrap @mentions in backticks", Status: "completed",
	})
	// External bot channel chat must be excluded.
	extChat := model.Chat{ID: "c-ext", AgentID: agent.ID, Title: "Feishu Group", Channel: "feishu"}
	extSess := model.Session{ID: "s-ext", ChatID: extChat.ID, AgentID: agent.ID, Kind: "main", Channel: &model.ChannelOrigin{Channel: "feishu"}}
	insertTestSessionRun(t, a, extChat, extSess, model.Run{
		ID: "r-ext", SessionID: extSess.ID, ChatID: extChat.ID, AgentID: agent.ID,
		Input: "External channel secret message", Status: "completed",
	})
	// Other agent's chat must be excluded.
	otherChat := model.Chat{ID: "c-other", AgentID: otherAgent.ID, Title: "Other", Source: "local"}
	otherSess := model.Session{ID: "s-other", ChatID: otherChat.ID, AgentID: otherAgent.ID, Kind: "main"}
	insertTestSessionRun(t, a, otherChat, otherSess, model.Run{
		ID: "r-other", SessionID: otherSess.ID, ChatID: otherChat.ID, AgentID: otherAgent.ID,
		Input: "Other agent private message", Status: "completed",
	})

	// List utterances returns private + personal-channel non-slash runs of agent with steered tag.
	hasNew, err := a.agentHasNewMemoryReviewUtterances(ctx, agent.ID)
	if err != nil || !hasNew {
		t.Fatalf("expected hasNew=true, got %v err=%v", hasNew, err)
	}
	out, err := a.listAgentMemoryReviewUtterances(ctx, a.Store.ReadDB(), agent.ID, "", 0, personalSeq, 50)
	if err != nil {
		t.Fatal(err)
	}
	if out.TotalReturned != 3 || len(out.Sessions) != 2 || out.Sessions[0].SessionID != privSess.ID || out.Sessions[1].SessionID != personalSess.ID {
		t.Fatalf("unexpected utterances digest: %+v", out)
	}
	if len(out.Sessions[0].Messages[1].Tags) != 1 || out.Sessions[0].Messages[1].Tags[0] != "steered" {
		t.Fatalf("expected steered tag on second message, got %+v", out.Sessions[0].Messages[1])
	}

	// Cross-chat read_chat_context: denied on normal run, allowed for same-agent private session on memoryReview run (including steered run!).
	callerChat := model.Chat{ID: "c-dream", AgentID: agent.ID, Title: "Dream", Source: "automation"}
	callerSess := model.Session{ID: "s-dream", ChatID: callerChat.ID, AgentID: agent.ID, Kind: "topic"}
	insertTestSessionRun(t, a, callerChat, callerSess, model.Run{
		ID: "r-dream-caller", SessionID: callerSess.ID, ChatID: callerChat.ID, AgentID: agent.ID,
		Input: "review", Status: "running", AutomationID: plan.ID,
	})

	normalCaller := model.Run{ID: "r-dream-caller", ChatID: callerChat.ID, SessionID: callerSess.ID, AgentID: agent.ID}
	if _, err := a.readChatContext(ctx, normalCaller, "", readContextInput{Target: privSess.ID}); err == nil {
		t.Fatal("expected cross-chat read denied for normal run")
	}

	reviewCaller := normalCaller
	reviewCaller.MemoryReview = "review"
	res, err := a.readChatContext(ctx, reviewCaller, "", readContextInput{Target: privSess.ID, Anchor: &ContextAnchor{RunID: "r-steer"}})
	if err != nil {
		t.Fatalf("expected cross-chat read allowed in memoryReview run: %v", err)
	}
	rawCtx, _ := json.Marshal(res)
	if !strings.Contains(string(rawCtx), "never mock SQLite") || !strings.Contains(string(rawCtx), "mock database") {
		t.Fatalf("expected both steered message and prior assistant reply, got %s", rawCtx)
	}
	if _, err := a.readChatContext(ctx, reviewCaller, "", readContextInput{Target: personalSess.ID}); err != nil {
		t.Fatalf("expected personal channel session allowed in memoryReview run: %v", err)
	}
	if _, err := a.readChatContext(ctx, reviewCaller, "", readContextInput{Target: extSess.ID}); err == nil {
		t.Fatal("expected external isolated session denied even during memoryReview")
	}
	if _, err := a.readChatContext(ctx, reviewCaller, "", readContextInput{Target: otherSess.ID}); err == nil {
		t.Fatal("expected other agent session denied even during memoryReview")
	}

	// Watermark advances only on completed status.
	reviewCaller.MemoryReviewCeiling = personalSeq
	reviewCaller.Status = "failed"
	if err := a.completeMemoryReviewRun(ctx, reviewCaller); err != nil {
		t.Fatal(err)
	}
	if seq, _ := a.agentMemoryLastDreamedSeq(agent.ID); seq != 0 {
		t.Fatalf("failed run should not advance watermark, got %d", seq)
	}
	reviewCaller.Status = "completed"
	if err := a.completeMemoryReviewRun(ctx, reviewCaller); err != nil {
		t.Fatal(err)
	}
	if seq, _ := a.agentMemoryLastDreamedSeq(agent.ID); seq != personalSeq {
		t.Fatalf("expected watermark=%d after completion, got %d", personalSeq, seq)
	}
	hasNew, err = a.agentHasNewMemoryReviewUtterances(ctx, agent.ID)
	if err != nil || hasNew {
		t.Fatalf("expected no new utterances after watermark advance, got %v err=%v", hasNew, err)
	}
}
