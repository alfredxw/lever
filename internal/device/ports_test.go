package device

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/coder/websocket"
)

func TestProbeHTTPPortAndBridge(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprint(w, "<html><head><title>  Vite Dev App </title></head><body>ok</body></html>")
	}))
	defer srv.Close()

	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil {
		t.Fatal(err)
	}

	probe := ProbeHTTPPort(t.Context(), port)
	if !probe.HTTP {
		t.Fatalf("expected HTTP=true for port %d", port)
	}
	if probe.Title != "Vite Dev App" {
		t.Fatalf("Title = %q, want %q", probe.Title, "Vite Dev App")
	}

	// End-to-end WebSocket <-> Loopback TCP tunnel test.
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	echoPort := ln.Addr().(*net.TCPAddr).Port
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		buf := make([]byte, 64)
		n, err := conn.Read(buf)
		if err == nil && n > 0 {
			_, _ = conn.Write(append([]byte("echo:"), buf[:n]...))
		}
	}()

	wsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
		if err != nil {
			return
		}
		defer ws.CloseNow()
		_ = BridgeWebSocketToLoopback(r.Context(), ws, echoPort)
	}))
	defer wsSrv.Close()

	wsURL := "ws" + wsSrv.URL[len("http"):]
	ws, _, err := websocket.Dial(t.Context(), wsURL, nil)
	if err != nil {
		t.Fatalf("websocket.Dial: %v", err)
	}
	defer ws.CloseNow()

	if err := ws.Write(t.Context(), websocket.MessageBinary, []byte("ping-tunnel")); err != nil {
		t.Fatalf("ws.Write: %v", err)
	}
	_, got, err := ws.Read(t.Context())
	if err != nil {
		t.Fatalf("ws.Read: %v", err)
	}
	if string(got) != "echo:ping-tunnel" {
		t.Fatalf("tunnel payload = %q, want %q", string(got), "echo:ping-tunnel")
	}
}

func TestReadLaunchConfigs(t *testing.T) {
	root := t.TempDir()
	webDir := filepath.Join(root, "web")
	outside := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".lever"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, ".claude"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(webDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "escape-link")); err != nil {
		t.Fatal(err)
	}

	leverJSON := `{
		"configurations": [
			{
				"name": "Web Dev",
				"runtimeExecutable": "pnpm",
				"runtimeArgs": ["run", "dev", "--title", "hello world"],
				"cwd": "${workspaceFolder}/web",
				"port": 5173,
				"env": {"NODE_ENV": "development", "APP_NAME": "my app"}
			},
			{
				"name": "Injected",
				"command": "echo ok\nrm -rf /"
			},
			{
				"name": "EscapeRel",
				"command": "echo bad",
				"cwd": "../outside"
			},
			{
				"name": "EscapeSymlink",
				"command": "echo bad",
				"cwd": "escape-link"
			},
			{
				"name": "BadEnv",
				"command": "echo bad",
				"env": {"BAD;KEY": "1"}
			},
			{
				"name": "PortOnly",
				"port": 9000
			}
		]
	}`
	claudeJSON := `{
		"configurations": [
			{
				"name": "Web Dev",
				"command": "npm run old"
			},
			{
				"name": "API",
				"command": "go run ./cmd/lever",
				"port": 4778
			}
		]
	}`
	if err := os.WriteFile(filepath.Join(root, ".lever", "launch.json"), []byte(leverJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".claude", "launch.json"), []byte(claudeJSON), 0o600); err != nil {
		t.Fatal(err)
	}

	got := readLaunchConfigsForOS([]string{root}, root, "darwin")
	if len(got) != 2 {
		t.Fatalf("got %d launch configs (%+v), want 2", len(got), got)
	}
	if got[0].Name != "Web Dev" || got[0].Port != 5173 || got[0].Cwd != "web" || got[0].Source != ".lever/launch.json" {
		t.Fatalf("unexpected first config: %+v", got[0])
	}
	wantCmd := "cd web && env APP_NAME='my app' NODE_ENV=development pnpm run dev --title 'hello world'"
	if got[0].Command != wantCmd {
		t.Fatalf("got command %q, want %q", got[0].Command, wantCmd)
	}
	if got[1].Name != "API" || got[1].Command != "go run ./cmd/lever" || got[1].Port != 4778 || got[1].Source != ".claude/launch.json" {
		t.Fatalf("unexpected second config: %+v", got[1])
	}

	win := readLaunchConfigsForOS([]string{root}, root, "windows")
	if len(win) != 2 {
		t.Fatalf("got %d windows configs, want 2", len(win))
	}
	wantWin := "Set-Location web; $env:APP_NAME='my app'; $env:NODE_ENV=development; pnpm run dev --title 'hello world'"
	if win[0].Command != wantWin {
		t.Fatalf("got windows command %q, want %q", win[0].Command, wantWin)
	}

	// Port-only entries remain visible to port discovery.
	ports := readLaunchConfigPorts([]string{root})
	foundPortOnly := false
	for _, p := range ports {
		if p.Port == 9000 && p.Title == "PortOnly" {
			foundPortOnly = true
		}
	}
	if !foundPortOnly {
		t.Fatalf("expected PortOnly (9000) in discovered ports: %+v", ports)
	}
}

