//go:build !windows

package terminal

import (
	"context"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/charmbracelet/x/xpty"
	"golang.org/x/sys/unix"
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

func shellCommand() *exec.Cmd {
	shell := os.Getenv("SHELL")
	if shell == "" {
		shell = "/bin/sh"
	}
	return exec.Command(shell, "-l")
}

func setupCommand(script string) *exec.Cmd { return exec.Command("/bin/sh", "-c", script) }

func prepareCommand(cmd *exec.Cmd) {
	// Job control requires a new session with the PTY as controlling terminal.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true}
}

func ownPTY(p xpty.Pty, cmd *exec.Cmd, done <-chan struct{}) (func(), error) {
	pty := p.(*xpty.UnixPty)
	_ = pty.Slave().Close()
	var once sync.Once
	return func() {
		once.Do(func() {
			// Job control puts background jobs in separate process groups too.
			// Query only process IDs, then verify kernel session ownership before
			// signalling a group. Shell-specific hangup handlers are not sufficient.
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			pids, _ := exec.CommandContext(ctx, "ps", "-axo", "pid=").Output()
			cancel()
			groups := map[int]bool{}
			for _, value := range strings.Fields(string(pids)) {
				pid, _ := strconv.Atoi(value)
				if pid <= 0 || pid == cmd.Process.Pid {
					continue
				}
				if session, err := unix.Getsid(pid); err == nil && session == cmd.Process.Pid {
					if group, err := unix.Getpgid(pid); err == nil && group > 0 && group != cmd.Process.Pid {
						groups[group] = true
					}
					// A freshly forked job may still be moving into its own group.
					_ = syscall.Kill(pid, syscall.SIGKILL)
				}
			}
			// Keep foreground cleanup available even when ps is unavailable.
			_ = pty.Control(func(fd uintptr) {
				if group, err := unix.IoctlGetInt(int(fd), unix.TIOCGPGRP); err == nil && group > 0 && group != cmd.Process.Pid {
					groups[group] = true
				}
			})
			for group := range groups {
				_ = syscall.Kill(-group, syscall.SIGKILL)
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
				_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			}
		})
	}, nil
}

func finishPTY(s *Session) { s.stop() }
func closePTY(p xpty.Pty)  { _ = p.Close() }
