//go:build darwin || linux

package device

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestOutputCommandDescendantPolicies(t *testing.T) {
	// 1. Default OutputCommand reaps lingering same-group descendants on exit.
	pidFile1 := filepath.Join(t.TempDir(), "child1.pid")
	cmd1 := Command("/bin/sh", "-c", `sleep 30 >/dev/null 2>&1 & echo $! > "$1"`, "sh", pidFile1)
	if _, err := OutputCommand(context.Background(), cmd1); err != nil {
		t.Fatalf("OutputCommand failed: %v", err)
	}
	pid1 := readPIDFile(t, pidFile1)
	if obs, ok := observeProcess(pid1); ok && !obs.zombie {
		t.Fatalf("expected OutputCommand to reap in-group descendant %d, still alive", pid1)
	}

	// 2. OutputCommandPreserveDescendants allows clean-exit descendants to survive.
	pidFile2 := filepath.Join(t.TempDir(), "child2.pid")
	cmd2 := Command("/bin/sh", "-c", `sleep 30 >/dev/null 2>&1 & echo $! > "$1"`, "sh", pidFile2)
	if _, err := OutputCommandPreserveDescendants(context.Background(), cmd2); err != nil {
		t.Fatalf("OutputCommandPreserveDescendants failed: %v", err)
	}
	pid2 := readPIDFile(t, pidFile2)
	t.Cleanup(func() {
		if proc, err := os.FindProcess(pid2); err == nil {
			_ = proc.Kill()
		}
	})
	if obs, ok := observeProcess(pid2); !ok || obs.zombie {
		t.Fatalf("expected OutputCommandPreserveDescendants to preserve descendant %d", pid2)
	}
}

func TestCrashOrphanLedgerSafetyAndReap(t *testing.T) {
	ledgerDir := t.TempDir()

	// Create a genuinely exited owner PID so owner-liveness check sees it as dead.
	deadOwnerCmd := Command("/bin/sh", "-c", "exit 0")
	deadOwner, err := StartManaged(deadOwnerCmd)
	if err != nil {
		t.Fatal(err)
	}
	deadOwnerPID := deadOwnerCmd.Process.Pid
	_ = deadOwner.Wait()

	// 1. Live orphan process whose recorded owner is dead -> MUST be reaped.
	orphanCmd := Command("/bin/sh", "-c", "sleep 30")
	orphan, err := StartManaged(orphanCmd)
	if err != nil {
		t.Fatal(err)
	}
	defer orphan.Kill()
	orphanObs, ok := observeProcess(orphanCmd.Process.Pid)
	if !ok {
		t.Fatal("failed to observe orphan process")
	}
	writeLedgerFixture(t, ledgerDir, ledgerEntry{
		Version: ledgerVersion,
		BootID:  currentBootID(),
		Owner:   processIdentity{PID: deadOwnerPID, Start: "0.000001"},
		Leader:  processIdentity{PID: orphanObs.pid, Start: orphanObs.start},
		PGID:    orphanObs.pgid,
		Kind:    "provider",
	})

	// 2. Live process owned by THIS live host -> MUST NOT be touched.
	liveOwnerCmd := Command("/bin/sh", "-c", "sleep 30")
	liveOwnerProc, err := StartManaged(liveOwnerCmd)
	if err != nil {
		t.Fatal(err)
	}
	defer liveOwnerProc.Kill()
	liveObs, ok := observeProcess(liveOwnerCmd.Process.Pid)
	if !ok {
		t.Fatal("failed to observe live-owned process")
	}
	selfID, ok := selfIdentity()
	if !ok {
		t.Fatal("failed to observe self identity")
	}
	liveOwnedPath := writeLedgerFixture(t, ledgerDir, ledgerEntry{
		Version: ledgerVersion,
		BootID:  currentBootID(),
		Owner:   selfID,
		Leader:  processIdentity{PID: liveObs.pid, Start: liveObs.start},
		PGID:    liveObs.pgid,
		Kind:    "provider",
	})

	// 3. Mismatched start time (simulated PID reuse) with dead owner -> MUST NOT kill, MUST clean stale file.
	reusedPath := filepath.Join(ledgerDir, fmt.Sprintf("%d-reused.json", liveObs.pid))
	rawReused, _ := json.Marshal(ledgerEntry{
		Version: ledgerVersion,
		BootID:  currentBootID(),
		Owner:   processIdentity{PID: deadOwnerPID, Start: "0.000001"},
		Leader:  processIdentity{PID: liveObs.pid, Start: "wrong-start-time"},
		PGID:    liveObs.pgid,
		Kind:    "provider",
	})
	if err := os.WriteFile(reusedPath, rawReused, 0o600); err != nil {
		t.Fatal(err)
	}

	reaped := ReapOrphanProcesses(context.Background(), ledgerDir)
	if reaped != 1 {
		t.Fatalf("ReapOrphanProcesses = %d, want 1", reaped)
	}
	select {
	case <-orphan.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("orphaned process was not stopped")
	}
	select {
	case <-liveOwnerProc.Done():
		t.Fatal("live-owned process was mistakenly stopped")
	default:
	}
	if _, err := os.Stat(liveOwnedPath); err != nil {
		t.Fatalf("live-owned ledger entry should remain intact: %v", err)
	}
	if _, err := os.Stat(reusedPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stale mismatched ledger entry should have been removed: %v", err)
	}
}

func writeLedgerFixture(t *testing.T, dir string, entry ledgerEntry) string {
	t.Helper()
	raw, err := json.Marshal(entry)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, ledgerFileName(entry.Leader))
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}
