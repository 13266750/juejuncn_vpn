package tun

import (
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Only the signed Windows amd64 package checked in docs/75. A different
// package or image needs independent review, even in FileRepository.
const (
	wintunPackage = "wintun.inf_amd64_8ed20477a29aa8f7"
	wintunSHA256  = "1a7bb3555c5419befb1a5f54267dcae9a7af16749ddf4eef9b431fcf0b863110"
)

func driverPeer(root, path string) string {
	system := filepath.Join(root, "System32")
	driver := filepath.Join(system, "drivers", "wintun.sys")
	store := filepath.Join(system, "DriverStore", "FileRepository", wintunPackage, "wintun.sys")
	switch {
	case strings.EqualFold(path, driver):
		return store
	case strings.EqualFold(path, store):
		return driver
	}
	return ""
}

func inspectDriverImage(root, path string) pathProtection {
	result := inspectPath(path, false)
	peer := driverPeer(root, path)
	if peer == "" || (result != pathProtected && result != pathMultipleLinks) {
		return result
	}
	if result == pathProtected {
		// A split pair must not silently take the single-link path.
		// Verify the peer's ancestors even when checking for absence.
		if inspectPath(peer, false) != pathMissing {
			return pathUnverified
		}
		return result
	}
	if !protectedPath(filepath.Dir(peer), true) {
		return pathMultipleLinks
	}
	// Pin BOTH names without sharing write or delete. Never trust the
	// generic inspection's link count, ACL or identity across the reopen.
	first, err := openImage(path)
	if err != nil {
		return pathMultipleLinks
	}
	defer windows.CloseHandle(first)
	second, err := openImage(peer)
	if err != nil {
		return pathMultipleLinks
	}
	defer windows.CloseHandle(second)
	if !protectedHandle(first, false) || !protectedHandle(second, false) ||
		!sameImage(first, second, wintunSHA256) {
		return pathMultipleLinks
	}
	return pathProtected
}

func openImage(path string) (windows.Handle, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, err
	}
	return windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil,
		windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
}

// FILE_ID_INFO identifies a file on its volume, including on file systems
// where the legacy 64-bit file index alone is not unique.
type imageID struct {
	Volume uint64
	File   [16]byte
}

func linkedImage(h windows.Handle) (imageID, uint32, bool) {
	var info windows.ByHandleFileInformation
	var id imageID
	if windows.GetFileInformationByHandle(h, &info) != nil ||
		info.FileAttributes&(windows.FILE_ATTRIBUTE_REPARSE_POINT|windows.FILE_ATTRIBUTE_DIRECTORY) != 0 ||
		info.NumberOfLinks != 2 || info.FileSizeHigh != 0 || info.FileSizeLow == 0 || info.FileSizeLow > 1<<20 ||
		windows.GetFileInformationByHandleEx(h, windows.FileIdInfo, (*byte)(unsafe.Pointer(&id)), uint32(unsafe.Sizeof(id))) != nil ||
		id.Volume == 0 || id.File == [16]byte{} {
		return imageID{}, 0, false
	}
	return id, info.FileSizeLow, true
}

// With both distinct, ACL-checked directory entries open, two links to
// the same file exhaust its names. Two identical copies do not qualify.
func sameImage(first, second windows.Handle, digest string) bool {
	id, size, ok := linkedImage(first)
	if !ok {
		return false
	}
	buf := make([]byte, size)
	for _, h := range []windows.Handle{first, second} {
		other, length, ok := linkedImage(h)
		if !ok || other != id || length != size {
			return false
		}
		var n uint32
		if windows.ReadFile(h, buf, &n, nil) != nil || n != size {
			return false
		}
		sum := sha256.Sum256(buf)
		if hex.EncodeToString(sum[:]) != digest {
			return false
		}
	}
	for _, h := range []windows.Handle{first, second} {
		if current, n, ok := linkedImage(h); !ok || current != id || n != size {
			return false
		}
	}
	return true
}
