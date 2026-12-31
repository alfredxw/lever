package remote

import (
	"context"
	"crypto/ed25519"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"lever/internal/app"
	"lever/internal/model"
	p "lever/internal/remoteproto"
	"lever/internal/store"
	"lever/internal/tunnelmux"
)

func TestValidateSSHHostAndRemoteBin(t *testing.T) {
	validHosts := []string{"devbox", "user@192.0.2.10", "box.internal.example", "dev_1-east"}
	for _, h := range validHosts {
		if err := validateSSHHost(h); err != nil {
			t.Errorf("validateSSHHost(%q) unexpectedly failed: %v", h, err)
		}
	}
	invalidHosts := []string{"", " ", "-oProxyCommand=id", "host name", "host;rm -rf /", "host$(id)", "host\nfoo"}
	for _, h := range invalidHosts {
		if err := validateSSHHost(h); err == nil {
			t.Errorf("validateSSHHost(%q) expected error", h)
		}
	}
	if err := validateRemoteBinPath("~/.local/bin/lever"); err != nil {
		t.Errorf("validateRemoteBinPath failed: %v", err)
	}
	if err := validateRemoteBinPath("/usr/local/bin/lever;id"); err == nil {
		t.Errorf("expected error for shell metachar in remote bin")
	}
	if got := shellQuoteRemotePath("~/.local/bin/lever"); got != `"$HOME"/'.local/bin/lever'` {
		t.Errorf("shellQuoteRemotePath = %q", got)
	}
}

func TestClassifySSHError(t *testing.T) {
	err := classifySSHError("Permission denied (publickey,gssapi-with-mic).", errors.New("exit status 255"))
	if !strings.Contains(err.Error(), "kinit") {
		t.Fatalf("expected kinit guidance, got: %v", err)
	}
	err = classifySSHError("Host key verification failed.", errors.New("exit status 255"))
	if !strings.Contains(err.Error(), "主机指纹") {
		t.Fatalf("expected host key guidance, got: %v", err)
	}
	err = classifySSHError("sh: 1: /opt/lever/bin/lever: not found", errors.New("exit status 127"))
	if !strings.Contains(err.Error(), "部署/更新节点") {
		t.Fatalf("expected deploy guidance, got: %v", err)
	}
}

func TestPeerAddrLifecycle(t *testing.T) {
	dir := t.TempDir()
	rec := PeerAddrRecord{NodeID: "node-1", LocalAddr: "127.0.0.1:8091", Advertise: "127.0.0.1:8091"}
	if err := WritePeerAddr(dir, rec); err != nil {
		t.Fatalf("WritePeerAddr: %v", err)
	}
	got, err := ReadPeerAddr(dir)
	if err != nil {
		t.Fatalf("ReadPeerAddr: %v", err)
	}
	if got.NodeID != "node-1" || got.LocalAddr != "127.0.0.1:8091" || got.PID != os.Getpid() {
		t.Fatalf("unexpected PeerAddrRecord: %+v", got)
	}
	ClearPeerAddr(dir)
	if _, err := ReadPeerAddr(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected ErrNotExist after ClearPeerAddr, got %v", err)
	}
}

