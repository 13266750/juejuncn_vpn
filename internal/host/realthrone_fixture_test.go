//go:build windows && amd64 && (throneacceptance || throneadmin)

package host

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/13266750/juejuncn_vpn/internal/business"
	"github.com/13266750/juejuncn_vpn/internal/local"
	"github.com/13266750/juejuncn_vpn/internal/sidecar"
	"golang.org/x/sys/windows"
)

type realThroneMode int

const (
	throneOrdinary realThroneMode = iota
	throneReadOnly
	throneRestore
	throneAdmin
)

type realThroneFixture struct {
	owner      *sidecar.Supervisor
	api        *business.Session
	generation uint64
	state      string
}

// Only use an explicitly selected disposable portable copy. Register cleanup
// before starting the child so failures and skips take the same path.
func startRealThrone(t *testing.T, ctx context.Context, mode realThroneMode) *realThroneFixture {
	t.Helper()
	exe := os.Getenv("THRONE_ACCEPTANCE_EXE")
	if exe == "" {
		t.Skip("THRONE_ACCEPTANCE_EXE is unset")
	}
	admins, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		t.Fatal("cannot check process privileges")
	}
	// Check effective membership and integrity directly. The UAC elevation
	// flag alone does not identify the rights of a restricted process.
	admin, err := windows.Token(0).IsMember(admins)
	if err != nil {
		t.Fatal("cannot check effective membership")
	}
	groups, err := windows.GetCurrentProcessToken().GetTokenGroups()
	if err != nil {
		t.Fatal("cannot check process integrity")
	}
	hasIntegrity := func(level windows.WELL_KNOWN_SID_TYPE) bool {
		return slices.ContainsFunc(groups.AllGroups(), func(group windows.SIDAndAttributes) bool {
			return group.Attributes&windows.SE_GROUP_INTEGRITY != 0 && group.Sid.IsWellKnown(level)
		})
	}
	elevated := windows.GetCurrentProcessToken().IsElevated()
	if mode == throneAdmin {
		if !admin || !elevated || !hasIntegrity(windows.WinHighLabelSid) {
			t.Skip("requires an elevated high-integrity administrator in a disposable VM")
		}
		t.Log("identity: adminMember=true integrity=high elevatedFlag=true")
	} else {
		if admin || !hasIntegrity(windows.WinMediumLabelSid) {
			t.Fatal("requires an ordinary medium-integrity desktop user")
		}
		t.Logf("identity: adminMember=false integrity=medium elevatedFlag=%t", elevated)
	}
	d := sidecar.Discover(exe, "")
	if d.State != sidecar.Found || len(d.Candidates) != 1 || d.Candidates[0].Path != exe {
		t.Fatalf("Discover: %s reason=%s, expected the explicit portable executable", d.State, d.Reason)
	}
	root := t.TempDir()
	dirs := local.Dirs{UI: filepath.Join(root, "ui"), State: filepath.Join(root, "state"), Data: filepath.Join(root, "data")}
	if dirs.Ensure() != nil {
		t.Fatal("could not initialize private directories")
	}
	for _, key := range []string{"HOME", "USERPROFILE", "APPDATA", "LOCALAPPDATA", "TEMP", "TMP", "TMPDIR"} {
		t.Setenv(key, dirs.UI)
	}
	lock, err := local.Acquire(dirs.State)
	if err != nil {
		t.Fatal("could not acquire isolated instance lock")
	}
	t.Cleanup(func() {
		if lock.Close() != nil {
			t.Error("instance lock release failed")
		}
	})

	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal("could not reserve a loopback port")
	}
	addr := listener.Addr().(*net.TCPAddr)
	if listener.Close() != nil || addr.Port == sidecar.DefaultPort {
		t.Fatal("could not allocate a non-default management port")
	}
	owner := sidecar.New(sidecar.Config{
		Installation: d.Candidates[0], DataDir: dirs.Data, Port: uint16(addr.Port),
		StartupTimeout: 60 * time.Second, ShutdownTimeout: 20 * time.Second,
	})
	t.Cleanup(func() {
		stopErr := owner.Shutdown(context.Background())
		v := owner.Snapshot()
		l, err := net.Listen("tcp4", addr.String())
		if err == nil {
			l.Close()
		}
		t.Logf("Shutdown: phase=%s operation=%s alive=%t portReleased=%t", v.Phase, v.Diagnostic.Operation, v.ProcessAlive, err == nil)
		exitedDuringRestore := mode == throneRestore && t.Skipped() && v.Diagnostic.Operation == "exit"
		if stopErr != nil || v.ProcessAlive || v.Phase != sidecar.Stopped || err != nil ||
			(v.Diagnostic.Operation != "shutdown" && !exitedDuringRestore) || v.Problem.Code != sidecar.OK {
			t.Errorf("shutdown not confirmed: code=%s detail=%s", v.Problem.Code, v.Problem.Detail)
		}
	})

	err = owner.Start(ctx)
	v := owner.Snapshot()
	pre := v.Preflight
	// The Windows 1.5.0 check can identify the bundled core by path only.
	// Do not substitute the application version for missing version evidence.
	t.Logf("Discover: %s; check: exit=%d passed=%d warnings=%d failures=%d instance=%s version=%s coreVersion=%q",
		d.State, pre.Exit, pre.Passed, pre.Warnings, pre.Failures, pre.Instance, pre.Version, pre.CoreVersion)
	t.Logf("Start: phase=%s version=%s health=%d ready=%t api=%s authenticated=%t coreAlive=%t headless=%t tunKnown=%t tun=%t killSwitch=%t",
		v.Phase, v.Version, v.Health.Exit, v.Health.Ready, v.Health.API, v.APIReachable, v.CoreAlive, v.Capabilities.Headless,
		v.Capabilities.TUNKnown, v.Capabilities.TUN, v.Capabilities.KillSwitch)
	if err != nil || !v.CanOperate() || pre.Code != sidecar.OK || pre.Exit != 0 || pre.Failures != 0 || pre.Instance != "free" ||
		!sidecar.SupportedVersion(v.Version) || pre.Version != v.Version || v.CoreVersion != pre.CoreVersion ||
		!v.Health.Ready || v.Health.Exit != 0 || v.Health.API != "listening" || v.Degraded != "" {
		t.Fatalf("readiness: operation=%s code=%s detail=%s preflight=%s health=%s", v.Diagnostic.Operation, v.Problem.Code, v.Problem.Detail, pre.Code, v.Health.Code)
	}
	// Use the host's generation, freshness and write gates without starting
	// desktop or platform adapters. Only this owner holds the private lock.
	host := &Service{supervisor: owner, epoch: 1}
	generation := host.generation(v)
	api, p := business.Open(owner, v.Generation, func() bool {
		if mode == throneReadOnly {
			return false
		}
		host.mu.Lock()
		defer host.mu.Unlock()
		return host.supervisor == owner && host.canWrite(generation, host.current())
	})
	requireRealThroneOK(t, "Open", p)
	t.Cleanup(api.Close)
	node, p := api.Status(ctx)
	requireRealThroneOK(t, "Status", p)
	t.Logf("Status: state=%s running=%t profile=%t tun=%t proxy=%t restartNeeded=%t",
		node.State, node.Running, node.HasProfile, node.TUN, node.SystemProxy, node.RestartNeeded)
	if node.Running || node.HasProfile || node.TUN || node.SystemProxy {
		t.Fatal("unexpected activity in new data directory")
	}
	return &realThroneFixture{owner: owner, api: api, generation: v.Generation, state: dirs.State}
}

func requireRealThroneOK(t *testing.T, op string, p business.Issue) {
	t.Helper()
	if p.Code != sidecar.OK {
		t.Fatalf("%s: code=%s detail=%s status=%d hint=%s", op, p.Code, p.Detail, p.Status, p.LocalHint())
	}
}

func (f *realThroneFixture) addGroup(t *testing.T, ctx context.Context, name string) int {
	t.Helper()
	c, p := f.api.AddGroup(ctx, business.NewGroup{Name: name})
	requireRealThroneOK(t, "AddGroup", p)
	requireRealThroneOK(t, "AddGroup readback", c.Readback)
	if !c.Created || c.Group == nil || c.Group.ID < 0 || c.Group.Archived || c.Group.Subscription ||
		c.Current == nil || !slices.ContainsFunc(c.Current.Groups, func(g business.Group) bool {
		return g.ID == c.Group.ID && g.Name == name && !g.Archived && !g.Subscription
	}) {
		t.Fatal("missing ordinary group in independent readback")
	}
	return c.Group.ID
}
