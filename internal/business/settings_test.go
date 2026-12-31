package business

import (
	"context"
	"maps"
	"math"
	"slices"
	"testing"

	"github.com/13266750/juejuncn_vpn/internal/sidecar"
	throne "github.com/throneproj/Throne-api"
)

func settingsFixture(t *testing.T) (*Session, *fake) {
	t.Helper()
	s, f := setup(t)
	f.settings = map[string]any{
		"test_concurrency": float64(10), "test_timeout_ms": float64(0), "sub_auto_update": float64(60),
		"sub_respect_server_interval": false, "log_level": "info",
	}
	return s, f
}

func settingByKey(t *testing.T, items []Setting, key string) Setting {
	t.Helper()
	for _, field := range items {
		if field.Key == key {
			return field
		}
	}
	t.Fatal("expected a known setting")
	return Setting{}
}

func TestSettingsAllowlistMetadataAndStoredValues(t *testing.T) {
	s, f := settingsFixture(t)
	m := marker()
	for k, v := range map[string]any{
		"test_url": sourceURL(m), "inbound_port": 2080, "kill_switch": false, "tun_mtu": 1500, "xray_log_level": "warning",
		"remote_dns": m, "inbound_address": m, m: m,
	} {
		f.settings[k] = v
	}
	rows, p := s.Settings(t.Context())
	check(t, p, "")
	private(t, m, rows, p)
	if len(rows) != 10 {
		t.Fatal("unsupported fields crossed the boundary")
	}
	for _, row := range rows {
		if !row.Valid || row.Effect == "" {
			t.Fatal("valid value or effect lost")
		}
		switch row.Key {
		case "test_url":
			if row.Configured == nil || !*row.Configured || row.Editable {
				t.Fatal("target presence")
			}
		case "test_concurrency":
			if row.Min != 1 || row.Max != 499 || !row.Editable || *row.Number != 10 {
				t.Fatal("concurrency metadata")
			}
		case "test_timeout_ms":
			if !row.AllowZero || row.Max != 60000 || *row.Number != 0 {
				t.Fatal("timeout boundaries")
			}
		case "sub_auto_update":
			if row.Min != 30 || row.Max != 525600 || !row.AllowZero || row.Effect != "immediate" {
				t.Fatal("subscription interval")
			}
		case "sub_respect_server_interval":
			if row.Bool == nil || *row.Bool || row.Kind != "boolean" {
				t.Fatal("false lost")
			}
		case "log_level":
			if !row.Editable || row.Choice != "info" || row.Effect != "profile" || !slices.Equal(row.Options, []string{"trace", "debug", "info", "warn", "error", "fatal", "panic"}) {
				t.Fatal("log levels")
			}
			row.Options[0] = m
		case "tun_mtu":
			if row.Effect != "tun" || row.Editable {
				t.Fatal("tun settings impact")
			}
		default:
			if row.Editable {
				t.Fatal("unexpected editable key")
			}
		}
	}
	f.settings["test_concurrency"] = 900
	f.settings["log_level"] = m
	f.settings["test_url"] = ""
	f.settings["kill_switch"] = m
	rows, p = s.Settings(t.Context())
	check(t, p, "")
	private(t, m, rows)
	for _, key := range []string{"test_concurrency", "log_level", "kill_switch"} {
		field := settingByKey(t, rows, key)
		if field.Valid || field.Number != nil || field.Bool != nil || field.Choice != "" {
			t.Fatal("unsafe old value")
		}
	}
	if *settingByKey(t, rows, "test_url").Configured {
		t.Fatal("empty target treated as configured")
	}
	f.settings = nil
	_, p = s.Settings(t.Context())
	check(t, p, InvalidResponse)
	f.settings = map[string]any{m: m}
	rows, p = s.Settings(t.Context())
	check(t, p, "")
	if rows == nil || len(rows) > 0 {
		t.Fatal("empty vs unavailable")
	}
}

