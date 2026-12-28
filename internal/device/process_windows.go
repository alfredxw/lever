package device

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const processTreeFinishTimeout = time.Second

var (
	modNtdll            = windows.NewLazySystemDLL("ntdll.dll")
	procNtResumeProcess = modNtdll.NewProc("NtResumeProcess")
)

func ntResumeProcess(handle windows.Handle) error {
	r1, _, _ := procNtResumeProcess.Call(uintptr(handle))
	if int32(r1) < 0 {
		return fmt.Errorf("NtResumeProcess failed: 0x%08x", uint32(r1))
	}
	return nil
}

type jobObjectBasicAccountingInformation struct {
	TotalUserTime             int64
	TotalKernelTime           int64
	ThisPeriodTotalUserTime   int64
	ThisPeriodTotalKernelTime int64
	TotalPageFaultCount       uint32
	TotalProcesses            uint32
	ActiveProcesses           uint32
	TotalTerminatedProcesses  uint32
}

func savedWindowsPath() string {
	// An installer can update the system or user PATH after Lever has started.
	env, err := windows.GetCurrentProcessToken().Environ(false)
	if err != nil {
		return ""
	}
	for _, entry := range env {
		if name, value, _ := strings.Cut(entry, "="); strings.EqualFold(name, "PATH") {
			return value
		}
	}
	return ""
}

func joinSearchPath(paths []string) string {
	seen := make(map[string]struct{}, len(paths))
	for _, dir := range paths {
		seen[strings.ToLower(filepath.Clean(dir))] = struct{}{}
	}
	for _, dir := range filepath.SplitList(savedWindowsPath()) {
		dir = strings.TrimSpace(dir)
		if !filepath.IsAbs(dir) {
			continue
		}
		key := strings.ToLower(filepath.Clean(dir))
		if _, exists := seen[key]; !exists {
			paths = append(paths, dir)
			seen[key] = struct{}{}
		}
	}
	for i, dir := range paths {
		if strings.ContainsRune(dir, filepath.ListSeparator) {
			paths[i] = `"` + dir + `"`
		}
	}
	return strings.Join(paths, string(filepath.ListSeparator))
}

// HideWindow prevents console child processes from flashing a visible terminal
// window on Windows (including Windows 11 with Windows Terminal as default host).
func HideWindow(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.HideWindow = true
	if cmd.SysProcAttr.CreationFlags&windows.DETACHED_PROCESS == 0 {
		cmd.SysProcAttr.CreationFlags |= windows.CREATE_NO_WINDOW
	}
}

func configure(cmd *exec.Cmd) { HideWindow(cmd) }

func supportsGracefulSignal() bool { return false }

// resolveShebang enables extensionless #! scripts (such as #!/usr/bin/env python3)
// in cross-platform plugin packages to execute natively on Windows.
func resolveShebang(path string, args []string) (string, []string) {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".exe", ".com", ".bat", ".cmd", ".ps1":
		return path, args
	}
	f, err := os.Open(path)
	if err != nil {
		return path, args
	}
	var head [256]byte
	n, _ := f.Read(head[:])
	_ = f.Close()
	line := string(head[:n])
	if !strings.HasPrefix(line, "#!") {
		return path, args
	}
	if idx := strings.IndexAny(line, "\r\n"); idx >= 0 {
		line = line[:idx]
	}
	fields := strings.Fields(strings.TrimSpace(line[2:]))
	if len(fields) == 0 {
		return path, args
	}
	interp := fields[0]
	interpArgs := fields[1:]
	if strings.EqualFold(filepath.Base(interp), "env") {
		for len(interpArgs) > 0 && strings.HasPrefix(interpArgs[0], "-") {
			interpArgs = interpArgs[1:]
		}
		if len(interpArgs) == 0 {
			return path, args
		}
		interp = interpArgs[0]
		interpArgs = interpArgs[1:]
	} else {
		interp = filepath.Base(interp)
	}
	resolved, extra := lookupWindowsInterpreter(interp)
	if resolved == "" {
		return path, args
	}
	outArgs := make([]string, 0, len(extra)+len(interpArgs)+1+len(args))
	outArgs = append(outArgs, extra...)
	outArgs = append(outArgs, interpArgs...)
	outArgs = append(outArgs, path)
	outArgs = append(outArgs, args...)
	return resolved, outArgs
}

