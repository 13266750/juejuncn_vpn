package corestore

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"strings"
	"time"
	"unicode/utf8"
)

const assetHost = "release-assets.githubusercontent.com"

func officialClient(api bool) *http.Client {
	tr := &http.Transport{DialContext: directDial, DisableCompression: !api,
		TLSHandshakeTimeout: 10 * time.Second, ResponseHeaderTimeout: 30 * time.Second,
		IdleConnTimeout: time.Minute, MaxResponseHeaderBytes: 1 << 20}
	c := &http.Client{Transport: tr, Timeout: 10 * time.Minute}
	if api {
		c.Timeout = time.Minute
	}
	c.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		u := req.URL
		if api || len(via) > 3 || u.Scheme != "https" || u.Host != assetHost ||
			u.User != nil || u.Opaque != "" || u.Fragment != "" || u.Path == "" {
			return errRedirect
		}
		req.Header.Del("Referer")
		return nil
	}
	return c
}

var nonPublic = []netip.Prefix{
	netip.MustParsePrefix("168.63.129.16/32"),
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"), netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"), netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"), netip.MustParsePrefix("2001::/23"),
	netip.MustParsePrefix("2001:db8::/32"), netip.MustParsePrefix("2002::/16"),
	netip.MustParsePrefix("3fff::/20"),
}

func publicIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.Zone() != "" ||
		ip.Is6() && ip.As16()[0]&0xe0 != 0x20 {
		return false
	}
	for _, p := range nonPublic {
		if p.Contains(ip) {
			return false
		}
	}
	return true
}

// Check the entire answer set before dialing. Use the numeric address once,
// leaving the request hostname intact for certificate and SNI validation.
func directDial(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil || port != "443" || (host != "github.com" && host != "api.github.com" && host != assetHost) {
		return nil, errRedirect
	}
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil, err
	}
	if len(ips) == 0 {
		return nil, errRedirect
	}
	for _, ip := range ips {
		if !publicIP(ip) {
			return nil, errRedirect
		}
	}
	d := net.Dialer{Timeout: 10 * time.Second}
	for _, ip := range ips {
		var c net.Conn
		c, err = d.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		if err == nil {
			return c, nil
		}
	}
	return nil, err
}

func (r *Registry) metadata(ctx context.Context, address string, dst any) (bool, Issue) {
	res, i := request(ctx, r.api, address, true)
	if i.Code != "" {
		return false, i
	}
	defer res.Body.Close()
	// net/http handles gzip only for metadata. Count after decompression.
	b, err := io.ReadAll(io.LimitReader(res.Body, maxResponseSize+1))
	if err != nil || ctx.Err() != nil {
		return false, network(ctx, err)
	}
	if len(b) > maxResponseSize || !decodeDocument(b, dst, false) {
		return false, issue(InvalidRelease)
	}
	return strings.Contains(strings.Join(res.Header.Values("Link"), ","), `rel="next"`), interrupted(ctx)
}

// Reject duplicate (including case-aliased) keys before Go's struct decoder
// can silently replace a field. Only the upstream API may add unknown fields.
func decodeDocument(data []byte, out any, strict bool) bool {
	if !utf8.Valid(data) {
		return false
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var value func(int) bool
	value = func(depth int) bool {
		if depth > 32 {
			return false
		}
		tok, err := dec.Token()
		if err != nil {
			return false
		}
		d, ok := tok.(json.Delim)
		if !ok {
			return true
		}
		keys := map[string]bool{}
		for dec.More() {
			if d == '{' {
				key, err := dec.Token()
				s, ok := key.(string)
				s = strings.ToUpper(s)
				if err != nil || !ok || keys[s] {
					return false
				}
				keys[s] = true
			}
			if !value(depth + 1) {
				return false
			}
		}
		_, err = dec.Token()
		return err == nil
	}
	if !value(0) {
		return false
	}
	if _, err := dec.Token(); err != io.EOF {
		return false
	}
	dec = json.NewDecoder(bytes.NewReader(data))
	if strict {
		dec.DisallowUnknownFields()
	}
	return dec.Decode(out) == nil
}

func (r *Registry) transfer(ctx context.Context, p Provider, o Offer, file *os.File, report notify) Issue {
	ctx, stop := context.WithTimeout(ctx, 10*time.Minute)
	defer stop()
	attempt, cancel := context.WithCancel(ctx)
	defer cancel()
	idle := time.AfterFunc(r.idle, cancel)
	defer idle.Stop()
	res, i := request(attempt, r.assets, p.download(o.Version), false)
	if i.Code == "" {
		defer res.Body.Close()
		if enc := res.Header.Get("Content-Encoding"); res.Uncompressed || enc != "" && !strings.EqualFold(enc, "identity") {
			return issue(InvalidSize)
		}
		want, _ := hex.DecodeString(strings.TrimPrefix(o.digest, "sha256:"))
		i = copyAsset(attempt, res, file, o.Size, want, func(phase Phase, n int64) {
			if phase == Downloading {
				idle.Reset(r.idle)
			}
			report(phase, n)
		})
	}
	if ctx.Err() != nil {
		return interrupted(ctx)
	}
	if attempt.Err() != nil {
		return issue(TimedOut)
	}
	return i
}