func TestSetSettingsRejectsUnknownMissingReadOnlyAndInvalidValues(t *testing.T) {
	s, f := settingsFixture(t)
	m := marker()
	for _, bad := range []map[string]any{
		nil, {}, {m: m}, {"test_url": m}, {"inbound_port": 1}, {"test_timeout_ms": 1, "kill_switch": true},
		{"sub_auto_update": 29}, {"sub_auto_update": 525601}, {"test_concurrency": -1}, {"test_concurrency": 0},
		{"test_concurrency": 500}, {"test_concurrency": "10"}, {"test_concurrency": 10.25}, {"test_timeout_ms": 60001},
		{"test_timeout_ms": math.NaN()}, {"test_timeout_ms": math.Inf(1)}, {"test_timeout_ms": false},
		{"sub_respect_server_interval": 1}, {"sub_respect_server_interval": nil}, {"log_level": "warning"},
		{"log_level": "DEBUG"}, {"log_level": []string{"error"}}, {"log_level": map[string]any{m: m}},
	} {
		c, p := s.SetSettings(t.Context(), bad)
		check(t, p, throne.CodeBadRequest)
		private(t, m, c, p)
	}
	if f.settingsReads != 0 {
		t.Fatal("invalid input triggered I/O")
	}
	for _, rule := range settingRules {
		if !rule.Editable {
			_, p := s.SetSettings(t.Context(), map[string]any{rule.Key: true})
			check(t, p, throne.CodeBadRequest)
		}
	}
	delete(f.settings, "test_concurrency")
	c, p := s.SetSettings(t.Context(), map[string]any{"test_concurrency": 5, "log_level": "warn"})
	check(t, p, throne.CodeBadRequest)
	if f.settingsWrites != 0 || c.Current == nil {
		t.Fatal("missing GET field did not block the batch")
	}
}

func TestSettingsCompareAndVerifyRestartSeparately(t *testing.T) {
	s, f := settingsFixture(t)
	m := marker()
	f.settings["test_url"] = sourceURL(m)
	f.settings["test_timeout_ms"] = m
	f.status = running(0, 0)
	wanted := map[string]any{"log_level": "warn", "test_concurrency": float64(10), "test_timeout_ms": float64(60000),
		"sub_auto_update": 0, "sub_respect_server_interval": false}
	diff := map[string]any{"log_level": "warn", "test_timeout_ms": 60000, "sub_auto_update": 0}
	keys := []string{"log_level", "sub_auto_update", "test_timeout_ms"}
	f.setSettings = func(got map[string]any) (*throne.SettingsChange, error) {
		if !maps.Equal(got, diff) {
			t.Fatal("submitted unchanged, unsupported or incorrectly typed data")
		}
		maps.Copy(f.settings, got)
		f.status.RestartNeeded = true
		return &throne.SettingsChange{Changed: keys, RestartNeeded: true, Settings: map[string]any{m: m}}, nil
	}
	c, p := s.SetSettings(t.Context(), wanted)
	check(t, p, "")
	private(t, m, c, p)
	if !c.RestartNeeded || !c.Node.RestartNeeded || !slices.Equal(c.Changed, keys) || c.Readback.Code != "" ||
		*settingByKey(t, c.Current, "sub_auto_update").Number != 0 || f.settingsReads != 2 || f.settingsWrites != 1 || f.statusReads != 1 {
		t.Fatal("readback or pending restart missing")
	}
	c.Changed[0] = m
	if keys[0] != "log_level" || len(wanted) != 5 {
		t.Fatal("mutable reply or input alias")
	}
	c, p = s.SetSettings(t.Context(), wanted)
	check(t, p, "")
	if f.settingsWrites != 1 || c.Changed == nil || len(c.Changed) != 0 || !c.Node.RestartNeeded {
		t.Fatal("no-op lost earlier restart or repeated mutation")
	}
	f.status.RestartNeeded = false
	n, p := s.Status(t.Context())
	check(t, p, "")
	if n.RestartNeeded {
		t.Fatal("flag should follow new status")
	}
}

