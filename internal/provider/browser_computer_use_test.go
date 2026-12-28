package provider

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"lever/internal/model"
)

func TestBuildMCPElicitationRequestPersistAndSafeCancel(t *testing.T) {
	// Unsupported url mode must return ok=false so callers send action="cancel".
	if _, _, _, ok := buildMCPElicitationRequest("url", "Sign in", "browser", "", nil, nil, "", false); ok {
		t.Fatal("expected url mode elicitation to be unsupported")
	}

	// browser_auth requiring credential_id cannot be answered in a generic form.
	credSchema := object{
		"type":     "object",
		"required": []any{"credential_id"},
		"properties": object{
			"credential_id": object{"type": "string"},
		},
	}
	if _, _, _, ok := buildMCPElicitationRequest("form", "Pick account", "browser", "", credSchema, object{"codex_approval_kind": "browser_auth"}, "", false); ok {
		t.Fatal("expected browser_auth credential_id prompt to be rejected for cancel")
	}

	// openai/form with nil schema under codex_approval_kind=mcp_tool_call and _meta.persist.
	meta := object{
		"codex_approval_kind": "mcp_tool_call",
		"persist":             []any{"session", "always"},
		"app_name":            "Chrome",
	}
	req, state, immediate, ok := buildMCPElicitationRequest("openai/form", "Allow Codex to use Chrome?", "node_repl", "", nil, meta, "", false)
	if !ok || immediate != nil || state == nil {
		t.Fatalf("expected interactive approval request, got ok=%v immediate=%v", ok, immediate)
	}
	if req.Kind != "approval" || req.Title != "Chrome" {
		t.Fatalf("unexpected request metadata: kind=%q title=%q", req.Kind, req.Title)
	}
	var ids []string
	for _, opt := range req.Options {
		ids = append(ids, opt.ID)
	}
	wantIDs := []string{elicitOptAccept, elicitOptAcceptSession, elicitOptAcceptAlways, elicitOptDecline, elicitOptCancel}
	if !slices.Equal(ids, wantIDs) {
		t.Fatalf("option IDs = %v, want %v", ids, wantIDs)
	}
	resp := state.response(model.Answer{Allow: true, OptionID: elicitOptAcceptAlways})
	if str(resp["action"]) != "accept" || str(obj(resp["_meta"])["persist"]) != "always" {
		t.Fatalf("unexpected persist response: %v", resp)
	}
	cancelResp := state.response(model.Answer{Allow: false, OptionID: elicitOptCancel})
	if str(cancelResp["action"]) != "cancel" {
		t.Fatalf("unexpected cancel response: %v", cancelResp)
	}

	// full_access auto-accepts empty non-Lever confirmations unless user input is explicitly required.
	_, _, immediate, ok = buildMCPElicitationRequest("form", "Allow?", "node_repl", "", object{"type": "object", "properties": object{}}, nil, "", true)
	if !ok || str(immediate["action"]) != "accept" {
		t.Fatalf("expected auto-accept in full_access, got ok=%v immediate=%v", ok, immediate)
	}
	_, _, immediate, ok = buildMCPElicitationRequest("form", "Allow?", "node_repl", "", object{"type": "object", "properties": object{}}, object{"codex_requires_user_input": true}, "", true)
	if !ok || immediate != nil {
		t.Fatalf("expected codex_requires_user_input to bypass auto-accept, got ok=%v immediate=%v", ok, immediate)
	}
	_, _, immediate, ok = buildMCPElicitationRequest("form", "Allow?", "lever", "", object{"type": "object", "properties": object{}}, nil, "", true)
	if !ok || immediate != nil {
		t.Fatalf("expected lever server confirmation to bypass auto-accept, got ok=%v immediate=%v", ok, immediate)
	}
}

