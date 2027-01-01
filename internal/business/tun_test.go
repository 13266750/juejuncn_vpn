package business

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/13266750/juejuncn_vpn/internal/sidecar"
	throne "github.com/throneproj/Throne-api"
)

func tunFixture(t *testing.T) (*Session, *fake) {
	t.Helper()
	s, f := setup(t)
	f.status = running(2, 0)
	f.status.Capabilities.Tun = new(true)
	return s, f
}

func checkTunOnly(t *testing.T, modes throne.Modes, enabled bool) {
	t.Helper()
	raw, err := json.Marshal(modes)
	var body map[string]bool
	if err != nil || json.Unmarshal(raw, &body) != nil || len(body) != 1 || modes.Tun == nil || modes.SystemProxy != nil ||
		body["tun"] != enabled || *modes.Tun != enabled {
		t.Fatal("unexpected mode request")
	}
	if _, ok := body["tun"]; !ok {
		t.Fatal("explicit false omitted")
	}
}

func TestSetTunProjectsOnlyConfirmedModeAndKeepsProtectionSeparate(t *testing.T) {
	s, f := tunFixture(t)
	f.status.RestartNeeded = true
	f.status.SystemProxy = true // Upstream flag is not proof of OS takeover.
	f.status.Capabilities.KillSwitch = false
	f.setModes = func(m throne.Modes) (*throne.Status, error) {
		checkTunOnly(t, m, true)
		f.status.Tun = true
		return idle(), nil
	}
	c, p := s.SetTun(t.Context(), true)
	check(t, p, "")
	st := c.Current
	if c.Readback.Code != "" || !st.Active || !st.Node.TUN || !st.Headless || !st.Core || !st.Node.RestartNeeded ||
		!st.Node.SystemProxy || st.Capability != "available" || st.Node.KillSwitch != "off" || st.KillSwitchCapable ||
		f.tunWrites != 1 || f.statusReads != 2 {
		t.Fatal("actual mode or independent flags lost")
	}
	_, p = s.SetTun(t.Context(), true)
	check(t, p, "")
	if f.tunWrites != 1 {
		t.Fatal("idempotence")
	}
	f.status.Capabilities.Tun = nil
	f.status.KillSwitch = "armed"
	f.status.Capabilities.KillSwitch = true
	f.setModes = func(m throne.Modes) (*throne.Status, error) {
		checkTunOnly(t, m, false)
		f.status.Tun = false
		return idle(), nil
	}
	c, p = s.SetTun(t.Context(), false)
	check(t, p, "")
	if c.Current.Node.TUN || c.Current.Active || c.Current.Node.KillSwitch != "armed" || !c.Current.KillSwitchCapable || f.tunWrites != 2 {
		t.Fatal("disable implicitly weakened protection or depended on enable privileges")
	}
}

func TestTunNoWritesWhileUnknownConflictedUnsupportedOrDegraded(t *testing.T) {
	for mode, want := range map[string]sidecar.Code{
		"unknown": TunUnknown, "missing": sidecar.NeedsPrivileges, "conflict": throne.CodeTunConflict,
		"other": sidecar.NotHeadless, "unsupported": sidecar.Unsupported, "down": sidecar.CoreDown,
		"kill": KillSwitchFailed, "degraded": sidecar.DegradedState, "tun": TunUnavailable,
		"busy": sidecar.Busy, "nil": sidecar.InvalidStatus, "denied": sidecar.Forbidden,
	} {
		t.Run(mode, func(t *testing.T) {
			s, f := tunFixture(t)
			m := marker()
			switch mode {
			case "unknown":
				f.status.Capabilities.Tun = nil
			case "missing":
				f.status.Capabilities.Tun = new(false)
			case "conflict":
				f.status.TunConflict = &m
			case "other":
				f.status.Capabilities.Headless = false
			case "unsupported":
				f.status.Version = m
			case "down":
				f.status.Core = false
			case "kill":
				f.status.KillSwitch = "failed"
				f.status.KillSwitchError = &m
			case "degraded":
				f.status.Degraded = m
			case "tun":
				f.status.Degraded = throne.DegradedTunUnavailable
			case "busy":
				f.status.State = throne.StateStopping
			case "nil":
				f.status = nil
			case "denied":
				f.statusFn = func(context.Context) (*throne.Status, error) { return nil, reject(throne.CodeForbidden, 403) }
			}
			c, p := s.SetTun(t.Context(), true)
			check(t, p, want)
			private(t, m, c, p)
			if f.tunWrites != 0 || c.Current != nil && c.Current.Active {
				t.Fatal("unsafe preflight")
			}
			switch mode {
			case "unknown":
				if c.Current.Capability != "unknown" {
					t.Fatal("pending capability is not denial")
				}
			case "missing":
				if c.Current.Capability != "unavailable" {
					t.Fatal("denied capability")
				}
			case "conflict":
				if !c.Current.Conflict {
					t.Fatal("conflict indicator lost")
				}
			case "degraded":
				if c.Current.Degraded != "unknown" {
					t.Fatal("unexpected reason disclosed")
				}
			case "kill":
				if c.Current.KillSwitchError != "unknown" || c.Current.Degraded != "kill_switch_failed" {
					t.Fatal("protection failure hidden")
				}
			}
		})
	}
}

