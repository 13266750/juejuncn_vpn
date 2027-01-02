package host

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/13266750/juejuncn_vpn/internal/catalog"
	"github.com/13266750/juejuncn_vpn/internal/importer"
)

// Input is consumed once. No input shape is embedded in a result.
type ImportInput struct {
	Format        string `json:"format"`
	Name          string `json:"name"`
	Text          string `json:"text"`
	Subscription  string `json:"subscription"`
	UpdateProfile string `json:"updateProfile"`
	ValidOnly     bool   `json:"validOnly"`
	NodesOnly     bool   `json:"nodesOnly"`
}

func (ImportInput) String() string { return "[import input]" }

func (ImportInput) GoString() string { return "[import input]" }

type ImportRejection struct {
	Index     int    `json:"index"`
	Protocol  string `json:"protocol"`
	Transport string `json:"transport"`
	Field     string `json:"field"`
	Reason    string `json:"reason"`
}
type ImportDelta struct {
	Rejected          []ImportRejection `json:"rejected"`
	Added             int               `json:"added"`
	Kept              int               `json:"kept"`
	Removed           int               `json:"removed"`
	Duplicates        int               `json:"duplicates"`
	Unsupported       int               `json:"unsupported"`
	InvalidReferences int               `json:"invalidReferences"`
}
type ImportPreview struct {
	ID        string        `json:"id"`
	ExpiresAt time.Time     `json:"expiresAt"`
	Changes   []ImportDelta `json:"changes"`
	Profile   ProfileView   `json:"profile"`
	Nodes     []NodeView    `json:"nodes"`
	Groups    []GroupView   `json:"groups"`
}
type SourceView struct {
	ID         string    `json:"id"`
	Label      string    `json:"label"`
	Kind       string    `json:"kind"`
	Updated    time.Time `json:"updated"`
	ProfileIDs []string  `json:"profileIds"`
}
type ProfileView struct {
	ID         string   `json:"id"`
	Label      string   `json:"label"`
	FormatLock string   `json:"formatLock"`
	Preference string   `json:"preference"`
	Revision   uint64   `json:"revision"`
	SourceIDs  []string `json:"sourceIds"`
	Selected   bool     `json:"selected"`
	Nodes      int      `json:"nodes"`
	Groups     int      `json:"groups"`
	Rules      int      `json:"rules"`
}
type NodeView struct {
	ID       string `json:"id"`
	Label    string `json:"label"`
	Protocol string `json:"protocol"`
	Engines  uint8  `json:"engines"`
}
type GroupView struct {
	ID       string   `json:"id"`
	Label    string   `json:"label"`
	Selected string   `json:"selected"`
	Members  []string `json:"members"`
}

func profileViewOf(p catalog.ProfileView) ProfileView {
	return ProfileView{ID: p.ID, Label: p.Label, FormatLock: p.FormatLock, Preference: p.Preference, Revision: p.Revision,
		Nodes: len(p.Nodes), Groups: len(p.Groups), Rules: p.Rules}
}
func nodesOf(p catalog.ProfileView) []NodeView {
	out := make([]NodeView, len(p.Nodes))
	for i, n := range p.Nodes {
		out[i] = NodeView{n.ID, n.Label, n.Protocol, uint8(n.Engines)}
	}
	return out
}
func groupsOf(p catalog.ProfileView) []GroupView {
	out := make([]GroupView, len(p.Groups))
	for i, g := range p.Groups {
		out[i] = GroupView{g.ID, g.Label, g.Selected, g.Members}
	}
	return out
}
func importView(v ManagedImportPreview, p Issue) (ImportPreview, Issue) {
	out := ImportPreview{ID: v.ID, ExpiresAt: v.ExpiresAt, Profile: profileViewOf(v.Profile), Nodes: nodesOf(v.Profile), Groups: groupsOf(v.Profile)}
	out.Profile.SourceIDs, out.Profile.Selected = v.SourceIDs, v.Selected
	for i, c := range v.Changes {
		d := ImportDelta{Added: c.Added, Kept: c.Kept, Removed: c.Removed, Duplicates: c.Duplicates, Unsupported: c.Unsupported, InvalidReferences: c.InvalidReferences}
		if i < len(v.Rejected) {
			for _, entry := range v.Rejected[i] {
				d.Rejected = append(d.Rejected, ImportRejection(entry))
			}
		}
		out.Changes = append(out.Changes, d)
	}
	if p.Code != "" {
		out.ID = ""
	}
	return out, p
}
func (s *ManagedService) PreviewImport(ctx context.Context, r ManagedRequest, inputs []ImportInput) ManagedResult[ImportPreview] {
	return managedCall(s, r, func(m *ManagedCoordinator) (ImportPreview, Issue) {
		if len(inputs) > catalog.MaxProfiles {
			return ImportPreview{}, managedIssue("input_limit")
		}
		in := make([]ManagedInput, len(inputs))
		for i, v := range inputs {
			if len(v.Text) > catalog.MaxBytes {
				return ImportPreview{}, managedIssue("input_limit")
			}
			in[i].Options = importer.Options{Format: v.Format, Name: v.Name, Subscription: v.Subscription, UpdateProfile: v.UpdateProfile, NodesOnly: v.NodesOnly, ValidOnly: v.ValidOnly}
			if v.Text != "" {
				in[i].Data = []byte(v.Text)
			}
		}
		return importView(m.PreviewImport(ctx, r.cursor(), in...))
	})
}
func (s *ManagedService) PreviewUpdate(ctx context.Context, r ManagedRequest, profileID string, pasted map[string]string) ManagedResult[ImportPreview] {
	return managedCall(s, r, func(m *ManagedCoordinator) (ImportPreview, Issue) {
		if profileID == "" {
			return ImportPreview{}, managedIssue("invalid_reference")
		}
		return importView(m.previewSources(ctx, r.cursor(), profileID, nil, pasted))
	})
}
func (s *ManagedService) CommitImport(ctx context.Context, r ManagedRequest, previewID string) ManagedResult[bool] {
	return managedChange(s, r, func(m *ManagedCoordinator) Issue { return m.commitCandidate(ctx, r.cursor(), previewID, "import") })
}
func (s *ManagedService) CommitUpdate(ctx context.Context, r ManagedRequest, previewID string) ManagedResult[bool] {
	return managedChange(s, r, func(m *ManagedCoordinator) Issue { return m.commitCandidate(ctx, r.cursor(), previewID, "update") })
}

