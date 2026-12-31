package local

import (
	"os"
	"path/filepath"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestRejectSharedDirectory(t *testing.T) {
	path := filepath.Join(privateDirs(t).UI, "shared")
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal("user identity")
	}
	sid := user.User.Sid.String()
	// An empty test directory grants read-only access to Everyone.
	sd, err := windows.SecurityDescriptorFromString("O:" + sid + "D:P(A;;FA;;;" + sid + ")(A;;FR;;;WD)")
	if err != nil {
		t.Fatal("test descriptor")
	}
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal("test path")
	}
	sa := windows.SecurityAttributes{SecurityDescriptor: sd}
	sa.Length = uint32(unsafe.Sizeof(sa))
	if windows.CreateDirectory(p, &sa) != nil {
		t.Fatal("test directory")
	}
	if CheckPrivate(path, true) != ErrUnsafe {
		t.Fatal("shared directory accepted")
	}
	if localVolume(`\\host\share\dir`) {
		t.Fatal("network root")
	}
}

func TestInheritedPermissions(t *testing.T) {
	dir := privateDirs(t).State
	name := filepath.Join(dir, "permission-test")
	if os.WriteFile(name, nil, 0600) != nil {
		t.Fatal("file create")
	}
	sd, err := windows.GetNamedSecurityInfo(name, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal("permissions")
	}
	owner, _, err := sd.Owner()
	if err != nil {
		t.Fatal("owner")
	}
	if err := CheckPrivate(name, false); err != nil {
		t.Fatalf("inherited file check failed, admin owner=%v elevated=%v", owner.IsWellKnown(windows.WinBuiltinAdministratorsSid), windows.GetCurrentProcessToken().IsElevated())
	}
}
