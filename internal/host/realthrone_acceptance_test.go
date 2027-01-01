//go:build windows && amd64 && throneacceptance

package host

import (
	"context"
	"crypto/sha256"
	"io"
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

// Run only with a verified, disposable Windows portable copy. The configured
// executable must never fall back to an installation found on this computer.
func TestRealThroneAcceptance(t *testing.T) {
	runRealThrone(t, false)
}

// TestRealThroneTunReadOnly never enters the settings or archive exercises.
func TestRealThroneTunReadOnly(t *testing.T) {
	runRealThrone(t, true)
}

func runRealThrone(t *testing.T, readOnly bool) {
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
	if err != nil || admin {
		t.Fatal("requires a non-administrator")
	}
	groups, err := windows.GetCurrentProcessToken().GetTokenGroups()
	if err != nil || !slices.ContainsFunc(groups.AllGroups(), func(group windows.SIDAndAttributes) bool {
		return group.Attributes&windows.SE_GROUP_INTEGRITY != 0 && group.Sid.IsWellKnown(windows.WinMediumLabelSid)
	}) {
		t.Fatal("requires ordinary desktop integrity")
	}
	t.Logf("identity: adminMember=%t integrity=medium elevatedFlag=%t", admin, windows.GetCurrentProcessToken().IsElevated())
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
	defer func() {
		if lock.Close() != nil {
			t.Error("instance lock release failed")
		}
	}()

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
	defer func() {
		stopErr := owner.Shutdown(context.Background())
		v := owner.Snapshot()
		l, err := net.Listen("tcp4", addr.String())
		if err == nil {
			l.Close()
		}
		t.Logf("Shutdown: phase=%s operation=%s alive=%t portReleased=%t", v.Phase, v.Diagnostic.Operation, v.ProcessAlive, err == nil)
		if stopErr != nil || v.ProcessAlive || v.Phase != sidecar.Stopped || err != nil ||
			v.Diagnostic.Operation != "shutdown" || v.Problem.Code != sidecar.OK {
			t.Errorf("shutdown not confirmed: code=%s detail=%s", v.Problem.Code, v.Problem.Detail)
		}
	}()

	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()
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
		v.Version != sidecar.ThroneVersion || pre.Version != v.Version || v.CoreVersion != pre.CoreVersion ||
		!v.Health.Ready || v.Health.Exit != 0 || v.Health.API != "listening" || v.Degraded != "" {
		t.Fatalf("readiness: operation=%s code=%s detail=%s preflight=%s health=%s", v.Diagnostic.Operation, v.Problem.Code, v.Problem.Detail, pre.Code, v.Health.Code)
	}
	// Use the host's generation, freshness and write gates without starting
	// desktop or platform adapters. Only this owner holds the private lock.
	host := &Service{supervisor: owner, epoch: 1}
	generation := host.generation(v)
	api, p := business.Open(owner, v.Generation, func() bool {
		if readOnly {
			return false
		}
		host.mu.Lock()
		defer host.mu.Unlock()
		return host.supervisor == owner && host.canWrite(generation, host.current())
	})
	requireRealThroneOK(t, "Open", p)
	defer api.Close()
	node, p := api.Status(ctx)
	requireRealThroneOK(t, "Status", p)
	t.Logf("Status: state=%s running=%t profile=%t tun=%t proxy=%t restartNeeded=%t",
		node.State, node.Running, node.HasProfile, node.TUN, node.SystemProxy, node.RestartNeeded)
	if node.Running || node.HasProfile || node.TUN || node.SystemProxy {
		t.Fatal("unexpected activity in new data directory")
	}
	if readOnly {
		t.Logf("Preflight: tunPrivilegeWarning=%t killSwitchPrivilegeWarning=%t",
			pre.TUNPrivilegeWarning, pre.KillSwitchPrivilegeWarning)
		for _, delay := range []time.Duration{0, 3 * time.Second} {
			if delay != 0 {
				time.Sleep(delay)
				if owner.Refresh(ctx) != nil {
					t.Fatal("could not refresh authenticated status")
				}
			}
			st, p := api.TunStatus(ctx)
			requireRealThroneOK(t, "TunStatus", p)
			got := tunView(st)
			t.Logf("TunStatus after %s: capability=%s conflict=%t active=%t enableIssue=%s protection=%s capable=%t tunWarning=%t protectionWarning=%t",
				delay, got.Capability, got.Conflict, got.Active, got.EnableIssue.Code, got.Node.KillSwitch, got.KillSwitchCapable,
				got.TUNPrivilegeWarning, got.KillSwitchPrivilegeWarning)
			if owner.Snapshot().Generation != v.Generation || !got.Headless || !got.Core || got.Active || got.Node.TUN ||
				got.Node.Running || got.Node.SystemProxy || got.TUNPrivilegeWarning != pre.TUNPrivilegeWarning ||
				got.KillSwitchPrivilegeWarning != pre.KillSwitchPrivilegeWarning {
				t.Fatal("unexpected runtime state or preflight warning mismatch")
			}
		}
		return
	}

	t.Run("Groups", func(t *testing.T) {
		items, p := api.Groups(ctx)
		requireRealThroneOK(t, "Groups", p)
		t.Logf("groups=%d", len(items))
	})
	profiles, p := api.Profiles(ctx, business.Filter{})
	requireRealThroneOK(t, "Profiles", p)
	t.Logf("profiles=%d", len(profiles))
	if len(profiles) != 0 {
		t.Fatal("unexpected profiles in new data directory")
	}
	t.Run("Routes", func(t *testing.T) {
		items, p := api.Routes(ctx)
		requireRealThroneOK(t, "Routes", p)
		t.Logf("routes=%d", len(items))
	})
	t.Run("GeoAssets", func(t *testing.T) {
		items, p := api.GeoAssets(ctx)
		requireRealThroneOK(t, "GeoAssets", p)
		present := 0
		for _, item := range items {
			if item.Present {
				present++
			}
		}
		t.Logf("assets=%d present=%d", len(items), present)
	})
	t.Run("TunStatus", func(t *testing.T) {
		st, p := api.TunStatus(ctx)
		requireRealThroneOK(t, "TunStatus", p)
		t.Logf("capability=%s conflict=%t active=%t enableIssue=%s", st.Capability, st.Conflict, st.Active, st.EnableIssue.Code)
		if st.Active || !st.Headless || !st.Core || !slices.Contains([]string{"unknown", "available", "unavailable"}, st.Capability) {
			t.Error("unexpected tunnel state")
		}
	})
	t.Run("Settings", func(t *testing.T) {
		realThroneSettings(t, ctx, api)
	})
	t.Run("BackupAndInspect", func(t *testing.T) {
		realThroneArchive(t, ctx, api, owner, v.Generation, dirs.State)
	})
}

func requireRealThroneOK(t *testing.T, op string, p business.Issue) {
	t.Helper()
	if p.Code != sidecar.OK {
		t.Fatalf("%s: code=%s detail=%s status=%d hint=%s", op, p.Code, p.Detail, p.Status, p.LocalHint())
	}
}

func realThroneSettings(t *testing.T, ctx context.Context, api *business.Session) {
	const key = business.SettingTestConcurrency
	settings, p := api.Settings(ctx)
	requireRealThroneOK(t, "Settings", p)
	var concurrency business.Setting
	for _, f := range settings {
		t.Logf("key=%s kind=%s effect=%s editable=%t valid=%t", f.Key, f.Kind, f.Effect, f.Editable, f.Valid)
		if f.Key == "" || f.Kind == "" || f.Effect == "" {
			t.Error("missing setting metadata")
		}
		if f.Key == key {
			concurrency = f
		}
	}
	t.Logf("settings=%d", len(settings))
	if len(settings) == 0 {
		t.Fatal("no settings returned")
	}
	if !concurrency.Editable || !concurrency.Valid || concurrency.Number == nil {
		t.Skip("test_concurrency unavailable or not editable")
	}
	original, next := *concurrency.Number, 4
	if original == next {
		next = 8
	}
	if next < concurrency.Min || next > concurrency.Max {
		t.Fatal("test value outside supported range")
	}
	set := func(value int, op string) {
		change, p := api.SetSettings(ctx, map[string]any{key: value})
		if p.Code != sidecar.OK || change.Readback.Code != sidecar.OK || !slices.Equal(change.Changed, []string{key}) {
			t.Errorf("%s: code=%s detail=%s status=%d readback=%s changed=%d", op, p.Code, p.Detail, p.Status, change.Readback.Code, len(change.Changed))
		}
		current, p := api.Settings(ctx)
		requireRealThroneOK(t, "Settings readback", p)
		for _, f := range current {
			if f.Key == key && f.Valid && f.Number != nil && *f.Number == value {
				t.Logf("%s: changed=%d readback matched", op, len(change.Changed))
				return
			}
		}
		t.Fatalf("%s: readback mismatch", op)
	}
	defer set(original, "restore test_concurrency")
	set(next, "change test_concurrency")
}

func realThroneArchive(t *testing.T, ctx context.Context, api *business.Session, owner *sidecar.Supervisor, generation uint64, state string) {
	want := []string{"profiles", "routes"}
	parts := business.BackupParts()
	t.Logf("BackupParts: count=%d", len(parts))
	for _, id := range want {
		if !slices.ContainsFunc(parts, func(part business.BackupPart) bool { return part.ID == id }) {
			t.Fatal("requested backup part missing from catalogue")
		}
	}
	path := filepath.Join(state, "acceptance.thrbackup")
	tmp, err := local.NewArchiveTemp(path)
	if err != nil {
		t.Fatal("cannot create private backup destination")
	}
	defer func() {
		if tmp.Discard() != nil {
			t.Error("temporary output cleanup failed")
		}
	}()
	b, p := api.CreateBackup(ctx, tmp, want)
	t.Logf("CreateBackup: verified=%t bytes=%d parts=%v cleanupOK=%t", b.Verified, b.SizeBytes, b.Parts, b.Cleanup.Code == sidecar.OK)
	requireRealThroneOK(t, "CreateBackup", p)
	if !b.Verified || !slices.Equal(b.Parts, want) || b.SizeBytes < 1 || b.SizeBytes > business.MaxRestoreBytes {
		t.Fatal("unexpected backup result")
	}
	if b.Cleanup.Code != sidecar.OK {
		t.Errorf("upstream cleanup unconfirmed: %s", b.Cleanup.Code)
	}
	if tmp.Seal(b.SizeBytes) != nil || tmp.Commit() != nil {
		t.Fatal("could not publish verified backup")
	}
	defer func() {
		if os.Remove(path) != nil {
			t.Error("local archive cleanup failed")
		}
	}()
	inspectRealThroneBackup(t, ctx, api, owner, generation, path, b)
}

func inspectRealThroneBackup(t *testing.T, ctx context.Context, api *business.Session, owner *sidecar.Supervisor, generation uint64, path string, b business.BackupResult) {
	file, err := local.OpenArchive(path)
	if err != nil {
		t.Fatal("cannot open private archive")
	}
	defer file.Close()
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(file, b.SizeBytes+1))
	if err != nil || n != b.SizeBytes {
		t.Fatal("unexpected archive length")
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		t.Fatal("archive rewind failed")
	}
	var sum [sha256.Size]byte
	copy(sum[:], h.Sum(nil))
	check, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	view, issue := api.InspectRestore(check, file, n, sum)
	id := view.RestoreID
	t.Logf("InspectRestore: state=%s code=%s received=%d total=%d", view.State, issue.Code, view.ReceivedBytes, view.SizeBytes)
	if id != "" {
		defer func() {
			out, p := api.CancelRestore(ctx, id)
			t.Logf("CancelRestore: discarded=%t code=%s detail=%s status=%d readback=%s", out.Discarded, p.Code, p.Detail, p.Status, out.Readback.Code)
			if p.Code != sidecar.OK || out.Readback.Code != sidecar.OK || !out.Discarded || out.RestoreID != id {
				t.Error("upload disposal not confirmed")
			}
		}()
	}
	if issue.Code != business.Pending {
		requireRealThroneOK(t, "InspectRestore", issue)
	}
	if id == "" || view.SizeBytes != n || view.ReceivedBytes != n ||
		(issue.Code == sidecar.OK && (view.State != "complete" || view.Archive == nil)) {
		t.Fatal("missing upload reference or incomplete progress")
	}
	for polls := 1; ; polls++ {
		if issue.Code == business.Pending {
			if view.State != "inspecting" || view.RestoreID != id || view.SizeBytes != n || view.ReceivedBytes != n || view.Archive != nil {
				t.Fatal("inconsistent pending inspection")
			}
			select {
			case <-check.Done():
				t.Fatal("inspection timed out")
			case <-time.After(500 * time.Millisecond):
			}
		}
		if time.Since(owner.Snapshot().UpdatedAt) >= 15*time.Second {
			if owner.RefreshLease(check, generation) != nil {
				t.Fatal("inspection lease refresh failed")
			}
		}
		view, issue = api.RestoreStatus(check, id)
		if issue.Code == business.Pending {
			continue
		}
		requireRealThroneOK(t, "RestoreStatus", issue)
		requireRealThroneOK(t, "RestoreStatus readback", view.Readback)
		t.Logf("RestoreStatus: reads=%d state=%s received=%d total=%d", polls, view.State, view.ReceivedBytes, view.SizeBytes)
		break
	}
	progress, p := api.RestoreProgress()
	requireRealThroneOK(t, "RestoreProgress", p)
	if view.State != "complete" || view.RestoreID != id || view.SizeBytes != n || view.ReceivedBytes != n ||
		progress != view.RestoreProgress || view.Archive == nil {
		t.Fatal("invalid inspection or inconsistent progress")
	}
	a := view.Archive
	t.Logf("archive: platform=%s createdAt=%s parts=%v", a.Platform, a.CreatedAt, a.Parts)
	if a.Platform != "winnt" || !slices.Equal(a.Parts, b.Parts) {
		t.Error("archive metadata mismatch")
	}
}
