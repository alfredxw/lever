//go:build !windows

package terminal

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/charmbracelet/x/xpty"
	"golang.org/x/sys/unix"

	"lever/internal/model"
)

func init() {
	wrapPTY = wrapUnixPTY
}

// cancelableUnixPTY wraps *xpty.UnixPty so Read and Write use poll(2) on a
// non-blocking master PTY alongside a close-signaled wakeup pipe. On macOS,
// creack/pty opens /dev/ptmx in blocking mode without Go's netpoller, so
// closing the master FD alone does not wake a goroutine blocked in Read while
// a daemonized child (setsid) still holds the slave FD open. Setting
// O_NONBLOCK on the duped master FD ensures Read never blocks under readMu
// even on a spurious POLLIN wakeup, while Write uses poll(POLLOUT) so writes
// never fail with EAGAIN and unblock promptly on Close.
type cancelableUnixPTY struct {
	*xpty.UnixPty
	readMu    sync.Mutex
	writeMu   sync.Mutex
	readFD    int
	wakeR     *os.File
	wakeRFD   int
	wakeW     *os.File
	closeOnce sync.Once
	closed    chan struct{}
}

func wrapUnixPTY(p xpty.Pty) xpty.Pty {
	u, ok := p.(*xpty.UnixPty)
	if !ok {
		return p
	}
	var dupFD = -1
	var dupErr error
	if err := u.Control(func(fd uintptr) {
		dupFD, dupErr = unix.FcntlInt(fd, unix.F_DUPFD_CLOEXEC, 0)
	}); err != nil || dupErr != nil || dupFD < 0 {
		return p
	}
	if err := unix.SetNonblock(dupFD, true); err != nil {
		_ = unix.Close(dupFD)
		return p
	}
	wakeR, wakeW, err := os.Pipe()
	if err != nil {
		_ = unix.SetNonblock(dupFD, false)
		_ = unix.Close(dupFD)
		return p
	}
	wakeRFD := -1
	if raw, err := wakeR.SyscallConn(); err == nil {
		_ = raw.Control(func(fd uintptr) {
			wakeRFD = int(fd)
		})
	}
	if wakeRFD < 0 {
		_ = wakeR.Close()
		_ = wakeW.Close()
		_ = unix.SetNonblock(dupFD, false)
		_ = unix.Close(dupFD)
		return p
	}
	return &cancelableUnixPTY{
		UnixPty: u,
		readFD:  dupFD,
		wakeR:   wakeR,
		wakeRFD: wakeRFD,
		wakeW:   wakeW,
		closed:  make(chan struct{}),
	}
}

func (u *cancelableUnixPTY) Read(b []byte) (int, error) {
	if len(b) == 0 {
		return 0, nil
	}
	u.readMu.Lock()
	defer u.readMu.Unlock()
	if u.readFD < 0 {
		return 0, io.EOF
	}
	fds := []unix.PollFd{
		{Fd: int32(u.readFD), Events: unix.POLLIN},
		{Fd: int32(u.wakeRFD), Events: unix.POLLIN},
	}
	for {
		select {
		case <-u.closed:
			return 0, io.EOF
		default:
		}
		fds[0].Revents = 0
		fds[1].Revents = 0
		_, err := unix.Poll(fds, -1)
		runtime.KeepAlive(u.wakeR)
		if err != nil {
			if err == unix.EINTR {
				continue
			}
			return 0, err
		}
		if fds[1].Revents != 0 {
			return 0, io.EOF
		}
		if fds[0].Revents&(unix.POLLERR|unix.POLLNVAL) != 0 {
			return 0, io.EOF
		}
		if fds[0].Revents&(unix.POLLIN|unix.POLLHUP) != 0 {
			n, rerr := unix.Read(u.readFD, b)
			if rerr == unix.EINTR || rerr == unix.EAGAIN || rerr == unix.EWOULDBLOCK {
				continue
			}
			if rerr != nil {
				return 0, rerr
			}
			if n == 0 {
				return 0, io.EOF
			}
			return n, nil
		}
	}
}

