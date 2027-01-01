package catalog

import (
	"bytes"
	"golang.org/x/sys/windows"
	"unsafe"
)

// No machine scope and no dialog. The protected payload includes the graph,
// its secret references and the local storage identity.
func userProtect(data []byte, seal bool) ([]byte, error) {
	if len(data) == 0 || len(data) > maxSealed {
		return nil, ErrIntegrity
	}
	in := windows.DataBlob{Size: uint32(len(data)), Data: &data[0]}
	var out windows.DataBlob
	var err error
	if seal {
		err = windows.CryptProtectData(&in, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out)
	} else {
		err = windows.CryptUnprotectData(&in, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out)
	}
	if err != nil || out.Data == nil {
		return nil, ErrProtection
	}
	defer windows.LocalFree(windows.Handle(uintptr(unsafe.Pointer(out.Data))))
	if out.Size == 0 || out.Size > maxSealed {
		return nil, ErrIntegrity
	}
	buf := unsafe.Slice(out.Data, out.Size)
	defer clear(buf)
	return bytes.Clone(buf), nil
}

func syncDirectory(*Store) error { return nil }
