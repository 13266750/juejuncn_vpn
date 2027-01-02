//go:build windows && amd64 && m1real

package corestore

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"unsafe"

	"github.com/13266750/juejuncn_vpn/internal/local"
	"golang.org/x/sys/windows"
)

// M1VM is available only to the explicitly tagged acceptance binaries. Its
// approvals are local to this registry. Never change the shipping table.
type M1VM struct {
	*Registry
	Root, Private string
}

func OpenM1VM() (*M1VM, Issue) {
	dir := os.Getenv("M1_REAL_ROOT")
	if dir == "" || !filepath.IsAbs(dir) || filepath.Clean(dir) != dir || filepath.Dir(dir) == dir || !local.SafeArchivePath(dir) {
		return nil, issue(UnsafePath)
	}
	if err := createStore(dir); err != nil && !errors.Is(err, os.ErrExist) {
		return nil, storage(err)
	}
	m, i := New(dir)
	if i.Code != "" {
		return nil, i
	}
	children, err := os.ReadDir(dir)
	if err != nil {
		return nil, storage(err)
	}
	for _, item := range children {
		if !item.IsDir() || item.Name() != "cores" && item.Name() != "vm-evidence" {
			return nil, issue(Conflict)
		}
	}
	private := filepath.Join(dir, "vm-evidence")
	if err = createStore(private); err != nil && !errors.Is(err, os.ErrExist) {
		return nil, storage(err)
	}
	if local.CheckPrivate(private, true) != nil {
		return nil, issue(UnsafePath)
	}
	r := m.Managed()
	// Keep the tagged VM's temporary approvals independent of production.
	r.approvals = nil
	return &M1VM{r, dir, private}, Issue{}
}

// Candidates must originate from this registry's live, fixed-origin query.
// Install still performs the full tag, asset, digest and archive verification.
func (vm *M1VM) Candidates(ctx context.Context, k Kind) (Releases, Issue) {
	list, i := vm.Available(ctx, k)
	if i.Code != "" {
		return Releases{}, i
	}
	for _, item := range list.Items {
		if item.Blocked.Code == Unverified && validDigest(item.digest) {
			vm.approvals = append(vm.approvals, approval{kind: k, version: item.Version, id: item.id, size: item.Size, digest: item.digest})
		}
	}
	return list, Issue{}
}

type vmReceipt struct {
	Kind    Kind
	Version string
	ID      int64
	Size    int64
	Digest  string
}

// Bind the official metadata to the current VM user. The engine test never
// promotes an arbitrary on-disk state.json into a trusted release.
func vmProtect(data []byte, seal bool) ([]byte, bool) {
	if len(data) == 0 || len(data) > 64<<10 {
		return nil, false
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
		return nil, false
	}
	defer windows.LocalFree(windows.Handle(uintptr(unsafe.Pointer(out.Data))))
	if out.Size == 0 || out.Size > 64<<10 {
		return nil, false
	}
	return append([]byte(nil), unsafe.Slice(out.Data, out.Size)...), true
}

func (vm *M1VM) SealPair(k Kind, versions []string) Issue {
	if len(versions) != 2 || versions[0] == versions[1] {
		return issue(InvalidInstall)
	}
	var pair []vmReceipt
	for _, v := range versions {
		for _, a := range vm.approvals {
			if a.kind == k && a.version == v {
				pair = append(pair, vmReceipt{k, v, a.id, a.size, a.digest})
				break
			}
		}
	}
	if len(pair) != 2 {
		return issue(Unverified)
	}
	data, err := json.Marshal(pair)
	if err != nil {
		return issue(InvalidState)
	}
	blob, ok := vmProtect(data, true)
	if !ok {
		return issue(StorageFailed)
	}
	root, err := os.OpenRoot(vm.Private)
	if err != nil {
		return storage(err)
	}
	defer root.Close()
	if _, ok := provider(k); !ok {
		return issue(InvalidRelease)
	}
	name := string(k) + ".json"
	pending := name + ".new"
	if i := writePrivate(root, pending, blob); i.Code != "" {
		return i
	}
	return storage(root.Rename(pending, name))
}

func (vm *M1VM) OpenPair(k Kind) ([]string, Issue) {
	if _, ok := provider(k); !ok {
		return nil, issue(InvalidRelease)
	}
	root, err := os.OpenRoot(vm.Private)
	if err != nil {
		return nil, storage(err)
	}
	defer root.Close()
	var blob []byte
	if i := readPrivate(root, string(k)+".json", &blob); i.Code != "" {
		return nil, i
	}
	raw, ok := vmProtect(blob, false)
	var pair []vmReceipt
	if !ok || !decodeDocument(raw, &pair, true) || len(pair) != 2 || pair[0].Version == pair[1].Version {
		return nil, issue(InvalidState)
	}
	for _, a := range pair {
		if a.Kind != k || !ValidVersion(a.Version) || !validDigest(a.Digest) || a.ID <= 0 || a.Size <= 0 || a.Size > maxAssetSize {
			return nil, issue(InvalidState)
		}
	}
	for _, a := range pair {
		vm.approvals = append(vm.approvals, approval{kind: k, version: a.Version, id: a.ID, size: a.Size, digest: a.Digest})
	}
	return []string{pair[0].Version, pair[1].Version}, Issue{}
}
