package importer

import (
	"bytes"
	"fmt"
	"slices"
	"time"

	"github.com/13266750/juejuncn_vpn/internal/catalog"
)

type Options struct {
	Format string
	Name   string
	// Empty means one-shot. An update may only reuse the saved locator.
	Subscription         string `json:"-"`
	UpdateProfile        string
	ValidOnly, NodesOnly bool
}

func (Options) GoString() string { return "[import options]" }
func (Options) String() string   { return "[import options]" }

type Changes struct{ Added, Kept, Removed, Duplicates, Unsupported, InvalidReferences int }
type Result struct {
	Changes          Changes
	Rejected         []Rejection
	View             catalog.ProfileView
	Warnings, Errors []catalog.Issue
	candidate        *catalog.Snapshot
}

func (Result) Format(f fmt.State, _ rune) { fmt.Fprint(f, "[import preview]") }

// Candidate never returns a partial graph on error, even if the caller
// edits the presentation fields. Saving it is a separate explicit operation.
func (r Result) Candidate() (catalog.Snapshot, bool) {
	if r.candidate == nil {
		return catalog.Snapshot{}, false
	}
	return r.candidate.Clone(), true
}

type parser struct {
	opts           Options
	result         Result
	profile        catalog.Profile
	old            *catalog.Profile
	source         string
	names          map[string]string
	existing, seen map[catalog.Connection]string
	groups         map[string]catalog.Group
	entries        int
}

func (p *parser) report(e *catalog.Issue, section string, index int, warn bool) {
	if e == nil {
		return
	}
	i := *e
	i.Section = section
	i.Index = index
	if warn {
		p.result.Warnings = append(p.result.Warnings, i)
	} else {
		p.result.Errors = append(p.result.Errors, i)
	}
}
func (p *parser) warn(field, hint string) {
	p.report(issue("client_policy", field, hint), "profile", 0, true)
}
func (p *parser) register(name, id string) *catalog.Issue {
	if !catalog.Text(name, 128) {
		return invalid("name")
	}
	if _, exists := p.names[name]; exists {
		return invalid("duplicate_tag")
	}
	p.names[name] = id
	return nil
}
func (p *parser) add(n catalog.Node, index int, e *catalog.Issue) {
	n.Normalize()
	if e == nil {
		e = n.Check()
	}
	if e == nil && n.Engines()&catalog.ForKind(p.profile.FormatLock) == 0 {
		e = unsupported("protocol")
	}
	if e == nil && n.Alias == "" && p.opts.Format == catalog.Links {
		n.Alias = fmt.Sprintf("节点 %d", index)
	}
	if e == nil && !catalog.Text(n.Alias, 128) {
		e = invalid("name")
	}
	if e != nil {
		p.result.Changes.Unsupported++
		p.result.Rejected = append(p.result.Rejected, rejection(n, index, *e))
		partial := p.opts.ValidOnly && e.Code != "unsafe_input" && e.Code != "input_limit" && e.Field != "duplicate_tag"
		p.report(e, "node", index, partial)
		return
	}
	id, dup := p.seen[n.Connection]
	if !dup {
		id = p.existing[n.Connection]
		if id == "" {
			id = catalog.NewID()
			p.result.Changes.Added++
		} else {
			p.result.Changes.Kept++
		}
		p.seen[n.Connection] = id
		n.ID = id
		n.SourceID = p.source
		p.profile.Nodes = append(p.profile.Nodes, n)
	} else {
		p.result.Changes.Duplicates++
	}
	if p.opts.Format != catalog.Links {
		p.report(p.register(n.Alias, id), "node", index, false)
	}
}
func (p *parser) missing(section, field string, i int) {
	p.result.Changes.InvalidReferences++
	p.report(issue("invalid_reference", field, "引用或原选择已失效，请重新指定目标。"), section, i, false)
}

func (p *parser) group(name string, names []string, selected string, index int, implicit bool) {
	if len(names) == 0 {
		p.missing("group", "members", index)
		return
	}
	g := catalog.Group{ID: catalog.NewID(), Name: name}
	ids := map[string]bool{}
	for _, n := range p.profile.Nodes {
		ids[n.ID] = true
	}
	seen := map[string]bool{}
	for _, key := range names {
		id := p.names[key]
		if implicit {
			id = key
		}
		if !ids[id] {
			p.missing("group", "members", index)
			return
		}
		if !seen[id] {
			g.Members = append(g.Members, id)
			seen[id] = true
		}
	}
	g.Selected = g.Members[0]
	if selected != "" {
		g.Selected = p.names[selected]
		if !seen[g.Selected] {
			p.missing("group", "default", index)
			return
		}
	}
	if orig, ok := p.groups[name]; ok {
		g.ID = orig.ID
		if !seen[orig.Selected] {
			p.missing("group", "selected", index)
			return
		}
		g.Selected = orig.Selected
	}
	if !implicit {
		if err := p.register(name, g.ID); err != nil {
			p.report(err, "group", index, false)
			return
		}
	}
	p.profile.Groups = append(p.profile.Groups, g)
}
func (p *parser) defaultGroup() {
	var members []string
	for _, n := range p.profile.Nodes {
		members = append(members, n.ID)
	}
	p.group("默认选择", members, "", 1, true)
}
func (p *parser) rule(kind, value, target string, index int) {
	if target == "" {
		p.missing("rule", "target", index)
		return
	}
	normalized, ok := catalog.NormalizeRule(kind, value)
	if !ok {
		p.report(invalid("match"), "rule", index, false)
		return
	}
	if len(p.profile.Routes.Rules) >= catalog.MaxRules {
		p.report(limit("rules"), "rule", index, false)
		return
	}
	p.profile.Routes.Rules = append(p.profile.Routes.Rules, catalog.Rule{Match: kind, Value: normalized, Target: target})
}

