//go:build windows && amd64 && m2real

package render

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"github.com/13266750/juejuncn_vpn/internal/catalog"
	"github.com/13266750/juejuncn_vpn/internal/importer"
	"github.com/13266750/juejuncn_vpn/internal/local"
)

// TestM2RealPreflight is for an isolated VM with independently verified
// official executables. Only an absent executable setting may skip a suite.
func TestM2RealPreflight(t *testing.T) {
	for _, suite := range []struct{ kind, key string }{
		{catalog.SingBox, "M2_SINGBOX_EXE"}, {catalog.Xray, "M2_XRAY_EXE"},
	} {
		t.Run(suite.kind, func(t *testing.T) {
			exe := os.Getenv(suite.key)
			if exe == "" {
				t.Skipf("stage=unset variable=%s", suite.key)
			}
			if !filepath.IsAbs(exe) || !strings.EqualFold(filepath.Ext(exe), ".exe") || !local.SafeArchivePath(exe) {
				t.Fatal("stage=program_path")
			}
			fi, err := os.Lstat(exe)
			if err != nil || !fi.Mode().IsRegular() {
				t.Fatal("stage=program_file")
			}
			system, err := windows.GetSystemWindowsDirectory()
			if err != nil || system == "" {
				t.Fatal("stage=system_directory")
			}
			for _, tc := range m2Scenarios(t, suite.kind) {
				t.Run(tc.name, func(t *testing.T) {
					m2Check(t, suite.kind, exe, system, tc)
				})
			}
		})
	}
}

type m2Scenario struct {
	name, format, input string
	nodes, rules        int
}

func m2Scenarios(t *testing.T, kind string) []m2Scenario {
	t.Helper()
	vmess := `{"v":"2","add":"vm.example","port":"443","aid":"0","id":"` + uuid + `","net":"ws","path":"/test","host":"ws.example","tls":"tls","sni":"vm.example","scy":"auto"}`
	const mixed = `proxies:
  - {name: A, type: trojan, server: a.example, port: 443, password: synthetic-a}
  - {name: B, type: ss, server: b.example, port: 8443, cipher: aes-256-gcm, password: synthetic-b}
proxy-groups:
  - {name: choice, type: select, proxies: [A, B]}
rules:
  - DOMAIN,second.example,B
  - DOMAIN-SUFFIX,direct.example,DIRECT
  - IP-CIDR,10.0.0.0/8,REJECT
  - MATCH,choice`
	cases := []m2Scenario{
		{"vmess-ws-tls", catalog.Links, "vmess://" + base64.StdEncoding.EncodeToString([]byte(vmess)), 1, 0},
		{"vless-tcp-tls", catalog.Links, "vless://" + uuid + "@vl.example:443?encryption=none&type=tcp&security=tls&sni=vl.example", 1, 0},
		{"trojan-tcp-tls", catalog.Links, "trojan://synthetic-trojan@tr.example:443?type=tcp&security=tls&sni=tr.example", 1, 0},
		{"shadowsocks-aes-256-gcm", catalog.Links, "ss://" + base64.RawURLEncoding.EncodeToString([]byte("aes-256-gcm:synthetic-ss")) + "@ss.example:8443", 1, 0},
		{"mixed-routing", catalog.Clash, mixed, 2, 3},
	}
	if kind == catalog.SingBox {
		return append(cases, m2Scenario{"hysteria2", catalog.Links, "hy2://synthetic-hy@hy.example:443?sni=hy.example", 1, 0})
	}
	// Only a fresh public value goes into the synthetic share link.
	key, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal("stage=synthetic_public_key")
	}
	public := base64.RawURLEncoding.EncodeToString(key.PublicKey().Bytes())
	return append(cases, m2Scenario{"vless-reality-vision", catalog.Links, "vless://" + uuid + "@reality.example:443?encryption=none&type=tcp&security=reality&flow=xtls-rprx-vision&sni=site.example&fp=chrome&sid=1234abcd&pbk=" + public, 1, 0})
}

func m2Check(t *testing.T, kind, exe, system string, tc m2Scenario) {
	t.Helper()
	start := time.Now()
	stage, exit := "import", -1
	defer func() {
		t.Logf("scenario=%s kernel=%s checkExit=%d elapsed=%s stage=%s", tc.name, kind, exit, time.Since(start).Round(time.Millisecond), stage)
	}()
	result := importer.Preview(catalog.Empty(), []byte(tc.input), importer.Options{Format: tc.format})
	s, ok := result.Candidate()
	if !ok || len(result.Errors) != 0 {
		t.Fatalf("stage=import errors=%d", len(result.Errors))
	}
	stage = "render"
	// These test-only capabilities exercise encoders, never approve a release.
	o := syntheticOptions()
	o.Kind = kind
	p, e := Build(s, o)
	if e != nil {
		t.Fatalf("stage=render code=%s field=%s", e.Code, e.Field)
	}
	summary := p.Summary()
	stage = "contract"
	if summary.Kind != kind || summary.Mode != Manual || summary.Observe || summary.Nodes != tc.nodes || summary.Rules != tc.rules {
		t.Fatal("stage=plan_contract")
	}
	b := p.Config()
	defer clear(b)
	var c struct {
		Inbounds                 []struct{ Type, Protocol, Listen string }
		API, Experimental, Stats json.RawMessage
	}
	if json.Unmarshal(b, &c) != nil || len(c.Inbounds) != len(summary.Listeners) || len(c.Inbounds) == 0 || c.API != nil || c.Experimental != nil || c.Stats != nil {
		t.Fatal("stage=config_contract")
	}
	for i, in := range c.Inbounds {
		if in.Listen != loopback || in.Type+in.Protocol != string(summary.Listeners[i].Purpose) {
			t.Fatal("stage=inbound_contract")
		}
	}
	stage = "private_runtime"
	dir := filepath.Join(t.TempDir(), "runtime")
	if local.EnsurePrivateDir(dir) != nil {
		t.Fatal("stage=runtime_acl")
	}
	cfg := filepath.Join(dir, "config.json")
	f, err := os.OpenFile(cfg, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal("stage=config_create")
	}
	defer func() {
		if os.Remove(cfg) != nil {
			t.Error("stage=config_cleanup")
		}
	}()
	if local.CheckPrivate(cfg, false) != nil {
		f.Close()
		t.Fatal("stage=config_acl")
	}
	_, writeErr := f.Write(b)
	if closeErr := f.Close(); writeErr != nil || closeErr != nil {
		t.Fatal("stage=config_write")
	}
	args := []string{"check", "-c", cfg}
	if kind == catalog.Xray {
		args = []string{"run", "-test", "-config", cfg}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.Dir = dir
	cmd.Env = []string{"SystemRoot=" + system}
	// Unset standard streams go to the null device. Never include command,
	// process output, raw OS errors or the generated config in a failure.
	stage = "start"
	if cmd.Start() != nil {
		t.Fatal("stage=check_start")
	}
	stage = "check"
	err = cmd.Wait()
	if cmd.ProcessState != nil {
		exit = cmd.ProcessState.ExitCode()
	}
	if ctx.Err() != nil {
		stage = "timeout"
		t.Fatal("stage=check_timeout")
	}
	if err != nil || exit != 0 {
		t.Fatal("stage=check_failed")
	}
	stage = "passed"
}
