package business

import (
	"encoding/json"
	"testing"

	"github.com/13266750/juejuncn_vpn/internal/sidecar"
	throne "github.com/throneproj/Throne-api"
)

func TestProxyEvidenceSingleReadAndProjection(t *testing.T) {
	s, f := setup(t)
	f.status = running(8, 0)
	f.status.Inbound = throne.Inbound{Enabled: true, Address: "::1", Port: 23456}
	conflict := "discarded_input"
	f.status.TunConflict = &conflict
	e, p := s.ProxyEvidence(t.Context())
	if p.Code != "" || f.statusReads != 1 || !e.Enabled || e.Host != "::1" || e.Port != 23456 || !e.Node.Running || !e.Conflict {
		t.Fatal("split status or lost evidence")
	}
	if b, err := json.Marshal(e); err != nil || string(b) != "{}" {
		t.Fatal("serializable evidence")
	}
	f.status.Inbound.Address = "discarded_input"
	if v, p := s.ProxyEvidence(t.Context()); p.Code != "" || v.Host != "" {
		t.Fatal("untrusted address")
	}
	f.status.Core = false
	if v, p := s.ProxyEvidence(t.Context()); p.Code != sidecar.CoreDown || v != (ProxyEvidence{}) {
		t.Fatal("untrusted status")
	}
	f.view.Generation++
	if v, p := s.ProxyEvidence(t.Context()); p.Code != sidecar.StaleGeneration || v != (ProxyEvidence{}) || f.statusReads != 3 {
		t.Fatal("retired evidence")
	}
}
