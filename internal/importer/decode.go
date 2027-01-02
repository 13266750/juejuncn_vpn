// Package importer processes supplied bytes only. It never opens a URL or file.
package importer

import (
	"bytes"
	"encoding/json"
	"github.com/13266750/juejuncn_vpn/internal/catalog"
	"gopkg.in/yaml.v3"
	"io"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	maxLine   = 16 << 10
	maxEvents = 200000
	maxDepth  = 32
)

type object map[string]any

func issue(code, field, hint string) *catalog.Issue {
	return &catalog.Issue{Code: code, Field: field, Hint: hint}
}
func invalid(field string) *catalog.Issue {
	return issue("invalid_input", field, "字段缺失、格式错误或类型不正确。")
}
func unsupported(field string) *catalog.Issue {
	return issue("unsupported_field", field, "当前不支持该字段或组合，无法无损导入。")
}
func limit(field string) *catalog.Issue {
	return issue("input_limit", field, "内容、条目或嵌套层数超出限制。")
}
func unsafeField(field string) *catalog.Issue {
	return issue("unsafe_input", field, "含有不允许的地址、外部资源或危险选项。")
}

type budget struct{ events, size int }

func (b *budget) take(depth int, s string) *catalog.Issue {
	b.events++
	b.size += len(s)
	if b.events > maxEvents || depth > maxDepth || len(s) > maxLine || b.size > catalog.MaxBytes {
		return limit("document")
	}
	if s != "" && !catalog.Text(s, maxLine) {
		return unsafeField("text")
	}
	return nil
}

func readJSON(data []byte) (object, *catalog.Issue) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var b budget
	var read func(int) (any, *catalog.Issue)
	read = func(depth int) (any, *catalog.Issue) {
		if e := b.take(depth, ""); e != nil {
			return nil, e
		}
		t, e := dec.Token()
		if e != nil {
			return nil, invalid("json")
		}
		switch x := t.(type) {
		case json.Delim:
			switch x {
			case '{':
				m := object{}
				for dec.More() {
					k, err := dec.Token()
					s, ok := k.(string)
					if err != nil || !ok || s == "" {
						return nil, invalid("key")
					}
					if e := b.take(depth, s); e != nil {
						return nil, e
					}
					if _, exists := m[s]; exists {
						return nil, invalid("duplicate_key")
					}
					v, err2 := read(depth + 1)
					if err2 != nil {
						return nil, err2
					}
					m[s] = v
				}
				if _, e := dec.Token(); e != nil {
					return nil, invalid("json")
				}
				return m, nil
			case '[':
				var a []any
				for dec.More() {
					v, err := read(depth + 1)
					if err != nil {
						return nil, err
					}
					a = append(a, v)
				}
				if _, e := dec.Token(); e != nil {
					return nil, invalid("json")
				}
				return a, nil
			}
		case string:
			if e := b.take(depth, x); e != nil {
				return nil, e
			}
			return x, nil
		case bool, json.Number:
			return x, nil
		}
		return nil, invalid("json")
	}
	v, e := read(1)
	if e != nil {
		return nil, e
	}
	m, ok := v.(object)
	if _, err := dec.Token(); err != io.EOF || !ok {
		return nil, invalid("json")
	}
	return m, nil
}

// Bound collection construction before yaml.v3 builds its syntax tree. Count
// punctuation even inside quoted strings, deliberately erring on the safe side.
// Never decode a Node into Go maps via yaml (which would resolve aliases).
func yamlBudget(data []byte) *catalog.Issue {
	depth, events := 0, 0
	for len(data) > 0 {
		line, rest, _ := bytes.Cut(data, []byte{'\n'})
		data = rest
		if len(line) > maxLine*4 {
			return limit("line")
		}
		trim := bytes.TrimLeft(line, " ")
		if len(line)-len(trim) > 128 {
			return limit("depth")
		}
		// A compact block sequence can be deeply nested on one line.
		for rest, n := trim, 0; bytes.HasPrefix(rest, []byte("- ")); n++ {
			if n >= maxDepth {
				return limit("depth")
			}
			rest = bytes.TrimLeft(rest[2:], " ")
		}
		events++
		for _, c := range trim {
			switch c {
			case '[', '{':
				depth++
				events++
			case ']', '}':
				if depth > 0 {
					depth--
				}
			case ',', ':', '-', '?', '&', '*':
				events++
			}
			if depth > maxDepth || events > maxEvents*2 {
				return limit("yaml")
			}
		}
	}
	return nil
}

