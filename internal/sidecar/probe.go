package sidecar

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
)

// Check retains evidence from --check without storing paths, usernames,
// command suggestions or the raw instance description.
type Check struct {
	Exit        int    `json:"exit"`
	Passed      int    `json:"passed"`
	Info        int    `json:"info"`
	Warnings    int    `json:"warnings"`
	Failures    int    `json:"failures"`
	Version     string `json:"version"`
	CoreVersion string `json:"coreVersion"`
	Instance    string `json:"instance"`
	Code        Code   `json:"code"`
	pid         int
	listener    string

	TUNPrivilegeWarning        bool `json:"tunPrivilegeWarning"`
	KillSwitchPrivilegeWarning bool `json:"killSwitchPrivilegeWarning"`
}

const (
	maxVersionLength = 64 // Same bound as the release tag.
	versionNumber    = `(?:0|[1-9][0-9]*)`
	stableVersion    = versionNumber + `\.` + versionNumber + `\.` + versionNumber
)

var (
	freeLine    = regexp.MustCompile(`^instance: none(?: \((?:no data dir yet|the last owner, PID [0-9]+, has exited)\))?$`)
	buildLine   = regexp.MustCompile(`^build:\s*Throne\s+v?(` + stableVersion + `)(?:,|$)`)
	coreLine    = regexp.MustCompile(`^core:\s*ThroneCore\s+v?([0-9]{1,4}\.[0-9]{1,4}\.[0-9]{1,4})(?:,|$)`)
	ownedLine   = regexp.MustCompile(`^instance: running: headless \(PID ([0-9]+)(?:, [^)]*)?\); connection [a-z]+, API listening \((127\.0\.0\.1:[0-9]+)\)$`)
	versionText = regexp.MustCompile(`^` + stableVersion + `$`)
)

// SupportedVersion accepts only canonical stable runtime versions. Compare
// decimal components by length and then digits to avoid integer overflow.
func SupportedVersion(v string) bool {
	if len(v) > maxVersionLength || !versionText.MatchString(v) {
		return false
	}
	minimum := strings.Split(MinimumThroneVersion, ".")
	for i, part := range strings.Split(v, ".") {
		if len(part) != len(minimum[i]) {
			return len(part) > len(minimum[i])
		}
		if part != minimum[i] {
			return part > minimum[i]
		}
	}
	return true
}

func ParseCheck(output []byte, exit int) Check {
	c := Check{Exit: exit, Instance: "unknown"}
	buildSeen := false
	for line := range strings.SplitSeq(string(output), "\n") {
		tag, body, ok := strings.Cut(strings.TrimSpace(line), "]")
		if !ok {
			continue
		}
		body = strings.TrimSpace(body)
		switch tag {
		case "[ OK ":
			c.Passed++
		case "[INFO":
			c.Info++
		case "[WARN":
			c.Warnings++
			// Throne 1.5.0 Windows has no machine-readable warning codes.
			// Match only the known reason, ignoring grant and settings notes.
			reason, _, _ := strings.Cut(body, ";")
			switch strings.TrimSuffix(reason, " (the core's grant predates an update and must be renewed)") {
			case "Tun: unavailable: neither Throne nor its core runs elevated":
				c.TUNPrivilegeWarning = true
			case "kill switch: unavailable: neither Throne nor its core runs elevated":
				c.KillSwitchPrivilegeWarning = true
			}
		case "[FAIL":
			c.Failures++
			if c.Code == OK {
				switch {
				case strings.HasPrefix(body, "port "):
					c.Code = PortConflict
				case strings.HasPrefix(body, "TLS:"):
					c.Code = TLSFailed
				case strings.HasPrefix(body, "core:"):
					c.Code = CoreFault
				case strings.HasPrefix(body, "data dir "):
					c.Code = DataUnsafe
				case strings.HasPrefix(body, "API key:"):
					c.Code = KeyInvalid
				case strings.HasPrefix(body, "settings:"):
					c.Code = Configuration
				default:
					c.Code = CheckFailed
				}
			}
		default:
			continue
		}
		if strings.HasPrefix(body, "build:") {
			if fields := buildLine.FindStringSubmatch(body); !buildSeen && fields != nil && len(fields[1]) <= maxVersionLength {
				c.Version = fields[1]
			} else {
				c.Version = ""
			}
			buildSeen = true
		}
		if fields := coreLine.FindStringSubmatch(body); fields != nil {
			c.CoreVersion = fields[1]
		}
		if strings.HasPrefix(body, "instance:") {
			if c.Instance != "unknown" {
				c.Instance = "conflict"
				continue
			}
			switch {
			case tag == "[ OK " && freeLine.MatchString(body):
				c.Instance = "free"
			case strings.HasPrefix(body, "instance: running:"):
				c.Instance = "running"
				if fields := ownedLine.FindStringSubmatch(body); fields != nil {
					c.pid, _ = strconv.Atoi(fields[1])
					c.listener = fields[2]
				}
			default:
				c.Instance = "conflict"
			}
		}
	}
	switch exit {
	case 0:
		if c.Passed+c.Info+c.Warnings+c.Failures == 0 {
			c.Code = CheckFailed
		}
	case 1:
		if c.Code == OK {
			c.Code = CheckFailed
		}
	case 64:
		c.Code = Usage
	default:
		c.Code = UnknownExit
	}
	return c
}

