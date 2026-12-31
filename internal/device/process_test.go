package device

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestExecutableUsesChildEnvironment(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("LEVER_CODEX_PATH", "")
	name := "codex"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	install := func(dir string) string {
		t.Helper()
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte("fixture"), 0700); err != nil {
			t.Fatal(err)
		}
		return path
	}
	old := install(filepath.Join(home, "old-node", "bin"))
	current := install(filepath.Join(home, ".local", "bin"))
	t.Setenv("PATH", filepath.Dir(old))
	if got, err := Executable("codex"); err != nil || got != current {
		t.Fatalf("expected user installation %q, got %q: %v", current, got, err)
	}
	t.Setenv("LEVER_CODEX_PATH", old)
	if got, err := Executable("codex"); err != nil || got != old {
		t.Fatalf("explicit runtime path was ignored: %q, %v", got, err)
	}
	t.Setenv("LEVER_CODEX_PATH", filepath.Join(home, "missing"))
	if _, err := Executable("codex"); err == nil {
		t.Fatal("invalid override silently fell back to another runtime")
	}
}

func TestStripControlPlaneEnv(t *testing.T) {
	in := []string{
		"PATH=/usr/bin:/bin",
		"HOME=/var/tmp/tester",
		"LEVER_CODEX_PATH=/opt/bin/codex",
		"LEVER_EXECUTION_TOKEN=secret-exec",
		"lever_agent_url=http://127.0.0.1:4778",
		"LEVER_MCP_TOKEN=secret-mcp",
		"LEVER_MCP_TOKEN_FILE=/tmp/token",
		"LEVER_MCP_URL=http://127.0.0.1:4778/mcp",
		"LEVER_MCP_BRIDGE_URL=http://127.0.0.1:4778/bridge",
		"LEVER_MCP_BRIDGE_HEADERS={}",
		"LEVER_DATA_DIR=/tmp/lever-data",
		"LEVER_PUSH_CONFIG=/tmp/push.json",
		"LEVER_RELAY_TOKEN=relay-secret",
		"lever_relay_url=wss://relay.example",
		"CUSTOM_VAR=keep",
	}
	got := StripControlPlaneEnv(in)
	gotMap := map[string]string{}
	for _, entry := range got {
		k, v, _ := strings.Cut(entry, "=")
		gotMap[k] = v
	}
	for _, kept := range []string{"PATH", "HOME", "LEVER_CODEX_PATH", "CUSTOM_VAR"} {
		if _, ok := gotMap[kept]; !ok {
			t.Fatalf("expected %s to be preserved, got %v", kept, got)
		}
	}
	for _, stripped := range []string{
		"LEVER_EXECUTION_TOKEN", "lever_agent_url", "LEVER_MCP_TOKEN",
		"LEVER_MCP_TOKEN_FILE", "LEVER_MCP_URL", "LEVER_MCP_BRIDGE_URL",
		"LEVER_MCP_BRIDGE_HEADERS", "LEVER_DATA_DIR", "LEVER_PUSH_CONFIG",
		"LEVER_RELAY_TOKEN", "lever_relay_url",
	} {
		if _, leaked := gotMap[stripped]; leaked {
			t.Fatalf("expected %s to be stripped, got %v", stripped, got)
		}
	}
}

func TestReadLineLargeAndBounded(t *testing.T) {
	// Payload exceeding 32 MiB (the old bufio.Scanner ceiling) must succeed under DefaultFrameLimit.
	const over32MiB = 33 << 20
	big := bytes.Repeat([]byte("a"), over32MiB)
	var stream bytes.Buffer
	stream.Write(big)
	stream.WriteString("\r\nshort\ntail")

	r := bufio.NewReaderSize(&stream, 4096)
	line1, err := ReadLine(r, DefaultFrameLimit)
	if err != nil || len(line1) != over32MiB {
		t.Fatalf("line1 len=%d err=%v, want %d nil", len(line1), err, over32MiB)
	}
	line2, err := ReadLine(r, DefaultFrameLimit)
	if err != nil || string(line2) != "short" {
		t.Fatalf("line2 = %q (%v), want short", line2, err)
	}
	line3, err := ReadLine(r, DefaultFrameLimit)
	if err != nil || string(line3) != "tail" {
		t.Fatalf("line3 = %q (%v), want tail", line3, err)
	}
	if _, err := ReadLine(r, DefaultFrameLimit); !errors.Is(err, io.EOF) {
		t.Fatalf("expected io.EOF, got %v", err)
	}

	// Exact limit with CRLF split across bufio buffer boundary must succeed.
	exact := bytes.Repeat([]byte("x"), 20)
	rExact := bufio.NewReaderSize(bytes.NewReader(append(exact, '\r', '\n')), 16)
	gotExact, err := ReadLine(rExact, 20)
	if err != nil || !bytes.Equal(gotExact, exact) {
		t.Fatalf("exact limit failed: got %d bytes, err=%v", len(gotExact), err)
	}

	// Exceeding limit by 1 byte must fail with ErrFrameTooLong.
	tooBig := bytes.Repeat([]byte("y"), 21)
	rTooBig := bufio.NewReaderSize(bytes.NewReader(append(tooBig, '\n')), 16)
	if _, err := ReadLine(rTooBig, 20); !errors.Is(err, ErrFrameTooLong) {
		t.Fatalf("expected ErrFrameTooLong, got %v", err)
	}
}

