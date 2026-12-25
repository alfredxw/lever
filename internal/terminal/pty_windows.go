package terminal

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"

	"github.com/charmbracelet/x/xpty"
	"golang.org/x/sys/windows"

	"lever/internal/device"
	"lever/internal/model"
)

func isWindowsShellFile(path string) bool {
	if path == "" {
		return false
	}
	st, err := os.Stat(path)
	if err != nil || st.IsDir() {
		return false
	}
	switch strings.ToLower(filepath.Ext(path)) {
	case ".exe", ".cmd", ".bat", ".com":
		return true
	default:
		return false
	}
}

func firstWindowsFile(candidates ...string) (string, bool) {
	for _, candidate := range candidates {
		if candidate == "" {
			continue
		}
		clean := filepath.Clean(candidate)
		if isWindowsShellFile(clean) {
			return clean, true
		}
	}
	return "", false
}

func findPwsh() (string, bool) {
	if path, err := device.Executable("pwsh.exe"); err == nil {
		return path, true
	}
	var candidates []string
	for _, envName := range []string{"ProgramFiles", "ProgramFiles(x86)"} {
		if base := strings.TrimSpace(os.Getenv(envName)); base != "" {
			candidates = append(candidates, filepath.Join(base, "PowerShell", "7", "pwsh.exe"))
		}
	}
	return firstWindowsFile(candidates...)
}

func findWindowsPowerShell() (string, bool) {
	if path, err := device.Executable("powershell.exe"); err == nil {
		return path, true
	}
	if root := strings.TrimSpace(os.Getenv("SystemRoot")); root != "" {
		return firstWindowsFile(filepath.Join(root, "System32", "WindowsPowerShell", "v1.0", "powershell.exe"))
	}
	return "", false
}

func findGitBash() (string, bool) {
	var candidates []string
	if gitPath, err := device.Executable("git.exe"); err == nil {
		dir := filepath.Dir(gitPath)
		for range 2 {
			parent := filepath.Dir(dir)
			if parent == dir {
				break
			}
			candidates = append(candidates,
				filepath.Join(parent, "bin", "bash.exe"),
				filepath.Join(parent, "usr", "bin", "bash.exe"),
			)
			dir = parent
		}
	}
	for _, envName := range []string{"ProgramFiles", "ProgramFiles(x86)"} {
		if base := strings.TrimSpace(os.Getenv(envName)); base != "" {
			candidates = append(candidates, filepath.Join(base, "Git", "bin", "bash.exe"))
		}
	}
	if localAppData := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); localAppData != "" {
		candidates = append(candidates, filepath.Join(localAppData, "Programs", "Git", "bin", "bash.exe"))
	}
	return firstWindowsFile(candidates...)
}

func findCmd() string {
	if path, err := device.Executable("cmd.exe"); err == nil {
		return path
	}
	if comspec := strings.TrimSpace(os.Getenv("ComSpec")); isWindowsShellFile(comspec) {
		return filepath.Clean(comspec)
	}
	return "cmd.exe"
}

func findWSL() (string, bool) {
	if path, err := device.Executable("wsl.exe"); err == nil {
		return path, true
	}
	if root := strings.TrimSpace(os.Getenv("SystemRoot")); root != "" {
		return firstWindowsFile(filepath.Join(root, "System32", "wsl.exe"))
	}
	return "", false
}

func decodeWSLListOutput(raw []byte) string {
	if len(raw) >= 2 && bytes.IndexByte(raw, 0) >= 0 && len(raw)%2 == 0 {
		u16 := make([]uint16, len(raw)/2)
		for i := range u16 {
			u16[i] = binary.LittleEndian.Uint16(raw[i*2:])
		}
		return string(utf16.Decode(u16))
	}
	return string(raw)
}

func listWSLDistros(wslPath string) []string {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, wslPath, "--list", "--quiet")
	cmd.Env = append(os.Environ(), "WSL_UTF8=1")
	device.HideWindow(cmd)
	out, err := cmd.Output()
	if err != nil {
		return nil
	}
	text := strings.TrimPrefix(decodeWSLListOutput(out), "\uFEFF")
	seen := map[string]bool{}
	var distros []string
	for _, line := range strings.Split(text, "\n") {
		name := strings.TrimSpace(strings.Trim(line, "\r\x00"))
		if name == "" {
			continue
		}
		lower := strings.ToLower(name)
		if lower == "docker-desktop" || lower == "docker-desktop-data" || seen[lower] {
			continue
		}
		seen[lower] = true
		distros = append(distros, name)
	}
	return distros
}

// AvailableShells returns interactive shells detected on this Windows host.
func AvailableShells() []model.TerminalShellOption {
	var out []model.TerminalShellOption
	if path, ok := findPwsh(); ok {
		out = append(out, model.TerminalShellOption{ID: "pwsh", Name: "PowerShell 7", Path: path})
	}
	if path, ok := findWindowsPowerShell(); ok {
		out = append(out, model.TerminalShellOption{ID: "powershell", Name: "Windows PowerShell", Path: path})
	}
	if path, ok := findGitBash(); ok {
		out = append(out, model.TerminalShellOption{ID: "git-bash", Name: "Git Bash", Path: path})
	}
	if wslPath, ok := findWSL(); ok {
		for _, distro := range listWSLDistros(wslPath) {
			out = append(out, model.TerminalShellOption{
				ID:   "wsl:" + distro,
				Name: "WSL (" + distro + ")",
				Path: "wsl.exe -d " + distro,
			})
		}
	}
	out = append(out, model.TerminalShellOption{ID: "cmd", Name: "Command Prompt", Path: findCmd()})
	return out
}

