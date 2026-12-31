package business

import (
	"context"
	"slices"

	"github.com/13266750/juejuncn_vpn/internal/sidecar"
	throne "github.com/throneproj/Throne-api"
)

type GeoAsset struct {
	Name         string `json:"name"`
	Present      bool   `json:"present"`
	SizeBytes    int64  `json:"sizeBytes"`
	UpdatedAtSec int64  `json:"updatedAtSec"`
}

type GeoFileResult struct {
	Name  string `json:"name"`
	State string `json:"state"` // downloaded, skipped, failed
	Issue Issue  `json:"issue"`
}

type GeoChange struct {
	Downloading bool            `json:"downloading"`
	Files       []GeoFileResult `json:"files"`
	Current     []GeoAsset      `json:"current"`
	Readback    Issue           `json:"readback"`
}

// Only public file names are safe to display. Never derive a label by
// stripping a path or copying a provider-controlled URL.
func geoName(name string) bool {
	return name == "geoip.dat" || name == "geosite.dat"
}

func (s *Session) GeoAssets(ctx context.Context) ([]GeoAsset, Issue) {
	files, p := read(s, ctx, s.api.GeoAssets)
	if p.Code != "" {
		return nil, p
	}
	if files == nil || len(files) > 2 {
		return nil, issue(InvalidResponse)
	}
	out := make([]GeoAsset, 0, len(files))
	for _, f := range files {
		if !geoName(f.Name) || len(out) > 0 && out[0].Name == f.Name || f.Size < 0 || f.UpdatedAt < 0 {
			return nil, issue(InvalidResponse)
		}
		item := GeoAsset{Name: f.Name, Present: f.Present}
		if f.Present {
			item.SizeBytes, item.UpdatedAtSec = f.Size, f.UpdatedAt
		}
		out = append(out, item)
	}
	return out, Issue{}
}

func geoReport(v *throne.GeoUpdate, onlyMissing bool) (GeoChange, Issue) {
	if v.State == throne.StateDownloading {
		return GeoChange{Downloading: true}, issue(Pending)
	}
	if v.State != "" || len(v.Files) == 0 || len(v.Files) > 2 {
		return GeoChange{}, issue(InvalidResponse)
	}
	c := GeoChange{}
	failed := 0
	for _, f := range v.Files {
		if !geoName(f.Name) || len(c.Files) > 0 && c.Files[0].Name == f.Name || f.Skipped && (!f.OK || !onlyMissing) {
			return c, issue(InvalidResponse)
		}
		result := GeoFileResult{Name: f.Name, State: "downloaded"}
		switch {
		case !f.OK:
			failed++
			result.State, result.Issue = "failed", issue(throne.CodeFetchFailed)
		case f.Skipped:
			result.State = "skipped"
		}
		c.Files = append(c.Files, result)
	}
	switch {
	case failed == len(v.Files):
		return c, issue(throne.CodeFetchFailed)
	case failed > 0:
		return c, issue(Partial)
	case len(v.Files) != 2:
		// The request targeted both files. A missing result isn't a skip.
		return c, issue(Unconfirmed)
	}
	return c, Issue{}
}

// UpdateGeoAssets is the only download entry. Call only after user consent.
// A 202 has no job ID. A later inventory cannot reconstruct per-file results.
func (s *Session) UpdateGeoAssets(ctx context.Context, onlyMissing bool) (GeoChange, Issue) {
	return write(s, ctx, intent{op: "geo"}, func(ctx context.Context) (GeoChange, Issue) {
		var opts []throne.Option
		if onlyMissing {
			opts = append(opts, throne.OnlyMissing())
		}
		r, p := submit(s, ctx, func(ctx context.Context) (*throne.GeoUpdate, error) {
			return s.api.UpdateGeoAssets(ctx, nil, opts...)
		})
		if p.Code == sidecar.StaleGeneration {
			return GeoChange{}, p
		}
		var c GeoChange
		if p.Code == "" {
			c, p = geoReport(r, onlyMissing)
		}
		check, cancel := s.verification()
		defer cancel()
		c.Current, c.Readback = s.GeoAssets(check)
		if result := verified(p, c.Readback); result.Code != "" {
			return c, result
		}
		for _, result := range c.Files {
			if !slices.ContainsFunc(c.Current, func(v GeoAsset) bool { return v.Name == result.Name && v.Present }) {
				return c, issue(Unconfirmed)
			}
		}
		return c, Issue{}
	})
}
