package business

import (
	"context"
	"slices"

	"github.com/13266750/juejuncn_vpn/internal/sidecar"
	throne "github.com/throneproj/Throne-api"
)

// Only these five keys can be submitted. Keep listener changes, network
// protection and automatic remote route downloads outside the write surface.
const (
	SettingTestConcurrency    = "test_concurrency"
	SettingTestTimeoutMS      = "test_timeout_ms"
	SettingSubAutoUpdate      = "sub_auto_update"
	SettingSubRespectInterval = "sub_respect_server_interval"
	SettingLogLevel           = "log_level"
)

// Setting contains at most one typed value. Stored values can be invalid:
// leave the value absent and Valid false instead of echoing arbitrary input.
type Setting struct {
	Key        string   `json:"key"`
	Kind       string   `json:"kind"` // integer, boolean, choice, presence
	Editable   bool     `json:"editable"`
	Effect     string   `json:"effect"` // immediate, profile, tun
	Min        int      `json:"min"`
	Max        int      `json:"max"`
	AllowZero  bool     `json:"allowZero"`
	Options    []string `json:"options,omitempty"`
	Valid      bool     `json:"valid"`
	Number     *int     `json:"number,omitempty"`
	Bool       *bool    `json:"bool,omitempty"`
	Choice     string   `json:"choice,omitempty"`
	Configured *bool    `json:"configured,omitempty"`
}

var settingRules = [...]Setting{
	{Key: SettingTestConcurrency, Kind: "integer", Editable: true, Effect: "immediate", Min: 1, Max: 499},
	{Key: SettingTestTimeoutMS, Kind: "integer", Editable: true, Effect: "immediate", Min: 0, Max: 60000, AllowZero: true},
	{Key: SettingSubAutoUpdate, Kind: "integer", Editable: true, Effect: "immediate", Min: 30, Max: 525600, AllowZero: true},
	{Key: SettingSubRespectInterval, Kind: "boolean", Editable: true, Effect: "immediate"},
	{Key: SettingLogLevel, Kind: "choice", Editable: true, Effect: "profile", Options: []string{"trace", "debug", "info", "warn", "error", "fatal", "panic"}},

	{Key: "test_url", Kind: "presence", Effect: "immediate"},
	{Key: "route_auto_update", Kind: "integer", Effect: "immediate", Min: 30, Max: 525600, AllowZero: true},
	{Key: "remember_enable", Kind: "boolean", Effect: "immediate"},
	{Key: "kill_switch", Kind: "boolean", Effect: "immediate"},
	{Key: "xray_log_level", Kind: "choice", Effect: "profile", Options: []string{"debug", "info", "warning", "error", "none"}},
	{Key: "inbound_enabled", Kind: "boolean", Effect: "profile"},
	{Key: "inbound_port", Kind: "integer", Effect: "profile", Min: 1, Max: 65535},
	{Key: "dns_in_port", Kind: "integer", Effect: "profile", Min: 1, Max: 65535},
	{Key: "dns_in_lan", Kind: "boolean", Effect: "profile"},
	{Key: "tun_strict_route", Kind: "boolean", Effect: "tun"},
	{Key: "tun_auto_redirect", Kind: "boolean", Effect: "tun"},
	{Key: "tun_mtu", Kind: "integer", Effect: "tun", Min: 1000, Max: 10000},
	{Key: "tun_ipv6", Kind: "boolean", Effect: "tun"},
}

// Accept the SDK/JSON numeric representation or a typed Go int, never
// convert strings, booleans or a fractional number into an integer.
func (field Setting) parse(raw any) Setting {
	field.Options = slices.Clone(field.Options)
	switch field.Kind {
	case "integer":
		var n int
		switch v := raw.(type) {
		case int:
			n = v
		case float64:
			if !(v >= 0 && v <= float64(field.Max)) || v != float64(int(v)) {
				return field
			}
			n = int(v)
		default:
			return field
		}
		if n >= field.Min && n <= field.Max || n == 0 && field.AllowZero {
			field.Number, field.Valid = &n, true
		}
	case "boolean":
		if b, ok := raw.(bool); ok {
			field.Bool, field.Valid = &b, true
		}
	case "choice":
		if v, ok := raw.(string); ok && slices.Contains(field.Options, v) {
			field.Choice, field.Valid = v, true
		}
	case "presence":
		if v, ok := raw.(string); ok {
			exists := v != ""
			field.Configured, field.Valid = &exists, true
		}
	}
	return field
}

