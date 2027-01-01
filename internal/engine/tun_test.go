package engine

import (
	"testing"

	"github.com/13266750/juejuncn_vpn/internal/corestore"
)

func TestTunDriverAdmission(t *testing.T) {
	for _, k := range []Kind{SingBox, Xray} {
		d := driver(k)
		if d.Capabilities(corestore.Capabilities{TUN: true}).TUN ||
			d.Capabilities(corestore.Capabilities{Verified: true, TUN: true}).TUN != (k == SingBox) {
			t.Fatal("driver approval scope")
		}
		s, b := harness(t, k)
		b.plan.TUN = true
		check(t, s.Start(t.Context(), b.plan), Unsupported)
		if !s.Idle() || b.checks != 0 {
			t.Fatal("unapproved TUN reached preflight")
		}
	}
}
