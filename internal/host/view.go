package host

import (
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/13266750/juejuncn_vpn/internal/sidecar"
)

// These types and the business views form the WebView contract. No paths, raw errors,
// launch arguments, SDK objects or arbitrary health/check output cross it.
type Issue struct {
	Code         string `json:"code"`
	Detail       string `json:"detail"`
	Status       int    `json:"status"`
	Retryable    bool   `json:"retryable"`
	Hint         string `json:"hint"`
	Cause        string `json:"cause,omitempty"`
	Retry        bool   `json:"retry,omitempty"`
	OpenSettings bool   `json:"openSettings,omitempty"`
	ConfirmExit  bool   `json:"confirmExit,omitempty"`
}

var (
	outdated = Issue{Code: "stale_generation", Hint: "实例已变化，请核对最新状态后重试。"}
	busy     = issue(sidecar.Problem{Code: sidecar.Busy, Retryable: true})
)

func issue(p sidecar.Problem) Issue {
	hint := p.Hint()
	if p.Code == sidecar.Canceled {
		hint = "已取消本地等待。请刷新确认当前进程的状态。"
	}
	return Issue{Code: string(p.Code), Detail: string(p.Detail), Status: p.Status, Retryable: p.Retryable, Hint: hint}
}

type Entry struct {
	At        string `json:"at"`
	Operation string `json:"operation"`
	ElapsedMS int64  `json:"elapsedMs"`
	Version   string `json:"version"`
	Result    Issue  `json:"result"`
}

type Candidate struct {
	Index  int    `json:"index"`
	Source string `json:"source"`
}

type Snapshot struct {
	Generation        string           `json:"generation"`
	Phase             string           `json:"phase"`
	Discovery         string           `json:"discovery"`
	Candidates        []Candidate      `json:"candidates"`
	UpdatedAt         string           `json:"updatedAt"`
	Stale             bool             `json:"stale"`
	ProcessAlive      bool             `json:"processAlive"`
	APIReachable      bool             `json:"apiReachable"`
	CoreAlive         bool             `json:"coreAlive"`
	NodeRunning       bool             `json:"nodeRunning"`
	NodeState         string           `json:"nodeState"`
	ProfileID         string           `json:"profileId"`
	Version           string           `json:"version"`
	CoreVersion       string           `json:"coreVersion"`
	Headless          bool             `json:"headless"`
	TUNKnown          bool             `json:"tunKnown"`
	TUNCapable        bool             `json:"tunCapable"`
	ProtectionCapable bool             `json:"protectionCapable"`
	TUN               bool             `json:"tun"`
	SystemProxy       bool             `json:"systemProxy"`
	Protection        string           `json:"protection"`
	RestartNeeded     bool             `json:"restartNeeded"`
	Degraded          string           `json:"degraded"`
	Port              int              `json:"port"`
	Problem           Issue            `json:"problem"`
	Notice            Issue            `json:"notice"`
	ProxyWarning      *Issue           `json:"proxyWarning,omitempty"`
	Proxy             *ProxyState      `json:"proxy,omitempty"`
	BackupWarning     *Issue           `json:"backupWarning,omitempty"`
	RestoreRecovery   *RestoreRecovery `json:"restoreRecovery,omitempty"`
	Diagnostics       []Entry          `json:"diagnostics"`
	Pending           string           `json:"pending"`
	CanStart          bool             `json:"canStart"`
	CanChoose         bool             `json:"canChoose"`
	CanStop           bool             `json:"canStop"`
	CanRefresh        bool             `json:"canRefresh"`
	CanCancel         bool             `json:"canCancel"`
	CanOperate        bool             `json:"canOperate"`

	TUNPrivilegeWarning        bool `json:"tunPrivilegeWarning"`
	KillSwitchPrivilegeWarning bool `json:"killSwitchPrivilegeWarning"`
}

func (s *Service) current() sidecar.Snapshot {
	if s.supervisor != nil {
		return s.supervisor.Snapshot()
	}
	v := sidecar.Snapshot{Phase: sidecar.Stopped, UpdatedAt: s.discoveredAt, Problem: sidecar.Problem{Code: s.installation.Reason}}
	v.Diagnostic = sidecar.Diagnostic{At: s.discoveredAt, Operation: "discover", ElapsedMS: s.discoveryMS, Code: v.Problem.Code}
	switch s.installation.State {
	case sidecar.Missing:
		v.Phase = sidecar.Uninstalled
	case sidecar.Multiple, sidecar.Rejected:
		v.Phase = sidecar.Failed
	}
	return v
}

func (s *Service) generation(v sidecar.Snapshot) string {
	return strconv.FormatUint(s.epoch, 10) + "." + strconv.FormatUint(v.Generation, 10)
}

func (s *Service) remember(v sidecar.Snapshot, p Issue) {
	s.notice, s.noticeGeneration = p, s.generation(v)
}

