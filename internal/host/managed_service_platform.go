package host

import (
	"context"
	"time"
)

type ManagedProxyView struct {
	Scope     string       `json:"scope"`
	Services  []string     `json:"services"`
	Selected  []string     `json:"selected"`
	Active    bool         `json:"active"`
	External  bool         `json:"external"`
	Pending   bool         `json:"pending"`
	HasBypass bool         `json:"hasBypass"`
	Host      string       `json:"host"`
	Port      uint16       `json:"port"`
	Warning   ManagedIssue `json:"warning"`
}
type ProxyPlanView struct {
	ID        string    `json:"id"`
	ExpiresAt time.Time `json:"expiresAt"`
	Scope     string    `json:"scope"`
	Host      string    `json:"host"`
	Port      uint16    `json:"port"`
	Services  []string  `json:"services"`
	HasBypass bool      `json:"hasBypass"`
	Impact    string    `json:"impact"`
}

func (s *ManagedService) ProxyStatus(ctx context.Context, r ManagedRequest, services []string) ManagedResult[ManagedProxyView] {
	return managedCall(s, r, func(m *ManagedCoordinator) (ManagedProxyView, Issue) {
		v, p := m.ProxyStatus(ctx, r.cursor(), services...)
		return ManagedProxyView{v.Scope, v.Services, v.Selected, v.Active, v.External, v.Pending, v.HasBypass, v.Host, v.Port, publicIssue(v.Warning)}, p
	})
}
func (s *ManagedService) ProxyPreview(ctx context.Context, r ManagedRequest, services []string) ManagedResult[ProxyPlanView] {
	return managedCall(s, r, func(m *ManagedCoordinator) (ProxyPlanView, Issue) {
		v, p := m.ProxyPreview(ctx, r.cursor(), services...)
		return ProxyPlanView(v), p
	})
}
func (s *ManagedService) ProxyTakeover(ctx context.Context, r ManagedRequest, previewID string) ManagedResult[bool] {
	return managedChange(s, r, func(m *ManagedCoordinator) Issue { return m.ProxyTakeover(ctx, r.cursor(), previewID) })
}
func (s *ManagedService) ProxyRestore(ctx context.Context, r ManagedRequest) ManagedResult[bool] {
	return managedChange(s, r, func(m *ManagedCoordinator) Issue { return m.ProxyRestore(ctx, r.cursor()) })
}

type TunView struct {
	Enabled        bool         `json:"enabled"`
	Available      bool         `json:"available"`
	Pending        bool         `json:"pending"`
	Approved       bool         `json:"approved"`
	Elevated       bool         `json:"elevated"`
	ResourcesReady bool         `json:"resourcesReady"`
	Kind           string       `json:"kind"`
	Version        string       `json:"version"`
	Warning        ManagedIssue `json:"warning"`
}
type TunPlanView struct {
	ID              string    `json:"id"`
	ExpiresAt       time.Time `json:"expiresAt"`
	Enable          bool      `json:"enable"`
	Disconnect      bool      `json:"disconnect"`
	RunningRevision uint64    `json:"runningRevision"`
	Kind            string    `json:"kind"`
	Version         string    `json:"version"`
	Impact          string    `json:"impact"`
}

func (s *ManagedService) TunStatus(ctx context.Context, r ManagedRequest) ManagedResult[bool] {
	return managedCall(s, r, func(m *ManagedCoordinator) (bool, Issue) {
		v, p := m.InspectTun(ctx, r.cursor())
		return v.Enabled, p
	})
}
func (s *ManagedService) InspectTun(ctx context.Context, r ManagedRequest) ManagedResult[TunView] {
	return managedCall(s, r, func(m *ManagedCoordinator) (TunView, Issue) {
		v, p := m.InspectTun(ctx, r.cursor())
		return TunView{v.Enabled, v.Available, v.Pending, v.Approved, v.Elevated, v.ResourcesReady, safeKind(v.Kind), safeVersion(v.Version), publicIssue(v.Warning)}, p
	})
}
func (s *ManagedService) PreviewTun(ctx context.Context, r ManagedRequest, enable bool) ManagedResult[TunPlanView] {
	return managedCall(s, r, func(m *ManagedCoordinator) (TunPlanView, Issue) {
		v, p := m.PreviewTun(ctx, r.cursor(), enable)
		return TunPlanView{v.ID, v.ExpiresAt, v.Enable, v.Disconnect, v.RunningRevision, safeKind(v.Kind), safeVersion(v.Version), v.Impact}, p
	})
}
func (s *ManagedService) SetTun(ctx context.Context, r ManagedRequest, previewID string) ManagedResult[bool] {
	return managedChange(s, r, func(m *ManagedCoordinator) Issue { return m.SetTun(ctx, r.cursor(), previewID) })
}
func (s *ManagedService) CleanupTun(ctx context.Context, r ManagedRequest) ManagedResult[bool] {
	return managedChange(s, r, func(m *ManagedCoordinator) Issue { return m.CleanupTun(ctx, r.cursor()) })
}
func (s *ManagedService) AutostartStatus(ctx context.Context, r ManagedRequest) ManagedResult[AutostartState] {
	return managedCall(s, r, func(m *ManagedCoordinator) (AutostartState, Issue) { return m.AutostartStatus(ctx, r.cursor()) })
}
func (s *ManagedService) SetAutostart(ctx context.Context, r ManagedRequest, enable bool) ManagedResult[AutostartState] {
	return managedCall(s, r, func(m *ManagedCoordinator) (AutostartState, Issue) { return m.SetAutostart(ctx, r.cursor(), enable) })
}
