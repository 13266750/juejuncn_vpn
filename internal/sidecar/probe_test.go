package sidecar

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	throne "github.com/throneproj/Throne-api"
)

const (
	cleanCheck = "[INFO] build: Throne 1.5.0, Qt 6\n[ OK ] instance: none\n[ OK ] TLS: available\n"
	healthy    = `{"ok":true,"ready":true,"state":"idle","api":"listening","degraded":null}`
	canary     = "sensitive-test-detail"
)

func assertClean(t *testing.T, v any) {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil || bytes.Contains(b, []byte(canary)) || bytes.Contains(b, []byte("api.key")) {
		t.Fatal("unfiltered UI data")
	}
}

func TestParseCheckPrivilegeWarnings(t *testing.T) {
	const tun = "Tun: unavailable: neither Throne nor its core runs elevated"
	const kill = "kill switch: unavailable: neither Throne nor its core runs elevated"
	for _, tc := range []struct {
		input     string
		warnings  int
		tun, kill bool
	}{
		{"[WARN] " + tun + "\r\n[WARN] " + kill + "; kill_switch is off in the settings", 2, true, true},
		{"[WARN] " + tun + " (the core's grant predates an update and must be renewed); " + canary, 1, true, false},
		{"[WARN] " + kill + "; " + canary + "\n  fix: " + canary, 1, false, true},
		{"[WARN] Tun: unavailable: wintun.dll is missing next to the core\n[WARN] Tun owner: " + canary, 2, false, false},
		{"[INFO] " + tun + "\n[ OK ] " + kill + "\n[WARN] " + tun + " extra\n[WARN] unrelated: " + kill, 2, false, false},
	} {
		got := ParseCheck([]byte(cleanCheck+tc.input), 0)
		if got.Warnings != tc.warnings || got.TUNPrivilegeWarning != tc.tun || got.KillSwitchPrivilegeWarning != tc.kill ||
			got.Code != OK || got.Instance != "free" {
			t.Error("preflight warning misclassified")
		}
		assertClean(t, got)
	}
}

func TestParseCheck(t *testing.T) {
	out := cleanCheck + "[WARN] Tun: " + canary + "\r\n  fix: " + canary + "\n[INFO] core: ThroneCore 1.2.3\n"
	c := ParseCheck([]byte(out), 0)
	if c.Code != OK || c.Exit != 0 || c.Version != "1.5.0" || c.Passed != 2 || c.Warnings != 1 || c.Info != 2 || c.Instance != "free" || c.CoreVersion != "1.2.3" {
		t.Fatal("preflight fields")
	}
	assertClean(t, c)
	for _, tt := range []struct {
		line string
		exit int
		code Code
	}{
		{"[FAIL] TLS: unavailable", 1, TLSFailed},
		{"[FAIL] core: missing", 1, CoreFault},
		{"[FAIL] port 9095: in use", 0, PortConflict},
		{"[FAIL] data dir error", 1, DataUnsafe},
		{"[FAIL] API key: invalid", 1, KeyInvalid},
		{"[FAIL] settings: invalid", 1, Configuration},
		{"[FAIL] other", 1, CheckFailed},
		{"", 1, CheckFailed},
		{"", 64, Usage},
		{"", 70, UnknownExit},
		{"", 0, CheckFailed},
		{"[INFO] localized 1.2.3", 0, OK},
		{"[INFO] build: Qt 6.0.0", 0, OK},
		{"[INFO] build: Throne 1.5.0-dev", 0, OK},
	} {
		got := ParseCheck([]byte(tt.line), tt.exit)
		if got.Code != tt.code || got.Version != "" {
			t.Errorf("expected %s got %s", tt.code, got.Code)
		}
	}
	for _, line := range []string{"[INFO] instance: running: headless (PID 10)", "[WARN] instance: the Throne window holds this data dir", "[ OK ] instance: none; something answered"} {
		if c := ParseCheck([]byte(line), 0); c.Instance == "free" {
			t.Fatal("accepted occupied data")
		}
	}
}

func TestParseHealth(t *testing.T) {
	raw := `{"ok":true,"ready":true,"state":"running","api":"listening","degraded":"tun_unavailable","previous_exit":{"at":123,"code":75,"reason":"` + canary + `"},"previous_crash":true,"core_restarts":2,"headless_dialogs":3}`
	h := ParseHealth([]byte(raw), 0)
	if !h.Ready || !h.OK || h.State != "running" || h.API != "listening" || h.Code != OK || h.Degraded != "tun_unavailable" || !h.PreviousCrash || !h.PreviousExit.Known || h.PreviousExit.Code != 75 || h.PreviousExit.At != 123 || h.PreviousExit.Reason != RestartRequested || h.CoreRestarts != 2 || h.HeadlessDialogs != 3 {
		t.Fatal("health fields")
	}
	assertClean(t, h)
	for _, tt := range []struct {
		raw  string
		exit int
		code Code
	}{
		{healthy, 0, OK}, {healthy, 1, Unhealthy}, {healthy, 2, NoAnswer}, {healthy, 75, UnknownExit},
		{"", 2, NoAnswer}, {"", 0, InvalidHealth}, {"{}", 0, InvalidHealth}, {healthy + "\n" + healthy, 0, InvalidHealth},
		{`{"ok":false,"ready":false,"state":"starting","api":"off"}`, 1, HealthStarting},
		{strings.Replace(healthy, "idle", "unknown_state", 1), 0, InvalidHealth},
		{strings.Replace(healthy, "true", "false", 1), 0, Unhealthy},
	} {
		if got := ParseHealth([]byte(tt.raw), tt.exit); got.Code != tt.code {
			t.Errorf("health code %s want %s", got.Code, tt.code)
		}
	}
	for api, want := range map[string]Code{"key_invalid": KeyInvalid, "failed": ListenFailed, "off": APIDisabled, "retrying": ListenRetrying, "address_missing": AddressMissing, canary: InvalidHealth} {
		h := ParseHealth([]byte(strings.Replace(healthy, "listening", api, 1)), 0)
		if h.Code != want {
			t.Errorf("listener code %s want %s", h.Code, want)
		}
		assertClean(t, h)
	}
}

