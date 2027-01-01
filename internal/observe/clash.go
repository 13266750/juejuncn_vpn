package observe

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/13266750/juejuncn_vpn/internal/engine"
)

const (
	maxSnapshot = 2 << 20
	maxFrame    = 4096
)

type clash struct {
	address, secret string
	outbounds       map[string]int
	owns            func(context.Context) bool
}

func (*clash) Format(f fmt.State, _ rune) { fmt.Fprint(f, "[local statistics]") }

// NewClash receives only trusted data from the rendered plan. A port can
// never supply a scheme, a hostname, a path or a query string.
func NewClash(port uint16, secret string, outbounds map[string]int, owns func(context.Context) bool) Source {
	if port < 1024 || secret == "" || strings.ContainsAny(secret, " \r\n\t") || owns == nil {
		return nil
	}
	return &clash{address: (engine.Listener{Purpose: engine.ClashAPI, Port: port}).Address(),
		secret: secret, outbounds: maps.Clone(outbounds), owns: owns}
}

// Use RoundTrip directly: no redirects, cookies, environment proxy, retries
// on a pooled connection or transparent decompression. Bind the dial to
// the original request, since Transport may detach its dial context.
func (c *clash) open(ctx context.Context, stream bool) (io.ReadCloser, error) {
	path := "/connections"
	if stream {
		path = "/traffic"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+c.address+path, nil)
	if err != nil {
		return nil, errUnavailable
	}
	req.Header.Set("Authorization", "Bearer "+c.secret)
	req.Header.Set("User-Agent", "")
	t := &http.Transport{
		DisableKeepAlives: true, DisableCompression: true, MaxResponseHeaderBytes: 16 << 10,
		ResponseHeaderTimeout: maxAge,
		DialContext: func(_ context.Context, _, addr string) (net.Conn, error) {
			if addr != c.address || ctx.Err() != nil || !c.owns(ctx) {
				return nil, errUnavailable
			}
			conn, err := (&net.Dialer{}).DialContext(ctx, "tcp4", c.address)
			if err != nil {
				return nil, errUnavailable
			}
			// No HTTP bytes (in particular the bearer) before this check.
			if !c.owns(ctx) || ctx.Err() != nil {
				conn.Close()
				return nil, errUnavailable
			}
			return conn, nil
		},
	}
	resp, err := t.RoundTrip(req)
	if err != nil {
		return nil, errUnavailable
	}
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Encoding") != "" {
		resp.Body.Close()
		return nil, errUnavailable
	}
	return resp.Body, nil
}

func (c *clash) Snapshot(ctx context.Context) (Sample, error) {
	ctx, stop := context.WithTimeout(ctx, interval)
	defer stop()
	body, err := c.open(ctx, false)
	if err != nil {
		return Sample{}, errUnavailable
	}
	defer body.Close()
	data, err := io.ReadAll(io.LimitReader(body, maxSnapshot+1))
	if err != nil || len(data) > maxSnapshot || ctx.Err() != nil {
		return Sample{}, errUnavailable
	}
	return c.decode(data)
}

type wireRow struct {
	Metadata         struct{ Network string }
	Chains           []string
	Start            string
	Upload, Download *uint64
}

func (c *clash) decode(data []byte) (Sample, error) {
	var w struct {
		UploadTotal, DownloadTotal *uint64
		Connections                *json.RawMessage
	}
	if !validDocument(data) || json.Unmarshal(data, &w) != nil ||
		(w.UploadTotal == nil) != (w.DownloadTotal == nil) ||
		w.UploadTotal == nil && w.Connections == nil {
		return Sample{}, errUnavailable
	}
	s := Sample{}
	if w.UploadTotal != nil {
		s.Totals = &Counters{*w.UploadTotal, *w.DownloadTotal}
	}
	if w.Connections != nil {
		// The preflight has validated the entire document. Bind only the
		// retained prefix, even for arrays with many thousands of tiny rows.
		rows := json.NewDecoder(bytes.NewReader(*w.Connections))
		if tok, err := rows.Token(); err != nil || tok != json.Delim('[') {
			return Sample{}, errUnavailable
		}
		s.Rows = []Record{}
		for rows.More() {
			if len(s.Rows) == MaxConnections {
				s.Truncated = true
				break
			}
			var x wireRow
			if rows.Decode(&x) != nil || x.Upload == nil || x.Download == nil {
				return Sample{}, errUnavailable
			}
			r := Record{Bytes: Counters{*x.Upload, *x.Download}}
			switch x.Metadata.Network {
			case "tcp", "udp":
				r.Protocol = x.Metadata.Network
			}
			if len(x.Chains) == 1 {
				r.Outbound = c.outbounds[x.Chains[0]]
			}
			r.Started, _ = time.Parse(time.RFC3339Nano, x.Start)
			s.Rows = append(s.Rows, r)
		}
	}
	return s, nil
}

func (c *clash) Stream(parent context.Context, publish func(Counters)) error {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	// Bound a stalled stream even if the peer trickles a partial line.
	watchdog := time.AfterFunc(maxAge, cancel)
	defer watchdog.Stop()
	body, err := c.open(ctx, true)
	if err != nil {
		return errUnavailable
	}
	defer body.Close()
	r := bufio.NewReaderSize(body, maxFrame)
	var last time.Time
	for ctx.Err() == nil {
		line, err := r.ReadSlice('\n')
		var frame struct{ Up, Down *uint64 }
		if err != nil || !validDocument(line) || json.Unmarshal(line, &frame) != nil ||
			frame.Up == nil || frame.Down == nil || time.Since(last) < interval/10 {
			return errUnavailable
		}
		if !watchdog.Reset(maxAge) || ctx.Err() != nil {
			return errUnavailable
		}
		last = time.Now()
		publish(Counters{*frame.Up, *frame.Down})
	}
	return errUnavailable
}

// Bound even ignored metadata before binding fields. Duplicate keys
// (including case variants recognized by encoding/json) are ambiguous.
func validDocument(data []byte) bool {
	if !utf8.Valid(data) {
		return false
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	budget := 100000
	var value func(int) bool
	value = func(depth int) bool {
		budget--
		if depth > 32 || budget < 0 {
			return false
		}
		t, err := d.Token()
		if err != nil {
			return false
		}
		switch x := t.(type) {
		case string:
			return len(x) <= 16<<10
		case json.Delim:
			keys := make(map[string]bool)
			for d.More() {
				if x == '{' {
					k, err := d.Token()
					name, ok := k.(string)
					if err != nil || !ok || len(name) > 256 {
						return false
					}
					name = strings.ToUpper(name)
					if keys[name] {
						return false
					}
					keys[name] = true
				}
				if !value(depth + 1) {
					return false
				}
			}
			_, err = d.Token()
			return err == nil
		}
		return true
	}
	if !value(1) {
		return false
	}
	_, err := d.Token()
	return err == io.EOF
}