// TestSSHTunnelEndToEnd verifies the complete zero-port SSH SMUX flow between
// two real Lever Hosts: remote bootstrap -> SMUX stdio bridge -> PairDirect ->
// HostInfo + /overview + /fs/browse + /fs/mkdir + offline peer cache.
func TestSSHTunnelEndToEnd(t *testing.T) {
	ctx := t.Context()

	// Start remote ("Devbox") host listening ONLY on loopback.
	remoteDir := t.TempDir()
	remoteRoot := filepath.Join(t.TempDir(), "projects")
	if err := os.MkdirAll(remoteRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	remoteApp, err := app.Open(remoteDir)
	if err != nil {
		t.Fatal(err)
	}
	defer remoteApp.Close()
	remoteHost := Start(remoteApp, nil)
	defer remoteHost.Close()

	listenAddr, err := remoteHost.ListenPeer("127.0.0.1:0", "")
	if err != nil {
		t.Fatalf("ListenPeer loopback: %v", err)
	}
	peerRec, err := ReadPeerAddr(remoteDir)
	if err != nil || peerRec.LocalAddr == "" {
		t.Fatalf("ReadPeerAddr: rec=%+v err=%v (listen=%s)", peerRec, err, listenAddr)
	}

	if _, err := remoteApp.Store.DB.ExecContext(ctx, "INSERT INTO agents(id,data) VALUES('ssh-agent',?)", store.JSON(model.Agent{ID: "ssh-agent", Name: "Devbox Agent"})); err != nil {
		t.Fatal(err)
	}
	if _, err := remoteApp.Store.DB.ExecContext(ctx, "INSERT INTO chats(id,agent_id,data) VALUES('ssh-chat','ssh-agent',?)", store.JSON(model.Chat{ID: "ssh-chat", AgentID: "ssh-agent", Title: "Devbox Chat"})); err != nil {
		t.Fatal(err)
	}
	// Run bootstrap on remote host (admin + expose-all + browse-root + ticket).
	expose := true
	rawBoot, err := remoteHost.Manage(ctx, Management{
		Action:      "bootstrap",
		AccessLevel: p.AccessAdmin,
		ExposeAll:   &expose,
		BrowseRoots: []string{remoteRoot},
		IssueTicket: true,
	})
	if err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	boot := rawBoot.(remoteBootstrapOutput)
	if boot.NodeID != remoteApp.Store.DeviceID || boot.Ticket.Link == "" {
		t.Fatalf("unexpected bootstrap output: %+v", boot)
	}

	// Helper simulating `ssh <host> lever serve --stdio` using in-process pipes + SMUX.
	dialFakeSSH := func(dctx context.Context, sshHost, _ string) (*sshTunnel, error) {
		c2sR, c2sW := io.Pipe()
		s2cR, s2cW := io.Pipe()
		go func() {
			_ = tunnelmux.WriteStdioHandshake(s2cW, tunnelmux.StdioHandshake{
				Version: 1,
				NodeID:  peerRec.NodeID,
				Addr:    peerRec.LocalAddr,
			})
			srvConn := tunnelmux.NewStdioConn(c2sR, s2cW, "fake-ssh-srv", func() error {
				_ = c2sR.Close()
				return s2cW.Close()
			})
			srvSess, serr := tunnelmux.NewSMUXServer(srvConn)
			if serr != nil {
				_ = srvConn.Close()
				return
			}
			defer srvSess.Close()
			for {
				st, aerr := srvSess.Accept()
				if aerr != nil {
					return
				}
				go func(s net.Conn) {
					defer s.Close()
					up, derr := net.DialTimeout("tcp", peerRec.LocalAddr, 3*time.Second)
					if derr != nil {
						return
					}
					defer up.Close()
					done := make(chan struct{}, 2)
					go func() { _, _ = io.Copy(up, s); done <- struct{}{} }()
					go func() { _, _ = io.Copy(s, up); done <- struct{}{} }()
					<-done
				}(st)
			}
		}()

		br, hs, herr := tunnelmux.ReadStdioHandshake(s2cR)
		if herr != nil {
			_ = c2sW.Close()
			_ = s2cR.Close()
			return nil, herr
		}
		cliConn := tunnelmux.NewStdioConn(br, c2sW, "fake-ssh-cli", func() error {
			_ = c2sW.Close()
			return s2cR.Close()
		})
		cliSess, cerr := tunnelmux.NewSMUXClient(cliConn)
		if cerr != nil {
			_ = cliConn.Close()
			return nil, cerr
		}
		return &sshTunnel{session: cliSess, handshake: hs, closed: make(chan struct{})}, nil
	}

	// Start local ("Mac Desktop") host with fake SSH dialer.
	localDir := t.TempDir()
	localApp, err := app.Open(localDir)
	if err != nil {
		t.Fatal(err)
	}
	defer localApp.Close()
	localHost := Start(localApp, nil)
	defer localHost.Close()
	localHost.SetSSHDialFunc(dialFakeSSH)

	// Pair over the SSH SMUX tunnel (identical to AddSSHHost Step 4).
	tunnel, err := dialFakeSSH(ctx, "devbox-test", "")
	if err != nil {
		t.Fatalf("dialFakeSSH: %v", err)
	}
	params, direct, err := p.ParseDirectPairLink(boot.Ticket.Link)
	if err != nil || !direct {
		t.Fatalf("ParseDirectPairLink: direct=%v err=%v", direct, err)
	}
	params.LANAddr = p.SSHAddrPrefix + "devbox-test"
	params.DialContext = func(dctx context.Context, _, _ string) (net.Conn, error) {
		return tunnel.OpenStream(dctx)
	}

	priv, err := localApp.Store.RemotePrivateKey()
	if err != nil {
		t.Fatal(err)
	}
	pi := p.PairInput{
		Code:     params.Code,
		Name:     "MacBook",
		Platform: runtime.GOOS,
		Role:     p.Controller,
		Identity: p.Identity{ID: localApp.Store.DeviceID, PublicKey: priv.Public().(ed25519.PublicKey)},
	}
	st, receipt, err := p.PairDirect(ctx, params, pi, priv)
	if err != nil {
		t.Fatalf("PairDirect over SSH tunnel: %v", err)
	}
	receipt.LANAddr = p.SSHAddrPrefix + "devbox-test"
	receipt.Host.Name = "Devbox 32C"
	sshCfg := SSHPeerConfig{
		NodeID:        st.Membership.Hub.ID,
		SSHHost:       "devbox-test",
		RemoteBin:     defaultRemoteLeverBin,
		RemoteOS:      runtime.GOOS,
		RemoteArch:    runtime.GOARCH,
		RemoteVersion: "test-1",
		Name:          "Devbox 32C",
		Platform:      runtime.GOOS,
	}
	if err := localApp.Store.Write(ctx, func(tx *sql.Tx) error {
		if err := savePeer(tx, receipt); err != nil {
			return err
		}
		_, err := tx.Exec(`INSERT INTO remote_ssh_peers(node_id,ssh_host,remote_bin,remote_os,remote_arch,remote_version,last_error) VALUES(?,?,?,?,?,?,'')`,
			sshCfg.NodeID, sshCfg.SSHHost, sshCfg.RemoteBin, sshCfg.RemoteOS, sshCfg.RemoteArch, sshCfg.RemoteVersion)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	localHost.sshPool.Adopt(sshCfg, tunnel)
	localHost.reload()

	// Wait for localHost.Nodes() to observe the Devbox online via route="ssh".
	var found *NodeView
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		for _, nv := range localHost.Nodes() {
			if nv.Node.NodeID == remoteApp.Store.DeviceID && nv.Node.Online && nv.Route == "ssh" {
				cp := nv
				found = &cp
				break
			}
		}
		if found != nil {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if found == nil {
		t.Fatalf("SSH node did not come online with route=ssh; nodes=%+v", localHost.Nodes())
	}
	if found.Node.Name != "Devbox 32C" {
		t.Fatalf("expected custom SSH name 'Devbox 32C', got %q", found.Node.Name)
	}
	if found.Node.AccessLevel != p.AccessAdmin {
		t.Fatalf("expected admin access, got %q", found.Node.AccessLevel)
	}
	if len(found.Node.BrowseRoots) != 1 {
		t.Fatalf("expected 1 browse root, got %+v", found.Node.BrowseRoots)
	}

	// Verify /fs/mkdir over the SSH tunnel creates a folder safely inside browseRoot.
	localHost.nodesMu.RLock()
	cn := localHost.nodes[remoteApp.Store.DeviceID]
	localHost.nodesMu.RUnlock()
	body, _ := json.Marshal(map[string]string{
		"rootId": found.Node.BrowseRoots[0].ID,
		"path":   "",
		"name":   "my-cloud-repo",
	})
	resp, err := cn.router.Open(ctx, http.MethodPost, "/fs/mkdir", body, nil)
	if err != nil {
		t.Fatalf("Open /fs/mkdir: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		raw, _ := io.ReadAll(resp.Body)
		t.Fatalf("/fs/mkdir status=%d body=%s", resp.StatusCode, string(raw))
	}
	createdPath := filepath.Join(remoteRoot, "my-cloud-repo")
	if info, statErr := os.Stat(createdPath); statErr != nil || !info.IsDir() {
		t.Fatalf("expected created directory %s: err=%v", createdPath, statErr)
	}

	// Verify ssh_list returns the persisted SSH host entry.
	listedRaw, err := localHost.Manage(ctx, Management{Action: "ssh_list"})
	if err != nil {
		t.Fatalf("ssh_list: %v", err)
	}
	listed := listedRaw.([]SSHPeerConfig)
	if len(listed) != 1 || listed[0].SSHHost != "devbox-test" {
		t.Fatalf("unexpected ssh_list: %+v", listed)
	}
	if listed[0].Shared {
		t.Fatal("unexpected default SSH sharing")
	}
	t.Run("gateway", func(t *testing.T) { testSSHGateway(t, localHost, remoteHost) })
}

func TestSSHProbeCompatibility(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell")
	}
	dir := t.TempDir()
	// The mock runs the remote login shell locally. Keep the developer's
	// startup scripts and SSH aliases out of the probe.
	t.Setenv("HOME", dir)
	write := func(name, script string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte("#!/bin/sh\n"+script), 0700); err != nil {
			t.Fatal(err)
		}
		return path
	}
	write("ssh", `if [ "$1" = "-G" ]; then echo "hostname devbox"; exit 0; fi
for cmd do :; done
exec sh -c "$cmd"`)
	write("systemctl", "exit 1")
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	bin := write("lever", `case "$*" in
 "remote bootstrap --help")
   printf '  -access string\n  -expose-all\n  -ticket\n  -browse-root value\n'
   if [ "$MODE" != old ]; then echo '  -add-default-roots'; fi ;;
 "serve --help") if [ "$MODE" != missing ]; then echo '  -stdio'; fi ;;
 "--print-ssh-service "*) printf '\n%s\n' "$TEST_DIR" ;;
 "--data-dir "*) echo true ;;
 "version --json") if [ "$MODE" = sharing ]; then echo '{"sshIngress":"ssh_ingress_v1"}'; fi ;;
 "version --short") touch "$0.called"; echo "$FAKE_VERSION" ;;
 *) exit 2 ;;
esac`)
	h := &Host{App: &app.App{Version: "1", Store: &store.Store{Dir: dir}}}
	for _, tc := range []struct {
		mode, version string
		deploy        bool
	}{
		{"old", "1", true}, {"missing", "1", true}, {"current", "", true}, {"current", "2", true}, {"current", "1", false},
	} {
		t.Setenv("MODE", tc.mode)
		t.Setenv("FAKE_VERSION", tc.version)
		p, err := h.ProbeSSH(t.Context(), "devbox", bin)
		if err != nil || !p.Installed || p.NeedsDeploy != tc.deploy {
			t.Fatalf("%+v: %+v, %v", tc, p, err)
		}
		if _, err := os.Stat(bin + ".called"); tc.mode != "current" && !os.IsNotExist(err) {
			t.Fatal("version called on incompatible node")
		}
	}
	t.Setenv("MODE", "sharing")
	if probe, err := h.ProbeSSH(t.Context(), "devbox", bin); err != nil || !probe.SupportsSharing {
		t.Fatalf("sharing probe: %+v %v", probe, err)
	}
	t.Setenv("MODE", "current")
	t.Setenv("TEST_DIR", dir)
	target := write("original", "exit 1")
	if _, err := deployBinarySSH(t.Context(), "devbox", target, bin, true, true, ""); err == nil || !strings.Contains(err.Error(), "不支持共享") {
		t.Fatalf("incompatible sharing deployment: %v", err)
	}
	_, err := deployBinarySSH(t.Context(), "devbox", target, bin, true, false, "")
	if err == nil || !strings.Contains(err.Error(), "任务") {
		t.Fatalf("busy deployment: %v", err)
	}
	if got, err := os.ReadFile(target); err != nil || string(got) != "#!/bin/sh\nexit 1" {
		t.Fatal("replaced busy node")
	}
}

func TestSSHTunnelPoolSyncConfigsAndCloseAllDoNotStallOrLeak(t *testing.T) {
	pool := newSSHTunnelPool(nil)
	dialStarted := make(chan struct{})
	releaseDial := make(chan struct{})
	pool.SetDialFunc(func(ctx context.Context, sshHost, remoteBin string) (*sshTunnel, error) {
		if sshHost == "slow-host" {
			close(dialStarted)
			<-releaseDial
			return &sshTunnel{closed: make(chan struct{})}, nil
		}
		return &sshTunnel{closed: make(chan struct{})}, nil
	})
	pool.SyncConfigs([]SSHPeerConfig{
		{NodeID: "slow", SSHHost: "slow-host"},
		{NodeID: "fast", SSHHost: "fast-host"},
	})

	dialErrCh := make(chan error, 1)
	go func() {
		_, err := pool.Dial(context.Background(), "slow", "")
		dialErrCh <- err
	}()
	<-dialStarted

	// SyncConfigs must not hold pool.mu while waiting on slow entry's dial.
	// Reset on another healthy node must complete immediately.
	syncDone := make(chan struct{})
	go func() {
		defer close(syncDone)
		pool.SyncConfigs([]SSHPeerConfig{
			{NodeID: "slow", SSHHost: "slow-host"},
			{NodeID: "fast", SSHHost: "fast-host-v2"},
		})
	}()
	time.Sleep(20 * time.Millisecond)

	resetDone := make(chan struct{})
	go func() {
		defer close(resetDone)
		pool.Reset("fast")
	}()
	select {
	case <-resetDone:
	case <-time.After(time.Second):
		close(releaseDial)
		t.Fatal("Reset on healthy node blocked on slow node Dial via SyncConfigs pool.mu convoy")
	}

	// Closing the pool while slow Dial is in flight must reject the returned
	// tunnel and prevent any subsequent Dial from recreating entries.
	closeDone := make(chan struct{})
	go func() {
		defer close(closeDone)
		pool.CloseAll()
	}()
	time.Sleep(20 * time.Millisecond)
	close(releaseDial)
	<-syncDone
	<-closeDone
	if err := <-dialErrCh; err == nil {
		t.Fatal("expected in-flight Dial to fail after pool.CloseAll()")
	}
	if _, err := pool.Dial(context.Background(), "post-close", "ssh://after-close"); err == nil {
		t.Fatal("expected Dial after pool.CloseAll() to fail")
	}
}
