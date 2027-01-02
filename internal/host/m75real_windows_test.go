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

// TestM75ProtectedGate exercises the shipping manual-mode supervisor in a
// fresh, admin-controlled VM directory. Do not modify the coordinator's
// adapter, release approvals or network to collect the independent evidence.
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
	const root = `C:\M75-Verify`
	exe, err := os.Executable()
	if err != nil || !strings.EqualFold(filepath.Dir(exe), root) || local.CheckProgram(exe) != nil ||
		local.CheckPrivate(root, true) != nil || guestCores(t, "") != 0 {
		t.Fatal("unexpected VM directory or active core")
	}
	files, err := os.ReadDir(root)
	if err != nil || len(files) != 2 || local.CheckPrivate(filepath.Join(root, "core.zip"), false) != nil {
		t.Fatal("fresh directory required")
	}
	ctx := t.Context()
	op := catalog.NewID()
	target := tun.Target{Operation: op, Name: render.TunName(op)}
	standalone, err := (tun.Native{}).Inspect(ctx, target, "")
	denied := tunRequirements(standalone)
	t.Logf("standalone driver=%s protected=%t code=%s", standalone.Driver, standalone.Protected, denied.Code)
	if err != nil || denied.Code != "tun_unprotected" || !standalone.Baseline.Valid() || standalone.Conflict() {
		t.Fatal("standalone gate")
	}

	// Inherit the protected ACL of this new directory. The default private
	// store normally grants write access to the unelevated user too.
	app := filepath.Join(root, "app")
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
	m, p := OpenManaged(dirs, reg, ManagedOptions{UDPAvailable: LocalUDPAvailable()})
	m6Check(t, "open", p)
	defer func() {
		if m.Close() != nil {
			t.Error("shutdown")
		}
	}()
	c := m.Snapshot().ManagedCursor
	pre, p := m.PreviewImport(ctx, c, ManagedInput{Options: importer.Options{Format: catalog.Links}, Data: managedLink("offline", "one")})
	m6Check(t, "import", p)
	m6Check(t, "commit", m.CommitImport(ctx, c, pre.ID))
	s := boundService(m)
	const version = "1.14.13"
	installProductionVM(t, s, catalog.SingBox, version)
	r := requestFor(s)
	installed := bindingData(t, s.CoreList(ctx, r, catalog.SingBox))
	if installed.Selected != "" || len(installed.Installed) != 1 ||
		installed.Installed[0].Capabilities != (CoreCapabilities{Verified: true}) {
		t.Fatal("unexpected release")
	}
	bindingData(t, s.CoreSetActive(ctx, r, catalog.SingBox, version, installed.Revision))
	program, i := reg.Active(ctx, corestore.SingBox, version)
	if i.Code != "" || program.Capabilities() != (corestore.Capabilities{Verified: true}) {
		t.Fatal("active release")
	}
	lease, i := program.Pin(ctx)
	if i.Code != "" {
		t.Fatal("pin")
	}
	defer lease.Close()
	// Inspect the exact verified manual inventory independently of the
	// production TUN approval. This adapter is read-only and local to the test.
	native := tun.Native{ManagedRoot: base, CheckCore: func(ctx context.Context, check func(string) bool) bool {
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
	if err != nil || before.Baseline != standalone.Baseline || !before.Protected || tunRequirements(before).Code != "tun_owner_unknown" {
		t.Fatalf("before protected=%t driver=%s code=%s", before.Protected, before.Driver, tunRequirements(before).Code)
	}
	v := m6Start(t, m, engine.SingBox, false)
	live := m.engine.Snapshot()
	configs, err := filepath.Glob(filepath.Join(m.runtime, "*", "config.json"))
	if err != nil || len(configs) != 1 || live.Generation == "" || live.Capabilities.TUN || guestCores(t, catalog.SingBox) != 1 {
		t.Fatal("manual generation")
	}
	_, p = m.PreviewTun(ctx, v.ManagedCursor, true)
	assertManaged(t, p, "tun_unverified")
	observed, err := native.Inspect(ctx, target, live.Generation)
	issue := tunRequirements(observed)
	t.Logf("manual=%s approved=false protected=%t driver=%s baseline=%t ownership=%t code=%s",
		v.Version, observed.Protected, observed.Driver, observed.Baseline.Valid(), observed.OwnershipReady, issue.Code)
	t.Logf("default4=%t default6=%t candidate=%t", observed.Observed.Default4, observed.Observed.Default6, observed.Observed.Candidate)
	if err != nil || issue.Code != "tun_owner_unknown" || observed.Baseline != before.Baseline ||
		observed.Present != (tun.Objects{}) || observed.Proven != (tun.Objects{}) || observed.Owner != "" || observed.CreatorGeneration != "" ||
		observed.Traffic != (tun.TrafficProof{}) || live.Generation != m.engine.Snapshot().Generation {
		t.Fatal("unexpected evidence")
	}
	m6Stop(t, m, v)
	after, err := native.Inspect(ctx, target, "")
	if err != nil || after != before || guestCores(t, "") != 0 {
		t.Fatal("manual cleanup")
	}
}
