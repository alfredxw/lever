package httpapi_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"lever/internal/app"
	"lever/internal/cli"
	"lever/internal/model"
	"lever/internal/plugin/builtin/larkx"
	"lever/internal/store"
)

func builtinLarkx(t *testing.T, f *fixture) model.Plugin {
	t.Helper()
	var plugins []model.Plugin
	f.request("GET", "/plugins", nil, 200, &plugins)
	var found model.Plugin
	for _, p := range plugins {
		if p.Manifest.ID == larkx.LegacyID {
			t.Fatal("legacy channel still listed", p)
		}
		if p.Manifest.ID == larkx.PluginID {
			if found.ID != "" {
				t.Fatal("duplicate built-in Larkx installation")
			}
			found = p
		}
	}
	if !found.Builtin || !found.Installed || found.Directory != "" || found.Current != nil || found.Previous != nil {
		t.Fatalf("expected a bundled Larkx installation, got %+v", found)
	}
	return found
}

func TestBuiltinLarkxStartsSignedOut(t *testing.T) {
	f := newUnconfiguredFixture(t)
	p := builtinLarkx(t, f)
	if p.ID != larkx.PluginID || !p.Enabled {
		t.Fatal(p)
	}
	url := "/plugins/" + p.ID
	var view model.PersonalChannelView
	f.request("GET", url+"/channel", nil, 200, &view)
	if view.Settings.Signature != "[Lever](https://github.com/alfredxw/lever)" {
		t.Fatalf("unexpected default reply suffix %q", view.Settings.Signature)
	}
	if larkx.Supported() {
		if view.State != "signedOut" || view.Account != "" {
			t.Fatal(view)
		}
	} else {
		if view.State != "unsupported" {
			t.Fatal(view)
		}
		f.request("POST", url+"/channel/login", map[string]string{"region": "feishu"}, 400, nil)
	}
	if _, err := os.Stat(filepath.Join(f.a.Store.Dir, "personal-channels", p.ID)); !os.IsNotExist(err) {
		t.Fatalf("opening the channel prepared an account or runtime: %v", err)
	}
	f.request("GET", "/plugins/lever.feishu/channel", nil, 404, nil)
	f.request("DELETE", url, nil, 409, nil)

	// A copy of the old directory cannot add a second listener.
	legacyManifest := p.Manifest
	legacyManifest.ID = larkx.LegacyID
	legacyManifest.Contributes.EventSources = nil
	legacyManifest.Contributes.ResourceSources = nil
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "lever-plugin.json"), []byte(store.JSON(legacyManifest)), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "bridge"), nil, 0700); err != nil {
		t.Fatal(err)
	}
	f.request("POST", "/plugins", map[string]string{"directory": dir}, 409, nil)
}

func TestBuiltinLarkxReplySuffixUpgrade(t *testing.T) {
	for _, tc := range []struct{ name, fromVersion, saved, want string }{
		{"0.2.0-stock", "0.2.0", "AI · {agent}", larkx.DefaultSignature},
		{"0.2.0-legacy-homepage", "0.2.0", larkx.LegacyDefaultSignature, larkx.DefaultSignature},
		{"0.4.0-stock-github", "0.4.0", larkx.DefaultSignature, larkx.DefaultSignature},
		{"0.5.0-legacy-homepage", "0.5.0", larkx.LegacyDefaultSignature, larkx.DefaultSignature},
		{"0.6.0-legacy-homepage", "0.6.0", larkx.LegacyDefaultSignature, larkx.DefaultSignature},
		{"0.7.0-legacy-homepage", "0.7.0", larkx.LegacyDefaultSignature, larkx.DefaultSignature},
		{"0.7.0-explicit-ai", "0.7.0", "AI · {agent}", "AI · {agent}"},
		{"0.7.0-custom", "0.7.0", "☕ {agent}", "☕ {agent}"},
		{"0.7.0-disabled", "0.7.0", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newUnconfiguredFixture(t)
			p := builtinLarkx(t, f)
			path := "/plugins/" + p.ID + "/channel"
			var view model.PersonalChannelView
			f.request("GET", path, nil, 200, &view)
			view.Settings.Signature = tc.saved
			f.request("PUT", path, view.Settings, 200, nil)
			if _, err := f.a.Store.DB.Exec(`UPDATE plugins SET data=json_set(data,'$.manifest.version',?) WHERE id=?`, tc.fromVersion, p.ID); err != nil {
				t.Fatal(err)
			}
			restartProviderFixture(t, f)
			f.request("GET", path, nil, 200, &view)
			if view.Settings.Signature != tc.want {
				t.Fatalf("upgraded suffix = %q, want %q", view.Settings.Signature, tc.want)
			}
			if tc.want == larkx.DefaultSignature && tc.saved != larkx.DefaultSignature {
				// The old signature remains a valid explicit choice after the upgrade.
				view.Settings.Signature = tc.saved
				f.request("PUT", path, view.Settings, 200, nil)
				restartProviderFixture(t, f)
				f.request("GET", path, nil, 200, &view)
				if view.Settings.Signature != tc.saved {
					t.Fatal("upgrade ran twice", view.Settings.Signature)
				}
			}
		})
	}
}

