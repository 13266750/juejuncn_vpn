package business

import (
	"context"
	"reflect"
	"testing"
	"testing/synctest"
	"time"

	"github.com/13266750/juejuncn_vpn/internal/sidecar"
	throne "github.com/throneproj/Throne-api"
)

func TestM3WriteGuardsAndLateResponses(t *testing.T) {
	for _, op := range []string{"route", "settings", "geo", "tun"} {
		for _, phase := range []string{"expired", "future", "revoked", "generation", "dispatch", "late"} {
			t.Run(op+"/"+phase, func(t *testing.T) {
				s, f := routeFixture(t)
				f.settings = map[string]any{"log_level": "debug"}
				f.status.Capabilities.Tun = new(true)
				switch phase {
				case "expired":
					f.view.UpdatedAt = s.now().Add(-31 * time.Second)
				case "future":
					f.view.UpdatedAt = s.now().Add(time.Hour)
				case "revoked":
					f.allowed = false
				case "generation":
					f.view.Generation++
				case "dispatch":
					first := true
					s.allow = func() bool {
						if first {
							first = false
							return true
						}
						return false
					}
				case "late":
					f.setRoute = func(int) (*throne.Status, error) { f.view.Generation++; return f.status, nil }
					f.setSettings = func(map[string]any) (*throne.SettingsChange, error) {
						f.view.Generation++
						return &throne.SettingsChange{Changed: []string{"log_level"}}, nil
					}
					f.updateGeo = func([]string, ...throne.Option) (*throne.GeoUpdate, error) {
						f.view.Generation++
						return &throne.GeoUpdate{State: throne.StateDownloading}, nil
					}
					f.setModes = func(throne.Modes) (*throne.Status, error) { f.view.Generation++; return f.status, nil }
				}
				var result any
				var p Issue
				switch op {
				case "route":
					result, p = s.SetRoute(t.Context(), 0)
				case "settings":
					result, p = s.SetSettings(t.Context(), map[string]any{"log_level": "error"})
				case "geo":
					result, p = s.UpdateGeoAssets(t.Context(), true)
				case "tun":
					result, p = s.SetTun(t.Context(), true)
				}
				check(t, p, sidecar.StaleGeneration)
				writes := f.routeWrites + f.settingsWrites + f.geoWrites + f.tunWrites
				if !reflect.ValueOf(result).IsZero() || phase == "late" && writes != 1 || phase != "late" && writes != 0 {
					t.Fatal("stale evidence or mutation survived a guard")
				}
			})
		}
	}
}

func TestM3SerialQueueAndCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, f := routeFixture(t)
		gate := make(chan struct{})
		ctx, stop := context.WithCancel(t.Context())
		f.assets = []throne.GeoAsset{{Name: "geosite.dat"}}
		f.updateGeo = func([]string, ...throne.Option) (*throne.GeoUpdate, error) {
			<-gate
			stop()
			return nil, context.Canceled
		}
		f.setRoute = func(int) (*throne.Status, error) {
			chooseRoute(f)
			return f.status, nil
		}
		geo, route := make(chan Issue, 1), make(chan Issue, 1)
		go func() {
			c, p := s.UpdateGeoAssets(ctx, true)
			if c.Current == nil {
				t.Error("caller cancellation skipped verification")
			}
			geo <- p
		}()
		synctest.Wait()
		go func() { _, p := s.SetRoute(t.Context(), 0); route <- p }()
		synctest.Wait()
		_, p := s.SetRoute(t.Context(), 0)
		check(t, p, sidecar.Busy)
		_, p = s.UpdateGeoAssets(t.Context(), false)
		check(t, p, sidecar.Busy)
		if f.routeReads != 0 || f.statusReads != 0 || len(s.queue) != 2 || f.geoWrites != 1 {
			t.Fatal("queue overlap or duplicate replay")
		}
		close(gate)
		check(t, <-geo, sidecar.Canceled)
		check(t, <-route, "")
		if f.routeWrites != 1 || f.geoReads != 1 || len(s.queue) != 0 {
			t.Fatal("queue did not drain")
		}
	})
}

func TestM3DiscardInFlightReadAfterWrite(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, f := routeFixture(t)
		gate := make(chan struct{})
		f.routesFn = func(context.Context) ([]throne.Route, error) {
			<-gate
			return f.routes, nil
		}
		done := make(chan Issue, 1)
		go func() {
			rows, p := s.Routes(t.Context())
			if rows != nil {
				t.Error("late route list exposed")
			}
			done <- p
		}()
		synctest.Wait()
		f.settings = map[string]any{"test_concurrency": 1}
		f.setSettings = func(map[string]any) (*throne.SettingsChange, error) {
			f.settings["test_concurrency"] = 2
			return &throne.SettingsChange{Changed: []string{"test_concurrency"}}, nil
		}
		_, p := s.SetSettings(t.Context(), map[string]any{"test_concurrency": 2})
		check(t, p, "")
		close(gate)
		check(t, <-done, throne.CodeSuperseded)
	})
}

func TestSettingsSlowStatusDoesNotSuppressInventory(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, f := settingsFixture(t)
		f.setSettings = func(map[string]any) (*throne.SettingsChange, error) {
			f.settings["log_level"] = "warn"
			f.statusFn = func(ctx context.Context) (*throne.Status, error) {
				<-ctx.Done()
				return nil, ctx.Err()
			}
			return &throne.SettingsChange{Changed: []string{"log_level"}, RestartNeeded: true}, nil
		}
		start := time.Now()
		c, p := s.SetSettings(t.Context(), map[string]any{"log_level": "warn"})
		check(t, p, Unconfirmed)
		if time.Since(start) != 8*time.Second || c.Readback.Code != sidecar.TimedOut || c.Current == nil || c.Node != nil || f.settingsWrites != 1 {
			t.Fatal("verification budget or independent evidence lost")
		}
	})
}
