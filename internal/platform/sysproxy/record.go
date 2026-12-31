//go:build windows || darwin || linux

package sysproxy

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"

	"github.com/13266750/juejuncn_vpn/internal/local"
)

func newJournal(dir string) journal { return disk{dir: dir} }

const (
	recordName = "proxy-transaction.json"
	maxRecord  = 1 << 20
)

type disk struct{ dir string }

func (d disk) path() string { return filepath.Join(d.dir, recordName) }

// Detect accidental changes to otherwise valid values too. The private file
// and directory ACL, not this integrity check, establish the trust boundary.
type envelope struct {
	Data      record
	Integrity [32]byte
}

func encode(r *record) []byte {
	payload, _ := json.Marshal(r)
	data, _ := json.Marshal(envelope{*r, sha256.Sum256(payload)})
	return data
}

func (d disk) load() (*record, Code) {
	if local.CheckPrivate(d.dir, true) != nil {
		return nil, RecordFailed
	}
	if err := local.CheckPrivate(d.path(), false); errors.Is(err, os.ErrNotExist) {
		return nil, ""
	} else if err != nil {
		return nil, RecordFailed
	}
	f, err := os.Open(d.path())
	if err != nil {
		return nil, RecordFailed
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxRecord+1))
	if err != nil {
		return nil, RecordFailed
	}
	var e envelope
	// Canonical encoding also rejects trailing input, duplicates and missing fields.
	if len(data) > maxRecord || json.Unmarshal(data, &e) != nil || !bytes.Equal(encode(&e.Data), data) || !e.Data.valid() {
		return nil, RecordCorrupt
	}
	return &e.Data, ""
}

func (d disk) save(r *record) Code {
	old, c := d.load()
	if c != "" {
		return c
	}
	initial := r.Phase == prepared
	if initial && old != nil || !initial && (old == nil || old.ID != r.ID) {
		return ExternalChange
	}
	if !r.valid() {
		return RecordCorrupt
	}
	data := encode(r)
	if len(data) > maxRecord {
		return RecordFailed
	}
	f, err := os.CreateTemp(d.dir, ".proxy-*")
	if err != nil {
		return RecordFailed
	}
	name := f.Name()
	defer os.Remove(name)
	if local.CheckPrivate(name, false) != nil || writeSync(f, data) != nil {
		f.Close()
		return RecordFailed
	}
	if f.Close() != nil || replace(name, d.path(), initial) != nil {
		return RecordFailed
	}
	check, c := d.load()
	if c != "" {
		return c
	}
	if check == nil || !bytes.Equal(encode(check), data) {
		return RecordFailed
	}
	return ""
}
func writeSync(f *os.File, data []byte) error {
	if _, err := f.Write(data); err != nil {
		return err
	}
	return f.Sync()
}

func (d disk) clear(id [16]byte) Code {
	old, c := d.load()
	if c != "" {
		return c
	}
	if old == nil || old.ID != id {
		return ExternalChange
	}
	if os.Remove(d.path()) != nil || syncDir(d.dir) != nil {
		return RecordFailed
	}
	if _, err := os.Lstat(d.path()); !errors.Is(err, os.ErrNotExist) {
		return RecordFailed
	}
	return ""
}

// UI instance locks are per session. The record is shared by the same user's
// sessions, so mutations also take a short exclusive per-directory file lock.
func (d disk) lock() (func(), Code) {
	if local.CheckPrivate(d.dir, true) != nil {
		return nil, RecordFailed
	}
	name := filepath.Join(d.dir, "proxy-transaction.lock")
	if err := local.CheckPrivate(name, false); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, RecordFailed
	}
	f, err := os.OpenFile(name, os.O_RDWR|os.O_CREATE, 0600)
	if err != nil {
		return nil, RecordFailed
	}
	if local.CheckPrivate(name, false) != nil {
		f.Close()
		return nil, RecordFailed
	}
	if code := lockFile(f); code != "" {
		f.Close()
		return nil, code
	}
	return func() { f.Close() }, ""
}