// All reads use a detached, validated graph. Never marshal the graph itself.
func readManaged[T any](s *ManagedService, r ManagedRequest, project func(catalog.Snapshot) (T, Issue)) ManagedResult[T] {
	return managedRead(s, r, func(m *ManagedCoordinator) (T, Issue) {
		var zero T
		if m.store == nil {
			return zero, managedIssue("storage_unavailable")
		}
		a, err := m.store.Load()
		if err != nil {
			return zero, managedStorageIssue(err)
		}
		if a.Validate() != nil {
			return zero, managedIssue("integrity_failed")
		}
		if a.Revision != r.ExpectedRevision {
			return zero, managedIssue("revision_conflict")
		}
		return project(a)
	})
}

func (s *ManagedService) Sources(r ManagedRequest) ManagedResult[[]SourceView] {
	return readManaged(s, r, func(a catalog.Snapshot) ([]SourceView, Issue) {
		out := make([]SourceView, len(a.Sources))
		for i, src := range a.Sources {
			v := SourceView{ID: src.ID, Kind: src.Kind, Label: fmt.Sprintf("来源 %d", i+1), Updated: src.Updated}
			for _, p := range a.Profiles {
				if slices.Contains(p.SourceIDs, src.ID) {
					v.ProfileIDs = append(v.ProfileIDs, p.ID)
				}
			}
			out[i] = v
		}
		return out, Issue{}
	})
}

// CatalogLinks is an explicit local display read. Keep these values out of
// shared node lists, general snapshots, errors and diagnostic exports.
func (s *ManagedService) CatalogLinks(r ManagedRequest, profileID, previewID string) ManagedResult[map[string]string] {
	project := func(a catalog.Snapshot) (map[string]string, Issue) {
		links := make(map[string]string)
		if profileID == "" {
			for _, src := range a.Sources {
				links[src.ID] = src.Locator
			}
			return links, Issue{}
		}
		i := profileIndex(a, profileID)
		if i < 0 {
			return nil, managedIssue("invalid_reference")
		}
		profile := a.Profiles[i]
		for _, src := range a.Sources {
			if slices.Contains(profile.SourceIDs, src.ID) {
				links[src.ID] = src.Locator
			}
		}
		for _, node := range profile.Nodes {
			if node.ShareLink != "" {
				links[node.ID] = node.ShareLink
			}
		}
		return links, Issue{}
	}
	if previewID == "" {
		return readManaged(s, r, project)
	}
	return managedRead(s, r, func(m *ManagedCoordinator) (map[string]string, Issue) {
		now := m.opts.Now()
		m.mu.Lock()
		defer m.mu.Unlock()
		p := m.preview
		if p == nil || p.id != previewID || p.cursor != r.cursor() || !p.accepts("save") ||
			profileID == "" || p.importProfile != profileID || !now.Before(p.expires) || now.Before(p.expires.Add(-time.Minute)) {
			return nil, managedIssue("preview_expired")
		}
		return project(*p.candidate)
	})
}

