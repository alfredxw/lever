package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	"lever/internal/eventstream"
	"lever/internal/hub"
	"lever/internal/lanclient"
	"lever/internal/model"
	"lever/internal/multinode"
	"lever/internal/remote"
	p "lever/internal/remoteproto"
)

// A real xterm connection must belong to the remote Owner. Downgrading the
// Owner must close the already-upgraded socket and reject a fresh handshake.
func checkRemoteTerminal(t *testing.T, owner *fixture, scope model.SharedScope, base string, headers http.Header, jar http.CookieJar) {
	t.Helper()
	grant := func(level p.AccessLevel) {
		t.Helper()
		_, err := owner.s.Remote.Manage(t.Context(), remote.Management{Action: "access", Scope: scope, AccessLevel: level})
		if err != nil {
			t.Fatal(err)
		}
	}
	grant(p.AccessAdmin)
	dialOpts := &websocket.DialOptions{
		HTTPClient: &http.Client{Jar: jar},
		HTTPHeader: headers,
	}
	target := "ws" + strings.TrimPrefix(base, "http") + "?cols=80&rows=24&start=1&terminalId=" + p.NewID()
	dctx1, dcancel1 := context.WithTimeout(t.Context(), 4*time.Second)
	conn, reply, err := websocket.Dial(dctx1, target, dialOpts)
	dcancel1()
	if err != nil {
		if reply != nil {
			defer reply.Body.Close()
			t.Fatalf("terminal handshake %s: %v", reply.Status, err)
		}
		t.Fatal(err)
	}
	conn.SetReadLimit(4 << 20)
	defer conn.CloseNow()
	rctx, rcancel := context.WithTimeout(t.Context(), 8*time.Second)
	for {
		kind, raw, err := conn.Read(rctx)
		if err != nil {
			rcancel()
			t.Fatal(err)
		}
		if kind == websocket.MessageBinary {
			_ = wsjson.Write(rctx, conn, map[string]string{"type": "ack"})
			continue
		}
		var frame struct{ Type, Cwd string }
		if err = json.Unmarshal(raw, &frame); err != nil {
			rcancel()
			t.Fatal(err)
		}
		if frame.Type == "error" {
			rcancel()
			t.Fatalf("terminal refused: %s", raw)
		}
		if frame.Type == "ready" {
			canonical, _ := filepath.EvalSymlinks(owner.root)
			if frame.Cwd != canonical {
				rcancel()
				t.Fatalf("terminal cwd %q want %q", frame.Cwd, owner.root)
			}
			break
		}
	}
	rcancel()
	grant(p.AccessWorkspace)
	wctx, wcancel := context.WithTimeout(t.Context(), 7*time.Second)
	for {
		_, _, err = conn.Read(wctx)
		if err != nil {
			if errors.Is(err, context.DeadlineExceeded) {
				wcancel()
				t.Fatal("live terminal survived permission downgrade")
			}
			break
		}
	}
	wcancel()
	dctx2, dcancel2 := context.WithTimeout(t.Context(), 4*time.Second)
	other, res, err := websocket.Dial(dctx2, target, dialOpts)
	dcancel2()
	if other != nil {
		_ = other.CloseNow()
	}
	if err == nil || res == nil || res.StatusCode != 403 {
		t.Fatalf("downgraded terminal handshake: %v %v", res, err)
	}
	res.Body.Close()
}

