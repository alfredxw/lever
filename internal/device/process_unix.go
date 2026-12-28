//go:build !windows

package device

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const processTreeFinishTimeout = time.Second

func joinSearchPath(paths []string) string {
	return strings.Join(paths, string(os.PathListSeparator))
}

func resolveShebang(path string, args []string) (string, []string) {
	return path, args
}

func HideWindow(*exec.Cmd) {}

func configure(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	// A child launched with Setsid is already its own process group leader;
	// setting both Setsid and Setpgid fails forkExec with EPERM on POSIX.
	if !cmd.SysProcAttr.Setsid {
		cmd.SysProcAttr.Setpgid = true
	}
}

func supportsGracefulSignal() bool { return true }

type processTree struct {
	mu     sync.Mutex
	pgid   int
	proc   *os.Process
	reaped bool
}

func prepareProcessTree(cmd *exec.Cmd) (*processTree, error) {
	configure(cmd)
	return &processTree{}, nil
}

func (t *processTree) attachAndResume(cmd *exec.Cmd) error {
	if cmd == nil || cmd.Process == nil {
		return errors.New("process has not started")
	}
	t.mu.Lock()
	t.pgid = cmd.Process.Pid
	t.proc = cmd.Process
	t.mu.Unlock()
	return nil
}

func (t *processTree) terminate() error {
	t.mu.Lock()
	if t.reaped {
		t.mu.Unlock()
		return nil
	}
	pgid, proc := t.pgid, t.proc
	t.mu.Unlock()

	if pgid <= 1 {
		if proc != nil {
			_ = proc.Signal(syscall.SIGTERM)
		}
		return nil
	}
	err := signalProcessGroup(pgid, syscall.SIGTERM)
	if err == nil || errors.Is(err, syscall.ESRCH) || onlyExitingMembers(err) {
		return nil
	}
	if proc != nil {
		return proc.Signal(syscall.SIGTERM)
	}
	return err
}

func (t *processTree) kill() error {
	t.mu.Lock()
	if t.reaped {
		t.mu.Unlock()
		return nil
	}
	pgid, proc := t.pgid, t.proc
	t.mu.Unlock()

	if pgid <= 1 {
		if proc != nil {
			return proc.Kill()
		}
		return nil
	}
	err := signalProcessGroup(pgid, syscall.SIGKILL)
	if err == nil || errors.Is(err, syscall.ESRCH) || onlyExitingMembers(err) {
		return nil
	}
	if proc != nil {
		return proc.Kill()
	}
	return err
}

// finish marks the leader reaped so later Close/Kill calls never signal a
// reused PID, and optionally reaps lingering process-group descendants once
// right after the leader exits.
func (t *processTree) finish(reapTree bool) {
	t.mu.Lock()
	if t.reaped {
		t.mu.Unlock()
		return
	}
	t.reaped = true
	pgid := t.pgid
	t.mu.Unlock()

	if !reapTree || pgid <= 1 {
		return
	}
	if err := signalProcessGroup(pgid, 0); errors.Is(err, syscall.ESRCH) || onlyExitingMembers(err) {
		return
	}
	_ = signalProcessGroup(pgid, syscall.SIGKILL)
	deadline := time.Now().Add(processTreeFinishTimeout)
	for time.Now().Before(deadline) {
		err := signalProcessGroup(pgid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) || onlyExitingMembers(err) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (t *processTree) release() {
	t.mu.Lock()
	t.reaped = true
	t.mu.Unlock()
}

// signalProcessGroup sends sig (0 probes for live members) to every process in
// pgid. Never accepts pgid <= 1 so kill(0) / kill(-1) cannot occur.
func signalProcessGroup(pgid int, sig syscall.Signal) error {
	if pgid <= 1 {
		return syscall.ESRCH
	}
	err := syscall.Kill(-pgid, sig)
	if !errors.Is(err, syscall.EPERM) || runtime.GOOS != "linux" {
		return err
	}
	// Some Linux sandboxes block negative-PID kill via seccomp while allowing
	// per-PID signals; fall back to signalling live /proc members directly.
	members, listErr := linuxProcessGroupMembers(pgid)
	if listErr != nil {
		return err
	}
	if len(members) == 0 {
		return syscall.ESRCH
	}
	signalled := false
	var memberErr error
	for _, pid := range members {
		switch kerr := syscall.Kill(pid, sig); {
		case kerr == nil:
			signalled = true
		case !errors.Is(kerr, syscall.ESRCH):
			memberErr = kerr
		}
	}
	if memberErr != nil {
		return memberErr
	}
	if !signalled {
		return syscall.ESRCH
	}
	return nil
}

func onlyExitingMembers(err error) bool {
	return runtime.GOOS == "darwin" && errors.Is(err, syscall.EPERM)
}

func linuxProcessGroupMembers(pgid int) ([]int, error) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil, err
	}
	self := os.Getpid()
	var members []int
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil || pid == self {
			continue
		}
		stat, err := os.ReadFile("/proc/" + entry.Name() + "/stat")
		if err != nil {
			continue
		}
		if group, ok := parseLinuxStatPGRP(stat); ok && group == pgid {
			members = append(members, pid)
		}
	}
	return members, nil
}

func parseLinuxStatPGRP(stat []byte) (int, bool) {
	end := bytes.LastIndexByte(stat, ')')
	if end < 0 {
		return 0, false
	}
	fields := bytes.Fields(stat[end+1:])
	if len(fields) < 3 {
		return 0, false
	}
	pgrp, err := strconv.Atoi(string(fields[2]))
	return pgrp, err == nil
}
