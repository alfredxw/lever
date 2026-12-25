//go:build windows

package secretstore

import (
	"fmt"
	"sync"

	"golang.org/x/sys/windows"
)

var (
	currentSIDOnce sync.Once
	currentSIDStr  string
	currentSIDErr  error
)

func currentUserSID() (string, error) {
	currentSIDOnce.Do(func() {
		tu, err := windows.GetCurrentProcessToken().GetTokenUser()
		if err != nil {
			currentSIDErr = err
			return
		}
		currentSIDStr = tu.User.Sid.String()
	})
	return currentSIDStr, currentSIDErr
}

func applyOwnerOnlyDACL(path string, isDir bool) error {
	sid, err := currentUserSID()
	if err != nil {
		return fmt.Errorf("resolve current user SID: %w", err)
	}
	sddl := "O:" + sid + "D:P(A;;FA;;;" + sid + ")"
	if isDir {
		sddl = "O:" + sid + "D:P(A;OICI;FA;;;" + sid + ")"
	}
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		return fmt.Errorf("parse owner-only SDDL: %w", err)
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return err
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	const permissions = windows.DACL_SECURITY_INFORMATION | windows.PROTECTED_DACL_SECURITY_INFORMATION
	err = windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|permissions, owner, nil, dacl, nil)
	if err != windows.ERROR_ACCESS_DENIED {
		return err
	}

	// An owner can change the DACL without WRITE_OWNER on an inherited ACL.
	// Check ownership and update permissions on the same object.
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	h, err := windows.CreateFile(name, windows.READ_CONTROL|windows.WRITE_DAC,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	current, err := windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	actual, _, err := current.Owner()
	if err != nil {
		return err
	}
	if actual == nil || !actual.Equals(owner) {
		return windows.ERROR_ACCESS_DENIED
	}
	return windows.SetSecurityInfo(h, windows.SE_FILE_OBJECT, permissions, nil, nil, dacl, nil)
}

// HardenFile replaces the NTFS DACL on path with a protected owner-only ACL.
func HardenFile(path string) error {
	return applyOwnerOnlyDACL(path, false)
}

// HardenDir replaces the NTFS DACL on dir with an inheritable owner-only ACL.
func HardenDir(path string) error {
	return applyOwnerOnlyDACL(path, true)
}
