package observe

import (
	"context"
	"errors"
	"math"
	"testing"
	"testing/synctest"

	"github.com/13266750/juejuncn_vpn/internal/engine"
)

type fakeStats func(context.Context, string) ([]Stat, error)

func (f fakeStats) QueryStats(ctx context.Context, p string) ([]Stat, error) { return f(ctx, p) }

func TestXrayReadOnlyAggregation(t *testing.T) {
	const up = "outbound>>>out-1>>>traffic>>>uplink"
	const down = "outbound>>>out-1>>>traffic>>>downlink"
	good := []Stat{{up, 40}, {down, 50}, {"inbound>>>out-1>>>traffic>>>uplink", 1000}, {"outbound>>>direct>>>traffic>>>downlink", 1000}, {"outbound>>>out-2>>>traffic>>>uplink", 1200}}
	var rows []Stat
	var err error
	f := fakeStats(func(_ context.Context, pattern string) ([]Stat, error) {
		if pattern != "outbound>>>" {
			t.Error("query too broad")
		}
		return rows, err
	})
	tags := []string{"out-1"}
	if NewXray(true, false, f, tags) != nil || NewXray(false, true, f, tags) != nil || NewXray(true, true, nil, tags) != nil || NewXray(true, true, f, []string{"direct"}) != nil {
		t.Fatal("unverified stats enabled")
	}
	source := NewXray(true, true, f, tags)
	for _, rows = range [][]Stat{nil, {{up, 1}}, {{up, -1}, {down, 2}}, {{up, 0}, {down, 1}, {down, 2}}} {
		if _, e := source.Snapshot(t.Context()); e != errUnavailable {
			t.Fatal("untrustworthy aggregate")
		}
	}
	rows = good
	err = errors.New("synthetic-marker")
	if _, e := source.Snapshot(t.Context()); e != errUnavailable {
		t.Fatal("service error escaped")
	}
	err = nil
	synctest.Test(t, func(t *testing.T) {
		s := New("b", 4, engine.Xray, source, nil)
		s.SetSamplingVisible(true)
		synctest.Wait()
		if v := s.Traffic(); v.UploadTotal != "40" || v.DownloadTotal != "50" || v.UploadBPS != "" {
			t.Fatal("wrong outbound totals")
		}
		if p := s.Connections(0, 1); p.Available || p.Reason != "connections_unsupported" {
			t.Fatal("Xray offered connections")
		}
		s.SetSamplingVisible(false)
	})
	rows = []Stat{{up, math.MaxInt64}, {"outbound>>>out-2>>>traffic>>>uplink", math.MaxInt64}, {"outbound>>>out-3>>>traffic>>>uplink", 2}}
	source = NewXray(true, true, f, []string{"out-1", "out-2", "out-3"})
	if _, err := source.Snapshot(t.Context()); err != errUnavailable {
		t.Fatal("overflow not rejected")
	}
}