func TestStartFramesLargeFrameAndErrorPreservesStderr(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX sh fixture")
	}

	// 1. Frame larger than the 64 KiB reader buffer succeeds cleanly.
	bigPayload := strings.Repeat("x", 256<<10)
	cmd := Command("/bin/sh", "-c", `printf '{"data":"'; head -c 262144 /dev/zero | tr '\0' 'x'; printf '"}\n'`)
	p, err := Start(cmd)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	select {
	case frame, ok := <-p.Frames:
		if !ok {
			t.Fatalf("process closed without emitting large frame: %v", p.Error())
		}
		if !strings.Contains(string(frame), bigPayload) {
			t.Fatalf("unexpected large frame len=%d", len(frame))
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for large frame")
	}
	if err := p.Error(); err != nil {
		t.Fatalf("unexpected process error: %v", err)
	}

	// 2. When a frame exceeds the configured ceiling AND stderr is non-empty,
	// Process.Error() must preserve BOTH ErrFrameTooLong and stderr text.
	cmd2 := Command("/bin/sh", "-c", `echo "benign stderr warning" >&2; printf '{"msg":"%s"}\n' "$(head -c 512 /dev/zero | tr '\0' 'z')"`)
	p2, err := StartFrames(cmd2, 128)
	if err != nil {
		t.Fatal(err)
	}
	defer p2.Close()
	for range p2.Frames {
	}
	err2 := p2.Error()
	if err2 == nil {
		t.Fatal("expected error for oversized frame")
	}
	if !errors.Is(err2, ErrFrameTooLong) {
		t.Fatalf("Process.Error() dropped ErrFrameTooLong when stderr was non-empty: %v", err2)
	}
	if !strings.Contains(err2.Error(), "benign stderr warning") {
		t.Fatalf("Process.Error() dropped stderr detail: %v", err2)
	}
}

func TestStartManagedLifecycleAndSIGTERMGrace(t *testing.T) {
	if _, err := StartManaged(nil); err == nil {
		t.Fatal("expected error for nil cmd")
	}
	if runtime.GOOS == "windows" {
		t.Skip("POSIX sh fixture")
	}

	// 1. Stop(grace) delivers SIGTERM first so signal-aware children exit cleanly.
	marker := filepath.Join(t.TempDir(), "sigterm.marker")
	ready := filepath.Join(t.TempDir(), "ready")
	cmd := Command("/bin/sh", "-c", `trap 'echo caught > "$1"; exit 0' TERM; echo ok > "$2"; while true; do sleep 1; done`, "sh", marker, ready)
	managed, err := StartManaged(cmd)
	if err != nil {
		t.Fatalf("StartManaged failed: %v", err)
	}
	waitForFile(t, ready, 3*time.Second)
	managed.Stop(2 * time.Second)
	if data, err := os.ReadFile(marker); err != nil || strings.TrimSpace(string(data)) != "caught" {
		t.Fatalf("expected SIGTERM handler to run before kill; marker=%q err=%v", string(data), err)
	}

	// 2. Stop(grace) escalates to SIGKILL when a child ignores SIGTERM.
	ready2 := filepath.Join(t.TempDir(), "ready2")
	cmd2 := Command("/bin/sh", "-c", `trap '' TERM; echo ok > "$1"; while true; do sleep 1; done`, "sh", ready2)
	managed2, err := StartManaged(cmd2)
	if err != nil {
		t.Fatalf("StartManaged failed: %v", err)
	}
	waitForFile(t, ready2, 3*time.Second)
	start := time.Now()
	managed2.Stop(150 * time.Millisecond)
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("Stop took too long to escalate to SIGKILL: %v", elapsed)
	}
	// Repeating Stop after reap must be a safe no-op.
	managed2.Stop(0)
}

