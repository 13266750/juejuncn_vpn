package corestore

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/13266750/juejuncn_vpn/internal/local"
)

const (
	schema       = 1
	stateFile    = "state.json"
	maxStateSize = 1 << 20
)

type record struct {
	Version     string    `json:"version"`
	Tag         string    `json:"tag"`
	AssetName   string    `json:"assetName"`
	Size        int64     `json:"size"`
	InstalledAt time.Time `json:"installedAt"`
	ProgramDir  string    `json:"programDir"` // slash-separated, relative to the version directory
}

type state struct {
	Schema    int      `json:"schema"`
	Active    string   `json:"active"`
	Installed []record `json:"installed"`
}

func (s state) find(v string) (record, bool) {
	for _, r := range s.Installed {
		if r.Version == v {
			return r, true
		}
	}
	return record{}, false
}

func (s state) valid() bool {
	if s.Schema != schema || s.Installed == nil {
		return false
	}
	seen := map[string]bool{}
	for _, r := range s.Installed {
		v, supported := version(r.Tag)
		key := strings.ToUpper(v)
		if !supported || v != r.Version || seen[key] || !assetMatches(r.Tag, r.AssetName) ||
			r.Size <= 0 || r.Size > maxAssetSize || r.InstalledAt.IsZero() ||
			r.ProgramDir != "." && !safeName(r.ProgramDir) {
			return false
		}
		seen[key] = true
	}
	_, ok := s.find(s.Active)
	return s.Active == "" || ok
}

// A missing registry never makes loose files eligible to run. A malformed
// registry blocks writes instead of silently replacing the user's choices.
func readState(root *os.Root) (state, Issue) {
	empty := state{Schema: schema, Installed: []record{}}
	if root == nil {
		return empty, Issue{}
	}
	if err := local.CheckPrivate(filepath.Join(root.Name(), stateFile), false); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return empty, Issue{}
		}
		return state{}, storage(err)
	}
	f, err := root.Open(stateFile)
	if err != nil {
		return state{}, storage(err)
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxStateSize+1))
	if err != nil {
		return state{}, storage(err)
	}
	var s state
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if len(data) > maxStateSize || dec.Decode(&s) != nil || dec.Decode(new(any)) != io.EOF || !s.valid() {
		return state{}, issue(InvalidState)
	}
	return s, Issue{}
}

func writePending(root *os.Root, path string, s state) Issue {
	if !s.valid() {
		return issue(InvalidState)
	}
	data, err := json.Marshal(s)
	if err != nil || len(data) > maxStateSize {
		return issue(InvalidState)
	}
	f, err := root.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return storage(err)
	}
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return storage(err)
	}
	if closeErr != nil {
		return storage(closeErr)
	}
	return storage(local.CheckPrivate(filepath.Join(root.Name(), path), false))
}

func (r record) inspect(root *os.Root, active string) (InstalledCore, Issue) {
	dir := filepath.Join(r.Version, filepath.FromSlash(r.ProgramDir))
	if local.CheckPrivate(filepath.Join(root.Name(), r.Version), true) != nil ||
		checkPair(root, dir).Code != "" {
		if r.Version == active {
			return InstalledCore{}, issue(InvalidActive)
		}
		return InstalledCore{}, issue(InvalidInstall)
	}
	return InstalledCore{
		Version: r.Version, Tag: r.Tag, AssetName: r.AssetName, Size: r.Size, InstalledAt: r.InstalledAt,
		Active: r.Version == active, Supported: true, VerifiedBaseline: r.Version == "1.5.0",
		Path: filepath.Join(root.Name(), dir, mainName),
	}, Issue{}
}

// Installed rechecks all registered versions on disk. On partial failure
// the caller may still offer intact versions as recovery choices.
func (m *Manager) Installed() ([]InstalledCore, Issue) {
	m.snapshot.RLock()
	defer m.snapshot.RUnlock()
	root, i := m.open(false)
	if i.Code != "" {
		return nil, i
	}
	if root != nil {
		defer root.Close()
	}
	s, i := readState(root)
	if i.Code != "" {
		return nil, i
	}
	result := []InstalledCore{}
	for _, r := range s.Installed {
		core, problem := r.inspect(root, s.Active)
		if problem.Code != "" {
			if i.Code == "" || problem.Code == InvalidActive {
				i = problem
			}
			continue
		}
		result = append(result, core)
	}
	slices.SortFunc(result, func(a, b InstalledCore) int {
		return compareVersion(b.Version, a.Version)
	})
	return result, i
}

// Active returns an empty version on first use or on failure. Check the Issue
// before falling back to other discovery methods.
func (m *Manager) Active() (string, Issue) {
	m.snapshot.RLock()
	defer m.snapshot.RUnlock()
	root, i := m.open(false)
	if i.Code != "" || root == nil {
		return "", i
	}
	defer root.Close()
	s, i := readState(root)
	if i.Code != "" || s.Active == "" {
		return "", i
	}
	r, _ := s.find(s.Active)
	core, i := r.inspect(root, s.Active)
	return core.Version, i
}

// SetActive takes a normalized Version, never a path. The host must first
// stop the running core. An invalid old selection does not prevent recovery.
func (m *Manager) SetActive(v string) (active string, result Issue) {
	if !m.writer.TryLock() {
		return "", issue(Busy)
	}
	defer m.writer.Unlock()
	if normalized, ok := version(v); !ok || normalized != v {
		return "", issue(InvalidTag)
	}
	m.snapshot.Lock()
	defer m.snapshot.Unlock()
	root, i := m.open(false)
	if i.Code != "" {
		return "", i
	}
	if root != nil {
		defer root.Close()
	}
	s, i := readState(root)
	if i.Code != "" {
		return "", i
	}
	r, ok := s.find(v)
	if !ok {
		return "", issue(NotInstalled)
	}
	if _, i = r.inspect(root, s.Active); i.Code != "" {
		return "", i
	}
	if v == s.Active {
		return v, Issue{}
	}
	stage, i := newStage(root)
	if i.Code != "" {
		return "", i
	}
	defer stage.cleanup(&result)
	s.Active = v
	if i = writePending(root, stage.pending(), s); i.Code != "" {
		return "", i
	}
	if err := root.Rename(stage.pending(), stateFile); err != nil {
		return "", storage(err)
	}
	return v, Issue{}
}
