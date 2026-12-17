package remote

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"testing"
	"time"

	cgo "github.com/centrifugal/centrifuge-go"
	"lever/internal/app"
	"lever/internal/lanclient"
	"lever/internal/multinode"
	"lever/internal/realtime"
	"lever/internal/relay"
	p "lever/internal/remoteproto"
	"lever/internal/store"
)

func testSSHGateway(t *testing.T, mac, devbox *Host) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	id := devbox.App.Store.DeviceID
	if _, err := mac.ListenPeer("127.0.0.1:0", ""); err != nil {
		t.Fatal(err)
	}
	boot, err := mac.Manage(ctx, Management{Action: "bootstrap", AccessLevel: p.AccessAdmin, IssueTicket: true})
	if err != nil {
		t.Fatal(err)
	}
	params, _, err := p.ParseDirectPairLink(boot.(remoteBootstrapOutput).Ticket.Link)
	if err != nil {
		t.Fatal(err)
	}
	pub, key, _ := ed25519.GenerateKey(nil)
	phone := p.PairInput{Identity: p.Identity{ID: p.NewID(), PublicKey: pub}, Code: params.Code, Name: "Phone", Platform: "ios", Role: p.Controller}
	st, receipt, err := p.PairDirect(ctx, params, phone, key)
	if err != nil {
		t.Fatal(err)
	}
	st.DirectGrant = receipt.Grant
	cfg := CloudConfig{Enabled: true, Registered: true, Endorsed: true, AccountID: "test-account", AccessToken: "test", ControlPlaneURL: "http://127.0.0.1:1"}
	if _, err = mac.App.Store.DB.Exec("INSERT OR REPLACE INTO settings(key,value) VALUES(?,?)", cloudConfigSettingKey, store.JSON(cfg)); err != nil {
		t.Fatal(err)
	}
	if err := mac.setSSHSharing(ctx, id, true); err != nil {
		t.Fatal(err)
	}
	lan := &lanclient.Client{}
	accounts := multinode.Accounts{ClientState: st}
	dir := &multinode.MobileDirectory{}
	if got := dir.Refresh(ctx, accounts, lan); len(got) != 1 {
		t.Fatalf("non-cloud controller saw share: %+v", got)
	}
	if _, err = mac.App.Store.DB.Exec("UPDATE remote_trusted_controllers SET cloud_account_id=? WHERE controller=?", cfg.AccountID, phone.ID); err != nil {
		t.Fatal(err)
	}
	devices := dir.Refresh(ctx, accounts, lan)
	via, ok := dir.SharedPeers()[id]
	if !ok || len(devices) != 2 || devices[1].Route != "via" || !devices[1].Online {
		t.Fatalf("shared node not online: %+v", devices)
	}
	open := func(st p.ClientState, want int, path string) {
		t.Helper()
		res, err := lan.OpenPeer(ctx, st, id, "GET", "/peer/v1/"+path, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != want {
			t.Fatalf("%s: got %d want %d", path, res.StatusCode, want)
		}
	}
	lan.NetworkChanged()
	overview, _, handled, err := dir.Request(ctx, "", "GET", "/api/nodes/"+id+"/overview", "")
	if err != nil || !handled || !bytes.Contains(overview, []byte("ssh-agent")) {
		t.Fatalf("mobile overview: %s %v", overview, err)
	}
	open(via, 200, "overview")
	open(via, 403, "ssh-shares")
	wrong := via
	_, wrong.Key, _ = ed25519.GenerateKey(nil)
	open(wrong, 403, "overview")
	direct := via
	direct.Via = nil
	direct.LANAddr = devbox.lanAddr
	open(direct, 403, "overview")
	target, err := lan.DirectRealtimeTarget(ctx, via, id)
	if err != nil {
		t.Fatal(err)
	}
	client := cgo.NewJsonClient(target.URL, cgo.Config{TLSConfig: target.TLSConfig, NetDialContext: target.DialContext, Proxy: target.Proxy, GetToken: func(_ cgo.ConnectionTokenEvent) (string, error) { return realtime.SignLANToken(target.Grant, via.Key) }})
	defer client.Close()
	ready := make(chan struct{}, 1)
	sub, err := client.NewSubscription("node:" + id + ":overview")
	if err != nil {
		t.Fatal(err)
	}
	sub.OnSubscribed(func(_ cgo.SubscribedEvent) {
		select {
		case ready <- struct{}{}:
		default:
		}
	})
	lost := make(chan struct{}, 1)
	client.OnConnecting(func(_ cgo.ConnectingEvent) {
		select {
		case lost <- struct{}{}:
		default:
		}
	})
	if err = sub.Subscribe(); err != nil {
		t.Fatal(err)
	}
	if err = client.Connect(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ready:
	case <-time.After(6 * time.Second):
		t.Fatal("via realtime subscription timeout")
	}
	select {
	case <-lost:
	default:
	}
	t.Run("desktopRelay", func(t *testing.T) { testViaDesktop(t, mac, id, cfg.AccountID) })
	if err := mac.setSSHSharing(ctx, id, false); err != nil {
		t.Fatal(err)
	}
	select {
	case <-lost:
	case <-time.After(7 * time.Second):
		t.Fatal("active stream survived unsharing")
	}
	if got := dir.Refresh(ctx, accounts, lan); len(got) != 1 {
		t.Fatal("unshared node remains listed")
	}
	if conn, err := lan.OpenSSHStream(ctx, st, "ssh-shares/"+id+"/connect"); err == nil {
		conn.Close()
		t.Fatal("reopened unshared tunnel")
	}
	if _, err := lan.OpenSSHStream(ctx, via, "ssh-shares/"+id+"/connect"); err == nil {
		t.Fatal("nested gateway allowed")
	}
}

