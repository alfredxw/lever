package device

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func TestHideWindowSetsCreateNoWindow(t *testing.T) {
	cmd := Command("cmd.exe", "/c", "echo", "ok")
	if cmd.SysProcAttr == nil || !cmd.SysProcAttr.HideWindow {
		t.Fatalf("expected HideWindow=true, got %+v", cmd.SysProcAttr)
	}
	if cmd.SysProcAttr.CreationFlags&windows.CREATE_NO_WINDOW == 0 {
		t.Fatalf("expected CREATE_NO_WINDOW flag, got %#x", cmd.SysProcAttr.CreationFlags)
	}

	detached := exec.Command("cmd.exe")
	Detach(detached)
	HideWindow(detached)
	if detached.SysProcAttr.CreationFlags&windows.DETACHED_PROCESS == 0 {
		t.Fatalf("expected DETACHED_PROCESS preserved, got %#x", detached.SysProcAttr.CreationFlags)
	}
	if detached.SysProcAttr.CreationFlags&windows.CREATE_NO_WINDOW != 0 {
		t.Fatalf("expected CREATE_NO_WINDOW omitted on DETACHED_PROCESS, got %#x", detached.SysProcAttr.CreationFlags)
	}
}

func TestExecutableUsesSavedWindowsPath(t *testing.T) {
	systemDir := filepath.Join(os.Getenv("SystemRoot"), "System32")
	isSystemDir := func(dir string) bool {
		return strings.EqualFold(filepath.Clean(strings.TrimSpace(dir)), filepath.Clean(systemDir))
	}
	if !slices.ContainsFunc(filepath.SplitList(savedWindowsPath()), isSystemDir) {
		t.Skip("System32 is absent from the saved Windows PATH")
	}

	inherited := t.TempDir()
	t.Setenv("PATH", inherited)
	t.Setenv("USERPROFILE", t.TempDir())
	path, err := Executable("where")
	want := filepath.Join(systemDir, "where.exe")
	if err != nil || !strings.EqualFold(path, want) {
		t.Fatalf("expected %q from the saved Windows PATH, got %q: %v", want, path, err)
	}
	if withExt, err := Executable("where.exe"); err != nil || !strings.EqualFold(withExt, want) {
		t.Fatalf("expected %q when explicit .exe suffix is passed, got %q: %v", want, withExt, err)
	}

	for _, entry := range Command(path).Env {
		if value, ok := strings.CutPrefix(entry, "PATH="); ok {
			dirs := filepath.SplitList(value)
			index := slices.Index(dirs, inherited)
			if index < 0 || slices.IndexFunc(dirs, isSystemDir) <= index {
				t.Fatal("child PATH should search inherited entries before saved Windows entries")
			}
			return
		}
	}
	t.Fatal("child PATH is missing")
}
