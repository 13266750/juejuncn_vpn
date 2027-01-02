package host

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sync"

	"github.com/13266750/juejuncn_vpn/internal/catalog"
	"github.com/13266750/juejuncn_vpn/internal/corestore"
	"github.com/13266750/juejuncn_vpn/internal/engine"
	"github.com/13266750/juejuncn_vpn/internal/local"
	"github.com/13266750/juejuncn_vpn/internal/render"
)

const (
	prepared    = "prepared"
	oldStopped  = "oldStopped"
	newReady    = "newReady"
	committed   = "committed"
	aborted     = "aborted"
	journalName = "apply.json"
)

type managedTarget struct {
	Revision  uint64
	ProfileID string
	Kind      engine.Kind
	Version   string
}

func targetOf(s render.Summary) managedTarget {
	return managedTarget{s.Revision, s.ProfileID, engine.Kind(s.Kind), s.Version}
}

var managedID = regexp.MustCompile(`^[A-Z2-7]{26}$`)

func (t managedTarget) valid() bool {
	return t.Revision > 0 && t.Revision <= catalog.MaxRevision && managedID.MatchString(t.ProfileID) &&
		(t.Kind == engine.SingBox || t.Kind == engine.Xray || t.Kind == engine.Mihomo) && corestore.ValidVersion(t.Version)
}

// One rename publishes both the stage and the success pointer. Until then
// Old is authoritative, including for a restart from newReady.
type managedRecord struct {
	Schema           int
	Operation, Stage string
	Old, Target      managedTarget
}

func (r managedRecord) lastGood() managedTarget {
	if r.Stage == committed {
		return r.Target
	}
	return r.Old
}

func (r managedRecord) valid() bool {
	switch r.Stage {
	case prepared, oldStopped, newReady, committed, aborted:
	default:
		return false
	}
	return r.Schema == 1 && managedID.MatchString(r.Operation) && r.Target.valid() &&
		(r.Old == (managedTarget{}) || r.Old.valid() && r.Old.Revision <= r.Target.Revision)
}

type managedJournal interface {
	read() (managedRecord, error)
	write(managedRecord) error
}

type diskJournal struct{ dir string }

func (d diskJournal) read() (managedRecord, error) {
	r, _, err := readManagedRecord[managedRecord](d.dir, journalName)
	return r, err
}

// Both private journals use bounded, canonical records and identity-checked
// files. Missing is distinct from malformed, including an explicit zero value.
func readManagedRecord[T interface{ valid() bool }](dir, name string) (T, os.FileInfo, error) {
	var r, zero T
	if local.CheckPrivate(dir, true) != nil {
		return zero, nil, local.ErrUnsafe
	}
	path := filepath.Join(dir, name)
	if err := local.CheckPrivate(path, false); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return zero, nil, nil
		}
		return zero, nil, err
	}
	f, err := local.OpenArchive(path)
	if err != nil {
		return zero, nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return zero, nil, err
	}
	data, err := io.ReadAll(io.LimitReader(f, 4097))
	if err != nil || len(data) > 4096 || json.Unmarshal(data, &r) != nil || !r.valid() {
		return zero, nil, catalog.ErrIntegrity
	}
	want, _ := json.Marshal(r)
	if !bytes.Equal(data, want) {
		return zero, nil, catalog.ErrIntegrity
	}
	return r, fi, nil
}

func (d diskJournal) write(r managedRecord) error {
	return writeManagedRecord(d.dir, journalName, r)
}

