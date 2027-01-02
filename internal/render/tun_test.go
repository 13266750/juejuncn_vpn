package render

import (
	"bytes"
	"encoding/json"
	"slices"
	"testing"

	"github.com/13266750/juejuncn_vpn/internal/catalog"
)

func TestTunExplicitApprovedDialect(t *testing.T) {
	s := parse(t, catalog.Clash, clash)
	o := syntheticOptions()
	original := build(t, s, o).Config()
	o.SingBox.Number, o.SingBox.Capabilities.TUN = "1.14.13", true
	o.TunOperation = catalog.NewID()
	if !bytes.Equal(original, build(t, s, o).Config()) {
		t.Fatal("approval changed manual output")
	}
	o.Mode = TUN
	for _, mutate := range []func(*Options){
		func(o *Options) { o.SingBox.Number = "1.14.12" },
		func(o *Options) { o.SingBox.Capabilities.TUN = false },
		func(o *Options) { o.SingBox.Capabilities.Verified = false },
		func(o *Options) { o.TunOperation = "../../invalid" },
	} {
		bad := o
		mutate(&bad)
		blocked(t, s, bad, "tun_unavailable")
	}
	o.Kind = catalog.Xray
	o.Xray.Capabilities.TUN = true
	blocked(t, s, o, "engine_conflict")
	o.Kind = catalog.Auto
	s.Settings.Observe, o.ConfirmObservation = true, true
	p := build(t, s, o)
	var c struct {
		Inbounds []json.RawMessage `json:"inbounds"`
		Route    singRoute
		DNS      singDNS
	}
	var local singInbound
	var tun singTun
	if p.Summary().Mode != TUN || p.Summary().Kind != catalog.SingBox ||
		json.Unmarshal(p.Config(), &c) != nil || len(c.Inbounds) != 2 ||
		json.Unmarshal(c.Inbounds[0], &local) != nil || local.Listen != loopback || local.Type != "mixed" ||
		json.Unmarshal(c.Inbounds[1], &tun) != nil || tun.Type != "tun" || tun.Name != TunName(o.TunOperation) ||
		tun.Stack != "gvisor" || !tun.AutoRoute || !tun.StrictRoute || len(tun.Address) != 2 || tun.DNSMode != "hijack" ||
		!slices.Equal(tun.Exclude, []string{"127.0.0.0/8", "::1/128"}) {
		t.Fatal("invalid controlled inbounds")
	}
	r := c.Route.Rules
	if !c.Route.AutoDetect || c.Route.Resolver != c.DNS.Final || len(c.DNS.Servers) != 1 ||
		c.DNS.Servers[0].Tag != c.DNS.Final || !c.DNS.ReverseMapping || len(r) != 6 ||
		r[0].Action != "reject" || r[1].Action != "hijack-dns" || !slices.Equal(r[1].Port, []int{53}) ||
		!slices.Equal(r[2].Inbound, []string{"local", "tunnel"}) || r[2].Action != "reject" ||
		len(r[3].Domain) != 1 || len(r[4].Suffix) != 1 || len(r[5].CIDR) != 1 {
		t.Fatal("missing DNS, listener isolation or original routes")
	}
}
