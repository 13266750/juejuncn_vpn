package sidecar

import "time"

type Phase string

const (
	Uninstalled Phase = "not_installed"
	Starting    Phase = "starting"
	Ready       Phase = "ready"
	Degraded    Phase = "degraded"
	Failed      Phase = "error"
	Stopping    Phase = "stopping"
	Stopped     Phase = "stopped"
)

type Code string

const (
	OK                 Code = ""
	NotInstalled       Code = "not_installed"
	ChooseInstallation Code = "choose_installation"
	InvalidInstall     Code = "invalid_installation"
	UnsafeInstall      Code = "unsafe_installation"
	MissingCore        Code = "missing_core"
	WrongBinary        Code = "invalid_binary_or_architecture"
	InstallChanged     Code = "installation_changed"
	DataUnsafe         Code = "data_unsafe"
	KeyUnsafe          Code = "key_unsafe"
	KeyInvalid         Code = "key_invalid"
	KeyMissing         Code = "key_missing"
	Usage              Code = "invalid_arguments"
	Configuration      Code = "repair_configuration"
	CheckFailed        Code = "check_failed"
	PortConflict       Code = "port_conflict"
	TLSFailed          Code = "tls_unavailable"
	InstanceConflict   Code = "instance_conflict"
	OwnerUnknown       Code = "owner_unverified"
	Unsupported        Code = "unsupported_version"
	LaunchFailed       Code = "launch_failed"
	ProbeFailed        Code = "probe_failed"
	UnknownExit        Code = "unknown_exit"
	NoAnswer           Code = "health_no_answer"
	InvalidHealth      Code = "invalid_health"
	HealthStarting     Code = "health_starting"
	Unhealthy          Code = "unhealthy"
	APIDisabled        Code = "api_disabled"
	ListenFailed       Code = "listen_failed"
	ListenRetrying     Code = "listen_retrying"
	AddressMissing     Code = "address_missing"
	Unreachable        Code = "api_unreachable"
	APIStarting        Code = "starting"
	Refused            Code = "rejected"
	Forbidden          Code = "forbidden"
	Conflict           Code = "conflict"
	Busy               Code = "busy"
	Exiting            Code = "exiting"
	Restarting         Code = "restarting"
	NeedsPrivileges    Code = "needs_privileges"
	APIProblem         Code = "api_error"
	InvalidStatus      Code = "invalid_status"
	NotHeadless        Code = "not_headless"
	CoreDown           Code = "core_unavailable"
	DegradedState      Code = "degraded"
	StartupTimeout     Code = "startup_timeout"
	ShutdownTimeout    Code = "shutdown_timeout"
	Canceled           Code = "canceled"
	TimedOut           Code = "timeout"
	Inactive           Code = "inactive"
	ChildExited        Code = "child_exited"
	StartupFault       Code = "startup_fault"
	CoreFault          Code = "core_failure"
	ProfileStuck       Code = "profile_stuck"
	RestartRequested   Code = "restart_requested"
	RestartLimit       Code = "restart_limit"
)

// Problem contains only stable, locally selected codes. Detail may give the
// final observation (e.g. no answer) after a deadline or a retry limit.
type Problem struct {
	Code      Code `json:"code"`
	Detail    Code `json:"detail,omitempty"`
	Status    int  `json:"status,omitempty"`
	Retryable bool `json:"retryable"`
}

func (p Problem) Error() string { return string(p.Code) }

type Diagnostic struct {
	At        time.Time `json:"at"`
	Operation string    `json:"operation"`
	ElapsedMS int64     `json:"elapsedMs"`
	Version   string    `json:"version,omitempty"`
	Code      Code      `json:"code,omitempty"`
}

type Capabilities struct {
	Headless   bool `json:"headless"`
	TUNKnown   bool `json:"tunKnown"`
	TUN        bool `json:"tun"`
	KillSwitch bool `json:"killSwitch"`
}

type Node struct {
	State         string `json:"state"`
	Running       bool   `json:"running"`
	HasProfile    bool   `json:"hasProfile"`
	ProfileID     int    `json:"profileId"`
	GroupID       int    `json:"groupId"`
	LastProfileID int    `json:"lastProfileId"`
	RouteID       int    `json:"routeId"`
	TUN           bool   `json:"tun"`
	SystemProxy   bool   `json:"systemProxy"`
	KillSwitch    string `json:"killSwitch"`
	RestartNeeded bool   `json:"restartNeeded"`
}

// Snapshot has value fields only. Zero/empty version means unknown. The node
// state and modes are Throne's view, never proof of an OS proxy change.
type Snapshot struct {
	Phase        Phase        `json:"phase"`
	Generation   uint64       `json:"generation"`
	UpdatedAt    time.Time    `json:"updatedAt"`
	Stale        bool         `json:"stale"`
	ProcessAlive bool         `json:"processAlive"`
	APIReachable bool         `json:"apiReachable"`
	CoreAlive    bool         `json:"coreAlive"`
	Version      string       `json:"version"`
	CoreVersion  string       `json:"coreVersion"`
	Capabilities Capabilities `json:"capabilities"`
	Node         Node         `json:"node"`
	Preflight    Check        `json:"preflight"`
	Health       Health       `json:"health"`
	Degraded     string       `json:"degraded"`
	Problem      Problem      `json:"problem"`
	Diagnostic   Diagnostic   `json:"diagnostic"`
}

func (v Snapshot) CanOperate() bool {
	return v.Phase == Ready && !v.Stale && v.ProcessAlive && v.APIReachable && v.CoreAlive && v.Capabilities.Headless
}
