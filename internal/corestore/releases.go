package corestore

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	releasesURL     = "https://api.github.com/repos/throneproj/Throne/releases"
	assetBase       = "https://github.com/throneproj/Throne/releases/download/"
	maxAssetSize    = 512 << 20
	maxResponseSize = 8 << 20
	// Keep the same 500-release window with fewer network round trips.
	pageSize = 100
	maxPages = 5
)

var (
	errRedirect = errors.New("unsafe_redirect")
	safeTag     = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9.+_-]{0,63}$`)
	stableTag   = regexp.MustCompile(`^v?(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(\+[a-zA-Z0-9-]+(\.[a-zA-Z0-9-]+)*)?$`)
)

func validTag(s string) bool {
	return safeTag.MatchString(s) && !strings.HasSuffix(s, ".") && !strings.Contains(s, "..")
}

func version(tag string) (string, bool) {
	if !validTag(tag) || !stableTag.MatchString(tag) {
		return "", false
	}
	v := strings.TrimPrefix(tag, "v")
	return v, compareVersion(v, "1.4.0") >= 0
}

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

func newClient(timeout time.Duration, api bool) *http.Client {
	return &http.Client{
		Timeout: timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			u := req.URL
			if len(via) > 10 || u.Scheme != "https" || u.User != nil || u.Opaque != "" {
				return errRedirect
			}
			// The API endpoint is fixed. Never forward a signed download URL
			// or a referring query to another origin.
			req.Header.Del("Referer")
			if api {
				if u.Host == "api.github.com" && u.Path == via[0].URL.Path {
					return nil
				}
				return errRedirect
			}
			switch u.Host {
			case "github.com", "objects.githubusercontent.com", "release-assets.githubusercontent.com", "github-releases.githubusercontent.com":
				return nil
			}
			return errRedirect
		},
	}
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

type githubRelease struct {
	Tag         string        `json:"tag_name"`
	Name        string        `json:"name"`
	PublishedAt time.Time     `json:"published_at"`
	Draft       bool          `json:"draft"`
	Prerelease  bool          `json:"prerelease"`
	Assets      []githubAsset `json:"assets"`
}

type githubAsset struct {
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	Digest string `json:"digest"`
	URL    string `json:"browser_download_url"`
}

func assetMatches(tag, name string) bool {
	return name == "Throne-"+tag+"-windows64.zip" ||
		name == "Throne-"+strings.TrimPrefix(tag, "v")+"-windows64.zip"
}

func assetURL(tag, name string) string {
	return assetBase + url.PathEscape(tag) + "/" + url.PathEscape(name)
}

func (g githubRelease) release() (Release, Issue) {
	if g.Draft || g.Prerelease || !validTag(g.Tag) {
		return Release{}, issue(Unsupported)
	}
	var a githubAsset
	for _, candidate := range g.Assets {
		if assetMatches(g.Tag, candidate.Name) {
			if a.Name != "" {
				return Release{}, issue(InvalidRelease)
			}
			a = candidate
		}
	}
	switch {
	case a.Name == "":
		return Release{}, issue(NoAsset)
	case a.Size > maxAssetSize:
		return Release{}, issue(TooLarge)
	case a.Size <= 0:
		return Release{}, issue(InvalidRelease)
	case a.URL != "" && a.URL != assetURL(g.Tag, a.Name):
		return Release{}, issue(UnsafeRedirect)
	}
	v, ok := version(g.Tag)
	return Release{Tag: g.Tag, Version: v, Name: g.Name, PublishedAt: g.PublishedAt,
		AssetName: a.Name, Size: a.Size, Supported: ok, VerifiedBaseline: v == "1.5.0", digest: a.Digest}, Issue{}
}

func (m *Manager) fetch(ctx context.Context, address string, dst any) (bool, Issue) {
	res, i := request(ctx, m.api, address, true)
	if i.Code != "" {
		return false, i
	}
	defer res.Body.Close()
	// Limit the decoded body, regardless of its compressed Content-Length.
	data, err := io.ReadAll(io.LimitReader(res.Body, maxResponseSize+1))
	if err != nil || ctx.Err() != nil {
		return false, network(ctx, err)
	}
	if len(data) > maxResponseSize || json.Unmarshal(data, dst) != nil {
		return false, issue(InvalidRelease)
	}
	// Only the relation matters. Construct the next page ourselves.
	return strings.Contains(strings.Join(res.Header.Values("Link"), ","), `rel="next"`), Issue{}
}

// Available returns stable releases with a matching asset. The untrusted
// asset URL is never used to construct a request, even during installation.
func (m *Manager) Available(ctx context.Context) ([]Release, Issue) {
	out := []Release{}
	seen := make(map[string]bool)
	for page := 1; page <= maxPages; page++ {
		address := releasesURL + "?per_page=" + strconv.Itoa(pageSize)
		if page > 1 {
			address += "&page=" + strconv.Itoa(page)
		}
		var batch []githubRelease
		more, i := m.fetch(ctx, address, &batch)
		if i.Code != "" {
			return nil, i
		}
		if batch == nil {
			return nil, issue(InvalidRelease)
		}
		for _, g := range batch {
			r, i := g.release()
			if i.Code == "" && !seen[r.Tag] {
				out = append(out, r)
				seen[r.Tag] = true
			}
		}
		if !more {
			break
		}
	}
	slices.SortFunc(out, func(a, b Release) int {
		return cmp.Or(b.PublishedAt.Compare(a.PublishedAt), compareVersion(b.Version, a.Version), strings.Compare(b.Tag, a.Tag))
	})
	return out, interrupted(ctx)
}

func (m *Manager) lookup(ctx context.Context, tag string) (Release, Issue) {
	if !validTag(tag) {
		return Release{}, issue(InvalidTag)
	}
	if _, ok := version(tag); !ok {
		return Release{}, issue(Unsupported)
	}
	var g githubRelease
	_, i := m.fetch(ctx, releasesURL+"/tags/"+url.PathEscape(tag), &g)
	if i.Code != "" {
		return Release{}, i
	}
	if g.Tag != tag {
		return Release{}, issue(InvalidRelease)
	}
	return g.release()
}
