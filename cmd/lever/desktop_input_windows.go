package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"os"
	"runtime"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	user32          = windows.NewLazySystemDLL("user32.dll")
	sendInput       = user32.NewProc("SendInput")
	mapKey          = user32.NewProc("MapVirtualKeyW")
	setCursor       = user32.NewProc("SetCursorPos")
	lockWorkStation = user32.NewProc("LockWorkStation")
)

// INPUT's union is pointer-aligned and sized for MOUSEINPUT.
type mouseInput struct {
	x, y              int32
	data, flags, time uint32
	extra             uintptr
}
type keyboardInput struct {
	key, scan   uint16
	flags, time uint32
	extra       uintptr
}
type winInput struct {
	kind uint32
	data mouseInput
}

func keyboard(key, scan uint16, flags uint32) winInput {
	e := winInput{kind: 1}
	*(*keyboardInput)(unsafe.Pointer(&e.data)) = keyboardInput{key: key, scan: scan, flags: flags}
	return e
}

func writeInput(events ...winInput) error {
	n, _, _ := sendInput.Call(uintptr(len(events)), uintptr(unsafe.Pointer(&events[0])), unsafe.Sizeof(winInput{}))
	runtime.KeepAlive(events)
	if int(n) != len(events) {
		return errors.New("desktop input denied")
	}
	return nil
}

// Read back WDA_EXCLUDEFROMCAPTURE only for the parent desktop shell.
// Older Windows versions can silently substitute WDA_MONITOR (black video).
func privacyExcluded(handles []uintptr) bool {
	if len(handles) == 0 || len(handles) > 8 {
		return false
	}
	affinity := user32.NewProc("GetWindowDisplayAffinity")
	if affinity.Find() != nil {
		return false
	}
	parent := uint32(os.Getppid())
	for _, hwnd := range handles {
		var owner, mode uint32
		tid, _ := windows.GetWindowThreadProcessId(windows.HWND(hwnd), &owner)
		if tid == 0 || owner != parent {
			return false
		}
		if ok, _, _ := affinity.Call(hwnd, uintptr(unsafe.Pointer(&mode))); ok == 0 || mode != 0x11 {
			return false
		}
	}
	return true
}

// Read only the attached Electron process's pipe. No socket, elevation or
// interaction with the secure desktop. Windows enforces the integrity boundary.
func desktopInput(in io.Reader) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	// A one-shot activity declaration resets the display idle timer without
	// changing the user's sleep policy or unlocking their desktop.
	windows.NewLazySystemDLL("kernel32.dll").NewProc("SetThreadExecutionState").Call(2) // ES_DISPLAY_REQUIRED
	if dpi := user32.NewProc("SetThreadDpiAwarenessContext"); dpi.Find() == nil {
		dpi.Call(^uintptr(3))
	} // PER_MONITOR_AWARE_V2
	release := map[int]winInput{}
	defer func() {
		for _, event := range release {
			_ = writeInput(event)
		}
	}()
	lines := bufio.NewScanner(in)
	for lines.Scan() {
		var m struct {
			Kind, Text string
			Handles    []uintptr
			X, Y       int32
			Code       int
			Down       bool
		}
		if err := json.Unmarshal(lines.Bytes(), &m); err != nil {
			return err
		}
		switch m.Kind {
		case "verify-privacy":
			var ok byte
			if privacyExcluded(m.Handles) {
				ok = 1
			}
			if _, err := os.Stdout.Write([]byte{ok}); err != nil {
				return err
			}
		case "lock":
			if ok, _, err := lockWorkStation.Call(); ok == 0 {
				return err
			}
			return nil
		case "key":
			if m.Code < 1 || m.Code > 254 {
				continue
			}
			scan, _, _ := mapKey.Call(uintptr(m.Code), 4)
			key := uint16(m.Code)
			var flags uint32
			if scan != 0 {
				key = 0
				flags = 8 // KEYEVENTF_SCANCODE
				if scan&0xff00 != 0 {
					flags |= 1
				}
			}
			up := keyboard(key, uint16(scan&255), flags|2)
			if m.Down {
				release[m.Code] = up
			} else {
				delete(release, m.Code)
				flags |= 2
			}
			if err := writeInput(keyboard(key, uint16(scan&255), flags)); err != nil {
				return err
			}
		case "text":
			if m.Text == "" || len(m.Text) > 16384 {
				continue
			}
			var events []winInput
			for _, unit := range utf16.Encode([]rune(m.Text)) {
				events = append(events, keyboard(0, unit, 4), keyboard(0, unit, 6))
			}
			if err := writeInput(events...); err != nil {
				return err
			}
		case "button", "move":
			if ok, _, _ := setCursor.Call(uintptr(m.X), uintptr(m.Y)); ok == 0 {
				return errors.New("desktop cursor unavailable")
			}
			if m.Kind == "move" || m.Code < 0 || m.Code > 2 {
				continue
			}
			flags := [3]uint32{2, 32, 8}[m.Code]
			if m.Down {
				release[256+m.Code] = winInput{data: mouseInput{flags: flags << 1}}
			} else {
				delete(release, 256+m.Code)
				flags <<= 1
			}
			if err := writeInput(winInput{data: mouseInput{flags: flags}}); err != nil {
				return err
			}
		case "wheel":
			for i, delta := range []int32{-m.Y, m.X} {
				if delta != 0 {
					if err := writeInput(winInput{data: mouseInput{data: uint32(delta), flags: 0x800 << i}}); err != nil {
						return err
					}
				}
			}
		}
	}
	return lines.Err()
}
