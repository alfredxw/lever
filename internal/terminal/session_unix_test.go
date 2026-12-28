//go:build !windows

package terminal

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func waitForCondition(t *testing.T, timeout time.Duration, check func() bool, desc string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if check() {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", desc)
}

func TestStartCommandRunsToExitWithoutViewerAndExpiresAfterExit(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "done")
	released := make(chan struct{})
	m := &Manager{grace: 80 * time.Millisecond}
	defer m.Close()

	key := Key{Agent: "a", Worktree: "w", ID: "setup-1"}
	started, err := m.StartCommand(key, "sleep 0.22; printf ok > done", dir, func() {
		close(released)
	})
	if err != nil || !started {
		t.Fatalf("StartCommand: started=%v err=%v", started, err)
	}

	// Wait longer than reconnectGrace with no viewer attached.
	time.Sleep(130 * time.Millisecond)
	m.mu.Lock()
	_, stillPresent := m.sessions[key]
	m.mu.Unlock()
	if !stillPresent {
		t.Fatal("StartCommand session was terminated before finishing")
	}

	select {
	case <-released:
	case <-time.After(3 * time.Second):
		t.Fatal("StartCommand did not finish and release scope lease")
	}
	data, err := os.ReadFile(marker)
	if err != nil || string(data) != "ok" {
		t.Fatalf("marker = %q (%v), want ok", data, err)
	}

	// Once exited with no viewer attached, the session must be reclaimed after grace.
	waitForCondition(t, 2*time.Second, func() bool {
		m.mu.Lock()
		defer m.mu.Unlock()
		return m.sessions[key] == nil
	}, "exited setup session eviction")
}

func TestStartCommandSurvivesDetachWhileRunning(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "done")
	released := make(chan struct{})
	m := &Manager{grace: 80 * time.Millisecond}
	defer m.Close()

	key := Key{Agent: "a", Worktree: "w", ID: "setup-2"}
	if started, err := m.StartCommand(key, "sleep 0.22; printf ok > done", dir, func() {
		close(released)
	}); err != nil || !started {
		t.Fatalf("StartCommand: started=%v err=%v", started, err)
	}

	sess, viewer, _, err := m.Attach(key, dir, 80, 24, false, nil)
	if err != nil || sess == nil {
		t.Fatalf("Attach: sess=%v err=%v", sess, err)
	}
	m.Detach(key, sess, viewer)

	select {
	case <-released:
	case <-time.After(3 * time.Second):
		t.Fatal("detached setup command did not finish")
	}
	data, err := os.ReadFile(marker)
	if err != nil || string(data) != "ok" {
		t.Fatalf("marker = %q (%v), want ok", data, err)
	}

	waitForCondition(t, 2*time.Second, func() bool {
		m.mu.Lock()
		defer m.mu.Unlock()
		return m.sessions[key] == nil
	}, "detached exited setup session eviction")
}

func TestStartProcessStillExpiresWithoutViewer(t *testing.T) {
	dir := t.TempDir()
	m := &Manager{grace: 60 * time.Millisecond}
	defer m.Close()

	key := Key{Provider: "p", ID: "login-1"}
	cmd := exec.Command("/bin/sh", "-c", "sleep 5")
	if started, err := m.StartProcess(key, cmd, dir, nil); err != nil || !started {
		t.Fatalf("StartProcess: started=%v err=%v", started, err)
	}

	waitForCondition(t, 2*time.Second, func() bool {
		m.mu.Lock()
		defer m.mu.Unlock()
		return m.sessions[key] == nil
	}, "unwatched StartProcess eviction")
}

func readUntilText(t *testing.T, s *Session, v *Viewer, marker string) (string, int64, bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var buf strings.Builder
	var lastSeq = v.StartSeq
	var sawResync bool
	for {
		frame, state, ready, resync := s.Next(ctx, v)
		if resync {
			sawResync = true
			buf.Reset()
			lastSeq = v.StartSeq
			continue
		}
		if ready || state != nil {
			continue
		}
		if frame == nil {
			t.Fatalf("stream ended before %q (got %q)", marker, buf.String())
		}
		lastSeq = frame.Seq
		buf.Write(frame.Data)
		if strings.Contains(buf.String(), marker) {
			return buf.String(), lastSeq, sawResync
		}
	}
}

