package host

import (
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"unsafe"

	"github.com/13266750/juejuncn_vpn/internal/local"
	"golang.org/x/sys/windows"
)

// Both IDs, creation times and content are part of the receipt. No private
// config, external pathname or reusable process capability goes into it.
func tunConfigIdentity(c *managedConfig) string {
	h := sha256.New()
	entries, err := os.ReadDir(c.dir)
	if err != nil || len(entries) != 1 || entries[0].Name() != "config.json" {
		return ""
	}
	for i, want := range []os.FileInfo{c.owner, c.file} {
		path := c.dir
		if i == 1 {
			path = filepath.Join(path, "config.json")
		}
		if want == nil || local.CheckPrivate(path, i == 0) != nil {
			return ""
		}
		f, err := os.Open(path)
		if err != nil {
			return ""
		}
		defer f.Close()
		st, err := f.Stat()
		var id [24]byte
		var info windows.ByHandleFileInformation
		handle := windows.Handle(f.Fd())
		if err != nil || !os.SameFile(st, want) || windows.GetFileInformationByHandle(handle, &info) != nil ||
			windows.GetFileInformationByHandleEx(handle, windows.FileIdInfo, &id[0], uint32(unsafe.Sizeof(id))) != nil || id == [24]byte{} {
			return ""
		}
		h.Write(id[:])
		fmt.Fprintf(h, "%d/", info.CreationTime.Nanoseconds())
		if i == 1 {
			if st.Size() <= 0 || st.Size() > 64<<20 || info.NumberOfLinks != 1 {
				return ""
			}
			if written, err := io.CopyN(h, f, st.Size()); err != nil || written != st.Size() {
				return ""
			}
		}
	}
	return fmt.Sprintf("%x", h.Sum(nil))
}
