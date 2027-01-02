package host

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/13266750/juejuncn_vpn/internal/catalog"
	"github.com/13266750/juejuncn_vpn/internal/importer"
)

// ManagedInput is transient. For new subscriptions the caller may supply
// already acquired bytes or leave Data nil to use the injected transport.
type ManagedInput struct {
	Options importer.Options `json:"-"`
	Data    []byte           `json:"-"`
}

func (ManagedInput) Format(f fmt.State, _ rune) { fmt.Fprint(f, "[managed input]") }

type ManagedImportPreview struct {
	ID        string
	ExpiresAt time.Time
	Changes   []importer.Changes
	Rejected  [][]importer.Rejection
	Profile   catalog.ProfileView
	SourceIDs []string
	Selected  bool
}

func profileIndex(s catalog.Snapshot, id string) int {
	return slices.IndexFunc(s.Profiles, func(p catalog.Profile) bool { return p.ID == id })
}

func (m *ManagedCoordinator) loadManaged(j *managedJob) (catalog.Snapshot, Issue) {
	s, err := m.store.Load()
	if err != nil {
		return catalog.Snapshot{}, managedStorageIssue(err)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if p := m.checkLocked(j); p.Code != "" {
		return catalog.Snapshot{}, p
	}
	if s.Revision != j.cursor.Revision {
		return catalog.Snapshot{}, managedIssue("revision_conflict")
	}
	// Persist this pin on the next catalog write, without making a launch
	// manufacture a new user revision.
	s.Active.LastGoodRevision = m.lastGood.Revision
	if i := profileIndex(s, m.lastGood.ProfileID); i >= 0 {
		s.Profiles[i].LastGoodKind = string(m.lastGood.Kind)
	}
	return s, Issue{}
}

// CatalogView projects the detached graph, never locations or authentication.
func (m *ManagedCoordinator) CatalogView() (catalog.View, Issue) {
	if m.store == nil {
		return catalog.View{}, m.Snapshot().Recovery
	}
	s, err := m.store.Load()
	if err != nil {
		return catalog.View{}, managedStorageIssue(err)
	}
	m.mu.Lock()
	if s.Revision != m.cursor.Revision {
		m.mu.Unlock()
		return catalog.View{}, managedIssue("revision_conflict")
	}
	s.Active.LastGoodRevision = m.lastGood.Revision
	m.mu.Unlock()
	return s.View(), Issue{}
}

func (m *ManagedCoordinator) PreviewImport(ctx context.Context, cursor ManagedCursor, inputs ...ManagedInput) (ManagedImportPreview, Issue) {
	return m.previewSources(ctx, cursor, "", inputs, nil)
}

// PreviewUpdate accepts only a saved profile ID. Locators, formats and the
// complete required set come from the same starting revision.
func (m *ManagedCoordinator) PreviewUpdate(ctx context.Context, cursor ManagedCursor, profileID string) (ManagedImportPreview, Issue) {
	if profileID == "" {
		return ManagedImportPreview{}, managedIssue("invalid_reference")
	}
	return m.previewSources(ctx, cursor, profileID, nil, nil)
}

func (m *ManagedCoordinator) previewSources(ctx context.Context, cursor ManagedCursor, update string, inputs []ManagedInput, pasted map[string]string) (out ManagedImportPreview, issue Issue) {
	j, p := m.begin(ctx, cursor, "import")
	if p.Code != "" {
		return out, p
	}
	defer m.finish(j, &issue)
	base, p := m.loadManaged(j)
	if p.Code != "" {
		return out, p
	}
	var sources []catalog.Source
	if len(inputs) > catalog.MaxProfiles {
		return out, managedIssue("input_limit")
	}
	// A late transport may outlive this call. Never retain a caller-owned
	// variadic slice whose elements may be reused by the next request.
	inputs = slices.Clone(inputs)
	if update != "" {
		i := profileIndex(base, update)
		if i < 0 || len(base.Profiles[i].SourceIDs) == 0 {
			return out, managedIssue("invalid_reference")
		}
		if len(pasted) != 0 && len(pasted) != len(base.Profiles[i].SourceIDs) {
			return out, managedIssue("source_conflict")
		}
		for _, id := range base.Profiles[i].SourceIDs {
			n := slices.IndexFunc(base.Sources, func(src catalog.Source) bool { return src.ID == id })
			if n < 0 {
				return out, managedIssue("invalid_reference")
			}
			src := base.Sources[n]
			if src.Result == "missing" {
				return out, managedIssue("credentials_missing")
			}
			sources = append(sources, src)
			in := ManagedInput{Options: importer.Options{Format: src.Kind, Name: src.Alias, Subscription: src.Locator}}
			if len(pasted) != 0 {
				if pasted[id] == "" || len(pasted[id]) > catalog.MaxBytes {
					return out, managedIssue("input_limit")
				}
				in.Data = []byte(pasted[id])
			}
			inputs = append(inputs, in)
		}
		if len(inputs) == 1 {
			inputs[0].Options.UpdateProfile = update
		}
	} else {
		for _, in := range inputs {
			o := in.Options
			if o.UpdateProfile != "" {
				i := profileIndex(base, o.UpdateProfile)
				if len(inputs) != 1 || i < 0 || len(base.Profiles[i].SourceIDs) != 0 || o.Subscription != "" {
					return out, managedIssue("source_conflict")
				}
			}
			sources = append(sources, catalog.Source{Kind: o.Format, Locator: o.Subscription, Mode: "subscription"})
		}
	}
	if len(inputs) == 0 {
		return out, managedIssue("input_limit")
	}
	seen := make(map[string]bool)
	for _, in := range inputs {
		o := in.Options
		if len(in.Data) > catalog.MaxBytes {
			return out, managedIssue("input_limit")
		}
		if o.Subscription != "" && !catalog.Locator(o.Subscription) {
			return out, managedIssue("unsafe_input")
		}
		if catalog.FormatLock(o.Format) == "" {
			return out, managedIssue("format_required")
		}
		if seen[o.Subscription] || len(inputs) > 1 && (o.Subscription == "" || catalog.FormatLock(o.Format) != catalog.Auto) {
			return out, managedIssue("source_conflict")
		}
		seen[o.Subscription] = true
	}

	// Fetch in parallel, parse on this goroutine. Late transports cannot
	// publish results or retain the host operation slot after cancellation.
	ctx, cancel := context.WithTimeout(j.ctx, 30*time.Second)
	defer cancel()
	type fetched struct {
		index int
		data  []byte
		err   error
	}
	queue := make(chan int, len(inputs))
	results := make(chan fetched)
	for i := range inputs {
		queue <- i
	}
	close(queue)
	fetch := m.opts.Fetch
	for range min(4, len(inputs)) {
		go func() {
			for i := range queue {
				if ctx.Err() != nil {
					return
				}
				f := fetched{index: i, data: inputs[i].Data}
				if f.data == nil && sources[i].Locator != "" {
					if fetch == nil {
						f.err = errors.New("source_unavailable")
					} else {
						f.data, f.err = fetch(ctx, sources[i])
					}
				}
				select {
				case results <- f:
				case <-ctx.Done():
					return
				}
			}
		}()
	}

	parts := make([]catalog.Snapshot, len(inputs))
	out.Changes = make([]importer.Changes, len(inputs))
	out.Rejected = make([][]importer.Rejection, len(inputs))
	total := 0
	var failed Issue
	for range inputs {
		var f fetched
		select {
		case <-ctx.Done():
			return out, managedIssue("source_timeout")
		case f = <-results:
		}
		if errors.Is(f.err, context.DeadlineExceeded) || ctx.Err() != nil {
			return out, managedIssue("source_timeout")
		}
		if f.err != nil {
			if status, ok := f.err.(sourceStatus); ok {
				issue := managedIssue(status.Error())
				issue.Status = int(status)
				return out, issue
			}
			if failure, ok := f.err.(sourceFailure); ok {
				return out, managedIssue(string(failure))
			}
			return out, managedIssue("source_unavailable")
		}
		b := base
		if len(inputs) > 1 {
			b = catalog.Empty()
		}
		r := importer.Preview(b, f.data, inputs[f.index].Options)
		out.Changes[f.index] = r.Changes
		total += len(r.Rejected) + len(r.View.Nodes)
		if total > catalog.MaxNodes {
			return out, managedIssue("catalog_limit")
		}
		out.Rejected[f.index] = r.Rejected
		part, ok := r.Candidate()
		if !ok {
			// Collect all source diagnostics without publishing any partial graph.
			if failed.Code == "" {
				switch {
				case r.Changes.InvalidReferences > 0:
					failed = managedIssue("invalid_reference")
				case len(r.Errors) > 0:
					failed = managedIssue(r.Errors[0].Code)
				default:
					failed = managedIssue("config_invalid")
				}
			}
			continue
		}
		if len(inputs) > 1 && !mergeableSource(part.Profiles[0], r.Warnings) {
			return out, managedIssue("source_conflict")
		}
		parts[f.index] = part
	}
	if failed.Code != "" {
		return out, failed
	}
	next := parts[0]
	at := len(next.Profiles) - 1
	if len(parts) > 1 {
		next, at, p = mergeSources(base, update, parts, out.Changes)
		if p.Code != "" {
			return out, p
		}
	} else if id := inputs[0].Options.UpdateProfile; id != "" {
		at = profileIndex(next, id)
	}
	out.Profile = next.View().Profiles[at]
	out.SourceIDs = slices.Clone(next.Profiles[at].SourceIDs)
	out.Selected = next.Active.ProfileID == out.Profile.ID
	out.ID, out.ExpiresAt = j.id, m.opts.Now().Add(time.Minute)
	action := "import"
	if update != "" {
		action = "update"
	}
	return out, m.publish(j, &managedPreview{expires: out.ExpiresAt, candidate: &next, importProfile: out.Profile.ID, action: action})
}

// A merged subscription is a single local selector. Refuse to flatten a
// source's routing or named selectors. Native profiles always stand alone.
func mergeableSource(p catalog.Profile, warnings []catalog.Issue) bool {
	if len(p.Groups) != 1 || p.Groups[0].Name != "默认选择" || p.Routes.Final != p.Groups[0].ID ||
		len(p.Groups[0].Members) != len(p.Nodes) || len(p.Routes.Rules) != 0 {
		return false
	}
	for i, n := range p.Nodes {
		if n.ID != p.Groups[0].Members[i] {
			return false
		}
	}
	return p.Kind == catalog.Links || slices.ContainsFunc(warnings, func(w catalog.Issue) bool {
		return w.Field == "final" || w.Field == "nodes_only"
	})
}

func mergeSources(base catalog.Snapshot, update string, parts []catalog.Snapshot, changes []importer.Changes) (catalog.Snapshot, int, Issue) {
	next := base.Clone()
	next.Revision++
	at := len(next.Profiles)
	p := parts[0].Profiles[0]
	var prior []catalog.Node
	if update != "" {
		at = profileIndex(next, update)
		p = next.Profiles[at]
		if len(p.Groups) != 1 || len(p.Groups[0].Members) != len(p.Nodes) {
			return catalog.Snapshot{}, 0, managedIssue("source_conflict")
		}
		prior = p.Nodes
	}
	p.Revision, p.Routes.Revision = next.Revision, next.Revision
	ids := p.SourceIDs
	p.Nodes, p.SourceIDs, p.Groups[0].Members = nil, nil, nil
	keep := map[string]bool{catalog.Direct: true, catalog.Reject: true, p.Groups[0].ID: true}
	for i, part := range parts {
		src := part.Sources[0]
		old := make(map[catalog.Connection]string)
		if update == "" {
			src.Revision = next.Revision
			next.Sources = append(next.Sources, src)
		} else {
			src.ID = ids[i]
			n := slices.IndexFunc(next.Sources, func(x catalog.Source) bool { return x.ID == src.ID })
			next.Sources[n].Revision, next.Sources[n].Updated = next.Revision, src.Updated
			for _, node := range prior {
				if node.SourceID == src.ID {
					old[node.Connection] = node.ID
				}
			}
		}
		p.SourceIDs = append(p.SourceIDs, src.ID)
		for _, node := range part.Profiles[0].Nodes {
			node.SourceID = src.ID
			if id, ok := old[node.Connection]; ok {
				node.ID = id
				changes[i].Kept++
				changes[i].Added--
				delete(old, node.Connection)
			}
			p.Nodes = append(p.Nodes, node)
			p.Groups[0].Members = append(p.Groups[0].Members, node.ID)
			keep[node.ID] = true
		}
		changes[i].Removed = len(old)
	}
	if !keep[p.Groups[0].Selected] || !keep[p.Routes.Final] ||
		slices.ContainsFunc(p.Routes.Rules, func(r catalog.Rule) bool { return !keep[r.Target] }) {
		return catalog.Snapshot{}, 0, managedIssue("invalid_reference")
	}
	if update == "" {
		next.Profiles = append(next.Profiles, p)
		if next.Active.ProfileID == "" {
			next.Active.ProfileID = p.ID
		}
	} else {
		next.Profiles[at] = p
	}
	if e := next.Validate(); e != nil {
		return catalog.Snapshot{}, 0, managedIssue(e.Code)
	}
	return next, at, Issue{}
}

func (m *ManagedCoordinator) CommitImport(ctx context.Context, cursor ManagedCursor, id string) Issue {
	return m.commitCandidate(ctx, cursor, id, "save")
}

func (m *ManagedCoordinator) commitCandidate(ctx context.Context, cursor ManagedCursor, id, action string) (issue Issue) {
	j, p := m.begin(ctx, cursor, action)
	if p.Code != "" {
		return p
	}
	defer m.finish(j, &issue)
	preview, p := m.consume(j, id)
	if p.Code != "" {
		return p
	}
	return m.saveManaged(j, *preview.candidate)
}

// SelectNode only saves a candidate. An empty group/node pair selects the
// profile without changing its groups. Neither operation changes the process.
func (m *ManagedCoordinator) SelectNode(ctx context.Context, cursor ManagedCursor, profile, group, node string) (issue Issue) {
	j, p := m.begin(ctx, cursor, "save")
	if p.Code != "" {
		return p
	}
	defer m.finish(j, &issue)
	s, p := m.loadManaged(j)
	if p.Code != "" {
		return p
	}
	i := profileIndex(s, profile)
	if i < 0 {
		return managedIssue("invalid_reference")
	}
	if group != "" || node != "" {
		groups := s.Profiles[i].Groups
		g := slices.IndexFunc(groups, func(g catalog.Group) bool { return g.ID == group })
		if g < 0 || !slices.Contains(groups[g].Members, node) {
			return managedIssue("invalid_reference")
		}
		groups[g].Selected = node
	}
	s.Active.ProfileID = profile
	s.Revision++
	s.Profiles[i].Revision = s.Revision
	return m.saveManaged(j, s)
}

func (m *ManagedCoordinator) saveManaged(j *managedJob, s catalog.Snapshot) Issue {
	m.mu.Lock()
	p := m.checkLocked(j)
	if p.Code == "" {
		j.sealed = true
	}
	m.mu.Unlock()
	if p.Code != "" {
		return p
	}
	result, err := m.store.Save(s)
	if err != nil && !errors.Is(err, catalog.ErrUncertain) {
		return managedStorageIssue(err)
	}
	read, readErr := m.store.Load()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.invalidateLocked()
	if readErr == nil {
		m.cursor.Revision = read.Revision
		m.selection = selectionOf(read)
	}
	if err != nil || readErr != nil || read.Revision != s.Revision || result.Revision != s.Revision {
		m.recovery, m.frozen = managedIssue("commit_unconfirmed"), true
		return m.recovery
	}
	if result.CleanupWarning {
		m.problem = managedIssue("cleanup_pending")
	}
	return Issue{}
}
