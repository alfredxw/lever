package remote

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"lever/internal/app"
	"lever/internal/relay"
	p "lever/internal/remoteproto"
)

func TestRelayDeployOverSSH(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell fixture")
	}
	ctx := t.Context()
	secret := p.Token()
	r, err := relay.New(relay.Config{Mode: relay.ModeStandalone, Secret: secret})
	if err != nil {
		t.Fatal(err)
	}
	if err = r.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer r.Shutdown(context.Background())
	endpoint, pin, stop := startTestRelayTLS(t, r)
	defer stop()
	u, _ := url.Parse(endpoint)
	dir := t.TempDir()
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	fake := fmt.Sprintf(`#!/bin/sh
if [ "$1" = "-G" ]; then echo "hostname 127.0.0.1"; exit; fi
grep -q 'lever-relay-standalone.service' || exit 1
echo %s
echo '{"secret":"%s","tlsPin":"%s"}'
`, u.Port(), secret, pin)
	if err = os.WriteFile(filepath.Join(dir, "ssh"), []byte(fake), 0700); err != nil {
		t.Fatal(err)
	}
	a, err := app.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	h := Start(a, nil)
	defer h.Close()
	deploy := func(target string) (any, error) {
		return h.Manage(ctx, Management{Action: "relay_deploy", SSHHost: target})
	}
	if _, err = deploy("-oProxyCommand=bad"); err == nil {
		t.Fatal("accepted SSH option")
	}
	if err = os.WriteFile(filepath.Join(dir, "ssh"), []byte(strings.Replace(fake, pin, p.Token(), 1)), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err = deploy("my-vps"); err == nil || h.relayCloud.loadRelayConfig(ctx).Enabled {
		t.Fatal("did not reject incorrect pin")
	}
	if err = os.WriteFile(filepath.Join(dir, "ssh"), []byte(fake), 0700); err != nil {
		t.Fatal(err)
	}
	status, err := deploy("my-vps")
	if err != nil {
		t.Fatal(err)
	}
	if status.(RelayStatus).Endpoint != endpoint || h.relayCloud.loadRelayConfig(ctx).Secret != secret {
		t.Fatal("configuration not saved")
	}
	if _, err = deploy("other-vps"); err == nil {
		t.Fatal("overwrote existing relay")
	}
}
