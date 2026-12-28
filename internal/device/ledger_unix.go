//go:build darwin || linux

package device

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	ledgerVersion          = 1
	ledgerTermGrace        = 2 * time.Second
	ledgerKillWait         = time.Second
	ledgerPollInterval     = 50 * time.Millisecond
	ledgerStaleTempMaxAge  = 10 * time.Second
)

type processIdentity struct {
	PID   int    `json:"pid"`
	Start string `json:"start"`
}

type ledgerEntry struct {
	Version int             `json:"version"`
	BootID  string          `json:"bootId,omitempty"`
	Owner   processIdentity `json:"owner"`
	Leader  processIdentity `json:"leader"`
	PGID    int             `json:"pgid"`
	Kind    string          `json:"kind,omitempty"`
}

type observedProcess struct {
	pid    int
	pgid   int
	start  string
	zombie bool
}

var (
	ownerIdentityOnce sync.Once
	ownerIdentityVal  processIdentity
	ownerIdentityOK   bool
)

func selfIdentity() (processIdentity, bool) {
	ownerIdentityOnce.Do(func() {
		pid := os.Getpid()
		if obs, ok := observeProcess(pid); ok && obs.start != "" {
			ownerIdentityVal = processIdentity{PID: pid, Start: obs.start}
			ownerIdentityOK = true
		}
	})
	return ownerIdentityVal, ownerIdentityOK
}

func ledgerFileName(leader processIdentity) string {
	return fmt.Sprintf("%d-%s.json", leader.PID, leader.Start)
}

func registerLedgerProcess(pid int, kind string) func() {
	cfg := activeLedger.Load()
	if cfg == nil || cfg.dir == "" || pid <= 1 {
		return nil
	}
	owner, ok := selfIdentity()
	if !ok {
		return nil
	}
	leader, ok := observeProcess(pid)
	if !ok || leader.zombie || leader.start == "" || leader.pgid <= 1 {
		return nil
	}
	entry := ledgerEntry{
		Version: ledgerVersion,
		BootID:  currentBootID(),
		Owner:   owner,
		Leader:  processIdentity{PID: leader.pid, Start: leader.start},
		PGID:    leader.pgid,
		Kind:    kind,
	}
	if err := os.MkdirAll(cfg.dir, 0o700); err != nil {
		return nil
	}
	body, err := json.Marshal(entry)
	if err != nil {
		return nil
	}
	finalPath := filepath.Join(cfg.dir, ledgerFileName(entry.Leader))
	tmpPath := filepath.Join(cfg.dir, "."+ledgerFileName(entry.Leader)+".tmp")
	if err := os.WriteFile(tmpPath, body, 0o600); err != nil {
		return nil
	}
	if err := os.Rename(tmpPath, finalPath); err != nil {
		_ = os.Remove(tmpPath)
		return nil
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			_ = os.Remove(finalPath)
		})
	}
}

func reapOrphanProcesses(ctx context.Context, dir string) int {
	if dir == "" {
		return 0
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	boot := currentBootID()
	selfPID := os.Getpid()
	now := time.Now()
	var (
		wg      sync.WaitGroup
		mu      sync.Mutex
		stopped int
	)
	for _, item := range entries {
		if item.IsDir() {
			continue
		}
		name := item.Name()
		path := filepath.Join(dir, name)
		if strings.HasSuffix(name, ".tmp") {
			if info, err := item.Info(); err == nil && now.Sub(info.ModTime()) > ledgerStaleTempMaxAge {
				_ = os.Remove(path)
			}
			continue
		}
		if !strings.HasSuffix(name, ".json") {
			continue
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		var entry ledgerEntry
		if err := json.Unmarshal(raw, &entry); err != nil || entry.Version != ledgerVersion || entry.PGID <= 1 || entry.Leader.PID <= 1 || entry.Leader.Start == "" {
			_ = os.Remove(path)
			continue
		}
		if entry.BootID != "" && boot != "" && entry.BootID != boot {
			_ = os.Remove(path)
			continue
		}
		if entry.Owner.PID == selfPID {
			continue
		}
		if entry.Owner.PID > 0 && entry.Owner.Start != "" {
			if owner, ok := observeProcess(entry.Owner.PID); ok && !owner.zombie && owner.start == entry.Owner.Start {
				continue
			}
		}
		leader, ok := observeProcess(entry.Leader.PID)
		if !ok || leader.zombie || leader.start != entry.Leader.Start || leader.pgid != entry.PGID {
			_ = os.Remove(path)
			continue
		}
		wg.Add(1)
		go func(pgid int, recordPath string) {
			defer wg.Done()
			if stopOrphanGroup(ctx, pgid) {
				mu.Lock()
				stopped++
				mu.Unlock()
			}
			_ = os.Remove(recordPath)
		}(entry.PGID, path)
	}
	wg.Wait()
	return stopped
}

func stopOrphanGroup(ctx context.Context, pgid int) bool {
	if pgid <= 1 {
		return false
	}
	if err := signalProcessGroup(pgid, syscall.SIGTERM); errors.Is(err, syscall.ESRCH) || onlyExitingMembers(err) {
		return false
	}
	if waitGroupGone(ctx, pgid, ledgerTermGrace) {
		return true
	}
	_ = signalProcessGroup(pgid, syscall.SIGKILL)
	_ = waitGroupGone(ctx, pgid, ledgerKillWait)
	return true
}

func waitGroupGone(ctx context.Context, pgid int, limit time.Duration) bool {
	deadline := time.Now().Add(limit)
	for {
		err := signalProcessGroup(pgid, 0)
		if errors.Is(err, syscall.ESRCH) || onlyExitingMembers(err) {
			return true
		}
		if !time.Now().Before(deadline) {
			return false
		}
		timer := time.NewTimer(ledgerPollInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return false
		case <-timer.C:
		}
	}
}
