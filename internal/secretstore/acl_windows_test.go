package secretstore

import (
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func TestHardenDirWithoutWriteOwner(t *testing.T) {
	dir := t.TempDir()
	sid, err := currentUserSID()
	if err != nil {
		t.Fatal(err)
	}
	// Grant Modify, as inherited on a typical development checkout.
	sd, err := windows.SecurityDescriptorFromString("O:" + sid + "D:P(A;;0x1301bf;;;" + sid + ")")
	if err != nil {
		t.Fatal(err)
	}
	owner, _, err := sd.Owner()
	if err != nil {
		t.Fatal(err)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	const info = windows.OWNER_SECURITY_INFORMATION | windows.DACL_SECURITY_INFORMATION
	if err := windows.SetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT,
		info|windows.PROTECTED_DACL_SECURITY_INFORMATION, owner, nil, dacl, nil); err != nil {
		t.Fatal(err)
	}
	if err := HardenDir(dir); err != nil {
		t.Fatal(err)
	}
	got, err := windows.GetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, info)
	if err != nil {
		t.Fatal(err)
	}
	want, err := windows.SecurityDescriptorFromString("O:" + sid + "D:P(A;OICI;FA;;;" + sid + ")")
	if err != nil {
		t.Fatal(err)
	}
	// Windows may retain the auto-inherited flag on a protected DACL.
	if strings.Replace(got.String(), "D:PAI", "D:P", 1) != want.String() {
		t.Fatalf("unexpected directory permissions: %s", got.String())
	}
}
