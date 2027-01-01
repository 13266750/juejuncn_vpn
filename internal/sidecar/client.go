package sidecar

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"github.com/13266750/juejuncn_vpn/internal/local"
	throne "github.com/throneproj/Throne-api"
)

type client interface {
	Status(context.Context) (*throne.Status, error)
	Shutdown(context.Context) error
}

func (c commands) connect() (client, Code) {
	config := filepath.Join(c.data, "config")
	name := filepath.Join(config, "api.key")
	for _, path := range []string{c.data, config, name} {
		if err := local.CheckPrivate(path, path != name); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil, KeyMissing
			}
			return nil, KeyUnsafe
		}
	}
	info, err := os.Stat(name)
	if err != nil || info.Size() > 4096 {
		return nil, KeyInvalid
	}
	key, err := throne.ReadKeyFile(name)
	if err != nil {
		return nil, KeyInvalid
	}
	return throne.New(c.addr, key), OK
}

func contextCode(err error) Code {
	if errors.Is(err, context.Canceled) {
		return Canceled
	}
	return TimedOut
}

// Normalize discards transport details and untrusted server strings. A silent
// rejection also covers unsupported versions, scope and connection limits.
func Normalize(err error) Problem {
	if err == nil {
		return Problem{}
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return Problem{Code: contextCode(err)}
	}
	if errors.Is(err, throne.ErrRejected) {
		return Problem{Code: Refused}
	}
	var api *throne.APIError
	if !errors.As(err, &api) {
		return Problem{Code: Unreachable, Retryable: true}
	}
	p := Problem{Code: APIProblem}
	if api.Status >= 400 && api.Status <= 599 {
		p.Status = api.Status
	}
	code := throne.ErrorCode(err)
	switch {
	case p.Status == 401:
		p.Code = Refused
	case p.Status == 403:
		p.Code = Forbidden
	case p.Status == 503 && code == throne.CodeStarting:
		p.Code = APIStarting
		p.Retryable = true
	case code == throne.CodeExiting:
		p.Code = Exiting
	case code == throne.CodeRestarting:
		p.Code = Restarting
	case p.Status == 409 && code == throne.CodeBusy:
		p.Code = Busy
	case p.Status == 409:
		p.Code = Conflict
	case p.Status == 412 && code == throne.CodeNeedsPrivileges:
		p.Code = NeedsPrivileges
	case code == throne.CodeCoreUnavailable:
		p.Code = CoreDown
	}
	return p
}

func project(v *Snapshot, st *throne.Status) Problem {
	if st == nil {
		return Problem{Code: InvalidStatus}
	}
	v.APIReachable = true
	v.Version = ""
	if len(st.Version) <= maxVersionLength && versionText.MatchString(st.Version) {
		v.Version = st.Version
	}
	v.CoreAlive = st.Core
	v.Capabilities = Capabilities{Headless: st.Capabilities.Headless, KillSwitch: st.Capabilities.KillSwitch}
	if tun := st.Capabilities.Tun; tun != nil {
		v.Capabilities.TUNKnown = true
		v.Capabilities.TUN = *tun
	}
	v.Node = Node{State: nodeState(st.State), LastProfileID: st.LastProfileID, TUN: st.Tun, SystemProxy: st.SystemProxy,
		RouteID: st.Route.ID, KillSwitch: known(st.KillSwitch, "off", "arming", "armed", "failed"), RestartNeeded: st.RestartNeeded}
	if st.Profile != nil {
		v.Node.HasProfile = true
		v.Node.ProfileID = st.Profile.ID
		v.Node.GroupID = st.Profile.Group
		v.Node.Running = st.State == throne.StateRunning && st.Core
	}
	v.Degraded = degradation(st.Degraded)
	if v.Degraded == "" {
		v.Degraded = v.Health.Degraded
	}
	if v.Degraded == "" {
		switch v.Node.KillSwitch {
		case "failed":
			v.Degraded = "kill_switch_failed"
		case "unknown":
			v.Degraded = "unknown"
		}
	}
	switch {
	case !SupportedVersion(v.Version) || v.Version != v.Preflight.Version:
		return Problem{Code: Unsupported}
	case !v.Capabilities.Headless:
		return Problem{Code: NotHeadless}
	case v.Node.State == "unknown" || st.State == throne.StateRunning && st.Profile == nil:
		return Problem{Code: InvalidStatus}
	case !st.Core:
		if v.Degraded == "" {
			v.Degraded = "core_unavailable"
		}
		return Problem{Code: CoreDown}
	case v.Degraded != "":
		return Problem{Code: DegradedState}
	case v.Health.Code != OK:
		return Problem{Code: v.Health.Code, Retryable: true}
	}
	return Problem{}
}