func TestCodexPermissionsAndToolSurfaceTitle(t *testing.T) {
	requested := object{"network": object{"enabled": true}}
	req := buildCodexPermissionsRequest(object{"reason": "Reach local preview", "permissions": requested})
	if req.Kind != "approval" || len(req.Options) != 3 {
		t.Fatalf("unexpected permissions request: %+v", req)
	}
	granted := codexPermissionsResponse(requested, model.Answer{Allow: true, OptionID: permOptSession})
	if str(granted["scope"]) != "session" || obj(obj(granted["permissions"])["network"])["enabled"] != true {
		t.Fatalf("unexpected granted permissions response: %v", granted)
	}
	denied := codexPermissionsResponse(requested, model.Answer{Allow: false, OptionID: permOptDecline})
	if len(obj(denied["permissions"])) != 0 || str(denied["scope"]) != "turn" {
		t.Fatalf("unexpected declined permissions response: %v", denied)
	}

	title, ok := codexToolSurfaceTitle(object{
		"result": object{
			"_meta": object{
				"codex/toolSurface": object{
					"kind":          "browserUse",
					"browserFamily": "chrome",
					"screenshot":    object{"pageUrl": "https://example.com/docs"},
				},
			},
		},
	})
	if !ok || title != "Chrome · example.com/docs" {
		t.Fatalf("browserUse title = (%q, %v), want (%q, true)", title, ok, "Chrome · example.com/docs")
	}
	cuaTitle, ok := codexToolSurfaceTitle(object{
		"appContext": object{"appName": "Lark"},
		"result": object{
			"_meta": object{
				"codex/toolSurface": object{"kind": "computerUse"},
			},
		},
	})
	if !ok || cuaTitle != "Computer Use · Lark" {
		t.Fatalf("computerUse title = (%q, %v), want (%q, true)", cuaTitle, ok, "Computer Use · Lark")
	}
}

func TestSyncAntigravityUserSettingsThreeWayMerge(t *testing.T) {
	dir := t.TempDir()
	userPath := filepath.Join(dir, "user-settings.json")
	tempPath := filepath.Join(dir, "temp-settings.json")

	initialUser := object{
		"toolPermission": "request-review",
		"model":          "gemini-3",
		"allowedDomains": []any{"a.com"},
		"removeMe":       true,
	}
	rawInitial, _ := json.Marshal(initialUser)
	if err := os.WriteFile(userPath, rawInitial, 0600); err != nil {
		t.Fatal(err)
	}
	baseline := snapshotAntigravityUserKeys(initialUser)

	// Unchanged non-preset keys must leave userPath byte-for-byte untouched even if preset keys differ.
	tempSame := object{
		"toolPermission":          "always-proceed",
		"enableTerminalSandbox":   false,
		"allowNonWorkspaceAccess": true,
		"model":                   "gemini-3",
		"allowedDomains":          []any{"a.com"},
		"removeMe":                true,
	}
	rawTempSame, _ := json.Marshal(tempSame)
	if err := os.WriteFile(tempPath, rawTempSame, 0600); err != nil {
		t.Fatal(err)
	}
	syncAntigravityUserSettings(userPath, tempPath, baseline)
	afterNoop, _ := os.ReadFile(userPath)
	if string(afterNoop) != string(rawInitial) {
		t.Fatalf("expected user settings untouched on preset-only diff, got %s", afterNoop)
	}

	// Simulate user updating an unrelated key externally while temp adds a domain & deletes removeMe.
	concurrentUser := object{
		"toolPermission": "request-review",
		"model":          "gemini-3",
		"allowedDomains": []any{"a.com"},
		"removeMe":       true,
		"theme":          "dark",
	}
	rawConcurrent, _ := json.Marshal(concurrentUser)
	if err := os.WriteFile(userPath, rawConcurrent, 0600); err != nil {
		t.Fatal(err)
	}
	tempEdited := object{
		"toolPermission": "always-proceed",
		"model":          "gemini-3",
		"allowedDomains": []any{"a.com", "b.com"},
	}
	rawTempEdited, _ := json.Marshal(tempEdited)
	if err := os.WriteFile(tempPath, rawTempEdited, 0600); err != nil {
		t.Fatal(err)
	}
	syncAntigravityUserSettings(userPath, tempPath, baseline)

	var merged object
	data, err := os.ReadFile(userPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &merged); err != nil {
		t.Fatal(err)
	}
	if str(merged["toolPermission"]) != "request-review" {
		t.Fatalf("preset key leaked into user settings: %v", merged)
	}
	if str(merged["theme"]) != "dark" {
		t.Fatalf("external user key lost during merge: %v", merged)
	}
	if _, exists := merged["removeMe"]; exists {
		t.Fatalf("deleted user key remained: %v", merged)
	}
	if len(arr(merged["allowedDomains"])) != 2 {
		t.Fatalf("expected updated allowedDomains, got %v", merged["allowedDomains"])
	}
}

