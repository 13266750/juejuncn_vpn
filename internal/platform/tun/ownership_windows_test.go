package tun

import "testing"

func TestSupervisedDelta(t *testing.T) {
	target := Target{Operation: "ABCDEFGHIJKLMNOPQRSTUVWXYZ", Name: "JV-ABCDEFGHIJKL"}
	before := Baseline{1, 2, 3}
	window := creationWindow{target, before, "live"}
	initial := Snapshot{Baseline: before, Elevated: true, Protected: true, Driver: DriverRunning}
	s := initial
	s.Observed = Observation{Candidate: true, Up: true, Chosen4: true, Chosen6: true, DNS: true, Route4: true, Route6: true}
	s.Present = Objects{4, 5, 6, 7}
	s.device = deviceIdentity{100, "guid", "arrival"}
	if !window.attribute(s, target, "live").ProvesCreation(target.Operation, "live") {
		t.Fatal("missing supervised delta")
	}
	if (creationWindow{}).attribute(s, target, "live").OwnershipReady || window.attribute(s, target, "stale").OwnershipReady ||
		window.attribute(s, target, "").OwnershipReady {
		t.Fatal("accepted caller assertion or pre-existing candidate")
	}
	for _, mutate := range []func(*Snapshot){
		func(v *Snapshot) { v.Baseline.Uplink++ }, func(v *Snapshot) { v.Baseline.DNS++ }, func(v *Snapshot) { v.Baseline.Routes++ },
		func(v *Snapshot) { v.Present.Interface = 0 }, func(v *Snapshot) { v.Present.IPv4 = 0 }, func(v *Snapshot) { v.Present.IPv6 = 0 }, func(v *Snapshot) { v.Present.DNS = 0 },
		func(v *Snapshot) { v.Observed.Up = false }, func(v *Snapshot) { v.Observed.Chosen4 = false }, func(v *Snapshot) { v.Observed.Chosen6 = false },
		func(v *Snapshot) { v.OtherTun = true }, func(v *Snapshot) { v.Protected = false }, func(v *Snapshot) { v.Driver = DriverInactive },
	} {
		bad := s
		mutate(&bad)
		if window.attribute(bad, target, "live").OwnershipReady {
			t.Fatal("partial or conflicting creation evidence")
		}
	}
	recorded := target
	recorded.Recorded = s.Present
	if window.attribute(s, recorded, "").removable(recorded) {
		t.Fatal("active adapter")
	}
	s.Observed.Up = false
	if !(creationWindow{}).attribute(s, recorded, "").removable(recorded) {
		t.Fatal("exact inactive residual rejected")
	}
	residual := s
	residual.Observed = Observation{Candidate: true}
	residual.Present = Objects{Interface: s.Present.Interface}
	if !(creationWindow{}).attribute(residual, recorded, "").removable(recorded) {
		t.Fatal("matching phantom device")
	}
	residual.Observed.DNS = true
	if window.attribute(residual, recorded, "").removable(recorded) {
		t.Fatal("unrecognized remaining DNS")
	}
	for i := range 4 {
		changed := s
		fields := []*uint64{&changed.Present.Interface, &changed.Present.IPv4, &changed.Present.IPv6, &changed.Present.DNS}
		*fields[i]++
		if window.attribute(changed, recorded, "").removable(recorded) {
			t.Fatal("changed residual")
		}
	}
	initial.Driver = DriverInactive
	if !window.attribute(initial, recorded, "").OwnershipReady || initial.ready() {
		t.Fatal("driver unload must permit only empty readback")
	}
}
