package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"lever/internal/model"
	p "lever/internal/remoteproto"
)

func TestDemoModeEndToEnd(t *testing.T) {
	if !isValidPairLink("leverdevice://pair?demo=1") {
		t.Fatal("expected demo=1 link to be valid")
	}
	if !isValidPairLink("leverdevice://pair?demo=true") {
		t.Fatal("expected demo=true link to be valid")
	}
	if isDemoPairLink("leverdevice://pair?hub=https://example.com&code=ABC") {
		t.Fatal("did not expect hub pair link to be detected as demo")
	}

	c := newCore()
	if err := c.pair("leverdevice://pair?demo=1", "iPhone"); err != nil {
		t.Fatalf("enter demo mode failed: %v", err)
	}
	defer func() { _ = c.unpair("") }()

	if !c.isDemoMode() {
		t.Fatal("expected core to be in demo mode")
	}

	mustReq := func(method, path, body string, out any) {
		t.Helper()
		raw, _, err := c.request(0, method, path, body)
		if err != nil {
			t.Fatalf("%s %s failed: %v", method, path, err)
		}
		if out != nil {
			if err := json.Unmarshal(raw, out); err != nil {
				t.Fatalf("%s %s decode failed: %v (raw=%s)", method, path, err, string(raw))
			}
		}
	}

	// 1. Account & Devices
	var me map[string]any
	mustReq(http.MethodGet, "/api/me", "", &me)
	if me["userId"] != demoUserID {
		t.Fatalf("unexpected /api/me userId: %v", me["userId"])
	}

	var devs []p.Device
	mustReq(http.MethodGet, "/api/spaces/"+demoSpaceID+"/devices", "", &devs)
	if len(devs) != 2 || devs[0].ID != demoNodeID || !devs[0].Online || devs[0].Node == nil {
		t.Fatalf("unexpected demo devices: %+v", devs)
	}

	// 2. Overview with progress & pending requests
	var ov p.NodeOverview
	mustReq(http.MethodGet, "/api/spaces/"+demoSpaceID+"/nodes/"+demoNodeID+"/overview?progress=1", "", &ov)
	if len(ov.Agents) < 3 || len(ov.Chats) < 3 || len(ov.Conversations) < 5 {
		t.Fatalf("unexpected overview counts: agents=%d chats=%d convs=%d", len(ov.Agents), len(ov.Chats), len(ov.Conversations))
	}
	if len(ov.Requests) != 2 {
		t.Fatalf("expected 2 initial pending requests, got %d", len(ov.Requests))
	}

	// 3. Lazy chat history + full run hydration
	var chatView struct {
		model.ChatView
		WindowRunIDs []string `json:"windowRunIds"`
	}
	mustReq(http.MethodGet, "/api/spaces/"+demoSpaceID+"/nodes/"+demoNodeID+"/chats/chat-dev?limit=20&steps=lazy", "", &chatView)
	if len(chatView.Runs) == 0 || chatView.Runs[0].StepCount == 0 {
		t.Fatalf("expected lazy stepCount > 0 on chat-dev first run, got %+v", chatView.Runs)
	}
	var fullRun model.Run
	mustReq(http.MethodGet, "/api/spaces/"+demoSpaceID+"/nodes/"+demoNodeID+"/runs/run-dev-1", "", &fullRun)
	if len(fullRun.Items) < 4 {
		t.Fatalf("expected full run items hydrated, got %d", len(fullRun.Items))
	}

	// 4. Agent topics & session runs
	var topics model.AgentTopicsView
	mustReq(http.MethodGet, "/api/spaces/"+demoSpaceID+"/nodes/"+demoNodeID+"/agents/agent-dev/topics?limit=20&steps=lazy", "", &topics)
	if len(topics.Sessions) < 2 {
		t.Fatalf("expected >= 2 topics for agent-dev, got %d", len(topics.Sessions))
	}

	// 5. Answer pending approval request
	var rc p.Receipt
	mustReq(
		http.MethodPost,
		"/api/spaces/"+demoSpaceID+"/nodes/"+demoNodeID+"/requests/req-dev-approval/answer",
		`{"commandId":"11111111-1111-1111-1111-111111111111","allow":true,"optionId":"allow_once"}`,
		&rc,
	)
	if rc.Status != "applied" {
		t.Fatalf("unexpected approval receipt: %+v", rc)
	}

	// 6. Send a new message and wait for simulated completion
	var sendRc p.Receipt
	mustReq(
		http.MethodPost,
		"/api/spaces/"+demoSpaceID+"/nodes/"+demoNodeID+"/messages",
		`{"commandId":"22222222-2222-2222-2222-222222222222","chatId":"chat-dev","agentId":"agent-dev","operation":"send","text":"Hello Lever demo!"}`,
		&sendRc,
	)
	if sendRc.RunID == "" {
		t.Fatalf("expected runId in send receipt: %+v", sendRc)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		var r model.Run
		mustReq(http.MethodGet, "/api/spaces/"+demoSpaceID+"/nodes/"+demoNodeID+"/runs/"+sendRc.RunID, "", &r)
		if r.Status == "completed" {
			if len(r.Items) == 0 || !strings.Contains(r.Items[len(r.Items)-1].Text, "Demo Mode") {
				t.Fatalf("expected English demo auto-reply, got %+v", r.Items)
			}
			break
		}
		time.Sleep(50 * time.Millisecond)
	}

	// 7. Works & Notes
	var works model.WorksSnapshot
	mustReq(http.MethodGet, "/api/nodes/"+demoNodeID+"/tasks/snapshot", "", &works)
	if len(works.Issues) < 4 || len(works.Notes) < 2 {
		t.Fatalf("unexpected works snapshot: issues=%d notes=%d", len(works.Issues), len(works.Notes))
	}
	var createdIssue model.Issue
	mustReq(http.MethodPost, "/api/nodes/"+demoNodeID+"/tasks/issues", `{"title":"Verify TestFlight demo","priority":"high"}`, &createdIssue)
	if createdIssue.ID == "" || createdIssue.Title != "Verify TestFlight demo" {
		t.Fatalf("unexpected created issue: %+v", createdIssue)
	}
	var note model.TaskNote
	mustReq(http.MethodGet, "/api/nodes/"+demoNodeID+"/tasks/notes/note-demo-release", "", &note)
	if !strings.Contains(note.Markdown, "Release Checklist") {
		t.Fatalf("unexpected demo note content: %+v", note)
	}

	// 8. Automations & Run
	var autoSnap model.AutomationSnapshot
	mustReq(http.MethodGet, "/api/nodes/"+demoNodeID+"/tasks/automation-snapshot", "", &autoSnap)
	if len(autoSnap.Automations) < 2 || len(autoSnap.Runs) < 2 {
		t.Fatalf("unexpected automation snapshot: plans=%d runs=%d", len(autoSnap.Automations), len(autoSnap.Runs))
	}
	var triggered model.AutomationRun
	mustReq(http.MethodPost, "/api/nodes/"+demoNodeID+"/tasks/automations/auto-demo-brief/run", `{}`, &triggered)
	if triggered.ID == "" || triggered.Status != "completed" {
		t.Fatalf("unexpected triggered automation run: %+v", triggered)
	}

	// 9. Workspace files, Git diff, Usage
	var files []model.FileEntry
	mustReq(http.MethodGet, "/api/nodes/"+demoNodeID+"/agents/agent-dev/files", "", &files)
	if len(files) < 3 {
		t.Fatalf("expected root demo files/dirs, got %+v", files)
	}
	var diff model.DiffResult
	mustReq(http.MethodGet, "/api/nodes/"+demoNodeID+"/agents/agent-dev/diff?path=Sources/SyncEngine.swift", "", &diff)
	if !strings.Contains(diff.Patch, "SyncEngine.swift") {
		t.Fatalf("expected diff patch for SyncEngine.swift, got %q", diff.Patch)
	}
	var usage map[string]any
	mustReq(http.MethodGet, "/api/spaces/"+demoSpaceID+"/nodes/"+demoNodeID+"/usage/overview", "", &usage)
	if usage["local"] == nil || usage["subscriptions"] == nil {
		t.Fatalf("unexpected usage overview: %+v", usage)
	}

	// 9b. Cloud & Relay status routes must remain accessible in Demo Mode
	var cloudStatus map[string]any
	mustReq(http.MethodGet, "/native/cloud/status", "", &cloudStatus)
	if _, ok := cloudStatus["signedIn"]; !ok {
		t.Fatalf("expected signedIn field from /native/cloud/status in demo mode, got %+v", cloudStatus)
	}
	var relayCfg map[string]any
	mustReq(http.MethodGet, "/native/relay/config", "", &relayCfg)
	if _, ok := relayCfg["enabled"]; !ok {
		t.Fatalf("expected enabled field from /native/relay/config in demo mode, got %+v", relayCfg)
	}

	// 9c. Topic fork & inherited runs
	var forked struct {
		Session model.Session `json:"session"`
	}
	mustReq(http.MethodPost, "/api/spaces/"+demoSpaceID+"/nodes/"+demoNodeID+"/sessions/sess-dev-main/fork", `{"upToRunId":"run-dev-1"}`, &forked)
	if forked.Session.ID == "" || forked.Session.HandoffFrom == nil || forked.Session.HandoffFrom.SessionID != "sess-dev-main" {
		t.Fatalf("unexpected forked session: %+v", forked.Session)
	}
	var inherited model.InheritedRuns
	mustReq(http.MethodGet, "/api/spaces/"+demoSpaceID+"/nodes/"+demoNodeID+"/sessions/"+forked.Session.ID+"/inherited-runs", "", &inherited)
	if inherited.Total == 0 || len(inherited.Runs) == 0 {
		t.Fatalf("expected inherited runs for forked topic, got %+v", inherited)
	}

	// 9d. Attachment & avatar upload/media + screen-share + friendly comparison notice
	var att model.Attachment
	mustReq(http.MethodPost, "/api/spaces/"+demoSpaceID+"/nodes/"+demoNodeID+"/chats/chat-dev/attachments", `{"name":"hello.txt","data":"aGVsbG8="}`, &att)
	if att.ID == "" || att.Name != "hello.txt" || att.Size != 5 {
		t.Fatalf("unexpected demo attachment: %+v", att)
	}
	attBytes, _, err := c.demoMedia("/api/spaces/" + demoSpaceID + "/nodes/" + demoNodeID + "/attachments/" + att.ID)
	if err != nil || string(attBytes) != "hello" {
		t.Fatalf("demo attachment media fetch failed: err=%v data=%q", err, string(attBytes))
	}
	mustReq(http.MethodDelete, "/api/spaces/"+demoSpaceID+"/nodes/"+demoNodeID+"/attachments/"+att.ID, "", nil)

	var av model.Avatar
	mustReq(http.MethodPost, "/api/spaces/"+demoSpaceID+"/nodes/"+demoNodeID+"/avatars", `{"data":"aW1n"}`, &av)
	if av.Kind != "image" || av.Value == "" {
		t.Fatalf("unexpected demo avatar: %+v", av)
	}
	avBytes, _, err := c.demoMedia("/api/spaces/" + demoSpaceID + "/avatars/" + demoNodeID + "/" + av.Value)
	if err != nil || string(avBytes) != "img" {
		t.Fatalf("demo avatar media fetch failed: err=%v data=%q", err, string(avBytes))
	}

	var screenShare model.ScreenShareStatus
	mustReq(http.MethodGet, "/api/nodes/"+demoNodeID+"/screen-share", "", &screenShare)
	if screenShare.Enabled || screenShare.Port != 5900 {
		t.Fatalf("unexpected demo screen-share status: %+v", screenShare)
	}

	if _, _, err := c.request(0, http.MethodPost, "/api/spaces/"+demoSpaceID+"/nodes/"+demoNodeID+"/comparisons", `{}`); err == nil || strings.Contains(err.Error(), "not found") {
		t.Fatalf("expected friendly Demo Mode message for /comparisons, got %v", err)
	}

	// 10. Exit Demo Mode cleanly
	if err := c.unpair(""); err != nil {
		t.Fatalf("unpair demo failed: %v", err)
	}
	if c.isDemoMode() {
		t.Fatal("expected demo mode to be cleared after unpair")
	}
}

