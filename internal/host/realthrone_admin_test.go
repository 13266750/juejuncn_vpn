//go:build windows && amd64 && throneadmin

package host

import (
	"context"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/13266750/juejuncn_vpn/internal/business"
	"github.com/13266750/juejuncn_vpn/internal/sidecar"
	throne "github.com/throneproj/Throne-api"
)

// This changes VM networking. Run alone, with console access and a snapshot.
func TestRealThroneTunRuntime(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Minute)
	defer cancel()
	f := startRealThrone(t, ctx, throneAdmin)
	before, known := throneTunAdapter()
	t.Logf("adapter baseline: known=%t up=%t", known, before)
	if before {
		t.Skip("existing active tunnel adapter; keep VM networking untouched")
	}
	addr := startThroneSOCKS(t, ctx)
	group := f.addGroup(t, ctx, "Local SOCKS")
	id := importThroneSOCKS(t, ctx, f, group, addr)

	// Keep the listener alive through both cleanup operations. Each receives
	// a fresh budget, even on SkipNow, Fatal or expiration of the test context.
	defer disconnectThroneProfile(t, f)
	refreshThroneLease(t, ctx, f)
	node, p := f.api.Connect(ctx, id, false)
	t.Logf("Connect: state=%s running=%t profileMatch=%t code=%s", node.State, node.Running, node.ProfileID == id, p.Code)
	switch p.Code {
	case sidecar.OK, business.Pending, business.Unconfirmed:
	case throne.CodeBadRequest, throne.CodeBuildFailed, throne.CodeStartFailed, throne.CodeGeoAssetsMissing:
		t.Skipf("local SOCKS profile could not start: code=%s", p.Code)
	default:
		requireRealThroneOK(t, "Connect", p)
	}
	waitThroneProfile(t, ctx, f, id)
	st, p := f.api.TunStatus(ctx)
	requireRealThroneOK(t, "TunStatus before enable", p)
	t.Logf("TunStatus: capability=%s conflict=%t enableIssue=%s active=%t nodeTun=%t",
		st.Capability, st.Conflict, st.EnableIssue.Code, st.Active, st.Node.TUN)
	if st.Capability != "available" || st.Conflict || st.EnableIssue.Code != sidecar.OK || st.Active ||
		st.Node.TUN || st.Node.SystemProxy || !runningThroneProfile(st.Node, id) {
		t.Fatal("running profile is not eligible for TUN")
	}

	refreshThroneLease(t, ctx, f)
	defer disableThroneTun(t, f, id, known)
	setAndCheckThroneTun(t, ctx, f, id, true)
	up, readable := observeThroneAdapter(ctx, true)
	t.Logf("adapter while active: known=%t newlyUp=%t", readable, known && up)
	if !known || !readable || !up {
		t.Log("adapter evidence unavailable; independently verify the VM interface")
	}
}

func importThroneSOCKS(t *testing.T, parent context.Context, f *realThroneFixture, group int, addr *net.TCPAddr) int {
	t.Helper()
	// Throne-api v0.4 ImportSource.Text accepts share links and sing-box
	// configurations. Never use URL (fetch). Only try another representation
	// after a definite refusal and a confirmed empty group.
	formats := []struct{ name, text string }{
		{"socks share link", "socks://" + addr.String() + "#Local"},
		{"sing-box socks outbound", fmt.Sprintf(`{"outbounds":[{"type":"socks","tag":"Local","server":"%s","server_port":%d,"version":"5"}]}`, addr.IP, addr.Port)},
	}
	for _, format := range formats {
		ctx, cancel := context.WithTimeout(parent, 30*time.Second)
		defer cancel()
		refreshThroneLease(t, ctx, f)
		c, p := f.api.Import(ctx, business.ImportSource{GroupID: group, Text: format.text})
		t.Logf("Import: format=%s code=%s readback=%s", format.name, p.Code, c.Readback.Code)
		requireRealThroneOK(t, "Import readback", c.Readback)
		refused := p.Code == throne.CodeNothingImported || p.Code == throne.CodeBadRequest
		if !refused && p.Code != business.Pending {
			requireRealThroneOK(t, "Import", p)
		}
		for {
			profiles, issue := f.api.Profiles(ctx, business.Filter{GroupID: &group})
			requireRealThroneOK(t, "Profiles after Import", issue)
			if len(profiles) > 0 {
				if refused || len(profiles) != 1 || profiles[0].GroupID != group || profiles[0].ID < 0 ||
					c.Import == nil || c.Import.GroupID != group {
					t.Fatal("inconsistent local import result")
				}
				profile := profiles[0]
				if profile.Type != "socks" && profile.Type != "socks5" && profile.Type != "custom" {
					t.Skip("imported profile type not recognized as a local SOCKS configuration")
				}
				t.Logf("Profiles: count=1 type=%s", profile.Type)
				return profile.ID
			}
			if refused {
				break
			}
			if p.Code != business.Pending {
				t.Fatal("import reported success but no profile was found")
			}
			select {
			case <-ctx.Done():
				t.Skip("queued import still unconfirmed; no resubmission")
			case <-time.After(500 * time.Millisecond):
			}
		}
	}
	t.Skip("neither local SOCKS format was accepted")
	return -1
}

func runningThroneProfile(n sidecar.Node, id int) bool {
	return n.State == throne.StateRunning && n.Running && n.HasProfile && n.ProfileID == id
}

func waitThroneProfile(t *testing.T, parent context.Context, f *realThroneFixture, id int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(parent, 30*time.Second)
	defer cancel()
	for {
		n, p := f.api.Status(ctx)
		requireRealThroneOK(t, "Status after Connect", p)
		if n.SystemProxy || n.TUN || n.Running && n.ProfileID != id {
			t.Fatal("unexpected profile or network mode after Connect")
		}
		if runningThroneProfile(n, id) {
			t.Log("Status: running=true profileMatch=true")
			return
		}
		select {
		case <-ctx.Done():
			t.Skipf("local SOCKS profile did not reach running: state=%s", n.State)
		case <-time.After(500 * time.Millisecond):
		}
	}
}

