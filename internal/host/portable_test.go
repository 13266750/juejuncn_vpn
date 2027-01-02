package host

import (
	"bytes"
	"encoding/json"
	"os"
	"reflect"
	"testing"

	"github.com/13266750/juejuncn_vpn/internal/backup"
)

const fakePortablePass = "fake-test-only-可携带"

func TestPortableArchiveAcrossStores(t *testing.T) {
	source, exporter, file := archiveHarness(t)
	profile := source.save(managedInput("portable"))
	want, err := source.store.Load()
	if err != nil {
		t.Fatal("source catalog")
	}
	ctx := t.Context()
	r := requestFor(exporter)
	bindingError(t, exporter.ExportPortable(ctx, r, ""), "backup_passphrase")
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatal("file created before validation")
	}
	bindingData(t, exporter.ExportPortable(ctx, r, fakePortablePass))
	data, err := os.ReadFile(file)
	if err != nil || bytes.Contains(data, []byte(fakePortablePass)) || bytes.Contains(data, []byte(syntheticMarker)) {
		t.Fatal("export leaked plaintext")
	}
	dest, service, path := archiveHarness(t)
	if os.WriteFile(path, data, 0600) != nil {
		t.Fatal("copy")
	}
	dest.save()
	dest.save()
	r = requestFor(service)
	original, err := dest.store.Load()
	if err != nil {
		t.Fatal("baseline")
	}
	p := bindingData(t, service.PreviewPortable(ctx, r, fakePortablePass))
	if p.Mode != backup.Portable || p.Before.Profiles != 2 || p.After.Profiles != 1 || p.After.MissingNodes != 0 {
		t.Fatal("portable preview")
	}
	wrong := service.PreviewPortable(ctx, r, "fake-incorrect-test")
	bindingError(t, wrong, "backup_passphrase")
	receipt, _ := json.Marshal(wrong)
	if bytes.Contains(receipt, []byte("fake-incorrect-test")) || (wrong.Data != nil && wrong.Data.ID != "") {
		t.Fatal("unsafe failure")
	}
	bindingError(t, service.RestoreArchive(ctx, r, p.ID), "preview_expired")
	bindingError(t, service.PreviewRestore(ctx, r), "backup_passphrase")
	current, err := dest.store.Load()
	if err != nil || !reflect.DeepEqual(current, original) || requestFor(service) != r {
		t.Fatal("wrong passphrase changed catalog")
	}
	p = bindingData(t, service.PreviewPortable(ctx, r, fakePortablePass))
	bindingData(t, service.RestoreArchive(ctx, r, p.ID))
	got, err := dest.store.Load()
	backup.Rebase(&want, r.ExpectedRevision+1)
	if err != nil || !reflect.DeepEqual(got, want) || len(got.Profiles) != 1 || got.Profiles[0].ID != profile.ID ||
		got.Profiles[0].Nodes[0].Auth != syntheticMarker || got.Sources[0].Locator == "" || !dest.core.Idle() {
		t.Fatal("restore")
	}
}
