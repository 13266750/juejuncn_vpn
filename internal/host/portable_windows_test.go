//go:build windows && amd64 && m80real

package host

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/13266750/juejuncn_vpn/internal/backup"
	"github.com/13266750/juejuncn_vpn/internal/catalog"
)

// Copy only the two synthetic archives to another desktop. The destination
// uses its own real catalog protection, never the source account's DPAPI.
func TestPortableVM(t *testing.T) {
	stage := os.Getenv("M80_ARCHIVE")
	if stage == "" {
		t.Skip("two dedicated test directories only")
	}
	h, s, path := archiveHarness(t)
	ctx := t.Context()
	const localName = "local.jvbackup"
	const portableName = "portable.jvbackup"
	if stage == "export" {
		h.save(managedInput("portable"))
		r := requestFor(s)
		for _, name := range []string{localName, portableName} {
			if name == localName {
				bindingData(t, s.ExportArchive(ctx, r, backup.Local))
			} else {
				bindingData(t, s.ExportPortable(ctx, r, fakePortablePass))
			}
			data, err := os.ReadFile(path)
			if err != nil || bytes.Contains(data, []byte(fakePortablePass)) || bytes.Contains(data, []byte(syntheticMarker)) {
				t.Fatal("export")
			}
			out, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
			if err != nil {
				t.Fatal("new files only")
			}
			_, err = out.Write(data)
			if out.Close() != nil || err != nil || os.Remove(path) != nil {
				t.Fatal("transfer staging")
			}
		}
		return
	}
	if stage != "restore" {
		t.Fatal("unknown stage")
	}
	store, err := catalog.Open(filepath.Join(filepath.Dir(h.base), "destination"))
	if err != nil {
		t.Fatal("destination store")
	}
	h.ManagedCoordinator.store = store
	h.save()
	h.save()
	r := requestFor(s)
	before, err := store.Load()
	if err != nil {
		t.Fatal("original")
	}
	preserved := func() {
		t.Helper()
		now, err := store.Load()
		if err != nil || !reflect.DeepEqual(now, before) || requestFor(s) != r {
			t.Fatal("destination changed")
		}
	}
	choose := func(name string) {
		t.Helper()
		data, err := os.ReadFile(name)
		if err != nil || os.WriteFile(path, data, 0600) != nil {
			t.Fatal("copy archive")
		}
	}
	choose(localName)
	bindingError(t, s.PreviewRestore(ctx, r), "backup_protection")
	bindingError(t, s.PreviewPortable(ctx, r, fakePortablePass), "backup_invalid")
	preserved()
	t.Log("foreign DPAPI rejected, original unchanged")
	choose(portableName)
	bindingError(t, s.PreviewPortable(ctx, r, "fake-wrong-only"), "backup_passphrase")
	preserved()
	t.Log("wrong passphrase rejected, original unchanged")
	preview := bindingData(t, s.PreviewPortable(ctx, r, fakePortablePass))
	preserved()
	bindingData(t, s.RestoreArchive(ctx, r, preview.ID))
	now, err := store.Load()
	old, oldErr := store.Revision(r.ExpectedRevision)
	if err != nil || oldErr != nil || !reflect.DeepEqual(old, before) || now.Revision != before.Revision+1 ||
		len(now.Profiles) != 1 || now.Profiles[0].Nodes[0].Auth != syntheticMarker || now.Sources[0].Locator == "" {
		t.Fatal("cross-machine readback")
	}
	t.Log("portable restore and original revision verified")
}
