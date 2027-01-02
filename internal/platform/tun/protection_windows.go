package tun

import (
	"context"
	"io/fs"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The ordinary private-storage ACL permits the current user to write.
// That user may also have an unelevated session, so it is not sufficient here.
func (n Native) protected(ctx context.Context, exe string, check func(string, bool) bool) bool {
	if !check(exe, false) || n.ManagedRoot == "" || n.CheckCore == nil ||
		!n.CheckCore(ctx, func(file string) bool { return check(file, false) }) {
		return false
	}
	// Existing configuration and the directories used for the next attempt
	// both matter. Do not open configuration contents or follow links.
	for _, leaf := range []string{"catalog", "runtime"} {
		remaining := 4096
		err := filepath.WalkDir(filepath.Join(n.ManagedRoot, leaf), func(path string, entry fs.DirEntry, err error) error {
			remaining--
			if err != nil || ctx.Err() != nil || remaining < 0 || !check(path, entry.IsDir()) {
				return fs.ErrPermission
			}
			return nil
		})
		if err != nil {
			return false
		}
	}
	return true
}

type pathProtection uint8

const (
	pathUnverified pathProtection = iota
	pathMultipleLinks
	pathProtected
)

func protectedPath(path string, dir bool) bool {
	return inspectPath(path, dir) == pathProtected
}

func inspectPath(path string, dir bool) pathProtection {
	vol := filepath.VolumeName(path)
	if len(vol) != 2 || !filepath.IsAbs(path) || filepath.Clean(path) != path ||
		strings.Contains(path[len(vol):], ":") {
		return pathUnverified
	}
	root := vol + `\`
	p, err := windows.UTF16PtrFromString(root)
	if err != nil || windows.GetDriveType(p) != windows.DRIVE_FIXED {
		return pathUnverified
	}
	// Walk from the volume down so a junction cannot redirect inspection.
	if protectedEntry(root, true, true) != pathProtected {
		return pathUnverified
	}
	current := root
	for _, part := range strings.Split(path[len(root):], `\`) {
		if !filepath.IsLocal(part) || strings.TrimRight(part, ". ") != part {
			return pathUnverified
		}
		current = filepath.Join(current, part)
		if result := protectedEntry(current, current != path || dir, false); result != pathProtected {
			return result
		}
	}
	if current != path {
		return pathUnverified
	}
	return pathProtected
}

func protectedEntry(path string, dir, root bool) pathProtection {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return pathUnverified
	}
	h, err := windows.CreateFile(p, windows.READ_CONTROL|windows.FILE_READ_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return pathUnverified
	}
	defer windows.CloseHandle(h)
	var info windows.ByHandleFileInformation
	if windows.GetFileInformationByHandle(h, &info) != nil ||
		info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 ||
		(info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0) != dir {
		return pathUnverified
	}
	// Keep the single-link requirement for every file. Report the specific
	// refusal from this handle without opening or enumerating any other name.
	if !dir && info.NumberOfLinks != 1 {
		if info.NumberOfLinks > 1 {
			return pathMultipleLinks
		}
		return pathUnverified
	}
	sd, err := windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil || !protectedACL(sd, root) {
		return pathUnverified
	}
	return pathProtected
}

func privileged(sid *windows.SID) bool {
	const installer = "S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464"
	return sid != nil && sid.IsValid() && (sid.IsWellKnown(windows.WinLocalSystemSid) ||
		sid.IsWellKnown(windows.WinBuiltinAdministratorsSid) || sid.String() == installer)
}

func protectedACL(sd *windows.SECURITY_DESCRIPTOR, root bool) bool {
	owner, _, err := sd.Owner()
	if err != nil || !privileged(owner) {
		return false
	}
	acl, _, err := sd.DACL()
	if err != nil || acl == nil {
		return false
	}
	const deleteChild = 0x40
	write := windows.ACCESS_MASK(windows.GENERIC_ALL | windows.GENERIC_WRITE | windows.WRITE_DAC | windows.WRITE_OWNER |
		windows.DELETE | deleteChild | windows.FILE_WRITE_ATTRIBUTES | windows.FILE_WRITE_EA)
	// Creating an unrelated sibling at the volume root cannot replace an
	// existing protected directory. DELETE_CHILD remains disqualifying.
	if !root {
		write |= windows.FILE_WRITE_DATA | windows.FILE_APPEND_DATA
	}
	for i := uint32(0); i < uint32(acl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if windows.GetAce(acl, i, &ace) != nil {
			return false
		}
		switch ace.Header.AceType {
		case windows.ACCESS_DENIED_ACE_TYPE:
			continue
		case windows.ACCESS_ALLOWED_ACE_TYPE:
			if ace.Header.AceFlags&windows.INHERIT_ONLY_ACE == 0 && ace.Mask&write != 0 &&
				!privileged((*windows.SID)(unsafe.Pointer(&ace.SidStart))) {
				return false
			}
		default:
			return false
		}
	}
	return true
}
