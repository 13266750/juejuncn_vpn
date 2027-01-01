package host

import (
	"context"
	"slices"
	"strconv"
	"time"

	"github.com/13266750/juejuncn_vpn/internal/catalog"
	"github.com/13266750/juejuncn_vpn/internal/corestore"
)

type managedCoreStore interface {
	managedRegistry
	Available(context.Context, corestore.Kind) (corestore.Releases, corestore.Issue)
	Install(context.Context, corestore.Offer, func(corestore.Progress)) (corestore.Commit, corestore.Issue)
	SetActive(context.Context, corestore.Kind, string, uint64, corestore.SelectionGate) (corestore.Commit, corestore.Issue)
}
type versionInspector interface {
	InspectVersion(context.Context, corestore.Program) corestore.Issue
}

// Access under coordinator.mu. Offers (including upstream asset identity)
// never make a round trip through the webview.
type managedCoreJobs struct {
	leases   map[corestore.Kind]releaseLease
	transfer TransferView
}
type releaseLease struct {
	cursor  ManagedCursor
	expires time.Time
	items   []corestore.Offer
}
type CoreCapabilities struct {
	Verified    bool `json:"verified"`
	Observation bool `json:"observation"`
	TUN         bool `json:"tun"`
}
type InstalledView struct {
	Version      string           `json:"version"`
	Size         string           `json:"size"`
	InstalledAt  time.Time        `json:"installedAt"`
	Capabilities CoreCapabilities `json:"capabilities"`
}
type ManagedCoreSnapshot struct {
	Kind      string          `json:"kind"`
	Revision  uint64          `json:"revision"`
	Selected  string          `json:"selected"`
	Installed []InstalledView `json:"installed"`
}
type ReleaseView struct {
	Version      string           `json:"version"`
	Tag          string           `json:"tag"`
	Size         string           `json:"size"`
	PublishedAt  time.Time        `json:"publishedAt"`
	Capabilities CoreCapabilities `json:"capabilities"`
	Blocked      ManagedIssue     `json:"blocked"`
}
type ReleaseList struct {
	Kind      string        `json:"kind"`
	ExpiresAt time.Time     `json:"expiresAt"`
	Items     []ReleaseView `json:"items"`
	Truncated bool          `json:"truncated"`
}
type TransferView struct {
	JobID      string       `json:"jobId"`
	Kind       string       `json:"kind"`
	Version    string       `json:"version"`
	Phase      string       `json:"phase"`
	DoneBytes  string       `json:"doneBytes"`
	TotalBytes string       `json:"totalBytes"`
	Revision   uint64       `json:"revision"`
	Active     bool         `json:"active"`
	Issue      ManagedIssue `json:"issue"`
	Warning    ManagedIssue `json:"warning"`
}
type SelectionView struct {
	Kind     string       `json:"kind"`
	Version  string       `json:"version"`
	Revision uint64       `json:"revision"`
	Warning  ManagedIssue `json:"warning"`
}

func registryIssue(i corestore.Issue) Issue {
	if i.Code != "" && i.LocalHint() == "" {
		return managedIssue("integrity_failed")
	}
	return Issue{Code: string(i.Code)}
}
func managedStore(m *ManagedCoordinator, kind string) (managedCoreStore, Issue) {
	if safeKind(corestore.Kind(kind)) == "" {
		return nil, Issue{Code: string(corestore.InvalidRelease)}
	}
	store, ok := m.registry.(managedCoreStore)
	if !ok {
		return nil, Issue{Code: "unavailable"}
	}
	return store, Issue{}
}
func (s *ManagedService) CoreList(ctx context.Context, r ManagedRequest, kind string) ManagedResult[ManagedCoreSnapshot] {
	return managedRead(s, r, func(m *ManagedCoordinator) (out ManagedCoreSnapshot, issue Issue) {
		store, p := managedStore(m, kind)
		if p.Code != "" {
			return out, p
		}
		v, i := store.Installed(ctx, corestore.Kind(kind))
		if v.Revision > catalog.MaxRevision {
			return out, managedIssue("integrity_failed")
		}
		out.Kind, out.Selected, out.Revision = kind, safeVersion(v.Selected), v.Revision
		for _, item := range v.Installed {
			if !corestore.ValidVersion(item.Version) || item.Size < 0 {
				return ManagedCoreSnapshot{}, managedIssue("integrity_failed")
			}
			out.Installed = append(out.Installed, InstalledView{item.Version, strconv.FormatInt(item.Size, 10), item.InstalledAt, CoreCapabilities(item.Capabilities)})
		}
		return out, registryIssue(i)
	})
}
func offerProblem(o corestore.Offer) Issue {
	if o.Blocked.Code != "" {
		return registryIssue(o.Blocked)
	}
	if !o.Capabilities.Verified {
		return managedIssue("version_unverified")
	}
	return Issue{}
}