func testViaDesktop(t *testing.T, mac *Host, id, account string) {
	ctx := t.Context()
	secret := p.Token()
	srv, err := relay.New(relay.Config{Mode: relay.ModeStandalone, Secret: secret, DropboxDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if err = srv.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer srv.Shutdown(context.Background())
	endpoint, pin, closeRelay := startTestRelayTLS(t, srv)
	defer closeRelay()
	desk, err := app.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer desk.Close()
	win := Start(desk, nil)
	defer win.Close()
	win.lanClient.SetLANAvailable(false)
	for _, h := range []*Host{mac, win} {
		if _, err = h.Manage(ctx, Management{Action: "relay_save", Relay: &RelayConfig{Enabled: true, Endpoint: endpoint, Secret: secret, TLSPin: pin}}); err != nil {
			t.Fatal(err)
		}
		waitUntil(t, 5*time.Second, "relay online", func() bool { return h.relayCloud.RelayStatus(ctx).Online })
	}
	ticket, err := mac.IssueLANTicket(ctx)
	if err != nil {
		t.Fatal(err)
	}
	_, _, macPub, err := mac.relayCloud.hostIdentity(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = win.Manage(ctx, Management{Action: "relay_pair", Cloud: &CloudManageInput{TargetDeviceID: mac.App.Store.DeviceID, TargetHostPub: macPub, Code: ticket.Code, DeviceName: "Mac"}}); err != nil {
		t.Fatal(err)
	}
	if _, err = mac.App.Store.DB.Exec("UPDATE remote_trusted_controllers SET cloud_account_id=? WHERE controller=?", account, desk.Store.DeviceID); err != nil {
		t.Fatal(err)
	}
	win.wakeNode(mac.App.Store.DeviceID)
	waitUntil(t, 8*time.Second, "relay to gateway and via to SSH node", func() bool {
		parent, child := false, false
		for _, n := range win.Nodes() {
			if n.Node.NodeID == mac.App.Store.DeviceID && n.Route == "relay" {
				parent = true
			}
			if n.Node.NodeID == id && n.Route == "via" && n.Node.Online {
				for _, agent := range n.Agents {
					if agent.ID == "ssh-agent" {
						child = true
					}
				}
			}
		}
		return parent && child
	})
}
