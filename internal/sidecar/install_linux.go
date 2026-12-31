package sidecar

import (
	"debug/elf"
	"runtime"
)

const mainName, coreName = "Throne", "ThroneCore"

func standardPaths() []string {
	return []string{"/opt/Throne/Throne", "/opt/throne/Throne", "/usr/local/bin/Throne", "/usr/bin/Throne"}
}

func nativeExecutable(path string) bool {
	f, err := elf.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	machine, ok := map[string]elf.Machine{"amd64": elf.EM_X86_64, "arm64": elf.EM_AARCH64, "386": elf.EM_386, "arm": elf.EM_ARM, "riscv64": elf.EM_RISCV}[runtime.GOARCH]
	return ok && f.Machine == machine && (f.Type == elf.ET_EXEC || f.Type == elf.ET_DYN) && f.Entry != 0
}
