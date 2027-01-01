package corestore

import (
	"errors"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Give cores a protected, inheritable DACL from creation, as in internal/local.
// Never rewrite the permissions of an existing portable installation.
func createStore(path string) error {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return err
	}
	sid := user.User.Sid.String()
	sd, err := windows.SecurityDescriptorFromString("O:" + sid + "D:P(A;OICI;FA;;;" + sid + ")(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)")
	if err != nil {
		return err
	}
	sa := &windows.SecurityAttributes{SecurityDescriptor: sd}
	sa.Length = uint32(unsafe.Sizeof(*sa))
	if len(path) >= 240 {
		path = `\\?\` + path
	}
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	return windows.CreateDirectory(p, sa)
}

func platformCode(err error) Code {
	switch {
	case errors.Is(err, windows.ERROR_DISK_FULL), errors.Is(err, windows.ERROR_HANDLE_DISK_FULL):
		return DiskFull
	case errors.Is(err, windows.ERROR_SHARING_VIOLATION), errors.Is(err, windows.ERROR_LOCK_VIOLATION):
		return InUse
	case errors.Is(err, windows.ERROR_WRITE_PROTECT):
		return AccessDenied
	}
	return StorageFailed
}
