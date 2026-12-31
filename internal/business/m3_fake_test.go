package business

import (
	"context"
	"maps"
	"slices"

	throne "github.com/throneproj/Throne-api"
)

// A missing mutation handler deliberately fails the test if a guard or a
// read-only call unexpectedly submits an SDK request.
type m3Fake struct {
	routes                                            []throne.Route
	settings                                          map[string]any
	assets                                            []throne.GeoAsset
	routeReads, settingsReads, geoReads               int
	routeWrites, settingsWrites, geoWrites, tunWrites int
	routesFn                                          func(context.Context) ([]throne.Route, error)
	detail                                            func(int) (*throne.RouteDetail, error)
	settingsFn                                        func(context.Context) (map[string]any, error)
	geoFn                                             func(context.Context) ([]throne.GeoAsset, error)
	setRoute                                          func(int) (*throne.Status, error)
	setSettings                                       func(map[string]any) (*throne.SettingsChange, error)
	updateGeo                                         func([]string, ...throne.Option) (*throne.GeoUpdate, error)
	setModes                                          func(throne.Modes) (*throne.Status, error)
}

func (f *m3Fake) Routes(ctx context.Context) ([]throne.Route, error) {
	f.routeReads++
	if f.routesFn != nil {
		return f.routesFn(ctx)
	}
	return slices.Clone(f.routes), nil
}
func (f *m3Fake) RouteDetail(_ context.Context, id int) (*throne.RouteDetail, error) {
	return f.detail(id)
}
func (f *m3Fake) SetRoute(_ context.Context, id int, _ ...throne.Option) (*throne.Status, error) {
	f.routeWrites++
	return f.setRoute(id)
}
func (f *m3Fake) Settings(ctx context.Context) (map[string]any, error) {
	f.settingsReads++
	if f.settingsFn != nil {
		return f.settingsFn(ctx)
	}
	return maps.Clone(f.settings), nil
}
func (f *m3Fake) SetSettings(_ context.Context, values map[string]any) (*throne.SettingsChange, error) {
	f.settingsWrites++
	return f.setSettings(values)
}
func (f *m3Fake) GeoAssets(ctx context.Context) ([]throne.GeoAsset, error) {
	f.geoReads++
	if f.geoFn != nil {
		return f.geoFn(ctx)
	}
	return slices.Clone(f.assets), nil
}
func (f *m3Fake) UpdateGeoAssets(_ context.Context, files []string, opts ...throne.Option) (*throne.GeoUpdate, error) {
	f.geoWrites++
	return f.updateGeo(files, opts...)
}
func (f *m3Fake) SetModes(_ context.Context, v throne.Modes, _ ...throne.Option) (*throne.Status, error) {
	f.tunWrites++
	return f.setModes(v)
}
