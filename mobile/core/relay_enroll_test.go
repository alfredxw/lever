package main

import (
	"context"
	"crypto/tls"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"lever/internal/app"
	"lever/internal/relay"
	"lever/internal/remote"
)

func TestMobileRelayQR(t *testing.T) {
	ctx := t.Context()
	const secret = "test-standalone-secret-very-private"
	r, err := relay.New(relay.Config{Mode: relay.ModeStandalone, Secret: secret})
	if err != nil {
		t.Fatal(err)
	}
	if err = r.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer r.Shutdown(context.Background())
	cert, pin, err := relay.SelfSignedTLS(filepath.Join(t.TempDir(), "key"))
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: r.Handler()}
	go srv.Serve(tls.NewListener(ln, &tls.Config{GetCertificate: cert}))
	endpoint := "https://" + ln.Addr().String()
	defer srv.Close()
	a, err := app.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	h := remote.Start(a, nil)
	defer h.Close()
	cfg := remote.RelayConfig{Enabled: true, Endpoint: endpoint, TLSPin: pin, Secret: secret}
	if _, err = h.Manage(ctx, remote.Management{Action: "relay_save", Relay: &cfg}); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(6 * time.Second); ; {
		status, _ := h.Manage(ctx, remote.Management{Action: "relay_status"})
		if status.(remote.RelayStatus).Online {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("offline: %+v", status)
		}
		time.Sleep(50 * time.Millisecond)
	}
	invite := func() string {
		raw, err := h.Manage(ctx, remote.Management{Action: "relay_invite"})
		if err != nil {
			t.Fatal(err)
		}
		link := raw.(remote.LANTicketResult).Link
		if strings.Contains(link, secret) || !isValidPairLink(link) {
			t.Fatal("invalid QR")
		}
		return link
	}
	c := newCore()
	first, second := invite(), invite()
	if c.pair(first, "mobile") == nil || c.loadMobileRelayConfig().Enabled {
		t.Fatal("superseded QR accepted")
	}
	if err = c.pair(second, "mobile"); err != nil {
		t.Fatal(err)
	}
	got := c.loadMobileRelayConfig()
	if !got.Enabled || got.Secret != secret || got.Endpoint != endpoint || got.TLSPin != pin {
		t.Fatal("missing relay configuration")
	}
	if a, err := c.accounts(); err != nil || !a.IsDirect() {
		t.Fatal("missing pairing")
	}
	if c.pair(second, "mobile") == nil || c.loadMobileRelayConfig() != got {
		t.Fatal("replayed QR changed configuration")
	}
}