func TestAntigravityBrowserHookIgnoresNonOAuthOnNormalTurns(t *testing.T) {
	cancelled := false
	out := &antigravityOutput{cancel: func() { cancelled = true }, nativeCLI: true}
	_, _ = out.Write([]byte(antigravityBrowserMarker + `"https://example.com/preview"` + "\n"))
	if cancelled || out.failure(nil) != nil {
		t.Fatalf("non-OAuth browser URL aborted normal turn: cancelled=%v err=%v", cancelled, out.failure(nil))
	}
	oauth := "https://accounts.google.com/o/oauth2/v2/auth?response_type=code&redirect_uri=http%3A%2F%2F127.0.0.1%3A9876%2F&state=xyz"
	b, _ := json.Marshal(oauth)
	_, _ = out.Write([]byte(antigravityBrowserMarker + string(b) + "\n"))
	if !cancelled || out.failure(nil) != ErrAntigravityCLIAuthRequired {
		t.Fatalf("expected Google OAuth URL to require sign-in, got cancelled=%v err=%v", cancelled, out.failure(nil))
	}
}

func TestInsertCodexShadowArgs(t *testing.T) {
	shadow := t.TempDir()
	cfg := model.Provider{ShadowHome: shadow}
	base := []string{"codex", "app-server", "--listen", "stdio://"}
	if got := insertCodexShadowArgs(base, cfg); !slices.Equal(got, base) {
		t.Fatalf("unexpected args without bundled marketplace: %v", got)
	}
	mp := filepath.Join(shadow, ".tmp", "bundled-marketplaces", "openai-bundled")
	if err := os.MkdirAll(mp, 0700); err != nil {
		t.Fatal(err)
	}
	got := insertCodexShadowArgs(base, cfg)
	if len(got) != 6 || got[0] != "codex" || got[1] != "app-server" || got[2] != "-c" || got[4] != "--listen" {
		t.Fatalf("unexpected shadow args: %v", got)
	}
}

type fakePoolEntry struct {
	entryKind  string
	agentID    string
	providerID string
	native     string
	cwd        string
	spec       string
	parked     time.Time
	closed     bool
	isAlive    bool
}

func (f *fakePoolEntry) kind() string                      { return f.entryKind }
func (f *fakePoolEntry) boundNativeID() string             { return f.native }
func (f *fakePoolEntry) matchesSpec(spec any) bool         { return f.spec == spec }
func (f *fakePoolEntry) alive() bool                       { return f.isAlive && !f.closed }
func (f *fakePoolEntry) matches(filter EvictFilter) bool   { return matchesEvictScope(filter, f.agentID, f.providerID, f.cwd, nil) }
func (f *fakePoolEntry) parkedTime() time.Time             { return f.parked }
func (f *fakePoolEntry) setParkedTime(ts time.Time)        { f.parked = ts }
func (f *fakePoolEntry) startIdle(_ func() func(), _ time.Duration) {}
func (f *fakePoolEntry) stopIdle() bool                    { return true }
func (f *fakePoolEntry) close()                            { f.closed = true }

