// Package engine supervises a single managed Windows core. It owns no system
// proxy, configuration generation, credential storage or automatic restart.
package engine

import (
	"context"
	"net"
	"path/filepath"
	"strconv"
	"time"

	"github.com/13266750/juejuncn_vpn/internal/corestore"
)

type Kind = corestore.Kind

const (
	SingBox    = corestore.SingBox
	Xray       = corestore.Xray
	Mihomo     = corestore.Mihomo
	MihomoPort = 2082
)

type Phase string

const (
	Stopped          Phase = "stopped"
	Preparing        Phase = "preparing"
	Checking         Phase = "checking"
	Starting         Phase = "starting"
	Probing          Phase = "probing"
	Ready            Phase = "ready"
	Stopping         Phase = "stopping"
	Failed           Phase = "failed"
	RecoveryRequired Phase = "recovery_required"
)

type Code string

const (
	OK                    Code = ""
	Busy                  Code = "busy"
	StaleGeneration       Code = "stale_generation"
	Canceled              Code = "canceled"
	Unsupported           Code = "version_unverified"
	InvalidPlan           Code = "invalid_plan"
	IntegrityFailed       Code = "integrity_failed"
	VersionMismatch       Code = "version_mismatch"
	VersionTimeout        Code = "version_timeout"
	ConfigInvalid         Code = "config_invalid"
	CheckTimeout          Code = "check_timeout"
	JobFailed             Code = "job_failed"
	LaunchFailed          Code = "launch_failed"
	PortInUse             Code = "port_in_use"
	MissingListener       Code = "listener_missing"
	OwnerUnknown          Code = "owner_unknown"
	ListenerReplaced      Code = "listener_replaced"
	UnauthorizedListener  Code = "unexpected_listener"
	ProtocolFailed        Code = "protocol_failed"
	ProbeTimeout          Code = "probe_timeout"
	Exited                Code = "process_exited"
	StopTimeout           Code = "stop_timeout"
	ProxyRecoveryRequired Code = "proxy_recovery_required"
	CleanupPending        Code = "cleanup_pending"
)

type Problem struct {
	Code    Code
	Purpose Purpose
	Port    uint16
}

func problem(c Code) Problem { return Problem{Code: c} }
func (p Problem) Hint() string {
	switch p.Code {
	case OK:
		return ""
	case Busy, StaleGeneration:
		return "状态已变化，请刷新后重新确认。"
	case Canceled:
		return "操作已取消。"
	case Unsupported:
		return "此版本尚未完成 Windows x64 验收。"
	case InvalidPlan, ConfigInvalid, CheckTimeout:
		return "配置或预检未通过，请检查计划和本地入口。"
	case VersionMismatch, VersionTimeout, IntegrityFailed:
		return "程序或配置身份核验未通过，请检查安装。"
	case PortInUse:
		return "本地端口已占用，请修改后重新预览。"
	case MissingListener, ProtocolFailed, ProbeTimeout:
		return "本地代理入口未就绪，请检查端口后重试。"
	case ProxyRecoveryRequired, CleanupPending, OwnerUnknown, StopTimeout:
		return "系统设置或进程归属尚未确认，请先完成恢复。"
	case ListenerReplaced, UnauthorizedListener:
		return "监听地址或归属发生变化，已撤销入口证据。"
	case JobFailed:
		return "无法建立专属进程作业，已阻止启动。"
	default:
		return "内核启动失败或已退出，请检查本地诊断。"
	}
}

type Purpose string

const (
	HTTP     Purpose = "http"
	SOCKS    Purpose = "socks"
	Mixed    Purpose = "mixed"
	ClashAPI Purpose = "clash_api"
	Stats    Purpose = "stats"
)

const loopback = "127.0.0.1"

type Listener struct {
	Purpose Purpose
	Port    uint16
}

func (l Listener) Address() string        { return net.JoinHostPort(loopback, strconv.Itoa(int(l.Port))) }
func (l Listener) problem(c Code) Problem { return Problem{c, l.Purpose, l.Port} }

type Ports struct{ HTTP, SOCKS, ClashAPI, Stats int }

func DefaultPorts() Ports { return Ports{2080, 2081, 2090, 2091} }