func refreshThroneLease(t *testing.T, ctx context.Context, f *realThroneFixture) {
	t.Helper()
	if time.Since(f.owner.Snapshot().UpdatedAt) >= 15*time.Second {
		probe, cancel := context.WithTimeout(ctx, 8*time.Second)
		defer cancel()
		if f.owner.RefreshLease(probe, f.generation) != nil {
			t.Error("could not renew original authenticated lease")
		}
	}
}

func setAndCheckThroneTun(t *testing.T, parent context.Context, f *realThroneFixture, id int, enable bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(parent, 40*time.Second)
	defer cancel()
	c, p := f.api.SetTun(ctx, enable)
	t.Logf("SetTun(%t): code=%s readback=%s", enable, p.Code, c.Readback.Code)
	if p.Code != business.Pending && p.Code != business.Unconfirmed {
		requireRealThroneOK(t, "SetTun", p)
	}
	for {
		st, tunIssue := f.api.TunStatus(ctx)
		n, statusIssue := f.api.Status(ctx)
		// Switching mode restarts a running profile. Allow a short loss of
		// core readiness during that transition, but never reissue SetTun.
		for _, issue := range []business.Issue{tunIssue, statusIssue} {
			switch issue.Code {
			case sidecar.OK, sidecar.CoreDown, sidecar.APIStarting, sidecar.Busy, sidecar.Unreachable, sidecar.TimedOut:
			default:
				requireRealThroneOK(t, "TUN mode readback", issue)
			}
		}
		if st.Node.SystemProxy || n.SystemProxy || st.Conflict {
			t.Fatal("unexpected proxy state or tunnel conflict")
		}
		if tunIssue.Code == sidecar.OK && statusIssue.Code == sidecar.OK &&
			st.Active == enable && st.Node.TUN == enable && n.TUN == enable &&
			runningThroneProfile(st.Node, id) && runningThroneProfile(n, id) {
			t.Logf("SetTun(%t) verified: active=%t nodeTun=%t statusTun=%t running=%t profileMatch=true",
				enable, st.Active, st.Node.TUN, n.TUN, n.Running)
			return
		}
		select {
		case <-ctx.Done():
			t.Fatalf("SetTun(%t) timed out: active=%t nodeTun=%t statusTun=%t running=%t tunCode=%s statusCode=%s",
				enable, st.Active, st.Node.TUN, n.TUN, n.Running, tunIssue.Code, statusIssue.Code)
		case <-time.After(500 * time.Millisecond):
		}
	}
}

// If an earlier wait failed mid-transition, allow it to settle before the
// next cleanup command. Do not retry writes on uncertain results.
func prepareThroneCleanup(t *testing.T, ctx context.Context, f *realThroneFixture) {
	check, stop := context.WithTimeout(ctx, 10*time.Second)
	defer stop()
	for check.Err() == nil {
		n, p := f.api.Status(check)
		if p.Code != sidecar.OK || n.State != throne.StateConnecting && n.State != throne.StateStopping {
			break
		}
		select {
		case <-check.Done():
		case <-time.After(500 * time.Millisecond):
		}
	}
	refreshThroneLease(t, ctx, f)
}

func disableThroneTun(t *testing.T, f *realThroneFixture, id int, baselineKnown bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 70*time.Second)
	defer cancel()
	prepareThroneCleanup(t, ctx, f)
	setAndCheckThroneTun(t, ctx, f, id, false)
	up, known := observeThroneAdapter(ctx, false)
	t.Logf("adapter after disable: known=%t up=%t", known, up)
	if baselineKnown && known && up {
		t.Error("a tunnel adapter remains up after disable")
	}
}

func disconnectThroneProfile(t *testing.T, f *realThroneFixture) {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	prepareThroneCleanup(t, ctx, f)
	_, p := f.api.Disconnect(ctx)
	t.Logf("Disconnect: code=%s", p.Code)
	if p.Code != business.Pending && p.Code != business.Unconfirmed {
		requireRealThroneOK(t, "Disconnect", p)
	}
	for {
		n, p := f.api.Status(ctx)
		requireRealThroneOK(t, "Status after Disconnect", p)
		if n.State == throne.StateIdle && !n.Running && !n.TUN && !n.SystemProxy {
			t.Log("Disconnect verified: idle=true running=false statusTun=false proxy=false")
			return
		}
		select {
		case <-ctx.Done():
			t.Fatal("profile did not return to idle")
		case <-time.After(500 * time.Millisecond):
		}
	}
}

// Interface aliases vary by driver. Only record booleans, never network
// addresses, interface names or the raw Windows network configuration.
func throneTunAdapter() (up, known bool) {
	interfaces, err := net.Interfaces()
	if err != nil {
		return false, false
	}
	for _, i := range interfaces {
		name := strings.ToLower(i.Name)
		if i.Flags&net.FlagUp != 0 && (strings.Contains(name, "tun") || strings.Contains(name, "throne") ||
			strings.Contains(name, "sing-box")) {
			return true, true
		}
	}
	return false, true
}

func observeThroneAdapter(parent context.Context, target bool) (bool, bool) {
	ctx, cancel := context.WithTimeout(parent, 10*time.Second)
	defer cancel()
	for {
		up, known := throneTunAdapter()
		if !known || up == target {
			return up, known
		}
		select {
		case <-ctx.Done():
			return up, known
		case <-time.After(500 * time.Millisecond):
		}
	}
}