func TestPersonalNodeTunnel(t *testing.T) {
	hubDir := t.TempDir()
	h, err := hub.Open(hubDir)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	if err = h.Setup("owner", "personal fixture password"); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(h.Handler(nil))
	defer server.Close()
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar, Timeout: 5 * time.Second}
	call := func(method, path string, body any) (int, []byte) {
		t.Helper()
		raw, _ := json.Marshal(body)
		req, _ := http.NewRequestWithContext(t.Context(), method, server.URL+path, bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		data, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		return resp.StatusCode, data
	}
	expect := func(method, path string, body, out any) {
		t.Helper()
		status, data := call(method, path, body)
		if status != 200 {
			t.Fatalf("%s %s: %d %s", method, path, status, data)
		}
		if out != nil {
			if err := json.Unmarshal(data, out); err != nil {
				t.Fatal(err)
			}
		}
	}
	expect("POST", "/api/login", map[string]string{"name": "owner", "password": "personal fixture password"}, nil)
	var account struct{ Spaces []p.Space }
	expect("GET", "/api/me", nil, &account)
	var ticket struct{ Code string }
	expect("POST", "/api/spaces/"+account.Spaces[0].ID+"/tickets", map[string]string{"role": "workstation"}, &ticket)
	f := newFixture(t)
	agent := f.agent("codex")
	older := f.chat(agent)
	scope, err := remote.PairStore(t.Context(), f.a.Store, remote.PairConfig{Link: "leverdevice://pair?hub=" + url.QueryEscape(server.URL) + "&code=" + ticket.Code, Role: p.Workstation})
	if err != nil {
		t.Fatal(err)
	}
	// Wake the local supervisor as the management entry point normally does.
	f.s.Remote.Close()
	f.s.Remote = remote.Start(f.a, f.s.Works)
	base := "/api/nodes/" + f.a.Store.DeviceID + "/"
	deadline := time.Now().Add(8 * time.Second)
	for {
		status, data := call("GET", base+"overview", nil)
		if status == 200 && strings.Contains(string(data), older.ID) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("owner overview: %d %s", status, data)
		}
		time.Sleep(30 * time.Millisecond)
	}
	checkRemoteTerminal(t, f, scope, server.URL+base+"agents/"+agent.ID+"/terminal", http.Header{"Origin": {server.URL}}, jar)
	t.Run("create and manage an agent on its Owner", func(t *testing.T) {
		manage := func(in remote.Management) {
			t.Helper()
			in.Scope = scope
			if _, err := f.s.Remote.Manage(t.Context(), in); err != nil {
				t.Fatal(err)
			}
		}
		if status, _ := call("POST", base+"agents", map[string]string{"name": "Unauthorized"}); status != 403 {
			t.Fatalf("workspace creation returned %d", status)
		}
		manage(remote.Management{Action: "access", AccessLevel: p.AccessAdmin})
		defer manage(remote.Management{Action: "access", AccessLevel: p.AccessWorkspace})
		manage(remote.Management{Action: "add_browse_root", Path: f.root})
		var roots []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
			Path string `json:"path"`
		}
		expect("GET", base+"fs/browse", nil, &roots)
		if len(roots) != 1 || roots[0].ID == "" || roots[0].Path == "" {
			t.Fatal(roots)
		}
		skill, err := f.a.CreateSkill("peer-test")
		if err != nil {
			t.Fatal(err)
		}
		creation := map[string]any{
			"name": "Remote agent",
			"profile": map[string]any{
				"provider":      "codex",
				"roots":         []map[string]any{{"id": "root", "path": roots[0].Path}},
				"primaryRootId": "root",
				"skills":        []string{skill.Path},
			},
		}
		var created model.Agent
		expect("POST", base+"agents", creation, &created)
		if created.ID == "" || created.Name != "Remote agent" {
			t.Fatal(created)
		}
		var choices []struct {
			ID       string `json:"id"`
			Path     string `json:"path"`
			Selected bool   `json:"selected"`
		}
		expect("GET", base+"skills?agent="+created.ID, nil, &choices)
		selected := false
		for _, c := range choices {
			if c.ID == skill.ID && c.Path == skill.Path && c.Selected {
				selected = true
			}
		}
		if !selected {
			t.Fatal("saved skill missing from remote configuration")
		}
		resource := base + "agents/" + created.ID
		if status, _ := call("PATCH", resource, map[string]any{"updatedAt": created.UpdatedAt, "profile": map[string]any{"skills": []string{p.NewID()}}}); status != 400 {
			t.Fatalf("unknown skill returned %d", status)
		}
		if status, _ := call("PATCH", resource, map[string]string{"updatedAt": "stale", "name": "Lost edit"}); status != 409 {
			t.Fatalf("stale profile returned %d", status)
		}
		var archived model.Agent
		expect("PATCH", resource, map[string]any{"updatedAt": created.UpdatedAt, "name": "Renamed", "archived": true}, &archived)
		if !archived.Archived || archived.Name != "Renamed" {
			t.Fatal(archived)
		}
	})
	var gateway struct {
		Nodes []p.NodeDescriptor
		Chats []model.Chat
	}
	expect("GET", "/api/overview", nil, &gateway)
	if len(gateway.Nodes) != 1 || len(gateway.Chats) != 1 || gateway.Chats[0].NodeID != f.a.Store.DeviceID {
		t.Fatalf("Hub aggregate returned %+v", gateway)
	}
	var view model.ChatView
	expect("GET", base+"chats/"+older.ID+"?limit=1", nil, &view)
	if view.Chat.ID != older.ID {
		t.Fatal(view.Chat)
	}
	send := map[string]string{"commandId": p.NewID(), "chatId": older.ID, "operation": "main", "text": "personal tunnel test"}
	var first, again p.Receipt
	expect("POST", base+"messages", send, &first)
	expect("POST", base+"messages", send, &again)
	if first.RunID == "" || again.RunID != first.RunID {
		t.Fatal(first, again)
	}
	expect("GET", base+"commands/"+send["commandId"], nil, &again)
	f.wait(first.RunID, "completed")
	t.Run("scoped previews and live read cursors", func(t *testing.T) {
		const page = "<p>Owner workspace preview</p>"
		if err := os.WriteFile(filepath.Join(f.root, "preview.html"), []byte(page), 0600); err != nil {
			t.Fatal(err)
		}
		resp, err := client.Get(server.URL + base + "runs/" + first.RunID + "/preview?kind=html&path=preview.html")
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil || resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "text/html" || !strings.Contains(resp.Header.Get("Content-Security-Policy"), "sandbox; default-src 'none'") || string(body) != page {
			t.Fatalf("direct scoped preview %d type=%q policy=%q %s", resp.StatusCode, resp.Header.Get("Content-Type"), resp.Header.Get("Content-Security-Policy"), body)
		}
		iframeReq, _ := http.NewRequest(http.MethodGet, server.URL+base+"runs/"+first.RunID+"/preview?kind=html&path=preview.html", nil)
		iframeReq.Header.Set("Sec-Fetch-Dest", "iframe")
		iframeRes, err := client.Do(iframeReq)
		if err != nil {
			t.Fatal(err)
		}
		iframeBody, err := io.ReadAll(iframeRes.Body)
		iframeRes.Body.Close()
		if err != nil || iframeRes.StatusCode != 200 || !strings.HasPrefix(iframeRes.Request.URL.Path, "/p/") || iframeRes.Header.Get("Content-Type") != "text/html; charset=utf-8" || iframeRes.Header.Get("Content-Security-Policy") != p.IsolatedPreviewSandboxCSP || !strings.Contains(string(iframeBody), page) {
			t.Fatalf("isolated scoped preview %d url=%s type=%q policy=%q %s", iframeRes.StatusCode, iframeRes.Request.URL.String(), iframeRes.Header.Get("Content-Type"), iframeRes.Header.Get("Content-Security-Policy"), iframeBody)
		}
		var index p.NodeOverview
		expect("GET", base+"overview", nil, &index)
		var mark model.ReadMark
		for _, c := range index.Conversations {
			if c.ChatID == older.ID && c.Kind == "main" {
				mark = model.ReadMark{SessionID: c.ID, Sequence: c.UnreadSequence}
			}
		}
		if mark.Sequence <= 0 {
			t.Fatal("completed run did not produce an unread cursor")
		}
		stream, err := client.Get(fmt.Sprintf("%s%sevents?chat=%s&after=%d", server.URL, base, older.ID, index.Cursor))
		if err != nil {
			t.Fatal(err)
		}
		defer stream.Body.Close()
		expect("POST", base+"sessions/read", map[string]any{"items": []model.ReadMark{mark}}, nil)
		seen := false
		_ = eventstream.Consume(t.Context(), stream.Body, func(record eventstream.Record) error {
			var event model.Event
			if json.Unmarshal(record.Data, &event) == nil && event.Type == "conversation-read" && event.ChatID == older.ID && event.SessionID == mark.SessionID && event.ReadSequence == mark.Sequence {
				seen = true
				return io.EOF
			}
			return nil
		})
		if !seen {
			t.Fatal("the second viewer missed the read cursor")
		}
		// Peer pinning updates sessions.activity.pinnedAt, surfaces in overview, and broadcasts an event.
		var pinTarget string
		for _, c := range index.Conversations {
			if c.ChatID == older.ID {
				pinTarget = c.ID
				break
			}
		}
		var afterRead p.NodeOverview
		expect("GET", base+"overview", nil, &afterRead)
		pinStream, err := client.Get(fmt.Sprintf("%s%sevents?chat=%s&after=%d", server.URL, base, older.ID, afterRead.Cursor))
		if err != nil {
			t.Fatal(err)
		}
		defer pinStream.Body.Close()
		const pinTs int64 = 1700000123456
		expect("POST", base+"sessions/pinned", map[string]any{"items": []model.PinMark{{SessionID: pinTarget, PinnedAt: pinTs}}}, nil)
		pinSeen := false
		_ = eventstream.Consume(t.Context(), pinStream.Body, func(record eventstream.Record) error {
			var event model.Event
			if json.Unmarshal(record.Data, &event) == nil && event.Type == "conversation-pinned" && event.ChatID == older.ID && event.SessionID == pinTarget {
				pinSeen = true
				return io.EOF
			}
			return nil
		})
		if !pinSeen {
			t.Fatal("the second viewer missed the pin event")
		}
		var afterPin p.NodeOverview
		expect("GET", base+"overview", nil, &afterPin)
		var gotPin int64
		for _, c := range afterPin.Conversations {
			if c.ID == pinTarget {
				gotPin = c.PinnedAt
			}
		}
		if gotPin != pinTs {
			t.Fatalf("expected overview pinnedAt=%d, got %d", pinTs, gotPin)
		}
		expect("POST", base+"sessions/pinned", map[string]any{"items": []model.PinMark{{SessionID: pinTarget, PinnedAt: 0}}}, nil)
		var afterUnpin p.NodeOverview
		expect("GET", base+"overview", nil, &afterUnpin)
		for _, c := range afterUnpin.Conversations {
			if c.ID == pinTarget && c.PinnedAt != 0 {
				t.Fatalf("expected unpinned overview pinnedAt=0, got %d", c.PinnedAt)
			}
		}
	})
	yes := true
	if _, err = f.s.Remote.Manage(t.Context(), remote.Management{Scope: scope, Action: "access", RequireApproval: &yes}); err != nil {
		t.Fatal(err)
	}
	if status, _ := call("GET", base+"chats/"+older.ID, nil); status != 403 {
		t.Fatal("unapproved browser read a chat", status)
	}
	manual := false
	if _, err = f.s.Remote.Manage(t.Context(), remote.Management{Scope: scope, Action: "access", RequireApproval: &manual}); err != nil {
		t.Fatal(err)
	}
	// Removed ConnectRPC surface must return 404 while online.
	if status, _ := call("POST", base+"rpc/lever.sync.v1.NodeSyncService/GetOverview", map[string]any{}); status != 404 {
		t.Fatalf("removed rpc route returned %d, want 404", status)
	}
	f.s.Remote.Close()
	until := time.Now().Add(5 * time.Second)
	for {
		status, _ := call("GET", base+"overview", nil)
		if status == 503 {
			break
		}
		if time.Now().After(until) {
			t.Fatalf("offline overview returned %d, want 503", status)
		}
		time.Sleep(35 * time.Millisecond)
	}
	if status, _ := call("GET", base+"chats/"+older.ID, nil); status != 503 {
		t.Fatalf("offline chat returned %d, want 503", status)
	}
	if status, _ := call("POST", base+"messages", send); status != 503 {
		t.Fatalf("offline write returned %d", status)
	}
	if status, _ := call("GET", base+"chats/"+older.ID+"?before=1", nil); status != 503 {
		t.Fatalf("older offline page returned %d", status)
	}

}

