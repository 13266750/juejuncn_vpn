package corestore

import (
	"archive/zip"
	"bytes"
	"context"
	"debug/pe"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func gateOK() SelectionGate {
	return SelectionGate{Ready: func() bool { return true }, InspectVersion: func(ctx context.Context, p Program) Issue {
		l, i := p.Pin(ctx)
		if i.Code == "" {
			l.Close()
		}
		return i
	}}
}

func TestManagedLifecycle(t *testing.T) {
	m := manager(t)
	r := m.Managed()
	ctx := t.Context()
	base, i := m.open(true)
	expect(t, i, "")
	must(t, base.WriteFile(stateFile, []byte("legacy"), 0600))
	base.Close()
	for _, k := range []Kind{SingBox, Xray} {
		for n, v := range []string{"0.9.0", "1.10.0"} {
			o := serveManaged(t, r, k, v, managedZip(t, k, v))
			var phases []Phase
			result, i := r.Install(ctx, o, func(p Progress) {
				phases = append(phases, p.Phase)
				if p.Phase == Installing {
					_, i := r.SetActive(ctx, k, v, 0, gateOK())
					expect(t, i, Busy)
					independent, i := New(filepath.Dir(m.dir))
					expect(t, i, "")
					other := independent.Managed()
					expect(t, other.write(Xray, func(*os.Root) Issue { t.Fatal("second writer"); return Issue{} }), Busy)
				}
			})
			expect(t, i, "")
			expect(t, result.Warning, "")
			if !slices.Equal(slices.Compact(phases), []Phase{Downloading, Verifying, Extracting, Installing, Done}) || result.Revision != uint64(n+1) {
				t.Fatal("progress or revision")
			}
			again, i := r.Install(ctx, o, nil)
			expect(t, i, "")
			if again.Revision != result.Revision {
				t.Fatal("non-idempotent")
			}
		}
		snapshot, i := r.Installed(ctx, k)
		expect(t, i, "")
		if snapshot.Selected != "" || len(snapshot.Installed) != 2 || snapshot.Installed[0].Version != "1.10.0" {
			t.Fatal("wrong install or implicit selection")
		}
		_, i = r.SetActive(ctx, k, "0.9.0", 2, SelectionGate{})
		expect(t, i, SelectionBlocked)
		_, i = r.SetActive(ctx, k, "0.9.0", 1, gateOK())
		expect(t, i, RevisionConflict)
		for n, v := range []string{"0.9.0", "1.10.0", "0.9.0"} {
			rev := uint64(n + 2)
			result, i := r.SetActive(ctx, k, v, rev, gateOK())
			expect(t, i, "")
			if result.Revision != rev+1 {
				t.Fatal("selection revision")
			}
			bad := gateOK()
			bad.InspectVersion = func(context.Context, Program) Issue { return issue(InspectionFailed) }
			_, i = r.SetActive(ctx, k, "1.10.0", rev+1, bad)
			expect(t, i, InspectionFailed)
			p, i := r.Active(ctx, k, v)
			expect(t, i, "")
			l, i := p.Pin(ctx)
			expect(t, i, "")
			if !filepath.IsAbs(l.Path()) || !l.Recheck(ctx) {
				t.Fatal("unverified program")
			}
			l.Close()
		}
	}
	old, err := os.ReadFile(filepath.Join(m.dir, stateFile))
	if err != nil || string(old) != "legacy" {
		t.Fatal("legacy touched")
	}
}

func TestManagedDiskChanges(t *testing.T) {
	for _, rel := range []string{"1.0.0/geoip.dat", "1.0.0/xray.exe", "1.0.0/other.dll", "downloads/1.0.0/Xray-windows-64.zip"} {
		r := manager(t).Managed()
		o := serveManaged(t, r, Xray, "1.0.0", managedZip(t, Xray, "1.0.0"))
		_, i := r.Install(t.Context(), o, nil)
		expect(t, i, "")
		_, i = r.SetActive(t.Context(), Xray, o.Version, 1, gateOK())
		expect(t, i, "")
		name := filepath.Join(r.manager.dir, "xray", filepath.FromSlash(rel))
		if strings.HasSuffix(rel, "geoip.dat") {
			must(t, os.Rename(name, name+".old"))
			must(t, os.WriteFile(name, []byte("fixture"), 0600))
			must(t, os.Remove(name+".old"))
		} else {
			must(t, os.WriteFile(name, []byte("changed"), 0600))
		}
		if _, i = r.Active(t.Context(), Xray, o.Version); i.Code == "" {
			t.Fatal("tampering accepted")
		}
		view, i := r.Installed(t.Context(), Xray)
		expect(t, i, InvalidActive)
		if len(view.Installed) != 0 || view.Selected != "" {
			t.Fatal("damaged entry visible")
		}
	}
}

func TestManagedCancel(t *testing.T) {
	for _, phase := range []Phase{Downloading, Verifying, Extracting, Installing, Done} {
		r := manager(t).Managed()
		o := serveManaged(t, r, Xray, "1.0.0", managedZip(t, Xray, "1.0.0"))
		ctx, cancel := context.WithCancel(t.Context())
		_, i := r.Install(ctx, o, func(p Progress) {
			if p.Phase == phase {
				cancel()
			}
		})
		cancel()
		if phase == Done {
			expect(t, i, "")
		} else {
			expect(t, i, Canceled)
		}
		expect(t, r.Recover(t.Context()), "")
		view, i := r.Installed(t.Context(), Xray)
		expect(t, i, "")
		if (len(view.Installed) > 0) != (phase == Done) {
			t.Fatal("wrong commit on cancellation")
		}
	}
}

func TestInterruptedPublication(t *testing.T) {
	const v = "2.0.0"
	t.Run(string(Xray), func(t *testing.T) {
		testInterruptedPublication(t, Xray, v, managedZip(t, Xray, v))
	})
	t.Run(string(SingBox), func(t *testing.T) {
		testInterruptedPublication(t, SingBox, v, singBoxZip(t, v, []byte("fixture")))
	})
}

func testInterruptedPublication(t *testing.T, k Kind, v string, data []byte) {
	p, _ := provider(k)
	for step := 0; step <= 4; step++ {
		r := manager(t).Managed()
		o := serveManaged(t, r, k, v, data)
		root, i := r.open(k, true)
		expect(t, i, "")
		old, i := loadManifest(root, k)
		expect(t, i, "")
		expect(t, ensureDir(root, downloads), "")
		s, i := newStage(root)
		expect(t, i, "")
		rec, i := r.prepare(t.Context(), s, p, o, func(Phase, int64) {})
		expect(t, i, "")
		next := manifest{1, k, 1, "", []managedRecord{rec}}
		expect(t, stageCommit(s, old, next, v), "")
		if step >= 1 {
			must(t, root.Rename(s.archive(), filepath.Join(downloads, v)))
		}
		if step >= 2 {
			must(t, root.Rename(s.unpacked(), v))
		}
		if step == 3 {
			must(t, root.Rename(s.pending(), stateFile))
		}
		if step == 4 {
			must(t, root.WriteFile(filepath.Join(v, "foreign"), []byte("owner"), 0600))
		}
		root.Close()
		reopened := r.manager.Managed()
		reopened.approvals = r.approvals
		i = reopened.Recover(t.Context())
		if step == 4 {
			expect(t, i, RecoveryRequired)
			if _, err := os.Stat(filepath.Join(r.manager.dir, string(k), v, "foreign")); err != nil {
				t.Fatal("foreign object removed")
			}
			continue
		}
		expect(t, i, "")
		expect(t, reopened.Recover(t.Context()), "")
		snap, i := reopened.Installed(t.Context(), k)
		expect(t, i, "")
		if (snap.Revision == 1) != (step == 3) {
			t.Fatal("wrong crash recovery result")
		}
	}
}

// The official ZIP lists the runtime dependency before the entry point.
func singBoxZip(t *testing.T, v string, dll []byte) []byte {
	t.Helper()
	dir := "sing-box-" + v + "-windows-amd64/"
	return makeZip(t,
		entry{dir + "libcronet.dll", dll, 0700},
		entry{dir + "LICENSE", []byte("fixture"), 0600},
		entry{dir + "sing-box.exe", peFixture(t, pe.IMAGE_FILE_MACHINE_AMD64), 0700})
}

func TestManagedSingBoxPackage(t *testing.T) {
	const v = "1.14.13"
	const dir = "sing-box-1.14.13-windows-amd64/"
	const dll = dir + "libcronet.dll"
	ctx := t.Context()
	r := manager(t).Managed()
	o := serveManaged(t, r, SingBox, v, singBoxZip(t, v, []byte("fixture")))
	result, i := r.Install(ctx, o, nil)
	expect(t, i, "")
	expect(t, result.Warning, "")
	expect(t, r.Recover(ctx), "")
	selected, i := r.SetActive(ctx, SingBox, v, result.Revision, gateOK())
	expect(t, i, "")
	p, i := r.Active(ctx, SingBox, v)
	expect(t, i, "")
	lease, i := p.Pin(ctx)
	expect(t, i, "")
	t.Cleanup(lease.Close)
	base := filepath.Join(r.manager.dir, string(SingBox), v)
	if lease.Path() != filepath.Join(base, dir, "sing-box.exe") || !lease.Recheck(ctx) {
		t.Fatal("unexpected sing-box program or inventory")
	}
	extra := filepath.Join(base, dir, "other.dll")
	must(t, os.WriteFile(extra, []byte("fixture"), 0600))
	if lease.Recheck(ctx) {
		t.Fatal("unexpected DLL accepted during lease")
	}
	must(t, os.Remove(extra))
	lease.Close()
	name := filepath.Join(base, filepath.FromSlash(dll))
	info, err := os.Stat(name)
	must(t, err)
	if !info.Mode().IsRegular() || info.Mode().Perm()&0111 != 0 {
		t.Fatal("unexpected runtime dependency permissions")
	}

	// Keep file identity and length unchanged. Neither an existing Program
	// nor a fresh selection may be used after the dependency changes.
	must(t, os.WriteFile(name, []byte("changed"), 0600))
	_, i = p.Pin(ctx)
	expect(t, i, InvalidInstall)
	_, i = r.Active(ctx, SingBox, v)
	expect(t, i, InvalidInstall)
	_, i = r.SetActive(ctx, SingBox, v, selected.Revision, gateOK())
	expect(t, i, InvalidInstall)
	must(t, os.Remove(name))
	_, i = p.Pin(ctx)
	expect(t, i, InvalidInstall)
	view, i := r.Installed(ctx, SingBox)
	expect(t, i, InvalidActive)
	if view.Selected != "" || len(view.Installed) != 0 {
		t.Fatal("installation with missing DLL still visible")
	}
}

func TestManagedXrayPackage(t *testing.T) {
	// Match the upstream layout, with synthetic bytes for every file.
	extras := []string{"xray_no_window.vbs", "xray_no_window.cmd", "xray_no_window.ps1", "wintun.dll"}
	files := []entry{
		{"README.md", []byte("fixture"), 0600},
		{"xray.exe", peFixture(t, pe.IMAGE_FILE_MACHINE_AMD64), 0700},
		{"geoip.dat", []byte("fixture"), 0600},
		{"geosite.dat", []byte("fixture"), 0600},
		{"LICENSE", []byte("fixture"), 0600},
		{"LICENSE-Wintun", []byte("fixture"), 0600},
	}
	for _, name := range extras {
		files = append(files, entry{name, []byte("fixture"), 0700})
	}
	ctx := t.Context()
	r := manager(t).Managed()
	o := serveManaged(t, r, Xray, "26.12.31", makeZip(t, files...))
	result, i := r.Install(ctx, o, nil)
	expect(t, i, "")
	expect(t, result.Warning, "")
	expect(t, r.Recover(ctx), "")
	_, i = r.SetActive(ctx, Xray, o.Version, result.Revision, gateOK())
	expect(t, i, "")
	p, i := r.Active(ctx, Xray, o.Version)
	expect(t, i, "")
	lease, i := p.Pin(ctx)
	expect(t, i, "")
	dir := filepath.Join(r.manager.dir, string(Xray), o.Version)
	ok := lease.Path() == filepath.Join(dir, "xray.exe") && lease.Recheck(ctx)
	lease.Close()
	if !ok {
		t.Fatal("unexpected Xray program or inventory")
	}
	for _, name := range extras {
		path := filepath.Join(dir, name)
		info, err := os.Stat(path)
		must(t, err)
		if !info.Mode().IsRegular() || info.Mode().Perm()&0111 != 0 {
			t.Fatalf("unexpected permissions on %s", name)
		}
		// Change just the contents, keeping the same length and file identity.
		must(t, os.WriteFile(path, []byte("changed"), 0600))
		_, i = r.Active(ctx, Xray, o.Version)
		expect(t, i, InvalidInstall)
		must(t, os.WriteFile(path, []byte("fixture"), 0600))
		_, i = r.Active(ctx, Xray, o.Version)
		expect(t, i, "")
	}
}

func TestManagedRejectsUnapprovedFiles(t *testing.T) {
	for _, k := range []Kind{SingBox, Xray} {
		p, _ := provider(k)
		reject := func(program string, names ...string) {
			t.Helper()
			files := []entry{{program, []byte("fixture"), 0700}}
			for _, name := range names {
				files = append(files, entry{name, []byte("fixture"), 0600})
			}
			b := makeZip(t, files...)
			z, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
			must(t, err)
			if _, i := inspectManaged(z.File, p, "1.0.0"); i.Code != UnsafeArchive {
				t.Fatalf("%s accepted unsafe files %v or returned wrong issue %q", program, names, i.Code)
			}
		}
		const dir = "sing-box-1.0.0-windows-amd64/"
		const dll = dir + "libcronet.dll"
		for _, name := range []string{"libcronet.dll", dll, "other.dll", "other.ps1", "other.vbs", "other.cmd", "xray_no_window.bat"} {
			reject(p.exe, name)
		}
		for _, name := range []string{"wintun.dll", "xray_no_window.ps1", "xray_no_window.vbs", "xray_no_window.cmd"} {
			reject(p.exe, "sub/"+name)
			reject(p.exe, strings.ToUpper(name))
			if k == SingBox {
				reject(p.exe, name)
			} else {
				reject(p.exe, name, name)
				reject(p.exe, name, strings.ToUpper(name))
			}
		}
		if k == SingBox {
			for _, name := range []string{
				"libcronet.dll", "sing-box-1.0.1-windows-amd64/libcronet.dll", dir + "sub/libcronet.dll",
				dir + "Libcronet.dll", dir + "libcronet.DLL", dir + "libcronet2.dll", dir + "wintun.dll",
				dir + "xray_no_window.ps1", dir + "xray_no_window.vbs", dir + "xray_no_window.cmd",
			} {
				reject(dir+p.exe, name)
			}
			reject(dir+p.exe, dll, dll)
			reject(dir+p.exe, dll, dir+"other.dll")
		}
	}
}

func TestManagedZipLimits(t *testing.T) {
	p, _ := provider(Xray)
	exe := entry{"xray.exe", peFixture(t, pe.IMAGE_FILE_MACHINE_AMD64), 0700}
	for _, name := range []string{"/bad", "C:/bad", "//unc/bad", "../bad", "a:b", "aux.txt", "lpt1.dat", "dir./bad", "name ", "XRAY.EXE", "data.dll", "dir\\name", "xray.exe/note", "bad.cmd"} {
		b := makeZip(t, exe, entry{name, []byte("bad"), 0600})
		z, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
		if err == nil {
			if _, i := inspectManaged(z.File, p, "1.0.0"); i.Code == "" {
				t.Fatal("unsafe ZIP accepted")
			}
		}
	}
	b := makeZip(t, exe)
	z, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	must(t, err)
	for _, size := range []uint64{maxEntry + 1, z.File[0].CompressedSize64*200 + 1} {
		z.File[0].UncompressedSize64 = size
		_, i := inspectManaged(z.File, p, "1.0.0")
		expect(t, i, TooLarge)
	}
	_, i := inspectManaged(make([]*zip.File, maxEntries+1), p, "1.0.0")
	expect(t, i, TooLarge)
	b[30] ^= 1
	if centralOK(bytes.NewReader(b), int64(len(b))) {
		t.Fatal("local name substitution")
	}
	for _, data := range [][]byte{
		makeZip(t, entry{"sub/xray.exe", exe.data, 0700}),
		makeZip(t, entry{"xray.exe", peFixture(t, pe.IMAGE_FILE_MACHINE_I386), 0700}),
		makeZip(t, exe, entry{"link", nil, os.ModeSymlink}),
	} {
		r := manager(t).Managed()
		o := serveManaged(t, r, Xray, "1.0.0", data)
		if _, i := r.Install(t.Context(), o, nil); i.Code == "" {
			t.Fatal("invalid binary accepted")
		}
	}
}