func TestBuiltinLarkxSavesMarkdownSuffix(t *testing.T) {
	f := newUnconfiguredFixture(t)
	path := "/plugins/" + builtinLarkx(t, f).ID + "/channel"
	var view model.PersonalChannelView
	f.request("GET", path, nil, 200, &view)
	for _, suffix := range []string{"**{agent}** 🚀\n[项目文档](https://example.com/docs)", "https://example.com", strings.Repeat("🌍", 4000), ""} {
		view.Settings.Signature = suffix
		f.request("PUT", path, view.Settings, 200, nil)
		f.request("GET", path, nil, 200, &view)
		if view.Settings.Signature != suffix {
			t.Fatal("reply suffix did not round trip")
		}
	}
	for _, suffix := range []string{strings.Repeat("🌍", 4001), "bad\x00suffix"} {
		view.Settings.Signature = suffix
		f.request("PUT", path, view.Settings, 400, nil)
	}

	// Outbound sendSignature: nil inherits global Signature, "" disables, custom overrides.
	view.Settings.Signature = larkx.DefaultSignature
	for _, custom := range []string{"[官网](https://alfredxw.github.io/lever/) · {agent}", ""} {
		v := custom
		view.Settings.SendSignature = &v
		f.request("PUT", path, view.Settings, 200, nil)
		f.request("GET", path, nil, 200, &view)
		if view.Settings.SendSignature == nil || *view.Settings.SendSignature != custom {
			t.Fatalf("sendSignature = %v, want %q", view.Settings.SendSignature, custom)
		}
	}
	badSend := "bad\x00send"
	view.Settings.SendSignature = &badSend
	f.request("PUT", path, view.Settings, 400, nil)

	view.Settings.SendSignature = nil
	f.request("PUT", path, view.Settings, 200, nil)
	f.request("GET", path, nil, 200, &view)
	if view.Settings.SendSignature != nil {
		t.Fatalf("expected nil sendSignature when inheriting unified suffix, got %q", *view.Settings.SendSignature)
	}
}

