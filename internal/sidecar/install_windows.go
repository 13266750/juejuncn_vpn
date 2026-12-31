package sidecar

import (
	"debug/pe"
	"path/filepath"
	"runtime"

	"golang.org/x/sys/windows"
)

const mainName, coreName = "Throne.exe", "ThroneCore.exe"

func standardPaths() []string {
	var paths []string
	for _, folder := range []*windows.KNOWNFOLDERID{windows.FOLDERID_ProgramFiles, windows.FOLDERID_ProgramFilesX86, windows.FOLDERID_LocalAppData} {
		if root, err := windows.KnownFolderPath(folder, 0); err == nil {
			if folder == windows.FOLDERID_LocalAppData {
				root = filepath.Join(root, "Programs")
			}
			paths = append(paths, filepath.Join(root, "Throne", mainName))
		}
	}
	return paths
}

func nativeExecutable(path string) bool {
	f, err := pe.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	machine, ok := map[string]uint16{"amd64": pe.IMAGE_FILE_MACHINE_AMD64, "arm64": pe.IMAGE_FILE_MACHINE_ARM64, "386": pe.IMAGE_FILE_MACHINE_I386}[runtime.GOARCH]
	return ok && f.Machine == machine && f.Characteristics&pe.IMAGE_FILE_EXECUTABLE_IMAGE != 0 && f.Characteristics&pe.IMAGE_FILE_DLL == 0
}
