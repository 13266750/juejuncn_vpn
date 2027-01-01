package sidecar

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"time"

	"github.com/13266750/juejuncn_vpn/internal/local"
)

const (
	DefaultPort           = 9095
	MinimumThroneVersion  = "1.4.0"
	BaselineThroneVersion = "1.5.0"
	// ThroneVersion retains the verified baseline for existing callers.
	ThroneVersion = BaselineThroneVersion
	checkMode     = "--check"
	healthMode    = "--health"
	runMode       = "--headless"
	maxProbeBytes = 64 << 10
)

// Config is populated by the desktop host after discovery and user-lock acquisition.
// Zero values select loopback port 9095 and the default time budgets.
type Config struct {
	Installation    Installation `json:"-"`
	DataDir         string       `json:"-"`
	Port            uint16
	StartupTimeout  time.Duration
	ShutdownTimeout time.Duration
}

type process interface {
	PID() int
	Wait() int
}

type backend interface {
	probe(context.Context, string) ([]byte, int, Code)
	launch() (process, Code)
	connect() (client, Code)
}

type commands struct {
	install    Installation
	data, addr string
}

func newCommands(c Config) commands {
	port := c.Port
	if port == 0 {
		port = DefaultPort
	}
	return commands{c.Installation, c.DataDir, "127.0.0.1:" + strconv.Itoa(int(port))}
}

func (c commands) arguments(mode string) []string {
	args := []string{mode, "--data-dir", c.data, "--api-listen", c.addr, "--restart-mode", "exit", "--no-resume"}
	return args
}

// Keep only OS identity, local runtime and locale variables. No inherited
// Throne, systemd, loader, proxy or command search overrides.
func childEnvironment(lookup func(string) (string, bool)) []string {
	env := []string{}
	for _, name := range []string{"SystemRoot", "WINDIR", "USERPROFILE", "LOCALAPPDATA", "APPDATA", "ProgramData",
		"TEMP", "TMP", "HOME", "TMPDIR", "LANG", "LC_ALL", "XDG_RUNTIME_DIR"} {
		if value, ok := lookup(name); ok {
			env = append(env, name+"="+value)
		}
	}
	return env
}

func (c commands) validate() Code {
	if code := c.install.verify(); code != OK {
		return code
	}
	if local.CheckPrivate(c.data, true) != nil {
		return DataUnsafe
	}
	config := filepath.Join(c.data, "config")
	if err := local.CheckPrivate(config, true); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return OK
		}
		return DataUnsafe
	}
	if err := local.CheckPrivate(filepath.Join(config, "api.key"), false); err != nil && !errors.Is(err, os.ErrNotExist) {
		return KeyUnsafe
	}
	return OK
}

func (c commands) prepare(cmd *exec.Cmd) {
	cmd.Dir = filepath.Dir(c.install.Path)
	cmd.Env = childEnvironment(os.LookupEnv)
	hideConsole(cmd)
	// nil streams use the null device. In particular, do not capture stderr.
}

type limitedOutput struct {
	buf      bytes.Buffer
	overflow bool
}

func (b *limitedOutput) Write(p []byte) (int, error) {
	n := min(len(p), maxProbeBytes-b.buf.Len())
	b.overflow = b.overflow || n < len(p)
	b.buf.Write(p[:n])
	return len(p), nil
}

func (c commands) probe(ctx context.Context, mode string) ([]byte, int, Code) {
	if mode != checkMode && mode != healthMode {
		return nil, -1, Usage
	}
	if code := c.validate(); code != OK {
		return nil, -1, code
	}
	cmd := exec.CommandContext(ctx, c.install.Path, c.arguments(mode)...)
	c.prepare(cmd)
	// Drain and discard excess output so a noisy probe cannot block.
	var out limitedOutput
	cmd.Stdout = &out
	cmd.WaitDelay = time.Second
	err := cmd.Run()
	if ctx.Err() != nil {
		return nil, -1, contextCode(ctx.Err())
	}
	var exit *exec.ExitError
	if out.overflow || err != nil && !errors.As(err, &exit) {
		return nil, -1, ProbeFailed
	}
	return out.buf.Bytes(), cmd.ProcessState.ExitCode(), OK
}

type child struct{ cmd *exec.Cmd }

func (p child) PID() int { return p.cmd.Process.Pid }
func (p child) Wait() int {
	_ = p.cmd.Wait()
	return p.cmd.ProcessState.ExitCode()
}

func (c commands) launch() (process, Code) {
	if code := c.validate(); code != OK {
		return nil, code
	}
	// Startup cancellation and stop deadlines must never kill the daemon.
	cmd := exec.Command(c.install.Path, c.arguments(runMode)...)
	c.prepare(cmd)
	if cmd.Start() != nil {
		return nil, LaunchFailed
	}
	return child{cmd}, OK
}