func TestIsIgnoredPortProcess(t *testing.T) {
	ignored := []string{
		"ControlCenter",
		"rapportd",
		"cupsd",
		"agy",
		"AGY",
		"agy.exe",
		"antigravity",
		"agy_acp_server",
		"agy_acp_server.par",
		"agy_acp_server.exe",
		"agy_acp_server.", // Linux TASK_COMM_LEN 15-char truncation
		"localharness_external",
		"localharness_external.exe",
		"localharness_ex", // Linux TASK_COMM_LEN 15-char truncation
		"claude",
		"claude.exe",
		"codex",
		"dsh",
		"traex",
	}
	for _, proc := range ignored {
		if !isIgnoredPortProcess(proc) {
			t.Errorf("isIgnoredPortProcess(%q) = false, want true", proc)
		}
	}
	kept := []string{
		"",
		"node",
		"Python",
		"vite",
		"go",
		"ruby",
		"lever",
		"Google Chrome",
	}
	for _, proc := range kept {
		if isIgnoredPortProcess(proc) {
			t.Errorf("isIgnoredPortProcess(%q) = true, want false", proc)
		}
	}
}

func TestParseListeningPortsLsof(t *testing.T) {
	raw := "" +
		"p100\n" +
		"clever\n" +
		"f10\n" +
		"n127.0.0.1:4778\n" +
		"f11\n" +
		"n127.0.0.1:54171\n" +
		"p200\n" +
		"cagy\n" +
		"f11\n" +
		"n127.0.0.1:54174\n" +
		"p300\n" +
		"cnode\n" +
		"f12\n" +
		"n127.0.0.1:53905\n"
	got := parseListeningPortsLsof([]byte(raw), 100)
	if len(got) != 2 {
		t.Fatalf("got %d ports (%+v), want 2 (self PID 100 excluded)", len(got), got)
	}
	if got[0].PID != 200 || got[0].Process != "agy" || got[0].Port != 54174 {
		t.Fatalf("unexpected first entry: %+v", got[0])
	}
	if got[1].PID != 300 || got[1].Process != "node" || got[1].Port != 53905 {
		t.Fatalf("unexpected second entry: %+v", got[1])
	}
}

