// Package corestore manages complete Windows x64 Throne releases. It does not
// start processes, select a version implicitly or manage Throne's user data.
package corestore

import (
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/13266750/juejuncn_vpn/internal/local"
)

// Manager is shared by the host. Writers fail fast and readers can still see
// the last committed snapshot during a download.
type Manager struct {
	dir         string
	api, assets *http.Client
	writer      sync.Mutex
	snapshot    sync.RWMutex
}

// NewForExecutable anchors the store to the running application's directory.
func NewForExecutable() (*Manager, Issue) {
	exe, err := os.Executable()
	if err != nil {
		return nil, issue(UnsafePath)
	}
	return New(filepath.Dir(exe))
}

// New takes an existing, absolute application directory, not its cores child.
// The store is created lazily, on the first install.
func New(root string) (*Manager, Issue) {
	dir := filepath.Join(root, "cores")
	if filepath.Clean(root) != root || !local.SafeArchivePath(dir) {
		return nil, issue(UnsafePath)
	}
	if info, err := os.Lstat(root); err != nil || !info.IsDir() {
		return nil, issue(UnsafePath)
	}
	return &Manager{
		dir:    dir,
		api:    newClient(30*time.Second, true),
		assets: newClient(30*time.Minute, false),
	}, Issue{}
}

type Release struct {
	Tag              string    `json:"tag"`
	Version          string    `json:"version"`
	Name             string    `json:"name"`
	PublishedAt      time.Time `json:"publishedAt"`
	AssetName        string    `json:"assetName"`
	Size             int64     `json:"size"`
	Supported        bool      `json:"supported"`
	VerifiedBaseline bool      `json:"verifiedBaseline"`
	digest           string
}

// InstalledCore.Path is the absolute main executable path for host use only.
type InstalledCore struct {
	Version          string    `json:"version"`
	Tag              string    `json:"tag"`
	AssetName        string    `json:"assetName"`
	Size             int64     `json:"size"`
	InstalledAt      time.Time `json:"installedAt"`
	Active           bool      `json:"active"`
	Supported        bool      `json:"supported"`
	VerifiedBaseline bool      `json:"verifiedBaseline"`
	Path             string    `json:"-"`
}

type Phase string

const (
	Downloading Phase = "downloading"
	Verifying   Phase = "verifying"
	Extracting  Phase = "extracting"
	Installing  Phase = "installing"
	Done        Phase = "done"
)

// Progress counts download bytes throughout all phases.
type Progress struct {
	Version    string `json:"version"`
	Phase      Phase  `json:"phase"`
	DoneBytes  int64  `json:"doneBytes"`
	TotalBytes int64  `json:"totalBytes"`
}

type notify func(Phase, int64)

func reporter(r Release, progress func(Progress)) notify {
	return func(phase Phase, n int64) {
		if progress != nil {
			progress(Progress{r.Version, phase, n, r.Size})
		}
	}
}
