//go:build windows

package workspace

import (
	"golang.org/x/sys/windows"
	"os"
)

const hostOpenFlags = os.O_RDONLY

// Windows Lstat does not expose link counts without opening a handle.
// Cloud-only placeholders are still blocked before openPeerFile opens them.
func peerLstatSingleLink(os.FileInfo) bool {
	return true
}

func peerSingleLink(f *os.File, _ os.FileInfo) bool {
	var info windows.ByHandleFileInformation
	return windows.GetFileInformationByHandle(windows.Handle(f.Fd()), &info) == nil && info.NumberOfLinks == 1
}