func TestNormalize(t *testing.T) {
	for _, tc := range []struct {
		status int
		code   string
		want   Code
	}{
		{503, "starting", APIStarting}, {401, canary, Refused}, {403, "forbidden", Forbidden}, {409, canary, Conflict},
		{409, "busy", Busy}, {409, "exiting", Exiting}, {503, "restarting", Restarting}, {412, "needs_privileges", NeedsPrivileges},
		{503, "core_unavailable", CoreDown}, {500, canary, APIProblem},
	} {
		err := fmt.Errorf("wrapper: %w", &throne.APIError{Code: tc.code, Status: tc.status, Message: canary})
		got := Normalize(err)
		if got.Code != tc.want || got.Status != tc.status || got.Retryable != (tc.want == APIStarting) {
			t.Errorf("normalized code %s want %s", got.Code, tc.want)
		}
		assertClean(t, got)
	}
	if Normalize(throne.ErrRejected).Code != Refused || Normalize(errors.New(canary)).Code != Unreachable {
		t.Fatal("transport normalization")
	}
}

func TestExitPolicy(t *testing.T) {
	for _, tc := range []struct {
		n      int
		action ExitAction
		code   Code
	}{
		{0, Stop, OK}, {3, Stop, InstanceConflict}, {1, Retry, StartupFault}, {70, Retry, CoreFault}, {71, Retry, ProfileStuck},
		{75, RestartOnce, RestartRequested}, {64, Repair, Usage}, {78, Repair, Configuration}, {999, Stop, UnknownExit},
	} {
		a, c := ClassifyExit(tc.n)
		if a != tc.action || c != tc.code {
			t.Errorf("exit %d", tc.n)
		}
	}
	var r retries
	now := time.Now()
	for i, n := range []int{1, 70, 71} {
		d, p := r.plan(n, now.Add(time.Duration(i)*time.Second))
		if d != 500*time.Millisecond<<i || !p.Retryable {
			t.Fatal("fault backoff")
		}
	}
	if d, p := r.plan(1, now.Add(5*time.Minute-time.Nanosecond)); d != 0 || p.Code != RestartLimit {
		t.Fatal("no cap")
	}
	if d, _ := r.plan(1, now.Add(5*time.Minute)); d == 0 {
		t.Fatal("window did not slide")
	}
	if d, _ := r.plan(75, now); d == 0 {
		t.Fatal("restart request")
	}
	if d, p := r.plan(75, now); d != 0 || p.Code != RestartLimit {
		t.Fatal("repeated 75")
	}
	if nextDelay(4*time.Second) != 5*time.Second {
		t.Fatal("poll cap")
	}
}

func TestAmbiguousReportsStayClosed(t *testing.T) {
	for _, line := range []string{"[ OK ] instance: none", "[ OK ] instance: none (no data dir yet)", "[ OK ] instance: none (the last owner, PID 42, has exited)"} {
		if ParseCheck([]byte(line), 0).Instance != "free" {
			t.Fatal("known empty directory")
		}
	}
	if ParseCheck([]byte(cleanCheck+"[INFO] build: Throne 1.4.0"), 0).Version != "" {
		t.Fatal("contradictory versions")
	}
	for _, line := range []string{"OK] instance: none", "[WARN] instance: none", "[ OK ] instance: none (unexpected)"} {
		if ParseCheck([]byte(line), 0).Instance == "free" {
			t.Fatal("unverified owner")
		}
	}
	for _, state := range []string{"failed", canary} {
		st := goodStatus()
		st.KillSwitch = state
		v := Snapshot{Preflight: ParseCheck([]byte(cleanCheck), 0), Health: ParseHealth([]byte(healthy), 0)}
		if project(&v, st).Code != DegradedState || v.Degraded == "" {
			t.Fatal("protection state")
		}
		assertClean(t, v)
	}
}

func TestHintsNeverEchoDetails(t *testing.T) {
	if (Problem{}).Hint() != "" {
		t.Fatal("successful operation has a warning")
	}
	for _, code := range []Code{NotInstalled, Unsupported, PortConflict, InstanceConflict, Usage, Configuration, Refused, NoAnswer,
		RestartLimit, ShutdownTimeout, CoreDown, Busy, Code(canary)} {
		hint := Problem{Code: code, Detail: Code(canary)}.Hint()
		if hint == "" || strings.Contains(hint, canary) {
			t.Fatal("unsafe or missing repair hint")
		}
	}
}