func TestSettingsValidBoundariesAndOptions(t *testing.T) {
	s, f := settingsFixture(t)
	f.setSettings = func(values map[string]any) (*throne.SettingsChange, error) {
		maps.Copy(f.settings, values)
		return &throne.SettingsChange{Changed: slices.Sorted(maps.Keys(values))}, nil
	}
	for _, input := range []map[string]any{
		{"test_concurrency": 1, "test_timeout_ms": 1, "sub_auto_update": 30, "sub_respect_server_interval": true},
		{"test_concurrency": 499, "test_timeout_ms": 0, "sub_auto_update": 525600, "sub_respect_server_interval": false},
	} {
		_, p := s.SetSettings(t.Context(), input)
		check(t, p, "")
	}
	for _, level := range []string{"trace", "debug", "info", "warn", "error", "fatal", "panic"} {
		_, p := s.SetSettings(t.Context(), map[string]any{"log_level": level})
		check(t, p, "")
	}
	if f.settingsWrites != 9 {
		t.Fatal("valid setting dropped")
	}
}

func TestSettingsFailureReadbackAndNoReplay(t *testing.T) {
	for mode, want := range map[string]sidecar.Code{
		"before": sidecar.Forbidden, "busy": sidecar.Busy, "editing": throne.CodeEditing, "timeout": sidecar.TimedOut,
		"unchanged": Unconfirmed, "missing": Unconfirmed, "readFailure": Unconfirmed, "noStatus": Unconfirmed,
		"badChanged": InvalidResponse, "noChanged": InvalidResponse, "emptyChanged": Unconfirmed,
		"restartCleared": "", "oldRestart": "",
	} {
		t.Run(mode, func(t *testing.T) {
			s, f := settingsFixture(t)
			m := marker()
			fail := func(context.Context) (map[string]any, error) { return nil, reject(throne.CodeForbidden, 403) }
			if mode == "before" {
				f.settingsFn = fail
			}
			f.setSettings = func(v map[string]any) (*throne.SettingsChange, error) {
				r := &throne.SettingsChange{Changed: []string{"log_level"}, RestartNeeded: true}
				if mode != "unchanged" {
					maps.Copy(f.settings, v)
				}
				switch mode {
				case "busy":
					return nil, reject(throne.CodeBusy, 409)
				case "editing":
					return nil, reject(throne.CodeEditing, 409)
				case "timeout":
					return nil, context.DeadlineExceeded
				case "missing":
					delete(f.settings, "log_level")
				case "readFailure":
					f.settingsFn = fail
				case "noStatus":
					f.statusFn = func(context.Context) (*throne.Status, error) { return nil, context.DeadlineExceeded }
				case "badChanged":
					r.Changed = []string{m}
				case "noChanged":
					r.Changed = nil
				case "emptyChanged":
					r.Changed = []string{}
				case "oldRestart":
					r.RestartNeeded = false
					f.status.RestartNeeded = true
				}
				return r, nil
			}
			c, p := s.SetSettings(t.Context(), map[string]any{"log_level": "error"})
			check(t, p, want)
			private(t, m, p, c)
			if mode == "before" {
				if f.settingsWrites != 0 {
					t.Fatal("wrote without GET")
				}
				return
			}
			if p.Retryable || f.settingsWrites != 1 || f.settingsReads != 2 || f.statusReads != 1 {
				t.Fatal("repeated write or missed readback")
			}
			switch mode {
			case "timeout":
				if c.Changed != nil || settingByKey(t, c.Current, "log_level").Choice != "error" {
					t.Fatal("lost timeout evidence")
				}
			case "readFailure":
				if c.Readback.Code != sidecar.Forbidden || c.Current != nil || c.Node == nil || !c.RestartNeeded {
					t.Fatal("settings read failure")
				}
			case "noStatus":
				if c.Current == nil || c.Node != nil || c.Readback.Code != sidecar.TimedOut || !c.RestartNeeded {
					t.Fatal("status read failure")
				}
			case "restartCleared", "oldRestart":
				if c.RestartNeeded == c.Node.RestartNeeded {
					t.Fatal("response and live restart evidence conflated")
				}
			}
		})
	}
}
