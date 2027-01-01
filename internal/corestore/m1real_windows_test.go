//go:build windows && amd64 && m1real

package corestore_test

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/13266750/juejuncn_vpn/internal/corestore"
	"github.com/13266750/juejuncn_vpn/internal/engine"
	"github.com/13266750/juejuncn_vpn/internal/local"
)

func vmOK(t *testing.T, step string, i corestore.Issue) {
	t.Helper()
	if i.Code != "" {
		t.Fatalf("stage=%s code=%s", step, i.Code)
	}
}

func TestM1RealStore(t *testing.T) {
	if os.Getenv("M1_REAL_ROOT") == "" {
		t.Skip("M1_REAL_ROOT unset")
	}
	vm, i := corestore.OpenM1VM()
	vmOK(t, "isolated_root", i)
	vm.ConfigureTestAssets(t)
	vmOK(t, "recover", vm.Recover(t.Context()))
	for _, k := range []corestore.Kind{corestore.SingBox, corestore.Xray} {
		t.Run(string(k), func(t *testing.T) { acceptStore(t, vm, k) })
	}
}

func acceptStore(t *testing.T, vm *corestore.M1VM, k corestore.Kind) {
	ctx := t.Context()
	list, i := vm.Candidates(ctx, k)
	vmOK(t, "releases", i)
	t.Logf("stage=releases stable=%d truncated=%t", len(list.Items), list.Truncated)
	var chosen []string
	supervisor := engine.New(vm.Registry, engine.Hooks{})
	gate := corestore.SelectionGate{Ready: supervisor.Idle, InspectVersion: supervisor.InspectVersion}
	attempts := 0
	for _, o := range list.Items {
		if len(chosen) == 2 || attempts >= 6 {
			break
		}
		if o.Blocked.Code != corestore.Unverified {
			t.Logf("stage=metadata version=%s blocked=%s", o.Version, o.Blocked.Code)
			continue
		}
		attempts++
		var phases []corestore.Phase
		var transferred int64
		start := time.Now()
		var downloaded time.Duration
		result, i := vm.Install(ctx, o, func(p corestore.Progress) {
			if p.DoneBytes < transferred || p.DoneBytes > o.Size || p.TotalBytes != o.Size {
				t.Error("stage=progress invalid byte count")
			}
			transferred = p.DoneBytes
			if len(phases) == 0 || phases[len(phases)-1] != p.Phase {
				phases = append(phases, p.Phase)
			}
			if p.Phase == corestore.Verifying {
				downloaded = time.Since(start)
			}
		})
		t.Logf("stage=install version=%s asset=%s bytes=%d transferred=%d download=%s total=%s phases=%v code=%s", o.Version, o.AssetName, o.Size, transferred, downloaded, time.Since(start), phases, i.Code)
		switch i.Code {
		case corestore.WrongBinary, corestore.UnsafeArchive, corestore.InvalidArchive, corestore.NoAsset, corestore.NoDigest, corestore.TooLarge:
			continue
		}
		vmOK(t, "install", i)
		vmOK(t, "install_cleanup", result.Warning)
		if transferred != o.Size || !(slices.Equal(phases, []corestore.Phase{corestore.Downloading, corestore.Verifying, corestore.Extracting, corestore.Installing, corestore.Done}) || slices.Equal(phases, []corestore.Phase{corestore.Done})) {
			t.Fatal("stage=progress incomplete")
		}
		again, i := vm.Install(ctx, o, func(p corestore.Progress) {
			if p.Phase != corestore.Done {
				t.Error("stage=idempotent downloaded again")
			}
		})
		vmOK(t, "idempotent", i)
		vmOK(t, "idempotent_cleanup", again.Warning)
		if result.Revision != again.Revision {
			t.Fatal("stage=idempotent revision changed")
		}
		selectAndPin(t, ctx, vm, o, gate, result.Revision)
		chosen = append(chosen, o.Version)
	}
	if len(chosen) != 2 {
		t.Fatalf("stage=two_stable_versions accepted=%d attempts=%d", len(chosen), attempts)
	}
	snapshot, i := vm.Installed(ctx, k)
	vmOK(t, "inventory", i)
	if snapshot.Selected != chosen[1] {
		t.Fatal("stage=second_selection")
	}
	deny := gate
	deny.InspectVersion = func(context.Context, corestore.Program) corestore.Issue {
		return corestore.Issue{Code: corestore.InspectionFailed}
	}
	_, i = vm.SetActive(ctx, k, chosen[0], snapshot.Revision, deny)
	if i.Code != corestore.InspectionFailed {
		t.Fatal("stage=negative_selection wrong rejection")
	}
	current, i := vm.Installed(ctx, k)
	vmOK(t, "selection_readback", i)
	if current.Selected != chosen[1] || current.Revision != snapshot.Revision {
		t.Fatal("stage=selection_rollback lost previous selection")
	}
	back, i := vm.SetActive(ctx, k, chosen[0], current.Revision, gate)
	vmOK(t, "switch_back", i)
	vmOK(t, "switch_cleanup", back.Warning)
	_, i = vm.Active(ctx, k, chosen[0])
	vmOK(t, "switch_readback", i)
	vmOK(t, "seal_official_pair", vm.SealPair(k, chosen))
	assertTree(t, vm, k)
	t.Logf("stage=complete first=%s second=%s rollback=true pinned=true", chosen[0], chosen[1])
}

