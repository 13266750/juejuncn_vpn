package corestore

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestCorruptRegistryFailsClosed(t *testing.T) {
	m := manager(t)
	a := install(t, m, baselineTag)
	_, i := m.SetActive(a.Version)
	expect(t, i, "")
	path := filepath.Join(m.dir, stateFile)
	good := read(t, path)
	var s state
	must(t, json.Unmarshal(good, &s))
	if s.Schema != schema || s.Active != a.Version || len(s.Installed) != 1 ||
		s.Installed[0].ProgramDir != "Throne" || s.Installed[0].Tag != a.Tag {
		t.Fatal("missing metadata")
	}
	bad := [][]byte{
		[]byte("{"), []byte("null"), []byte(`{"schema":2,"installed":[]}`),
		append(bytes.Clone(good), '1'),
		bytes.Replace(good, []byte(`"programDir":"Throne"`), []byte(`"programDir":"../escape"`), 1),
		bytes.Replace(good, []byte(`"active":"1.5.0"`), []byte(`"active":"2.0.0"`), 1),
	}
	s.Installed = append(s.Installed, s.Installed[0])
	duplicate, err := json.Marshal(s)
	must(t, err)
	for _, data := range append(bad, duplicate) {
		must(t, os.WriteFile(path, data, 0600))
		_, i := m.Installed()
		expect(t, i, InvalidState)
		_, i = m.Active()
		expect(t, i, InvalidState)
		_, i = m.SetActive(a.Version)
		expect(t, i, InvalidState)
		_, i = m.Install(t.Context(), a.Tag, nil)
		expect(t, i, InvalidState)
		if !bytes.Equal(read(t, path), data) {
			t.Fatal("corrupt state overwritten")
		}
	}
	must(t, os.WriteFile(path, good, 0600))
	if v, i := m.Active(); i.Code != "" || v != a.Version {
		t.Fatal("installation was modified")
	}
}

func TestDamagedAndUntrackedInstallations(t *testing.T) {
	m := manager(t)
	a := install(t, m, "1.4.0")
	b := install(t, m, baselineTag)
	_, i := m.SetActive(b.Version)
	expect(t, i, "")
	statePath := filepath.Join(m.dir, stateFile)
	old := read(t, statePath)
	must(t, os.Remove(filepath.Join(filepath.Dir(b.Path), coreName)))
	if v, i := m.Active(); v != "" || i.Code != InvalidActive {
		t.Fatal("broken active returned as usable")
	}
	got, i := m.Installed()
	expect(t, i, InvalidActive)
	if len(got) != 1 || got[0] != a {
		t.Fatal("intact version not available for recovery")
	}
	_, i = m.Install(t.Context(), b.Tag, nil)
	expect(t, i, Conflict)
	_, i = m.SetActive(b.Version)
	expect(t, i, InvalidActive)
	if !bytes.Equal(old, read(t, statePath)) {
		t.Fatal("invalid selection changed state")
	}
	_, i = m.SetActive(a.Version)
	expect(t, i, "")
	_, i = m.SetActive(b.Version)
	expect(t, i, InvalidInstall)
	_, i = m.Install(t.Context(), b.Tag, nil)
	expect(t, i, Conflict)
	_, i = m.SetActive("../1.4.0")
	expect(t, i, InvalidTag)
	_, i = m.SetActive("1.7.0")
	expect(t, i, NotInstalled)
	must(t, os.Remove(statePath))
	_, i = m.SetActive(a.Version)
	expect(t, i, NotInstalled)
	serve(t, m, a.Tag, fixture(t))
	_, i = m.Install(t.Context(), a.Tag, nil)
	expect(t, i, Conflict)
	if len(read(t, a.Path)) == 0 {
		t.Fatal("unregistered install overwritten")
	}
}

