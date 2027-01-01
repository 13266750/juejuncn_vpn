package render

import (
	"bytes"
	"strings"
	"testing"
)

const (
	m2DiagnosticLimit = 600
	m2StreamLimit     = (m2DiagnosticLimit - len("stage=check_timeout stdout= stderr=")) / 2
	m2LineLimit       = 8 << 10
)

// Match specific error phrases, not arbitrary words from a path or a value.
// Only the fixed codes on the right can reach the log. Put causes before the
// generic stages in case the summary needs to be capped.
var m2Markers = [...]struct{ phrase, code string }{
	{"has been removed", "removed"},
	{"settings.vnext", "settings.vnext"},
	{"settings.servers", "settings.servers"},
	{"access is denied", "access_denied"},
	{"permission denied", "permission_denied"},
	{"the system cannot find", "not_found"},
	{"no such file or directory", "missing_file"},
	{"unknown field", "unknown_field"},
	{"cannot unmarshal", "type_mismatch"},
	{"invalid character", "invalid_json"},
	{"unexpected end", "unexpected_end"},
	{"invalid uuid", "invalid_uuid"},
	{"unknown cipher method", "method"},
	{"unsupported cipher method", "unsupported_method"},
	{"unknown security", "security"},
	{"unknown transport", "transport"},
	{"unknown protocol", "protocol"},
	{"unknown fingerprint", "fingerprint"},
	{`unknown "fingerprint"`, "unknown_fingerprint"},
	{`invalid "fingerprint"`, "invalid_fingerprint"},
	{`invalid "password"`, "invalid_password"},
	{`invalid "shortid"`, "shortId"},
	{`please add/set "encryption"`, "missing_encryption"},
	{`unsupported "encryption"`, "unsupported_encryption"},
	{`"flow" doesn't support`, "flow"},
	{"failed to build reality", "reality"},
	{"failed to build tls", "tls"},
	{"failed to build stream settings", "streamSettings"},
	{"failed to build routing", "routing"},
	{"failed to build inbound", "inbound"},
	{"failed to build outbound", "outbound"},
	{"failed to load outbound", "load_outbound"},
	{"failed to create server", "create_server"},
	{"failed to load config", "load_config"},
	{"failed to read config", "read_config"},
	{"decode config", "decode_config"},
	{"failed to start", "start"},
}

// Each pipe retains at most 300 bytes, regardless of input size. A half-window
// overlap recognizes phrases split across windows or arbitrary Write calls.
// Only commit matches at end of line so an oversized line is discarded whole.
type m2Output struct {
	window           [m2DiagnosticLimit / 2]byte
	used, lineBytes  int
	pending, matched [len(m2Markers)]bool
	nonempty, long   bool
}

func (w *m2Output) Write(p []byte) (int, error) {
	w.nonempty = w.nonempty || len(p) != 0
	for _, b := range p {
		if b == '\n' {
			w.finishLine()
			continue
		}
		if w.lineBytes > m2LineLimit {
			continue
		}
		w.lineBytes++
		if w.lineBytes > m2LineLimit {
			w.long = true
			continue
		}
		if w.used == len(w.window) {
			w.scan()
			w.used = copy(w.window[:], w.window[len(w.window)/2:])
		}
		if b >= 'A' && b <= 'Z' {
			b += 'a' - 'A'
		}
		w.window[w.used] = b
		w.used++
	}
	return len(p), nil
}

func (w *m2Output) scan() {
	for i, marker := range m2Markers {
		if !w.pending[i] && bytes.Contains(w.window[:w.used], []byte(marker.phrase)) {
			w.pending[i] = true
		}
	}
}

func (w *m2Output) finishLine() {
	if w.used == 0 {
		return
	}
	if w.lineBytes <= m2LineLimit {
		w.scan()
		for i, hit := range w.pending {
			w.matched[i] = w.matched[i] || hit
		}
	}
	clear(w.window[:])
	clear(w.pending[:])
	w.used, w.lineBytes = 0, 0
}

func (w *m2Output) summary() string {
	if !w.nonempty {
		return "empty"
	}
	var result strings.Builder
	if w.long {
		result.WriteString("oversize")
	}
	for i, hit := range w.matched {
		if !hit {
			continue
		}
		code := m2Markers[i].code
		// Reserve room for stage and stream labels. Never cut a code in half.
		if result.Len()+1+len(code) > m2StreamLimit {
			break
		}
		if result.Len() > 0 {
			result.WriteByte(',')
		}
		result.WriteString(code)
	}
	if result.Len() == 0 {
		return "unrecognized"
	}
	return result.String()
}

func m2Diagnostic(stdout, stderr *m2Output) string {
	return "stdout=" + stdout.summary() + " stderr=" + stderr.summary()
}

func TestM2DiagnosticRedaction(t *testing.T) {
	var out, errOut m2Output
	if m2Diagnostic(&out, &errOut) != "stdout=empty stderr=empty" {
		t.Fatal("unexpected empty stream summary")
	}
	noise := "xray banner\r\nThe feature is deprecated and will be removed soon\n" +
		`D:\fixture\synthetic-user\runtime\config.json` + "\x00\x1b[31m\t" + marker + uuid +
		` https://private.example/?secret=` + strings.Repeat("af", 32) + "\r\n" +
		`{"settings":{"flow":"synthetic","password":"` + marker + `","encryption":"none"}}` + "\r\n"
	out.Write([]byte(noise))
	if out.summary() != "unrecognized" {
		t.Fatal("unexpected diagnosis for noise or deprecation")
	}
	msg := "Failed to start: failed to load config files: " + noise +
		strings.Repeat("x", len(out.window)-4) + `failed to build outbound handler for protocol VMess > The feature VMess outbound "settings.vnext" has been removed`
	for _, b := range []byte(msg) {
		out.Write([]byte{b})
	}
	errOut.Write([]byte(`Failed to build REALITY config > invalid "password": ` + marker + "\r\n" + noise))
	out.finishLine()
	errOut.finishLine()
	if m2Diagnostic(&out, &errOut) != "stdout=removed,settings.vnext,outbound,load_config,start stderr=invalid_password,reality" {
		t.Fatal("unexpected fixed diagnostic codes")
	}
	if out.window != [m2DiagnosticLimit / 2]byte{} || errOut.window != [m2DiagnosticLimit / 2]byte{} {
		t.Fatal("raw output retained after drain")
	}
}

func TestM2DiagnosticLimits(t *testing.T) {
	var out, errOut m2Output
	large := []byte("failed to start " + strings.Repeat("x", 1<<20) + "\nsettings.servers\n")
	if n, err := out.Write(large); n != len(large) || err != nil {
		t.Fatal("short drain")
	}
	if out.summary() != "oversize,settings.servers" {
		t.Fatal("oversized line affected adjacent diagnostics")
	}
	for _, item := range m2Markers {
		if len(item.phrase) > len(out.window)/2 {
			t.Fatal("diagnostic phrase exceeds window overlap")
		}
		line := []byte(item.phrase + "\n")
		out.Write(line)
		errOut.Write(line)
	}
	if len("stage=check_timeout "+m2Diagnostic(&out, &errOut)) > m2DiagnosticLimit {
		t.Fatal("combined diagnostic limit exceeded")
	}
}
