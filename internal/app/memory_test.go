package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"

	"lever/internal/model"
	"lever/internal/store"
)

func openMemoryTestApp(t *testing.T) (*App, model.Agent) {
	t.Helper()
	dir := t.TempDir()
	workspaceDir := filepath.Join(dir, "repo")
	if err := os.MkdirAll(workspaceDir, 0700); err != nil {
		t.Fatal(err)
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("LEVER_CLAUDE_PATH", executable)
	t.Setenv("LEVER_CODEX_PATH", filepath.Join(dir, "missing-codex"))

	a, err := Open(filepath.Join(dir, "data"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := a.Close(); err != nil {
			t.Error(err)
		}
	})
	ctx := t.Context()
	if err := a.InitStarterAgent(); err != nil {
		t.Fatal(err)
	}
	prov, err := a.UseLocalProvider(ctx, "lever.claude", "claude")
	if err != nil {
		t.Fatalf("UseLocalProvider: %v", err)
	}
	agent, err := a.SaveAgent(ctx, model.Agent{
		Name: "Memory Tester",
		Profile: model.Profile{
			Provider: prov.ID,
			Scope: model.Scope{
				PrimaryRootID: "r1",
				Roots:         []model.Root{{ID: "r1", Path: workspaceDir}},
			},
		},
	})
	if err != nil {
		t.Fatalf("SaveAgent: %v", err)
	}
	return a, agent
}

func TestAgentMemoryLifecycleAndValidation(t *testing.T) {
	a, agent := openMemoryTestApp(t)
	ctx := t.Context()

	mem, err := a.AgentMemory(ctx, agent.ID)
	if err != nil {
		t.Fatal(err)
	}
	if mem.Content != "" || mem.Bytes != 0 || mem.MaxBytes != model.MaxAgentMemoryBytes {
		t.Fatalf("expected empty lazy memory, got %+v", mem)
	}
	if _, err := os.Stat(mem.Path); !os.IsNotExist(err) {
		t.Fatalf("expected lazy file creation, stat err=%v", err)
	}
	if got := formatMemoryContext(""); got != "" {
		t.Fatalf("expected empty file to produce 0 injection, got %q", got)
	}

	saved, err := a.SaveAgentMemory(ctx, agent.ID, "## Preferences\n- concise\n")
	if err != nil {
		t.Fatal(err)
	}
	if saved.Bytes != len("## Preferences\n- concise\n") {
		t.Fatalf("unexpected saved bytes: %+v", saved)
	}
	if _, err := os.Stat(saved.Path); err != nil {
		t.Fatalf("expected MEMORY.md created on save: %v", err)
	}

	// Reject NUL bytes and over-cap saves.
	if _, err := a.SaveAgentMemory(ctx, agent.ID, "bad\x00text"); err == nil {
		t.Fatal("expected NUL byte rejection")
	}
	if _, err := a.SaveAgentMemory(ctx, agent.ID, strings.Repeat("a", model.MaxAgentMemoryBytes+1)); err == nil {
		t.Fatal("expected over-limit rejection")
	}

	// Clearing removes the file cleanly.
	cleared, err := a.SaveAgentMemory(ctx, agent.ID, "   \n  ")
	if err != nil {
		t.Fatal(err)
	}
	if cleared.Content != "" || cleared.Bytes != 0 {
		t.Fatalf("expected cleared memory, got %+v", cleared)
	}
	if _, err := os.Stat(saved.Path); !os.IsNotExist(err) {
		t.Fatalf("expected MEMORY.md removed when cleared, stat err=%v", err)
	}
}

func TestAgentMemoryConcurrentAppendsPreserveAllEntries(t *testing.T) {
	a, agent := openMemoryTestApp(t)
	ctx := t.Context()

	const workers = 20
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for i := range workers {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			_, err := a.AppendAgentMemory(ctx, agent.ID, fmt.Sprintf("entry-%02d", n), true)
			if err != nil {
				errs <- err
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent append failed: %v", err)
	}

	mem, err := a.AgentMemory(ctx, agent.ID)
	if err != nil {
		t.Fatal(err)
	}
	for i := range workers {
		want := fmt.Sprintf("- entry-%02d", i)
		if !strings.Contains(mem.Content, want) {
			t.Fatalf("missing %q in MEMORY.md:\n%s", want, mem.Content)
		}
	}
}

func TestAgentMemoryReplaceAndLimit(t *testing.T) {
	a, agent := openMemoryTestApp(t)
	ctx := t.Context()

	if _, err := a.SaveAgentMemory(ctx, agent.ID, "- alpha\n- beta\n- beta\n"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.ReplaceAgentMemory(ctx, agent.ID, "- missing", "- x"); err == nil {
		t.Fatal("expected error for missing old_text")
	}
	if _, err := a.ReplaceAgentMemory(ctx, agent.ID, "- beta", "- x"); err == nil {
		t.Fatal("expected error for ambiguous old_text")
	}
	updated, err := a.ReplaceAgentMemory(ctx, agent.ID, "- alpha\n", "- alpha updated\n")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(updated.Content, "- alpha updated\n") {
		t.Fatalf("unexpected replaced content: %q", updated.Content)
	}
	// Over-limit replace is rejected and preserves old content.
	if _, err := a.ReplaceAgentMemory(ctx, agent.ID, "- alpha updated", strings.Repeat("x", model.MaxAgentMemoryBytes)); err == nil {
		t.Fatal("expected over-limit replace rejection")
	}
	after, err := a.AgentMemory(ctx, agent.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.Content != updated.Content {
		t.Fatalf("expected content unchanged after rejected replace")
	}
}

func TestAgentMemoryExternalOverflowTruncatesCleanlyOnPrompt(t *testing.T) {
	a, agent := openMemoryTestApp(t)
	ctx := t.Context()

	path, err := a.agentMemoryPath(agent.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	// Multi-byte UTF-8 Chinese bullets exceeding 8192 bytes.
	line := "- 这是一条用于验证中文截断边界的持久记忆条目。\n"
	big := strings.Repeat(line, 180)
	if len(big) <= model.MaxAgentMemoryBytes {
		t.Fatalf("test fixture too small: %d bytes", len(big))
	}
	if err := os.WriteFile(path, []byte(big), 0600); err != nil {
		t.Fatal(err)
	}

	mem, err := a.AgentMemory(ctx, agent.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !mem.Truncated {
		t.Fatal("expected Truncated=true for externally oversized file")
	}

	formatted := formatMemoryContext(mem.Content)
	if !utf8.ValidString(formatted) {
		t.Fatal("formatted truncated memory contains invalid UTF-8")
	}
	if !strings.HasPrefix(formatted, "<lever-memory truncated=\"true\">\n") {
		t.Fatalf("expected truncated attribute in tag, got prefix %q", formatted[:min(len(formatted), 60)])
	}
	start := strings.Index(formatted, "\n") + 1
	end := strings.Index(formatted, "\n</lever-memory>")
	if end <= start || end-start > model.MaxAgentMemoryBytes {
		t.Fatalf("truncated body exceeds cap: %d bytes", end-start)
	}
}

func TestRememberSlashCommandAndIdempotency(t *testing.T) {
	a, agent := openMemoryTestApp(t)
	ctx := t.Context()

	// Empty /remember returns usage error.
	if _, err := a.Send(ctx, model.SendInput{
		CommandID: "cmd-empty",
		AgentID:   agent.ID,
		Operation: "main",
		Text:      "/remember   ",
	}); err == nil {
		t.Fatal("expected error for empty /remember")
	}

	run, err := a.Send(ctx, model.SendInput{
		CommandID: "cmd-rem-1",
		AgentID:   agent.ID,
		Operation: "main",
		Text:      "/remember Prefer t.TempDir() in Go tests",
	})
	if err != nil {
		t.Fatal(err)
	}
	if run.Status != "completed" || len(run.Items) != 1 || !strings.Contains(run.Items[0].Text, "Saved to MEMORY.md") {
		t.Fatalf("expected instant completed run, got %+v", run)
	}

	// Same commandId is idempotent and does not append twice.
	dup, err := a.Send(ctx, model.SendInput{
		CommandID: "cmd-rem-1",
		AgentID:   agent.ID,
		Operation: "main",
		Text:      "/remember Prefer t.TempDir() in Go tests",
	})
	if err != nil {
		t.Fatal(err)
	}
	if dup.ID != run.ID {
		t.Fatalf("expected idempotent run %q, got %q", run.ID, dup.ID)
	}

	mem, err := a.AgentMemory(ctx, agent.ID)
	if err != nil {
		t.Fatal(err)
	}
	if mem.Content != "- Prefer t.TempDir() in Go tests\n" {
		t.Fatalf("unexpected MEMORY.md content: %q", mem.Content)
	}

	// Disabled memory rejects /remember.
	off := false
	agent.Profile.MemoryEnabled = &off
	agent, err = a.SaveAgent(ctx, agent)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Send(ctx, model.SendInput{
		CommandID: "cmd-rem-disabled",
		ChatID:    run.ChatID,
		SessionID: run.SessionID,
		Operation: "reply",
		Text:      "/remember should fail",
	}); err == nil {
		t.Fatal("expected /remember rejection when memory is disabled")
	}
}

func TestMemoryIsolationAndTurnSnapshot(t *testing.T) {
	a, agent := openMemoryTestApp(t)
	ctx := t.Context()

	if _, err := a.SaveAgentMemory(ctx, agent.ID, "- Always reply concisely\n"); err != nil {
		t.Fatal(err)
	}

	// Seed a team membership and a personal membership.
	err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		teamCred, _ := json.Marshal(map[string]any{"spaceKind": "team"})
		personalCred, _ := json.Marshal(map[string]any{"spaceKind": "personal"})
		if _, err := tx.Exec(`INSERT INTO remote_memberships(hub,space,origin,credential,epoch,lan,policy) VALUES('h1','team-1','',?, 'e',0,1)`, string(teamCred)); err != nil {
			return err
		}
		_, err := tx.Exec(`INSERT INTO remote_memberships(hub,space,origin,credential,epoch,lan,policy) VALUES('h1','personal-1','',?, 'e',0,1)`, string(personalCred))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	if !isMemoryIsolatedContext(ctx, a.Store.ReadDB(), model.Chat{Channel: "feishu"}, model.Session{}) {
		t.Fatal("expected channel chat isolated")
	}
	if !isMemoryIsolatedContext(ctx, a.Store.ReadDB(), model.Chat{}, model.Session{DelegatedFrom: &model.RemoteDelegationSource{DeviceID: "d2"}}) {
		t.Fatal("expected remote delegation isolated")
	}
	if !isMemoryIsolatedContext(ctx, a.Store.ReadDB(), model.Chat{SharedScope: &model.SharedScope{HubID: "h1", SpaceID: "team-1"}}, model.Session{}) {
		t.Fatal("expected team shared chat isolated")
	}
	if isMemoryIsolatedContext(ctx, a.Store.ReadDB(), model.Chat{SharedScope: &model.SharedScope{HubID: "h1", SpaceID: "personal-1"}}, model.Session{}) {
		t.Fatal("expected personal shared chat NOT isolated")
	}

	chat := model.Chat{ID: "chat-1", AgentID: agent.ID, Title: "Local", Source: "local"}
	if err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec("INSERT INTO chats(id,agent_id,data) VALUES(?,?,?)", chat.ID, agent.ID, store.JSON(chat))
		return err
	}); err != nil {
		t.Fatal(err)
	}

	exec := &execution{
		app:     a,
		ctx:     context.Background(),
		profile: agent.Profile,
		session: model.Session{ID: "s1", ChatID: chat.ID, AgentID: agent.ID},
		run:     model.Run{ID: "r1", ChatID: chat.ID, SessionID: "s1", Selection: model.Selection{Permission: "read_only"}},
	}
	// Turn 1 injects snapshot.
	got, err := exec.turnMemoryContext(ctx)
	if err != nil || !strings.Contains(got, "<lever-memory>") || !strings.Contains(got, "Always reply concisely") {
		t.Fatalf("expected turn-1 memory snapshot, got %q err=%v", got, err)
	}
	// Read-only allows memory_read, denies memory_write.
	if _, err := a.checkExecutionMemoryAccess(ctx, exec, false); err != nil {
		t.Fatalf("expected read_only run to read memory, got %v", err)
	}
	if _, err := a.checkExecutionMemoryAccess(ctx, exec, true); err == nil {
		t.Fatal("expected read_only run to fail memory write")
	}
	// Turn 2 (MemoryInjected=true) skips injection.
	exec.session.Runtime = &model.SessionRuntime{MemoryInjected: true}
	got, err = exec.turnMemoryContext(ctx)
	if err != nil || got != "" {
		t.Fatalf("expected frozen turn-2 to skip injection, got %q err=%v", got, err)
	}
	// Compaction resets MemoryInjected=false -> next turn re-injects.
	exec.session.Runtime.MemoryInjected = false
	got, err = exec.turnMemoryContext(ctx)
	if err != nil || !strings.Contains(got, "<lever-memory>") {
		t.Fatalf("expected post-compact re-injection, got %q err=%v", got, err)
	}
}

func TestAgentMemoryCLITools(t *testing.T) {
	a, agent := openMemoryTestApp(t)
	ctx := t.Context()

	chat := model.Chat{ID: "chat-mcp", AgentID: agent.ID, Title: "CLI", Source: "local"}
	if err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec("INSERT INTO chats(id,agent_id,data) VALUES(?,?,?)", chat.ID, agent.ID, store.JSON(chat))
		return err
	}); err != nil {
		t.Fatal(err)
	}

	const execToken = "mem-cli-token"
	owner := &execution{
		app:          a,
		ctx:          ctx,
		contextToken: execToken,
		profile:      agent.Profile,
		session:      model.Session{ID: "s-mcp", ChatID: chat.ID, AgentID: agent.ID},
		run:          model.Run{ID: "r-mcp", ChatID: chat.ID, SessionID: "s-mcp", AgentID: agent.ID, Selection: model.Selection{Permission: "auto"}},
	}
	a.mu.Lock()
	a.active[owner.run.ID] = owner
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		delete(a.active, owner.run.ID)
		a.mu.Unlock()
	}()
	auth := "Bearer " + execToken

	// Append via execution CLI.
	if _, err := a.MemoryWriteCLI(ctx, auth, MemoryWriteInput{Action: "append", Text: "- Avoid force push"}); err != nil {
		t.Fatalf("MemoryWriteCLI append failed: %v", err)
	}

	// Read via execution CLI does not expose local filesystem path.
	readOut, err := a.MemoryReadCLI(ctx, auth, "", "", "")
	if err != nil {
		t.Fatalf("MemoryReadCLI failed: %v", err)
	}
	rawRead, _ := json.Marshal(readOut)
	if !strings.Contains(string(rawRead), "Avoid force push") || strings.Contains(string(rawRead), a.Store.Dir) {
		t.Fatalf("unexpected MemoryReadCLI payload: %s", rawRead)
	}
	// Regular active execution may pass an explicit agentId for read-only inspection.
	crossRead, err := a.MemoryReadCLI(ctx, auth, "", agent.ID, "")
	if err != nil || !strings.Contains(crossRead.Content, "Avoid force push") {
		t.Fatalf("expected explicit agentId read to succeed for active execution, got %+v err=%v", crossRead, err)
	}
	// Automated memory review executions remain scoped and cannot pass an explicit agentId.
	owner.mu.Lock()
	owner.run.MemoryReview = "review"
	owner.mu.Unlock()
	if _, err := a.MemoryReadCLI(ctx, auth, "", agent.ID, ""); err == nil {
		t.Fatal("expected rejection when combining agentId with memory review execution capability")
	}
	owner.mu.Lock()
	owner.run.MemoryReview = ""
	owner.mu.Unlock()

	// Replace via execution CLI.
	if _, err := a.MemoryWriteCLI(ctx, auth, MemoryWriteInput{
		Action:  "replace",
		OldText: "Avoid force push",
		NewText: "Never force push main",
	}); err != nil {
		t.Fatalf("MemoryWriteCLI replace failed: %v", err)
	}
	mem, err := a.AgentMemory(ctx, agent.ID)
	if err != nil || !strings.Contains(mem.Content, "Never force push main") {
		t.Fatalf("expected updated memory on disk, got %+v err=%v", mem, err)
	}

	// Local operator access without execution token requires explicit agentId.
	if _, err := a.MemoryReadCLI(ctx, "", "", "", ""); err == nil {
		t.Fatal("expected error when local operator omits agentId")
	}
	opRead, err := a.MemoryReadCLI(ctx, "", "", agent.ID, "")
	if err != nil || !strings.Contains(opRead.Content, "Never force push main") {
		t.Fatalf("unexpected local operator MemoryReadCLI: %+v err=%v", opRead, err)
	}

	// Switch execution to read_only -> write rejected, read still allowed.
	owner.mu.Lock()
	owner.run.Selection.Permission = "read_only"
	owner.mu.Unlock()
	if _, err := a.MemoryWriteCLI(ctx, auth, MemoryWriteInput{Action: "append", Text: "- blocked"}); err == nil {
		t.Fatal("expected read_only MemoryWriteCLI error")
	}
}
