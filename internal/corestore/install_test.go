package corestore

import (
	"bytes"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestInstallAndSwitch(t *testing.T) {
	m := manager(t)
	got, i := m.Installed()
	expect(t, i, "")
	if len(got) != 0 {
		t.Fatal("unexpected first-run installs")
	}
	_, i = m.SetActive("1.5.0")
	expect(t, i, NotInstalled)
	if _, err := os.Stat(m.dir); !os.IsNotExist(err) {
		t.Fatal("read created store")
	}
	data := fixture(t)
	serve(t, m, "1.5.0", data)
	var phases []Phase
	var last int64
	a, i := m.Install(t.Context(), "1.5.0", func(p Progress) {
		if p.Version != "1.5.0" || p.TotalBytes != int64(len(data)) || p.DoneBytes < last || p.DoneBytes > p.TotalBytes {
			t.Error("invalid progress")
		}
		last = p.DoneBytes
		phases = append(phases, p.Phase)
	})
	expect(t, i, "")
	if !slices.Equal(slices.Compact(phases), []Phase{Downloading, Verifying, Extracting, Installing, Done}) ||
		last != int64(len(data)) || a.Active || !a.VerifiedBaseline || !a.Supported || a.InstalledAt.IsZero() ||
		a.Path != filepath.Join(m.dir, a.Version, "Throne", mainName) {
		t.Fatal("unexpected installation or progress")
	}
	if string(read(t, filepath.Join(filepath.Dir(a.Path), "plugins", "data"))) != "plugin" ||
		string(read(t, filepath.Join(m.dir, a.Version, "notes"))) != "release" ||
		!bytes.Equal(read(t, filepath.Join(m.dir, downloads, a.Version, a.AssetName)), data) {
		t.Fatal("incomplete package or retained archive")
	}
	checkPrivateDTO(t, a)
	if v, i := m.Active(); v != "" || i.Code != "" {
		t.Fatal("install implicitly activated")
	}
	v, i := m.SetActive(a.Version)
	expect(t, i, "")
	if v != a.Version {
		t.Fatal("wrong active")
	}
	b := install(t, m, "v1.4.0")
	if b.Version != "1.4.0" || b.VerifiedBaseline || b.Active {
		t.Fatal("incorrect normalized metadata")
	}
	if v, i := m.Active(); v != a.Version || i.Code != "" {
		t.Fatal("second install changed active")
	}
	_, i = m.SetActive(b.Version)
	expect(t, i, "")
	restarted, i := New(filepath.Dir(m.dir))
	expect(t, i, "")
	v, i = restarted.Active()
	expect(t, i, "")
	got, i = restarted.Installed()
	expect(t, i, "")
	if v != b.Version || len(got) != 2 || got[0] != a || !got[1].Active || got[1].Path != b.Path {
		t.Fatal("selection or old version lost on restart")
	}
	statePath := filepath.Join(m.dir, stateFile)
	before := read(t, statePath)
	m.assets.Transport = roundTrip(func(*http.Request) (*http.Response, error) {
		t.Fatal("idempotent install downloaded the archive again")
		return nil, nil
	})
	again, i := m.Install(t.Context(), b.Tag, nil)
	expect(t, i, "")
	if again != got[1] || !bytes.Equal(before, read(t, statePath)) {
		t.Fatal("reinstall was not idempotent")
	}
}
