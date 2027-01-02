//go:build windows && amd64 && m1real && m6real

package host

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/13266750/juejuncn_vpn/internal/catalog"
	"github.com/13266750/juejuncn_vpn/internal/corestore"
	"github.com/13266750/juejuncn_vpn/internal/engine"
	"github.com/13266750/juejuncn_vpn/internal/importer"
	"github.com/13266750/juejuncn_vpn/internal/local"
	"github.com/13266750/juejuncn_vpn/internal/platform/tun"
	"github.com/13266750/juejuncn_vpn/internal/render"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// TestM75ProtectedGate keeps the manual probe as the default. The M76 phases
// opt in to real network changes in a separate protected VMware fixture.
func TestM75ProtectedGate(t *testing.T) {
	if os.Getenv("M75_REAL") != "protected-vm" {
		t.Skip("isolated VM only")
	}
	key, err := registry.OpenKey(registry.LOCAL_MACHINE, `HARDWARE\DESCRIPTION\System\BIOS`, registry.QUERY_VALUE)
	if err != nil {
		t.Fatal("VM check")
	}
	defer key.Close()
	model, _, err := key.GetStringValue("SystemProductName")
	if err != nil || !strings.Contains(model, "VMware") || !windows.GetCurrentProcessToken().IsElevated() {
		t.Fatal("elevated VMware session required")
	}
	root := `C:\M75-Verify`
	phase := os.Getenv("M76_PHASE")
	switch phase {
	case "":
	case "enable", "repeat", "crash", "recover":
		root = `C:\M76-Verify`
	default:
		t.Fatal("unknown VM phase")
	}
	exe, err := os.Executable()
	if err != nil || !strings.EqualFold(filepath.Dir(exe), root) || local.CheckProgram(exe) != nil ||
		local.CheckPrivate(root, true) != nil || guestCores(t, "") != 0 {
		t.Fatal("unexpected VM directory or active core")
	}
	files, err := os.ReadDir(root)
	if err != nil || (phase == "" || phase == "enable") && len(files) != 2 || local.CheckPrivate(filepath.Join(root, "core.zip"), false) != nil {
		t.Fatal("fresh directory required")
	}
	ctx := t.Context()
	op := catalog.NewID()
	target := tun.Target{Operation: op, Name: render.TunName(op)}
	standalone, err := (tun.Native{}).Inspect(ctx, target, "")
	denied := tunRequirements(standalone)
	t.Logf("standalone driver=%s protected=%t code=%s", standalone.Driver, standalone.Protected, denied.Code)
	if err != nil || (denied.Code != "tun_unprotected" && !(phase == "recover" && standalone.Driver == tun.DriverInactive && denied.Code == "tun_driver_missing")) || !standalone.Baseline.Valid() || standalone.Conflict() {
		t.Fatal("standalone gate")
	}

	// Inherit the protected ACL of this new directory. The default private
	// store normally grants write access to the unelevated user too.
	app := filepath.Join(root, "managed76")
	dirs := local.Dirs{State: filepath.Join(app, "state"), Data: filepath.Join(app, "managed")}
	base := filepath.Join(dirs.Data, "v1")
	for _, dir := range []string{filepath.Join(root, "cores"), dirs.State, filepath.Join(base, "transactions"),
		filepath.Join(base, "catalog"), filepath.Join(base, "runtime")} {
		if os.MkdirAll(dir, 0700) != nil || local.CheckPrivate(dir, true) != nil {
			t.Fatal("private fixture")
		}
	}

	manager, problem := corestore.NewForExecutable()
	if problem.Code != "" {
		t.Fatal(problem.Code)
	}
	reg := manager.M75Registry()
	if phase == "recover" {
		r, fi, e := readManagedRecord[tunRecord](dirs.State, tunJournal)
		post, _ := (tun.Native{}).Inspect(ctx, r.target(), "")
		t.Logf("M76 after crash uplink=%t dns=%t candidate=%t conflict=%t up=%t", r.Baseline.Uplink == post.Baseline.Uplink, r.Baseline.DNS == post.Baseline.DNS, post.Observed.Candidate, post.Conflict(), post.Observed.Up)
		if e != nil || fi == nil || !r.Owned.Complete() || r.Identity == "" {
			t.Fatalf("crash read=%t file=%t owned=%t config=%t uplink=%t routes=%t dns=%t", e == nil, fi != nil, r.Owned.Complete(), r.Identity != "", r.Baseline.Uplink == standalone.Baseline.Uplink, r.Baseline.Routes == standalone.Baseline.Routes, r.Baseline.DNS == standalone.Baseline.DNS)
		}
		t.Logf("M76 residual present=%t/%t/%t/%t same=%t/%t/%t/%t", post.Present.Interface != 0, post.Present.IPv4 != 0, post.Present.IPv6 != 0, post.Present.DNS != 0, post.Present.Interface == r.Owned.Interface, post.Present.IPv4 == r.Owned.IPv4, post.Present.IPv6 == r.Owned.IPv6, post.Present.DNS == r.Owned.DNS)
	}
	m, p := OpenManaged(dirs, reg, ManagedOptions{UDPAvailable: LocalUDPAvailable()})
	m6Check(t, "open", p)
	defer func() {
		if m.Close() != nil {
			t.Error("shutdown")
		}
	}()
	if phase == "recover" {
		if !m.engine.Idle() || m.Snapshot().Recovery.Code != "" || m.Snapshot().TunWarning.Code != "" {
			t.Fatal("startup", m.Snapshot().Recovery.Code, m.Snapshot().TunWarning.Code)
		}
		if _, err := os.Stat(filepath.Join(dirs.State, tunJournal)); !os.IsNotExist(err) {
			t.Fatal("residual journal")
		}
		t.Log("M76 startup clean")
		return
	}
	const version = "1.14.13"
	if phase == "" || phase == "enable" {
		c := m.Snapshot().ManagedCursor
		pre, p := m.PreviewImport(ctx, c, ManagedInput{Options: importer.Options{Format: catalog.Links}, Data: managedLink("offline", "one")})
		m6Check(t, "import", p)
		m6Check(t, "commit", m.CommitImport(ctx, c, pre.ID))
		{
			s := boundService(m)
			installProductionVM(t, s, catalog.SingBox, version)
			r := requestFor(s)
			installed := bindingData(t, s.CoreList(ctx, r, catalog.SingBox))
			if installed.Selected != "" || len(installed.Installed) != 1 ||
				installed.Installed[0].Capabilities != (CoreCapabilities{Verified: true, TUN: true}) {
				t.Fatal("unexpected release")
			}
			bindingData(t, s.CoreSetActive(ctx, r, catalog.SingBox, version, installed.Revision))
		}
	}
	program, i := reg.Active(ctx, corestore.SingBox, version)
	if i.Code != "" || program.Capabilities() != (corestore.Capabilities{Verified: true, TUN: true}) {
		t.Fatal("active release")
	}
	lease, i := program.Pin(ctx)
	if i.Code != "" {
		t.Fatal("pin")
	}
	defer lease.Close()
	// Inspect the exact verified manual inventory independently of the
	// production TUN approval. This adapter is read-only and local to the test.
	native := tun.Native{ManagedRoot: base, StateRoot: dirs.State, CheckCore: func(ctx context.Context, check func(string) bool) bool {
		var core, dll bool
		return lease.CheckFiles(func(path string) bool {
			switch strings.ToLower(filepath.Base(path)) {
			case "sing-box.exe":
				core = true
			case "libcronet.dll":
				dll = true
			}
			return check(path)
		}) && core && dll
	}}
	before, err := native.Inspect(ctx, target, "")
	if err != nil || before.Baseline != standalone.Baseline || !before.Protected || tunRequirements(before).Code != "" {
		t.Fatalf("before protected=%t driver=%s code=%s", before.Protected, before.Driver, tunRequirements(before).Code)
	}
	v := m6Start(t, m, engine.SingBox, false)
	live := m.engine.Snapshot()
	configs, err := filepath.Glob(filepath.Join(m.runtime, "*", "config.json"))
	if err != nil || len(configs) != 1 || live.Generation == "" || !live.Capabilities.TUN || guestCores(t, catalog.SingBox) != 1 {
		t.Fatal("manual generation")
	}
	if phase != "" {
		m.platform.tun = &m76Readback{m.platform.tun.(*tun.Native), t, before.Baseline}
		preview, p := m.PreviewTun(ctx, v.ManagedCursor, true)
		m6Check(t, "TUN preview", p)
		m6Check(t, "TUN enable", m.SetTun(ctx, v.ManagedCursor, preview.ID))
		on := m.Snapshot()
		if on.Mode != render.TUN || guestCores(t, catalog.SingBox) != 1 {
			t.Fatal("TUN mode")
		}
		r, fi, e := readManagedRecord[tunRecord](dirs.State, tunJournal)
		if e != nil || fi == nil || !r.Owned.Complete() || r.Baseline != before.Baseline {
			t.Fatal("TUN journal")
		}
		t.Log("M76 enabled, four identities durable")
		if phase == "crash" {
			if windows.TerminateProcess(windows.CurrentProcess(), 76) != nil {
				t.Fatal("terminate")
			}
			return
		}
		off, p := m.PreviewTun(ctx, on.ManagedCursor, false)
		m6Check(t, "TUN disable preview", p)
		m6Check(t, "TUN disable", m.SetTun(ctx, on.ManagedCursor, off.ID))
		v = m.Snapshot()
		if v.Mode != render.Manual {
			t.Fatal("manual rollback")
		}
		if _, err := os.Stat(filepath.Join(dirs.State, tunJournal)); !os.IsNotExist(err) {
			t.Fatal("residual journal")
		}
		t.Log("M76 manual restored")
	} else {
		_, p = m.PreviewTun(ctx, v.ManagedCursor, true)
		assertManaged(t, p, "")
		observed, err := native.Inspect(ctx, target, live.Generation)
		issue := tunRequirements(observed)
		t.Logf("manual=%s approved=true protected=%t driver=%s baseline=%t ownership=%t code=%s",
			v.Version, observed.Protected, observed.Driver, observed.Baseline.Valid(), observed.OwnershipReady, issue.Code)
		t.Logf("default4=%t default6=%t candidate=%t", observed.Observed.Default4, observed.Observed.Default6, observed.Observed.Candidate)
		if err != nil || issue.Code != "tun_owner_unknown" || observed.Baseline != before.Baseline ||
			observed.Present != (tun.Objects{}) || observed.Proven != (tun.Objects{}) || observed.Owner != "" || observed.CreatorGeneration != "" ||
			observed.Traffic != (tun.TrafficProof{}) || live.Generation != m.engine.Snapshot().Generation {
			t.Fatal("unexpected evidence")
		}
	}
	m6Stop(t, m, v)
	after, err := native.Inspect(ctx, target, "")
	if after.Driver == tun.DriverInactive && phase != "" {
		before.Driver = tun.DriverInactive
	}
	if err != nil || after != before || guestCores(t, "") != 0 {
		t.Fatal("manual cleanup")
	}
}

