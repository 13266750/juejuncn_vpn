package sidecar

import (
	"context"
	"crypto/sha256"
	"io"
	"time"

	throne "github.com/throneproj/Throne-api"
)

// BusinessClient deliberately excludes generic calls, program control and raw
// profile configurations. Only the three fixed archive requests need adapters.
type BusinessClient interface {
	businessSDK
	ProbeBackup(context.Context, int) error
	OpenRestore(context.Context, int64, [sha256.Size]byte) (*RestoreStart, error)
	PutRestore(context.Context, int, int64, []byte, bool) (*throne.RestoreUpload, error)
}

type businessSDK interface {
	Status(context.Context) (*throne.Status, error)
	Groups(context.Context) ([]throne.Group, error)
	Profiles(context.Context, throne.Selection) ([]throne.Profile, error)
	Profile(context.Context, int) (*throne.Profile, error)
	AddGroup(context.Context, throne.NewGroup, ...throne.Option) (*throne.GroupResult, error)
	UpdateGroup(context.Context, int, ...throne.Option) (*throne.GroupResult, error)
	UpdateGroups(context.Context, ...throne.Option) (*throne.UpdateGroupsResult, error)
	Import(context.Context, throne.ImportSource, ...throne.Option) (*throne.ImportResult, error)
	DeleteGroup(context.Context, int, ...throne.Option) (*throne.Deletion, error)
	DeleteProfiles(context.Context, throne.Selection, ...throne.Option) (*throne.Deletion, error)
	Connect(context.Context, int, ...throne.Option) (*throne.Status, error)
	Disconnect(context.Context, ...throne.Option) (*throne.Status, error)
	Routes(context.Context) ([]throne.Route, error)
	RouteDetail(context.Context, int) (*throne.RouteDetail, error)
	SetRoute(context.Context, int, ...throne.Option) (*throne.Status, error)
	Settings(context.Context) (map[string]any, error)
	SetSettings(context.Context, map[string]any) (*throne.SettingsChange, error)
	GeoAssets(context.Context) ([]throne.GeoAsset, error)
	UpdateGeoAssets(context.Context, []string, ...throne.Option) (*throne.GeoUpdate, error)
	SetModes(context.Context, throne.Modes, ...throne.Option) (*throne.Status, error)
	Backup(context.Context, io.Writer, []string, ...throne.Option) (*throne.BackupInfo, error)
	RestoreStatus(context.Context, int) (*throne.RestoreUpload, error)
	ApplyRestore(context.Context, int, []string, ...throne.Option) (*throne.RestoreResult, error)
	CancelRestore(context.Context, int) error
	StartTest(context.Context, throne.TestKind, throne.Selection) (*throne.Job, error)
	Jobs(context.Context) ([]throne.Job, error)
	Job(context.Context, int) (*throne.Job, error)
	CancelJob(context.Context, int) (*throne.Job, error)
	LiveStats(context.Context) (*throne.LiveStats, error)
	Traffic(context.Context, throne.TrafficQuery) (*throne.TrafficStats, error)
	Connections(context.Context) (*throne.Connections, error)
	Logs(context.Context, throne.LogQuery) (*throne.Logs, error)
	Events(context.Context, throne.EventsQuery) (*throne.Events, error)
}

var _ businessSDK = (*throne.Client)(nil)

const StaleGeneration Code = "stale_generation"

// BusinessAccess leases this run's authenticated client to a single Go session.
// Never bind the lease, or its client, to the WebView.
type BusinessAccess struct {
	BusinessClient `json:"-"`
	Context        context.Context `json:"-"`
	cancel         context.CancelFunc
	owner          *Supervisor
}

func (s *Supervisor) AcquireBusiness(generation uint64) (*BusinessAccess, Problem) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.current
	if r == nil || r.stopping || s.view.Generation != generation || !s.view.CanOperate() || time.Since(s.view.UpdatedAt) > 30*time.Second {
		return nil, Problem{Code: StaleGeneration}
	}
	if r.access != nil {
		return nil, Problem{Code: Busy}
	}
	api, _ := r.api.(BusinessClient)
	if sdk, ok := r.api.(*throne.Client); ok {
		api = archiveClient{businessSDK: sdk, call: sdk.Call}
	}
	if api == nil {
		return nil, Problem{Code: Unsupported}
	}
	ctx, cancel := context.WithCancel(r.ctx)
	a := &BusinessAccess{BusinessClient: api, Context: ctx, cancel: cancel, owner: s}
	r.access = a
	return a, Problem{}
}

// Release invalidates this lease only. A different stream instance also
// invalidates prior UI intents and forces Refresh to verify ownership anew.
func (a *BusinessAccess) Release(instanceChanged bool) {
	s := a.owner
	s.mu.Lock()
	defer s.mu.Unlock()
	a.cancel()
	r := s.current
	if r == nil || r.access != a {
		return
	}
	r.access = nil
	if instanceChanged && !r.stopping {
		r.api = nil
		s.view.Generation++
		s.view.Stale = true
		s.view.APIReachable = false
		s.view.Phase = Failed
		record(&s.view, "instance", time.Now(), Problem{Code: StaleGeneration})
	}
}

// ProjectNode validates the same status evidence as the readiness check.
// It does not refresh the age of a supervisor snapshot.
func ProjectNode(v Snapshot, st *throne.Status) (Node, Problem) {
	p := project(&v, st)
	if p.Code != OK {
		return Node{}, p
	}
	return v.Node, p
}

// RuntimeStatus preserves diagnostic evidence even when a fresh status
// reports degradation. It never grants a lease or updates the supervisor.
type RuntimeStatus struct {
	Node            Node
	Capabilities    Capabilities
	Core            bool
	Degraded        string
	TunConflict     bool
	KillSwitchError string
	RouteKnown      bool

	TUNPrivilegeWarning        bool
	KillSwitchPrivilegeWarning bool
}

func ProjectRuntime(v Snapshot, st *throne.Status) (RuntimeStatus, Problem) {
	p := project(&v, st)
	if st == nil || p.Code == InvalidStatus || p.Code == Unsupported {
		return RuntimeStatus{}, p
	}
	r := RuntimeStatus{Node: v.Node, Capabilities: v.Capabilities, Core: v.CoreAlive, Degraded: v.Degraded,
		TunConflict: st.TunConflict != nil, RouteKnown: st.Route != (throne.Route{}),
		TUNPrivilegeWarning:        v.Preflight.TUNPrivilegeWarning,
		KillSwitchPrivilegeWarning: v.Preflight.KillSwitchPrivilegeWarning,
	}
	if st.KillSwitchError != nil && v.Node.KillSwitch == "failed" {
		r.KillSwitchError = known(*st.KillSwitchError, "privilege", "unsupported", "config",
			"overridden", "tampered", "crash", "timeout", "internal")
	}
	return r, p
}
