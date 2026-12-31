package host

import (
	"context"
	"slices"

	"github.com/13266750/juejuncn_vpn/internal/local"
	"github.com/13266750/juejuncn_vpn/internal/platform/autostart"
	"github.com/13266750/juejuncn_vpn/internal/platform/sysproxy"
	"github.com/13266750/juejuncn_vpn/internal/sidecar"
)

// All host fixtures, including the M1/M2 tests, stay off the real desktop.
func open(dirs local.Dirs, d Desktop, discover func(string, string) sidecar.Discovery, create func(sidecar.Config) supervisor) (*Service, error) {
	return openService(dirs, d, discover, create, func(string) adapters { return fakeAdapters(&fakeProxy{}) })
}

func fakeAdapters(p *fakeProxy) adapters {
	return adapters{proxy: p, login: &fakeLogin{}, listening: func(context.Context, string, int) bool { return true }}
}

type fakeProxy struct {
	state                                                                           sysproxy.State
	recoverIssue, previewIssue, takeIssue, restoreIssue, statusIssue, servicesIssue sysproxy.Issue
	recoveries, previews, takes, restores, statuses, applied                        int
	names                                                                           []string
	target                                                                          sysproxy.Target
	onRestore, onApply, onStatus                                                    func()
}

func (p *fakeProxy) RecoverOnStartup() (sysproxy.State, sysproxy.Issue) {
	p.recoveries++
	return p.state, p.recoverIssue
}
func (p *fakeProxy) Services() ([]string, sysproxy.Issue) {
	return slices.Clone(p.names), p.servicesIssue
}
func (p *fakeProxy) preview(t sysproxy.Target) (sysproxy.State, takeover, sysproxy.Issue) {
	p.previews++
	p.target = t
	seq := p.previews
	v := sysproxy.State{Host: t.Host, Port: t.Port, ServiceCount: len(t.Services), Manual: true,
		HasBypass: true, PreserveBypass: true, Reversible: p.previewIssue.Code == "", Scope: "wininet_default"}
	return v, func() (sysproxy.State, sysproxy.Issue) {
		p.takes++
		p.applied = seq
		if p.onApply != nil {
			p.onApply()
		}
		p.state = v
		p.state.Phase = "active"
		p.state.Completed = 2
		p.state.Active = p.takeIssue.Code == ""
		p.state.Pending = p.takeIssue.ConfirmExit
		return p.state, p.takeIssue
	}, p.previewIssue
}
func (p *fakeProxy) Status() (sysproxy.State, sysproxy.Issue) {
	p.statuses++
	if p.onStatus != nil {
		p.onStatus()
	}
	return p.state, p.statusIssue
}
func (p *fakeProxy) Restore() (sysproxy.State, sysproxy.Issue) {
	p.restores++
	if p.onRestore != nil {
		p.onRestore()
	}
	if p.restoreIssue.Code == "" {
		if p.state.Active || p.state.Pending || p.state.Phase != "" {
			p.state = sysproxy.State{Scope: "wininet_default"}
		} else {
			p.state = sysproxy.State{}
		}
	} else {
		p.state.Active = false
		p.state.Pending = true
	}
	return p.state, p.restoreIssue
}

type fakeLogin struct {
	state                    autostart.State
	issue                    autostart.Issue
	reads, enabled, disabled int
}

func (a *fakeLogin) Status() (autostart.State, autostart.Issue) {
	a.reads++
	return a.state, a.issue
}
func (a *fakeLogin) Enable() (autostart.State, autostart.Issue) {
	a.enabled++
	if a.issue.Code == "" {
		a.state = autostart.State{Present: true, Enabled: true}
	}
	return a.state, a.issue
}
func (a *fakeLogin) Disable() (autostart.State, autostart.Issue) {
	a.disabled++
	if a.issue.Code == "" {
		a.state = autostart.State{}
	}
	return a.state, a.issue
}