func (s *ManagedService) CoreAvailable(ctx context.Context, r ManagedRequest, kind string) ManagedResult[ReleaseList] {
	return managedCall(s, r, func(m *ManagedCoordinator) (out ReleaseList, issue Issue) {
		store, p := managedStore(m, kind)
		if p.Code != "" {
			return out, p
		}
		j, p := m.begin(ctx, r.cursor(), "core_available")
		if p.Code != "" {
			return out, p
		}
		defer m.finish(j, &issue)
		k := corestore.Kind(kind)
		m.mu.Lock()
		delete(s.cores.leases, k)
		m.mu.Unlock()
		releases, i := store.Available(j.ctx, k)
		if i.Code != "" {
			return out, registryIssue(i)
		}
		out.Kind, out.Truncated = kind, releases.Truncated
		for _, o := range releases.Items {
			if o.Kind != k || !corestore.ValidVersion(o.Version) || o.Tag != "v"+o.Version || o.Size <= 0 {
				return ReleaseList{}, managedIssue("integrity_failed")
			}
			out.Items = append(out.Items, ReleaseView{o.Version, o.Tag, strconv.FormatInt(o.Size, 10), o.PublishedAt, CoreCapabilities(o.Capabilities), publicIssue(offerProblem(o))})
		}
		out.ExpiresAt = m.opts.Now().Add(time.Minute)
		m.mu.Lock()
		defer m.mu.Unlock()
		if p = m.checkLocked(j); p.Code != "" {
			return ReleaseList{}, p
		}
		if s.cores.leases == nil {
			s.cores.leases = make(map[corestore.Kind]releaseLease)
		}
		s.cores.leases[k] = releaseLease{j.cursor, out.ExpiresAt, slices.Clone(releases.Items)}
		return out, Issue{}
	})
}

func (s *ManagedService) CoreDownload(r ManagedRequest, kind, tag string) ManagedResult[TransferView] {
	return managedCall(s, r, func(m *ManagedCoordinator) (TransferView, Issue) {
		store, p := managedStore(m, kind)
		if p.Code != "" {
			return TransferView{}, p
		}
		// The job outlives the short Wails request. Stop, Exit and cancellation
		// still use the coordinator's exact operation identity.
		j, p := m.begin(context.Background(), r.cursor(), "core_download")
		if p.Code != "" {
			return TransferView{}, p
		}
		k := corestore.Kind(kind)
		now := m.opts.Now()
		m.mu.Lock()
		defer m.mu.Unlock()
		lease := s.cores.leases[k]
		at := slices.IndexFunc(lease.items, func(o corestore.Offer) bool { return o.Tag == tag })
		switch {
		case lease.cursor != j.cursor || !now.Before(lease.expires) || now.Before(lease.expires.Add(-time.Minute)):
			p = managedIssue("preview_expired")
		case at < 0:
			p = Issue{Code: string(corestore.InvalidTag)}
		default:
			p = offerProblem(lease.items[at])
		}
		if p.Code == "" {
			p = m.checkLocked(j)
		}
		if p.Code != "" {
			m.finishLocked(j, &p)
			return TransferView{}, p
		}
		offer := lease.items[at]
		delete(s.cores.leases, k)
		s.cores.transfer = TransferView{JobID: j.id, Kind: kind, Version: offer.Version, Phase: "queued", TotalBytes: strconv.FormatInt(offer.Size, 10), Active: true}
		go s.installCore(m, j, store, offer)
		return s.cores.transfer, Issue{}
	})
}