func (u *cancelableUnixPTY) Write(b []byte) (int, error) {
	if len(b) == 0 {
		return 0, nil
	}
	u.writeMu.Lock()
	defer u.writeMu.Unlock()
	if u.readFD < 0 {
		return 0, os.ErrClosed
	}
	fds := []unix.PollFd{
		{Fd: int32(u.readFD), Events: unix.POLLOUT},
		{Fd: int32(u.wakeRFD), Events: unix.POLLIN},
	}
	total := 0
	for total < len(b) {
		select {
		case <-u.closed:
			return total, os.ErrClosed
		default:
		}
		n, werr := unix.Write(u.readFD, b[total:])
		if n > 0 {
			total += n
			if total >= len(b) {
				return total, nil
			}
		}
		if werr == nil {
			continue
		}
		if werr == unix.EINTR {
			continue
		}
		if werr != unix.EAGAIN && werr != unix.EWOULDBLOCK {
			return total, werr
		}
		fds[0].Revents = 0
		fds[1].Revents = 0
		_, perr := unix.Poll(fds, -1)
		runtime.KeepAlive(u.wakeR)
		if perr != nil {
			if perr == unix.EINTR {
				continue
			}
			return total, perr
		}
		if fds[1].Revents != 0 || fds[0].Revents&(unix.POLLERR|unix.POLLNVAL|unix.POLLHUP) != 0 {
			return total, os.ErrClosed
		}
	}
	return total, nil
}

func (u *cancelableUnixPTY) Close() error {
	var err error
	u.closeOnce.Do(func() {
		close(u.closed)
		_ = u.wakeW.Close()
		u.readMu.Lock()
		u.writeMu.Lock()
		if u.readFD >= 0 {
			_ = unix.Close(u.readFD)
			u.readFD = -1
		}
		u.writeMu.Unlock()
		u.readMu.Unlock()
		_ = u.wakeR.Close()
		err = u.UnixPty.Close()
	})
	return err
}

func isUnixExecutable(path string) bool {
	if !filepath.IsAbs(path) {
		return false
	}
	st, err := os.Stat(path)
	return err == nil && !st.IsDir() && st.Mode()&0111 != 0
}

func autoUnixShell() string {
	if shell := strings.TrimSpace(os.Getenv("SHELL")); shell != "" {
		if !filepath.IsAbs(shell) || isUnixExecutable(shell) {
			return shell
		}
	}
	return "/bin/sh"
}

// AvailableShells returns interactive shells detected on this Unix host.
func AvailableShells() []model.TerminalShellOption {
	var raw []string
	if envShell := strings.TrimSpace(os.Getenv("SHELL")); envShell != "" {
		raw = append(raw, envShell)
	}
	if data, err := os.ReadFile("/etc/shells"); err == nil {
		for _, line := range strings.Split(string(data), "\n") {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			raw = append(raw, line)
		}
	}
	raw = append(raw,
		"/bin/zsh", "/opt/homebrew/bin/zsh", "/usr/local/bin/zsh",
		"/bin/bash", "/opt/homebrew/bin/bash", "/usr/local/bin/bash",
		"/opt/homebrew/bin/fish", "/usr/local/bin/fish", "/usr/bin/fish",
		"/bin/sh",
	)
	seen := map[string]bool{}
	var paths []string
	baseCounts := map[string]int{}
	for _, candidate := range raw {
		clean := filepath.Clean(candidate)
		if seen[clean] || !isUnixExecutable(clean) {
			continue
		}
		seen[clean] = true
		paths = append(paths, clean)
		baseCounts[filepath.Base(clean)]++
	}
	out := make([]model.TerminalShellOption, 0, len(paths))
	for _, p := range paths {
		base := filepath.Base(p)
		name := base
		if baseCounts[base] > 1 {
			name = base + " (" + p + ")"
		}
		out = append(out, model.TerminalShellOption{ID: p, Name: name, Path: p})
	}
	return out
}

// DefaultShellLabel returns the display name of the shell chosen in automatic mode.
func DefaultShellLabel() string {
	return filepath.Base(autoUnixShell())
}

// ValidateShell normalizes and validates a configured Unix shell path.
func ValidateShell(shell string) (string, error) {
	shell = strings.TrimSpace(shell)
	if shell == "" {
		return "", nil
	}
	clean := filepath.Clean(shell)
	if !isUnixExecutable(clean) {
		return "", errors.New("Enter an absolute path to an executable shell")
	}
	return clean, nil
}

