package provider

import (
	"context"
	"encoding/json"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"
	"go.yaml.in/yaml/v3"

	"lever/internal/model"
)

func TestApplyDSHPermissionEnvScrubsAndSetsExplicitMode(t *testing.T) {
	base := []string{
		"PATH=/usr/bin",
		"DSH_PERMISSION_MODE=danger-full-access",
		"dsh_permission_mode=read-only",
		"OTHER=1",
	}

	// Discovery or native mode scrubs inherited/leaked DSH_PERMISSION_MODE.
	scrubbed := applyDSHPermissionEnv(base, "")
	for _, entry := range scrubbed {
		key, _, _ := strings.Cut(entry, "=")
		if strings.EqualFold(key, dshPermissionEnv) {
			t.Fatalf("expected %s to be stripped, got %v", dshPermissionEnv, scrubbed)
		}
	}
	if len(scrubbed) != 2 {
		t.Fatalf("unexpected scrubbed env: %v", scrubbed)
	}

	// Explicit preset replaces any inherited value with the selected preset.
	for _, preset := range []string{dshReadOnly, dshWorkspaceWrite, dshDangerFullAccess} {
		got := applyDSHPermissionEnv(base, preset)
		matches := 0
		for _, entry := range got {
			key, val, _ := strings.Cut(entry, "=")
			if strings.EqualFold(key, dshPermissionEnv) {
				matches++
				if key != dshPermissionEnv || val != preset {
					t.Fatalf("unexpected %s entry %q, want %s=%s", dshPermissionEnv, entry, dshPermissionEnv, preset)
				}
			}
		}
		if matches != 1 {
			t.Fatalf("preset %q: expected exactly 1 %s entry, got %v", preset, dshPermissionEnv, got)
		}
	}
}

func TestWriteDSHPatchCombinesFlashAndPolicyPluginAndCleansUp(t *testing.T) {
	flash := map[string]any{"id": "acp", "config": map[string]any{"provider": "deepseek-official", "model": "deepseek-flash"}}
	patchPath, cleanup, err := writeDSHPatch(flash, dshPreset(dshDangerFullAccess))
	if err != nil {
		t.Fatalf("writeDSHPatch: %v", err)
	}
	dir := filepath.Dir(patchPath)
	raw, err := os.ReadFile(patchPath)
	if err != nil {
		cleanup()
		t.Fatalf("read patch: %v", err)
	}
	var rows []map[string]any
	if err := yaml.Unmarshal(raw, &rows); err != nil {
		cleanup()
		t.Fatalf("unmarshal patch yaml: %v", err)
	}
	if len(rows) != 2 || rows[0]["id"] != "acp" {
		cleanup()
		t.Fatalf("unexpected patch rows: %#v", rows)
	}
	inserts, ok := rows[1]["insert"].([]any)
	if !ok || len(inserts) != 1 {
		cleanup()
		t.Fatalf("expected 1 insert entry, got %#v", rows[1])
	}
	entry, _ := inserts[0].(map[string]any)
	if entry["id"] != "lever-dsh-permission" {
		cleanup()
		t.Fatalf("unexpected plugin entry id: %#v", entry)
	}
	cfg, _ := entry["config"].(map[string]any)
	if cfg["preset"] != dshDangerFullAccess {
		cleanup()
		t.Fatalf("unexpected plugin preset config: %#v", cfg)
	}
	nameURI, _ := entry["name"].(string)
	parsed, err := url.Parse(nameURI)
	if err != nil || parsed.Scheme != "file" {
		cleanup()
		t.Fatalf("expected file:// plugin URI, got %q (%v)", nameURI, err)
	}
	pluginBytes, err := os.ReadFile(filepath.Join(dir, "permission.mjs"))
	if err != nil || !strings.Contains(string(pluginBytes), "permissionPresets") {
		cleanup()
		t.Fatalf("expected embedded permission.mjs in %s: %v", dir, err)
	}

	cleanup()
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("expected temp patch dir %s to be removed, stat err=%v", dir, err)
	}
}

type dshPermissionTestSink struct {
	Sink
	asked []model.Request
	reply model.Answer
}

func (s *dshPermissionTestSink) Ask(_ context.Context, r model.Request) (model.Answer, error) {
	s.asked = append(s.asked, r)
	return s.reply, nil
}

