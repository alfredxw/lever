package device

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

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
func ownProcess(cmd *exec.Cmd) (func() error, func(), error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return nil, nil, err
	}
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	_, err = windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)))
	if err != nil {
		windows.CloseHandle(job)
		return nil, nil, err
	}
	h, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(cmd.Process.Pid))
	if err != nil {
		windows.CloseHandle(job)
		return nil, nil, err
	}
	defer windows.CloseHandle(h)
	if err = windows.AssignProcessToJobObject(job, h); err != nil {
		windows.CloseHandle(job)
		return nil, nil, err
	}
	var (
		mu     sync.Mutex
		closed bool
	)
	kill := func() error {
		mu.Lock()
		defer mu.Unlock()
		if closed {
			return nil
		}
		return windows.TerminateJobObject(job, 1)
	}
	release := func() {
		mu.Lock()
		defer mu.Unlock()
		if closed {
			return
		}
		closed = true
		_ = windows.CloseHandle(job)
	}
	return kill, release, nil
}