func writeManagedRecord(dir, name string, r interface{ valid() bool }) error {
	if !r.valid() || local.CheckPrivate(dir, true) != nil {
		return local.ErrUnsafe
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	tmp := "pending-" + catalog.NewID()
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	fi, err := writeManagedFile(root, tmp, data)
	defer removeManagedFile(root, tmp, fi)
	if err != nil {
		return err
	}
	path := filepath.Join(dir, name)
	if err = local.CheckPrivate(path, false); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err = root.Rename(tmp, name); err != nil {
		return err
	}
	if runtime.GOOS != "windows" {
		f, err := root.Open(".")
		if err != nil {
			return err
		}
		defer f.Close()
		return f.Sync()
	}
	return nil
}

func managedFileMatches(root *os.Root, name string, owned os.FileInfo) bool {
	if owned == nil || local.CheckPrivate(root.Name(), true) != nil ||
		local.CheckPrivate(filepath.Join(root.Name(), name), false) != nil {
		return false
	}
	info, err := root.Lstat(name)
	return err == nil && os.SameFile(owned, info)
}

func removeManagedFile(root *os.Root, name string, owned os.FileInfo) bool {
	return managedFileMatches(root, name, owned) && root.Remove(name) == nil
}

func writeManagedFile(root *os.Root, name string, data []byte) (os.FileInfo, error) {
	f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil || !managedFileMatches(root, name, info) {
		f.Close()
		return info, local.ErrUnsafe
	}
	_, err = f.Write(data)
	syncErr, closeErr := f.Sync(), f.Close()
	if err != nil || syncErr != nil || closeErr != nil || !managedFileMatches(root, name, info) {
		return info, catalog.ErrStorage
	}
	return info, nil
}

// Runtime files belong to a single attempt. Never recursively remove a
// directory, follow a replaced leaf or unlink an unverified predecessor.
type managedConfig struct {
	mu                 sync.Mutex
	dir                string
	owner, file, cache os.FileInfo
	removed            bool
}

func prepareManagedConfig(base string, plan render.Plan, ports engine.Ports) (*managedConfig, engine.Plan, error) {
	var p engine.Plan
	if local.CheckPrivate(base, true) != nil {
		return nil, p, local.ErrUnsafe
	}
	dir := filepath.Join(base, catalog.NewID())
	if err := os.Mkdir(dir, 0700); err != nil {
		return nil, p, err
	}
	c := &managedConfig{dir: dir}
	var err error
	c.owner, err = os.Lstat(dir)
	if err != nil || local.CheckPrivate(dir, true) != nil {
		return c, p, local.ErrUnsafe
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return c, p, err
	}
	defer root.Close()
	data := plan.Config()
	defer clear(data)
	c.file, err = writeManagedFile(root, "config.json", data)
	if err != nil {
		return c, p, err
	}
	s := plan.Summary()
	if s.Kind == catalog.Mihomo {
		// Reserve the writable cache in this attempt, outside the pinned core.
		// Cleanup must not unlink a replacement or unknown sibling.
		c.cache, err = writeManagedFile(root, "cache.db", nil)
		if err != nil {
			return c, p, err
		}
	}
	p = engine.Plan{Kind: engine.Kind(s.Kind), Version: s.Version, Revision: s.Revision, Ports: ports, Observe: s.Observe, TUN: s.Mode == render.TUN,
		Config: filepath.Join(dir, "config.json"), ConfigDigest: sha256.Sum256(data)}
	return c, p, nil
}

func (c *managedConfig) remove() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.removed {
		return true
	}
	if c.owner == nil || local.CheckPrivate(c.dir, true) != nil {
		return false
	}
	now, err := os.Lstat(c.dir)
	if err != nil || !os.SameFile(now, c.owner) {
		return false
	}
	if c.file != nil {
		root, err := os.OpenRoot(c.dir)
		if err != nil {
			return false
		}
		ok := removeManagedFile(root, "config.json", c.file)
		root.Close()
		if !ok {
			return false
		}
		c.file = nil
	}
	if c.cache != nil {
		root, err := os.OpenRoot(c.dir)
		if err != nil {
			return false
		}
		ok := removeManagedFile(root, "cache.db", c.cache)
		root.Close()
		if !ok {
			return false
		}
		c.cache = nil
	}
	c.removed = os.Remove(c.dir) == nil
	return c.removed
}
