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
