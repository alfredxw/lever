package app

import (
	"encoding/binary"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"lever/internal/model"
)

func TestBrowserLiveStatusAndRegistryDiscovery(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix socket fixture")
	}
	ctx := t.Context()
	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Shutdown() })

	regDir := t.TempDir()
	t.Setenv("PWTEST_SERVER_REGISTRY", regDir)

	// 1. Disabled by default.
	st := a.BrowserLiveStatus(ctx, "chat-1")
	if st.Enabled || st.Ready || st.ReasonCode != "disabled" {
		t.Fatalf("expected disabled status, got %+v", st)
	}

	// 2. Enable extension mode without token -> reports token_missing.
	home := t.TempDir()
	t.Setenv("HOME", home)
	bin := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "playwright-cli"), []byte("#!/bin/sh\necho --extension\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := a.SetBrowserCLI(ctx, model.BrowserCLI{
		Enabled: true, Mode: "extension", AgentScope: model.AgentScopeAll,
	}); err != nil {
		t.Fatal(err)
	}
	st = a.BrowserLiveStatus(ctx, "chat-1")
	if !st.Enabled || st.Ready || st.ReasonCode != "token_missing" {
		t.Fatalf("expected token_missing status, got %+v", st)
	}

	// 3. Save token -> ready=true, connected=false, reason=not_attached.
	if err := a.SetBrowserToken("secret-ext-token"); err != nil {
		t.Fatal(err)
	}
	st = a.BrowserLiveStatus(ctx, "chat-1")
	if !st.Ready || st.Connected || st.ReasonCode != "not_attached" || !st.HasToken {
		t.Fatalf("expected not_attached ready status, got %+v", st)
	}

	// 4. Seed a reachable Unix socket descriptor matching sessionName -> connected=true.
	sockDir, err := os.MkdirTemp("/tmp", "pw-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
	sockPath := filepath.Join(sockDir, "pw.sock")
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			_ = c.Close()
		}
	}()

	desc := map[string]any{
		"playwrightVersion": "1.66.0",
		"playwrightLib":     "/tmp/fake-pw",
		"title":             BrowserLiveSessionName("chat-1"),
		"endpoint":          sockPath,
		"browser":           map[string]any{"guid": "browser@1", "browserName": "chromium"},
	}
	raw, _ := json.Marshal(desc)
	if err := os.WriteFile(filepath.Join(regDir, "browser@1"), raw, 0o600); err != nil {
		t.Fatal(err)
	}

	// Also seed a stale descriptor whose socket doesn't exist; it must be ignored.
	stale := map[string]any{
		"playwrightLib": "/tmp/fake-pw",
		"title":         BrowserLiveSessionName("chat-2"),
		"endpoint":      filepath.Join(t.TempDir(), "missing.sock"),
	}
	staleRaw, _ := json.Marshal(stale)
	if err := os.WriteFile(filepath.Join(regDir, "browser@stale"), staleRaw, 0o600); err != nil {
		t.Fatal(err)
	}

	st = a.BrowserLiveStatus(ctx, "chat-1")
	if !st.Ready || !st.Connected || len(st.Sessions) != 1 || !st.Sessions[0].Active {
		t.Fatalf("expected connected live session, got %+v", st)
	}

	stOther := a.BrowserLiveStatus(ctx, "chat-2")
	if stOther.Connected {
		t.Fatalf("stale socket should not appear connected: %+v", stOther)
	}
}

func TestBrowserLiveBinaryFrameEncoding(t *testing.T) {
	payload := []byte{0xff, 0xd8, 0xff, 0xe0, 0x01, 0x02}
	f := browserLiveFrame{Seq: 42, Width: 1280, Height: 800, JPEG: payload}
	buf := f.encodeBinary()
	if len(buf) != browserLiveBinaryHeaderSize+len(payload) {
		t.Fatalf("unexpected encoded length: %d", len(buf))
	}
	if buf[0] != browserLiveBinaryVersion {
		t.Fatalf("unexpected version byte: %d", buf[0])
	}
	if got := binary.BigEndian.Uint16(buf[1:3]); got != 1280 {
		t.Fatalf("width=%d want 1280", got)
	}
	if got := binary.BigEndian.Uint16(buf[3:5]); got != 800 {
		t.Fatalf("height=%d want 800", got)
	}
	if got := binary.BigEndian.Uint32(buf[5:9]); got != 42 {
		t.Fatalf("seq=%d want 42", got)
	}
}

func TestBrowserLiveStopInterruptsBlockedWriter(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	h := &browserLiveHub{manager: newBrowserLiveManager(nil), stdin: w, closedCh: make(chan struct{})}
	sent := make(chan error, 1)
	go func() { sent <- h.sendBridge(strings.Repeat("x", 2<<20)) }()
	// Synchronize with the write, then stop consuming the pipe.
	if _, err := r.Read(make([]byte, 1)); err != nil {
		t.Fatal(err)
	}
	stopped := make(chan struct{})
	go func() { h.stop("shutdown"); close(stopped) }()
	select {
	case <-stopped:
	case <-time.After(3 * time.Second):
		t.Fatal("stop waited on a blocked bridge write")
	}
	select {
	case err := <-sent:
		if err == nil {
			t.Fatal("unexpected complete write")
		}
	case <-time.After(time.Second):
		t.Fatal("command writer still running")
	}
}
