// Package tun defines the trusted OS boundary for a managed TUN attempt.
// It has no elevation, installer, shell or arbitrary network-setting API.
package tun

import (
	"context"
	"errors"
)

type Target struct {
	Operation, Name string
}

// Baseline holds nonzero, stable identity/change markers for the physical
// uplink and relevant routes and DNS settings, excluding the attempt itself.
// Adapters must reject incomplete observations and ambiguous differences.
type Baseline struct {
	Uplink, Routes, DNS uint64
}

func (b Baseline) Valid() bool { return b.Uplink != 0 && b.Routes != 0 && b.DNS != 0 }

// Objects describes the exact interface, dual-stack route sets and DNS change.
// Zero means absent. Identity must cover content and replacement, not just an
// interface index, alias or destination prefix that another process can reuse.
type Objects struct {
	Interface, IPv4, IPv6, DNS uint64
}

func (o Objects) Complete() bool {
	return o.Interface != 0 && o.IPv4 != 0 && o.IPv6 != 0 && o.DNS != 0
}

func (o Objects) SubsetOf(p Objects) bool {
	return (o.Interface == 0 || o.Interface == p.Interface) && (o.IPv4 == 0 || o.IPv4 == p.IPv4) &&
		(o.IPv6 == 0 || o.IPv6 == p.IPv6) && (o.DNS == 0 || o.DNS == p.DNS)
}

type Snapshot struct {
	Baseline Baseline
	Present  Objects
	// OwnershipReady requires an independent source linking changes to a
	// supervised generation. Proven contains only identities it attests to.
	// Enumerating the interface, routes and DNS cannot supply such a link.
	OwnershipReady bool
	Proven         Objects
	// Only set after independent ownership proof for ALL present objects.
	// A matching interface name alone is never evidence.
	Owner                                                string
	Elevated, DriverReady, Protected                     bool
	OtherTun, RouteConflict, DNSConflict, UnsafeListener bool
}

func (s Snapshot) Conflict() bool {
	return s.OtherTun || s.RouteConflict || s.DNSConflict || s.UnsafeListener
}

// Proves checks each surviving object against both the recorded identity
// and fresh independent evidence. A matching operation alone is insufficient.
func (s Snapshot) Proves(operation string, recorded Objects) bool {
	return s.OwnershipReady && operation != "" && s.Owner == operation &&
		recorded.Complete() && s.Present != (Objects{}) &&
		s.Present == s.Proven && s.Present.SubsetOf(recorded)
}

type Adapter interface {
	// Inspect is read only. When generation is supplied, also verify that
	// the supervised process created the changes before returning Owner.
	Inspect(ctx context.Context, target Target, generation string) (Snapshot, error)
	// Recheck ownership, baseline and exact expected identities at the
	// point of mutation, stopping on any change. No broad reset is allowed.
	RemoveOwned(ctx context.Context, target Target, expected Snapshot) error
}

// Native accepts only host-resolved inputs. CheckCore visits the pinned
// program and its dependencies. Missing inputs can never pass protection.
type Native struct {
	ManagedRoot string
	CheckCore   func(context.Context, func(string) bool) bool
}

func (n Native) Inspect(ctx context.Context, target Target, _ string) (Snapshot, error) {
	if err := ctx.Err(); err != nil {
		return Snapshot{}, err
	}
	s := n.inspect(ctx, target)
	// There is no native generation-to-object witness. Neither the caller's
	// generation nor a matching alias can confer ownership or authorize writes.
	return s, ctx.Err()
}

func (Native) RemoveOwned(context.Context, Target, Snapshot) error {
	return errors.ErrUnsupported
}
