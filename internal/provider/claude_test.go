package provider

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"lever/internal/device"
	"lever/internal/model"
)

func envMap(env []string) map[string]string {
	out := make(map[string]string, len(env))
	for _, entry := range env {
		key, val, ok := strings.Cut(entry, "=")
		if ok {
			out[key] = val
		}
	}
	return out
}

func TestApplyClaudeEnvironmentSetsEntrypointAndStripsHostSession(t *testing.T) {
	configDir := t.TempDir()
	config := model.Provider{Type: "claude", ConfigDir: configDir}
	cmd := exec.Command("claude")
	cmd.Env = []string{
		"KEEP_ME=1",
		"CLAUDE_CODE_ENTRYPOINT=sdk-cli",
		"CLAUDECODE=1",
		"CLAUDE_CODE_SESSION_ID=host-session",
		"CLAUDE_CODE_CHILD_SESSION=1",
		"CLAUDE_CODE_MESSAGING_SOCKET=/tmp/host.sock",
		"CLAUDE_EFFORT=high",
		"CLAUDE_AGENT_SDK_VERSION=0.3.0",
	}
	if err := applyProfile(cmd, config); err != nil {
		t.Fatal(err)
	}
	got := envMap(cmd.Env)
	if got["CLAUDE_CODE_ENTRYPOINT"] != claudeEntrypoint {
		t.Fatalf("got entrypoint %q, want %q", got["CLAUDE_CODE_ENTRYPOINT"], claudeEntrypoint)
	}
	if got["KEEP_ME"] != "1" || got["CLAUDE_CONFIG_DIR"] != configDir {
		t.Fatalf("lost expected env vars: %v", got)
	}
	for _, stripped := range []string{
		"CLAUDECODE",
		"CLAUDE_CODE_SESSION_ID",
		"CLAUDE_CODE_CHILD_SESSION",
		"CLAUDE_CODE_MESSAGING_SOCKET",
		"CLAUDE_EFFORT",
		"CLAUDE_AGENT_SDK_VERSION",
	} {
		if _, exists := got[stripped]; exists {
			t.Fatalf("inherited host session variable %s was not stripped", stripped)
		}
	}

	if err := os.WriteFile(filepath.Join(configDir, "settings.json"), []byte(`{"env":{"CLAUDE_CODE_ENTRYPOINT":"custom-client"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	cmd2 := exec.Command("claude")
	cmd2.Env = []string{"CLAUDE_CODE_ENTRYPOINT=sdk-cli"}
	if err := applyProfile(cmd2, config); err != nil {
		t.Fatal(err)
	}
	if got := envMap(cmd2.Env)["CLAUDE_CODE_ENTRYPOINT"]; got != "custom-client" {
		t.Fatalf("settings.json override not honored: got %q, want %q", got, "custom-client")
	}
}

func TestSharedClaudeIgnoresLeverEntrypoint(t *testing.T) {
	config := model.Provider{Type: "claude", ConfigDir: t.TempDir()}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("LOCALAPPDATA", t.TempDir())
	dir := filepath.Join(config.ConfigDir, "projects", "sample")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	cliID := "78b8440e-9c0c-4558-8909-2728d46764a8"
	leverID := "11111111-2222-4333-8444-555555555555"
	if err := os.WriteFile(filepath.Join(dir, cliID+".jsonl"), []byte(`{"type":"user","uuid":"u1","cwd":"/sample","entrypoint":"cli","message":{"content":"CLI chat"}}`+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, leverID+".jsonl"), []byte(`{"type":"user","uuid":"u2","cwd":"/sample","entrypoint":"lever","message":{"content":"Lever chat"}}`+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	rows, err := ListShared(t.Context(), config, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].ID != cliID {
		t.Fatalf("expected only interactive cli session, got %+v", rows)
	}
}

func TestClaudeMCPRelaySwapsTurnsAndBlocksIdle(t *testing.T) {
	upstream := func(expectedToken, label string) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/mcp" || r.Header.Get("Authorization") != "Bearer "+expectedToken {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			_, _ = io.WriteString(w, label)
		}))
	}
	s1 := upstream("turn-1-token", "turn-1")
	defer s1.Close()
	s2 := upstream("turn-2-token", "turn-2")
	defer s2.Close()

	assets := t.TempDir()
	relay, err := newClaudeMCPRelay(assets, s1.URL+"/mcp", "turn-1-token")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(relay.configPath)
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		MCPServers map[string]struct {
			URL     string            `json:"url"`
			Headers map[string]string `json:"headers"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatal(err)
	}
	entry := cfg.MCPServers["lever"]
	call := func(auth string) (int, string) {
		t.Helper()
		req, err := http.NewRequest(http.MethodPost, entry.URL, strings.NewReader("{}"))
		if err != nil {
			t.Fatal(err)
		}
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(body)
	}

	if code, _ := call("Bearer wrong"); code != http.StatusForbidden {
		t.Fatalf("expected 403 for wrong relay secret, got %d", code)
	}
	if code, body := call(entry.Headers["Authorization"]); code != http.StatusOK || body != "turn-1" {
		t.Fatalf("turn 1 relay failed: %d %q", code, body)
	}

	relay.clear()
	if code, _ := call(entry.Headers["Authorization"]); code != http.StatusUnauthorized {
		t.Fatalf("expected 401 while idle, got %d", code)
	}

	if err := relay.set(s2.URL+"/mcp", "turn-2-token"); err != nil {
		t.Fatal(err)
	}
	if code, body := call(entry.Headers["Authorization"]); code != http.StatusOK || body != "turn-2" {
		t.Fatalf("turn 2 relay failed: %d %q", code, body)
	}

	configPath := relay.configPath
	relay.close()
	if _, err := os.Stat(configPath); !os.IsNotExist(err) {
		t.Fatalf("expected relay config %s to be deleted on close", configPath)
	}
}

func startSleepingProcess(t *testing.T) *device.Process {
	t.Helper()
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = device.Command("powershell", "-NoProfile", "-Command", "Start-Sleep -Seconds 30")
	} else {
		cmd = device.Command("cat")
	}
	p, err := device.Start(cmd)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	return p
}

