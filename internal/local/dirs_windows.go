package local

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

func defaults() (Dirs, error) {
	root, err := windows.KnownFolderPath(windows.FOLDERID_LocalAppData, 0)
	return layout(root), err
}

func localVolume(path string) bool {
	vol := filepath.VolumeName(path)
	if len(vol) != 2 || vol[1] != ':' {
		return false
	}
	root, err := windows.UTF16PtrFromString(vol + `\`)
	if err != nil {
		return false
	}
	switch windows.GetDriveType(root) {
	case windows.DRIVE_FIXED, windows.DRIVE_REMOVABLE, windows.DRIVE_RAMDISK:
		return true
	}
	return false
}

// x/sys forwards names to Win32 without the long-path expansion used by os.
func winPath(path string) string {
	if len(path) >= 240 {
		return `\\?\` + path
	}
	return path
}

func lockName() (string, error) {
	var id uint32
	err := windows.ProcessIdToSessionId(uint32(os.Getpid()), &id)
	return "ui-" + strconv.FormatUint(uint64(id), 10) + ".lock", err
}

// Create private directories with a protected inheritable DACL at creation
// time. No window in which another user inherits access from a shared parent.
func privateSecurity() (*windows.SecurityAttributes, error) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, err
	}
	sid := user.User.Sid.String()
	sd, err := windows.SecurityDescriptorFromString("O:" + sid + "D:P(A;OICI;FA;;;" + sid + ")(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)")
	if err != nil {
		return nil, err
	}
	sa := &windows.SecurityAttributes{SecurityDescriptor: sd}
	sa.Length = uint32(unsafe.Sizeof(*sa))
	return sa, nil
}

func mkdir(path string) error {
	sa, err := privateSecurity()
	if err != nil {
		return err
	}
	p, err := windows.UTF16PtrFromString(winPath(path))
	if err != nil {
		return err
	}
	return windows.CreateDirectory(p, sa)
}

func reparse(info os.FileInfo) bool {
	data, ok := info.Sys().(*syscall.Win32FileAttributeData)
	return !ok || data.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0
}

func trusted(path string, info os.FileInfo, private bool) bool {
	if private && !info.IsDir() {
		f, err := os.Open(path)
		if err != nil {
			return false
		}
		defer f.Close()
		var attrs windows.ByHandleFileInformation
		if windows.GetFileInformationByHandle(windows.Handle(f.Fd()), &attrs) != nil || attrs.NumberOfLinks != 1 {
			return false
		}
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return false
	}
	sd, err := windows.GetNamedSecurityInfo(winPath(path), windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil || sd == nil || !sd.IsValid() {
		return false
	}
	owner, _, err := sd.Owner()
	allowed := func(sid *windows.SID) bool {
		return sid != nil && sid.IsValid() && (sid.Equals(user.User.Sid) ||
			sid.IsWellKnown(windows.WinLocalSystemSid) || sid.IsWellKnown(windows.WinBuiltinAdministratorsSid))
	}
	if err != nil || !allowed(owner) {
		return false
	}
	// Windows can assign Administrators as the default owner of files that
	// an elevated user creates. Still require an explicit grant to this user.
	if private && !owner.Equals(user.User.Sid) &&
		!(owner.IsWellKnown(windows.WinBuiltinAdministratorsSid) && windows.GetCurrentProcessToken().IsElevated()) {
		return false
	}
	acl, _, err := sd.DACL()
	if err != nil || acl == nil {
		return false
	}
	const write = windows.GENERIC_ALL | windows.GENERIC_WRITE | windows.WRITE_DAC | windows.WRITE_OWNER | windows.DELETE |
		windows.FILE_WRITE_ATTRIBUTES | windows.FILE_WRITE_EA | windows.FILE_WRITE_DATA | windows.FILE_APPEND_DATA | 0x40 // FILE_DELETE_CHILD
	userGranted := false
	for i := uint32(0); i < uint32(acl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if windows.GetAce(acl, i, &ace) != nil {
			return false
		}
		switch ace.Header.AceType {
		case windows.ACCESS_DENIED_ACE_TYPE:
			continue
		case windows.ACCESS_ALLOWED_ACE_TYPE:
			sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
			if sid.Equals(user.User.Sid) && ace.Header.AceFlags&windows.INHERIT_ONLY_ACE == 0 && ace.Mask&(windows.FILE_READ_DATA|windows.GENERIC_READ|windows.GENERIC_ALL) != 0 {
				userGranted = true
			}
			if !allowed(sid) && (private || ace.Mask&write != 0) {
				return false
			}
		default:
			return false // Unrecognized grant semantics.
		}
	}
	return !private || userGranted
}

func tryLock(file *os.File) error {
	err := windows.LockFileEx(windows.Handle(file.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &windows.Overlapped{})
	if errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
		return ErrLocked
	}
	if err != nil {
		return ErrUnavailable
	}
	return nil
}
