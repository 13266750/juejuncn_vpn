package business

import (
	"context"
	"hash/maphash"
	"strconv"
	"time"

	throne "github.com/throneproj/Throne-api"
)

type Rates struct {
	UpBytesPerSec   int64 `json:"upBytesPerSec"`
	DownBytesPerSec int64 `json:"downBytesPerSec"`
}

type LiveStats struct {
	Proxy        Rates `json:"proxy"`
	Direct       Rates `json:"direct"`
	SampledAtSec int64 `json:"sampledAtSec"`
}

func (s *Session) LiveStats(ctx context.Context) (LiveStats, Issue) {
	v, p := read(s, ctx, s.api.LiveStats)
	if p.Code != "" {
		return LiveStats{}, p
	}
	if v == nil {
		return LiveStats{}, issue(InvalidResponse)
	}
	return LiveStats{Proxy: Rates{v.Proxy.Up, v.Proxy.Down}, Direct: Rates{v.Direct.Up, v.Direct.Down}, SampledAtSec: s.now().Unix()}, p
}

type Traffic struct {
	FromSec int64   `json:"fromSec"`
	ToSec   int64   `json:"toSec"`
	Items   []Usage `json:"items"`
}
type Usage struct {
	ProfileID int   `json:"profileId"` // -101 is direct traffic.
	UpBytes   int64 `json:"upBytes"`
	DownBytes int64 `json:"downBytes"`
}

// Traffic uses the server's default window (last 24 hours), by profile.
func (s *Session) Traffic(ctx context.Context) (Traffic, Issue) {
	v, p := read(s, ctx, func(ctx context.Context) (*throne.TrafficStats, error) {
		return s.api.Traffic(ctx, throne.TrafficQuery{By: throne.TrafficByProfile})
	})
	if p.Code != "" {
		return Traffic{}, p
	}
	if v == nil || v.By != throne.TrafficByProfile {
		return Traffic{}, issue(InvalidResponse)
	}
	out := Traffic{FromSec: v.From, ToSec: v.To, Items: make([]Usage, 0, len(v.Items))}
	for _, item := range v.Items {
		if item.ID == nil {
			return Traffic{}, issue(InvalidResponse)
		}
		out.Items = append(out.Items, Usage{*item.ID, item.Up, item.Down})
	}
	return out, p
}

type Connections struct {
	Running     bool         `json:"running"`
	UpdatedAtMS int64        `json:"updatedAtMs"`
	MayBeStale  bool         `json:"mayBeStale"`
	AtLimit     bool         `json:"atLimit"`
	Items       []Connection `json:"items"`
}
type Connection struct {
	ID          string `json:"id"` // Opaque row identity scoped to this session.
	CreatedAtMS int64  `json:"createdAtMs"`
	ClosedAtMS  int64  `json:"closedAtMs"`
	Network     string `json:"network"`
	Protocol    string `json:"protocol"`
	UpBytes     int64  `json:"upBytes"`
	DownBytes   int64  `json:"downBytes"`
	Rates       Rates  `json:"rates"`
}

func (s *Session) Connections(ctx context.Context) (Connections, Issue) {
	v, p := read(s, ctx, s.api.Connections)
	if p.Code != "" {
		return Connections{}, p
	}
	if v == nil {
		return Connections{}, issue(InvalidResponse)
	}
	const limit = 2000
	age := s.now().Sub(time.UnixMilli(v.UpdatedAt))
	out := Connections{Running: v.Running, UpdatedAtMS: v.UpdatedAt, AtLimit: len(v.Connections) >= limit,
		MayBeStale: v.Running && (v.UpdatedAt == 0 || age < 0 || age > 2*time.Second), Items: make([]Connection, 0, min(limit, len(v.Connections)))}
	for _, row := range v.Connections[:min(limit, len(v.Connections))] {
		item := Connection{ID: strconv.FormatUint(maphash.String(s.seed, row.ID), 36), CreatedAtMS: row.CreatedAt, ClosedAtMS: row.ClosedAt,
			Network: "unknown", Protocol: "unknown", UpBytes: row.Upload, DownBytes: row.Download, Rates: Rates{row.UploadSpeed, row.DownloadSpeed}}
		switch row.Network {
		case "tcp", "udp", "icmp":
			item.Network = row.Network
		}
		switch row.Protocol {
		case "tls", "http", "quic", "dns", "ssh", "stun", "ntp", "bittorrent":
			item.Protocol = row.Protocol
		}
		out.Items = append(out.Items, item)
	}
	return out, p
}