type PreviousExit struct {
	Known  bool  `json:"known"`
	Code   int   `json:"code"`
	At     int64 `json:"at"`
	Reason Code  `json:"reason"`
}

type Health struct {
	Exit            int          `json:"exit"`
	OK              bool         `json:"ok"`
	Ready           bool         `json:"ready"`
	API             string       `json:"api"`
	State           string       `json:"state"`
	Degraded        string       `json:"degraded"`
	PreviousCrash   bool         `json:"previousCrash"`
	PreviousExit    PreviousExit `json:"previousExit"`
	StuckSeconds    int64        `json:"stuckSeconds"`
	CoreRestarts    int          `json:"coreRestarts"`
	HeadlessDialogs int          `json:"headlessDialogs"`
	Code            Code         `json:"code"`
}

func known(value string, values ...string) string {
	for _, v := range values {
		if value == v {
			return v
		}
	}
	return "unknown"
}

func degradation(value string) string {
	return known(value, "", "core_gave_up", "core_unavailable", "kill_switch_failed", "api_unavailable",
		"tun_unavailable", "resume_suppressed", "vpn_auth_failed", "vpn_challenge_pending")
}

func nodeState(value string) string {
	return known(value, "idle", "connecting", "running", "stopping")
}

// ParseHealth decodes the compact JSON line only. Previous exit reasons are
// derived from the documented numeric codes; free-form text is discarded.
func ParseHealth(output []byte, exit int) Health {
	h := Health{Exit: exit}
	switch exit {
	case 2:
		h.Code = NoAnswer
		return h
	case 0, 1:
	default:
		h.Code = UnknownExit
		return h
	}
	var wire struct {
		OK, Ready            *bool
		API, State, Degraded string
		PreviousCrash        bool `json:"previous_crash"`
		PreviousExit         *struct {
			Code *int
			At   int64
		} `json:"previous_exit"`
		Stuck    int64 `json:"stuck_s"`
		Restarts int   `json:"core_restarts"`
		Dialogs  int   `json:"headless_dialogs"`
	}
	line := bytes.TrimSpace(output)
	if bytes.ContainsAny(line, "\r\n") || json.Unmarshal(line, &wire) != nil || wire.OK == nil || wire.Ready == nil {
		h.Code = InvalidHealth
		return h
	}
	h.OK, h.Ready = *wire.OK, *wire.Ready
	h.PreviousCrash = wire.PreviousCrash
	if p := wire.PreviousExit; p != nil && p.Code != nil {
		_, reason := ClassifyExit(*p.Code)
		h.PreviousExit = PreviousExit{Known: true, Code: *p.Code, At: p.At, Reason: reason}
	}
	h.StuckSeconds, h.CoreRestarts, h.HeadlessDialogs = wire.Stuck, wire.Restarts, wire.Dialogs
	h.Degraded = degradation(wire.Degraded)
	h.State = nodeState(wire.State)
	if wire.State == "starting" {
		h.State = "starting"
	}
	h.API = known(wire.API, "listening", "key_invalid", "failed", "retrying", "address_missing", "off")
	switch {
	case h.API == "key_invalid":
		h.Code = KeyInvalid
	case !h.Ready || h.State == "starting":
		h.Code = HealthStarting
	case h.API == "off":
		h.Code = APIDisabled
	case h.API == "failed":
		h.Code = ListenFailed
	case h.API == "retrying":
		h.Code = ListenRetrying
	case h.API == "address_missing":
		h.Code = AddressMissing
	case h.API != "listening" || h.State == "unknown":
		h.Code = InvalidHealth
	case exit != 0 || !h.OK || h.StuckSeconds > 0:
		h.Code = Unhealthy
	}
	return h
}