func TestListListeningPortsProcFrom(t *testing.T) {
	procRoot := t.TempDir()
	if err := os.MkdirAll(filepath.Join(procRoot, "net"), 0o700); err != nil {
		t.Fatal(err)
	}
	// Ports in hex: 4778 = 12AA, 54174 = D39E, 53905 = D291
	tcp := "" +
		"  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode\n" +
		"   0: 0100007F:12AA 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 10001 1 0\n" +
		"   1: 0100007F:D39E 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 10002 1 0\n" +
		"   2: 0100007F:D291 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 10003 1 0\n"
	if err := os.WriteFile(filepath.Join(procRoot, "net", "tcp"), []byte(tcp), 0o600); err != nil {
		t.Fatal(err)
	}
	addProc := func(pid, comm, inode string) {
		fdDir := filepath.Join(procRoot, pid, "fd")
		if err := os.MkdirAll(fdDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(procRoot, pid, "comm"), []byte(comm+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("socket:["+inode+"]", filepath.Join(fdDir, "3")); err != nil {
			t.Fatal(err)
		}
	}
	addProc("100", "lever", "10001")
	addProc("200", "agy", "10002")
	addProc("300", "node", "10003")

	got := listListeningPortsProcFrom(procRoot, 100)
	if len(got) != 2 {
		t.Fatalf("got %d ports (%+v), want 2 (self PID 100 excluded)", len(got), got)
	}
	if got[0].PID != 200 || got[0].Process != "agy" || got[0].Port != 54174 {
		t.Fatalf("unexpected first entry: %+v", got[0])
	}
	if !isIgnoredPortProcess(got[0].Process) {
		t.Fatalf("expected agy to be ignored")
	}
	if got[1].PID != 300 || got[1].Process != "node" || got[1].Port != 53905 {
		t.Fatalf("unexpected second entry: %+v", got[1])
	}
	if isIgnoredPortProcess(got[1].Process) {
		t.Fatalf("expected node not to be ignored")
	}
}

func TestRegisterInternalPortRefCount(t *testing.T) {
	const testPort = 61991
	unreg1 := RegisterInternalPort(testPort)
	unreg2 := RegisterInternalPort(testPort)
	if !IsInternalPort(testPort) {
		t.Fatalf("expected port %d to be registered", testPort)
	}
	// Duplicate call to unreg1 must be idempotent and keep unreg2 active.
	unreg1()
	unreg1()
	if !IsInternalPort(testPort) {
		t.Fatalf("expected port %d to remain registered while second holder active", testPort)
	}
	unreg2()
	if IsInternalPort(testPort) {
		t.Fatalf("expected port %d to be unregistered after all holders release", testPort)
	}
}

func TestParseListeningPortsLsofDualStackAndSocketID(t *testing.T) {
	raw := "" +
		"p201\n" +
		"cnode\n" +
		"f10\n" +
		"d0xabc1\n" +
		"n[::1]:5173\n" +
		"f11\n" +
		"n192.0.2.25:8080\n" +
		"p202\n" +
		"cpython3\n" +
		"f12\n" +
		"d0xdef2\n" +
		"n[::1]:3000\n" +
		"f13\n" +
		"d0xdef3\n" +
		"n127.0.0.1:3000\n"
	got := parseListeningPortsLsof([]byte(raw), 100)
	if len(got) != 2 {
		t.Fatalf("got %d entries (%+v), want 2 (non-loopback 192.0.2.25 excluded)", len(got), got)
	}
	if got[0].Port != 5173 || got[0].BindHost != "::1" || got[0].ConnectHost != "::1" || got[0].SocketID != "0xabc1" {
		t.Fatalf("unexpected IPv6-only entry: %+v", got[0])
	}
	if got[1].Port != 3000 || got[1].ConnectHost != "127.0.0.1" {
		t.Fatalf("expected dual-stack merge to prefer 127.0.0.1, got %+v", got[1])
	}
}

func TestListListeningPortsProcFromLoopbackIPv6AndMetadata(t *testing.T) {
	procRoot := t.TempDir()
	if err := os.MkdirAll(filepath.Join(procRoot, "net"), 0o700); err != nil {
		t.Fatal(err)
	}
	// 127.0.0.1:5173 (1435), non-loopback 192.0.0.10:8080 (1F90) must be excluded.
	tcp4 := "" +
		"  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode\n" +
		"   0: 0100007F:1435 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 20001 1 0\n" +
		"   1: 0A0000C0:1F90 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 20002 1 0\n"
	// [::1]:4173 (104D)
	tcp6 := "" +
		"  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode\n" +
		"   0: 00000000000000000000000001000000:104D 00000000000000000000000000000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 20003 1 0\n"
	if err := os.WriteFile(filepath.Join(procRoot, "net", "tcp"), []byte(tcp4), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(procRoot, "net", "tcp6"), []byte(tcp6), 0o600); err != nil {
		t.Fatal(err)
	}
	workDir := t.TempDir()
	addProc := func(pid, comm, inode, cwd, cmdline string) {
		pdir := filepath.Join(procRoot, pid)
		if err := os.MkdirAll(filepath.Join(pdir, "fd"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(pdir, "comm"), []byte(comm+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(pdir, "cmdline"), []byte(cmdline), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(cwd, filepath.Join(pdir, "cwd")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("socket:["+inode+"]", filepath.Join(pdir, "fd", "3")); err != nil {
			t.Fatal(err)
		}
	}
	addProc("501", "node", "20001", workDir, "node\x00vite\x00--port\x005173")
	addProc("502", "nginx", "20002", workDir, "nginx")
	addProc("503", "python3", "20003", workDir, "python3\x00-m\x00http.server")

	got := listListeningPortsProcFrom(procRoot, 100)
	if len(got) != 2 {
		t.Fatalf("got %d entries (%+v), want 2 (non-loopback 192.0.0.10 must be excluded)", len(got), got)
	}
	if got[0].Port != 5173 || got[0].ConnectHost != "127.0.0.1" || got[0].SocketID != "20001" || got[0].cwd != workDir {
		t.Fatalf("unexpected IPv4 proc entry: %+v", got[0])
	}
	if got[1].Port != 4173 || got[1].BindHost != "::1" || got[1].ConnectHost != "::1" || got[1].SocketID != "20003" {
		t.Fatalf("unexpected IPv6 proc entry: %+v", got[1])
	}
	if !matchesWorkspaceOwnership(got[0].cwd, got[0].commandLine, canonicalWorkspaceRoots([]string{workDir})) {
		t.Fatalf("expected workspace ownership match for cwd=%q", got[0].cwd)
	}
}

func TestParseListeningPortsNetstatWindows(t *testing.T) {
	raw := "" +
		"Active Connections\r\n" +
		"  Proto  Local Address          Foreign Address        State           PID\r\n" +
		"  TCP    127.0.0.1:5173         0.0.0.0:0              LISTENING       2100\r\n" +
		"  TCP    [::1]:4321             [::]:0                 LISTENING       2200\r\n" +
		"  TCP    198.51.100.5:8080      0.0.0.0:0              LISTENING       2300\r\n" +
		"  TCP    127.0.0.1:9999         0.0.0.0:0              LISTENING       100\r\n" +
		"  TCP    127.0.0.1:5173         127.0.0.1:51999        ESTABLISHED     2100\r\n"
	got := parseListeningPortsNetstat([]byte(raw), 100)
	if len(got) != 2 {
		t.Fatalf("got %d entries (%+v), want 2", len(got), got)
	}
	if got[0].Port != 5173 || got[0].PID != 2100 || got[0].ConnectHost != "127.0.0.1" {
		t.Fatalf("unexpected first netstat entry: %+v", got[0])
	}
	if got[1].Port != 4321 || got[1].PID != 2200 || got[1].BindHost != "::1" || got[1].ConnectHost != "::1" {
		t.Fatalf("unexpected second netstat entry: %+v", got[1])
	}
}

func TestMatchesWorkspaceOwnershipBoundary(t *testing.T) {
	root := t.TempDir()
	other := root + "-other"
	roots := canonicalWorkspaceRoots([]string{root})
	if !matchesWorkspaceOwnership(filepath.Join(root, "sub"), "", roots) {
		t.Fatalf("expected descendant cwd to match workspace")
	}
	if matchesWorkspaceOwnership(other, "", roots) {
		t.Fatalf("sibling prefix path must not match workspace")
	}
	if !matchesWorkspaceOwnership("", "node "+filepath.Join(root, "server.js"), roots) {
		t.Fatalf("expected command line containing workspace path to match")
	}
	if matchesWorkspaceOwnership("", "node "+filepath.Join(other, "server.js"), roots) {
		t.Fatalf("sibling prefix in command line must not match workspace")
	}
}

func TestProbeHTTPPortDualStackAndErrorStatuses(t *testing.T) {
	// Verify 401/404/500 dev servers still report HTTP=true (no UX regression).
	for _, code := range []int{http.StatusUnauthorized, http.StatusNotFound, http.StatusInternalServerError} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/html")
			w.WriteHeader(code)
			_, _ = fmt.Fprintf(w, "<html><title>Status %d</title></html>", code)
		}))
		u, _ := url.Parse(srv.URL)
		port, _ := strconv.Atoi(u.Port())
		got := ProbeHTTPPort(t.Context(), port)
		srv.Close()
		if !got.HTTP {
			t.Fatalf("status %d: expected HTTP=true, got %+v", code, got)
		}
		if got.Title != fmt.Sprintf("Status %d", code) {
			t.Fatalf("status %d: title = %q", code, got.Title)
		}
	}

	// Verify IPv6-only [::1] dev server is discovered and probed cleanly.
	ln6, err := net.Listen("tcp6", "[::1]:0")
	if err != nil {
		t.Skipf("IPv6 loopback unavailable: %v", err)
	}
	srv6 := &httptest.Server{
		Listener: ln6,
		Config: &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/html")
			_, _ = fmt.Fprint(w, "<html><title>IPv6 Vite</title></html>")
		})},
	}
	srv6.Start()
	defer srv6.Close()

	port6 := ln6.Addr().(*net.TCPAddr).Port
	got6 := ProbeHTTPPort(t.Context(), port6)
	if !got6.HTTP || got6.ConnectHost != "::1" || got6.Title != "IPv6 Vite" {
		t.Fatalf("IPv6 ProbeHTTPPort = %+v, want HTTP=true ConnectHost=::1 Title=IPv6 Vite", got6)
	}
}