func (s *ManagedService) installCore(m *ManagedCoordinator, j *managedJob, store managedCoreStore, o corestore.Offer) {
	commit, i := store.Install(j.ctx, o, func(v corestore.Progress) {
		switch v.Phase {
		case corestore.Downloading, corestore.Verifying, corestore.Extracting, corestore.Installing:
		default:
			return
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.job == j && v.DoneBytes >= 0 && v.DoneBytes <= o.Size {
			s.cores.transfer.Phase = string(v.Phase)
			s.cores.transfer.DoneBytes = strconv.FormatInt(v.DoneBytes, 10)
		}
	})
	m.mu.Lock()
	defer m.mu.Unlock()
	// Registry has crossed or rolled back its own durable commit point.
	// A late cancellation must never replace its final result.
	j.sealed = true
	p := registryIssue(i)
	v := &s.cores.transfer
	v.Active = false
	v.Issue, v.Warning = publicIssue(p), publicIssue(registryIssue(commit.Warning))
	switch i.Code {
	case "":
		v.Phase, v.Revision, v.DoneBytes = "done", commit.Revision, v.TotalBytes
	case corestore.Canceled:
		v.Phase = "canceled"
	default:
		v.Phase = "failed"
	}
	if i.Code == corestore.RecoveryRequired {
		m.recovery, m.frozen = managedIssue("commit_unconfirmed"), true
	}
	m.finishLocked(j, &p)
}
func (s *ManagedService) CoreProgress(r ManagedRequest) ManagedResult[TransferView] {
	return managedRead(s, r, func(m *ManagedCoordinator) (TransferView, Issue) {
		m.mu.Lock()
		defer m.mu.Unlock()
		if s.cores.transfer.JobID == "" {
			return TransferView{Phase: "idle"}, Issue{}
		}
		return s.cores.transfer, Issue{}
	})
}
func (s *ManagedService) CoreCancel(ctx context.Context, r ManagedRequest, jobID string) ManagedResult[bool] {
	return managedChange(s, r, func(m *ManagedCoordinator) Issue {
		m.mu.Lock()
		j := m.job
		if j == nil || j.name != "core_download" || j.id != jobID || j.cursor != r.cursor() {
			m.mu.Unlock()
			return managedIssue("stale_generation")
		}
		j.cancel()
		m.mu.Unlock()
		return waitManaged(ctx, j)
	})
}
func (s *ManagedService) CoreSetActive(ctx context.Context, r ManagedRequest, kind, version string, manifestRevision uint64) ManagedResult[SelectionView] {
	return managedCall(s, r, func(m *ManagedCoordinator) (out SelectionView, issue Issue) {
		store, p := managedStore(m, kind)
		if p.Code != "" {
			return out, p
		}
		if !corestore.ValidVersion(version) || manifestRevision > catalog.MaxRevision {
			return out, Issue{Code: string(corestore.InvalidTag)}
		}
		j, p := m.begin(ctx, r.cursor(), "core_select")
		if p.Code != "" {
			return out, p
		}
		defer m.finish(j, &issue)
		ready := func() bool {
			m.mu.Lock()
			defer m.mu.Unlock()
			return m.checkLocked(j).Code == "" && m.drain == nil && m.live == nil && m.engine.Idle() && m.proxy.owner == nil && !m.proxy.expectRecord
		}
		inspector, ok := m.engine.(versionInspector)
		if !ok || !ready() {
			return out, Issue{Code: string(corestore.SelectionBlocked)}
		}
		commit, i := store.SetActive(j.ctx, corestore.Kind(kind), version, manifestRevision, corestore.SelectionGate{Ready: ready, InspectVersion: inspector.InspectVersion})
		m.mu.Lock()
		defer m.mu.Unlock()
		j.sealed = true
		if i.Code == corestore.RecoveryRequired {
			m.recovery, m.frozen = managedIssue("commit_unconfirmed"), true
		}
		if i.Code != "" {
			return out, registryIssue(i)
		}
		if m.cursor == j.cursor {
			m.rotateLocked()
		}
		return SelectionView{kind, version, commit.Revision, publicIssue(registryIssue(commit.Warning))}, Issue{}
	})
}
