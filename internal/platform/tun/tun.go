// Package tun defines the trusted OS boundary for a managed TUN attempt.
// It has no elevation, installer, shell or arbitrary network-setting API.
package tun

import (
	"context"
	"regexp"
)

type Target struct {
	Operation, Name string
	// Recorded is supplied only from an already verified durable transaction.
	Recorded Objects
}

var operationID = regexp.MustCompile(`^[A-Z2-7]{26}$`)

func (t Target) valid() bool {
	return operationID.MatchString(t.Operation) && t.Name == "JV-"+t.Operation[:12]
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
	// With no candidate, OwnershipReady means the baseline can be armed.
	// For an existing device, require a supervised delta or exact readback.
	OwnershipReady bool
	Proven         Objects
	// CreatorGeneration is transient and comes from the suspended child.
	// Later cleanup uses the durable operation and exact recorded identities.
	CreatorGeneration string
	// Only set after independent ownership proof for ALL present objects.
	// A matching interface name alone is never evidence.
	Owner                                                string
	Elevated, Protected                                  bool
	OtherTun, RouteConflict, DNSConflict, UnsafeListener bool
	device                                               deviceIdentity
}

type deviceIdentity struct {
	luid           uint64
	guid, instance string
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
	// Inspect never modifies network settings. Only a matching supervised
	// generation may trigger the separate dual-stack traffic probe.
	Inspect(ctx context.Context, target Target, generation string) (Snapshot, error)
	// Recheck ownership, baseline and exact expected identities at the
	// point of mutation, stopping on any change. No broad reset is allowed.
	RemoveOwned(ctx context.Context, target Target, expected Snapshot) error
}

// Native accepts only host-resolved inputs. CheckCore visits the pinned
// program and its dependencies. Missing inputs can never pass protection.
type Native struct {
	ManagedRoot, StateRoot string
	CheckCore              func(context.Context, func(string) bool) bool
	window                 creationWindow
}

// The coordinator serializes the window and journal under platformMu.
type creationWindow struct {
	target     Target
	baseline   Baseline
	generation string
}

func (s Snapshot) ready() bool {
	return s.Elevated && s.Protected && s.Driver == DriverRunning && s.Baseline.Valid() && !s.Conflict()
}

// Capture runs after CreateProcess with the job-bound primary thread still
// suspended. Recheck the prelaunch intent before letting any child code run.
func (n *Native) Capture(ctx context.Context, target Target, baseline Baseline, generation string) bool {
	n.window = creationWindow{}
	s, err := n.Inspect(ctx, target, "")
	if err != nil || generation == "" || target.Recorded != (Objects{}) || !s.ready() ||
		!s.OwnershipReady || s.Observed.Candidate || s.Present != (Objects{}) || s.Baseline != baseline {
		return false
	}
	n.window = creationWindow{target, baseline, generation}
	return true
}

func (w creationWindow) attribute(s Snapshot, target Target, generation string) Snapshot {
	if !target.valid() || !s.Elevated || !s.Protected || !s.Baseline.Valid() || s.Conflict() {
		return s
	}
	if !s.Observed.Candidate {
		s.OwnershipReady = s.Present == (Objects{}) && generation == "" && (s.Driver == DriverRunning || s.Driver == DriverInactive)
		return s
	}
	if !s.ready() || s.Present.Interface == 0 || (s.Observed.DNS && s.Present.DNS == 0) {
		return s
	}
	if generation == "" {
		if !target.Recorded.Complete() || !s.Present.SubsetOf(target.Recorded) || s.Observed.Up && !s.Present.Complete() {
			return s
		}
	} else {
		if !s.Present.Complete() || w.generation != generation || w.target != target || target.Recorded != (Objects{}) ||
			w.baseline != s.Baseline || !s.Observed.Up || !s.Observed.Chosen4 || !s.Observed.Chosen6 {
			return s
		}
		s.CreatorGeneration = w.generation
	}
	s.OwnershipReady, s.Owner, s.Proven = true, target.Operation, s.Present
	return s
}

func (n Native) Inspect(ctx context.Context, target Target, generation string) (Snapshot, error) {
	if err := ctx.Err(); err != nil {
		return Snapshot{}, err
	}
	s := n.window.attribute(n.inspect(ctx, target), target, generation)
	if s.ProvesCreation(target.Operation, generation) {
		proof := probeTraffic(ctx, s)
		if n.inspect(ctx, target) != s.raw() {
			return Snapshot{}, ctx.Err()
		}
		s.Traffic = proof
	}
	return s, ctx.Err()
}

func (s Snapshot) raw() Snapshot {
	s.CreatorGeneration, s.Owner, s.Proven, s.OwnershipReady = "", "", Objects{}, false
	return s
}