func TestClaudePoolEvictsIdleTimeoutAndLRU(t *testing.T) {
	t.Run("idle timeout", func(t *testing.T) {
		t.Setenv("LEVER_CLAUDE_IDLE_TIMEOUT", "80ms")
		t.Setenv("LEVER_CLAUDE_MAX_IDLE", "4")
		pool := &runtimePool{entries: map[runtimePoolKey]resident{}}
		r := &claudeResident{p: startSleepingProcess(t), nativeID: "n1"}
		pool.park("dir", "s1", r)
		if !pool.has("dir", "s1", "claude") {
			t.Fatal("expected resident entry right after park")
		}
		select {
		case <-r.p.Done:
		case <-time.After(2 * time.Second):
			t.Fatal("idle resident process was not closed after idle timeout")
		}
		if pool.has("dir", "s1", "") {
			t.Fatal("expired entry remained in pool")
		}
	})

	t.Run("lru cap", func(t *testing.T) {
		t.Setenv("LEVER_CLAUDE_IDLE_TIMEOUT", "1m")
		t.Setenv("LEVER_CLAUDE_MAX_IDLE", "2")
		pool := &runtimePool{entries: map[runtimePoolKey]resident{}}
		defer pool.evict("dir", EvictFilter{All: true})
		r1 := &claudeResident{p: startSleepingProcess(t), nativeID: "n1"}
		r2 := &claudeResident{p: startSleepingProcess(t), nativeID: "n2"}
		r3 := &claudeResident{p: startSleepingProcess(t), nativeID: "n3"}
		pool.park("dir", "s1", r1)
		time.Sleep(5 * time.Millisecond)
		pool.park("dir", "s2", r2)
		time.Sleep(5 * time.Millisecond)
		pool.park("dir", "s3", r3)
		if pool.has("dir", "s1", "") || !pool.has("dir", "s2", "claude") || !pool.has("dir", "s3", "claude") {
			t.Fatalf("unexpected LRU eviction state: s1=%t s2=%t s3=%t", pool.has("dir", "s1", ""), pool.has("dir", "s2", "claude"), pool.has("dir", "s3", "claude"))
		}
		select {
		case <-r1.p.Done:
		case <-time.After(2 * time.Second):
			t.Fatal("evicted resident process was not closed")
		}
	})
}