func TestLocaleSwitchAndDemoLocalization(t *testing.T) {
	c := newCore()

	// Default core locale is en-US until explicitly set.
	if got := c.currentLocale(); got != "en-US" {
		t.Fatalf("expected default core locale en-US, got %q", got)
	}

	if err := c.pair("leverdevice://pair?demo=1", "iPhone"); err != nil {
		t.Fatalf("enter demo mode failed: %v", err)
	}
	defer func() { _ = c.unpair("") }()

	// In English mode, demo overview sessions & errors are in English.
	var ovEn p.NodeOverview
	raw, _, err := c.request(0, http.MethodGet, "/api/spaces/"+demoSpaceID+"/nodes/"+demoNodeID+"/overview", "")
	if err != nil {
		t.Fatalf("en overview: %v", err)
	}
	if err := json.Unmarshal(raw, &ovEn); err != nil {
		t.Fatalf("decode en overview: %v", err)
	}
	foundEnMain := false
	for _, conv := range ovEn.Conversations {
		if conv.ID == "sess-dev-main" && conv.Title == "Main Chat" {
			foundEnMain = true
		}
	}
	if !foundEnMain {
		t.Fatalf("expected English Main Chat title in demo overview, got %+v", ovEn.Conversations)
	}

	// Switch to zh-CN via /native/locale.
	locRaw, _, err := c.request(0, http.MethodPost, "/native/locale", `{"locale":"zh-Hans-CN"}`)
	if err != nil {
		t.Fatalf("POST /native/locale zh failed: %v", err)
	}
	if !strings.Contains(string(locRaw), `"zh-CN"`) {
		t.Fatalf("expected normalized zh-CN response, got %s", string(locRaw))
	}

	// Demo state rebuilds in Chinese.
	var ovZh p.NodeOverview
	raw, _, err = c.request(0, http.MethodGet, "/api/spaces/"+demoSpaceID+"/nodes/"+demoNodeID+"/overview", "")
	if err != nil {
		t.Fatalf("zh overview: %v", err)
	}
	if err := json.Unmarshal(raw, &ovZh); err != nil {
		t.Fatalf("decode zh overview: %v", err)
	}
	foundZhMain := false
	for _, conv := range ovZh.Conversations {
		if conv.ID == "sess-dev-main" && conv.Title == "主对话" {
			foundZhMain = true
		}
	}
	if !foundZhMain {
		t.Fatalf("expected Chinese 主对话 title after switching locale, got %+v", ovZh.Conversations)
	}

	// Switch back to en-US.
	locRaw, _, err = c.request(0, http.MethodPost, "/native/locale", `{"locale":"en-GB"}`)
	if err != nil {
		t.Fatalf("POST /native/locale en failed: %v", err)
	}
	if !strings.Contains(string(locRaw), `"en-US"`) {
		t.Fatalf("expected normalized en-US response, got %s", string(locRaw))
	}
}
