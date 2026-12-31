package business

import (
	"context"
	"reflect"
	"testing"

	"github.com/13266750/juejuncn_vpn/internal/sidecar"
	throne "github.com/throneproj/Throne-api"
)

func geoFixture(t *testing.T) (*Session, *fake) {
	t.Helper()
	s, f := setup(t)
	f.assets = []throne.GeoAsset{
		{Name: "geoip.dat", Present: true, Size: 4096, UpdatedAt: 1234},
		{Name: "geosite.dat", Size: 100, UpdatedAt: 100},
	}
	return s, f
}

// Option is a function over an opaque SDK type. Compare its effect on fresh
// zero values, without depending on closure addresses or private field names.
func optionEffect(opt throne.Option) any {
	fn := reflect.ValueOf(opt)
	out := reflect.New(fn.Type().In(0).Elem())
	fn.Call([]reflect.Value{out})
	return out.Interface()
}

func TestGeoInventoryAndExplicitUpdate(t *testing.T) {
	for _, onlyMissing := range []bool{true, false} {
		s, f := geoFixture(t)
		m := marker()
		f.assets[0].URL = sourceURL(m)
		list, p := s.GeoAssets(t.Context())
		check(t, p, "")
		private(t, m, list, p)
		if f.geoWrites != 0 || list[0].Name != "geoip.dat" || list[0].SizeBytes != 4096 || list[0].UpdatedAtSec != 1234 ||
			!list[0].Present || list[1].Present || list[1].SizeBytes != 0 || list[1].UpdatedAtSec != 0 {
			t.Fatal("missing files were downloaded or misreported")
		}
		f.updateGeo = func(files []string, opts ...throne.Option) (*throne.GeoUpdate, error) {
			if files != nil || onlyMissing && (len(opts) != 1 || !reflect.DeepEqual(optionEffect(opts[0]), optionEffect(throne.OnlyMissing()))) ||
				!onlyMissing && len(opts) != 0 {
				t.Fatal("download scope or only-missing option")
			}
			f.assets[1].Present = true
			return &throne.GeoUpdate{Files: []throne.GeoFileResult{
				{Name: "geoip.dat", OK: true, Skipped: onlyMissing}, {Name: "geosite.dat", OK: true},
			}}, nil
		}
		c, p := s.UpdateGeoAssets(t.Context(), onlyMissing)
		check(t, p, "")
		private(t, m, c, p)
		if c.Downloading || (c.Files[0].State == "skipped") != onlyMissing || c.Files[1].State != "downloaded" ||
			!c.Current[1].Present || f.geoWrites != 1 || f.geoReads != 2 {
			t.Fatal("file outcomes or verification")
		}
	}
}

func TestGeoPendingPartialFailureAndNoReplay(t *testing.T) {
	for mode, want := range map[string]sidecar.Code{
		"downloading": Pending, "partial": Partial, "failed": throne.CodeFetchFailed, "busy": sidecar.Busy,
		"conflict": sidecar.Conflict, "forbidden": sidecar.Forbidden, "timeout": sidecar.TimedOut,
		"unknown": InvalidResponse, "empty": InvalidResponse, "unsafe": InvalidResponse, "duplicate": InvalidResponse,
		"incomplete": Unconfirmed, "missing": Unconfirmed, "readFailed": Unconfirmed,
	} {
		t.Run(mode, func(t *testing.T) {
			s, f := geoFixture(t)
			m := marker()
			f.updateGeo = func(_ []string, _ ...throne.Option) (*throne.GeoUpdate, error) {
				r := &throne.GeoUpdate{Files: []throne.GeoFileResult{{Name: "geoip.dat", OK: true}, {Name: "geosite.dat", OK: true}}}
				switch mode {
				case "downloading":
					return &throne.GeoUpdate{State: throne.StateDownloading}, nil
				case "failed":
					r.Files[0].OK = false
					fallthrough
				case "partial":
					r.Files[1].OK = false
					r.Files[1].Error = sourceURL(m)
				case "busy":
					return nil, reject(throne.CodeBusy, 409)
				case "conflict":
					return nil, reject(m, 409)
				case "forbidden":
					return nil, reject(throne.CodeForbidden, 403)
				case "timeout":
					return nil, context.DeadlineExceeded
				case "unknown":
					r.State = m
				case "empty":
					r.Files = nil
				case "unsafe":
					r.Files[0].Name = m
				case "duplicate":
					r.Files[1].Name = r.Files[0].Name
				case "incomplete":
					r.Files = r.Files[:1]
				case "readFailed":
					f.geoFn = func(context.Context) ([]throne.GeoAsset, error) { return nil, reject(throne.CodeForbidden, 403) }
				}
				return r, nil
			}
			c, p := s.UpdateGeoAssets(t.Context(), false)
			check(t, p, want)
			private(t, m, c, p)
			if p.Retryable || f.geoWrites != 1 || f.geoReads != 1 {
				t.Fatal("download replay or no inventory")
			}
			switch mode {
			case "downloading":
				if !c.Downloading || c.Files != nil || c.Current == nil {
					t.Fatal("accepted treated as finished")
				}
				f.assets[1].Present = true
				list, p := s.GeoAssets(t.Context())
				check(t, p, "")
				if !list[1].Present || f.geoWrites != 1 {
					t.Fatal("follow-up inventory changed intent")
				}
			case "partial", "failed":
				if c.Files[1].State != "failed" || c.Files[1].Issue.Code != throne.CodeFetchFailed ||
					(c.Files[0].State == "failed") != (mode == "failed") || c.Current[1].Present {
					t.Fatal("file outcomes lost")
				}
			case "readFailed":
				if len(c.Files) != 2 || c.Current != nil || c.Readback.Code != sidecar.Forbidden {
					t.Fatal("lost accepted results")
				}
			case "busy", "conflict", "forbidden":
				if c.Current == nil || c.Files != nil || p.Status == 0 {
					t.Fatal("unexpected outcomes for rejected download")
				}
			}
		})
	}
}

func TestGeoInvalidInventoryCannotLeakPaths(t *testing.T) {
	s, f := geoFixture(t)
	m := marker()
	for _, files := range [][]throne.GeoAsset{
		nil, {{Name: m + "/geoip.dat"}}, {{Name: "geosite.dat", Size: -1}},
		{{Name: "geoip.dat"}, {Name: "geoip.dat"}},
	} {
		f.assets = files
		rows, p := s.GeoAssets(t.Context())
		check(t, p, InvalidResponse)
		private(t, m, rows, p)
		if rows != nil {
			t.Fatal("unsafe inventory")
		}
	}
}