func TestMultiViewerAttachBroadcastAndSameClientReplacement(t *testing.T) {
	t.Setenv("SHELL", "/bin/sh")
	t.Setenv("HISTFILE", "/dev/null")
	dir := t.TempDir()
	m := &Manager{grace: 80 * time.Millisecond, shellIdle: 2 * time.Second}
	defer m.Close()

	key := Key{Agent: "agent-1", Conversation: "sess-1", ID: "term-1"}
	s1, v1, started, err := m.AttachWithOptions(key, dir, 100, 30, AttachOptions{
		Start: true, ClientID: "desk-1", ClientType: "desktop", Mode: "control",
	}, nil)
	if err != nil || !started || s1 == nil {
		t.Fatalf("first attach: s=%v started=%v err=%v", s1, started, err)
	}
	defer m.Detach(key, s1, v1)

	// Second distinct client attaches concurrently in observe mode (no ErrBusy).
	s2, v2, started2, err := m.AttachWithOptions(key, dir, 50, 20, AttachOptions{
		Start: false, ClientID: "mob-1", ClientType: "mobile", Mode: "observe",
	}, nil)
	if err != nil || started2 || s2 != s1 {
		t.Fatalf("second attach: s=%v started=%v err=%v", s2, started2, err)
	}
	defer m.Detach(key, s2, v2)

	if got := s1.ViewerCount(); got != 2 {
		t.Fatalf("ViewerCount = %d, want 2", got)
	}
	// Observer input is ignored without disconnecting; desktop input reaches both.
	if !s1.Input(t.Context(), v2, []byte("echo SHOULD_NOT_RUN\r")) {
		t.Fatal("observer Input returned false")
	}
	if !s1.Input(t.Context(), v1, []byte("printf 'MULTI_OK\\n'\r")) {
		t.Fatal("controller Input returned false")
	}
	out1, _, _ := readUntilText(t, s1, v1, "MULTI_OK")
	out2, _, _ := readUntilText(t, s1, v2, "MULTI_OK")
	if strings.Contains(out1, "SHOULD_NOT_RUN") || strings.Contains(out2, "SHOULD_NOT_RUN") {
		t.Fatalf("observer input leaked into PTY: out1=%q out2=%q", out1, out2)
	}

	// Reattaching with the same clientId seamlessly replaces the previous viewer.
	s3, v3, _, err := m.AttachWithOptions(key, dir, 100, 30, AttachOptions{
		Start: false, ClientID: "desk-1", ClientType: "desktop", Mode: "control",
	}, nil)
	if err != nil || s3 != s1 {
		t.Fatalf("same-client replacement failed: s=%v err=%v", s3, err)
	}
	defer m.Detach(key, s3, v3)

	select {
	case <-v1.Kicked():
	default:
		t.Fatal("previous viewer with same clientId was not kicked")
	}
	if got := s1.ViewerCount(); got != 2 {
		t.Fatalf("ViewerCount after replacement = %d, want 2", got)
	}
}

