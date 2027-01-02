package tun

import "testing"

func TestResidualIdentity(t *testing.T) {
	proof := Objects{Interface: 1, IPv4: 2, IPv6: 3, DNS: 4}
	if !proof.Complete() || !(Baseline{1, 2, 3}).Valid() || (Baseline{1, 2, 0}).Valid() {
		t.Fatal("missing baseline or proof check")
	}
	for mask := 0; mask < 16; mask++ {
		o := proof
		ids := []*uint64{&o.Interface, &o.IPv4, &o.IPv6, &o.DNS}
		for i, id := range ids {
			if mask&(1<<i) == 0 {
				*id = 0
			}
		}
		if !o.SubsetOf(proof) || o.Complete() != (mask == 15) {
			t.Fatal("already removed objects cannot invalidate surviving identities")
		}
		s := Snapshot{OwnershipReady: true, Present: o, Proven: o, Owner: "operation"}
		if s.Proves("operation", proof) != (mask != 0) || s.Proves("other", proof) || s.Proves("operation", Objects{}) {
			t.Fatal("proof must cover a nonempty subset and the same operation")
		}
		for _, id := range ids {
			old := *id
			*id = 99
			if o.SubsetOf(proof) {
				t.Fatal("replacement matched proof")
			}
			s.Proven = o
			if s.Proves("operation", proof) {
				t.Fatal("independent evidence disagreed with the observed identity")
			}
			s.Present = o
			if s.Proves("operation", proof) {
				t.Fatal("changed identity matched durable evidence")
			}
			*id = old
			s.Present = o
		}
	}
}