// Listeners validates only active purposes. Mixed represents one TCP socket.
func (p Ports) Listeners(k Kind, observe bool) ([]Listener, Problem) {
	if k != SingBox && k != Xray && k != Mihomo {
		return nil, problem(InvalidPlan)
	}
	if p == (Ports{}) {
		p = DefaultPorts()
	}
	var out []Listener
	add := func(use Purpose, port int) bool {
		if port < 1024 || port > 65535 {
			return false
		}
		for _, other := range out {
			if int(other.Port) == port {
				return false
			}
		}
		out = append(out, Listener{use, uint16(port)})
		return true
	}
	if k == Mihomo {
		if observe || p.HTTP == MihomoPort || p.SOCKS == MihomoPort || p.ClashAPI == MihomoPort || p.Stats == MihomoPort {
			return nil, problem(InvalidPlan)
		}
		return []Listener{{Mixed, MihomoPort}}, Problem{}
	}
	if k == SingBox {
		if !add(Mixed, p.HTTP) || observe && !add(ClashAPI, p.ClashAPI) {
			return nil, problem(InvalidPlan)
		}
	} else if !add(HTTP, p.HTTP) || !add(SOCKS, p.SOCKS) || observe && !add(Stats, p.Stats) {
		return nil, problem(InvalidPlan)
	}
	return out, Problem{}
}

type Capabilities struct {
	Verified, Mixed, ClashAPI, Stats, TUN bool
}

// Plan is built by the host after rendering, never deserialized from the UI.
// ConfigDigest is computed over the exact immutable bytes written by render.
type Plan struct {
	Kind         Kind
	Version      string
	Revision     uint64
	Ports        Ports
	Observe      bool
	TUN          bool
	Config       string   `json:"-"`
	ConfigDigest [32]byte `json:"-"`
}

type EntryEvidence struct {
	Generation  string
	Revision    uint64
	Kind        Kind
	Version     string
	HTTP, SOCKS uint16
	VerifiedAt  time.Time
}

type Snapshot struct {
	Generation   string
	Revision     uint64
	Kind         Kind
	Version      string
	Phase        Phase
	Stale        bool
	Problem      Problem
	Evidence     EntryEvidence
	Capabilities Capabilities
}

func (s Snapshot) CanOperate() bool {
	return s.Phase == Ready && !s.Stale && s.Evidence.Generation != "" && s.Generation == s.Evidence.Generation
}

type Driver interface {
	InspectVersion() []string
	Check(config string) []string
	StartSpec(config string) []string
	Probe(context.Context, backend, *child, []Listener) Problem
	Stop(process) bool
	Capabilities(corestore.Capabilities) Capabilities
}

type singDriver struct{ common }
type xrayDriver struct{ common }
type mihomoDriver struct{ common }
type common struct{}

func driver(k Kind) Driver {
	switch k {
	case SingBox:
		return singDriver{}
	case Xray:
		return xrayDriver{}
	case Mihomo:
		return mihomoDriver{}
	default:
		return nil
	}
}

func (common) InspectVersion() []string          { return []string{"version"} }
func (singDriver) Check(cfg string) []string     { return []string{"check", "-c", cfg} }
func (singDriver) StartSpec(cfg string) []string { return []string{"run", "-c", cfg} }
func (xrayDriver) Check(cfg string) []string     { return []string{"run", "-test", "-config", cfg} }
func (xrayDriver) StartSpec(cfg string) []string { return []string{"run", "-config", cfg} }
func (singDriver) Capabilities(c corestore.Capabilities) Capabilities {
	return Capabilities{Verified: c.Verified, Mixed: true, ClashAPI: c.Verified && c.Observation, TUN: c.Verified && c.TUN}
}
func (xrayDriver) Capabilities(c corestore.Capabilities) Capabilities {
	return Capabilities{Verified: c.Verified, Stats: c.Verified && c.Observation}
}
func (mihomoDriver) InspectVersion() []string { return []string{"-v"} }
func (mihomoDriver) Check(cfg string) []string {
	return []string{"-t", "-d", filepath.Dir(cfg), "-f", cfg}
}
func (mihomoDriver) StartSpec(cfg string) []string {
	return []string{"-d", filepath.Dir(cfg), "-f", cfg}
}
func (mihomoDriver) Capabilities(c corestore.Capabilities) Capabilities {
	return Capabilities{Verified: c.Verified, Mixed: true}
}
func (common) Stop(p process) bool { return p.interrupt() }