func TestTwoWorkstationsWithoutHub(t *testing.T) {
	owner := newFixture(t)
	controller := newFixture(t)
	source := controller.agent("codex")
	sourceChat := controller.chat(source)
	agent := owner.agent("codex")
	chat := owner.chat(agent)
	raw, err := owner.s.Remote.Manage(t.Context(), remote.Management{Action: "lan_ticket"})
	if err != nil {
		t.Fatal(err)
	}
	ticket := raw.(remote.LANTicketResult)
	_, err = controller.s.Remote.Manage(t.Context(), remote.Management{Action: "pair", Pair: remote.PairConfig{Link: ticket.Link, Role: p.Workstation}})
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(12 * time.Second)
	for {
		nodes := controller.s.Remote.Nodes()
		if len(nodes) == 1 && nodes[0].Route == "lan" && len(nodes[0].Chats) > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("direct node was not visible: %+v", nodes)
		}
		time.Sleep(40 * time.Millisecond)
	}
	// The single confirmed workstation link authorizes the reverse route too.
	for {
		views := owner.s.Remote.Nodes()
		if len(views) == 1 && len(views[0].Chats) > 0 && views[0].Chats[0].ID == sourceChat.ID {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("reciprocal workstation route missing: %+v", views)
		}
		time.Sleep(40 * time.Millisecond)
	}
	targets, err := controller.s.Remote.ListRemoteTargets(t.Context(), nil)
	if err != nil || len(targets) != 1 || targets[0].AgentID != agent.ID {
		t.Fatalf("direct delegation target: %+v %v", targets, err)
	}
	dscope := model.SharedScope{HubID: targets[0].HubID, SpaceID: targets[0].SpaceID}
	intent := p.Intent{ID: p.NewID(), Kind: "send", DeviceID: owner.a.Store.DeviceID, AgentID: agent.ID, Operation: "main", Text: "read back delegation", Delegation: &p.DelegationOrigin{Depth: 1, MaxDepth: 3, DeviceID: controller.a.Store.DeviceID, AgentID: source.ID, ChatID: sourceChat.ID, SessionID: p.NewID(), RunID: p.NewID(), DelegationID: p.NewID(), Chain: []string{controller.a.Store.DeviceID + ":" + source.ID}}}
	item, err := controller.s.Remote.SubmitRemoteIntent(t.Context(), dscope, intent)
	if err != nil || item.Receipt.RunID == "" {
		t.Fatalf("LAN delegation: %+v %v", item, err)
	}
	turn, _, used, err := controller.s.Remote.ReadRemoteRun(t.Context(), dscope, owner.a.Store.DeviceID, item.Receipt.RunID)
	if !used || err != nil || turn.Input != intent.Text {
		t.Fatalf("native delegate result: %+v %v", turn, err)
	}
	var view model.ChatView
	controller.request("GET", "/nodes/"+owner.a.Store.DeviceID+"/chats/"+chat.ID, nil, 200, &view)
	if view.Chat.ID != chat.ID {
		t.Fatal(view.Chat)
	}
	var receipt p.Receipt
	var aggregate struct{ Nodes []p.NodeDescriptor }
	controller.request("GET", "/overview", nil, 200, &aggregate)
	if len(aggregate.Nodes) != 2 {
		t.Fatalf("aggregated owners %d", len(aggregate.Nodes))
	}
	controller.request("POST", "/nodes/"+owner.a.Store.DeviceID+"/messages", map[string]string{"chatId": chat.ID, "commandId": p.NewID(), "operation": "main", "text": "over LAN"}, 200, &receipt)
	if receipt.ChatID != chat.ID || receipt.RunID == "" {
		t.Fatal(receipt)
	}
	controller.request("GET", "/nodes/"+p.NewID()+"/chats/"+chat.ID, nil, 404, nil)
	scope := model.SharedScope{HubID: owner.a.Store.DeviceID, SpaceID: owner.a.Store.DeviceID}
	base := "/nodes/" + owner.a.Store.DeviceID + "/agents/" + agent.ID + "/"
	checkRemoteTerminal(t, owner, scope, controller.s.URL+"/api"+base+"terminal", http.Header{"Origin": {controller.s.URL}, "Cookie": {"lever_session=" + controller.s.Token}}, nil)
	if err = os.WriteFile(filepath.Join(owner.root, "example.txt"), []byte("available"), 0600); err != nil {
		t.Fatal(err)
	}
	var file model.FileContent
	controller.request("GET", base+"file?root=root&path=example.txt", nil, 200, &file)
	controller.request("PUT", base+"file?root=root&path=example.txt", model.FileWrite{RootPath: agent.Profile.Scope.Roots[0].Path, Version: file.Version, Content: "new"}, 200, &file)
	if file.Content != "new" {
		t.Fatal(file)
	}
	yes := true
	if _, err = owner.s.Remote.Manage(t.Context(), remote.Management{Action: "access", Scope: scope, ReadOnlyFS: &yes}); err != nil {
		t.Fatal(err)
	}
	controller.request("PUT", base+"file?root=root&path=example.txt", model.FileWrite{RootPath: agent.Profile.Scope.Roots[0].Path, Version: file.Version, Content: "forbidden"}, 403, nil)
	if _, err = owner.s.Remote.Manage(t.Context(), remote.Management{Action: "local_only", Operation: "chat", ID: chat.ID, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	controller.request("GET", "/nodes/"+owner.a.Store.DeviceID+"/chats/"+chat.ID, nil, 404, nil)

	recent := owner.chat(agent)
	final := owner.send(recent.ID, "main", "", "available online")
	owner.wait(final.ID, "completed")
	resource := "/nodes/" + owner.a.Store.DeviceID + "/chats/" + recent.ID
	controller.request("GET", resource, nil, 200, &view)
	if len(view.Runs) != 1 || view.Runs[0].ID != final.ID || view.Runs[0].Status != "completed" {
		t.Fatalf("unexpected online chat history: %+v", view.Runs)
	}
	owner.s.Remote.Close()
	// Reopen the controller with the same paired database and no live Owner:
	// offline requests return 503 cleanly without stale peer_local_pages.
	controller.s.Remote.Close()
	controller.s.Remote = remote.Start(controller.a, controller.s.Works)
	defer controller.s.Remote.Close()
	deadline = time.Now().Add(10 * time.Second)
	for {
		views := controller.s.Remote.Nodes()
		if len(views) == 1 && views[0].Route == "" && !views[0].Node.Online {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("controller did not reflect offline peer status")
		}
		time.Sleep(50 * time.Millisecond)
	}
	controller.request("GET", resource+"?limit=1", nil, 503, nil)
	controller.request("GET", "/nodes/"+owner.a.Store.DeviceID+"/chats/"+chat.ID, nil, 503, nil)
	controller.request("POST", "/nodes/"+owner.a.Store.DeviceID+"/messages", map[string]string{"chatId": recent.ID, "commandId": p.NewID(), "operation": "main", "text": "must not queue"}, 503, nil)

}

func TestPhonePairsTwoWorkstations(t *testing.T) {
	var slots multinode.Accounts
	var lan lanclient.Client
	hosts := map[string]model.Chat{}
	for i := 0; i < 2; i++ {
		f := newFixture(t)
		agent := f.agent("codex")
		chat := f.chat(agent)
		hosts[f.a.Store.DeviceID] = chat
		raw, err := f.s.Remote.Manage(t.Context(), remote.Management{Action: "lan_ticket"})
		if err != nil {
			t.Fatal(err)
		}
		if err = slots.Pair(t.Context(), raw.(remote.LANTicketResult).Link, "phone", "ios"); err != nil {
			t.Fatal(err)
		}
	}
	var directory multinode.MobileDirectory
	devices := directory.Refresh(t.Context(), slots, &lan, nil)
	if len(devices) != 2 {
		t.Fatal(devices)
	}
	for _, d := range devices {
		if !d.Online {
			t.Fatal("offline", d.ID)
		}
		body, _ := json.Marshal(map[string]string{"commandId": p.NewID(), "chatId": hosts[d.ID].ID, "operation": "main", "text": fmt.Sprintf("from phone to %s", d.ID)})
		raw, _, ok, err := directory.Request(t.Context(), slots.SpacePath(), "POST", "/api/nodes/"+d.ID+"/messages", string(body))
		var receipt p.Receipt
		if err != nil || !ok || json.Unmarshal(raw, &receipt) != nil || receipt.ChatID != hosts[d.ID].ID {
			t.Fatal(receipt, err)
		}
		checkMobileWorkspace(t, &directory, d.ID, hosts[d.ID])

	}
	peer, err := slots.SelectForRemoval(slots.DirectIDs()[1])
	if err != nil {
		t.Fatal(err)
	}
	if err = multinode.Revoke(t.Context(), &lan, peer); err != nil {
		t.Fatal(err)
	}
	if removed, remaining := slots.Remove(peer); !removed || !remaining || len(slots.DirectIDs()) != 1 || slots.DirectIDs()[0] == peer.Membership.Hub.ID {
		t.Fatal("lost another phone pairing")
	}
	if _, err = lan.HostInfo(t.Context(), peer, peer.Membership.Hub.ID); err == nil {
		t.Fatal("forgotten pairing still authorized by owner")
	}
	if _, err = lan.HostInfo(t.Context(), slots.ClientState, slots.Membership.Hub.ID); err != nil {
		t.Fatal("remaining pairing", err)
	}
	if slots.RemovePrimary() || len(slots.DirectIDs()) != 0 {
		t.Fatal("unpair removed other independent host")
	}
}

func TestManualAddressPairVerifiesKeyTagAndUnifiesPolicy(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	hostID := f.a.Store.DeviceID
	agent := f.agent("codex")

	// Pre-configure local Host policy BEFORE any pairing exists.
	readOnly := true
	if _, err := f.s.Remote.Manage(ctx, remote.Management{Action: "access", AccessLevel: p.AccessChat, ReadOnlyFS: &readOnly}); err != nil {
		t.Fatal(err)
	}
	if f.s.Remote.Paired() {
		t.Fatal("pre-pairing local policy must not mark Host as paired")
	}

	ticket, err := f.s.Remote.IssueLANTicket(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// Tampered public-key tag (simulating LAN MITM / wrong host) must be rejected before sending PIN.
	mitm := newFixture(t)
	mitmTicket, err := mitm.s.Remote.IssueLANTicket(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var phone multinode.Accounts
	if err = phone.Pair(ctx, p.AddressPairLink(mitmTicket.LAN, ticket.Code), "phone", "ios"); err == nil {
		t.Fatal("address pairing accepted mismatched host public key tag")
	}

	// Authentic address + Argon2id key-bound ticket pairs cleanly without QR scan.
	if err = phone.Pair(ctx, p.AddressPairLink(ticket.LAN, ticket.Code), "phone", "ios"); err != nil {
		t.Fatalf("AddressPairLink pair failed: %v", err)
	}
	if !phone.Direct || phone.Origin != "" || phone.Membership.Hub.ID != hostID {
		t.Fatal("phone did not pair directly with the host")
	}
	var lan lanclient.Client
	host, err := lan.HostInfo(ctx, phone.ClientState, hostID)
	if err != nil || !host.Online || host.Node == nil || host.Node.AccessLevel != p.AccessChat || !host.Node.ReadOnlyFS {
		t.Fatalf("expected pre-configured AccessChat + ReadOnlyFS policy after pair: %+v, %v", host.Node, err)
	}
	ovResp, err := lan.OpenPeer(ctx, phone.ClientState, hostID, http.MethodGet, "/peer/v1/overview", nil, nil)
	if err != nil {
		t.Fatalf("paired phone could not read peer overview over LAN: %v", err)
	}
	ovRaw, _ := io.ReadAll(ovResp.Body)
	ovResp.Body.Close()
	if ovResp.StatusCode != 200 || !bytes.Contains(ovRaw, []byte(agent.ID)) {
		t.Fatalf("paired phone could not read the exposed agent over LAN: %d %s", ovResp.StatusCode, ovRaw)
	}
	bindings, err := f.s.Remote.Bindings(ctx)
	if err != nil || len(bindings) != 1 || bindings[0].RequireApproval {
		t.Fatalf("unexpected direct binding state: %+v %v", bindings, err)
	}
}

func TestDirectLANQRPairAutoTrusts(t *testing.T) {
	f := newFixture(t)
	yes := true
	_, err := f.s.Remote.Manage(t.Context(), remote.Management{Action: "access", RequireApproval: &yes})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := f.s.Remote.Manage(t.Context(), remote.Management{Action: "lan_ticket"})
	if err != nil {
		t.Fatal(err)
	}
	ticket := raw.(remote.LANTicketResult)
	candidate, err := p.ProbeLANIdentity(t.Context(), ticket.LAN)
	if err != nil || candidate.ID != f.a.Store.DeviceID || ticket.Fingerprint != p.Fingerprint(candidate.PublicKey) || !p.VerifyLANKeyTag(candidate.PublicKey, ticket.Code) {
		t.Fatalf("manual identity probe: code=%q err=%v", ticket.Code, err)
	}
	var phone multinode.Accounts
	if err = phone.Pair(t.Context(), p.DirectPairLink(ticket.LAN, candidate.ID, candidate.PublicKey, ticket.Code, candidate.Name), "phone", "ios"); err != nil {
		t.Fatal(err)
	}
	var lan lanclient.Client
	host, err := lan.HostInfo(t.Context(), phone.ClientState, candidate.ID)
	if err != nil || !host.Online || host.Node == nil || !host.Node.AccessLevel.Allows(p.AccessChat) || !host.Node.Supports(p.FeaturePushNotices) {
		t.Fatalf("QR paired controller should be immediately trusted without host approval: %+v %v", host.Node, err)
	}
}

func TestDirectLANBidirectionalDisconnect(t *testing.T) {
	t.Run("host revoking phone disconnects phone immediately and allows re-pair", func(t *testing.T) {
		f := newFixture(t)
		ctx := t.Context()
		hostID := f.a.Store.DeviceID
		raw, err := f.s.Remote.Manage(ctx, remote.Management{Action: "lan_ticket"})
		if err != nil {
			t.Fatal(err)
		}
		ticket := raw.(remote.LANTicketResult)
		var phone multinode.Accounts
		if err = phone.Pair(ctx, ticket.Link, "iPhone", "ios"); err != nil {
			t.Fatal(err)
		}
		var lan lanclient.Client
		revokedCh := make(chan p.ClientState, 2)
		var dir multinode.MobileDirectory
		dir.OnRevoked = func(st p.ClientState) { revokedCh <- st }
		devs := dir.Refresh(ctx, phone, &lan, nil)
		if len(devs) != 1 || !devs[0].Online {
			t.Fatalf("expected online direct host before revoke: %+v", devs)
		}

		if _, err = f.s.Remote.Manage(ctx, remote.Management{Action: "untrust", Scope: ticket.Scope, ControllerID: phone.Membership.DeviceID}); err != nil {
			t.Fatal(err)
		}

		// Direct HostInfo must return an authoritative Revoked HTTPError.
		_, err = lan.HostInfo(ctx, phone.ClientState, hostID)
		var he *p.HTTPError
		if !errors.As(err, &he) || he.Status != 403 || !he.Revoked {
			t.Fatalf("expected revoked 403 from HostInfo, got %v", err)
		}

		// MobileDirectory.Refresh must also drop the revoked host and notify OnRevoked.
		devs = dir.Refresh(ctx, phone, &lan, nil)
		if len(devs) != 0 {
			t.Fatalf("expected revoked host removed from directory, got %+v", devs)
		}
		select {
		case st := <-revokedCh:
			if st.Membership.Hub.ID != hostID {
				t.Fatalf("unexpected directory revoked host id: %s", st.Membership.Hub.ID)
			}
		default:
			t.Fatal("MobileDirectory.Refresh did not call OnRevoked")
		}

		// Re-scanning a fresh QR code from the same host updates the existing slot cleanly.
		raw2, err := f.s.Remote.Manage(ctx, remote.Management{Action: "lan_ticket"})
		if err != nil {
			t.Fatal(err)
		}
		if err = phone.Pair(ctx, raw2.(remote.LANTicketResult).Link, "iPhone", "ios"); err != nil {
			t.Fatalf("re-pair after revocation failed: %v", err)
		}
		if len(phone.DirectIDs()) != 1 {
			t.Fatalf("expected single direct host after re-pair, got %v", phone.DirectIDs())
		}
		if host, err := lan.HostInfo(ctx, phone.ClientState, hostID); err != nil || !host.Online {
			t.Fatalf("host offline after re-pair: %+v %v", host, err)
		}
	})

	t.Run("phone unpairing disconnects host even after host port changes", func(t *testing.T) {
		f := newFixture(t)
		ctx := t.Context()
		raw, err := f.s.Remote.Manage(ctx, remote.Management{Action: "lan_ticket"})
		if err != nil {
			t.Fatal(err)
		}
		ticket := raw.(remote.LANTicketResult)
		var phone multinode.Accounts
		if err = phone.Pair(ctx, ticket.Link, "iPhone", "ios"); err != nil {
			t.Fatal(err)
		}

		// Restart Host's LAN listener on a new ephemeral port to simulate desktop restart.
		newAddr, err := f.s.Remote.ListenPeer("127.0.0.1:0", "")
		if err != nil {
			t.Fatal(err)
		}
		lan := lanclient.Client{
			Discover: func(_ context.Context, host string) (string, error) {
				if host == f.a.Store.DeviceID {
					return newAddr, nil
				}
				return "", errors.New("unknown host")
			},
		}
		if err = multinode.Revoke(ctx, &lan, phone.ClientState); err != nil {
			t.Fatal(err)
		}
		var count int
		if err = f.a.Store.DB.QueryRow("SELECT count(*) FROM remote_trusted_controllers WHERE controller=?", phone.Membership.DeviceID).Scan(&count); err != nil || count != 0 {
			t.Fatalf("host still kept phone after phone unpair: count=%d err=%v", count, err)
		}
	})

	t.Run("workstation revoking peer disconnects remote workstation automatically", func(t *testing.T) {
		owner := newFixture(t)
		peer := newFixture(t)
		ctx := t.Context()
		raw, err := owner.s.Remote.Manage(ctx, remote.Management{Action: "lan_ticket"})
		if err != nil {
			t.Fatal(err)
		}
		ticket := raw.(remote.LANTicketResult)
		if _, err = peer.s.Remote.Manage(ctx, remote.Management{Action: "pair", Pair: remote.PairConfig{Link: ticket.Link, Role: p.Workstation}}); err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(10 * time.Second)
		for {
			if len(owner.s.Remote.Nodes()) == 1 && len(peer.s.Remote.Nodes()) == 1 {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("reciprocal workstations did not connect: owner=%d peer=%d", len(owner.s.Remote.Nodes()), len(peer.s.Remote.Nodes()))
			}
			time.Sleep(40 * time.Millisecond)
		}
		// Revoke peer from owner's trusted list: both sides must drop the link.
		if _, err = owner.s.Remote.Manage(ctx, remote.Management{Action: "untrust", Scope: ticket.Scope, ControllerID: peer.a.Store.DeviceID}); err != nil {
			t.Fatal(err)
		}
		deadline = time.Now().Add(10 * time.Second)
		for {
			var ownerPeers, peerPeers int
			_ = owner.a.Store.DB.QueryRow("SELECT count(*) FROM remote_peers").Scan(&ownerPeers)
			_ = peer.a.Store.DB.QueryRow("SELECT count(*) FROM remote_peers").Scan(&peerPeers)
			if ownerPeers == 0 && peerPeers == 0 && len(owner.s.Remote.Nodes()) == 0 && len(peer.s.Remote.Nodes()) == 0 {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("bidirectional workstation disconnect incomplete: ownerPeers=%d peerPeers=%d ownerNodes=%d peerNodes=%d",
					ownerPeers, peerPeers, len(owner.s.Remote.Nodes()), len(peer.s.Remote.Nodes()))
			}
			time.Sleep(40 * time.Millisecond)
		}

		// Re-pair and test offline catch-up: owner drops peer directly from DB (as if peer was offline during revoke).
		raw2, err := owner.s.Remote.Manage(ctx, remote.Management{Action: "lan_ticket"})
		if err != nil {
			t.Fatal(err)
		}
		if _, err = peer.s.Remote.Manage(ctx, remote.Management{Action: "pair", Pair: remote.PairConfig{Link: raw2.(remote.LANTicketResult).Link, Role: p.Workstation}}); err != nil {
			t.Fatal(err)
		}
		deadline = time.Now().Add(10 * time.Second)
		for len(peer.s.Remote.Nodes()) != 1 {
			if time.Now().After(deadline) {
				t.Fatal("re-paired peer did not reconnect")
			}
			time.Sleep(40 * time.Millisecond)
		}
		if _, err = owner.a.Store.DB.Exec("DELETE FROM remote_trusted_controllers WHERE controller=?", peer.a.Store.DeviceID); err != nil {
			t.Fatal(err)
		}
		deadline = time.Now().Add(10 * time.Second)
		for {
			var peerPeers int
			_ = peer.a.Store.DB.QueryRow("SELECT count(*) FROM remote_peers").Scan(&peerPeers)
			if peerPeers == 0 && len(peer.s.Remote.Nodes()) == 0 {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("peer did not auto-disconnect after probing revoked owner: peerPeers=%d nodes=%d", peerPeers, len(peer.s.Remote.Nodes()))
			}
			time.Sleep(50 * time.Millisecond)
		}
	})

	t.Run("hub bidirectional disconnect prunes trusted controller and removes revoked host binding", func(t *testing.T) {
		ctx := t.Context()
		h, err := hub.Open(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		defer h.Close()
		if err = h.Setup("owner", "hub disconnect password"); err != nil {
			t.Fatal(err)
		}
		server := httptest.NewServer(h.Handler(nil))
		defer server.Close()
		jar, _ := cookiejar.New(nil)
		client := &http.Client{Jar: jar, Timeout: 5 * time.Second}
		call := func(method, path string, body, out any) {
			t.Helper()
			raw, _ := json.Marshal(body)
			req, _ := http.NewRequestWithContext(ctx, method, server.URL+path, bytes.NewReader(raw))
			req.Header.Set("Content-Type", "application/json")
			resp, err := client.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			if resp.StatusCode != 200 {
				b, _ := io.ReadAll(resp.Body)
				t.Fatalf("%s %s -> %d: %s", method, path, resp.StatusCode, b)
			}
			if out != nil {
				if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
					t.Fatal(err)
				}
			}
		}
		call("POST", "/api/login", map[string]string{"name": "owner", "password": "hub disconnect password"}, nil)
		var account struct{ Spaces []p.Space }
		call("GET", "/api/me", nil, &account)
		spaceID := account.Spaces[0].ID
		ticket := func(role p.Role) string {
			var v struct{ Code string }
			call("POST", "/api/spaces/"+spaceID+"/tickets", map[string]p.Role{"role": role}, &v)
			return v.Code
		}

		f := newFixture(t)
		scope, err := remote.PairStore(ctx, f.a.Store, remote.PairConfig{Hub: server.URL, Code: ticket(p.Workstation), Role: p.Workstation, Name: "Mac"})
		if err != nil {
			t.Fatal(err)
		}
		f.s.Remote.Close()
		f.s.Remote = remote.Start(f.a, f.s.Works)
		defer f.s.Remote.Close()

		var phone multinode.Accounts
		if err = phone.Pair(ctx, "leverdevice://pair?hub="+url.QueryEscape(server.URL)+"&code="+ticket(p.Controller), "iPhone", "ios"); err != nil {
			t.Fatal(err)
		}
		if _, err = f.s.Remote.Manage(ctx, remote.Management{Action: "trust", Scope: scope, ControllerID: phone.Membership.DeviceID}); err != nil {
			t.Fatal(err)
		}
		// 1. Phone unpairs from Hub -> Host automatically prunes Phone from remote_trusted_controllers.
		var lan lanclient.Client
		if err = multinode.Revoke(ctx, &lan, phone.ClientState); err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(8 * time.Second)
		for {
			var count int
			_ = f.a.Store.DB.QueryRow("SELECT count(*) FROM remote_trusted_controllers WHERE controller=?", phone.Membership.DeviceID).Scan(&count)
			if count == 0 {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("host did not prune hub-revoked phone from remote_trusted_controllers: count=%d", count)
			}
			time.Sleep(50 * time.Millisecond)
		}

		// 2. Hub revokes Host -> Host automatically deletes its revoked Hub membership.
		call("DELETE", "/api/spaces/"+spaceID+"/devices/"+f.a.Store.DeviceID, nil, nil)
		deadline = time.Now().Add(8 * time.Second)
		for {
			bindings, err := f.s.Remote.Bindings(ctx)
			if err == nil && len(bindings) == 0 {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("host kept revoked hub binding: %+v %v", bindings, err)
			}
			time.Sleep(50 * time.Millisecond)
		}
	})

	t.Run("expose and expose_all clear legacy localOnly agents", func(t *testing.T) {
		f := newFixture(t)
		ctx := t.Context()
		a1 := f.agent("codex")
		a2 := f.agent("codex")
		raw, err := f.s.Remote.Manage(ctx, remote.Management{Action: "lan_ticket"})
		if err != nil {
			t.Fatal(err)
		}
		ticket := raw.(remote.LANTicketResult)
		if _, err = f.s.Remote.Manage(ctx, remote.Management{Action: "local_only", Operation: "agent", ID: a1.ID, Enabled: true}); err != nil {
			t.Fatal(err)
		}
		if _, err = f.s.Remote.Manage(ctx, remote.Management{Action: "expose_all", Scope: ticket.Scope, Enabled: false}); err != nil {
			t.Fatal(err)
		}
		if _, err = f.s.Remote.Manage(ctx, remote.Management{Action: "expose", Scope: ticket.Scope, AgentID: a1.ID}); err != nil {
			t.Fatal(err)
		}
		var localOnly bool
		if err = f.a.Store.DB.QueryRow("SELECT coalesce(json_extract(data,'$.localOnly'),0) FROM agents WHERE id=?", a1.ID).Scan(&localOnly); err != nil || localOnly {
			t.Fatalf("expose did not clear localOnly: localOnly=%v err=%v", localOnly, err)
		}
		if _, err = f.s.Remote.Manage(ctx, remote.Management{Action: "local_only", Operation: "agent", ID: a2.ID, Enabled: true}); err != nil {
			t.Fatal(err)
		}
		if _, err = f.s.Remote.Manage(ctx, remote.Management{Action: "expose_all", Scope: ticket.Scope, Enabled: true}); err != nil {
			t.Fatal(err)
		}
		if err = f.a.Store.DB.QueryRow("SELECT coalesce(json_extract(data,'$.localOnly'),0) FROM agents WHERE id=?", a2.ID).Scan(&localOnly); err != nil || localOnly {
			t.Fatalf("expose_all(true) did not clear localOnly: localOnly=%v err=%v", localOnly, err)
		}
	})
}

func checkMobileWorkspace(t *testing.T, directory *multinode.MobileDirectory, node string, chat model.Chat) {
	t.Helper()
	var gateway multinode.MobileWorkspace
	defer gateway.Close()
	link, err := gateway.Open(directory, fstest.MapFS{"hub.html": {Data: []byte("<!doctype html>")}}, node, chat.AgentID, chat.ID)
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(link)
	if err != nil {
		t.Fatal(err)
	}
	secret, _ := url.ParseQuery(u.Fragment)
	base := u.Scheme + "://" + u.Host
	jar, _ := cookiejar.New(nil)
	client := http.Client{Jar: jar, Timeout: 3 * time.Second}
	call := func(method, path, origin string, body any, want int, out any) {
		t.Helper()
		raw, _ := json.Marshal(body)
		req, err := http.NewRequestWithContext(t.Context(), method, base+path, bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if res.StatusCode != want {
			t.Fatalf("%s %s: %s", method, path, res.Status)
		}
		if out != nil {
			if err = json.NewDecoder(res.Body).Decode(out); err != nil {
				t.Fatal(err)
			}
		}
	}
	params := map[string]string{"token": secret.Get("token")}
	path := "/api/nodes/" + node + "/overview"
	call("GET", path, "", nil, 403, nil)
	call("POST", "/api/pair", "https://other.invalid", params, 403, nil)
	call("POST", "/api/pair", base, params, 200, nil)
	call("POST", "/api/pair", base, params, 403, nil)
	var view p.NodeOverview
	call("GET", path, "", nil, 200, &view)
	if view.Node.NodeID != node || len(view.Chats) != 1 || view.Chats[0].ID != chat.ID {
		t.Fatal("workspace routed to a different device")
	}
	call("GET", "/api/nodes/"+p.NewID()+"/overview", "", nil, 403, nil)
}

func TestMobileTerminalSession(t *testing.T) {
	f := newFixture(t)
	agent := f.agent("codex")
	chat := f.chat(agent)
	result, err := f.s.Remote.Manage(t.Context(), remote.Management{Action: "lan_ticket"})
	if err != nil {
		t.Fatal(err)
	}
	ticket := result.(remote.LANTicketResult)
	var accounts multinode.Accounts
	if err = accounts.Pair(t.Context(), ticket.Link, "fixture phone", "ios"); err != nil {
		t.Fatal(err)
	}
	var directory multinode.MobileDirectory
	var lan lanclient.Client
	var gateway multinode.MobileTerminal
	defer gateway.Close()
	args := multinode.TerminalRequest{Node: f.a.Store.DeviceID, Agent: agent.ID, TerminalID: p.NewID(), Cols: 80, Rows: 24}
	grant := func(level p.AccessLevel) {
		t.Helper()
		if _, err := f.s.Remote.Manage(t.Context(), remote.Management{Scope: ticket.Scope, Action: "access", AccessLevel: level}); err != nil {
			t.Fatal(err)
		}
		directory.Refresh(t.Context(), accounts, &lan, nil)
	}
	grant(p.AccessChat)
	if _, err = gateway.Open(&directory, args); err == nil {
		t.Fatal("chat-only node offered a terminal")
	}
	grant(p.AccessAdmin)
	target, err := gateway.Open(&directory, args)
	if err != nil {
		t.Fatal(err)
	}
	rejected := func(header http.Header) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
		defer cancel()
		conn, resp, err := websocket.Dial(ctx, target, &websocket.DialOptions{HTTPHeader: header})
		if conn != nil {
			_ = conn.CloseNow()
		}
		if err == nil || resp == nil || resp.StatusCode != 403 {
			t.Fatalf("unexpected handshake %v", err)
		}
		resp.Body.Close()
	}
	rejected(http.Header{"Origin": {"http://localhost"}})
	dctx, dcancel := context.WithTimeout(t.Context(), 4*time.Second)
	conn, _, err := websocket.Dial(dctx, target, nil)
	dcancel()
	if err != nil {
		t.Fatal(err)
	}
	conn.SetReadLimit(4 << 20)
	defer conn.CloseNow()
	rctx, rcancel := context.WithTimeout(t.Context(), 6*time.Second)
	for {
		kind, data, err := conn.Read(rctx)
		if err != nil {
			rcancel()
			t.Fatal(err)
		}
		if kind == websocket.MessageBinary {
			if err = wsjson.Write(rctx, conn, map[string]string{"type": "ack"}); err != nil {
				rcancel()
				t.Fatal(err)
			}
			continue
		}
		var control struct{ Type, Cwd string }
		if err = json.Unmarshal(data, &control); err != nil {
			rcancel()
			t.Fatal(err)
		}
		if control.Type == "error" {
			rcancel()
			t.Fatalf("terminal not ready: %s", data)
		}
		if control.Type == "ready" {
			root, _ := filepath.EvalSymlinks(f.root)
			if control.Cwd != root {
				rcancel()
				t.Fatal("terminal opened outside the intended agent")
			}
			break
		}
	}
	rcancel()
	rejected(nil)
	// A burst larger than the eight-frame window must drain through ACKs.
	if err = conn.Write(t.Context(), websocket.MessageBinary, []byte("seq 1 50000; printf '\\nLEVER%s\\n' COMPLETE\r")); err != nil {
		t.Fatal(err)
	}
	bctx, bcancel := context.WithTimeout(t.Context(), 12*time.Second)
	var transcript bytes.Buffer
	frames := 0
	for {
		kind, data, err := conn.Read(bctx)
		if err != nil {
			bcancel()
			t.Fatal(err)
		}
		if kind != websocket.MessageBinary {
			continue
		}
		start := max(0, transcript.Len()-24)
		transcript.Write(data)
		frames++
		if err = wsjson.Write(bctx, conn, map[string]string{"type": "ack"}); err != nil {
			bcancel()
			t.Fatal(err)
		}
		if bytes.Contains(transcript.Bytes()[start:], []byte("LEVERCOMPLETE")) {
			break
		}
	}
	bcancel()
	if frames <= 8 || transcript.Len() < 250000 {
		t.Fatalf("incomplete PTY output: %d frames, %d bytes", frames, transcript.Len())
	}
	u, _ := url.Parse(target)
	gateway.CloseHost(u.Host)
	cctx, ccancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer ccancel()
	for {
		_, _, err = conn.Read(cctx)
		if err != nil {
			if errors.Is(err, context.DeadlineExceeded) {
				t.Fatal("closing native proxy left socket open")
			}
			break
		}
	}
	// The binary path must return the original bytes under the same node grant.
	raw := []byte("native attachment fixture")
	attachment := f.upload(chat.ID, "fixture.txt", raw)
	got, _, err := directory.Attachment(t.Context(), args.Node, attachment.ID)
	if err != nil || !bytes.Equal(got, raw) {
		t.Fatalf("attachment round trip: %v", err)
	}
}

func TestPeerPushNoticesAndAccessChatCapabilities(t *testing.T) {
	hubDir := t.TempDir()
	h, err := hub.Open(hubDir)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	if err = h.Setup("owner", "personal fixture password"); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(h.Handler(nil))
	defer server.Close()

	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar, Timeout: 5 * time.Second}
	expect := func(method, path string, body, out any) {
		t.Helper()
		raw, _ := json.Marshal(body)
		req, _ := http.NewRequestWithContext(t.Context(), method, server.URL+path, bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		data, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != 200 {
			t.Fatalf("%s %s: %d %s", method, path, resp.StatusCode, data)
		}
		if out != nil {
			if err := json.Unmarshal(data, out); err != nil {
				t.Fatal(err)
			}
		}
	}

	expect("POST", "/api/login", map[string]string{"name": "owner", "password": "personal fixture password"}, nil)
	var account struct{ Spaces []p.Space }
	expect("GET", "/api/me", nil, &account)
	spaceID := account.Spaces[0].ID

	var ticket struct{ Code string }
	expect("POST", "/api/spaces/"+spaceID+"/tickets", map[string]string{"role": "workstation"}, &ticket)

	f := newFixture(t)
	agent := f.agent("codex")
	exposeAll := true
	scope, err := remote.PairStore(t.Context(), f.a.Store, remote.PairConfig{
		Hub:       server.URL,
		Code:      ticket.Code,
		Role:      p.Workstation,
		Access:    p.AccessChat,
		ExposeAll: &exposeAll,
	})
	if err != nil {
		t.Fatal(err)
	}
	f.s.Remote = remote.Start(f.a, f.s.Works)
	defer f.s.Remote.Close()

	// 1. AccessChat Host must advertise FeaturePushNotices and MUST NOT advertise FeatureWorks / FeatureAutomations.
	waitDescriptor := func(check func(p.NodeDescriptor) bool) p.NodeDescriptor {
		t.Helper()
		deadline := time.Now().Add(8 * time.Second)
		for {
			var devs []p.Device
			expect("GET", "/api/spaces/"+spaceID+"/devices", nil, &devs)
			for _, d := range devs {
				if d.ID == f.a.Store.DeviceID && d.Online && d.Node != nil && check(*d.Node) {
					return *d.Node
				}
			}
			if time.Now().After(deadline) {
				t.Fatalf("descriptor condition not met for %s", f.a.Store.DeviceID)
			}
			time.Sleep(40 * time.Millisecond)
		}
	}
	chatDesc := waitDescriptor(func(n p.NodeDescriptor) bool { return n.AccessLevel == p.AccessChat })
	if !chatDesc.Supports(p.FeaturePushNotices) {
		t.Fatalf("expected FeaturePushNotices on descriptor: %+v", chatDesc.Features)
	}
	if chatDesc.Supports(p.FeatureWorks) || chatDesc.Supports(p.FeatureAutomations) {
		t.Fatalf("AccessChat node must not advertise Works/Automations features: %+v", chatDesc.Features)
	}

	// Upgrading to AccessWorkspace enables Works & Automations feature advertisement.
	if _, err := f.s.Remote.Manage(t.Context(), remote.Management{Scope: scope, Action: "access", AccessLevel: p.AccessWorkspace}); err != nil {
		t.Fatal(err)
	}
	wsDesc := waitDescriptor(func(n p.NodeDescriptor) bool { return n.AccessLevel == p.AccessWorkspace })
	if !wsDesc.Supports(p.FeatureWorks) || !wsDesc.Supports(p.FeatureAutomations) {
		t.Fatalf("AccessWorkspace node should advertise Works/Automations: %+v", wsDesc.Features)
	}

	// 2. Completing a run on Host pushes push_notices directly over Stream #1 and advances last_notice_seq via ACK.
	var seqBefore int64
	if err := f.a.Store.DB.QueryRow("SELECT last_notice_seq FROM remote_memberships WHERE hub=? AND space=?", scope.HubID, scope.SpaceID).Scan(&seqBefore); err != nil {
		t.Fatal(err)
	}
	chat := f.chat(agent)
	run := f.send(chat.ID, "main", "", "finish and notify")
	f.wait(run.ID, "completed")

	deadline := time.Now().Add(8 * time.Second)
	for {
		var seqAfter int64
		if err := f.a.Store.DB.QueryRow("SELECT last_notice_seq FROM remote_memberships WHERE hub=? AND space=?", scope.HubID, scope.SpaceID).Scan(&seqAfter); err == nil && seqAfter > seqBefore {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("Host never received push_notices_ack to advance last_notice_seq beyond %d", seqBefore)
		}
		time.Sleep(50 * time.Millisecond)
	}
}