func TestClaudeArgsEnvPermissionsAndAuthHelpers(t *testing.T) {
	dir := t.TempDir()
	promptFile := filepath.Join(dir, "extra.txt")
	if err := os.WriteFile(promptFile, []byte("from file\n"), 0600); err != nil {
		t.Fatal(err)
	}
	filtered, userSettings, extraPrompt := extractClaudeUserArgs([]string{
		"--verbose",
		"--settings", `{"customFlag":true,"fastMode":false,"env":{"FOO":"1"}}`,
		"--append-system-prompt-file", promptFile,
		"--append-system-prompt", "inline note",
	})
	if len(filtered) != 1 || filtered[0] != "--verbose" {
		t.Fatalf("unexpected filtered args: %v", filtered)
	}
	merged := mergeClaudeSettings(userSettings, object{"fastMode": true, "env": object{"BAR": "2"}})
	if merged["customFlag"] != true || merged["fastMode"] != true || obj(merged["env"])["FOO"] != "1" || obj(merged["env"])["BAR"] != "2" {
		t.Fatalf("settings merge lost keys: %+v", merged)
	}
	if extraPrompt != "from file\n\ninline note" {
		t.Fatalf("unexpected extraPrompt: %q", extraPrompt)
	}

	// Gateway env defaults & child-session force persistence.
	cmd := exec.Command("claude")
	cmd.Env = []string{
		"CLAUDE_CODE_CHILD_SESSION=1",
		"ELECTRON_RUN_AS_NODE=1",
		"ANTHROPIC_BASE_URL=https://proxy.example.com/v1",
	}
	if err := applyProfile(cmd, model.Provider{Type: "claude", ConfigDir: dir}); err != nil {
		t.Fatal(err)
	}
	got := envMap(cmd.Env)
	if got["CLAUDE_CODE_FORCE_SESSION_PERSISTENCE"] != "1" || got["ENABLE_TOOL_SEARCH"] != "false" || got["CLAUDE_CODE_DISABLE_REFUSAL_FALLBACK"] != "1" {
		t.Fatalf("missing child/gateway defaults: %+v", got)
	}
	if _, exists := got["ELECTRON_RUN_AS_NODE"]; exists {
		t.Fatal("ELECTRON_RUN_AS_NODE was not stripped")
	}

	// Permission downgrade and strict-only fallback.
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(`{"permissions":{"disableBypassPermissionsMode":"disable","disableAutoMode":"disable"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if mode := resolveClaudePermissionMode(model.Provider{Type: "claude", ConfigDir: dir}, nil, "bypassPermissions"); mode != "default" {
		t.Fatalf("expected downgrade to default, got %q", mode)
	}
	if !claudeModeFallbackAllowed("auto", "default") || claudeModeFallbackAllowed("plan", "default") {
		t.Fatal("unexpected claudeModeFallbackAllowed result")
	}

	// Auth status JSON with ANSI escapes and banner text.
	if loggedIn, ok := parseClaudeAuthStatusJSON([]byte("\x1b[32mwelcome\x1b[0m\n{\"loggedIn\":false}\n")); !ok || loggedIn {
		t.Fatalf("failed to parse signed-out auth JSON: loggedIn=%t ok=%t", loggedIn, ok)
	}
}

func TestClaudeRefusalPruneAndTruncatedCheckpoint(t *testing.T) {
	dir := t.TempDir()
	cfg := model.Provider{Type: "claude", ConfigDir: dir}
	sid := "22222222-3333-4444-8555-666666666666"
	proj := filepath.Join(dir, "projects", "demo")
	if err := os.MkdirAll(proj, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(proj, sid+".jsonl")

	// Trailing synthetic refusal is backed up and truncated while preserving turn 1.
	turn1 := `{"type":"user","uuid":"u1","message":{"role":"user","content":"hello"}}` + "\n" +
		`{"type":"assistant","uuid":"a1","message":{"model":"claude-sonnet-5-5","stop_reason":"end_turn","content":[{"type":"text","text":"hi"}]}}` + "\n"
	refused := `{"type":"queue-operation","operation":"enqueue"}` + "\n" +
		`{"type":"user","uuid":"u2","message":{"role":"user","content":"bad"}}` + "\n" +
		`{"type":"assistant","uuid":"a2","message":{"model":"<synthetic>","stop_reason":"refusal","content":[{"type":"text","text":"refused"}]}}` + "\n"
	if err := os.WriteFile(path, []byte(turn1+refused), 0600); err != nil {
		t.Fatal(err)
	}
	pruned, hasClean := pruneClaudeTrailingRefusal(cfg, sid)
	if !pruned || !hasClean {
		t.Fatalf("expected prune with clean turns, got pruned=%t hasClean=%t", pruned, hasClean)
	}
	after, _ := os.ReadFile(path)
	if string(after) != turn1 {
		t.Fatalf("unexpected truncated transcript:\n%s", string(after))
	}
	if _, err := os.Stat(path + claudeRefusalBackupSuffix); err != nil {
		t.Fatalf("expected refusal backup file: %v", err)
	}

	// Truncated trailing JSON line does not break checkpoint verification.
	if err := os.WriteFile(path, []byte(turn1+`{"type":"assistant","uuid":"partial`), 0600); err != nil {
		t.Fatal(err)
	}
	tip, err := claudeCheckpoint(t.Context(), cfg, sid, "u1")
	if err != nil || tip != "a1" {
		t.Fatalf("checkpoint failed on truncated tail: tip=%q err=%v", tip, err)
	}

	// First-turn refusal removes poisoned transcript so session starts clean.
	if err := os.WriteFile(path, []byte(refused), 0600); err != nil {
		t.Fatal(err)
	}
	pruned, hasClean = pruneClaudeTrailingRefusal(cfg, sid)
	if !pruned || hasClean {
		t.Fatalf("expected first-turn refusal removal, got pruned=%t hasClean=%t", pruned, hasClean)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("expected poisoned first-turn file removed, err=%v", err)
	}
}

func TestClaudeContentSkillDispatchAndSharedParsing(t *testing.T) {
	tmp := t.TempDir()
	pdfPath := filepath.Join(tmp, "spec.pdf")
	if err := os.WriteFile(pdfPath, []byte("%PDF-1.4\nhello"), 0600); err != nil {
		t.Fatal(err)
	}
	blocks, err := claudeContent(Input{
		Provider: model.Provider{ID: "claude", Type: "claude"},
		Text:     "Review this spec",
		Attachments: []Attachment{{
			Attachment: model.Attachment{Name: "spec.pdf", MediaType: "application/pdf"},
			Path:       pdfPath,
		}},
		References: []model.Reference{
			{Kind: "skill", Provider: "claude", Name: "first-skill", Path: "/skills/first/SKILL.md"},
			{Kind: "skill", Provider: "claude", Name: "final-skill"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(blocks) != 3 || blocks[1]["type"] != "document" || blocks[2]["text"] != "/final-skill" {
		t.Fatalf("unexpected claudeContent blocks: %+v", blocks)
	}
	if !strings.Contains(str(blocks[0]["text"]), "/first-skill") {
		t.Fatalf("expected earlier skill annotation in lead block: %q", str(blocks[0]["text"]))
	}

	// Narration protobuf signature: field 2 -> field 1 -> field 8 == "narration".
	f8 := append([]byte{(8 << 3) | 2, byte(len("narration"))}, []byte("narration")...)
	f1 := append([]byte{(1 << 3) | 2, byte(len(f8))}, f8...)
	f2 := append([]byte{(2 << 3) | 2, byte(len(f1))}, f1...)
	sig := base64.StdEncoding.EncodeToString(f2)
	if !isClaudeNarrationSignature(sig) || isClaudeNarrationSignature(base64.StdEncoding.EncodeToString([]byte("other"))) {
		t.Fatal("unexpected narration signature detection")
	}

	// Shared transcript: citations, narration, task-notification unescape & dedup, /rewind pruning.
	cfgDir := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("LOCALAPPDATA", t.TempDir())
	sid := "77777777-8888-4999-8aaa-bbbbbbbbbbbb"
	proj := filepath.Join(cfgDir, "projects", "demo")
	if err := os.MkdirAll(proj, 0700); err != nil {
		t.Fatal(err)
	}
	lines := strings.Join([]string{
		`{"type":"user","uuid":"root","cwd":"/demo","entrypoint":"cli","message":{"content":"Start"}}`,
		`{"type":"assistant","uuid":"a-root","parentUuid":"root","message":{"stop_reason":"end_turn","content":[{"type":"thinking","thinking":"Checking now.","signature":"` + sig + `"},{"type":"text","text":"See docs.","citations":[{"url":"https://example.com/doc","title":"Doc"}]}]}}`,
		`{"type":"user","uuid":"u-old","parentUuid":"a-root","message":{"content":"Abandoned branch"}}`,
		`{"type":"assistant","uuid":"a-old","parentUuid":"u-old","message":{"stop_reason":"end_turn","content":[{"type":"text","text":"Old answer"}]}}`,
		`{"type":"user","uuid":"u-new","parentUuid":"a-root","message":{"content":"Rewound branch"}}`,
		`{"type":"user","uuid":"n1","parentUuid":"u-new","message":{"content":"<task-notification>a &gt; b</task-notification>"}}`,
		`{"type":"user","uuid":"n2","parentUuid":"n1","message":{"content":"<task-notification>a &gt; b</task-notification>"}}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(proj, sid+".jsonl"), []byte(lines), 0600); err != nil {
		t.Fatal(err)
	}
	history, err := readSharedClaude(t.Context(), model.Provider{ID: "claude", Type: "claude", ConfigDir: cfgDir}, sid, 20, nil)
	if err != nil {
		t.Fatal(err)
	}
	var sawCitation, sawNarration, sawAbandoned int
	var taskNotes int
	for _, m := range history.Messages {
		if len(m.Citations) > 0 && m.Citations[0].Sources[0].URL == "https://example.com/doc" {
			sawCitation++
		}
		if strings.Contains(m.Text, "Checking now.") && m.Kind != "reasoning" {
			sawNarration++
		}
		if m.Text == "Abandoned branch" || m.Text == "Old answer" {
			sawAbandoned++
		}
		if strings.Contains(m.Text, "<task-notification>a > b</task-notification>") {
			taskNotes++
		}
	}
	if sawCitation != 1 || sawNarration != 1 || sawAbandoned != 0 || taskNotes != 1 {
		t.Fatalf("shared parsing mismatch: citation=%d narration=%d abandoned=%d taskNotes=%d msgs=%+v", sawCitation, sawNarration, sawAbandoned, taskNotes, history.Messages)
	}

	// Scoped weekly usage window & refusal fallback error formatting.
	windows := claudeUsage(object{
		"rate_limits_available": true,
		"rate_limits": object{
			"five_hour":      object{"utilization": 20.0},
			"seven_day":      object{"utilization": 40.0},
			"seven_day_opus": object{"utilization": 55.0},
			"extra_usage":    object{"utilization": 10.0, "is_enabled": true},
		},
	})
	if len(windows) != 4 || windows[2].ID != "seven_day_opus" || windows[3].ID != "extra_usage" {
		t.Fatalf("unexpected scoped claudeUsage windows: %+v", windows)
	}
	ferr := formatClaudeError(object{"errors": []any{"[ede_diagnostic] trace\n404 model_not_found"}}, "model_not_found", false, &claudeRefusalFallback{original: "opus-5", fallback: "sonnet-5"}, "")
	if strings.Contains(ferr.Error(), "[ede_diagnostic]") || !strings.Contains(ferr.Error(), "fallback model") {
		t.Fatalf("unexpected formatted error: %v", ferr)
	}
}

func TestClaudeItemPhasesFromStopReason(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script fixture requires POSIX sh")
	}
	dir := t.TempDir()
	script := filepath.Join(dir, "fake-claude.sh")
	body := `#!/bin/sh
while IFS= read -r line; do
  case "$line" in
    *'"type":"control_request"'*)
      id=$(printf '%s\n' "$line" | sed -n 's/.*"request_id":"\([^"]*\)".*/\1/p')
      printf '{"type":"control_response","response":{"subtype":"success","request_id":"%s","response":{}}}\n' "$id"
      ;;
    *'"type":"user"'*)
      uid=$(printf '%s\n' "$line" | sed -n 's/.*"uuid":"\([^"]*\)".*/\1/p')
      printf '{"type":"system","subtype":"init","session_id":"sess-claude-phase"}\n'
      printf '{"type":"user","uuid":"%s","isReplay":true,"message":{"role":"user","content":"check testflight"}}\n' "$uid"
      printf '{"type":"stream_event","event":{"type":"message_start","message":{"id":"msg-1","model":"claude-opus-4-6"}}}\n'
      printf '{"type":"stream_event","event":{"type":"content_block_start","index":0,"content_block":{"type":"text","text":"Checking..."}}}\n'
      printf '{"type":"stream_event","event":{"type":"content_block_stop","index":0}}\n'
      printf '{"type":"stream_event","event":{"type":"message_delta","delta":{"stop_reason":"tool_use"}}}\n'
      printf '{"type":"assistant","message":{"id":"msg-1","model":"claude-opus-4-6","stop_reason":"tool_use","content":[{"type":"text","text":"Checking..."},{"type":"tool_use","id":"tu-1","name":"Read","input":{"file_path":"Info.plist"}}]}}\n'
      printf '{"type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"tu-1","content":"ok"}]}}\n'
      printf '{"type":"assistant","message":{"id":"msg-2","model":"claude-opus-4-6","stop_reason":"end_turn","content":[{"type":"text","text":"Full TestFlight checklist."}]}}\n'
      printf '{"type":"assistant","message":{"id":"msg-3","model":"claude-opus-4-6","stop_reason":"end_turn","content":[{"type":"text","text":"Background check done; checklist above holds."}]}}\n'
      printf '{"type":"result","subtype":"success","session_id":"sess-claude-phase","result":"Background check done; checklist above holds."}\n'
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
		RunID:    "run-claude-phase",
		Text:     "check testflight",
		Provider: model.Provider{ID: "claude", Type: "claude", Command: script},
		Session: model.Session{
			ID:        "sess-1",
			Scope:     model.Scope{Roots: []model.Root{{ID: "r1", Path: dir}}, PrimaryRootID: "r1"},
			Selection: model.Selection{Provider: "claude", Permission: "full_access"},
		},
		Selection: model.Selection{Provider: "claude", Permission: "full_access"},
		Profile:   model.Profile{Roots: []model.Root{{ID: "r1", Path: dir}}},
	}
	if err := claude(t.Context(), in, sink); err != nil {
		t.Fatalf("claude() error = %v", err)
	}
	if got := sink.byID["msg-1:0"]; got.Phase != model.ItemPhaseCommentary {
		t.Fatalf("msg-1:0 phase = %q, want commentary (%+v)", got.Phase, got)
	}
	if got := sink.byID["msg-2:0"]; got.Phase != model.ItemPhaseFinal {
		t.Fatalf("msg-2:0 phase = %q, want final (%+v)", got.Phase, got)
	}
	if got := sink.byID["msg-3:0"]; got.Phase != model.ItemPhaseFinal {
		t.Fatalf("msg-3:0 phase = %q, want final (%+v)", got.Phase, got)
	}
}

func runFakeClaudeScript(t *testing.T, scriptBody string, in Input) (*recordingSink, error) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell script fixture requires POSIX sh")
	}
	dir := t.TempDir()
	script := filepath.Join(dir, "fake-claude.sh")
	if err := os.WriteFile(script, []byte(scriptBody), 0700); err != nil {
		t.Fatal(err)
	}
	if in.RunID == "" {
		in.RunID = "run-fake-claude"
	}
	if in.Text == "" {
		in.Text = "hello"
	}
	in.Provider = model.Provider{ID: "claude", Type: "claude", Command: script}
	if in.Session.ID == "" {
		in.Session.ID = "sess-fake"
	}
	if len(in.Session.Scope.Roots) == 0 {
		in.Session.Scope = model.Scope{Roots: []model.Root{{ID: "r1", Path: dir}}, PrimaryRootID: "r1"}
	}
	if in.Selection.Provider == "" {
		in.Selection = model.Selection{Provider: "claude", Permission: "full_access"}
	}
	in.Session.Selection = in.Selection
	if len(in.Profile.Roots) == 0 {
		in.Profile.Roots = in.Session.Scope.Roots
	}
	sink := newRecordingSink()
	stateDir := t.TempDir()
	t.Cleanup(func() { EvictRuntimeSessions(stateDir, EvictFilter{All: true}) })
	err := claude(WithStateDir(t.Context(), stateDir), in, sink)
	return sink, err
}

func TestClaudeEmptyAndSilentErrorSuccessResultsFail(t *testing.T) {
	t.Run("empty success result fails", func(t *testing.T) {
		body := `#!/bin/sh
while IFS= read -r line; do
  case "$line" in
    *'"type":"control_request"'*)
      id=$(printf '%s\n' "$line" | sed -n 's/.*"request_id":"\([^"]*\)".*/\1/p')
      printf '{"type":"control_response","response":{"subtype":"success","request_id":"%s","response":{}}}\n' "$id"
      ;;
    *'"type":"user"'*)
      uid=$(printf '%s\n' "$line" | sed -n 's/.*"uuid":"\([^"]*\)".*/\1/p')
      printf '{"type":"system","subtype":"init","session_id":"sess-empty"}\n'
      printf '{"type":"user","uuid":"%s","isReplay":true,"message":{"role":"user","content":"delegate to codex"}}\n' "$uid"
      printf '{"type":"assistant","message":{"id":"msg-1","model":"deepseek-chat","stop_reason":"end_turn","content":[]}}\n'
      printf '{"type":"result","subtype":"success","is_error":false,"session_id":"sess-empty","result":""}\n'
      exit 0
      ;;
  esac
done
`
		_, err := runFakeClaudeScript(t, body, Input{Text: "delegate to codex"})
		if err == nil || !strings.Contains(err.Error(), "empty response") {
			t.Fatalf("expected empty response error, got %v", err)
		}
	})

	t.Run("thinking-only success result fails while preserving reasoning", func(t *testing.T) {
		body := `#!/bin/sh
while IFS= read -r line; do
  case "$line" in
    *'"type":"control_request"'*)
      id=$(printf '%s\n' "$line" | sed -n 's/.*"request_id":"\([^"]*\)".*/\1/p')
      printf '{"type":"control_response","response":{"subtype":"success","request_id":"%s","response":{}}}\n' "$id"
      ;;
    *'"type":"user"'*)
      uid=$(printf '%s\n' "$line" | sed -n 's/.*"uuid":"\([^"]*\)".*/\1/p')
      printf '{"type":"system","subtype":"init","session_id":"sess-think"}\n'
      printf '{"type":"user","uuid":"%s","isReplay":true,"message":{"role":"user","content":"check status"}}\n' "$uid"
      printf '{"type":"assistant","message":{"id":"msg-1","model":"deepseek-reasoner","stop_reason":"end_turn","content":[{"type":"thinking","thinking":"Still thinking..."}]}}\n'
      printf '{"type":"result","subtype":"success","is_error":false,"session_id":"sess-think","result":""}\n'
      exit 0
      ;;
  esac
done
`
		sink, err := runFakeClaudeScript(t, body, Input{Text: "check status"})
		if err == nil || !strings.Contains(err.Error(), "empty response") {
			t.Fatalf("expected empty response error, got %v", err)
		}
		if len(sink.items) != 1 || sink.items[0].Kind != "reasoning" {
			t.Fatalf("expected reasoning item preserved for inspection, got %+v", sink.items)
		}
	})

	t.Run("assistant error or error terminal_reason on subtype success fails", func(t *testing.T) {
		body := `#!/bin/sh
while IFS= read -r line; do
  case "$line" in
    *'"type":"control_request"'*)
      id=$(printf '%s\n' "$line" | sed -n 's/.*"request_id":"\([^"]*\)".*/\1/p')
      printf '{"type":"control_response","response":{"subtype":"success","request_id":"%s","response":{}}}\n' "$id"
      ;;
    *'"type":"user"'*)
      uid=$(printf '%s\n' "$line" | sed -n 's/.*"uuid":"\([^"]*\)".*/\1/p')
      printf '{"type":"system","subtype":"init","session_id":"sess-err"}\n'
      printf '{"type":"user","uuid":"%s","isReplay":true,"message":{"role":"user","content":"run task"}}\n' "$uid"
      printf '{"type":"assistant","error":"server_error","message":{"id":"msg-1","model":"deepseek-chat","content":[]}}\n'
      printf '{"type":"result","subtype":"success","is_error":false,"session_id":"sess-err","result":""}\n'
      exit 0
      ;;
  esac
done
`
		_, err := runFakeClaudeScript(t, body, Input{Text: "run task"})
		if err == nil || !strings.Contains(err.Error(), "temporarily unavailable") {
			t.Fatalf("expected formatted server_error failure, got %v", err)
		}
	})

	t.Run("slash command with empty result still completes", func(t *testing.T) {
		body := `#!/bin/sh
while IFS= read -r line; do
  case "$line" in
    *'"type":"control_request"'*)
      id=$(printf '%s\n' "$line" | sed -n 's/.*"request_id":"\([^"]*\)".*/\1/p')
      printf '{"type":"control_response","response":{"subtype":"success","request_id":"%s","response":{"commands":[{"name":"context"}]}}}\n' "$id"
      ;;
    *'"type":"user"'*)
      uid=$(printf '%s\n' "$line" | sed -n 's/.*"uuid":"\([^"]*\)".*/\1/p')
      printf '{"type":"system","subtype":"init","session_id":"sess-cmd"}\n'
      printf '{"type":"user","uuid":"%s","isReplay":true,"message":{"role":"user","content":"/context"}}\n' "$uid"
      printf '{"type":"result","subtype":"success","is_error":false,"session_id":"sess-cmd","result":""}\n'
      exit 0
      ;;
  esac
done
`
		_, err := runFakeClaudeScript(t, body, Input{Text: "/context"})
		if err != nil {
			t.Fatalf("expected slash command to succeed, got %v", err)
		}
	})
}

func TestClaudeEmptyAndDuplicateMessageIDsAndResultFallback(t *testing.T) {
	t.Run("empty message IDs across tool call do not overwrite earlier text", func(t *testing.T) {
		body := `#!/bin/sh
while IFS= read -r line; do
  case "$line" in
    *'"type":"control_request"'*)
      id=$(printf '%s\n' "$line" | sed -n 's/.*"request_id":"\([^"]*\)".*/\1/p')
      printf '{"type":"control_response","response":{"subtype":"success","request_id":"%s","response":{}}}\n' "$id"
      ;;
    *'"type":"user"'*)
      uid=$(printf '%s\n' "$line" | sed -n 's/.*"uuid":"\([^"]*\)".*/\1/p')
      printf '{"type":"system","subtype":"init","session_id":"sess-dup-id"}\n'
      printf '{"type":"user","uuid":"%s","isReplay":true,"message":{"role":"user","content":"check a.go"}}\n' "$uid"
      printf '{"type":"stream_event","event":{"type":"message_start","message":{"id":"","model":"deepseek-chat"}}}\n'
      printf '{"type":"stream_event","event":{"type":"content_block_start","index":0,"content_block":{"type":"text","text":"Let me check."}}}\n'
      printf '{"type":"stream_event","event":{"type":"content_block_stop","index":0}}\n'
      printf '{"type":"stream_event","event":{"type":"message_delta","delta":{"stop_reason":"tool_use"}}}\n'
      printf '{"type":"assistant","message":{"id":"","model":"deepseek-chat","stop_reason":"tool_use","content":[{"type":"text","text":"Let me check."},{"type":"tool_use","id":"tu-1","name":"Read","input":{"file_path":"a.go"}}]}}\n'
      printf '{"type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"tu-1","content":"ok"}]}}\n'
      printf '{"type":"stream_event","event":{"type":"message_start","message":{"id":"","model":"deepseek-chat"}}}\n'
      printf '{"type":"stream_event","event":{"type":"content_block_start","index":0,"content_block":{"type":"text","text":"Final answer."}}}\n'
      printf '{"type":"stream_event","event":{"type":"content_block_stop","index":0}}\n'
      printf '{"type":"stream_event","event":{"type":"message_delta","delta":{"stop_reason":"end_turn"}}}\n'
      printf '{"type":"assistant","message":{"id":"","model":"deepseek-chat","stop_reason":"end_turn","content":[{"type":"text","text":"Final answer."}]}}\n'
      printf '{"type":"result","subtype":"success","session_id":"sess-dup-id","result":"Final answer."}\n'
      exit 0
      ;;
  esac
done
`
		sink, err := runFakeClaudeScript(t, body, Input{Text: "check a.go"})
		if err != nil {
			t.Fatalf("claude() error = %v", err)
		}
		if len(sink.items) != 3 {
			t.Fatalf("expected 3 ordered items [commentary, tool, final], got %+v", sink.items)
		}
		if sink.items[0].Kind != "text" || sink.items[0].Text != "Let me check." || sink.items[0].Phase != model.ItemPhaseCommentary {
			t.Fatalf("unexpected item[0]: %+v", sink.items[0])
		}
		if sink.items[1].Kind != "tool" {
			t.Fatalf("unexpected item[1]: %+v", sink.items[1])
		}
		if sink.items[2].Kind != "text" || sink.items[2].Text != "Final answer." || sink.items[2].Phase != model.ItemPhaseFinal {
			t.Fatalf("unexpected item[2]: %+v", sink.items[2])
		}
	})

	t.Run("result fallback emits final answer when only commentary preceded tool", func(t *testing.T) {
		body := `#!/bin/sh
while IFS= read -r line; do
  case "$line" in
    *'"type":"control_request"'*)
      id=$(printf '%s\n' "$line" | sed -n 's/.*"request_id":"\([^"]*\)".*/\1/p')
      printf '{"type":"control_response","response":{"subtype":"success","request_id":"%s","response":{}}}\n' "$id"
      ;;
    *'"type":"user"'*)
      uid=$(printf '%s\n' "$line" | sed -n 's/.*"uuid":"\([^"]*\)".*/\1/p')
      printf '{"type":"system","subtype":"init","session_id":"sess-res-fb"}\n'
      printf '{"type":"user","uuid":"%s","isReplay":true,"message":{"role":"user","content":"check a.go"}}\n' "$uid"
      printf '{"type":"assistant","message":{"id":"msg-1","model":"deepseek-chat","stop_reason":"tool_use","content":[{"type":"text","text":"Working..."},{"type":"tool_use","id":"tu-1","name":"Read","input":{"file_path":"a.go"}}]}}\n'
      printf '{"type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"tu-1","content":"ok"}]}}\n'
      printf '{"type":"result","subtype":"success","session_id":"sess-res-fb","result":"Recovered from result field."}\n'
      exit 0
      ;;
  esac
done
`
		sink, err := runFakeClaudeScript(t, body, Input{Text: "check a.go"})
		if err != nil {
			t.Fatalf("claude() error = %v", err)
		}
		last := sink.items[len(sink.items)-1]
		if last.Kind != "text" || last.Phase != model.ItemPhaseFinal || last.Text != "Recovered from result field." {
			t.Fatalf("expected final result fallback item, got %+v", sink.items)
		}
	})
}

func TestClaudeReusedResidentIgnoresStaleResultBeforeReplay(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script fixture requires POSIX sh")
	}
	dir := t.TempDir()
	script := filepath.Join(dir, "fake-claude-resident.sh")
	body := `#!/bin/sh
turn=0
while IFS= read -r line; do
  case "$line" in
    *'"type":"control_request"'*)
      id=$(printf '%s\n' "$line" | sed -n 's/.*"request_id":"\([^"]*\)".*/\1/p')
      printf '{"type":"control_response","response":{"subtype":"success","request_id":"%s","response":{}}}\n' "$id"
      ;;
    *'"type":"user"'*)
      turn=$((turn + 1))
      uid=$(printf '%s\n' "$line" | sed -n 's/.*"uuid":"\([^"]*\)".*/\1/p')
      if [ "$turn" -eq 1 ]; then
        printf '{"type":"system","subtype":"init","session_id":"11111111-2222-4333-8444-555555555555"}\n'
        printf '{"type":"user","uuid":"%s","isReplay":true,"message":{"role":"user","content":"turn 1"}}\n' "$uid"
        printf '{"type":"assistant","message":{"id":"m1","model":"deepseek-chat","stop_reason":"end_turn","content":[{"type":"text","text":"Reply 1"}]}}\n'
        printf '{"type":"result","subtype":"success","session_id":"11111111-2222-4333-8444-555555555555","result":"Reply 1"}\n'
      else
        # Emit a stale empty result BEFORE echoing isReplay for turn 2.
        printf '{"type":"result","subtype":"success","session_id":"11111111-2222-4333-8444-555555555555","result":""}\n'
        printf '{"type":"user","uuid":"%s","isReplay":true,"message":{"role":"user","content":"turn 2"}}\n' "$uid"
        printf '{"type":"assistant","message":{"id":"m2","model":"deepseek-chat","stop_reason":"end_turn","content":[{"type":"text","text":"Reply 2"}]}}\n'
        printf '{"type":"result","subtype":"success","session_id":"11111111-2222-4333-8444-555555555555","result":"Reply 2"}\n'
      fi
      ;;
  esac
done
`
	if err := os.WriteFile(script, []byte(body), 0700); err != nil {
		t.Fatal(err)
	}
	stateDir := t.TempDir()
	t.Cleanup(func() { EvictRuntimeSessions(stateDir, EvictFilter{All: true}) })
	ctx := WithStateDir(t.Context(), stateDir)

	base := Input{
		Provider: model.Provider{ID: "claude", Type: "claude", Command: script},
		Session: model.Session{
			ID:        "sess-stale-res",
			Scope:     model.Scope{Roots: []model.Root{{ID: "r1", Path: dir}}, PrimaryRootID: "r1"},
			Selection: model.Selection{Provider: "claude", Permission: "full_access"},
		},
		Selection: model.Selection{Provider: "claude", Permission: "full_access"},
		Profile:   model.Profile{Roots: []model.Root{{ID: "r1", Path: dir}}},
	}

	in1 := base
	in1.RunID = "run-1"
	in1.Text = "turn 1"
	sink1 := newRecordingSink()
	if err := claude(ctx, in1, sink1); err != nil {
		t.Fatalf("turn 1 error = %v", err)
	}

	in2 := base
	in2.RunID = "run-2"
	in2.Text = "turn 2"
	in2.Session.NativeID = "11111111-2222-4333-8444-555555555555"
	sink2 := newRecordingSink()
	if err := claude(ctx, in2, sink2); err != nil {
		t.Fatalf("turn 2 error = %v", err)
	}
	if len(sink2.items) != 1 || sink2.items[0].Text != "Reply 2" {
		t.Fatalf("expected turn 2 to ignore stale result and capture Reply 2, got %+v", sink2.items)
	}
}

func TestClaudeColdResumeIgnoresStartupTaskNotificationResult(t *testing.T) {
	body := `#!/bin/sh
while IFS= read -r line; do
  case "$line" in
    *'"type":"control_request"'*)
      id=$(printf '%s\n' "$line" | sed -n 's/.*"request_id":"\([^"]*\)".*/\1/p')
      printf '{"type":"control_response","response":{"subtype":"success","request_id":"%s","response":{}}}\n' "$id"
      ;;
    *'"type":"user"'*)
      uid=$(printf '%s\n' "$line" | sed -n 's/.*"uuid":"\([^"]*\)".*/\1/p')
      printf '{"type":"system","subtype":"init","session_id":"11111111-2222-4333-8444-555555555555"}\n'
      # Simulate a startup task-notification turn finishing BEFORE the CLI replays our user prompt.
      printf '{"type":"system","subtype":"task_notification","task_id":"bg-shell-1","status":"failed","summary":"background shell exited"}\n'
      printf '{"type":"assistant","message":{"id":"synth-1","model":"<synthetic>","stop_reason":"end_turn","content":[{"type":"text","text":"No response requested."}]}}\n'
      printf '{"type":"result","subtype":"success","is_error":false,"session_id":"11111111-2222-4333-8444-555555555555","result":""}\n'
      # Now the CLI dequeues our user input and executes the real turn.
      printf '{"type":"user","uuid":"%s","isReplay":true,"message":{"role":"user","content":"delegate to codex"}}\n' "$uid"
      printf '{"type":"assistant","message":{"id":"real-1","model":"deepseek-chat","stop_reason":"end_turn","content":[{"type":"text","text":"Forwarded to codex and monitoring."}]}}\n'
      printf '{"type":"result","subtype":"success","is_error":false,"session_id":"11111111-2222-4333-8444-555555555555","result":"Forwarded to codex and monitoring."}\n'
      exit 0
      ;;
  esac
done
`
	sink, err := runFakeClaudeScript(t, body, Input{
		RunID: "run-cold-resume",
		Text:  "delegate to codex",
		Session: model.Session{
			ID:       "sess-cold-resume",
			NativeID: "11111111-2222-4333-8444-555555555555",
		},
	})
	if err != nil {
		t.Fatalf("claude() cold resume error = %v", err)
	}
	if len(sink.items) != 1 || sink.items[0].Text != "Forwarded to codex and monitoring." {
		t.Fatalf("expected only the real post-replay reply, got %+v", sink.items)
	}
}
