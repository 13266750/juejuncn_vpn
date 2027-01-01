package render

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/13266750/juejuncn_vpn/internal/catalog"
)

func TestExplicitDefaultActions(t *testing.T) {
	for _, action := range []string{catalog.Direct, catalog.Reject} {
		for _, kind := range []string{catalog.Xray, catalog.SingBox} {
			s := parse(t, catalog.Links, link)
			s.Profiles[0].Routes.Final = action
			o := syntheticOptions()
			o.Kind = kind
			p := build(t, s, o)
			if p.Summary().Nodes != 0 || bytes.Contains(p.Config(), []byte(marker)) {
				t.Fatal("unreachable outbound included")
			}
			if kind == catalog.SingBox {
				var c singConfig
				if json.Unmarshal(p.Config(), &c) != nil {
					t.Fatal("sing encoding")
				}
				if action == catalog.Direct {
					if c.Route.Final != catalog.Direct || len(c.Outbounds) != 1 || c.Outbounds[0].Type != "direct" {
						t.Fatal("missing explicit direct")
					}
				} else {
					if len(c.Route.Rules) != 1 || c.Route.Rules[0].Action != "reject" || len(c.Route.Rules[0].Inbound) != 1 || c.Route.Rules[0].Inbound[0] != c.Inbounds[0].Tag || len(c.Outbounds) != 0 {
						t.Fatal("reject fallback")
					}
				}
			} else {
				var c rayConfig
				if json.Unmarshal(p.Config(), &c) != nil || len(c.Outbounds) != 1 {
					t.Fatal("xray encoding")
				}
				if action == catalog.Direct && c.Outbounds[0].Protocol != "freedom" || action == catalog.Reject && c.Outbounds[0].Protocol != "blackhole" {
					t.Fatal("wrong default action")
				}
			}
		}
	}
}
