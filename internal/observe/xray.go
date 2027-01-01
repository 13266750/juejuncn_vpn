package observe

import (
	"context"
	"math"
)

// StatsService is the narrow read-only boundary for a future verified
// gRPC adapter. It must issue QueryStats with reset=false. There is no
// reset argument or other RPC, and no adapter is registered by default.
type StatsService interface {
	QueryStats(ctx context.Context, pattern string) ([]Stat, error)
}

type Stat struct {
	Name  string
	Value int64
}

type xray struct {
	service StatsService
	allowed map[string]bool // exact rendered stat name -> uplink
}

// NewXray requires both release capability and isolation evidence, plus
// the exact user outbound tags. No inbound or direct counters are counted.
func NewXray(verified, isolated bool, service StatsService, tags []string) Source {
	if !verified || !isolated || service == nil || len(tags) == 0 {
		return nil
	}
	x := &xray{service: service, allowed: make(map[string]bool)}
	for _, tag := range tags {
		if len(tag) < 5 || tag[:4] != "out-" {
			return nil
		}
		base := "outbound>>>" + tag + ">>>traffic>>>"
		x.allowed[base+"uplink"] = true
		x.allowed[base+"downlink"] = false
	}
	return x
}

func (x *xray) Snapshot(ctx context.Context) (Sample, error) {
	stats, err := x.service.QueryStats(ctx, "outbound>>>")
	if err != nil || ctx.Err() != nil {
		return Sample{}, errUnavailable
	}
	var totals Counters
	seen := make(map[string]bool)
	for _, stat := range stats {
		up, known := x.allowed[stat.Name]
		if !known {
			continue
		}
		n := &totals.Download
		if up {
			n = &totals.Upload
		}
		if seen[stat.Name] || stat.Value < 0 || math.MaxUint64-*n < uint64(stat.Value) {
			return Sample{}, errUnavailable
		}
		seen[stat.Name] = true
		*n += uint64(stat.Value)
	}
	// Do not manufacture zeros when a direction or tag is missing.
	if len(seen) != len(x.allowed) {
		return Sample{}, errUnavailable
	}
	return Sample{Totals: &totals}, nil
}
