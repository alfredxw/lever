//go:build windows

package app

import (
	"errors"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	wtsCurrentServerHandle   = 0
	wtsCurrentSession        = uintptr(0xFFFFFFFF)
	wtsConnectState          = 8
	wtsSessionInfoEx         = 25
	wtsActive                = 0
	wtsSessionStateLock      = 0
	desktopReadObjects       = 0x0001
	uoiName                  = 2
	spiGetScreensaverRunning = 0x0072
)

var (
	presenceWTSAPI                = windows.NewLazySystemDLL("wtsapi32.dll")
	procWTSQuerySessionInfoW      = presenceWTSAPI.NewProc("WTSQuerySessionInformationW")
	presenceUser32                = windows.NewLazySystemDLL("user32.dll")
	procOpenInputDesktop          = presenceUser32.NewProc("OpenInputDesktop")
	procCloseDesktop              = presenceUser32.NewProc("CloseDesktop")
	procGetUserObjectInformationW = presenceUser32.NewProc("GetUserObjectInformationW")
	procSystemParametersInfoW     = presenceUser32.NewProc("SystemParametersInfoW")
	procGetLastInputInfo          = presenceUser32.NewProc("GetLastInputInfo")
	presenceKernel32              = windows.NewLazySystemDLL("kernel32.dll")
	procGetTickCount              = presenceKernel32.NewProc("GetTickCount")
)

// wtsInfoExHeader mirrors the prefix of Win32 WTSINFOEXW + WTSINFOEX_LEVEL1_W.
// WTSINFOEX_LEVEL_W contains 64-bit LARGE_INTEGER fields, so MSVC aligns Data
// on an 8-byte boundary (4 bytes of padding after Level).
type wtsInfoExHeader struct {
	Level        uint32
	_            uint32
	SessionID    uint32
	SessionState uint32
	SessionFlags int32
}

type winLastInputInfo struct {
	cbSize uint32
	dwTime uint32
}

func isWTSSessionInactive(state uint32, flags int32) bool {
	return state != wtsActive || flags == wtsSessionStateLock
}

func isNonInteractiveDesktopName(name string) bool {
	trimmed := strings.TrimSpace(name)
	return trimmed != "" && !strings.EqualFold(trimmed, "Default")
}

func windowsTickIdleDuration(lastInputTick, nowTick uint32) time.Duration {
	diff := nowTick - lastInputTick
	// Guard against tiny negative skew if user input occurs while sampling ticks.
	if diff > 0xFFFF0000 {
		return 0
	}
	return time.Duration(diff) * time.Millisecond
}

func isWTSSessionLockedOrDisconnected() bool {
	var info *wtsInfoExHeader
	var nbytes uint32
	r1, _, _ := procWTSQuerySessionInfoW.Call(
		wtsCurrentServerHandle,
		wtsCurrentSession,
		wtsSessionInfoEx,
		uintptr(unsafe.Pointer(&info)),
		uintptr(unsafe.Pointer(&nbytes)),
	)
	if r1 != 0 && info != nil {
		defer windows.WTSFreeMemory(uintptr(unsafe.Pointer(info)))
		if uintptr(nbytes) >= unsafe.Sizeof(wtsInfoExHeader{}) && info.Level == 1 {
			return isWTSSessionInactive(info.SessionState, info.SessionFlags)
		}
	}

	var state *uint32
	nbytes = 0
	r1, _, _ = procWTSQuerySessionInfoW.Call(
		wtsCurrentServerHandle,
		wtsCurrentSession,
		wtsConnectState,
		uintptr(unsafe.Pointer(&state)),
		uintptr(unsafe.Pointer(&nbytes)),
	)
	if r1 != 0 && state != nil {
		defer windows.WTSFreeMemory(uintptr(unsafe.Pointer(state)))
		if nbytes >= 4 && *state != wtsActive {
			return true
		}
	}
	return false
}

func isWindowsInputDesktopLocked() bool {
	hDesk, _, err := procOpenInputDesktop.Call(0, 0, desktopReadObjects)
	if hDesk == 0 {
		return errors.Is(err, windows.ERROR_ACCESS_DENIED)
	}
	defer procCloseDesktop.Call(hDesk)

	var nameBuf [128]uint16
	var needed uint32
	r1, _, _ := procGetUserObjectInformationW.Call(
		hDesk,
		uoiName,
		uintptr(unsafe.Pointer(&nameBuf[0])),
		uintptr(len(nameBuf)*2),
		uintptr(unsafe.Pointer(&needed)),
	)
	if r1 == 0 {
		return false
	}
	return isNonInteractiveDesktopName(windows.UTF16ToString(nameBuf[:]))
}

func isWindowsScreensaverRunning() bool {
	var running uint32
	r1, _, _ := procSystemParametersInfoW.Call(
		spiGetScreensaverRunning,
		0,
		uintptr(unsafe.Pointer(&running)),
		0,
	)
	return r1 != 0 && running != 0
}

func windowsIdleDuration() (time.Duration, bool) {
	lii := winLastInputInfo{cbSize: uint32(unsafe.Sizeof(winLastInputInfo{}))}
	r1, _, _ := procGetLastInputInfo.Call(uintptr(unsafe.Pointer(&lii)))
	if r1 == 0 {
		return 0, false
	}
	tick, _, _ := procGetTickCount.Call()
	return windowsTickIdleDuration(lii.dwTime, uint32(tick)), true
}

func isHostInactive(idleThreshold time.Duration) bool {
	if isWTSSessionLockedOrDisconnected() || isWindowsInputDesktopLocked() || isWindowsScreensaverRunning() {
		return true
	}
	if idleThreshold > 0 {
		if idle, ok := windowsIdleDuration(); ok && idle >= idleThreshold {
			return true
		}
	}
	return false
}
