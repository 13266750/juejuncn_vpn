package corestore

import (
	"errors"
	"os"
	"strconv"

	"golang.org/x/sys/windows"
)

func fileID(f *os.File) (string, error) {
	var x windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(windows.Handle(f.Fd()), &x); err != nil {
		return "", err
	}
	return strconv.FormatUint(uint64(x.VolumeSerialNumber), 10) + "-" + strconv.FormatUint(uint64(x.FileIndexHigh)<<32|uint64(x.FileIndexLow), 10), nil
}

func lockStore(f *os.File) Issue {
	err := windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &windows.Overlapped{})
	if errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
		return issue(Busy)
	}
	return storage(err)
}

// Windows does not support fsync on a directory. Files are flushed before
// publication and state is read back while the writer lock is held.
func syncDir(root *os.Root, name string) error { return nil }