func TestResidentPoolReuseCapacityAndEviction(t *testing.T) {
	t.Setenv("LEVER_RUNTIME_MAX_IDLE", "2")
	pool := &runtimePool{entries: map[runtimePoolKey]resident{}}

	e1 := &fakePoolEntry{entryKind: "codex", agentID: "a1", providerID: "codex", native: "t1", cwd: "/a", spec: "s1", isAlive: true}
	e2 := &fakePoolEntry{entryKind: "codex", agentID: "a1", providerID: "codex", native: "t2", cwd: "/b", spec: "s2", isAlive: true}
	e3 := &fakePoolEntry{entryKind: "antigravity", agentID: "a2", providerID: "antigravity", native: "t3", cwd: "/c", spec: "s3", isAlive: true}

	pool.park("/state", "s1", e1)
	time.Sleep(2 * time.Millisecond)
	pool.park("/state", "s2", e2)
	time.Sleep(2 * time.Millisecond)
	pool.park("/state", "s3", e3)

	if !e1.closed {
		t.Fatal("expected oldest entry s1 to be evicted and closed when global maxIdle=2")
	}
	// Empty nativeID must close and reject reuse (prevents thread poisoning on ReplaceRunID / handoff).
	if got, ok := pool.takeMatch("/state", "s2", "codex", "", "s2"); ok || got != nil || !e2.closed {
		t.Fatalf("expected empty nativeID to reject and close s2, ok=%v closed=%v", ok, e2.closed)
	}
	// Re-park a fresh s2 and verify switching kind closes previous resident.
	e2 = &fakePoolEntry{entryKind: "codex", agentID: "a1", providerID: "codex", native: "t2", cwd: "/b", spec: "s2", isAlive: true}
	pool.park("/state", "s2", e2)
	if got, ok := pool.takeMatch("/state", "s2", "claude", "t2", "s2"); ok || got != nil || !e2.closed {
		t.Fatalf("expected provider kind switch to reject and close s2, ok=%v closed=%v", ok, e2.closed)
	}
	e2 = &fakePoolEntry{entryKind: "codex", agentID: "a1", providerID: "codex", native: "t2", cwd: "/b", spec: "s2", isAlive: true}
	pool.park("/state", "s2", e2)
	got, ok := pool.takeMatch("/state", "s2", "codex", "t2", "s2")
	if !ok || got != e2 {
		t.Fatalf("expected to reuse s2, got ok=%v", ok)
	}
	pool.park("/state", "s2", e2)

	if n := pool.evict("/state", EvictFilter{AgentID: "a2"}); n != 1 || !e3.closed || e2.closed {
		t.Fatalf("expected only agent a2 entry evicted, n=%d e3.closed=%v e2.closed=%v", n, e3.closed, e2.closed)
	}
	if n := pool.evict("/state", EvictFilter{All: true}); n != 1 || !e2.closed {
		t.Fatalf("expected All eviction to close s2, n=%d e2.closed=%v", n, e2.closed)
	}

	// LEVER_CLAUDE_MAX_IDLE=0 must disable Claude pooling instead of falling back to default.
	t.Setenv("LEVER_CLAUDE_MAX_IDLE", "0")
	if runtimePoolEnabled("claude") {
		t.Fatal("expected LEVER_CLAUDE_MAX_IDLE=0 to disable Claude pooling")
	}
	ec := &fakePoolEntry{entryKind: "claude", providerID: "claude", native: "c1", isAlive: true}
	pool.park("/state", "sc", ec)
	if !ec.closed || pool.has("/state", "sc", "claude") {
		t.Fatal("expected parked Claude resident to close immediately when LEVER_CLAUDE_MAX_IDLE=0")
	}
}

