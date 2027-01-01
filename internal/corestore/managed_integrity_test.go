package corestore

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestRewrittenManifestCannotBlessChanges(t *testing.T) {
	r := manager(t).Managed()
	v := "1.2.3"
	o := serveManaged(t, r, Xray, v, managedZip(t, Xray, v))
	_, i := r.Install(t.Context(), o, nil)
	expect(t, i, "")
	_, i = r.SetActive(t.Context(), Xray, v, 1, gateOK())
	expect(t, i, "")
	root, i := r.open(Xray, false)
	expect(t, i, "")
	defer root.Close()
	m, i := loadManifest(root, Xray)
	expect(t, i, "")
	must(t, root.WriteFile(filepath.Join(v, "geoip.dat"), []byte("updated"), 0600))
	rec := &m.Records[0]
	rec.Files, i = inventory(t.Context(), root, v, rec.Program, nil)
	expect(t, i, "")
	data, err := json.Marshal(m)
	must(t, err)
	must(t, root.WriteFile(stateFile, data, 0600))
	_, i = r.Active(t.Context(), Xray, v)
	expect(t, i, InvalidInstall)
	rec.Program = "../sing-box/sing-box.exe"
	data, err = json.Marshal(m)
	must(t, err)
	must(t, root.WriteFile(stateFile, data, 0600))
	_, i = r.Installed(t.Context(), Xray)
	expect(t, i, InvalidState)
}

func TestUnknownNamespaceAndStagePreserved(t *testing.T) {
	r := manager(t).Managed()
	root, i := r.open(Xray, true)
	expect(t, i, "")
	defer root.Close()
	must(t, root.WriteFile("foreign", nil, 0600))
	expect(t, r.Recover(t.Context()), Conflict)
	if _, err := root.Lstat("foreign"); err != nil {
		t.Fatal("foreign item removed")
	}
	must(t, root.Remove("foreign"))
	o := serveManaged(t, r, Xray, "2.0.0", managedZip(t, Xray, "2.0.0"))
	var marker string
	_, i = r.Install(t.Context(), o, func(p Progress) {
		if p.Phase != Installing {
			return
		}
		jobs, i := entries(root, staging)
		expect(t, i, "")
		if len(jobs) != 1 {
			t.Fatal("missing staging")
		}
		marker = filepath.Join(staging, jobs[0].Name(), "foreign")
		must(t, root.WriteFile(marker, nil, 0600))
	})
	expect(t, i, RecoveryRequired)
	expect(t, r.Recover(t.Context()), RecoveryRequired)
	if _, err := root.Lstat(marker); err != nil {
		t.Fatal("foreign stage removed")
	}
	if _, err := root.Lstat(stateFile); !os.IsNotExist(err) {
		t.Fatal("unexpected commit")
	}
}

func TestPostCommitCleanupIsConservative(t *testing.T) {
	r := manager(t).Managed()
	root, i := r.open(SingBox, true)
	expect(t, i, "")
	defer root.Close()
	s, i := newStage(root)
	expect(t, i, "")
	must(t, root.WriteFile(s.journal(), nil, 0600))
	other := filepath.Join(s.dir, "other")
	must(t, root.WriteFile(other, nil, 0600))
	expect(t, s.cleanCommitted(), CleanupFailed)
	if _, err := root.Lstat(other); err != nil {
		t.Fatal("unexpected deletion")
	}
}

func TestSelectionRechecksGateAndLinks(t *testing.T) {
	r := manager(t).Managed()
	o := serveManaged(t, r, Xray, "2.0.0", managedZip(t, Xray, "2.0.0"))
	_, i := r.Install(t.Context(), o, nil)
	expect(t, i, "")
	g := gateOK()
	seen := 0
	g.Ready = func() bool { seen++; return seen < 3 }
	_, i = r.SetActive(t.Context(), Xray, o.Version, 1, g)
	expect(t, i, SelectionBlocked)
	snap, i := r.Installed(t.Context(), Xray)
	expect(t, i, "")
	if snap.Selected != "" || snap.Revision != 1 {
		t.Fatal("blocked selection changed state")
	}
	name := filepath.Join(r.manager.dir, string(Xray), o.Version, "xray.exe")
	if err := os.Link(name, filepath.Join(r.manager.dir, "test-alias")); err != nil {
		t.Skip("volume does not support hard links")
	}
	if _, i = r.SetActive(t.Context(), Xray, o.Version, 1, gateOK()); i.Code == "" {
		t.Fatal("hard link accepted")
	}
}

func TestNoUnapprovedWrites(t *testing.T) {
	r := manager(t).Managed()
	expect(t, r.Recover(t.Context()), "")
	p, _ := provider(SingBox)
	data := managedZip(t, SingBox, "2.0.0")
	o, i := r.offer(p, remote(SingBox, "2.0.0", data))
	expect(t, i, "")
	_, i = r.Install(t.Context(), o, nil)
	expect(t, i, Unverified)
	if _, err := os.Stat(r.manager.dir); !os.IsNotExist(err) {
		t.Fatal("unapproved write")
	}
}