// DefaultShellLabel returns the display name of the shell chosen in automatic mode.
func DefaultShellLabel() string {
	if _, ok := findPwsh(); ok {
		return "PowerShell 7"
	}
	if _, ok := findWindowsPowerShell(); ok {
		return "Windows PowerShell"
	}
	return "Command Prompt"
}

// ValidateShell normalizes and validates a configured Windows shell ID or executable path.
func ValidateShell(shell string) (string, error) {
	shell = strings.TrimSpace(shell)
	if shell == "" {
		return "", nil
	}
	switch shell {
	case "pwsh":
		if _, ok := findPwsh(); !ok {
			return "", errors.New("PowerShell 7 (pwsh) is not installed on this device")
		}
		return "pwsh", nil
	case "powershell":
		if _, ok := findWindowsPowerShell(); !ok {
			return "", errors.New("Windows PowerShell is not installed on this device")
		}
		return "powershell", nil
	case "git-bash":
		if _, ok := findGitBash(); !ok {
			return "", errors.New("Git Bash is not installed on this device")
		}
		return "git-bash", nil
	case "cmd":
		return "cmd", nil
	}
	if strings.HasPrefix(shell, "wsl:") {
		distro := strings.TrimSpace(strings.TrimPrefix(shell, "wsl:"))
		if distro == "" {
			return "", errors.New("Choose a valid WSL distribution")
		}
		wslPath, ok := findWSL()
		if !ok {
			return "", errors.New("WSL is not installed on this device")
		}
		for _, installed := range listWSLDistros(wslPath) {
			if strings.EqualFold(installed, distro) {
				return "wsl:" + installed, nil
			}
		}
		return "", errors.New("Selected WSL distribution was not found")
	}
	clean := filepath.Clean(shell)
	if !filepath.IsAbs(clean) || !isWindowsShellFile(clean) {
		return "", errors.New("Enter an absolute path to an installed shell executable (.exe, .cmd, .bat, or .com)")
	}
	return clean, nil
}

func buildWindowsShellCmd(path, dataDir string) (*exec.Cmd, []string) {
	switch strings.ToLower(filepath.Base(path)) {
	case "pwsh.exe", "powershell.exe":
		if shellIntegrationEnabled() {
			return exec.Command(path, "-NoLogo", "-NoExit", "-EncodedCommand", encodePowerShellCommand(powershellIntegrationScript)), nil
		}
		return exec.Command(path, "-NoLogo"), nil
	case "bash.exe":
		if shellIntegrationEnabled() {
			if rcfile, err := ensureBashWrapperFile(dataDir); err == nil {
				return exec.Command(path, "--rcfile", filepath.ToSlash(rcfile), "-i"), nil
			}
		}
		return exec.Command(path, "--login", "-i"), nil
	default:
		return exec.Command(path), nil
	}
}

func shellCommand(dataDir, configured string) (*exec.Cmd, []string) {
	configured = strings.TrimSpace(configured)
	switch {
	case configured == "pwsh":
		if path, ok := findPwsh(); ok {
			return buildWindowsShellCmd(path, dataDir)
		}
	case configured == "powershell":
		if path, ok := findWindowsPowerShell(); ok {
			return buildWindowsShellCmd(path, dataDir)
		}
	case configured == "git-bash":
		if path, ok := findGitBash(); ok {
			return buildWindowsShellCmd(path, dataDir)
		}
	case configured == "cmd":
		return exec.Command(findCmd()), nil
	case strings.HasPrefix(configured, "wsl:"):
		distro := strings.TrimSpace(strings.TrimPrefix(configured, "wsl:"))
		if distro != "" {
			if wslPath, ok := findWSL(); ok {
				return exec.Command(wslPath, "-d", distro), nil
			}
		}
	case configured != "":
		clean := filepath.Clean(configured)
		if filepath.IsAbs(clean) && isWindowsShellFile(clean) {
			return buildWindowsShellCmd(clean, dataDir)
		}
	}
	if path, ok := findPwsh(); ok {
		return buildWindowsShellCmd(path, dataDir)
	}
	if path, ok := findWindowsPowerShell(); ok {
		return buildWindowsShellCmd(path, dataDir)
	}
	return exec.Command(findCmd()), nil
}

func setupCommand(script string) *exec.Cmd {
	if path, ok := findPwsh(); ok {
		return exec.Command(path, "-NoLogo", "-NoProfile", "-NonInteractive", "-Command", script)
	}
	if path, ok := findWindowsPowerShell(); ok {
		return exec.Command(path, "-NoLogo", "-NoProfile", "-NonInteractive", "-Command", script)
	}
	return exec.Command(findCmd(), "/d", "/s", "/c", script)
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