func (field Setting) value() any {
	switch {
	case !field.Editable || !field.Valid:
		return nil
	case field.Number != nil:
		return *field.Number
	case field.Bool != nil:
		return *field.Bool
	default:
		return field.Choice
	}
}

func (s *Session) Settings(ctx context.Context) ([]Setting, Issue) {
	values, p := read(s, ctx, s.api.Settings)
	if p.Code != "" {
		return nil, p
	}
	if values == nil {
		return nil, issue(InvalidResponse)
	}
	out := make([]Setting, 0, len(settingRules))
	for _, field := range settingRules {
		if v, ok := values[field.Key]; ok {
			out = append(out, field.parse(v))
		}
	}
	return out, Issue{}
}

// Copy only canonical primitives before enqueueing. Reject the entire input
// if even one key is read-only, unknown, unavailable or wrongly typed.
func validateSettings(changes map[string]any) (map[string]any, Issue) {
	if len(changes) == 0 || len(changes) > len(settingRules) {
		return nil, badSettings()
	}
	out := make(map[string]any, len(changes))
	for _, rule := range settingRules {
		if v, ok := changes[rule.Key]; ok && rule.Editable {
			if parsed := rule.parse(v).value(); parsed != nil {
				out[rule.Key] = parsed
			}
		}
	}
	if len(out) != len(changes) {
		return nil, badSettings()
	}
	return out, Issue{}
}

func badSettings() Issue {
	p := issue(throne.CodeBadRequest)
	p.Hint = "请只提交当前可编辑的设置，并检查类型、范围和选项。"
	return p
}

// Missing fields and invalid stored fields are different. An explicit valid
// replacement can repair an invalid field, but cannot introduce a missing one.
func settingsDiff(current []Setting, changes map[string]any) (map[string]any, Issue) {
	diff := make(map[string]any, len(changes))
	seen := 0
	for _, field := range current {
		if v, ok := changes[field.Key]; ok {
			seen++
			if field.value() != v {
				diff[field.Key] = v
			}
		}
	}
	if seen != len(changes) {
		return nil, badSettings()
	}
	return diff, Issue{}
}

type SettingsChange struct {
	Changed       []string      `json:"changed"`
	RestartNeeded bool          `json:"restartNeeded"` // submission evidence, including prior changes
	Current       []Setting     `json:"current"`
	Node          *sidecar.Node `json:"node,omitempty"` // independent status, including current restartNeeded
	Readback      Issue         `json:"readback"`
}

func changedKeys(keys []string, diff map[string]any) ([]string, Issue) {
	if keys == nil || len(keys) > len(diff) {
		return nil, issue(InvalidResponse)
	}
	for i, k := range keys {
		if _, ok := diff[k]; !ok || i > 0 && k <= keys[i-1] {
			return nil, issue(InvalidResponse)
		}
	}
	if len(keys) != len(diff) {
		return slices.Clone(keys), issue(Unconfirmed)
	}
	return slices.Clone(keys), Issue{}
}

func (s *Session) SetSettings(ctx context.Context, changes map[string]any) (SettingsChange, Issue) {
	wanted, p := validateSettings(changes)
	if p.Code != "" {
		return SettingsChange{}, p
	}
	return write(s, ctx, intent{op: "settings"}, func(ctx context.Context) (SettingsChange, Issue) {
		before, p := s.Settings(ctx)
		if p.Code != "" {
			return SettingsChange{}, p
		}
		diff, p := settingsDiff(before, wanted)
		if p.Code != "" {
			return SettingsChange{Current: before}, p
		}
		if len(diff) == 0 {
			n, p := s.Status(ctx)
			c := SettingsChange{Current: before, Changed: []string{}}
			if p.Code == "" {
				c.Node = &n
			}
			return c, p
		}
		r, p := submit(s, ctx, func(ctx context.Context) (*throne.SettingsChange, error) {
			return s.api.SetSettings(ctx, diff)
		})
		if p.Code == sidecar.StaleGeneration {
			return SettingsChange{}, p
		}
		var c SettingsChange
		if p.Code == "" {
			c.RestartNeeded = r.RestartNeeded
			c.Changed, p = changedKeys(r.Changed, diff)
		}
		check, cancel := s.verification()
		defer cancel()
		var st *sidecar.RuntimeStatus
		c.Current, st, c.Readback = withRuntime(s, check, s.Settings)
		if st != nil {
			c.Node = &st.Node
		}
		if result := verified(p, c.Readback); result.Code != "" {
			return c, result
		}
		if remaining, err := settingsDiff(c.Current, wanted); err.Code != "" || len(remaining) > 0 {
			return c, issue(Unconfirmed)
		}
		return c, Issue{}
	})
}
