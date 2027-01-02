// Package sysproxy owns a reversible, current-user HTTP/HTTPS proxy transaction.
// The host retains the Plan in Go, serializes mode changes and checks that the
// selected inbound is still live before calling Takeover.
package sysproxy

import (
	"slices"
	"sync"
)

type Code string

const (
	PolicyLocked        Code = "policy_locked"
	PACConfigured       Code = "pac_configured"
	UnsupportedAutoAuth Code = "auto_detect_or_auth_unsupported"
	Irreversible        Code = "irreversible_state"
	NoSession           Code = "no_session"
	InvalidTarget       Code = "invalid_target"
	ReadFailed          Code = "read_failed"
	WriteFailed         Code = "write_failed"
	ReadbackFailed      Code = "readback_failed"
	RestoreFailed       Code = "restore_failed"
	ExternalChange      Code = "external_change"
	RecordCorrupt       Code = "record_corrupt"
	RecordFailed        Code = "record_failed"
	AlreadyOwned        Code = "already_owned"
	RecoveryRequired    Code = "recovery_required"
	UnsupportedPlatform Code = "unsupported_platform"
	Busy                Code = "busy"
)

var hints = map[Code]string{
	PolicyLocked:        "管理策略禁止修改系统代理，请联系管理员。",
	PACConfigured:       "已配置自动代理脚本（PAC），请核对系统设置。",
	UnsupportedAutoAuth: "检测到自动发现或认证代理，请手动设置。",
	Irreversible:        "当前代理设置无法完整恢复，请手动设置。",
	NoSession:           "未找到可操作的桌面会话，请在当前用户桌面手动设置。",
	InvalidTarget:       "请确认本机混合入口地址、端口及作用范围。",
	ReadFailed:          "无法读取系统代理，请检查权限和系统设置。",
	WriteFailed:         "系统代理写入失败，请检查权限和系统设置。",
	ReadbackFailed:      "系统代理读回不一致，请核对系统设置。",
	RestoreFailed:       "代理恢复未获确认，请保留原入口并重试或打开系统设置。",
	ExternalChange:      "代理设置或作用对象已变化，已停止写入，请手动核对。",
	RecordCorrupt:       "代理恢复记录异常，已停止自动操作，请手动核对。",
	RecordFailed:        "无法安全保存或读取代理恢复记录，请检查本地存储。",
	AlreadyOwned:        "已有其他接管目标，请先恢复原设置。",
	RecoveryRequired:    "存在未完成的接管，请先核对并恢复。",
	UnsupportedPlatform: "当前桌面暂不支持自动接管，请手动设置。",
	Busy:                "其他操作正在处理系统代理，请稍后重试。",
}

type Issue struct {
	Code         Code   `json:"code"`
	Hint         string `json:"hint"`
	Cause        Code   `json:"cause,omitempty"`
	Retry        bool   `json:"retry"`
	OpenSettings bool   `json:"openSettings"`
	ConfirmExit  bool   `json:"confirmExit"`
}

// LocalHint returns only a recognised code's built-in message.
func (p Issue) LocalHint() string { return hints[p.Code] }

func problem(code Code, pending bool) Issue {
	if code == "" {
		return Issue{}
	}
	return Issue{Code: code, Hint: hints[code], Retry: pending || code == Busy, OpenSettings: pending || code != InvalidTarget && code != Busy, ConfirmExit: pending}
}

// Services must be empty except on macOS, where the host selects exact names
// from Services(). No command, bypass value or arbitrary host is accepted.
type Target struct {
	Host     string
	Port     int
	Services []string
}

type State struct {
	Scope          string `json:"scope"`
	ServiceCount   int    `json:"serviceCount"`
	Manual         bool   `json:"manual"`
	HasBypass      bool   `json:"hasBypass"`
	PreserveBypass bool   `json:"preserveBypass"`
	Reversible     bool   `json:"reversible"`
	Host           string `json:"host,omitempty"`
	Port           int    `json:"port,omitempty"`
	Active         bool   `json:"active"`
	Pending        bool   `json:"pending"`
	Phase          string `json:"phase,omitempty"`
	Completed      int    `json:"completed"`
}

