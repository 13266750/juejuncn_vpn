package corestore

import (
	"debug/pe"
	"encoding/binary"
	"io"
	"os"
	"path/filepath"

	"github.com/13266750/juejuncn_vpn/internal/local"
)

// Only read bounded headers. Loading symbols, relocations and resources is
// unnecessary for an architecture check on an untrusted executable.
func executable(f *os.File, size int64) bool {
	var dos [64]byte
	if _, err := io.ReadFull(f, dos[:]); err != nil || string(dos[:2]) != "MZ" {
		return false
	}
	le := binary.LittleEndian
	offset := int64(le.Uint32(dos[60:]))
	if offset < 64 || offset >= size {
		return false
	}
	in := io.NewSectionReader(f, offset, size-offset)
	var signature [4]byte
	var header pe.FileHeader
	var optional pe.OptionalHeader64
	if _, err := io.ReadFull(in, signature[:]); err != nil || string(signature[:]) != "PE\x00\x00" ||
		binary.Read(in, le, &header) != nil || header.Machine != pe.IMAGE_FILE_MACHINE_AMD64 ||
		header.Characteristics&pe.IMAGE_FILE_EXECUTABLE_IMAGE == 0 ||
		header.Characteristics&pe.IMAGE_FILE_DLL != 0 ||
		header.NumberOfSections == 0 || header.NumberOfSections > 96 ||
		int(header.SizeOfOptionalHeader) != binary.Size(optional) ||
		binary.Read(in, le, &optional) != nil || optional.Magic != 0x20b || optional.AddressOfEntryPoint == 0 {
		return false
	}
	headers := offset + 4 + int64(binary.Size(header)) + int64(header.SizeOfOptionalHeader) + int64(header.NumberOfSections)*40
	if int64(optional.SizeOfHeaders) < headers || int64(optional.SizeOfHeaders) > size ||
		optional.AddressOfEntryPoint >= optional.SizeOfImage {
		return false
	}
	entry := false
	for range header.NumberOfSections {
		var section pe.SectionHeader32
		if binary.Read(in, le, &section) != nil ||
			int64(section.PointerToRawData)+int64(section.SizeOfRawData) > size ||
			section.SizeOfRawData != 0 && section.PointerToRawData < optional.SizeOfHeaders ||
			uint64(section.VirtualAddress)+uint64(section.VirtualSize) > uint64(optional.SizeOfImage) {
			return false
		}
		if section.Characteristics&pe.IMAGE_SCN_MEM_EXECUTE != 0 &&
			optional.AddressOfEntryPoint >= section.VirtualAddress &&
			optional.AddressOfEntryPoint-section.VirtualAddress < section.VirtualSize &&
			optional.AddressOfEntryPoint-section.VirtualAddress < section.SizeOfRawData {
			entry = true
		}
	}
	return entry
}

func checkPair(root *os.Root, dir string) Issue {
	var main os.FileInfo
	for _, name := range []string{mainName, coreName} {
		rel := filepath.Join(dir, name)
		absolute := filepath.Join(root.Name(), rel)
		if local.CheckProgram(absolute) != nil || local.CheckPrivate(absolute, false) != nil {
			return issue(InvalidInstall)
		}
		file, err := root.Open(rel)
		if err != nil {
			return storage(err)
		}
		info, err := file.Stat()
		valid := err == nil && info.Mode().IsRegular() && executable(file, info.Size())
		file.Close()
		if !valid {
			return issue(WrongBinary)
		}
		if main != nil && os.SameFile(main, info) {
			return issue(InvalidInstall)
		}
		main = info
	}
	return Issue{}
}
