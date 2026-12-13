//go:build windows

package app

import (
	"testing"
	"time"
	"unsafe"
)

func TestWindowsWTSInfoExHeaderLayout(t *testing.T) {
	var h wtsInfoExHeader
	if got := unsafe.Offsetof(h.Level); got != 0 {
		t.Fatalf("Level offset = %d, want 0", got)
	}
	if got := unsafe.Offsetof(h.SessionID); got != 8 {
		t.Fatalf("SessionID offset = %d, want 8", got)
	}
	if got := unsafe.Offsetof(h.SessionState); got != 12 {
		t.Fatalf("SessionState offset = %d, want 12", got)
	}
	if got := unsafe.Offsetof(h.SessionFlags); got != 16 {
		t.Fatalf("SessionFlags offset = %d, want 16", got)
	}
	if got := unsafe.Sizeof(h); got != 20 {
		t.Fatalf("wtsInfoExHeader size = %d, want 20", got)
	}
}

func TestWindowsPresenceHelpers(t *testing.T) {
	if isWTSSessionInactive(wtsActive, 1) {
		t.Fatal("active+unlocked session must not be inactive")
	}
	if isWTSSessionInactive(wtsActive, -1) {
		t.Fatal("active+unknown session flags must not false-positive")
	}
	if !isWTSSessionInactive(wtsActive, wtsSessionStateLock) {
		t.Fatal("locked session must be inactive")
	}
	if !isWTSSessionInactive(4 /* WTSDisconnected */, 1) {
		t.Fatal("disconnected session must be inactive")
	}

	if isNonInteractiveDesktopName("Default") || isNonInteractiveDesktopName("default") || isNonInteractiveDesktopName("") {
		t.Fatal("Default/empty desktop name must not be treated as locked")
	}
	if !isNonInteractiveDesktopName("Winlogon") || !isNonInteractiveDesktopName("Screen-saver") {
		t.Fatal("Winlogon/Screen-saver desktop must be treated as locked")
	}

	if got := windowsTickIdleDuration(1000, 130_000); got != 129*time.Second {
		t.Fatalf("normal tick diff = %v, want 129s", got)
	}
	if got := windowsTickIdleDuration(0xFFFFFF00, 0x00000100); got != 512*time.Millisecond {
		t.Fatalf("wrap-around tick diff = %v, want 512ms", got)
	}
	if got := windowsTickIdleDuration(5000, 4995); got != 0 {
		t.Fatalf("negative skew tick diff = %v, want 0", got)
	}

	// Smoke-test live Windows API queries (must not panic or fail unexpectedly).
	if _, ok := windowsIdleDuration(); !ok {
		t.Fatal("expected GetLastInputInfo to succeed on Windows")
	}
	_ = isWTSSessionLockedOrDisconnected()
	_ = isWindowsInputDesktopLocked()
	_ = isWindowsScreensaverRunning()
}