type Plan struct {
	manager *Manager
	before  snapshot
	target  Target
	view    State
}

func (p Plan) State() State   { return p.view }
func (Plan) String() string   { return "[代理预览]" }
func (Plan) GoString() string { return "[代理预览]" }

type backend interface {
	kind() string
	services() ([]string, Code)
	read(services []string) (snapshot, Code)
	// PACConfigured and PolicyLocked from write are preflight refusals only.
	// Once a native write has been attempted, report a write failure instead.
	write(step change) Code
}

// Use one Manager per UI state directory after acquiring the host instance lock.
type Manager struct {
	mu    sync.Mutex
	os    backend
	store journal
}

func New(stateDir string) *Manager {
	return &Manager{os: systemBackend(), store: newJournal(stateDir)}
}

func (m *Manager) Services() ([]string, Issue) {
	m.mu.Lock()
	defer m.mu.Unlock()
	names, c := m.os.services()
	return names, problem(c, false)
}

func summary(s snapshot, t Target) State {
	v := State{Scope: s.Platform, ServiceCount: len(t.Services), Host: t.Host, Port: t.Port, PreserveBypass: true}
	for _, e := range s.Items {
		v.Manual = v.Manual || e.HTTP.On || e.HTTPS.On || e.Mode.Text == "manual" || e.Mode.Text == "2" || e.Mode.Text == "3"
		v.HasBypass = v.HasBypass || e.Bypass.Text != ""
	}
	return v
}

func (m *Manager) Preview(t Target) (Plan, Issue) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !validTarget(m.os.kind(), t) {
		return Plan{}, problem(InvalidTarget, false)
	}
	t.Services = slices.Clone(t.Services)
	r, c := m.store.load()
	if c != "" {
		return Plan{}, problem(c, true)
	}
	if r != nil {
		v, i := m.status(r)
		p := Plan{manager: m, target: t, view: v}
		if i.Code != "" {
			return p, i
		}
		if !r.matches(t) {
			p.view.Reversible = false
			return p, problem(AlreadyOwned, false)
		}
		return p, Issue{}
	}
	s, c := m.os.read(t.Services)
	p := Plan{manager: m, target: t, before: s, view: summary(s, t)}
	if c == "" {
		var after snapshot
		after, c = build(s, t)
		if c == "" && s.same(after) {
			c = ExternalChange // no record proves ownership of this identical setting
		}
	}
	p.view.Reversible = c == ""
	return p, problem(c, false)
}

// Status never changes the OS or the recovery record. Without a record, use
// Preview for the current unowned settings of a particular scope.
func (m *Manager) Status() (State, Issue) {
	return m.inspect(nil, false)
}

// Inspect also reports the current unowned settings without constructing a
// target. On macOS the caller must select services to inspect their settings.
// A recorded transaction always takes precedence over a caller's selection.
func (m *Manager) Inspect(services []string) (State, Issue) {
	return m.inspect(services, true)
}

func (m *Manager) inspect(services []string, unowned bool) (State, Issue) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, c := m.store.load()
	if c != "" {
		return State{Pending: true}, problem(c, true)
	}
	if r == nil {
		v := State{Scope: m.os.kind()}
		if !unowned || v.Scope == mac && len(services) == 0 {
			return v, Issue{}
		}
		if !validServices(v.Scope, services) {
			return v, problem(InvalidTarget, false)
		}
		s, code := m.os.read(services)
		if code != "" {
			return v, problem(code, false)
		}
		return summary(s, Target{Services: services}), Issue{}
	}
	return m.status(r)
}

func (m *Manager) status(r *record) (State, Issue) {
	v := r.view()
	cur, c := m.current(r)
	if c != "" {
		return v, problem(c, true)
	}
	if r.Phase == conflict {
		return v, problem(ExternalChange, true)
	}
	if r.Phase != active {
		return v, problem(RecoveryRequired, true)
	}
	if !cur.same(r.After) {
		return v, problem(ExternalChange, true)
	}
	v.Active = true
	v.Pending = false
	v.Reversible = true
	return v, Issue{}
}