func shellCommand(dataDir, configured string) (*exec.Cmd, []string) {
	shell := strings.TrimSpace(configured)
	if shell == "" || !isUnixExecutable(filepath.Clean(shell)) {
		shell = autoUnixShell()
	} else {
		shell = filepath.Clean(shell)
	}
	if !shellIntegrationEnabled() {
		return exec.Command(shell, "-l"), nil
	}
	switch strings.ToLower(filepath.Base(shell)) {
	case "zsh":
		if dir, err := ensureZshWrapperDir(dataDir); err == nil {
			extra := []string{"ZDOTDIR=" + dir}
			if orig := os.Getenv("ZDOTDIR"); orig != "" {
				if _, statErr := os.Stat(filepath.Join(orig, zshWrapperMarker)); statErr != nil {
					extra = append(extra, "LEVER_ORIG_ZDOTDIR="+orig)
				}
			}
			return exec.Command(shell, "-l"), extra
		}
	case "bash":
		if rcfile, err := ensureBashWrapperFile(dataDir); err == nil {
			return exec.Command(shell, "--rcfile", rcfile, "-i"), nil
		}
	case "fish":
		return exec.Command(shell, "-l", "-C", fishIntegrationScript), nil
	}
	return exec.Command(shell, "-l"), nil
}

func setupCommand(script string) *exec.Cmd { return exec.Command("/bin/sh", "-c", script) }

func prepareCommand(cmd *exec.Cmd) {
	// Job control requires a new session with the PTY as controlling terminal.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true}
}

func ownPTY(p xpty.Pty, cmd *exec.Cmd, done <-chan struct{}) (func(), error) {
	pty := p.(*xpty.UnixPty)
	slaveTTY := strings.TrimPrefix(pty.Slave().Name(), "/dev/")
	_ = pty.Slave().Close()
	selfPID := os.Getpid()
	selfPGID := syscall.Getpgrp()
	var once sync.Once
	return func() {
		once.Do(func() {
			// Job control puts background jobs in separate process groups within
			// the PTY's session. While the shell is alive, query only processes
			// attached to this slave TTY (O(1) TTY); once the leader has exited,
			// BSD/macOS clears the controlling TTY on orphaned session members,
			// so fall back to a session-verified scan to catch lingering jobs.
			groups := map[int]bool{}
			shellExited := false
			select {
			case <-done:
				shellExited = true
			default:
			}
			var psArgs []string
			if !shellExited && slaveTTY != "" {
				psArgs = []string{"-t", slaveTTY, "-o", "pid=,pgid="}
			} else {
				psArgs = []string{"-axo", "pid=,pgid="}
			}
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			out, _ := exec.CommandContext(ctx, "ps", psArgs...).Output()
			cancel()
			for _, line := range strings.Split(string(out), "\n") {
				fields := strings.Fields(line)
				if len(fields) < 2 {
					continue
				}
				pid, _ := strconv.Atoi(fields[0])
				pgid, _ := strconv.Atoi(fields[1])
				if pid <= 0 || pid == cmd.Process.Pid || pid == selfPID {
					continue
				}
				if session, err := unix.Getsid(pid); err == nil && session == cmd.Process.Pid {
					if pgid > 0 && pgid != cmd.Process.Pid && pgid != selfPGID {
						groups[pgid] = true
					}
					// A freshly forked job may still be moving into its own group.
					_ = syscall.Kill(pid, syscall.SIGKILL)
				}
			}
			// Keep foreground cleanup available even when ps is unavailable.
			_ = pty.Control(func(fd uintptr) {
				if group, err := unix.IoctlGetInt(int(fd), unix.TIOCGPGRP); err == nil && group > 0 && group != cmd.Process.Pid && group != selfPGID {
					groups[group] = true
				}
			})
			for group := range groups {
				sweepProcessGroup(group, 150*time.Millisecond)
			}
			select {
			case <-done:
				return
			default:
			}
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGHUP)
			// Give an interactive shell time to hang up its background jobs. Killing
			// it immediately after SIGHUP prevents its handler from running.
			select {
			case <-done:
			case <-time.After(500 * time.Millisecond):
				sweepProcessGroup(cmd.Process.Pid, 250*time.Millisecond)
			}
		})
	}, nil
}

// sweepProcessGroup repeatedly signals a process group with SIGKILL until ESRCH
// or timeout to close macOS's fork-vs-kill ordering window.
func sweepProcessGroup(pgid int, within time.Duration) {
	if pgid <= 0 {
		return
	}
	deadline := time.Now().Add(within)
	for {
		if err := syscall.Kill(-pgid, syscall.SIGKILL); err == syscall.ESRCH {
			return
		}
		if time.Now().After(deadline) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func finishPTY(s *Session) { s.stop() }
func closePTY(s *Session)  { _ = s.Pty.Close() }
