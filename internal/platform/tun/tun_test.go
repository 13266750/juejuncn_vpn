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
		for _, id := range ids {
			old := *id
			*id = 99
			if o.SubsetOf(proof) {
				t.Fatal("replacement matched proof")
			}
			*id = old
		}
	}
}