func TestProcessCloseDoesNotDeadlockOnDetachedGrandchildStdout(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX setsid fixture")
	}

	grandchildPIDFile := filepath.Join(t.TempDir(), "grandchild.pid")
	cmd := Command(os.Args[0], "-test.run=^TestHelperDetachedGrandchild$")
	cmd.Env = append(cmd.Env,
		"LEVER_TEST_DETACHED_HELPER=leader",
		"LEVER_TEST_GRANDCHILD_PID_FILE="+grandchildPIDFile,
	)
	p, err := Start(cmd)
	if err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	p.stdinCloseGrace = 50 * time.Millisecond
	p.termGrace = 100 * time.Millisecond
	p.ioDrainTimeout = 200 * time.Millisecond
	p.closeDrain = 100 * time.Millisecond

	select {
	case frame, ok := <-p.Frames:
		if !ok || !strings.Contains(string(frame), "ready") {
			t.Fatalf("unexpected ready frame: ok=%v frame=%q err=%v", ok, string(frame), p.Error())
		}
	case <-time.After(5 * time.Second):
		p.Terminate()
		t.Fatal("timed out waiting for helper ready frame")
	}

	gcPID := readPIDFile(t, grandchildPIDFile)
	t.Cleanup(func() {
		if proc, err := os.FindProcess(gcPID); err == nil {
			_ = proc.Kill()
		}
	})

	done := make(chan struct{})
	go func() {
		defer close(done)
		p.Close()
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("Process.Close() deadlocked on detached grandchild holding stdout/stderr")
	}

	// Process tree must be marked reaped so subsequent Close calls never signal a reused PID.
	p.tree.mu.Lock()
	reaped := p.tree.reaped
	p.tree.mu.Unlock()
	if !reaped {
		t.Fatal("expected processTree to be marked reaped after Close")
	}
	p.Close()
}

func TestHelperDetachedGrandchild(t *testing.T) {
	mode := os.Getenv("LEVER_TEST_DETACHED_HELPER")
	if mode == "" {
		return
	}
	switch mode {
	case "grandchild":
		time.Sleep(30 * time.Second)
		os.Exit(0)
	case "leader":
		gc := exec.Command(os.Args[0], "-test.run=^TestHelperDetachedGrandchild$")
		gc.Env = append(os.Environ(), "LEVER_TEST_DETACHED_HELPER=grandchild")
		gc.Stdout = os.Stdout
		gc.Stderr = os.Stderr
		Detach(gc)
		if err := gc.Start(); err != nil {
			os.Exit(2)
		}
		_ = os.WriteFile(os.Getenv("LEVER_TEST_GRANDCHILD_PID_FILE"), []byte(strconv.Itoa(gc.Process.Pid)), 0o600)
		_, _ = os.Stdout.WriteString("{\"ready\":true}\n")
		time.Sleep(30 * time.Second)
		os.Exit(0)
	}
}

func waitForFile(t *testing.T, path string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if info, err := os.Stat(path); err == nil && info.Size() > 0 {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", path)
}

func readPIDFile(t *testing.T, path string) int {
	t.Helper()
	waitForFile(t, path, 3*time.Second)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || pid <= 1 {
		t.Fatalf("invalid pid %q: %v", string(raw), err)
	}
	return pid
}

func TestProcessCloseDoesNotDeadlockOnBlockedSend(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX sh fixture")
	}
	// Spawn a child that never reads stdin so the OS pipe buffer fills up and
	// Process.Send blocks inside json.Encoder.Encode while holding p.mu.
	cmd := Command("/bin/sh", "-c", `trap '' TERM; printf '{"ready":true}\n'; sleep 30`)
	p, err := Start(cmd)
	if err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	p.stdinCloseGrace = 30 * time.Millisecond
	p.termGrace = 50 * time.Millisecond

	select {
	case <-p.Frames:
	case <-time.After(3 * time.Second):
		p.Terminate()
		t.Fatal("timed out waiting for child ready frame")
	}

	payload := map[string]string{"blob": strings.Repeat("x", 32<<10)}
	sendDone := make(chan error, 1)
	go func() {
		for range 128 {
			if err := p.Send(payload); err != nil {
				sendDone <- err
				return
			}
		}
		sendDone <- nil
	}()
	// Give the sender a moment to fill the pipe buffer and block in Write.
	time.Sleep(50 * time.Millisecond)

	closeDone := make(chan struct{})
	go func() {
		defer close(closeDone)
		p.Close()
	}()

	select {
	case <-closeDone:
	case <-time.After(3 * time.Second):
		p.Terminate()
		t.Fatal("Process.Close deadlocked while Process.Send was blocked on a full stdin pipe")
	}
	select {
	case err := <-sendDone:
		if err == nil {
			t.Fatal("expected blocked Send to fail once Close closed stdin")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("blocked Send goroutine did not unblock after Process.Close")
	}
}
