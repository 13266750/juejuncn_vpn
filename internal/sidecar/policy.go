package sidecar

import "time"

type ExitAction string

const (
	Stop        ExitAction = "stop"
	Retry       ExitAction = "retry"
	RestartOnce ExitAction = "restart_once"
	Repair      ExitAction = "repair"
)

// ClassifyExit applies only to the long-lived headless process.
func ClassifyExit(status int) (ExitAction, Code) {
	switch status {
	case 0:
		return Stop, OK
	case 3:
		return Stop, InstanceConflict
	case 1:
		return Retry, StartupFault
	case 70:
		return Retry, CoreFault
	case 71:
		return Retry, ProfileStuck
	case 75:
		return RestartOnce, RestartRequested
	case 64:
		return Repair, Usage
	case 78:
		return Repair, Configuration
	default:
		return Stop, UnknownExit
	}
}

type retries struct {
	faults    []time.Time
	requested bool
}

// A single explicit Start owns this budget, including all its descendants.
// A successful status alone must not reset the rolling failure count.
func (r *retries) plan(exit int, now time.Time) (time.Duration, Problem) {
	action, code := ClassifyExit(exit)
	switch action {
	case Retry:
		for len(r.faults) > 0 && now.Sub(r.faults[0]) >= 5*time.Minute {
			r.faults = r.faults[1:]
		}
		if len(r.faults) < 3 {
			delay := 500 * time.Millisecond << len(r.faults)
			r.faults = append(r.faults, now)
			return delay, Problem{Code: code, Retryable: true}
		}
	case RestartOnce:
		if !r.requested {
			r.requested = true
			return 500 * time.Millisecond, Problem{Code: code, Retryable: true}
		}
	default:
		return 0, Problem{Code: code}
	}
	return 0, Problem{Code: RestartLimit, Detail: code}
}

func nextDelay(d time.Duration) time.Duration {
	return min(2*d, 5*time.Second)
}
