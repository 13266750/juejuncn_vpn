package host

import (
	"errors"
	"io"
	"net/http"
	"net/netip"
	"strings"
	"testing"

	"github.com/13266750/juejuncn_vpn/internal/render"
)

func TestExitHandshake(t *testing.T) {
	h := newManagedHarness(t)
	profile := h.save()
	plan := h.preview("")
	assertManaged(t, h.Start(t.Context(), h.current(), plan.ID), "")
	id := profile.Nodes[0].ID

	// A synthetic CONNECT receipt and bounded body replace the network.
	// Documentation addresses exercise parsing, never public admission.
	for _, tc := range []struct {
		name            string
		connect, status int
		body            string
		fail            bool
		want            string
	}{
		{"IPv4", 200, 200, "192.0.2.1\n", false, "192.0.2.1"},
		{"IPv6", 200, 200, "2001:db8::1", false, "2001:db8::1"},
		{"mapped", 200, 200, "::ffff:192.0.2.1", false, "192.0.2.1"},
		{"no CONNECT", 0, 200, "192.0.2.1", false, ""},
		{"rejected", 403, 200, "192.0.2.1", false, ""},
		{"tunnel failed", 200, 0, "", true, ""},
		{"redirect", 200, 302, "192.0.2.1", false, ""},
		{"wrong status", 200, 503, "192.0.2.1", false, ""},
		{"zone", 200, 200, "2001:db8::1%test", false, ""},
		{"multiple", 200, 200, "192.0.2.1\n192.0.2.2", false, ""},
		{"oversize", 200, 200, "192.0.2.1" + strings.Repeat(" ", maxCheckBody), false, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h.network.roundTrip = func(tr *http.Transport, req *http.Request) (*http.Response, error) {
				proxy, err := tr.Proxy(req)
				if err != nil || proxy == nil || req.URL.String() != egressCheckURL || tr.TLSClientConfig != nil {
					t.Fatal("wrong target or TLS policy")
				}
				if tc.connect != 0 {
					if err := tr.OnProxyConnectResponse(req.Context(), proxy, nil, &http.Response{StatusCode: tc.connect}); err != nil {
						t.Fatal("unexpected listener change")
					}
				}
				if tc.fail {
					return nil, errors.New("fixture failure")
				}
				return &http.Response{StatusCode: tc.status, ContentLength: -1, Body: io.NopCloser(strings.NewReader(tc.body))}, nil
			}
			got := h.observeExit(t.Context(), plan.Summary, id)
			var want netip.Addr
			if tc.want != "" {
				want = netip.MustParseAddr(tc.want)
			}
			if got != want {
				t.Fatal("unexpected handshake result")
			}
		})
	}

	h.network.roundTrip = func(*http.Transport, *http.Request) (*http.Response, error) {
		t.Fatal("ambiguous route reached transport")
		return nil, nil
	}
	for _, mutate := range []func(*render.Summary){
		func(s *render.Summary) { s.Rules++ },
		func(s *render.Summary) { s.Nodes++ },
		func(s *render.Summary) { s.Mode = render.System },
		func(s *render.Summary) { s.Observe = true },
		func(s *render.Summary) { s.Revision++ },
	} {
		s := plan.Summary
		mutate(&s)
		if h.observeExit(t.Context(), s, id).IsValid() {
			t.Fatal("ambiguous route accepted")
		}
	}
	if h.observeExit(t.Context(), plan.Summary, "other").IsValid() {
		t.Fatal("wrong outbound accepted")
	}
}

func TestExitComparison(t *testing.T) {
	v4 := netip.MustParseAddr("192.0.2.1")
	mapped := netip.MustParseAddr("::ffff:192.0.2.1")
	v6 := netip.MustParseAddr("2001:db8::1")
	if differentExits(v4, mapped) || differentExits(v6, v6) || differentExits(netip.Addr{}, v4) ||
		!differentExits(v4, v4.Next()) || !differentExits(v6, v6.Next()) || !differentExits(v4, v6) {
		t.Fatal("incorrect address comparison")
	}
	for _, ip := range []netip.Addr{v4, mapped, v6, netip.Addr{}, netip.IPv6Loopback(), netip.MustParseAddr("10.0.0.1"), netip.MustParseAddr("fd00::1")} {
		if publicProbeIP(ip) {
			t.Fatal("non-public result admitted")
		}
	}
}
