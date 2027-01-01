package business

import (
	"context"

	"github.com/13266750/juejuncn_vpn/internal/sidecar"
	throne "github.com/throneproj/Throne-api"
)

// Node.TUN is the configured mode. Active additionally requires evidence of
// a running profile. Neither value describes OS proxy or kill switch coverage.
type TunStatus struct {
	Node              sidecar.Node `json:"node"`
	Headless          bool         `json:"headless"`
	Core              bool         `json:"core"`
	Capability        string       `json:"capability"`
	Conflict          bool         `json:"conflict"`
	EnableIssue       Issue        `json:"enableIssue"`
	Active            bool         `json:"active"`
	Degraded          string       `json:"degraded"`
	KillSwitchCapable bool         `json:"killSwitchCapable"`
	KillSwitchError   string       `json:"killSwitchError"`

	// Startup evidence for this generation only. Neither flag overrides the
	// authenticated capability, an enable decision, or live protection state.
	TUNPrivilegeWarning        bool `json:"tunPrivilegeWarning"`
	KillSwitchPrivilegeWarning bool `json:"killSwitchPrivilegeWarning"`
}

type TunChange struct {
	Current  *TunStatus `json:"current,omitempty"`
	Readback Issue      `json:"readback"`
}

func (s *Session) TunStatus(ctx context.Context) (TunStatus, Issue) {
	r, p := s.runtime(ctx)
	if r == nil {
		return TunStatus{}, p
	}
	c := r.Capabilities
	out := TunStatus{Node: r.Node, Headless: c.Headless, Core: r.Core, Capability: "unknown",
		Conflict: r.TunConflict, Degraded: r.Degraded, KillSwitchCapable: c.KillSwitch, KillSwitchError: r.KillSwitchError,
		TUNPrivilegeWarning:        r.TUNPrivilegeWarning,
		KillSwitchPrivilegeWarning: r.KillSwitchPrivilegeWarning,
	}
	if c.TUNKnown {
		out.Capability = "unavailable"
		if c.TUN {
			out.Capability = "available"
		}
	}
	out.Active = p.Code == "" && out.Node.TUN && out.Node.Running && !out.Conflict && c.TUN
	// Let the host check eligibility before releasing its own proxy or
	// requesting consent. A successful read alone does not imply eligibility.
	out.EnableIssue = p
	if p.Code == "" {
		out.EnableIssue = out.enableIssue()
	}
	return out, p
}

func (t TunStatus) enableIssue() Issue {
	switch {
	case transitioning(t.Node):
		return issue(sidecar.Busy)
	case t.Conflict:
		return issue(throne.CodeTunConflict)
	case t.Capability == "unknown":
		return issue(TunUnknown)
	case t.Capability != "available":
		return issue(sidecar.NeedsPrivileges)
	}
	return Issue{}
}

// SetTun only changes upstream TUN intent. The host owns consent, checking
// system proxy recovery and verifying OS network state.
func (s *Session) SetTun(ctx context.Context, enabled bool) (TunChange, Issue) {
	return write(s, ctx, intent{op: "tun", enabled: enabled}, func(ctx context.Context) (TunChange, Issue) {
		before, p := s.TunStatus(ctx)
		c := TunChange{}
		if before.Node.State != "" {
			c.Current = &before
		}
		// After a failed resume, false clears a remembered intent even though
		// the current flag is already false. Never bypass the lease/write gate.
		clearResume := !enabled && p.Code == TunUnavailable && before.Degraded == throne.DegradedTunUnavailable
		if p.Code != "" && !clearResume {
			return c, p
		}
		if transitioning(before.Node) {
			return c, issue(sidecar.Busy)
		}
		if enabled && before.EnableIssue.Code != "" {
			return c, before.EnableIssue
		}
		if before.Node.TUN == enabled && !clearResume {
			return c, Issue{}
		}
		_, p = submit(s, ctx, func(ctx context.Context) (*throne.Status, error) {
			return s.api.SetModes(ctx, throne.Modes{Tun: &enabled})
		})
		if p.Code == sidecar.StaleGeneration {
			return TunChange{}, p
		}
		check, cancel := s.verification()
		defer cancel()
		after, rb := s.TunStatus(check)
		c = TunChange{Readback: rb}
		if after.Node.State != "" {
			c.Current = &after
		}
		switch {
		case p.Code == sidecar.NeedsPrivileges && rb.Code == "" && after.Capability == "unknown":
			p.Detail, p.Hint = TunUnknown, hints[TunUnknown]
			return c, p
		case p.Code != "":
			return c, p
		case rb.Code == KillSwitchFailed || rb.Code == TunUnavailable:
			return c, rb
		case rb.Code != "":
			return c, verified(p, rb)
		case transitioning(after.Node):
			return c, issue(Pending)
		}
		if enabled && after.EnableIssue.Code != "" {
			return c, after.EnableIssue
		}
		if after.Node.TUN != enabled || !sameProfile(before.Node, after.Node) {
			return c, issue(Unconfirmed)
		}
		return c, Issue{}
	})
}