func TestSlowViewerDoesNotStallPTYAndTriggersResync(t *testing.T) {
	t.Setenv("SHELL", "/bin/sh")
	t.Setenv("HOME", t.TempDir())
	t.Setenv("HISTFILE", "/dev/null")
	dir := t.TempDir()
	m := &Manager{grace: 80 * time.Millisecond, shellIdle: 2 * time.Second}
	defer m.Close()

	key := Key{Agent: "agent-1", ID: "term-flood"}
	s, slow, _, err := m.AttachWithOptions(key, dir, 80, 24, AttachOptions{
		Start: true, ClientID: "slow", Mode: "observe",
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Detach(key, s, slow)

	_, fast, _, err := m.AttachWithOptions(key, dir, 80, 24, AttachOptions{
		Start: false, ClientID: "fast", Mode: "control",
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Detach(key, s, fast)

	// Disable echo so command echoes don't prematurely match markers.
	if !s.Input(t.Context(), fast, []byte("stty -echo; printf 'INIT_' && printf 'OK\\n'\r")) {
		t.Fatal("init Input failed")
	}
	readUntilText(t, s, fast, "INIT_OK")

	// Flood > 2.5 MiB while slow viewer never reads; PTY must finish without hanging.
	cmd := "python3 -c \"import sys; sys.stdout.write('A'*2600000 + '\\nFLOOD_' + 'DONE\\n'); sys.stdout.flush()\" 2>/dev/null || (yes AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA | head -n 45000; printf '\\nFLOOD_' && printf 'DONE\\n')\r"
	if !s.Input(t.Context(), fast, []byte(cmd)) {
		t.Fatal("fast Input failed")
	}
	readUntilText(t, s, fast, "FLOOD_DONE")

	// Now slow viewer reads and must receive a resync followed by FLOOD_DONE.
	_, _, sawResync := readUntilText(t, s, slow, "FLOOD_DONE")
	if !sawResync {
		t.Fatal("expected slow viewer to trigger resync after ring overflow")
	}
}

func TestIncrementalResumeAfterSeq(t *testing.T) {
	t.Setenv("SHELL", "/bin/sh")
	t.Setenv("HOME", t.TempDir())
	t.Setenv("HISTFILE", "/dev/null")
	dir := t.TempDir()
	m := &Manager{grace: 80 * time.Millisecond, shellIdle: 2 * time.Second}
	defer m.Close()

	key := Key{Agent: "agent-1", ID: "term-inc"}
	s, v1, _, err := m.AttachWithOptions(key, dir, 80, 24, AttachOptions{
		Start: true, ClientID: "c1", Mode: "control",
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !s.Input(t.Context(), v1, []byte("stty -echo; printf 'FIRST_' && printf 'PART\\n'\r")) {
		t.Fatal("Input failed")
	}
	_, lastSeq, _ := readUntilText(t, s, v1, "FIRST_PART")
	gen := v1.Generation
	// Trigger background output while detached.
	if !s.Input(t.Context(), v1, []byte("(sleep 0.12; printf 'SECOND_' && printf 'PART\\n') &\r")) {
		t.Fatal("Input failed")
	}
	m.Detach(key, s, v1)
	time.Sleep(300 * time.Millisecond)

	s2, v2, started, err := m.AttachWithOptions(key, dir, 80, 24, AttachOptions{
		Start: false, ClientID: "c1", Mode: "control", AfterSeq: lastSeq, Generation: gen,
	}, nil)
	if err != nil || started || s2 != s {
		t.Fatalf("incremental attach failed: s=%v started=%v err=%v", s2, started, err)
	}
	defer m.Detach(key, s2, v2)
	if !v2.Incremental {
		t.Fatal("expected Incremental=true on valid AfterSeq/Generation")
	}
	out, _, _ := readUntilText(t, s2, v2, "SECOND_PART")
	if strings.Contains(out, "FIRST_PART") {
		t.Fatalf("incremental replay re-sent pre-cursor output: %q", out)
	}
}

func TestMobileControlRestoresDesktopSizeOnDetach(t *testing.T) {
	t.Setenv("SHELL", "/bin/sh")
	t.Setenv("HISTFILE", "/dev/null")
	dir := t.TempDir()
	m := &Manager{grace: 80 * time.Millisecond, shellIdle: 2 * time.Second}
	defer m.Close()

	key := Key{Agent: "agent-1", ID: "term-size"}
	s, desk, _, err := m.AttachWithOptions(key, dir, 120, 40, AttachOptions{
		Start: true, ClientID: "desk", ClientType: "desktop", Mode: "control",
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Detach(key, s, desk)

	_, mob, _, err := m.AttachWithOptions(key, dir, 48, 20, AttachOptions{
		Start: false, ClientID: "mob", ClientType: "mobile", Mode: "control",
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !s.ResizeFor(mob, 48, 20) {
		t.Fatal("mobile ResizeFor failed")
	}
	waitForCondition(t, 2*time.Second, func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.size == (Size{Cols: 48, Rows: 20})
	}, "mobile resize applied")

	// When mobile detaches, PTY restores desktop's 120x40 dimensions.
	m.Detach(key, s, mob)
	waitForCondition(t, 2*time.Second, func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.size == (Size{Cols: 120, Rows: 40})
	}, "desktop size restored after mobile detach")
}

func TestBurstResizeListAndShellIdleTTL(t *testing.T) {
	t.Setenv("SHELL", "/bin/sh")
	t.Setenv("HISTFILE", "/dev/null")
	dir := t.TempDir()
	m := &Manager{grace: 60 * time.Millisecond, shellIdle: 300 * time.Millisecond}
	defer m.Close()

	key := Key{Agent: "agent-1", Conversation: "sess-1", ID: "term-list"}
	s, v, _, err := m.AttachWithOptions(key, dir, 80, 24, AttachOptions{
		Start: true, ClientID: "desk", ClientType: "desktop", Mode: "control",
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	// Burst 100 rapid resizes: none should fail and final size must win.
	for i := range 100 {
		if !s.ResizeFor(v, 80+i, 24+(i%10)) {
			t.Fatalf("ResizeFor failed at iteration %d", i)
		}
	}
	waitForCondition(t, 2*time.Second, func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.size == (Size{Cols: 179, Rows: 33})
	}, "final coalesced resize")

	list := m.List("agent-1", "sess-1")
	if len(list) != 1 || list[0].ID != "term-list" || list[0].Status != "running" || list[0].ViewerCount != 1 {
		t.Fatalf("unexpected List result: %+v", list)
	}

	// Detach: interactive shell survives past short reconnectGrace (60ms), then
	// expires cleanly after shellIdle (300ms) WITHOUT tombstoning the ID.
	m.Detach(key, s, v)
	time.Sleep(120 * time.Millisecond)
	if len(m.List("agent-1", "sess-1")) != 1 {
		t.Fatal("interactive shell was prematurely killed by short reconnectGrace")
	}
	waitForCondition(t, 3*time.Second, func() bool {
		m.mu.Lock()
		defer m.mu.Unlock()
		return m.sessions[key] == nil
	}, "shell idle expiration")

	// Idle expiration must NOT tombstone the key so a fresh start=1 succeeds.
	s2, v2, started, err := m.AttachWithOptions(key, dir, 80, 24, AttachOptions{Start: true}, nil)
	if err != nil || !started || s2 == nil {
		t.Fatalf("restarting after idle expiration should succeed, got s=%v started=%v err=%v", s2, started, err)
	}
	m.Detach(key, s2, v2)
}

func TestEnvironmentStripsMultiplexerVars(t *testing.T) {
	base := []string{
		"PATH=/usr/bin",
		"TMUX=/tmp/tmux-1000/default,123,0",
		"TMUX_PANE=%1",
		"ZELLIJ=0",
		"ZELLIJ_SESSION_NAME=foo",
		"ELECTRON_RUN_AS_NODE=1",
		"TERM=dumb",
		"LEVER_EXECUTION_TOKEN=secret",
		"LEVER_AGENT_URL=http://127.0.0.1:4778",
		"LEVER_MCP_TOKEN=mcp-secret",
		"LEVER_MCP_TOKEN_FILE=/tmp/tok",
		"LEVER_MCP_URL=http://127.0.0.1:4778/mcp",
		"LEVER_DATA_DIR=/tmp/lever",
		"LEVER_PUSH_CONFIG=/tmp/push.json",
		"LEVER_RELAY_TOKEN=relay-secret",
	}
	env := environment(base, nil)
	for _, entry := range env {
		k, _, _ := strings.Cut(entry, "=")
		switch k {
		case "TMUX", "TMUX_PANE", "ZELLIJ", "ZELLIJ_SESSION_NAME", "ELECTRON_RUN_AS_NODE",
			"LEVER_EXECUTION_TOKEN", "LEVER_AGENT_URL", "LEVER_MCP_TOKEN", "LEVER_MCP_TOKEN_FILE",
			"LEVER_MCP_URL", "LEVER_DATA_DIR", "LEVER_PUSH_CONFIG", "LEVER_RELAY_TOKEN":
			t.Fatalf("expected %s to be stripped from terminal env", k)
		}
	}
}

func TestDaemonizedChildHoldingPTYSlaveDoesNotHangOrLeakSession(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 required to spawn a setsid daemon child inheriting the PTY slave")
	}
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "daemon.pid")
	t.Cleanup(func() {
		raw, err := os.ReadFile(pidFile)
		if err != nil {
			return
		}
		if pid, err := strconv.Atoi(strings.TrimSpace(string(raw))); err == nil && pid > 0 {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
	})

	released := make(chan struct{})
	m := &Manager{grace: 80 * time.Millisecond}
	defer m.Close()

	key := Key{Agent: "a", Worktree: "w", ID: "daemon-pty"}
	script := python + ` -c 'import subprocess, sys; p = subprocess.Popen(["sleep", "30"], start_new_session=True); open(sys.argv[1], "w").write(str(p.pid))' ` + pidFile + `; printf 'PARENT_EXITED\n'`
	started, err := m.StartCommand(key, script, dir, func() { close(released) })
	if err != nil || !started {
		t.Fatalf("StartCommand: started=%v err=%v", started, err)
	}

	sess, viewer, _, err := m.Attach(key, dir, 80, 24, false, nil)
	if err != nil || sess == nil {
		t.Fatalf("Attach: sess=%v err=%v", sess, err)
	}

	// Viewer must receive the shell's output AND observe clean stream exit
	// promptly even though the setsid child still holds the PTY slave FD open.
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	var buf strings.Builder
	for {
		frame, _, ready, resync := sess.Next(ctx, viewer)
		if resync || ready {
			continue
		}
		if frame == nil {
			break
		}
		buf.Write(frame.Data)
	}
	if ctx.Err() != nil {
		t.Fatalf("viewer hung waiting for exit with daemonized child: %v (output=%q)", ctx.Err(), buf.String())
	}
	if !strings.Contains(buf.String(), "PARENT_EXITED") {
		t.Fatalf("expected PARENT_EXITED in output, got %q", buf.String())
	}
	if code := sess.ExitCode(); code != 0 {
		t.Fatalf("ExitCode = %d, want 0", code)
	}
	select {
	case <-released:
	case <-time.After(2 * time.Second):
		t.Fatal("scope lease was not released")
	}

	// Detaching must allow the exited session to expire and free its manager slot.
	m.Detach(key, sess, viewer)
	waitForCondition(t, 2*time.Second, func() bool {
		m.mu.Lock()
		defer m.mu.Unlock()
		return m.sessions[key] == nil
	}, "eviction of exited session with daemonized child")
}

func TestSingleControllerArbitrationWebObserveAndStateBroadcast(t *testing.T) {
	t.Setenv("SHELL", "/bin/sh")
	t.Setenv("HOME", t.TempDir())
	t.Setenv("HISTFILE", "/dev/null")
	dir := t.TempDir()
	m := &Manager{grace: 80 * time.Millisecond, shellIdle: 2 * time.Second}
	defer m.Close()

	key := Key{Agent: "agent-1", ID: "term-floor"}
	s, desk, _, err := m.AttachWithOptions(key, dir, 120, 40, AttachOptions{
		Start: true, ClientID: "desk", ClientType: "desktop", Proto: 3,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Detach(key, s, desk)

	// Drain desktop initial ready so proto=3 state frames flow afterwards.
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for {
		_, _, ready, _ := s.Next(ctx, desk)
		if ready {
			break
		}
	}

	// Hub Web attaches without explicit mode: must default to observe so desktop
	// size is preserved and desktop receives a viewerCount=2 state update.
	_, web, _, err := m.AttachWithOptions(key, dir, 60, 20, AttachOptions{
		Start: false, ClientID: "hub-web", ClientType: "web", Proto: 3,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := s.ViewerMode(web); got != "observe" {
		t.Fatalf("web initial mode = %q, want observe", got)
	}
	if got := s.ViewerMode(desk); got != "control" {
		t.Fatalf("desktop mode = %q, want control", got)
	}

	// Hub Web claiming control must demote desktop to observe and resize PTY.
	s.SetMode(web, "control")
	if got := s.ViewerMode(web); got != "control" {
		t.Fatalf("web mode after claim = %q, want control", got)
	}
	if got := s.ViewerMode(desk); got != "observe" {
		t.Fatalf("desktop mode after web claim = %q, want observe", got)
	}
	waitForCondition(t, 2*time.Second, func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.size == (Size{Cols: 60, Rows: 20})
	}, "web claimed PTY size")

	// Desktop proto=3 viewer must receive a live state frame announcing demotion.
	var sawDemoted bool
	for range 16 {
		_, st, _, _ := s.Next(ctx, desk)
		if st != nil && st.Mode == "observe" && st.ControllerType == "web" && st.ViewerCount == 2 {
			sawDemoted = true
			break
		}
	}
	if !sawDemoted {
		t.Fatal("desktop did not receive state broadcast on control transfer")
	}

	// When web detaches, desktop automatically reclaims control and restores 120x40.
	m.Detach(key, s, web)
	if got := s.ViewerMode(desk); got != "control" {
		t.Fatalf("desktop mode after web detach = %q, want control", got)
	}
	waitForCondition(t, 2*time.Second, func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.size == (Size{Cols: 120, Rows: 40})
	}, "desktop size restored after web detach")
}

func TestShellIntegrationOSC133OSC7AndInitialCommand(t *testing.T) {
	zshPath, err := exec.LookPath("zsh")
	if err != nil {
		t.Skip("zsh required for live shell integration test")
	}
	t.Setenv("SHELL", zshPath)
	t.Setenv("ZDOTDIR", t.TempDir())
	t.Setenv("HISTFILE", "/dev/null")
	t.Setenv("LEVER_SHELL_INTEGRATION", "1")

	dataDir := t.TempDir()
	workspaceDir := t.TempDir()
	subDir := filepath.Join(workspaceDir, "subpkg")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	resolvedSub, err := filepath.EvalSymlinks(subDir)
	if err != nil {
		resolvedSub = subDir
	}

	m := &Manager{grace: 80 * time.Millisecond, shellIdle: 2 * time.Second}
	m.SetDataDir(dataDir)
	defer m.Close()

	key := Key{Agent: "agent-1", ID: "term-zsh"}
	s, v, _, err := m.AttachWithOptions(key, workspaceDir, 100, 30, AttachOptions{
		Start:          true,
		ClientID:       "desk",
		ClientType:     "desktop",
		Proto:          3,
		InitialCommand: "cd subpkg && printf 'INIT_CMD_OK\\n'",
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Detach(key, s, v)

	readUntilText(t, s, v, "INIT_CMD_OK")

	// Live OSC 7 must update Directory() and List() cwd after cd subpkg.
	waitForCondition(t, 4*time.Second, func() bool {
		got := s.Directory()
		if resolved, err := filepath.EvalSymlinks(got); err == nil {
			got = resolved
		}
		return got == resolvedSub
	}, "live OSC 7 cwd update")

	// Run a failing command and verify OSC 133 captures lastCommand & exitCode.
	if !s.Input(t.Context(), v, []byte("sh -c 'echo BOOM_ERR; exit 3'\r")) {
		t.Fatal("Input failed")
	}
	readUntilText(t, s, v, "BOOM_ERR")
	waitForCondition(t, 4*time.Second, func() bool {
		list := m.List("agent-1", "")
		return len(list) == 1 && list[0].LastExitCode != nil && *list[0].LastExitCode == 3
	}, "live OSC 133 exit code capture")

	snap, err := m.Snapshot(key, 40, DefaultSnapshotBytes)
	if err != nil {
		t.Fatal(err)
	}
	if snap.ExitCode == nil || *snap.ExitCode != 3 {
		t.Fatalf("Snapshot ExitCode = %v, want 3", snap.ExitCode)
	}
	if !strings.Contains(snap.Text, "BOOM_ERR") {
		t.Fatalf("Snapshot Text = %q, want BOOM_ERR", snap.Text)
	}
}

func TestColdHistoryPersistsAcrossRestartAndClearsOnTerminate(t *testing.T) {
	t.Setenv("SHELL", "/bin/sh")
	t.Setenv("HOME", t.TempDir())
	t.Setenv("HISTFILE", "/dev/null")
	dataDir := t.TempDir()
	workspaceDir := t.TempDir()
	key := Key{Agent: "agent-1", ID: "term-cold"}

	m1 := &Manager{grace: 80 * time.Millisecond, shellIdle: 2 * time.Second}
	m1.SetDataDir(dataDir)
	s1, v1, _, err := m1.AttachWithOptions(key, workspaceDir, 90, 24, AttachOptions{
		Start: true, ClientID: "desk", ClientType: "desktop",
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !s1.Input(t.Context(), v1, []byte("stty -echo; printf 'PERSISTED_LINE_42\\n'\r")) {
		t.Fatal("Input failed")
	}
	readUntilText(t, s1, v1, "PERSISTED_LINE_42")
	// Simulate clean server shutdown / desktop update restart.
	m1.Close()

	// Fresh Manager with the same DataDir cold-restores prior scrollback + divider.
	m2 := &Manager{grace: 80 * time.Millisecond, shellIdle: 2 * time.Second}
	m2.SetDataDir(dataDir)
	defer m2.Close()
	s2, v2, started, err := m2.AttachWithOptions(key, workspaceDir, 90, 24, AttachOptions{
		Start: true, ClientID: "desk", ClientType: "desktop",
	}, nil)
	if err != nil || !started || s2 == nil {
		t.Fatalf("cold restore attach failed: s=%v started=%v err=%v", s2, started, err)
	}
	if !v2.Restored {
		t.Fatal("expected Viewer.Restored=true on cold restore")
	}
	out, _, _ := readUntilText(t, s2, v2, "Session restored")
	if !strings.Contains(out, "PERSISTED_LINE_42") {
		t.Fatalf("cold restore replay missing persisted output: %q", out)
	}

	// Explicit Terminate must delete the persisted cold history.
	m2.Terminate(key)
	if _, ok := loadPersistedHistory(dataDir, key); ok {
		t.Fatal("expected Terminate to delete persisted cold history")
	}
}

func TestStartCommandWithEnvAndShellExtraEnvInjectsWorktreeVars(t *testing.T) {
	t.Setenv("SHELL", "/bin/sh")
	t.Setenv("HOME", t.TempDir())
	t.Setenv("HISTFILE", "/dev/null")
	t.Setenv("LEVER_EXECUTION_TOKEN", "should-be-stripped")
	dir := t.TempDir()
	outPath := filepath.Join(dir, "env.txt")
	m := &Manager{grace: 80 * time.Millisecond}
	defer m.Close()

	done := make(chan struct{})
	key := Key{Agent: "a", Worktree: "w1", ID: "setup-env"}
	extra := []string{
		"LEVER_SOURCE_ROOT=/tmp/main-repo",
		"LEVER_WORKTREE_SLOT=3",
		"LEVER_PORT_OFFSET=300",
	}
	script := `printf '%s|%s|%s|%s' "$LEVER_SOURCE_ROOT" "$LEVER_WORKTREE_SLOT" "$LEVER_PORT_OFFSET" "${LEVER_EXECUTION_TOKEN:-}" > ` + outPath
	started, err := m.StartCommandWithEnv(key, script, dir, extra, func() { close(done) })
	if err != nil || !started {
		t.Fatalf("StartCommandWithEnv: started=%v err=%v", started, err)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("StartCommandWithEnv did not complete in time")
	}
	raw, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != "/tmp/main-repo|3|300|" {
		t.Fatalf("unexpected setup env output: %q", string(raw))
	}

	// Interactive shell attached with ExtraEnv must also expose worktree vars.
	shellKey := Key{Agent: "a", Conversation: "s1", ID: "shell-env"}
	sess, viewer, started, err := m.AttachWithOptions(shellKey, dir, 90, 24, AttachOptions{
		Start:      true,
		ClientID:   "desk",
		ClientType: "desktop",
		ExtraEnv:   extra,
	}, nil)
	if err != nil || !started || sess == nil {
		t.Fatalf("AttachWithOptions: s=%v started=%v err=%v", sess, started, err)
	}
	if !sess.Input(t.Context(), viewer, []byte("printf 'WT=%s|%s|%s\\n' \"$LEVER_SOURCE_ROOT\" \"$LEVER_WORKTREE_SLOT\" \"$LEVER_PORT_OFFSET\"\r")) {
		t.Fatal("Input failed")
	}
	readUntilText(t, sess, viewer, "WT=/tmp/main-repo|3|300")
}
