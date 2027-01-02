package host

import (
	"context"
	"slices"
	"time"

	"github.com/13266750/juejuncn_vpn/internal/catalog"
	"github.com/13266750/juejuncn_vpn/internal/corestore"
	"github.com/13266750/juejuncn_vpn/internal/engine"
)

type GroupSelection struct {
	GroupID string `json:"groupId"`
	NodeID  string `json:"nodeId"`
}
type ManagedSelection struct {
	ProfileID string           `json:"profileId"`
	Final     string           `json:"final"`
	Groups    []GroupSelection `json:"groups"`
}

func selectionOf(s catalog.Snapshot) ManagedSelection {
	v := ManagedSelection{ProfileID: s.Active.ProfileID}
	if i := profileIndex(s, v.ProfileID); i >= 0 {
		p := s.Profiles[i]
		v.Final = p.Routes.Final
		for _, g := range p.Groups {
			v.Groups = append(v.Groups, GroupSelection{g.ID, g.Selected})
		}
	}
	return v
}

type RuntimeView struct {
	Generation       string           `json:"generation"`
	Revision         uint64           `json:"revision"`
	RunningRevision  uint64           `json:"runningRevision"`
	LastGoodRevision uint64           `json:"lastGoodRevision"`
	Phase            string           `json:"phase"`
	Kind             string           `json:"kind"`
	Version          string           `json:"version"`
	RunningProfileID string           `json:"runningProfileId"`
	RunningNodes     []string         `json:"runningNodes"`
	Candidate        ManagedSelection `json:"candidate"`
	Pending          bool             `json:"pending"`
	Mode             string           `json:"mode"`
	Host             string           `json:"host"`
	HTTP             uint16           `json:"http"`
	SOCKS            uint16           `json:"socks"`
	Verified         bool             `json:"verified"`
	Mixed            bool             `json:"mixed"`
	ClashAPI         bool             `json:"clashApi"`
	Stats            bool             `json:"stats"`
	TUN              bool             `json:"tun"`
	Stale            bool             `json:"stale"`
	Closed           bool             `json:"closed"`
	RolledBack       bool             `json:"rolledBack"`
	Observing        bool             `json:"observing"`
	ProxyActive      bool             `json:"proxyActive"`
	Operation        string           `json:"operation"`
	OperationID      string           `json:"operationId"`
	Problem          ManagedIssue     `json:"problem"`
	Recovery         ManagedIssue     `json:"recovery"`
	Rollback         ManagedIssue     `json:"rollback"`
	ProxyWarning     ManagedIssue     `json:"proxyWarning"`
	TunWarning       ManagedIssue     `json:"tunWarning"`
}

func safeVersion(v string) string {
	if corestore.ValidVersion(v) {
		return v
	}
	return ""
}
func safeKind(k engine.Kind) string {
	if k == engine.SingBox || k == engine.Xray || k == engine.Mihomo {
		return string(k)
	}
	return ""
}
func safePhase(p engine.Phase) string {
	switch p {
	case engine.Stopped, engine.Preparing, engine.Checking, engine.Starting, engine.Probing, engine.Ready, engine.Stopping, engine.Failed, engine.RecoveryRequired:
		return string(p)
	}
	return ""
}
func (m *ManagedCoordinator) runtimeView() RuntimeView {
	m.mu.Lock()
	defer m.mu.Unlock()
	v := m.snapshotLocked()
	out := RuntimeView{
		Generation: v.Generation, Revision: v.Revision, RunningRevision: v.RunningRevision, LastGoodRevision: v.LastGoodRevision,
		Phase: safePhase(v.Phase), Kind: safeKind(v.Kind), Version: safeVersion(v.Version), RunningProfileID: v.RunningProfileID,
		Candidate: m.selection, Pending: v.Revision != v.RunningRevision, Mode: v.Mode, Host: v.Host, HTTP: v.HTTP, SOCKS: v.SOCKS,
		Verified: v.Capabilities.Verified, Mixed: v.Capabilities.Mixed, ClashAPI: v.Capabilities.ClashAPI, Stats: v.Capabilities.Stats, TUN: v.Capabilities.TUN,
		Stale: v.Stale, Closed: v.Closed, RolledBack: v.RolledBack, Observing: v.ObservationEnabled, ProxyActive: v.ProxyActive,
		Operation: v.Operation, OperationID: v.OperationID, Problem: publicIssue(v.Problem), Recovery: publicIssue(v.Recovery),
		Rollback: publicIssue(v.Rollback), ProxyWarning: publicIssue(v.ProxyWarning), TunWarning: publicIssue(v.TunWarning),
	}
	out.Candidate.Groups = slices.Clone(m.selection.Groups)
	if v.RunningRevision != 0 {
		for id := range m.live.nodes {
			out.RunningNodes = append(out.RunningNodes, id)
		}
		slices.Sort(out.RunningNodes)
	}
	return out
}

