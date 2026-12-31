// Package autostart manages only this user's login entry for the running UI.
// Creating a Manager or checking its Status does not register anything.
package autostart

import (
	"os"
	"sync"
)

const name = "juejuncn_vpn"

type Code string

const (
	InvalidExecutable   Code = "invalid_executable"
	ReadFailed          Code = "read_failed"
	RegisterFailed      Code = "register_failed"
	UnregisterFailed    Code = "unregister_failed"
	ExternalChange      Code = "external_change"
	ReadbackFailed      Code = "readback_failed"
	UnsupportedPlatform Code = "unsupported_platform"
)

type Issue struct {
	Code Code   `json:"code"`
	Hint string `json:"hint"`
}

// LocalHint returns only a recognised code's built-in message.
func (p Issue) LocalHint() string { return problem(p.Code).Hint }

func problem(c Code) Issue {
	return Issue{c, map[Code]string{
		InvalidExecutable:   "无法确认当前程序的绝对路径，请检查安装位置。",
		ReadFailed:          "无法读取登录启动项，请检查权限。",
		RegisterFailed:      "登录启动登记失败，请检查权限和安装位置。",
		UnregisterFailed:    "无法移除登录启动项，请检查权限。",
		ExternalChange:      "同名登录启动项指向其他配置，请在系统设置中核对。",
		ReadbackFailed:      "登录启动变更未获确认，请在系统设置中核对。",
		UnsupportedPlatform: "当前系统暂不支持自动登记登录启动。",
	}[c]}
}

type State struct {
	Present bool `json:"present"`
	Enabled bool `json:"enabled"`
}

type storage interface {
	read() (string, bool, error)
	install(string) error
	remove(expected string) error
}

type Manager struct {
	mu          sync.Mutex
	entry       storage
	expected    string
	unsupported bool
}

func New() *Manager {
	exe, err := os.Executable()
	if err != nil {
		return &Manager{}
	}
	return system(exe)
}

func (m *Manager) status() (State, Issue) {
	if m.unsupported {
		return State{}, problem(UnsupportedPlatform)
	}
	if m.expected == "" {
		return State{}, problem(InvalidExecutable)
	}
	if m.entry == nil {
		return State{}, problem(ReadFailed)
	}
	current, found, err := m.entry.read()
	if err != nil {
		return State{}, problem(ReadFailed)
	}
	if found && current != m.expected {
		return State{Present: true}, problem(ExternalChange)
	}
	return State{Present: found, Enabled: found}, Issue{}
}

func (m *Manager) Status() (State, Issue) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.status()
}
func (m *Manager) Enable() (State, Issue)  { return m.set(true) }
func (m *Manager) Disable() (State, Issue) { return m.set(false) }
func (m *Manager) set(enable bool) (State, Issue) {
	m.mu.Lock()
	defer m.mu.Unlock()
	before, i := m.status()
	if i.Code != "" || before.Enabled == enable {
		return before, i
	}
	var err error
	code := RegisterFailed
	if enable {
		err = m.entry.install(m.expected)
	} else {
		err = m.entry.remove(m.expected)
		code = UnregisterFailed
	}
	after, i := m.status()
	if i.Code == ExternalChange {
		return after, i
	}
	if err != nil {
		return after, problem(code)
	}
	if i.Code != "" || after.Enabled != enable {
		return after, problem(ReadbackFailed)
	}
	return after, Issue{}
}