func (s *dshPermissionTestSink) Item(model.Item) error { return nil }

func TestACPPermissionRequestEnrichesIDOnlyToolCallAndAutoApprovesDSHFullAccess(t *testing.T) {
	t.Run("enriches id-only permission card from cached tool_call", func(t *testing.T) {
		sink := &dshPermissionTestSink{
			reply: model.Answer{Allow: true, OptionID: "allow-once"},
		}
		c := &acpRuntime{
			ctx:     t.Context(),
			active:  true,
			session: "sess-1",
			sink:    sink,
			cwd:     "/repo",
			items:   map[string]model.Item{},
			tools: map[string]*acpToolState{
				"call_1": {
					ID:    "call_1",
					Title: "bash",
					Kind:  acp.ToolKindOther,
					RawInput: map[string]any{
						"command":             "ls /outside",
						"justification":       "Need directory listing",
						"sandbox_permissions": "danger-full-access",
					},
				},
			},
		}
		raw, err := json.Marshal(acp.RequestPermissionRequest{
			SessionId: "sess-1",
			ToolCall:  acp.ToolCallUpdate{ToolCallId: "call_1"},
			Options: []acp.PermissionOption{
				{OptionId: "allow-once", Name: "Allow once", Kind: acp.PermissionOptionKindAllowOnce},
				{OptionId: "reject-once", Name: "Reject", Kind: acp.PermissionOptionKindRejectOnce},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		res, reqErr := c.handle(t.Context(), "session/request_permission", raw)
		if reqErr != nil {
			t.Fatalf("unexpected reqErr: %v", reqErr)
		}
		resp, ok := res.(acp.RequestPermissionResponse)
		if !ok || resp.Outcome.Selected == nil || resp.Outcome.Selected.OptionId != "allow-once" {
			t.Fatalf("unexpected response: %#v", res)
		}
		if len(sink.asked) != 1 {
			t.Fatalf("expected 1 ask, got %d", len(sink.asked))
		}
		got := sink.asked[0]
		if got.Title != "bash" {
			t.Fatalf("title = %q, want %q", got.Title, "bash")
		}
		if !strings.Contains(got.Detail, "ls /outside") || !strings.Contains(got.Detail, "Need directory listing") {
			t.Fatalf("detail missing cached tool input: %s", got.Detail)
		}
		if strings.Contains(got.Detail, "toolCallId") {
			t.Fatalf("detail should show tool input instead of raw toolCallId wrapper: %s", got.Detail)
		}
	})

	t.Run("waits for concurrent tool_call update before rendering id-only permission card", func(t *testing.T) {
		sink := &dshPermissionTestSink{
			reply: model.Answer{Allow: true, OptionID: "allow-once"},
		}
		c := &acpRuntime{
			ctx:     t.Context(),
			active:  true,
			session: "sess-1",
			sink:    sink,
			cwd:     "/repo",
			items:   map[string]model.Item{},
			tools:   map[string]*acpToolState{},
		}
		permRaw, err := json.Marshal(acp.RequestPermissionRequest{
			SessionId: "sess-1",
			ToolCall:  acp.ToolCallUpdate{ToolCallId: "call_race"},
			Options: []acp.PermissionOption{
				{OptionId: "allow-once", Name: "Allow once", Kind: acp.PermissionOptionKindAllowOnce},
				{OptionId: "reject-once", Name: "Reject", Kind: acp.PermissionOptionKindRejectOnce},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		updateRaw, err := json.Marshal(map[string]any{
			"sessionId": "sess-1",
			"update": map[string]any{
				"sessionUpdate": "tool_call",
				"toolCallId":    "call_race",
				"title":         "bash",
				"kind":          "other",
				"status":        "in_progress",
				"rawInput": map[string]any{
					"command":       "ls /outside",
					"justification": "Queued notification arrived after request_permission",
				},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		done := make(chan struct{})
		var res any
		var reqErr *acp.RequestError
		go func() {
			defer close(done)
			res, reqErr = c.handle(t.Context(), "session/request_permission", permRaw)
		}()
		// Wait until handle has entered the waiter loop before delivering tool_call.
		deadline := time.Now().Add(time.Second)
		for {
			c.mu.Lock()
			waiting := c.toolUpdated != nil
			c.mu.Unlock()
			if waiting {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("timed out waiting for request_permission to subscribe for tool_call")
			}
			time.Sleep(time.Millisecond)
		}
		if _, uErr := c.handle(t.Context(), "session/update", updateRaw); uErr != nil {
			t.Fatalf("unexpected update err: %v", uErr)
		}
		<-done
		if reqErr != nil {
			t.Fatalf("unexpected reqErr: %v", reqErr)
		}
		resp, ok := res.(acp.RequestPermissionResponse)
		if !ok || resp.Outcome.Selected == nil || resp.Outcome.Selected.OptionId != "allow-once" {
			t.Fatalf("unexpected response: %#v", res)
		}
		if len(sink.asked) != 1 || sink.asked[0].Title != "bash" || !strings.Contains(sink.asked[0].Detail, "ls /outside") {
			t.Fatalf("expected enriched approval after concurrent tool_call, got %+v", sink.asked)
		}
	})

	t.Run("auto-approves fallback permission request under dsh full access without asking", func(t *testing.T) {
		sink := &dshPermissionTestSink{}
		c := &acpRuntime{
			ctx:            t.Context(),
			active:         true,
			session:        "sess-1",
			sink:           sink,
			dshPreset:      dshPreset(dshDangerFullAccess),
			dshAutoApprove: true,
			items:          map[string]model.Item{},
			tools:          map[string]*acpToolState{},
		}
		raw, err := json.Marshal(acp.RequestPermissionRequest{
			SessionId: "sess-1",
			ToolCall:  acp.ToolCallUpdate{ToolCallId: "call_2"},
			Options: []acp.PermissionOption{
				{OptionId: "allow-once", Name: "Allow once", Kind: acp.PermissionOptionKindAllowOnce},
				{OptionId: "reject-once", Name: "Reject", Kind: acp.PermissionOptionKindRejectOnce},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		res, reqErr := c.handle(t.Context(), "session/request_permission", raw)
		if reqErr != nil {
			t.Fatalf("unexpected reqErr: %v", reqErr)
		}
		resp, ok := res.(acp.RequestPermissionResponse)
		if !ok || resp.Outcome.Selected == nil || resp.Outcome.Selected.OptionId != "allow-once" {
			t.Fatalf("expected auto-selected allow-once, got %#v", res)
		}
		if len(sink.asked) != 0 {
			t.Fatalf("expected 0 interactive prompts under dsh full access, got %d", len(sink.asked))
		}
	})
}

func TestACPStateHasMode(t *testing.T) {
	modeCat := acp.SessionConfigOptionCategoryMode
	withConfig := acpState{
		ConfigOptions: []acp.SessionConfigOption{{
			Select: &acp.SessionConfigOptionSelect{
				Id:           "mode",
				Category:     &modeCat,
				CurrentValue: "review-mode",
				Options: acp.SessionConfigSelectOptions{
					Ungrouped: &acp.SessionConfigSelectOptionsUngrouped{
						{Value: "review-mode", Name: "Review"},
						{Value: "build-mode", Name: "Build"},
					},
				},
			},
		}},
	}
	if !withConfig.hasMode("review-mode") || withConfig.hasMode(dshWorkspaceWrite) || withConfig.hasMode("") {
		t.Fatalf("unexpected hasMode results for ConfigOptions state")
	}

	withLegacy := acpState{
		Modes: &acp.SessionModeState{
			CurrentModeId: "review-mode",
			AvailableModes: []acp.SessionMode{
				{Id: "review-mode", Name: "Review"},
			},
		},
	}
	if !withLegacy.hasMode("review-mode") || withLegacy.hasMode(dshWorkspaceWrite) {
		t.Fatalf("unexpected hasMode results for legacy Modes state")
	}
	if (acpState{}).hasMode(dshWorkspaceWrite) {
		t.Fatalf("empty state should not match any mode")
	}
}

func TestLiveDSHDiscoveryAndPermissionSwitch(t *testing.T) {
	if os.Getenv("LEVER_LIVE_DSH") != "1" {
		t.Skip("set LEVER_LIVE_DSH=1 to run against the locally installed dsh CLI")
	}
	for _, disableBridge := range []string{"", "1"} {
		name := "bridge"
		if disableBridge == "1" {
			name = "stock-acp"
		}
		t.Run(name, func(t *testing.T) {
			tmp := t.TempDir()
			dshHome := filepath.Join(tmp, "home")
			ws := filepath.Join(tmp, "ws")
			if err := os.MkdirAll(dshHome, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(ws, 0o700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("DSH_HOME", dshHome)
			t.Setenv("DSH_PERMISSION_MODE", dshDangerFullAccess)
			t.Setenv("LEVER_DSH_DISABLE_BRIDGE", disableBridge)

			cfg := model.Provider{
				ID:       "dsh",
				Type:     "acp",
				PluginID: "lever.dsh",
				Command:  "dsh",
				Args:     []string{"--profile", "acp"},
			}
			cat, err := Discover(t.Context(), cfg, ws)
			if err != nil {
				t.Fatalf("Discover: %v", err)
			}
			if len(cat.Permissions) != 2 || cat.Permissions[0].ID != dshWorkspaceWrite || cat.Permissions[1].ID != dshDangerFullAccess {
				t.Fatalf("unexpected live dsh permissions: %+v", cat.Permissions)
			}
			yolo := ApplyDefaultPermission(cfg, cat, model.DefaultPermissionYOLO)
			if yolo.DefaultPermission != dshDangerFullAccess {
				t.Fatalf("YOLO default = %q, want %q", yolo.DefaultPermission, dshDangerFullAccess)
			}

			c1, err := openDSH(t.Context(), cfg, ws, nil, dshWorkspaceWrite)
			if err != nil {
				t.Fatalf("openDSH(workspace-write): %v", err)
			}
			state1, err := c1.sessionState(t.Context(), ws, "", nil, nil)
			c1.close()
			if err != nil || state1.SessionID == "" {
				t.Fatalf("session/new failed: state=%+v err=%v", state1, err)
			}

			for _, nextMode := range []string{dshDangerFullAccess, dshReadOnly} {
				c2, err := openDSH(t.Context(), cfg, ws, nil, nextMode)
				if err != nil {
					t.Fatalf("openDSH(%s): %v", nextMode, err)
				}
				if c2.dshPreset == nil || c2.dshPreset.id != nextMode || c2.dshAutoApprove != (nextMode == dshDangerFullAccess) {
					c2.close()
					t.Fatalf("openDSH(%s) runtime flags mismatch: preset=%+v auto=%t", nextMode, c2.dshPreset, c2.dshAutoApprove)
				}
				_, err = c2.sessionState(t.Context(), ws, string(state1.SessionID), nil, nil)
				if err == nil {
					_ = c2.conn.SendRequestNoResult(t.Context(), "session/close", acp.CloseSessionRequest{SessionId: state1.SessionID})
				}
				c2.close()
				if err != nil {
					t.Fatalf("session/resume(%s) failed: %v", nextMode, err)
				}
			}

			// Verify persisted session log recorded all three permission presets.
			var combined strings.Builder
			sessionsRoot := filepath.Join(dshHome, "sessions")
			_ = filepath.WalkDir(sessionsRoot, func(path string, d os.DirEntry, err error) error {
				if err != nil || d.IsDir() {
					return nil
				}
				switch {
				case strings.HasSuffix(path, ".jsonl"):
					if b, readErr := os.ReadFile(path); readErr == nil {
						combined.Write(b)
					}
				case strings.HasSuffix(path, ".jsonl.zstd"):
					if out, zErr := exec.Command("zstd", "-dc", path).Output(); zErr == nil {
						combined.Write(out)
					} else if out, nErr := exec.Command("node", "-e", `const fs=require("fs"),z=require("zlib");process.stdout.write(z.zstdDecompressSync(fs.readFileSync(process.argv[1])))`, path).Output(); nErr == nil {
						combined.Write(out)
					}
				}
				return nil
			})
			logText := combined.String()
			if logText == "" {
				t.Fatalf("no persisted session log decoded under %s", sessionsRoot)
			}
			for _, want := range []string{
				`"preset":"workspace-write"`,
				`"preset":"danger-full-access"`,
				`"policy":"never"`,
				`"preset":"read-only"`,
			} {
				if !strings.Contains(logText, want) {
					t.Fatalf("session log missing %s:\n%s", want, logText)
				}
			}
		})
	}
}
