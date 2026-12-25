package terminal

import (
	"os/exec"
	"sync"
	"syscall"
	"unsafe"

	"github.com/charmbracelet/x/xpty"
	"golang.org/x/sys/windows"

	"lever/internal/device"
)

func shellCommand(_ string) (*exec.Cmd, []string) {
	for _, name := range []string{"pwsh.exe", "powershell.exe"} {
		if path, err := device.Executable(name); err == nil {
			if shellIntegrationEnabled() {
				return exec.Command(path, "-NoLogo", "-NoExit", "-EncodedCommand", encodePowerShellCommand(powershellIntegrationScript)), nil
			}
			return exec.Command(path, "-NoLogo"), nil
		}
	}
	return exec.Command("cmd.exe"), nil
}

func setupCommand(script string) *exec.Cmd {
	for _, name := range []string{"pwsh.exe", "powershell.exe"} {
		if path, err := device.Executable(name); err == nil {
			return exec.Command(path, "-NoLogo", "-NoProfile", "-NonInteractive", "-Command", script)
		}
	}
	return exec.Command("cmd.exe", "/d", "/s", "/c", script)
}

func prepareCommand(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
}

func ownPTY(_ xpty.Pty, cmd *exec.Cmd, _ <-chan struct{}) (func(), error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return nil, err
	}
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	_, err = windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)))
	if err == nil {
		var process windows.Handle
		process, err = windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(cmd.Process.Pid))
		if err == nil {
			err = windows.AssignProcessToJobObject(job, process)
			_ = windows.CloseHandle(process)
		}
	}
	if err != nil {
		_ = windows.CloseHandle(job)
		return nil, err
	}
	var once sync.Once
	return func() { once.Do(func() { _ = windows.CloseHandle(job) }) }, nil
}

func finishPTY(s *Session) {
	s.stop()
	s.closePTY()
}

func closePTY(s *Session) {
	pty, ok := s.Pty.(*xpty.ConPty)
	if !ok {
		_ = s.Pty.Close()
		return
	}
	done := make(chan struct{})
	go func() {
		select {
		case <-s.readDone:
			// readOutput may exit early when s.Closing is closed; drain OutPipe
			// while ClosePseudoConsole flushes so conhost.exe cannot block.
			_, _ = io.Copy(io.Discard, pty.OutPipe())
		case <-done:
		}
	}()
	_ = pty.Close()
	close(done)
}