func sourceName(path, source string) string {
	if source == "managed" {
		return "已管理核心"
	}
	if source == "manual" {
		return "手动选择"
	}
	dir := filepath.Dir(path)
	switch strings.ToLower(filepath.Base(filepath.Dir(dir))) {
	case "program files":
		return "系统安装"
	case "program files (x86)":
		return "系统安装（兼容目录）"
	case "programs":
		return "用户安装"
	case "local":
		return "本地程序目录"
	case "usr":
		return "系统程序目录"
	case "opt":
		if filepath.Base(dir) == "Throne" {
			return "独立安装（大写目录）"
		}
		return "独立安装（小写目录）"
	case "contents":
		if strings.HasPrefix(path, "/Applications/") {
			return "系统应用"
		}
		return "用户应用"
	default:
		return "标准位置"
	}
}

func (s *Service) currentProblem(v sidecar.Snapshot) Issue {
	if s.cores.problem.Code != "" {
		return s.cores.problem
	}
	return issue(v.Problem)
}

// The supervisor retains one summary. Collect distinct observed summaries,
// never a raw log. Bound history to this generation and 24 observations.
func (s *Service) summaries(v sidecar.Snapshot, generation string) []Entry {
	if s.historyGeneration != generation {
		s.historyGeneration = generation
		s.history = []Entry{}
	}
	d := v.Diagnostic
	if !d.At.IsZero() {
		at := d.At.UTC().Format(time.RFC3339Nano)
		if len(s.history) == 0 || s.history[0].At != at || s.history[0].Operation != d.Operation {
			entry := Entry{At: at, Operation: d.Operation, ElapsedMS: d.ElapsedMS, Version: d.Version, Result: s.currentProblem(v)}
			s.history = append([]Entry{entry}, s.history[:min(23, len(s.history))]...)
		}
	}
	return slices.Clone(s.history)
}

func (s *Service) GetSnapshot() Snapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	v := s.current()
	s.syncBusiness(v) // Also notice autonomous sidecar restarts.
	generation := s.generation(v)
	idle := s.idle(v)
	available := !s.closed && s.closing == ""
	out := Snapshot{
		Generation: generation, Phase: string(v.Phase), Discovery: string(s.installation.State), Candidates: []Candidate{},
		UpdatedAt:    v.UpdatedAt.UTC().Format(time.RFC3339Nano),
		Stale:        v.ProcessAlive && (v.Stale || time.Since(v.UpdatedAt) > 30*time.Second),
		ProcessAlive: v.ProcessAlive, APIReachable: v.APIReachable, CoreAlive: v.CoreAlive,
		NodeRunning: v.Node.Running, NodeState: v.Node.State, Version: v.Version, CoreVersion: v.CoreVersion,
		Headless: v.Capabilities.Headless, TUNKnown: v.Capabilities.TUNKnown, TUNCapable: v.Capabilities.TUN,
		ProtectionCapable: v.Capabilities.KillSwitch, TUN: v.Node.TUN, SystemProxy: v.Node.SystemProxy,
		Protection: v.Node.KillSwitch, RestartNeeded: v.Node.RestartNeeded, Degraded: v.Degraded, Port: s.managementPort(),
		Problem: s.currentProblem(v), Diagnostics: s.summaries(v, generation), Pending: s.closing,
		CanStart: idle && s.installation.State == sidecar.Found, CanChoose: idle,
		CanStop:    available && (v.ProcessAlive || v.Phase == sidecar.Starting || s.job != nil && s.job.name == "start"),
		CanRefresh: !s.ops.archive && (idle || available && s.job == nil && s.canRefresh(v)),

		TUNPrivilegeWarning:        v.Preflight.TUNPrivilegeWarning,
		KillSwitchPrivilegeWarning: v.Preflight.KillSwitchPrivilegeWarning,
	}
	if s.noticeGeneration == generation {
		out.Notice = s.notice
	}
	if s.backupWarning.Code != "" {
		warning := s.backupWarning
		out.BackupWarning = &warning
	}
	if s.recovery != nil {
		r := s.recovery.view
		out.RestoreRecovery = &r
		out.Stale = out.Stale || r.WriteBlocked
	}
	if s.hasProxy() {
		state := s.proxy.state
		out.Proxy = &state
	}
	if s.proxy.warning.Code != "" {
		p := s.proxy.warning
		out.ProxyWarning = &p
		if out.Notice.Code == "" {
			out.Notice = p
		}
	}
	if s.job != nil && available {
		out.Pending = s.job.name
		out.CanCancel = s.job.name == "start" && v.ProcessAlive
	}
	if v.Node.HasProfile {
		out.ProfileID = strconv.Itoa(v.Node.ProfileID)
	}
	for i, c := range s.installation.Candidates {
		out.Candidates = append(out.Candidates, Candidate{Index: i, Source: sourceName(c.Path, s.source)})
	}
	out.CanOperate = s.canWrite(generation, v)
	return out
}

// Call under mu at dispatch time for business writes. Lifecycle commands
// have separate gates: shutdown must remain possible after a readiness failure.
func (s *Service) canWrite(generation string, v sidecar.Snapshot) bool {
	return !s.restoreBlocked() && s.canOpen(generation, v)
}

func (s *Service) canOpen(generation string, v sidecar.Snapshot) bool {
	age := time.Since(v.UpdatedAt)
	return s.supervisor != nil && s.guard(generation, v).Code == "" && v.CanOperate() &&
		age >= 0 && age <= 30*time.Second && s.supervisor.CanOperate(v.Generation)
}