type m76Readback struct {
	*tun.Native
	t    *testing.T
	base tun.Baseline
}

func (a *m76Readback) Inspect(ctx context.Context, target tun.Target, generation string) (tun.Snapshot, error) {
	s, err := a.Native.Inspect(ctx, target, generation)
	if generation != "" || target.Recorded.Complete() || s.Observed.Candidate || !s.OwnershipReady {
		a.t.Logf("M76 gen=%t baseline=%t/%t/%t protected=%t conflict=%t candidate=%t up=%t observed=%t/%t/%t selected=%t/%t objects=%t/%t/%t/%t proven=%t traffic=%t/%t", generation != "", s.Baseline.Uplink == a.base.Uplink, s.Baseline.Routes == a.base.Routes, s.Baseline.DNS == a.base.DNS, s.Protected, s.Conflict(), s.Observed.Candidate, s.Observed.Up, s.Observed.Route4, s.Observed.Route6, s.Observed.DNS, s.Observed.Chosen4, s.Observed.Chosen6, s.Present.Interface != 0, s.Present.IPv4 != 0, s.Present.IPv6 != 0, s.Present.DNS != 0, s.Proven.Complete(), s.Traffic.IPv4, s.Traffic.IPv6)
	}
	return s, err
}
func (a *m76Readback) RemoveOwned(ctx context.Context, target tun.Target, s tun.Snapshot) error {
	err := a.Native.RemoveOwned(ctx, target, s)
	a.t.Logf("M76 device removal=%t", err == nil)
	return err
}