func TestRepairOnlyAfterBothTargetsMovedAside(t *testing.T) {
	m := manager(t)
	a := install(t, m, "1.4.0")
	b := install(t, m, baselineTag)
	_, i := m.SetActive(b.Version)
	expect(t, i, "")
	oldPackage := filepath.Join(m.dir, "saved-package")
	oldArchive := filepath.Join(m.dir, "saved-archive")
	must(t, os.Rename(filepath.Join(m.dir, b.Version), oldPackage))
	must(t, os.Rename(filepath.Join(m.dir, downloads, b.Version), oldArchive))
	_, i = m.Install(t.Context(), b.Tag, nil)
	expect(t, i, Conflict)
	_, i = m.SetActive(a.Version)
	expect(t, i, "")
	must(t, os.Rename(oldArchive, filepath.Join(m.dir, downloads, b.Version)))
	_, i = m.Install(t.Context(), b.Tag, nil)
	expect(t, i, Conflict)
	must(t, os.Rename(filepath.Join(m.dir, downloads, b.Version), oldArchive))
	install(t, m, b.Tag)
	got, i := m.Installed()
	expect(t, i, "")
	if len(got) != 2 || got[0].Version != b.Version || !got[1].Active ||
		len(read(t, filepath.Join(oldPackage, "notes"))) == 0 || len(read(t, filepath.Join(oldArchive, b.AssetName))) == 0 {
		t.Fatal("repair lost previous files or selection")
	}
}

func TestCommitRollback(t *testing.T) {
	m := manager(t)
	a := install(t, m, "1.4.0")
	_, i := m.SetActive(a.Version)
	expect(t, i, "")
	statePath := filepath.Join(m.dir, stateFile)
	before := read(t, statePath)
	serve(t, m, baselineTag, fixture(t))
	// Force just the final rename to fail, after both directory moves.
	_, i = m.Install(t.Context(), baselineTag, func(p Progress) {
		if p.Phase == Installing {
			jobs, err := os.ReadDir(filepath.Join(m.dir, staging))
			must(t, err)
			if len(jobs) != 1 {
				t.Fatal("wrong number of staging jobs")
			}
			must(t, os.Remove(filepath.Join(m.dir, staging, jobs[0].Name(), stateFile)))
		}
	})
	expect(t, i, StorageFailed)
	for _, dir := range []string{baselineTag, filepath.Join(downloads, baselineTag)} {
		if _, err := os.Stat(filepath.Join(m.dir, dir)); !os.IsNotExist(err) {
			t.Fatal("rollback failed")
		}
	}
	if !bytes.Equal(before, read(t, statePath)) {
		t.Fatal("rollback changed state")
	}
	if v, i := m.Active(); v != a.Version || i.Code != "" {
		t.Fatal("rollback invalidated earlier installation")
	}
	install(t, m, baselineTag)
}

func TestDestinationAppearsDuringInstall(t *testing.T) {
	m := manager(t)
	serve(t, m, baselineTag, fixture(t))
	target := filepath.Join(m.dir, downloads, baselineTag)
	_, i := m.Install(t.Context(), baselineTag, func(p Progress) {
		if p.Phase == Installing {
			must(t, os.Mkdir(target, 0700))
			must(t, os.WriteFile(filepath.Join(target, "keep"), []byte("existing"), 0600))
		}
	})
	expect(t, i, Conflict)
	if string(read(t, filepath.Join(target, "keep"))) != "existing" {
		t.Fatal("unrelated directory replaced")
	}
	if _, err := os.Stat(filepath.Join(m.dir, baselineTag)); !os.IsNotExist(err) {
		t.Fatal("version directory published despite conflict")
	}
}

func TestInvalidPathsAndStorageIssues(t *testing.T) {
	for _, p := range []string{"", ".", "relative", t.TempDir() + string(filepath.Separator) + "."} {
		_, i := New(p)
		expect(t, i, UnsafePath)
	}
	expect(t, storage(os.ErrPermission), AccessDenied)
	expect(t, storage(syscall.ENOSPC), DiskFull)
	expect(t, storage(os.ErrExist), Conflict)
	if (Issue{Code: "unknown", Hint: "remote"}).LocalHint() != "" {
		t.Fatal("unknown hint echoed")
	}
	m := manager(t)
	a := install(t, m, baselineTag)
	must(t, os.Link(a.Path, filepath.Join(m.dir, "alias")))
	_, i := m.SetActive(a.Version)
	expect(t, i, InvalidInstall)
}

func TestSymlinkCannotRedirectStore(t *testing.T) {
	m := manager(t)
	outside := t.TempDir()
	if os.Symlink(outside, m.dir) != nil {
		t.Skip("directory symlinks unavailable")
	}
	defer os.Remove(m.dir)
	serve(t, m, baselineTag, fixture(t))
	_, i := m.Install(t.Context(), baselineTag, nil)
	expect(t, i, UnsafePath)
	_, i = New(filepath.Dir(m.dir))
	expect(t, i, UnsafePath)
	files, err := os.ReadDir(outside)
	must(t, err)
	if len(files) > 0 {
		t.Fatal("write escaped application directory")
	}
}
