package corestore

import (
	"archive/zip"
	"context"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"unicode"
)

const (
	maxEntries  = 5000
	maxExpanded = 1 << 30
	mainName    = "Throne.exe"
	coreName    = "ThroneCore.exe"
)

// Validate Windows rules even when inspecting packages on another OS.
func safeName(name string) bool {
	if name == "." || !fs.ValidPath(name) || len(name) > 1024 || strings.Count(name, "/") > 31 ||
		strings.ContainsAny(name, "\\:<>\"|?*") || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return false
	}
	for part := range strings.SplitSeq(name, "/") {
		if strings.TrimRight(part, ". ") != part {
			return false
		}
		base, _, _ := strings.Cut(part, ".")
		base = strings.ToUpper(strings.TrimRight(base, " "))
		switch base {
		case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$":
			return false
		}
		if (strings.HasPrefix(base, "COM") || strings.HasPrefix(base, "LPT")) &&
			strings.Contains("123456789¹²³", base[3:]) && len([]rune(base[3:])) == 1 {
			return false
		}
	}
	return true
}

// Register implicit parent directories too. A directory may be declared
// after its children, but no two entries may alias or disagree on type.
type archiveName struct {
	name          string
	dir, explicit bool
}

func register(names map[string]archiveName, name string, dir bool) bool {
	for p := name; p != "."; p = path.Dir(p) {
		key := strings.ToUpper(p)
		next := archiveName{p, dir || p != name, p == name}
		if prev, ok := names[key]; ok {
			if prev.name != p || !prev.dir || !next.dir || prev.explicit && next.explicit {
				return false
			}
			if !next.explicit {
				break
			}
		}
		names[key] = next
	}
	return true
}

func inspectArchive(files []*zip.File) (string, Issue) {
	if len(files) > maxEntries {
		return "", issue(TooLarge)
	}
	names := make(map[string]archiveName)
	var expanded uint64
	var main, core string
	for _, f := range files {
		name := strings.TrimSuffix(f.Name, "/")
		dir := f.Mode().IsDir()
		// Reject special Unix types even when the name ends with a slash,
		// and the DOS device/reparse attributes on Windows entries.
		if !safeName(name) || !register(names, name, dir) ||
			f.Mode().Type()&^fs.ModeDir != 0 || f.ExternalAttrs&(0x40|0x400) != 0 ||
			dir && f.UncompressedSize64 != 0 || f.Flags&1 != 0 {
			return "", issue(UnsafeArchive)
		}
		if f.UncompressedSize64 > maxExpanded-expanded {
			return "", issue(TooLarge)
		}
		expanded += f.UncompressedSize64
		if dir {
			continue
		}
		switch {
		case strings.EqualFold(path.Base(name), mainName):
			if main != "" {
				return "", issue(MissingPair)
			}
			main = path.Dir(name)
		case strings.EqualFold(path.Base(name), coreName):
			if core != "" {
				return "", issue(MissingPair)
			}
			core = path.Dir(name)
		}
	}
	if main == "" || main != core {
		return "", issue(MissingPair)
	}
	return main, Issue{}
}

func extract(ctx context.Context, archive *os.File, size int64, dest *os.Root, report notify) (string, Issue) {
	z, err := zip.NewReader(archive, size)
	if err != nil {
		return "", issue(InvalidArchive)
	}
	dir, i := inspectArchive(z.File)
	if i.Code != "" {
		return "", i
	}
	report(Extracting, size)
	buf := make([]byte, 128<<10)
	for _, f := range z.File {
		if ctx.Err() != nil {
			return "", interrupted(ctx)
		}
		name := filepath.FromSlash(strings.TrimSuffix(f.Name, "/"))
		parent := filepath.Dir(name)
		if f.Mode().IsDir() {
			parent = name
		}
		if parent != "." {
			if err := dest.MkdirAll(parent, 0700); err != nil {
				return "", storage(err)
			}
		}
		if !f.Mode().IsDir() {
			if i := extractFile(ctx, f, dest, name, buf); i.Code != "" {
				return "", i
			}
		}
	}
	return dir, interrupted(ctx)
}

func extractFile(ctx context.Context, f *zip.File, dest *os.Root, name string, buf []byte) Issue {
	src, err := f.Open()
	if err != nil {
		return issue(InvalidArchive)
	}
	defer src.Close()
	mode := os.FileMode(0600)
	if strings.EqualFold(filepath.Ext(name), ".exe") {
		mode = 0700
	}
	out, err := dest.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return storage(err)
	}
	defer out.Close()
	remaining := int64(f.UncompressedSize64)
	// Read through EOF for ZIP's size and CRC validation. Never write a
	// byte beyond the preflight budget, even with dishonest headers.
	for {
		if ctx.Err() != nil {
			return interrupted(ctx)
		}
		n, err := src.Read(buf)
		remaining -= int64(n)
		if remaining < 0 || err != nil && err != io.EOF {
			return issue(InvalidArchive)
		}
		if n > 0 {
			if _, e := out.Write(buf[:n]); e != nil {
				return storage(e)
			}
		}
		if err == io.EOF {
			if remaining != 0 {
				return issue(InvalidArchive)
			}
			if err := out.Sync(); err != nil {
				return storage(err)
			}
			return storage(out.Close())
		}
	}
}
