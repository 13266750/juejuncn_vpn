// Package corestore manages official Windows x64 packages for sing-box, Xray and mihomo.
package corestore

import (
	"os"
	"path/filepath"
	"sync"

	"github.com/13266750/juejuncn_vpn/internal/local"
)

// Manager is shared by the host. Writers fail fast and readers can still see
// the last committed snapshot during a download.
type Manager struct {
	dir      string
	writer   sync.Mutex
	snapshot sync.RWMutex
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
	return &Manager{dir: dir}, Issue{}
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

func reporter(r Offer, progress func(Progress)) notify {
	return func(phase Phase, n int64) {
		if progress != nil {
			progress(Progress{r.Version, phase, n, r.Size})
		}
	}
}