func selectAndPin(t *testing.T, ctx context.Context, vm *corestore.M1VM, o corestore.Offer, gate corestore.SelectionGate, revision uint64) {
	t.Helper()
	start := time.Now()
	selected, i := vm.SetActive(ctx, o.Kind, o.Version, revision, gate)
	vmOK(t, "version_and_selection", i)
	vmOK(t, "selection_cleanup", selected.Warning)
	t.Logf("stage=selection version=%s exit=0 elapsed=%s", o.Version, time.Since(start))
	p, i := vm.Active(ctx, o.Kind, o.Version)
	vmOK(t, "active", i)
	lease, i := p.Pin(ctx)
	vmOK(t, "pin", i)
	defer lease.Close()
	base := filepath.Join(vm.Root, "cores", string(o.Kind))
	rel, err := filepath.Rel(filepath.Join(base, o.Version), lease.Path())
	if err != nil || !filepath.IsLocal(rel) || filepath.Base(rel) != string(o.Kind)+".exe" || !lease.Recheck(ctx) {
		t.Fatal("stage=program_identity")
	}
	file, err := os.Stat(filepath.Join(base, "downloads", o.Version, o.AssetName))
	if err != nil || !file.Mode().IsRegular() || file.Size() != o.Size {
		t.Fatal("stage=retained_archive")
	}
}

func assertTree(t *testing.T, vm *corestore.M1VM, k corestore.Kind) {
	t.Helper()
	base := filepath.Join(vm.Root, "cores", string(k))
	if local.CheckPrivate(filepath.Join(base, "state.json"), false) != nil {
		t.Fatal("stage=registry_path")
	}
	residue, err := os.ReadDir(filepath.Join(base, ".staging"))
	if err != nil || len(residue) != 0 {
		t.Fatal("stage=staging_residue")
	}
	err = filepath.WalkDir(vm.Root, func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if name == vm.Root {
			return nil
		}
		rel, err := filepath.Rel(vm.Root, name)
		if err != nil || !filepath.IsLocal(rel) || local.CheckPrivate(name, d.IsDir()) != nil {
			return fs.ErrInvalid
		}
		parts := strings.Split(filepath.ToSlash(rel), "/")
		if parts[0] != "vm-evidence" && (parts[0] != "cores" || len(parts) > 1 && parts[1] != "sing-box" && parts[1] != "xray") {
			return fs.ErrInvalid
		}
		return nil
	})
	if err != nil {
		t.Fatal("stage=isolated_tree unexpected file or access")
	}
}
