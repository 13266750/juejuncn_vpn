// Package sidecar discovers and supervises a user-owned Throne installation.
// Only snapshots and normalized failures are intended to cross a UI boundary.
package sidecar

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/13266750/juejuncn_vpn/internal/local"
)

type DiscoveryState string

const (
	Missing  DiscoveryState = "not_installed"
	Found    DiscoveryState = "found"
	Multiple DiscoveryState = "multiple"
	Rejected DiscoveryState = "rejected"
)

// Installation is host-only. A path from a web view is never an installation.
// Keep the verified file identities to detect replacements before each launch.
type Installation struct {
	Path       string `json:"-"`
	main, core os.FileInfo
}

type Discovery struct {
	State      DiscoveryState
	Candidates []Installation `json:"-"`
	Reason     Code
}

// Discover checks a saved choice first. Selected is the native picker's result
// after automatic discovery; when supplied it can resolve multiple installations.
func Discover(configured, selected string) Discovery {
	return discover(configured, standardPaths(), selected)
}

func discover(configured string, standard []string, selected string) Discovery {
	if configured != "" {
		d := scan([]string{configured})
		if d.State != Missing {
			return d
		}
	}
	d := scan(standard)
	if d.State != Found && selected != "" {
		return scan([]string{selected})
	}
	return d
}

func scan(paths []string) Discovery {
	result := Discovery{State: Missing}
	for _, path := range paths {
		install, code := inspect(path)
		if code != OK {
			if code != NotInstalled {
				result.Reason = code
			}
			continue
		}
		duplicate := false
		for _, candidate := range result.Candidates {
			if os.SameFile(install.main, candidate.main) {
				duplicate = true
				break
			}
		}
		if !duplicate {
			result.Candidates = append(result.Candidates, install)
		}
	}
	switch len(result.Candidates) {
	case 0:
		if result.Reason != OK {
			result.State = Rejected
		} else {
			result.Reason = NotInstalled
		}
	case 1:
		result.State = Found
		result.Reason = OK
	default:
		result.State = Multiple
		result.Reason = ChooseInstallation
	}
	return result
}

func inspect(path string) (Installation, Code) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || !sameName(filepath.Base(path), mainName) {
		return Installation{}, InvalidInstall
	}
	corePath := filepath.Join(filepath.Dir(path), coreName)
	for _, file := range []string{path, corePath} {
		err := local.CheckProgram(file)
		if errors.Is(err, os.ErrNotExist) {
			if file == path {
				return Installation{}, NotInstalled
			}
			return Installation{}, MissingCore
		}
		if err != nil {
			return Installation{}, UnsafeInstall
		}
		if !nativeExecutable(file) {
			return Installation{}, WrongBinary
		}
	}
	main, e1 := os.Stat(path)
	core, e2 := os.Stat(corePath)
	if e1 != nil || e2 != nil || os.SameFile(main, core) {
		return Installation{}, InvalidInstall
	}
	return Installation{Path: path, main: main, core: core}, OK
}

func sameName(name, expected string) bool {
	return name == expected || runtime.GOOS == "windows" && strings.EqualFold(name, expected)
}

func (i Installation) verify() Code {
	if i.Path == "" {
		return NotInstalled
	}
	next, code := inspect(i.Path)
	if code != OK {
		return code
	}
	same := func(a, b os.FileInfo) bool {
		return a != nil && os.SameFile(a, b) && a.ModTime() == b.ModTime() && a.Size() == b.Size()
	}
	if !same(i.main, next.main) || !same(i.core, next.core) {
		return InstallChanged
	}
	return OK
}
