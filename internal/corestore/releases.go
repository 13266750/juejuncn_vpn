package corestore

import (
	"cmp"
	"context"
	"errors"
	"net"
	"net/http"
	"strings"
)

const (
	maxAssetSize    = 512 << 20
	maxResponseSize = 8 << 20
)

var errRedirect = errors.New("unsafe_redirect")

// A stable version has three decimal components without leading zeros.
// Compare by length before lexical order to avoid integer overflow.
func compareVersion(a, b string) int {
	base := func(v string) []string {
		v, _, _ = strings.Cut(v, "+")
		return strings.Split(v, ".")
	}
	x, y := base(a), base(b)
	for i := range min(len(x), len(y)) {
		if n := cmp.Or(cmp.Compare(len(x[i]), len(y[i])), strings.Compare(x[i], y[i])); n != 0 {
			return n
		}
	}
	return cmp.Compare(len(x), len(y))
}

func request(ctx context.Context, client *http.Client, address string, api bool) (*http.Response, Issue) {
	if ctx.Err() != nil {
		return nil, interrupted(ctx)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, issue(InvalidRelease)
	}
	req.Header.Set("User-Agent", "juejuncn_vpn-corestore")
	if api {
		// Let net/http negotiate and transparently decode gzip. Setting
		// Accept-Encoding explicitly would disable automatic decoding.
		req.Header.Set("Accept", "application/vnd.github+json")
	} else {
		req.Header.Set("Accept-Encoding", "identity")
		req.Header.Set("Accept", "application/octet-stream")
	}
	res, err := client.Do(req)
	if err != nil {
		return nil, network(ctx, err)
	}
	if res.StatusCode != http.StatusOK {
		res.Body.Close()
		switch {
		case res.StatusCode == http.StatusTooManyRequests,
			res.StatusCode == http.StatusForbidden && (res.Header.Get("X-RateLimit-Remaining") == "0" || res.Header.Get("Retry-After") != ""):
			return nil, issue(RateLimited)
		case res.StatusCode == http.StatusNotFound:
			return nil, issue(NoAsset)
		default:
			return nil, issue(Unavailable)
		}
	}
	return res, Issue{}
}

func network(ctx context.Context, err error) Issue {
	var n net.Error
	switch {
	case ctx.Err() != nil:
		return interrupted(ctx)
	case errors.Is(err, errRedirect):
		return issue(UnsafeRedirect)
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &n) && n.Timeout():
		return issue(TimedOut)
	case errors.Is(err, context.Canceled):
		return issue(Canceled)
	default:
		return issue(Unavailable)
	}
}
