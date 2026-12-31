package business

import (
	"testing"
	"time"

	throne "github.com/throneproj/Throne-api"
)

func TestStatsUnitsStalePrivacyAndLimit(t *testing.T) {
	s, f := setup(t)
	m := marker()
	now := time.Now()
	s.now = func() time.Time { return now }
	f.live = func() (*throne.LiveStats, error) {
		return &throne.LiveStats{Proxy: throne.Rates{Up: 100, Down: 200}, Direct: throne.Rates{Up: 11, Down: 12}}, nil
	}
	live, p := s.LiveStats(t.Context())
	check(t, p, "")
	if live.SampledAtSec != now.Unix() || live.Proxy.UpBytesPerSec != 100 || live.Proxy.DownBytesPerSec != 200 || live.Direct.UpBytesPerSec != 11 || live.Direct.DownBytesPerSec != 12 {
		t.Fatal("bytes per second conversion")
	}
	f.traffic = func(q throne.TrafficQuery) (*throne.TrafficStats, error) {
		if q.By != throne.TrafficByProfile || !q.From.IsZero() || !q.To.IsZero() {
			t.Fatal("unexpected traffic window")
		}
		id := -101
		return &throne.TrafficStats{By: q.By, From: now.Unix() - 86400, To: now.Unix(), Items: []throne.TrafficItem{{ID: &id, Up: 123, Down: 456, Name: m}}}, nil
	}
	traffic, p := s.Traffic(t.Context())
	check(t, p, "")
	if traffic.ToSec-traffic.FromSec != 86400 || traffic.Items[0].ProfileID != -101 || traffic.Items[0].UpBytes != 123 || traffic.Items[0].DownBytes != 456 {
		t.Fatal("usage totals")
	}
	page := &throne.Connections{UpdatedAt: now.Add(-time.Minute).UnixMilli(), Running: true, Connections: make([]throne.Connection, 2001)}
	page.Connections[0] = throne.Connection{ID: m, CreatedAt: now.UnixMilli() - 3000, ClosedAt: now.UnixMilli() - 1000, Network: "tcp", Protocol: "tls",
		Source: m, SourceName: m, Destination: m, Domain: m, Process: m, ProcessPath: m, Outbound: m, OutboundTag: m, Rule: m, RuleItem: m, Upload: 123, Download: 456, UploadSpeed: 7, DownloadSpeed: 9}
	f.connections = func() (*throne.Connections, error) { return page, nil }
	old, p := s.Connections(t.Context())
	check(t, p, "")
	if !old.AtLimit || len(old.Items) != 2000 || !old.MayBeStale || old.UpdatedAtMS != page.UpdatedAt {
		t.Fatal("initial snapshot freshness or limit")
	}
	item := old.Items[0]
	if item.CreatedAtMS != now.UnixMilli()-3000 || item.ClosedAtMS != now.UnixMilli()-1000 || item.Rates.DownBytesPerSec != 9 || item.UpBytes != 123 || item.Protocol != "tls" {
		t.Fatal("connection units")
	}
	page.UpdatedAt = now.UnixMilli()
	page.Connections = page.Connections[:1]
	recent, p := s.Connections(t.Context())
	check(t, p, "")
	if recent.MayBeStale || recent.Items[0].ID != item.ID || recent.AtLimit {
		t.Fatal("updated snapshot or stable ID")
	}
	private(t, m, live, traffic, old, recent)
}

func TestStatsDisabledIsNotIdle(t *testing.T) {
	s, f := setup(t)
	f.live = func() (*throne.LiveStats, error) { return &throne.LiveStats{}, nil }
	empty, p := s.LiveStats(t.Context())
	check(t, p, "")
	if empty.Proxy != (Rates{}) || empty.Direct != (Rates{}) {
		t.Fatal("idle rates")
	}
	err := reject(throne.CodeStatsDisabled, 409)
	f.live = func() (*throne.LiveStats, error) { return nil, err }
	f.traffic = func(throne.TrafficQuery) (*throne.TrafficStats, error) { return nil, err }
	f.connections = func() (*throne.Connections, error) { return nil, err }
	_, p = s.LiveStats(t.Context())
	check(t, p, throne.CodeStatsDisabled)
	_, p = s.Traffic(t.Context())
	check(t, p, throne.CodeStatsDisabled)
	_, p = s.Connections(t.Context())
	check(t, p, throne.CodeStatsDisabled)
}