func Preview(base catalog.Snapshot, data []byte, opts Options) Result {
	fail := func(e *catalog.Issue) Result { return Result{Errors: []catalog.Issue{*e}} }
	if e := input(data); e != nil {
		return fail(e)
	}
	if err := base.Validate(); err != nil {
		return fail(err)
	}
	lock := catalog.FormatLock(opts.Format)
	if lock == "" {
		return fail(issue("format_required", "format", "请明确选择来源格式。"))
	}
	if opts.NodesOnly && (opts.Format != catalog.Clash || opts.UpdateProfile != "") || opts.ValidOnly && lock != catalog.Auto {
		return fail(unsupported("options"))
	}
	next := base.Clone()
	next.Revision++
	if opts.Name == "" {
		opts.Name = "导入配置"
	}
	if !catalog.Text(opts.Name, 128) {
		return fail(invalid("name"))
	}
	p := &parser{opts: opts, names: map[string]string{}, existing: map[catalog.Connection]string{}, seen: map[catalog.Connection]string{}, groups: map[string]catalog.Group{}}
	p.profile = catalog.Profile{ID: catalog.NewID(), Name: opts.Name, Kind: opts.Format, Revision: next.Revision,
		FormatLock: lock, Preference: catalog.Auto, DNS: "system", Routes: catalog.RouteSet{ID: catalog.NewID(), Revision: next.Revision}}
	at := len(next.Profiles)
	if opts.UpdateProfile != "" {
		at = slices.IndexFunc(base.Profiles, func(v catalog.Profile) bool { return v.ID == opts.UpdateProfile })
		if at < 0 {
			return fail(invalid("profile"))
		}
		old := &base.Profiles[at]
		if old.Kind != opts.Format || len(old.SourceIDs) > 1 {
			return fail(unsupported("format"))
		}
		p.old = old
		p.profile.ID, p.profile.Name, p.profile.Preference, p.profile.LastGoodKind, p.profile.Routes.ID = old.ID, old.Name, old.Preference, old.LastGoodKind, old.Routes.ID
		for _, n := range old.Nodes {
			p.existing[n.Connection] = n.ID
		}
		for _, g := range old.Groups {
			p.groups[g.Name] = g
		}
		if len(old.SourceIDs) == 1 {
			p.source = old.SourceIDs[0]
			for i := range next.Sources {
				src := &next.Sources[i]
				if src.ID != p.source {
					continue
				}
				if src.Kind != opts.Format || opts.Subscription != "" && src.Locator != opts.Subscription {
					return fail(invalid("subscription"))
				}
				src.Revision = next.Revision
				src.Updated = time.Now().UTC()
			}
		} else if opts.Subscription != "" {
			return fail(unsupported("subscription"))
		}
	} else if opts.Subscription != "" {
		if !catalog.Locator(opts.Subscription) {
			return fail(unsafeField("subscription"))
		}
		p.source = catalog.NewID()
		next.Sources = append(next.Sources, catalog.Source{ID: p.source, Alias: opts.Name, Kind: opts.Format, Mode: "subscription", Locator: opts.Subscription, Parser: 1, Revision: next.Revision, Updated: time.Now().UTC(), Result: "ok"})
	}
	if p.source != "" {
		p.profile.SourceIDs = []string{p.source}
	}
	p.warn("dns", "使用系统解析，域名可能由本机解析。请只导入可信来源。")
	data = bytes.TrimSpace(data)
	var e *catalog.Issue
	switch opts.Format {
	case catalog.Links:
		e = p.links(data)
	case catalog.Clash:
		e = p.clash(data)
	case catalog.SingBox, catalog.Xray:
		e = p.native(data)
	}
	if e != nil {
		p.report(e, "document", 0, false)
	}
	if len(p.profile.Nodes) == 0 && len(p.result.Errors) == 0 {
		p.report(invalid("nodes"), "profile", 0, false)
	}
	if p.profile.Routes.Final == "" && len(p.result.Errors) == 0 {
		p.missing("route", "final", 0)
	}
	if p.old != nil {
		p.result.Changes.Removed = len(p.old.Nodes) - p.result.Changes.Kept
		p.checkUpdate()
	}
	if len(p.result.Errors) > 0 {
		return p.result
	}
	if at == len(next.Profiles) {
		next.Profiles = append(next.Profiles, p.profile)
	} else {
		next.Profiles[at] = p.profile
	}
	if next.Active.ProfileID == "" {
		next.Active.ProfileID = p.profile.ID
	}
	if err := next.Validate(); err != nil {
		p.report(err, err.Section, err.Index, false)
		return p.result
	}
	p.result.View = next.View().Profiles[at]
	p.result.candidate = &next
	return p.result
}

// Never substitute another reachable node for a removed selection or rule.
func (p *parser) checkUpdate() {
	valid := map[string]bool{catalog.Direct: true, catalog.Reject: true}
	for _, n := range p.profile.Nodes {
		valid[n.ID] = true
	}
	for _, g := range p.profile.Groups {
		valid[g.ID] = true
	}
	for i, g := range p.old.Groups {
		if !valid[g.ID] || !valid[g.Selected] {
			p.missing("group", "selected", i+1)
		}
	}
	if !valid[p.old.Routes.Final] {
		p.missing("route", "final", 0)
	}
	for i, r := range p.old.Routes.Rules {
		if !valid[r.Target] {
			p.missing("rule", "target", i+1)
		}
	}
}
