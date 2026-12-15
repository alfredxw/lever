package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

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
	devices := directory.Refresh(t.Context(), slots, &lan)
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
		devs := dir.Refresh(ctx, phone, &lan)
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
		devs = dir.Refresh(ctx, phone, &lan)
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
		directory.Refresh(t.Context(), accounts, &lan)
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

func TestPeerAccessChatCapabilities(t *testing.T) {
	ctx := t.Context()
	f := newFixture(t)
	defer f.s.Remote.Close()
	_ = f.agent("codex")

	rawTicket, err := f.s.Remote.Manage(ctx, remote.Management{Action: "lan_ticket"})
	if err != nil {
		t.Fatal(err)
	}
	ticket := rawTicket.(remote.LANTicketResult)
	scope := ticket.Scope
	if _, err := f.s.Remote.Manage(ctx, remote.Management{Scope: scope, Action: "access", AccessLevel: p.AccessChat}); err != nil {
		t.Fatal(err)
	}

	var phone multinode.Accounts
	if err := phone.Pair(ctx, ticket.Link, "Phone", "ios"); err != nil {
		t.Fatal(err)
	}
	var lan lanclient.Client
	var dir multinode.MobileDirectory

	readDesc := func() p.NodeDescriptor {
		t.Helper()
		devs := dir.Refresh(ctx, phone, &lan)
		for _, d := range devs {
			if d.ID == f.a.Store.DeviceID && d.Online && d.Node != nil {
				return *d.Node
			}
		}
		t.Fatalf("direct host descriptor missing: %+v", devs)
		return p.NodeDescriptor{}
	}

	chatDesc := readDesc()
	if chatDesc.AccessLevel != p.AccessChat {
		t.Fatalf("access level = %q, want chat", chatDesc.AccessLevel)
	}
	if chatDesc.Supports(p.FeatureWorks) || chatDesc.Supports(p.FeatureAutomations) {
		t.Fatalf("AccessChat node must not advertise Works/Automations features: %+v", chatDesc.Features)
	}

	if _, err := f.s.Remote.Manage(ctx, remote.Management{Scope: scope, Action: "access", AccessLevel: p.AccessWorkspace}); err != nil {
		t.Fatal(err)
	}
	wsDesc := readDesc()
	if wsDesc.AccessLevel != p.AccessWorkspace || !wsDesc.Supports(p.FeatureWorks) || !wsDesc.Supports(p.FeatureAutomations) {
		t.Fatalf("AccessWorkspace node should advertise Works/Automations: %+v", wsDesc)
	}
}
