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

// DriverState describes a read-only SCM check. The zero value means that
// inspection did not run. Only DriverRunning passes the driver gate.
type DriverState string

const (
	DriverUnknown     DriverState = "query_failed"
	DriverAbsent      DriverState = "absent"
	DriverWrongType   DriverState = "wrong_type"
	DriverInactive    DriverState = "inactive"
	DriverUntrusted   DriverState = "image_unverified"
	DriverSharedImage DriverState = "image_multiple_links"
	DriverRunning     DriverState = "running_protected"
)

// Observation is diagnostic only. An alias can be reopened by the core.
// Neither a route lookup nor the presence of DNS settings demonstrates
// packet delivery or identifies the process which created an object.
type Observation struct {
	Default4, Default6               bool
	Candidate, Up, DNS               bool
	Route4, Route6, Chosen4, Chosen6 bool
}

// TrafficProof must attest to actual IPv4 and IPv6 traffic on the exact
// verified interface for this supervised generation. It is transient and
// must never confer ownership or be used to authorize removal.
type TrafficProof struct {
	Generation string
	Objects    Objects
	IPv4, IPv6 bool
}

func (p TrafficProof) Valid(generation string, owned Objects) bool {
	return generation != "" && p.Generation == generation && owned.Complete() &&
		p.Objects == owned && p.IPv4 && p.IPv6
}

type Snapshot struct {
	Baseline Baseline
	Present  Objects
	Driver   DriverState
	Observed Observation
	Traffic  TrafficProof
	// OwnershipReady requires an independent source linking changes to a
	// supervised generation. Proven contains only identities it attests to.
	// Enumerating the interface, routes and DNS cannot supply such a link.
	OwnershipReady bool
	Proven         Objects
	// CreatorGeneration is transient. Only an independent witness of the
	// creator of every proven object may set it during supervised readback.
	// Later cleanup uses the durable operation and exact recorded identities.
	CreatorGeneration string
	// Only set after independent ownership proof for ALL present objects.
	// A matching interface name alone is never evidence.
	Owner                                                string
	Elevated, Protected                                  bool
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

// ProvesCreation additionally requires the creator to be this supervised
// process. Traffic on the same interface cannot attest to its creation.
func (s Snapshot) ProvesCreation(operation, generation string) bool {
	return generation != "" && s.CreatorGeneration == generation && s.Proves(operation, s.Present)
}

type Adapter interface {
	// Inspect is read only. When generation is supplied, also verify that
	// the supervised process created the changes before returning CreatorGeneration,
	// and separately attest to both traffic families in Traffic.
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
