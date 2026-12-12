package httpapi_test

import (
	"bufio"
	"bytes"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"lever/internal/app"
	"lever/internal/httpapi"
	"lever/internal/model"
	"lever/internal/store"
)

// TestMain gives native CLIs an isolated HOME. Build Lever using the same Go
// environment that compiled the test, then launch it with the fixture CLIs.
var buildEnvironment = os.Environ()

func TestBackendCrashRecoveryAndRestartBusyCheck(t *testing.T) {
	dir, root := t.TempDir(), t.TempDir()
	if out, err := exec.Command("git", "-C", root, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("init test scope: %v %s", err, out)
	}
	file := filepath.Join(t.TempDir(), "lever")
	if runtime.GOOS == "windows" {
		file += ".exe"
	}
	build := exec.Command("go", "build", "-tags", "dev", "-o", file, "../../cmd/lever")
	build.Env = buildEnvironment
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build Lever: %v\n%s", err, out)
	}
	var backend *exec.Cmd
	var log bytes.Buffer
	f := &fixture{t: t, root: root}
	start := func() {
		t.Helper()
		backend = exec.Command(file, "--data-dir", dir, "--listen", "127.0.0.1:0")
		output, err := backend.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		backend.Stderr = &log
		if err = backend.Start(); err != nil {
			t.Fatal(err)
		}
		line, err := bufio.NewReader(output).ReadString('\n')
		if err != nil {
			backend.Wait()
			t.Fatalf("start server: %v\n%s", err, &log)
		}
		u, err := url.Parse(strings.TrimPrefix(strings.TrimSpace(line), "Lever: "))
		if err != nil {
			t.Fatal(err)
		}
		f.s = &httpapi.Server{URL: u.Scheme + "://" + u.Host, Token: strings.TrimPrefix(u.Fragment, "token=")}
	}
	killBackend := func() {
		if backend != nil && backend.ProcessState == nil {
			_ = backend.Process.Kill()
			_ = backend.Wait()
		}
	}
	start()
	db, err := store.OpenConnection(dir)
	if err != nil {
		t.Fatal(err)
	}
	f.a = &app.App{Store: &store.Store{DB: db, Dir: dir}}
	t.Cleanup(func() {
		killBackend()
		db.Close()
	})

	for _, id := range []string{"codex", "claude"} {
		f.request("POST", "/provider-candidates/lever."+id+"/"+id, nil, 200, nil)
	}

	claudeChat := f.chat(f.agent("claude"))
	approval := f.send(claudeChat.ID, "main", "", "[claude-approval]")
	var queued model.Run
	f.request("POST", "/messages", model.SendInput{
		CommandID: app.ID(), ChatID: claudeChat.ID, Operation: "main",
		Delivery: "queue", Text: "After resolution",
	}, 200, &queued)
	f.wait(approval.ID, "waiting_user")
	f.wait(queued.ID, "queued")

	codexChat := f.chat(f.agent("codex"))
	pausable := f.send(codexChat.ID, "main", "", "[pausable] Keep across restart")
	for deadline := time.Now().Add(8 * time.Second); ; time.Sleep(15 * time.Millisecond) {
		f.request("GET", "/runs/"+pausable.ID, nil, 200, &pausable)
		if pausable.CanPause {
			break
		}
		if time.Now().After(deadline) || !model.Active(pausable.Status) {
			t.Fatalf("run did not become pausable: %s: %s", pausable.Status, pausable.Error)
		}
	}
	f.request("POST", "/runs/"+pausable.ID+"/pause", nil, 200, nil)
	paused := f.wait(pausable.ID, "paused")

	// While approval is waiting_user, desktop updates must treat the backend as busy.
	if busy, err := store.DesktopRestartBusy(dir); err != nil || !busy {
		t.Fatalf("expected DesktopRestartBusy=true while run is active, got busy=%v err=%v", busy, err)
	}

	// Simulate an unexpected backend crash while approval is in flight.
	oldPID := backend.Process.Pid
	killBackend()
	start()
	if backend.Process.Pid == oldPID {
		t.Fatal("expected a replacement backend")
	}

	// Unfinished Claude run transitions to unknown, its pending request expires,
	// its session queue pauses safely, and the paused Codex run remains paused.
	// Wait for HTTP availability first so StartRestartRecovery has already
	// claimed any restart-recovery run before waiting for it to settle to unknown.
	var view model.Overview
	f.request("GET", "/overview", nil, 200, &view)
	f.wait(approval.ID, "unknown")
	f.request("GET", "/overview", nil, 200, &view)
	if len(view.Requests) != 0 {
		t.Fatalf("expected pending requests to expire after backend crash, got %+v", view.Requests)
	}
	f.wait(queued.ID, "queued")
	f.wait(pausable.ID, "paused")

	// Resolve unknown run, resume session queue, and resume paused Codex run.
	f.request("POST", "/runs/"+approval.ID+"/resolve", map[string]bool{"confirmedStopped": true}, 200, nil)
	f.wait(approval.ID, "interrupted")
	f.request("POST", "/sessions/"+approval.SessionID+"/queue/resume", struct{}{}, 200, nil)
	f.wait(queued.ID, "completed")

	f.request("POST", "/runs/"+pausable.ID+"/resume", map[string]string{"nativeTurnId": *paused.NativeTurnID}, 200, nil)
	f.wait(pausable.ID, "completed")

	// Once all active and queued runs have finished, desktop restart is unblocked.
	if busy, err := store.DesktopRestartBusy(dir); err != nil || busy {
		t.Fatalf("expected DesktopRestartBusy=false once all runs complete, got busy=%v err=%v", busy, err)
	}
}