func TestTunSubmissionErrorsAndReadback(t *testing.T) {
	for mode, want := range map[string]sidecar.Code{
		"privileges": sidecar.NeedsPrivileges, "conflict": throne.CodeTunConflict, "guard": throne.CodeKillSwitchInactive,
		"strict": throne.CodeStrictRouteUnavailable, "unsupported": throne.CodeSystemProxyUnsupported,
		"failed": throne.CodeTunFailed, "busy": sidecar.Busy, "timeout": sidecar.TimedOut,
		"reportedKill": KillSwitchFailed, "degradedKill": KillSwitchFailed, "degradedTun": TunUnavailable,
		"notEnabled": Unconfirmed, "lostProfile": Unconfirmed, "connecting": Pending, "unreadable": Unconfirmed,
		"lostCapability": TunUnknown, "idle": "", "observedConflict": throne.CodeTunConflict,
	} {
		t.Run(mode, func(t *testing.T) {
			s, f := tunFixture(t)
			m := marker()
			if mode == "idle" {
				f.status = idle()
				f.status.Capabilities.Tun = new(true)
			}
			f.setModes = func(v throne.Modes) (*throne.Status, error) {
				checkTunOnly(t, v, true)
				reply := running(2, 0)
				reply.Tun = true
				switch mode {
				case "privileges":
					return nil, reject(throne.CodeNeedsPrivileges, 412)
				case "conflict":
					f.status.TunConflict = &m
					return nil, reject(throne.CodeTunConflict, 409)
				case "guard":
					return nil, reject(throne.CodeKillSwitchInactive, 409)
				case "strict":
					return nil, reject(throne.CodeStrictRouteUnavailable, 422)
				case "unsupported":
					return nil, reject(throne.CodeSystemProxyUnsupported, 409)
				case "failed":
					return nil, reject(throne.CodeTunFailed, 422)
				case "busy":
					return nil, reject(throne.CodeBusy, 409)
				case "timeout":
					return nil, context.DeadlineExceeded
				case "reportedKill":
					return nil, reject(throne.DegradedKillSwitchFailed, 409)
				case "degradedKill":
					f.status.KillSwitch = "failed"
					f.status.KillSwitchError = new("privilege")
					f.status.Degraded = throne.DegradedKillSwitchFailed
				case "degradedTun":
					f.status.Degraded = throne.DegradedTunUnavailable
				case "connecting":
					f.status.State = throne.StateConnecting
					reply.State = throne.StateConnecting
				case "lostProfile":
					f.status.State = throne.StateIdle
					f.status.Profile = nil
					f.status.Tun = true
				case "lostCapability":
					f.status.Capabilities.Tun = nil
				case "unreadable":
					f.statusFn = func(context.Context) (*throne.Status, error) { return nil, context.DeadlineExceeded }
				case "idle":
					f.status.Tun = true
				case "observedConflict":
					f.status.TunConflict = &m
				}
				return reply, nil
			}
			c, p := s.SetTun(t.Context(), true)
			check(t, p, want)
			private(t, m, c, p)
			if p.Retryable || f.tunWrites != 1 || f.statusReads != 2 || c.Current != nil && c.Current.Active {
				t.Fatal("replay or false active indication")
			}
			switch mode {
			case "privileges":
				if p.Status != 412 || c.Current.Node.TUN {
					t.Fatal("lost privilege denial")
				}
			case "conflict":
				if p.Status != 409 || !c.Current.Conflict {
					t.Fatal("lost resource conflict")
				}
			case "degradedKill":
				if c.Current.KillSwitchError != "privilege" || c.Readback.Code != KillSwitchFailed {
					t.Fatal("guard evidence lost")
				}
			case "idle":
				if !c.Current.Node.TUN || c.Current.Node.Running {
					t.Fatal("idle intent lost")
				}
			case "unreadable":
				if c.Current != nil || c.Readback.Code != sidecar.TimedOut {
					t.Fatal("SDK reply substituted for status")
				}
			case "notEnabled":
				if c.Current.Node.TUN {
					t.Fatal("requested mode substituted for actual status")
				}
			}
		})
	}
}