func profileList(a catalog.Snapshot) []ProfileView {
	out := make([]ProfileView, len(a.Profiles))
	for i, p := range a.View().Profiles {
		out[i] = profileViewOf(p)
		out[i].SourceIDs = a.Profiles[i].SourceIDs
		out[i].Selected = p.ID == a.Active.ProfileID
	}
	return out
}
func (s *ManagedService) Profiles(r ManagedRequest) ManagedResult[[]ProfileView] {
	return readManaged(s, r, func(a catalog.Snapshot) ([]ProfileView, Issue) { return profileList(a), Issue{} })
}
func (s *ManagedService) Profile(r ManagedRequest, profileID string) ManagedResult[ProfileView] {
	return readManaged(s, r, func(a catalog.Snapshot) (ProfileView, Issue) {
		if i := profileIndex(a, profileID); i >= 0 {
			return profileList(a)[i], Issue{}
		}
		return ProfileView{}, managedIssue("invalid_reference")
	})
}
func (s *ManagedService) Nodes(r ManagedRequest, profileID string) ManagedResult[[]NodeView] {
	return readManaged(s, r, func(a catalog.Snapshot) ([]NodeView, Issue) {
		if i := profileIndex(a, profileID); i >= 0 {
			return nodesOf(a.View().Profiles[i]), Issue{}
		}
		return nil, managedIssue("invalid_reference")
	})
}
func (s *ManagedService) Groups(r ManagedRequest, profileID string) ManagedResult[[]GroupView] {
	return readManaged(s, r, func(a catalog.Snapshot) ([]GroupView, Issue) {
		if i := profileIndex(a, profileID); i >= 0 {
			return groupsOf(a.View().Profiles[i]), Issue{}
		}
		return nil, managedIssue("invalid_reference")
	})
}

func editManaged(ctx context.Context, s *ManagedService, r ManagedRequest, edit func(*catalog.Snapshot) Issue) ManagedResult[bool] {
	return managedChange(s, r, func(m *ManagedCoordinator) (issue Issue) {
		j, p := m.begin(ctx, r.cursor(), "edit")
		if p.Code != "" {
			return p
		}
		defer m.finish(j, &issue)
		a, p := m.loadManaged(j)
		if p.Code != "" {
			return p
		}
		a.Revision++
		if p = edit(&a); p.Code != "" {
			return p
		}
		if e := a.Validate(); e != nil {
			return managedIssue(e.Code)
		}
		return m.saveManaged(j, a)
	})
}
func (s *ManagedService) RemoveSource(ctx context.Context, r ManagedRequest, sourceID string) ManagedResult[bool] {
	return editManaged(ctx, s, r, func(a *catalog.Snapshot) Issue {
		for _, p := range a.Profiles {
			if slices.Contains(p.SourceIDs, sourceID) {
				return managedIssue("source_conflict")
			}
		}
		i := slices.IndexFunc(a.Sources, func(src catalog.Source) bool { return src.ID == sourceID })
		if i < 0 {
			return managedIssue("invalid_reference")
		}
		a.Sources = slices.Delete(a.Sources, i, i+1)
		return Issue{}
	})
}
func (s *ManagedService) SaveProfile(ctx context.Context, r ManagedRequest, profileID, name, preference string) ManagedResult[bool] {
	return editManaged(ctx, s, r, func(a *catalog.Snapshot) Issue {
		i := profileIndex(*a, profileID)
		if i < 0 {
			return managedIssue("invalid_reference")
		}
		p := &a.Profiles[i]
		if catalog.ForKind(p.FormatLock)&catalog.ForKind(preference) == 0 {
			return managedIssue("engine_conflict")
		}
		if name != "" {
			p.Name = name
		}
		p.Preference, p.Revision = preference, a.Revision
		return Issue{}
	})
}

type GroupInput struct {
	ProfileID string   `json:"profileId"`
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	Members   []string `json:"members"`
	Selected  string   `json:"selected"`
}

func (s *ManagedService) SaveGroup(ctx context.Context, r ManagedRequest, input GroupInput) ManagedResult[bool] {
	return editManaged(ctx, s, r, func(a *catalog.Snapshot) Issue {
		i := profileIndex(*a, input.ProfileID)
		if i < 0 {
			return managedIssue("invalid_reference")
		}
		p := &a.Profiles[i]
		if input.ID == "" {
			input.ID = catalog.NewID()
			p.Groups = append(p.Groups, catalog.Group{ID: input.ID, Name: "本地分组"})
		}
		g := slices.IndexFunc(p.Groups, func(v catalog.Group) bool { return v.ID == input.ID })
		if g < 0 || !slices.Contains(input.Members, input.Selected) {
			return managedIssue("invalid_reference")
		}
		if input.Name != "" {
			p.Groups[g].Name = input.Name
		}
		p.Groups[g].Members, p.Groups[g].Selected = slices.Clone(input.Members), input.Selected
		p.Revision = a.Revision
		return Issue{}
	})
}
func (s *ManagedService) SelectNode(ctx context.Context, r ManagedRequest, profileID, groupID, nodeID string) ManagedResult[bool] {
	return managedChange(s, r, func(m *ManagedCoordinator) Issue { return m.SelectNode(ctx, r.cursor(), profileID, groupID, nodeID) })
}
func (s *ManagedService) DeleteProfile(ctx context.Context, r ManagedRequest, profileID string) ManagedResult[bool] {
	return editManaged(ctx, s, r, func(a *catalog.Snapshot) Issue {
		i := profileIndex(*a, profileID)
		if i < 0 {
			return managedIssue("invalid_reference")
		}
		a.Profiles = slices.Delete(a.Profiles, i, i+1)
		if a.Active.ProfileID == profileID {
			a.Active.ProfileID = ""
		}
		return Issue{}
	})
}
