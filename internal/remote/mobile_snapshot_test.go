package remote

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"lever/internal/lanclient"
	"lever/internal/multinode"
	p "lever/internal/remoteproto"
)

func TestRelayMobileRevalidatesOverview(t *testing.T) {
	h, actor, _ := setupPeerTestHost(t, p.AccessChat)
	hostPub, hostKey, _ := ed25519.GenerateKey(rand.Reader)
	ctrlPub, ctrlKey, _ := ed25519.GenerateKey(rand.Reader)
	host := p.Identity{ID: h.App.Store.DeviceID, PublicKey: hostPub}
	ctrl := p.Identity{ID: p.NewID(), PublicKey: ctrlPub}
	st := p.ClientState{
		Direct: true, LANAddr: p.RelayAddrPrefix + host.ID, Key: ctrlKey,
		Membership:  p.Membership{Hub: host, SpaceID: host.ID, DeviceID: ctrl.ID, UserID: "local", Role: p.Controller},
		DirectGrant: p.IssueGrant(p.Grant{HubID: host.ID, SpaceID: host.ID, UserID: "local", Controller: ctrl, Host: host, Policy: 1, Expires: time.Now().Add(time.Hour).Unix()}, hostKey),
	}
	cert, _, err := issueSelfSignedCert(hostKey)
	if err != nil {
		t.Fatal(err)
	}
	type outcome struct{ status, size int }
	outcomes := make(chan outcome, 8)
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !p.Verify(r, ctrlPub, nil, time.Now()) {
			http.Error(w, "signature", 401)
			return
		}
		if r.URL.Path == "/host" {
			_ = json.NewEncoder(w).Encode(p.Device{Identity: host, Node: &p.NodeDescriptor{NodeID: host.ID, PublicKey: hostPub, ProtocolVersion: p.Version, MinCompatibleProtocol: p.Version, Features: []string{p.FeaturePeer}}})
			return
		}
		rec := httptest.NewRecorder()
		h.servePeer(rec, r, actor)
		outcomes <- outcome{rec.Code, rec.Body.Len()}
		for key, val := range rec.Header() {
			w.Header()[key] = val
		}
		w.WriteHeader(rec.Code)
		_, _ = w.Write(rec.Body.Bytes())
	}))
	srv.EnableHTTP2 = true
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{*cert}}
	srv.StartTLS()
	defer srv.Close()
	c := &lanclient.Client{DialCustom: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", srv.Listener.Addr().String())
	}}
	c.SetLANAvailable(false)
	var dir multinode.MobileDirectory
	dir.Refresh(t.Context(), multinode.Accounts{ClientState: st}, c)
	path := "/api/nodes/" + host.ID + "/overview?progress=1"
	read := func(want int) []byte {
		t.Helper()
		raw, _, _, err := dir.Request(t.Context(), "", http.MethodGet, path, "")
		if want == 403 {
			var he *p.HTTPError
			if !errors.As(err, &he) || he.Status != 403 || raw != nil {
				t.Fatalf("denied overview reused snapshot: %v", err)
			}
		} else if err != nil {
			t.Fatal(err)
		}
		select {
		case got := <-outcomes:
			t.Logf("HTTP %d, wire body %d bytes", got.status, got.size)
			if got.status != want || (want == 304 && got.size != 0) {
				t.Errorf("wanted %d, got %+v", want, got)
			}
		default:
			t.Fatal("snapshot was not verified online")
		}
		return raw
	}
	full := read(200)
	if !bytes.Contains(full, []byte("Alpha")) || !bytes.Equal(full, read(304)) {
		t.Fatal("unexpected repeat body")
	}
	// This edit does not advance the event cursor. The actual content must still win.
	if _, err := h.App.Store.DB.Exec("UPDATE agents SET data=json_set(data,'$.name','Updated') WHERE id='agent-a'"); err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(read(200), []byte("Updated")) {
		t.Fatal("missed update")
	}
	if _, err := h.App.Store.DB.Exec("DELETE FROM remote_access"); err != nil {
		t.Fatal(err)
	}
	read(403)
}