func TestSetTunExplicitlyClearsFailedResumeOnlyWithReadyLease(t *testing.T) {
	s, f := tunFixture(t)
	f.status = idle()
	f.status.Degraded = throne.DegradedTunUnavailable
	st, p := s.TunStatus(t.Context())
	check(t, p, TunUnavailable)
	if st.Degraded != throne.DegradedTunUnavailable || st.Node.TUN {
		t.Fatal("failed resume")
	}
	f.setModes = func(m throne.Modes) (*throne.Status, error) {
		checkTunOnly(t, m, false)
		f.status.Degraded = ""
		return f.status, nil
	}
	c, p := s.SetTun(t.Context(), false)
	check(t, p, "")
	if c.Current.Degraded != "" || c.Current.Node.Running || f.tunWrites != 1 {
		t.Fatal("remembered intent not cleared")
	}
	f.view.Phase = sidecar.Degraded
	f.status.Degraded = throne.DegradedTunUnavailable
	_, p = s.SetTun(t.Context(), false)
	check(t, p, sidecar.StaleGeneration)
	if f.tunWrites != 1 {
		t.Fatal("bypassed supervisor")
	}
}

func TestTunPrivilegeWarningsRemainAdvisoryThroughDenial(t *testing.T) {
	s, f := tunFixture(t)
	f.view.Preflight.TUNPrivilegeWarning = true
	f.view.Preflight.KillSwitchPrivilegeWarning = true
	f.status.Capabilities.KillSwitch = true
	before, p := s.TunStatus(t.Context())
	check(t, p, "")
	if !before.TUNPrivilegeWarning || !before.KillSwitchPrivilegeWarning || before.EnableIssue.Code != "" ||
		before.Capability != "available" || !before.KillSwitchCapable || before.Node.KillSwitch != "off" || before.Active {
		t.Fatal("startup warning changed live evidence or disappeared")
	}
	f.setModes = func(m throne.Modes) (*throne.Status, error) {
		checkTunOnly(t, m, true)
		return nil, reject(throne.CodeNeedsPrivileges, 412)
	}
	c, p := s.SetTun(t.Context(), true)
	check(t, p, sidecar.NeedsPrivileges)
	if p.Status != 412 || p.Detail != "" || p.LocalHint() == "" || c.Readback.Code != "" || c.Current == nil ||
		*c.Current != before || f.tunWrites != 1 || f.statusReads != 3 {
		t.Fatal("privilege denial or same-generation readback lost")
	}
	f.view.Generation++
	got, p := s.TunStatus(t.Context())
	check(t, p, sidecar.StaleGeneration)
	if got != (TunStatus{}) {
		t.Fatal("stale generation exposed diagnostics")
	}
}

func TestTunReadOnlyEligibilityAndPendingPrivilegeCheck(t *testing.T) {
	s, f := tunFixture(t)
	f.status.Capabilities.Tun = nil
	st, p := s.TunStatus(t.Context())
	check(t, p, "")
	check(t, st.EnableIssue, TunUnknown)
	f.status.Capabilities.Tun = new(false)
	st, p = s.TunStatus(t.Context())
	check(t, p, "")
	check(t, st.EnableIssue, sidecar.NeedsPrivileges)
	f.status.Capabilities.Tun = new(true)
	f.status.TunConflict = new(marker())
	st, p = s.TunStatus(t.Context())
	check(t, p, "")
	check(t, st.EnableIssue, throne.CodeTunConflict)
	if f.tunWrites != 0 {
		t.Fatal("eligibility check changed mode")
	}
	f.status.TunConflict = nil
	f.setModes = func(throne.Modes) (*throne.Status, error) {
		f.status.Capabilities.Tun = nil
		return nil, reject(throne.CodeNeedsPrivileges, 412)
	}
	c, p := s.SetTun(t.Context(), true)
	check(t, p, sidecar.NeedsPrivileges)
	if p.Status != 412 || p.Detail != TunUnknown || p.Hint != c.Current.EnableIssue.Hint || f.tunWrites != 1 {
		t.Fatal("pending check presented as definitive denial")
	}
}