func (s *ManagedService) GetSnapshot() ManagedResult[RuntimeView] {
	if s.coordinator == nil {
		return managedReply[RuntimeView](ManagedRequest{}, nil, managedIssue("storage_unavailable"))
	}
	v := s.coordinator.runtimeView()
	return managedReply(ManagedRequest{Generation: v.Generation}, &v, Issue{})
}

type PlanPreview struct {
	ID          string       `json:"id"`
	ExpiresAt   time.Time    `json:"expiresAt"`
	Revision    uint64       `json:"revision"`
	ProfileID   string       `json:"profileId"`
	Kind        string       `json:"kind"`
	Version     string       `json:"version"`
	Compatible  uint8        `json:"compatible"`
	Nodes       int          `json:"nodes"`
	Rules       int          `json:"rules"`
	HTTP        uint16       `json:"http"`
	SOCKS       uint16       `json:"socks"`
	Observe     bool         `json:"observe"`
	Observation ManagedIssue `json:"observation"`
	Disconnect  bool         `json:"disconnect"`
	Impact      string       `json:"impact"`
}

func (s *ManagedService) PreviewApply(ctx context.Context, r ManagedRequest, kind string) ManagedResult[PlanPreview] {
	return managedCall(s, r, func(m *ManagedCoordinator) (PlanPreview, Issue) {
		v, p := m.PreviewApply(ctx, r.cursor(), kind)
		if p.Code != "" {
			return PlanPreview{}, p
		}
		a := v.Summary
		out := PlanPreview{ID: v.ID, ExpiresAt: v.ExpiresAt, Revision: a.Revision, ProfileID: a.ProfileID, Kind: a.Kind, Version: safeVersion(a.Version),
			Compatible: uint8(a.Compatible), Nodes: a.Nodes, Rules: a.Rules, Observe: a.Observe, Observation: publicIssue(v.Observation), Disconnect: v.Disconnect, Impact: v.Impact}
		for _, l := range a.Listeners {
			switch l.Purpose {
			case engine.Mixed:
				out.HTTP, out.SOCKS = l.Port, l.Port
			case engine.HTTP:
				out.HTTP = l.Port
			case engine.SOCKS:
				out.SOCKS = l.Port
			}
		}
		return out, p
	})
}
func (s *ManagedService) Start(ctx context.Context, r ManagedRequest, previewID string) ManagedResult[bool] {
	return managedChange(s, r, func(m *ManagedCoordinator) Issue { return m.Start(ctx, r.cursor(), previewID) })
}
func (s *ManagedService) ApplyPlan(ctx context.Context, r ManagedRequest, previewID string) ManagedResult[bool] {
	return managedChange(s, r, func(m *ManagedCoordinator) Issue { return m.ApplyPlan(ctx, r.cursor(), previewID) })
}
func (s *ManagedService) Stop(ctx context.Context, r ManagedRequest) ManagedResult[bool] {
	return managedChange(s, r, func(m *ManagedCoordinator) Issue { return m.shutdownAt(ctx, r.Generation, false, &r.ExpectedRevision) })
}
func (s *ManagedService) Refresh(ctx context.Context, r ManagedRequest) ManagedResult[RuntimeView] {
	return managedRead(s, r, func(m *ManagedCoordinator) (RuntimeView, Issue) {
		_, p := m.Refresh(ctx, r.Generation)
		return m.runtimeView(), p
	})
}
func (s *ManagedService) CancelWait(ctx context.Context, r ManagedRequest, operationID string) ManagedResult[bool] {
	return managedChange(s, r, func(m *ManagedCoordinator) Issue { _, p := m.CancelWait(ctx, operationID); return p })
}
func (s *ManagedService) CancelPreview(r ManagedRequest, previewID string) ManagedResult[bool] {
	return managedChange(s, r, func(m *ManagedCoordinator) Issue { return m.CancelPreview(previewID) })
}
func (s *ManagedService) Exit(r ManagedRequest) ManagedResult[bool] {
	return managedChange(s, r, func(m *ManagedCoordinator) Issue {
		// Once accepted, closing must finish even if the webview disappears.
		if p := m.shutdownAt(context.Background(), r.Generation, true, &r.ExpectedRevision); p.Code != "" {
			return p
		}
		s.quit()
		return Issue{}
	})
}
