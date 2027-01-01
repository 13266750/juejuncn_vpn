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
	// Only set after independent ownership proof for ALL present objects.
	// A matching interface name alone is never evidence.
	Owner                                                string
	Elevated, DriverReady, Protected                     bool
	OtherTun, RouteConflict, DNSConflict, UnsafeListener bool
}

func (s Snapshot) Conflict() bool {
	return s.OtherTun || s.RouteConflict || s.DNSConflict || s.UnsafeListener
}

type Adapter interface {
	// Inspect is read only. When generation is supplied, also verify that
	// the supervised process created the changes before returning Owner.
	Inspect(ctx context.Context, target Target, generation string) (Snapshot, error)
	// Recheck ownership, baseline and exact expected identities at the
	// point of mutation, stopping on any change. No broad reset is allowed.
	RemoveOwned(ctx context.Context, target Target, expected Snapshot) error
}

// Native deliberately has no approved driver/provenance implementation yet.
// Even adding a release approval cannot enable an unverified privileged path.
type Native struct{}

func (Native) Inspect(context.Context, Target, string) (Snapshot, error) {
	return Snapshot{Elevated: elevated()}, nil
}

func (Native) RemoveOwned(context.Context, Target, Snapshot) error {
	return errors.ErrUnsupported
}