func TestSMUXPortTunnelMultiplexAndLegacyFallback(t *testing.T) {
	// Start an echo TCP target on loopback.
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	targetPort := ln.Addr().(*net.TCPAddr).Port
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				buf := make([]byte, 128)
				n, err := conn.Read(buf)
				if err == nil && n > 0 {
					_, _ = conn.Write(append([]byte("ok:"), buf[:n]...))
				}
			}(c)
		}
	}()

	// 1. SMUX-capable server: multiple concurrent streams must reuse a single WS dial.
	var smuxDials int
	smuxSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		smuxDials++
		ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{
			InsecureSkipVerify: true,
			Subprotocols:       []string{PortTunnelSubprotocolSMUX, PortTunnelSubprotocolBinary},
		})
		if err != nil {
			return
		}
		defer ws.CloseNow()
		_ = ServeSMUXPortTunnel(r.Context(), ws, targetPort, LoopbackHostIPv4, nil)
	}))
	defer smuxSrv.Close()

	smuxWSURL := "ws" + smuxSrv.URL[len("http"):]
	mux := NewPortMuxClient(t.Context(), func(ctx context.Context, subprotocols []string) (*websocket.Conn, error) {
		ws, _, err := websocket.Dial(ctx, smuxWSURL, &websocket.DialOptions{Subprotocols: subprotocols})
		return ws, err
	})
	defer mux.Close()

	for i := range 8 {
		st, err := mux.OpenStream(t.Context())
		if err != nil {
			t.Fatalf("OpenStream %d: %v", i, err)
		}
		payload := fmt.Sprintf("req-%d", i)
		if _, err := st.Write([]byte(payload)); err != nil {
			t.Fatalf("write %d: %v", i, err)
		}
		buf := make([]byte, 64)
		n, err := st.Read(buf)
		_ = st.Close()
		if err != nil {
			t.Fatalf("read %d: %v", i, err)
		}
		if string(buf[:n]) != "ok:"+payload {
			t.Fatalf("stream %d = %q, want %q", i, string(buf[:n]), "ok:"+payload)
		}
	}
	if smuxDials != 1 {
		t.Fatalf("expected 1 WebSocket dial for 8 SMUX streams, got %d", smuxDials)
	}

	// 2. Legacy binary-only server: PortMuxClient must transparently fall back.
	legacySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{
			InsecureSkipVerify: true,
			Subprotocols:       []string{PortTunnelSubprotocolBinary},
		})
		if err != nil {
			return
		}
		defer ws.CloseNow()
		_ = BridgeWebSocketToLoopback(r.Context(), ws, targetPort)
	}))
	defer legacySrv.Close()

	legacyWSURL := "ws" + legacySrv.URL[len("http"):]
	legacyMux := NewPortMuxClient(t.Context(), func(ctx context.Context, subprotocols []string) (*websocket.Conn, error) {
		ws, _, err := websocket.Dial(ctx, legacyWSURL, &websocket.DialOptions{Subprotocols: subprotocols})
		return ws, err
	})
	defer legacyMux.Close()

	st, err := legacyMux.OpenStream(t.Context())
	if err != nil {
		t.Fatalf("legacy OpenStream: %v", err)
	}
	defer st.Close()
	if _, err := st.Write([]byte("legacy")); err != nil {
		t.Fatalf("legacy write: %v", err)
	}
	buf := make([]byte, 64)
	n, err := st.Read(buf)
	if err != nil || string(buf[:n]) != "ok:legacy" {
		t.Fatalf("legacy read = (%q, %v), want ok:legacy", string(buf[:n]), err)
	}
}

func TestParseDarwinPSCommandsExceeds64KiB(t *testing.T) {
	longArg := strings.Repeat("A", 96<<10)
	raw := fmt.Sprintf("  101 java -Dhuge=%s Main\n  102 node vite --port 5173\n  103 python3 -m http.server", longArg)
	cmds := parseDarwinPSCommands([]byte(raw))
	if len(cmds) != 3 {
		t.Fatalf("got %d commands, want 3 (long >64KiB line must not truncate subsequent PIDs)", len(cmds))
	}
	if !strings.Contains(cmds[101], longArg) {
		t.Fatalf("PID 101 command truncated: len=%d", len(cmds[101]))
	}
	if cmds[102] != "node vite --port 5173" {
		t.Fatalf("PID 102 = %q", cmds[102])
	}
	if cmds[103] != "python3 -m http.server" {
		t.Fatalf("PID 103 = %q", cmds[103])
	}

	cwds := parseDarwinLsofCWDs([]byte("p101\nn/workspace/a\np102\nn/workspace/b"))
	if cwds[101] != "/workspace/a" || cwds[102] != "/workspace/b" {
		t.Fatalf("unexpected cwds: %+v", cwds)
	}
}
