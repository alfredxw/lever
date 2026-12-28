package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"testing"

	"lever/internal/multinode"
	p "lever/internal/remoteproto"
)

func TestClientPlatformAndDefaultName(t *testing.T) {
	c := newCore()
	c.lan.Discover = func(context.Context, string) (string, error) { return "", errors.New("offline") }
	c.lan.DiscoverAddrs = func(context.Context, string) ([]string, error) { return nil, errors.New("offline") }
	if got := c.clientPlatform(); got != "ios" {
		t.Fatalf("default platform = %q, want ios", got)
	}
	if got := c.clientDefaultName(); got != "iPhone" {
		t.Fatalf("default name = %q, want iPhone", got)
	}

	c.cbMu.Lock()
	c.platformName = "android"
	c.cbMu.Unlock()
	if got := c.clientPlatform(); got != "android" {
		t.Fatalf("android platform = %q, want android", got)
	}
	if got := c.clientDefaultName(); got != "Android" {
		t.Fatalf("android default name = %q, want Android", got)
	}

	c.cbMu.Lock()
	c.defaultName = "Pixel 9"
	c.cbMu.Unlock()
	if got := c.clientDefaultName(); got != "Pixel 9" {
		t.Fatalf("custom default name = %q, want Pixel 9", got)
	}

	// Verify /devices reports configured platform & name for controller.
	hostPub, _, _ := ed25519.GenerateKey(rand.Reader)
	_, ctrlPriv, _ := ed25519.GenerateKey(rand.Reader)
	acc := multinode.Accounts{
		ClientState: p.ClientState{
			Direct:   true,
			HostName: "Work Mac",
			Key:      ctrlPriv,
			Membership: p.Membership{
				Hub:      p.Identity{ID: "host-1", PublicKey: hostPub},
				SpaceID:  "space-1",
				UserID:   "local",
				DeviceID: "ctrl-1",
				Role:     p.Controller,
			},
		},
	}
	rawAcc, err := json.Marshal(acc)
	if err != nil {
		t.Fatalf("marshal accounts: %v", err)
	}
	if err := c.secretSet(accountKey, rawAcc); err != nil {
		t.Fatalf("save accounts: %v", err)
	}
	raw, _, err := c.request(0, "GET", "/api/spaces/space-1/devices", "")
	if err != nil {
		t.Fatalf("GET /devices failed: %v", err)
	}
	var devs []p.Device
	if err := json.Unmarshal(raw, &devs); err != nil {
		t.Fatalf("unmarshal devices: %v", err)
	}
	if len(devs) != 2 {
		t.Fatalf("expected 2 devices, got %d", len(devs))
	}
	self := devs[1]
	if self.Platform != "android" || self.Name != "Pixel 9" {
		t.Fatalf("unexpected controller device: platform=%q name=%q", self.Platform, self.Name)
	}
}