func isWindowsStoreStub(exe string) bool {
	return strings.Contains(strings.ToLower(exe), `\microsoft\windowsapps\`)
}

func lookupWindowsInterpreter(name string) (string, []string) {
	if strings.EqualFold(name, "python3") {
		var fallback string
		for _, candidate := range []struct {
			bin  string
			args []string
		}{
			{bin: "python3"},
			{bin: "python"},
			{bin: "py", args: []string{"-3"}},
		} {
			exe, err := Executable(candidate.bin)
			if err != nil || exe == "" {
				continue
			}
			if !isWindowsStoreStub(exe) {
				return exe, candidate.args
			}
			if fallback == "" {
				fallback = exe
			}
		}
		return fallback, nil
	}
	exe, err := Executable(name)
	if err != nil {
		return "", nil
	}
	return exe, nil
}

type processTree struct {
	mu     sync.Mutex
	job    windows.Handle
	proc   *os.Process
	reaped bool
}

func setJobLimitFlags(job windows.Handle, flags uint32) error {
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	info.BasicLimitInformation.LimitFlags = flags
	_, err := windows.SetInformationJobObject(
		job,
		windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)),
		uint32(unsafe.Sizeof(info)),
	)
	return err
}

func jobActiveProcesses(job windows.Handle) (uint32, error) {
	var info jobObjectBasicAccountingInformation
	if err := windows.QueryInformationJobObject(
		job,
		windows.JobObjectBasicAccountingInformation,
		uintptr(unsafe.Pointer(&info)),
		uint32(unsafe.Sizeof(info)),
		nil,
	); err != nil {
		return 0, err
	}
	return info.ActiveProcesses, nil
}

// prepareProcessTree creates a kill-on-close Job Object and marks cmd
// CREATE_SUSPENDED so the child is assigned to the job before it can spawn any
// descendants.
func prepareProcessTree(cmd *exec.Cmd) (*processTree, error) {
	HideWindow(cmd)
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return nil, err
	}
	if err := setJobLimitFlags(job, windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE); err != nil {
		_ = windows.CloseHandle(job)
		return nil, err
	}
	cmd.SysProcAttr.CreationFlags |= windows.CREATE_SUSPENDED
	return &processTree{job: job}, nil
}

// attachAndResume assigns the suspended child to the Job Object and resumes it.
// If an outer job forbids nested assignment, the child is still resumed in
// degraded fallback mode rather than remaining permanently suspended.
func (t *processTree) attachAndResume(cmd *exec.Cmd) error {
	if cmd == nil || cmd.Process == nil {
		return errors.New("process has not started")
	}
	h, err := windows.OpenProcess(
		windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE|windows.PROCESS_SUSPEND_RESUME,
		false,
		uint32(cmd.Process.Pid),
	)
	if err != nil {
		t.release()
		return err
	}
	defer windows.CloseHandle(h)

	t.mu.Lock()
	job := t.job
	t.proc = cmd.Process
	if job != 0 {
		if assignErr := windows.AssignProcessToJobObject(job, h); assignErr != nil {
			_ = windows.CloseHandle(job)
			t.job = 0
		}
	}
	t.mu.Unlock()

	if err := ntResumeProcess(h); err != nil {
		_ = windows.TerminateProcess(h, 1)
		t.release()
		return err
	}
	return nil
}

// terminate is a no-op on Windows because Job Objects have no SIGTERM equivalent;
// callers either wait for stdin-EOF grace or escalate directly to kill().
func (t *processTree) terminate() error { return nil }

func (t *processTree) kill() error {
	t.mu.Lock()
	if t.reaped {
		t.mu.Unlock()
		return nil
	}
	job, proc := t.job, t.proc
	t.mu.Unlock()

	if job != 0 {
		if err := windows.TerminateJobObject(job, 1); err != nil {
			if active, qErr := jobActiveProcesses(job); qErr == nil && active == 0 {
				return nil
			}
			return err
		}
		return nil
	}
	if proc != nil {
		return proc.Kill()
	}
	return nil
}

func (t *processTree) finish(reapTree bool) {
	t.mu.Lock()
	if t.reaped {
		t.mu.Unlock()
		return
	}
	t.reaped = true
	job := t.job
	t.job = 0
	t.mu.Unlock()

	if job == 0 {
		return
	}
	defer windows.CloseHandle(job)

	if !reapTree {
		// Allow descendants to outlive a clean leader exit symmetrically with Unix.
		_ = setJobLimitFlags(job, 0)
		return
	}
	active, err := jobActiveProcesses(job)
	if err == nil && active == 0 {
		return
	}
	_ = windows.TerminateJobObject(job, 1)
	deadline := time.Now().Add(processTreeFinishTimeout)
	for time.Now().Before(deadline) {
		if active, err := jobActiveProcesses(job); err == nil && active == 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (t *processTree) release() {
	t.mu.Lock()
	t.reaped = true
	job := t.job
	t.job = 0
	t.mu.Unlock()
	if job != 0 {
		_ = windows.CloseHandle(job)
	}
}