func TestCodexBrowserCompleteDirectiveDetection(t *testing.T) {
	complete := []string{
		`::browser-complete{title="Stopped the browser session"}`,
		"  ::browser-complete{title=\"Verified the Task Agent workspace\"}\n",
		`::browser-complete{title="Couldn’t open Apple account settings"}`,
		`::browser-complete{title="Checked \"Settings\" {v2}"}`,
		`::browser-complete{title='Opened tab'}`,
		`::browser-complete{title="Done" status=ok}`,
		`::browser-complete{}`,
	}
	for _, raw := range complete {
		if !isCodexBrowserCompleteDirective(raw) {
			t.Errorf("expected complete directive match for %q", raw)
		}
		if !isPartialCodexBrowserComplete(raw) {
			t.Errorf("expected partial holdback match for %q", raw)
		}
	}

	partialOnly := []string{
		"",
		"  ",
		":",
		"::",
		"::browser",
		"::browser-complete",
		"::browser-complete{",
		"::browser-complete{title",
		"::browser-complete{title=",
		`::browser-complete{title="Stopped`,
		`::browser-complete{title="Stopped\`,
		`::browser-complete{title="Stopped"`,
	}
	for _, raw := range partialOnly {
		if isCodexBrowserCompleteDirective(raw) {
			t.Errorf("did not expect complete directive match for partial %q", raw)
		}
		if !isPartialCodexBrowserComplete(raw) {
			t.Errorf("expected partial holdback for %q", raw)
		}
	}

	notDirective := []string{
		":)",
		`::before{content:""}`,
		"`::browser-complete{title=\"Stopped\"}`",
		`The marker is ::browser-complete{title="Stopped"}`,
		`::browser-complete{title="Stopped"} trailing text`,
		"::browser-complete{title=\"Stopped\"}\nsecond line",
		`::browser-complete{title="a"b="c"}`,
		"::browser-complete{title=\"line1\nline2\"}",
	}
	for _, raw := range notDirective {
		if isCodexBrowserCompleteDirective(raw) {
			t.Errorf("unexpected complete directive match for %q", raw)
		}
		if isPartialCodexBrowserComplete(raw) {
			t.Errorf("unexpected partial holdback for %q", raw)
		}
	}

	oversized := `::browser-complete{title="` + strings.Repeat("a", 600) + `"}`
	if isPartialCodexBrowserComplete(oversized) {
		t.Error("expected streaming partial check to stop buffering past 512 bytes")
	}
	if !isCodexBrowserCompleteDirective(oversized) {
		t.Error("expected completed oversized directive to still be recognized")
	}
}

func TestCodexBrowserCompleteSuppressedInSharedAndSubagents(t *testing.T) {
	const marker = `::browser-complete{title="Stopped the browser session"}`
	if _, ok := codexSharedEntry(object{"type": "agentMessage", "phase": "commentary", "text": marker}, "t1", "m1", ""); ok {
		t.Fatal("expected commentary browser-complete directive to be omitted from shared entries")
	}
	if _, ok := codexSharedEntry(object{"type": "agentMessage", "text": marker}, "t1", "m2", ""); ok {
		t.Fatal("expected unphased browser-complete directive to be omitted from shared entries")
	}
	if entry, ok := codexSharedEntry(object{"type": "agentMessage", "phase": "final_answer", "text": marker}, "t1", "m3", ""); !ok || entry.Text != marker {
		t.Fatalf("expected final_answer literal directive to be preserved, got ok=%v text=%q", ok, entry.Text)
	}
	if entry, ok := codexSharedEntry(object{"type": "userMessage", "text": marker}, "t1", "u1", ""); !ok || entry.Text != marker {
		t.Fatalf("expected userMessage literal directive to be preserved, got ok=%v text=%q", ok, entry.Text)
	}

	sink := newRecordingSink()
	subs := codexSubagents{}
	agent := subs.add("child-1")
	agent.detail.Progress = "Checking Chrome tab"
	if err := subs.frame(agent, "item/completed", object{
		"threadId": "child-1",
		"item":     object{"type": "agentMessage", "phase": "commentary", "text": marker},
	}, sink); err != nil {
		t.Fatal(err)
	}
	if agent.detail.Progress != "Checking Chrome tab" {
		t.Fatalf("directive overwrote subagent progress: %q", agent.detail.Progress)
	}

	rollout := filepath.Join(t.TempDir(), "rollout.jsonl")
	lines := strings.Join([]string{
		`{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"AgentMessage","phase":"commentary","content":[{"type":"Text","text":"Earlier update"}]}}}`,
		`{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"AgentMessage","phase":"commentary","content":[{"type":"Text","text":"::browser-complete{title=\"Stopped the browser session\"}"}]}}}`,
	}, "\n") + "\n"
	if err := os.WriteFile(rollout, []byte(lines), 0600); err != nil {
		t.Fatal(err)
	}
	if got := sharedCodexRolloutPreview(t.Context(), rollout); got != "Earlier update" {
		t.Fatalf("sharedCodexRolloutPreview = %q, want %q", got, "Earlier update")
	}
}

func TestCodexStreamingSuppressesBrowserCompleteDirective(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script fixture requires POSIX sh")
	}
	dir := t.TempDir()
	script := filepath.Join(dir, "fake-codex.sh")
	body := `#!/bin/sh
while IFS= read -r line; do
  case "$line" in
    *'"method":"initialize"'*)
      id=$(printf '%s\n' "$line" | sed -n 's/.*"id":"\([^"]*\)".*/\1/p')
      printf '{"id":"%s","result":{}}\n' "$id"
      ;;
    *'"method":"thread/start"'*)
      id=$(printf '%s\n' "$line" | sed -n 's/.*"id":"\([^"]*\)".*/\1/p')
      printf '{"id":"%s","result":{"thread":{"id":"thr-1"}}}\n' "$id"
      ;;
    *'"method":"turn/start"'*)
      id=$(printf '%s\n' "$line" | sed -n 's/.*"id":"\([^"]*\)".*/\1/p')
      printf '{"id":"%s","result":{"turn":{"id":"turn-1"}}}\n' "$id"
      printf '{"method":"item/started","params":{"threadId":"thr-1","turnId":"turn-1","item":{"id":"m-dir","type":"agentMessage","phase":"commentary","text":""}}}\n'
      printf '{"method":"item/agentMessage/delta","params":{"threadId":"thr-1","turnId":"turn-1","itemId":"m-dir","delta":"::browser"}}\n'
      printf '{"method":"item/agentMessage/delta","params":{"threadId":"thr-1","turnId":"turn-1","itemId":"m-dir","delta":"-complete{title=\\"Stopped the browser session\\"}"}}\n'
      printf '{"method":"item/completed","params":{"threadId":"thr-1","turnId":"turn-1","item":{"id":"m-dir","type":"agentMessage","phase":"commentary","text":"::browser-complete{title=\\"Stopped the browser session\\"}"}}}\n'
      printf '{"method":"item/started","params":{"threadId":"thr-1","turnId":"turn-1","item":{"id":"m-colon","type":"agentMessage","phase":"commentary","text":""}}}\n'
      printf '{"method":"item/agentMessage/delta","params":{"threadId":"thr-1","turnId":"turn-1","itemId":"m-colon","delta":":"}}\n'
      printf '{"method":"item/agentMessage/delta","params":{"threadId":"thr-1","turnId":"turn-1","itemId":"m-colon","delta":") checking"}}\n'
      printf '{"method":"item/completed","params":{"threadId":"thr-1","turnId":"turn-1","item":{"id":"m-colon","type":"agentMessage","phase":"commentary","text":":) checking"}}}\n'
      printf '{"method":"item/completed","params":{"threadId":"thr-1","turnId":"turn-1","item":{"id":"m-final","type":"agentMessage","phase":"final_answer","text":"::browser-complete{title=\\"Literal in final answer\\"}"}}}\n'
      printf '{"method":"turn/completed","params":{"threadId":"thr-1","turn":{"id":"turn-1","status":"completed"}}}\n'
      exit 0
      ;;
  esac
done
`
	if err := os.WriteFile(script, []byte(body), 0700); err != nil {
		t.Fatal(err)
	}
	sink := newRecordingSink()
	in := Input{
		RunID:    "run-1",
		Text:     "browse",
		Provider: model.Provider{ID: "codex", Type: "codex", Command: script},
		Session: model.Session{
			ID:        "sess-1",
			Scope:     model.Scope{Roots: []model.Root{{ID: "r1", Path: dir}}, PrimaryRootID: "r1"},
			Selection: model.Selection{Provider: "codex", Permission: "full_access"},
		},
		Selection: model.Selection{Provider: "codex", Permission: "full_access"},
		Profile:   model.Profile{Roots: []model.Root{{ID: "r1", Path: dir}}},
	}
	if err := codex(t.Context(), in, sink); err != nil {
		t.Fatalf("codex() error = %v", err)
	}
	if _, leaked := sink.byID["m-dir"]; leaked {
		t.Fatalf("browser-complete commentary leaked to sink: %+v", sink.byID["m-dir"])
	}
	if got := sink.byID["m-colon"]; got.Text != ":) checking" || got.Status != "completed" || got.Phase != model.ItemPhaseCommentary {
		t.Fatalf("colon commentary = %+v, want text %q completed commentary", got, ":) checking")
	}
	if got := sink.byID["m-final"]; got.Text != `::browser-complete{title="Literal in final answer"}` || got.Status != "completed" || got.Phase != model.ItemPhaseFinal {
		t.Fatalf("final_answer literal = %+v, want preserved literal final", got)
	}
}