func readYAML(data []byte) (object, *catalog.Issue) {
	if e := yamlBudget(data); e != nil {
		return nil, e
	}
	d := yaml.NewDecoder(bytes.NewReader(data))
	var doc, extra yaml.Node
	if d.Decode(&doc) != nil || len(doc.Content) != 1 || d.Decode(&extra) != io.EOF {
		return nil, invalid("yaml")
	}
	var b budget
	var walk func(*yaml.Node, int) (any, *catalog.Issue)
	walk = func(n *yaml.Node, depth int) (any, *catalog.Issue) {
		if e := b.take(depth, n.Value); e != nil {
			return nil, e
		}
		if n.Anchor != "" || n.Alias != nil || n.Style&yaml.TaggedStyle != 0 {
			return nil, unsafeField("yaml")
		}
		switch n.Kind {
		case yaml.MappingNode:
			m := object{}
			for i := 0; i < len(n.Content); i += 2 {
				k, e := walk(n.Content[i], depth+1)
				if e != nil {
					return nil, e
				}
				s, ok := k.(string)
				if !ok || s == "" || s == "<<" {
					return nil, invalid("key")
				}
				if _, dup := m[s]; dup {
					return nil, invalid("duplicate_key")
				}
				v, e := walk(n.Content[i+1], depth+1)
				if e != nil {
					return nil, e
				}
				m[s] = v
			}
			return m, nil
		case yaml.SequenceNode:
			var a []any
			for _, child := range n.Content {
				v, e := walk(child, depth+1)
				if e != nil {
					return nil, e
				}
				a = append(a, v)
			}
			return a, nil
		case yaml.ScalarNode:
			switch n.ShortTag() {
			case "!!str":
				return n.Value, nil
			case "!!int":
				return json.Number(n.Value), nil
			case "!!bool":
				return strings.EqualFold(n.Value, "true"), nil
			}
		}
		return nil, invalid("yaml")
	}
	v, e := walk(doc.Content[0], 1)
	if e != nil {
		return nil, e
	}
	m, ok := v.(object)
	if !ok {
		return nil, invalid("yaml")
	}
	return m, nil
}

// Each schema consumes exactly the fields it handles. Children share the
// first failure. Leftover keys never enter diagnostics or generated config.
type state struct{ err *catalog.Issue }
type fields struct {
	*state
	m object
}

func inspect(v any) fields { return (&state{}).from(v, "object") }
func (p *state) from(v any, key string) fields {
	m, ok := v.(object)
	if !ok {
		p.fail(invalid(key))
	}
	return fields{p, m}
}
func (p *state) fail(e *catalog.Issue) {
	if p.err == nil {
		p.err = e
	}
}
func (f fields) has(k string) bool { _, ok := f.m[k]; return ok }
func (f fields) pop(k string) any  { v := f.m[k]; delete(f.m, k); return v }
func (f fields) str(k, def string) string {
	if !f.has(k) {
		return def
	}
	s, ok := f.pop(k).(string)
	if !ok {
		f.fail(invalid(k))
	}
	return s
}
func (f fields) need(k string) string {
	s := f.str(k, "")
	if s == "" {
		f.fail(invalid(k))
	}
	return s
}
func (f fields) boolean(k string, def bool) bool {
	if !f.has(k) {
		return def
	}
	v, ok := f.pop(k).(bool)
	if !ok {
		f.fail(invalid(k))
	}
	return v
}
func number(v string) int {
	n, err := strconv.ParseUint(v, 10, 16)
	if err != nil || strconv.Itoa(int(n)) != v {
		return -1
	}
	return int(n)
}
func (f fields) num(k string, allowString bool) int {
	v := f.pop(k)
	n := -1
	switch x := v.(type) {
	case string:
		if allowString {
			n = number(x)
		}
	case json.Number:
		n = number(string(x))
	}
	if n < 0 {
		f.fail(invalid(k))
	}
	return n
}
func (f fields) child(k string) fields { return f.from(f.pop(k), k) }
func (f fields) list(k string, max int) []any {
	if !f.has(k) {
		return nil
	}
	a, ok := f.pop(k).([]any)
	if !ok {
		f.fail(invalid(k))
	}
	if len(a) > max {
		f.fail(limit(k))
		return nil
	}
	return a
}
func (f fields) one(k string) fields {
	a := f.list(k, 1)
	if len(a) != 1 {
		f.fail(unsupported(k))
		return fields{f.state, nil}
	}
	return f.from(a[0], k)
}
func (f fields) strings(k string, max int) []string {
	var out []string
	for _, x := range f.list(k, max) {
		s, ok := x.(string)
		if !ok || s == "" {
			f.fail(invalid(k))
			break
		}
		out = append(out, s)
	}
	return out
}
func (f fields) expect(k, want string) {
	if f.str(k, want) != want {
		f.fail(unsupported(k))
	}
}
func (f fields) secure(k string) {
	if f.boolean(k, false) {
		f.fail(unsafeField(k))
	}
}
func (f fields) finish() *catalog.Issue {
	for _, k := range []string{"script", "command", "exec", "plugin", "proxy-providers", "rule-providers", "rule_set", "external-ui", "certificate", "certificate_path", "detour", "proxySettings", "experimental", "skip-cert-verify", "insecure", "allowInsecure", "path", "url", "file", "obfs"} {
		if f.has(k) {
			f.err = unsafeField(k)
			return f.err
		}
	}
	for _, k := range []string{"flow", "fp", "alpn", "sni", "peer", "serviceName", "authority", "security", "tls", "token", "encryption", "headerType", "mode", "extra", "ports", "mport", "plugin-opts", "packet-encoding", "udp-over-tcp", "client-fingerprint", "fingerprint", "smux", "h2-opts", "http-opts", "reality-opts", "grpc-opts", "xhttp-opts", "ws-opts", "httpupgrade-opts", "peers", "dns", "auth", "protocol", "network", "transport"} {
		if f.has(k) {
			f.fail(unsupported(k))
			return f.err
		}
	}
	if len(f.m) > 0 {
		f.fail(unsupported("unknown"))
	}
	return f.err
}

func input(data []byte) *catalog.Issue {
	if len(data) > catalog.MaxBytes {
		return limit("bytes")
	}
	if !utf8.Valid(data) || len(bytes.TrimSpace(data)) == 0 || bytes.IndexByte(data, 0) >= 0 {
		return invalid("text")
	}
	return nil
}