func TestBuiltinLarkxAdoptsLegacyAccount(t *testing.T) {
	f := newFixture(t)
	p := builtinLarkx(t, f)
	agent := f.agent("codex")

	// Emulate an older database, including a prior uninstall and a disabled
	// installation with a paired account that had been listening.
	db := f.a.Store.DB
	if _, err := db.Exec("DELETE FROM plugins WHERE id=?", p.ID); err != nil {
		t.Fatal(err)
	}
	p.ID, p.Manifest.ID, p.Builtin, p.Enabled = app.ID(), larkx.LegacyID, false, false
	p.Directory = filepath.Join(t.TempDir(), "old-checkout")
	p.Current, p.Previous = &model.PluginRelease{Package: "pkg-old"}, &model.PluginRelease{Package: "pkg-older"}
	tombstone := p
	tombstone.ID, tombstone.Installed = app.ID(), false
	if _, err := db.Exec("INSERT INTO plugins(id,data) VALUES(?,?),(?,?)", tombstone.ID, store.JSON(tombstone), p.ID, store.JSON(p)); err != nil {
		t.Fatal(err)
	}
	session := app.ID()
	config := map[string]any{"Region": "lark", "Account": "123", "Session": session, "Listening": true,
		"routes": []model.PersonalChannelRoute{{AgentID: agent.ID, Commands: []string{"/review"}, Enabled: true}}}
	if _, err := db.Exec("INSERT INTO channel_connections(kind,data) VALUES(?,?)", p.ID, store.JSON(config)); err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(f.a.Store.Dir, "personal-channels", p.ID, session)
	if err := os.MkdirAll(home, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "test-account"), []byte("123"), 0600); err != nil {
		t.Fatal(err)
	}
	// Exercise the embedded launcher and all packaged runtime files without
	// contacting Feishu. Only the original session directory has the account.
	python := filepath.Join(t.TempDir(), "python")
	if err := os.WriteFile(python, []byte(`#!/bin/sh
set -eu
test "$1 $2 $3" = "-I -B -u"
test -s "$4" && test -s pyproject.toml && test -s uv.lock || exit 1
test "$5" = listen
printf '{"event":"online","account":"%s","region":"%s"}\n' "$(cat "$LEVER_CHANNEL_HOME/test-account")" "$6"
while test ! -f "$LEVER_CHANNEL_HOME/test-inbox"; do sleep .05; done
printf '{"event":"message","message":{"id":"50","sender":"123","chat":"66","kind":"dm","text":"/review hello","created":%s}}\n' "$(date +%s)"
while IFS= read -r request; do
  id=$(printf '%s' "$request" | sed 's/.*"id":"\([^"]*\)".*/\1/')
  case "$request" in *'"method":"reply"'*) printf '%s' "$request" > "$LEVER_CHANNEL_HOME/test-reply";; esac
  printf '{"id":"%s","status":"ok","remoteId":"51"}\n' "$id"
done
`), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LEVER_LARKX_PYTHON", python)
	restartProviderFixture(t, f)
	adopted := builtinLarkx(t, f)
	if adopted.ID != p.ID || adopted.Enabled {
		t.Fatal("lost installation identity or enablement", adopted)
	}
	url := "/plugins/" + p.ID
	var view model.PersonalChannelView
	f.request("GET", url+"/channel", nil, 200, &view)
	if view.State != "disabled" || view.Account != "123" || view.Settings.Signature != larkx.DefaultSignature ||
		len(view.Settings.Routes) != 1 || view.Settings.Routes[0].AgentID != agent.ID {
		t.Fatal(view)
	}
	f.request("PUT", url, map[string]bool{"enabled": true}, 200, nil)
	restartProviderFixture(t, f)
	if p2 := builtinLarkx(t, f); p2.ID != p.ID || !p2.Enabled {
		t.Fatal(p2)
	}
	if larkx.Supported() {
		if err := os.WriteFile(filepath.Join(home, "test-inbox"), nil, 0600); err != nil {
			t.Fatal(err)
		}
		for deadline := time.Now().Add(8 * time.Second); time.Now().Before(deadline); {
			f.request("GET", url+"/channel", nil, 200, &view)
			if view.State == "online" && view.Region == "lark" && view.Account == "123" && view.Last != nil && view.Last.Status == "sent" {
				var reply struct{ Text, Signature string }
				data, err := os.ReadFile(filepath.Join(home, "test-reply"))
				if err != nil {
					t.Fatal(err)
				}
				if err := json.Unmarshal(data, &reply); err != nil {
					t.Fatal(err)
				}
				if reply.Signature != larkx.DefaultSignature || reply.Text == "" || strings.Contains(reply.Text, reply.Signature) {
					t.Fatalf("body and footer did not reach the adapter separately: %+v", reply)
				}
				var storedPrompt string
				if err := f.a.Store.DB.QueryRow("SELECT COALESCE(json_extract(data,'$.channelPrompt'),'') FROM runs WHERE id=?", view.Last.RunID).Scan(&storedPrompt); err != nil {
					t.Fatal(err)
				}
				if !strings.Contains(storedPrompt, "Lark私聊中的 /review 指令触发") || !strings.Contains(storedPrompt, "自动以当前用户账号直接发送到该私聊") {
					t.Fatalf("expected built-in Lark delivery prompt on adopted turn, got %q", storedPrompt)
				}
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatalf("bundled adapter did not reply from the old account: %+v", view)
	}
}

func TestBuiltinLarkxOutboundCLIAndSuffix(t *testing.T) {
	if !larkx.Supported() {
		t.Skip("Larkx runtime not supported on this platform")
	}
	// Clear ambient agent execution env vars when tests run inside a Lever session.
	t.Setenv("LEVER_AGENT_URL", "")
	t.Setenv("LEVER_EXECUTION_TOKEN", "")

	f := newUnconfiguredFixture(t)
	f.startLocalCLI()
	p := builtinLarkx(t, f)

	// Unauthenticated /agent-cli/larkx/status must reject with 401.
	res, err := http.Get(f.s.URL + "/agent-cli/larkx/status")
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	if res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthenticated /agent-cli/larkx/status, got %d", res.StatusCode)
	}

	runCLI := func(stdin string, args ...string) (string, error) {
		var out, errOut bytes.Buffer
		ok, err := cli.RunWithInput(args, f.a.Store.Dir, strings.NewReader(stdin), &out, &errOut)
		if !ok {
			t.Fatalf("cli did not handle args %v", args)
		}
		return out.String(), err
	}

	// Signed-out status reports default suffix and ready=false.
	rawStatus, err := runCLI("", "larkx", "status")
	if err != nil {
		t.Fatalf("larkx status failed: %v", err)
	}
	var status model.LarkxStatusView
	if err := json.Unmarshal([]byte(rawStatus), &status); err != nil {
		t.Fatal(err)
	}
	if status.Ready || status.State != "signedOut" || status.DefaultSignature != larkx.DefaultSignature ||
		status.SendSignature != larkx.DefaultSignature || status.SendSignatureCustom {
		t.Fatalf("unexpected signed-out status: %+v", status)
	}
	if _, err := runCLI("", "larkx", "send", "--chat", "66", "--text", "hi"); err == nil {
		t.Fatal("expected send to fail while signed out")
	}

	// Bring built-in Larkx online with a fake bridge script that records send requests.
	session := app.ID()
	home := filepath.Join(f.a.Store.Dir, "personal-channels", p.ID, session)
	if err := os.MkdirAll(home, 0700); err != nil {
		t.Fatal(err)
	}
	sendLog := filepath.Join(home, "sent.jsonl")
	cfg := map[string]any{
		"Region":    "feishu",
		"Account":   "123",
		"Session":   session,
		"Listening": true,
		"signature": larkx.DefaultSignature,
		"routes":    []model.PersonalChannelRoute{},
		"chatIds":   []string{},
	}
	if _, err := f.a.Store.DB.Exec("INSERT OR REPLACE INTO channel_connections(kind,data) VALUES(?,?)", p.ID, store.JSON(cfg)); err != nil {
		t.Fatal(err)
	}
	python := filepath.Join(t.TempDir(), "python")
	script := `#!/bin/sh
set -eu
printf '{"event":"online","account":"123","region":"feishu"}\n'
while IFS= read -r request; do
  id=$(printf '%s' "$request" | sed 's/.*"id":"\([^"]*\)".*/\1/')
  case "$request" in
    *'"method":"chats"'*)
      printf '{"id":"%s","status":"ok","chats":[{"chatId":"66","name":"研发群","chatType":"group","updatedAt":1700000000}]}\n' "$id"
      ;;
    *'"method":"search"'*)
      printf '{"id":"%s","status":"ok","items":[{"type":"user","id":"88","name":"Alice","summary":"Platform"}]}\n' "$id"
      ;;
    *'"method":"send"'*)
      printf '%s\n' "$request" >> "$LEVER_CHANNEL_HOME/sent.jsonl"
      case "$request" in
        *'TRIGGER_UNKNOWN'*)
          printf '{"id":"%s","status":"unknown","chat":"66"}\n' "$id"
          ;;
        *'"user":"88"'*)
          printf '{"id":"%s","status":"ok","remoteId":"902","chat":"8800"}\n' "$id"
          ;;
        *)
          printf '{"id":"%s","status":"ok","remoteId":"901","chat":"66"}\n' "$id"
          ;;
      esac
      ;;
    *)
      printf '{"id":"%s","status":"ok"}\n' "$id"
      ;;
  esac
done
`
	if err := os.WriteFile(python, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LEVER_LARKX_PYTHON", python)
	restartProviderFixture(t, f)
	f.startLocalCLI()

	// Wait for worker to report online.
	for deadline := time.Now().Add(8 * time.Second); ; {
		raw, err := runCLI("", "larkx", "status")
		if err == nil && json.Unmarshal([]byte(raw), &status) == nil && status.Ready {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("larkx worker did not come online: %+v err=%v", status, err)
		}
		time.Sleep(25 * time.Millisecond)
	}

	// List chats and search contacts/groups.
	rawChats, err := runCLI("", "larkx", "chats", "--limit", "10")
	if err != nil {
		t.Fatalf("larkx chats failed: %v", err)
	}
	var chats []model.PersonalChannelChatItem
	if err := json.Unmarshal([]byte(rawChats), &chats); err != nil || len(chats) != 1 || chats[0].ChatID != "66" || chats[0].Name != "研发群" {
		t.Fatalf("unexpected chats output: %s err=%v", rawChats, err)
	}

	for _, searchArgs := range [][]string{{"larkx", "search", "--q", "Alice"}, {"larkx", "search", "Alice"}} {
		rawSearch, err := runCLI("", searchArgs...)
		if err != nil {
			t.Fatalf("larkx search %v failed: %v", searchArgs, err)
		}
		var items []model.PersonalChannelSearchItem
		if err := json.Unmarshal([]byte(rawSearch), &items); err != nil || len(items) != 1 || items[0].ID != "88" || items[0].Type != "user" {
			t.Fatalf("unexpected search output: %s err=%v", rawSearch, err)
		}
	}

	// 1. Send with unified default suffix (GitHub URL) + reply-to + in-thread + mention.
	rawSent, err := runCLI("", "larkx", "send", "--chat", "66", "--text", "Hello **world**", "--reply-to", "50", "--in-thread", "--mention", "99:Alice")
	if err != nil {
		t.Fatalf("larkx send failed: %v", err)
	}
	var sent model.PersonalChannelSendResult
	if err := json.Unmarshal([]byte(rawSent), &sent); err != nil {
		t.Fatal(err)
	}
	if sent.Status != "sent" || sent.ChatID != "66" || sent.MessageID != "901" || sent.Signature != larkx.DefaultSignature {
		t.Fatalf("unexpected send result: %+v", sent)
	}

	// 2. Update unified signature with {agent} placeholder and send DM by --user via stdin.
	var view model.PersonalChannelView
	channelPath := "/plugins/" + p.ID + "/channel"
	f.request("GET", channelPath, nil, 200, &view)
	view.Settings.Signature = "[Lever](https://github.com/alfredxw/lever) · {agent}"
	f.request("PUT", channelPath, view.Settings, 200, nil)

	rawSent, err = runCLI("DM via stdin", "larkx", "send", "--user", "88", "--text", "-")
	if err != nil {
		t.Fatalf("larkx send --user failed: %v", err)
	}
	sent = model.PersonalChannelSendResult{}
	if err := json.Unmarshal([]byte(rawSent), &sent); err != nil {
		t.Fatal(err)
	}
	if sent.ChatID != "8800" || sent.MessageID != "902" || sent.Signature != "[Lever](https://github.com/alfredxw/lever) · Lever" {
		t.Fatalf("unexpected DM send result: %+v", sent)
	}

	// 3. Configure independent empty sendSignature ("") to disable suffix on outbound sends only.
	empty := ""
	view.Settings.SendSignature = &empty
	f.request("PUT", channelPath, view.Settings, 200, nil)

	rawStatus, err = runCLI("", "larkx", "status")
	if err != nil {
		t.Fatal(err)
	}
	status = model.LarkxStatusView{}
	if err := json.Unmarshal([]byte(rawStatus), &status); err != nil {
		t.Fatal(err)
	}
	if !status.SendSignatureCustom || status.SendSignature != "" || status.DefaultSignature != view.Settings.Signature {
		t.Fatalf("unexpected custom empty sendSignature status: %+v", status)
	}
	rawSent, err = runCLI("", "larkx", "send", "--chat", "66", "--text", "No suffix")
	if err != nil {
		t.Fatalf("larkx send with empty sendSignature failed: %v", err)
	}
	sent = model.PersonalChannelSendResult{}
	if err := json.Unmarshal([]byte(rawSent), &sent); err != nil {
		t.Fatal(err)
	}
	if sent.Signature != "" {
		t.Fatalf("expected empty signature, got %q", sent.Signature)
	}

	// 4. Configure independent custom sendSignature.
	customOut := "[主页](https://alfredxw.github.io/lever/) · {agent}"
	view.Settings.SendSignature = &customOut
	f.request("PUT", channelPath, view.Settings, 200, nil)
	rawSent, err = runCLI("", "larkx", "send", "--chat", "66", "--text", "Custom suffix")
	if err != nil {
		t.Fatalf("larkx send with custom sendSignature failed: %v", err)
	}
	sent = model.PersonalChannelSendResult{}
	if err := json.Unmarshal([]byte(rawSent), &sent); err != nil {
		t.Fatal(err)
	}
	if sent.Signature != "[主页](https://alfredxw.github.io/lever/) · Lever" {
		t.Fatalf("unexpected custom outbound signature: %+v", sent)
	}

	// 5. Verify recorded bridge payloads.
	data, err := os.ReadFile(sendLog)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != 4 {
		t.Fatalf("expected 4 send requests, got %d: %s", len(lines), string(data))
	}
	var firstReq struct {
		Method    string                         `json:"method"`
		Chat      string                         `json:"chat"`
		ReplyTo   string                         `json:"replyTo"`
		InThread  bool                           `json:"inThread"`
		Text      string                         `json:"text"`
		Signature string                         `json:"signature"`
		Mentions  []model.PersonalChannelMention `json:"mentions"`
	}
	if err := json.Unmarshal([]byte(lines[0]), &firstReq); err != nil {
		t.Fatal(err)
	}
	if firstReq.Method != "send" || firstReq.Chat != "66" || firstReq.ReplyTo != "50" || !firstReq.InThread ||
		firstReq.Signature != larkx.DefaultSignature || len(firstReq.Mentions) != 1 || firstReq.Mentions[0].UserID != "99" || firstReq.Mentions[0].Name != "Alice" {
		t.Fatalf("unexpected first bridge send payload: %+v", firstReq)
	}

	// 6. Ambiguous delivery status must return error and warn not to blindly retry.
	if _, err := runCLI("", "larkx", "send", "--chat", "66", "--text", "TRIGGER_UNKNOWN"); err == nil || !strings.Contains(err.Error(), "unconfirmed") {
		t.Fatalf("expected unconfirmed delivery error, got %v", err)
	}

	// 7. Invalid CLI combinations are rejected locally before touching the bridge.
	if _, err := runCLI("", "larkx", "send", "--chat", "66", "--user", "88", "--text", "conflict"); err == nil {
		t.Fatal("expected error when both --chat and --user are passed")
	}
	if _, err := runCLI("", "larkx", "send", "--chat", "66", "--mention", "badformat", "--text", "hi"); err == nil {
		t.Fatal("expected error for malformed --mention")
	}
}

func TestBuiltinLarkxAgentCLIApprovalAndAgentSubstitution(t *testing.T) {
	if !larkx.Supported() {
		t.Skip("Larkx runtime not supported on this platform")
	}
	t.Setenv("LEVER_AGENT_URL", "")
	t.Setenv("LEVER_EXECUTION_TOKEN", "")

	f := newFixture(t)
	p := builtinLarkx(t, f)

	// Configure a fake online Larkx bridge and unified suffix with {agent}.
	session := app.ID()
	home := filepath.Join(f.a.Store.Dir, "personal-channels", p.ID, session)
	if err := os.MkdirAll(home, 0700); err != nil {
		t.Fatal(err)
	}
	sendLog := filepath.Join(home, "agent-sent.jsonl")
	cfg := map[string]any{
		"Region":    "feishu",
		"Account":   "123",
		"Session":   session,
		"Listening": true,
		"signature": "[Lever](https://github.com/alfredxw/lever) · {agent}",
		"routes":    []model.PersonalChannelRoute{},
		"chatIds":   []string{},
	}
	if _, err := f.a.Store.DB.Exec("INSERT OR REPLACE INTO channel_connections(kind,data) VALUES(?,?)", p.ID, store.JSON(cfg)); err != nil {
		t.Fatal(err)
	}
	python := filepath.Join(t.TempDir(), "python")
	script := `#!/bin/sh
set -eu
printf '{"event":"online","account":"123","region":"feishu"}\n'
while IFS= read -r request; do
  id=$(printf '%s' "$request" | sed 's/.*"id":"\([^"]*\)".*/\1/')
  case "$request" in
    *'"method":"send"'*)
      printf '%s\n' "$request" >> "$LEVER_CHANNEL_HOME/agent-sent.jsonl"
      printf '{"id":"%s","status":"ok","remoteId":"910","chat":"66"}\n' "$id"
      ;;
    *)
      printf '{"id":"%s","status":"ok"}\n' "$id"
      ;;
  esac
done
`
	if err := os.WriteFile(python, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LEVER_LARKX_PYTHON", python)
	restartProviderFixture(t, f)

	// Wait for Larkx online.
	for deadline := time.Now().Add(8 * time.Second); ; {
		var view model.PersonalChannelView
		f.request("GET", "/plugins/"+p.ID+"/channel", nil, 200, &view)
		if view.State == "online" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("larkx did not come online: %+v", view)
		}
		time.Sleep(25 * time.Millisecond)
	}

	// Start an interactive Pi agent (accept_edits -> prompts for approval on CLI writes).
	agent := f.agent("pi")
	agent.Name = "ReleaseBot"
	f.request("PUT", "/agents/"+agent.ID, agent, 200, &agent)
	chat := f.chat(agent)
	active := f.wait(f.send(chat.ID, "topic", "", "[pi-question]").ID, "waiting_user")
	t.Cleanup(func() {
		f.request("POST", "/runs/"+active.ID+"/stop", nil, 200, nil)
	})
	rawToken, err := os.ReadFile(filepath.Join(f.root, "pi-execution-token"))
	token := strings.TrimSpace(string(rawToken))
	if err != nil || token == "" {
		t.Fatalf("Pi runtime did not receive execution token: %v", err)
	}
	t.Setenv("LEVER_AGENT_URL", f.s.URL+"/agent-cli")
	t.Setenv("LEVER_EXECUTION_TOKEN", token)

	runExec := func(args ...string) (string, error) {
		var stdout, stderr bytes.Buffer
		handled, err := cli.RunWithInput(args, f.a.Store.Dir, strings.NewReader(""), &stdout, &stderr)
		if !handled {
			t.Fatalf("CLI did not handle %v", args)
		}
		return stdout.String(), err
	}

	waitApproval := func() model.Request {
		t.Helper()
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
			var ov model.Overview
			f.request("GET", "/overview", nil, 200, &ov)
			for _, r := range ov.Requests {
				if r.RunID == active.ID && r.Status == "pending" && r.Kind == "approval" {
					return r
				}
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatal("expected pending approval card for Agent larkx send")
		return model.Request{}
	}

	// 1. Read-only `lever larkx status` succeeds immediately with no prompt.
	rawStatus, err := runExec("larkx", "status")
	if err != nil || !strings.Contains(rawStatus, `"ready":true`) {
		t.Fatalf("agent larkx status failed: %v %s", err, rawStatus)
	}

	// 2. Denied send does not touch the bridge.
	denyCh := make(chan error, 1)
	go func() {
		_, err := runExec("larkx", "send", "--chat", "66", "--text", "Should be denied")
		denyCh <- err
	}()
	req := waitApproval()
	if req.Title != "Send Feishu/Lark message via Larkx" || !strings.Contains(req.Detail, "Should be denied") || !strings.Contains(req.Detail, "ReleaseBot") {
		t.Fatalf("unexpected approval card: %+v", req)
	}
	f.request("POST", "/requests/"+req.ID+"/answer", model.Answer{Allow: false, OptionID: "deny"}, 200, nil)
	if err := <-denyCh; err == nil {
		t.Fatal("expected denied larkx send to return error")
	}
	if _, err := os.Stat(sendLog); !os.IsNotExist(err) {
		t.Fatal("denied send must not deliver to bridge")
	}

	// 3. Approved send delivers with {agent} replaced by "ReleaseBot".
	allowCh := make(chan struct {
		out string
		err error
	}, 1)
	go func() {
		out, err := runExec("larkx", "send", "--chat", "66", "--text", "Release ready")
		allowCh <- struct {
			out string
			err error
		}{out, err}
	}()
	req = waitApproval()
	f.request("POST", "/requests/"+req.ID+"/answer", model.Answer{Allow: true, OptionID: "allow_once"}, 200, nil)
	got := <-allowCh
	if got.err != nil {
		t.Fatalf("approved larkx send failed: %v", got.err)
	}
	var sent model.PersonalChannelSendResult
	if err := json.Unmarshal([]byte(got.out), &sent); err != nil {
		t.Fatal(err)
	}
	wantSig := "[Lever](https://github.com/alfredxw/lever) · ReleaseBot"
	if sent.Status != "sent" || sent.MessageID != "910" || sent.Signature != wantSig {
		t.Fatalf("unexpected approved agent send result: %+v", sent)
	}
}
