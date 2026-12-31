package sidecar

import (
	"debug/macho"
	"os"
	"path/filepath"
	"runtime"
)

const mainName, coreName = "Throne", "ThroneCore"

func standardPaths() []string {
	const bundle = "Applications/Throne.app/Contents/MacOS/Throne"
	paths := []string{"/" + bundle}
	if home, err := os.UserHomeDir(); err == nil && filepath.IsAbs(home) {
		paths = append(paths, filepath.Join(home, bundle))
	}
	return paths
}

func nativeExecutable(path string) bool {
	cpu, ok := map[string]macho.Cpu{"amd64": macho.CpuAmd64, "arm64": macho.CpuArm64}[runtime.GOARCH]
	if !ok {
		return false
	}
	if fat, err := macho.OpenFat(path); err == nil {
		defer fat.Close()
		for _, a := range fat.Arches {
			if a.Cpu == cpu && a.Type == macho.TypeExec {
				return true
			}
		}
		return false
	}
	f, err := macho.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	return f.Cpu == cpu && f.Type == macho.TypeExec
}
