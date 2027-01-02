package corestore

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
)

const maxEntry = 256 << 20

// Reject oversized central directories before archive/zip can allocate a
// File for each entry. These packages fit the classic ZIP format.
func centralOK(f io.ReaderAt, size int64) bool {
	if size < 22 || size > maxAssetSize {
		return false
	}
	tail := make([]byte, min(size, 65535+22))
	if _, err := f.ReadAt(tail, size-int64(len(tail))); err != nil {
		return false
	}
	offset := bytes.LastIndex(tail, []byte("PK\x05\x06"))
	if offset < 0 || len(tail)-offset < 22 {
		return false
	}
	end := tail[offset:]
	u16, u32 := binary.LittleEndian.Uint16, binary.LittleEndian.Uint32
	n := u16(end[10:])
	start, length := int64(u32(end[16:])), int64(u32(end[12:]))
	if u32(end[4:]) != 0 || u16(end[8:]) != n || n == 0 || n > maxEntries ||
		length > 16<<20 || len(end) != 22+int(u16(end[20:])) || start+length != size-int64(len(end)) {
		return false
	}
	rd := io.NewSectionReader(f, start, length)
	var hdr [46]byte
	var prevEnd int64
	for range n {
		if _, err := io.ReadFull(rd, hdr[:]); err != nil || string(hdr[:4]) != "PK\x01\x02" {
			return false
		}
		nameLen := int64(u16(hdr[28:]))
		if nameLen == 0 || nameLen > 1024 {
			return false
		}
		name := make([]byte, nameLen)
		if _, err := io.ReadFull(rd, name); err != nil {
			return false
		}
		// Check that the local header describes this exact entry as well.
		local := int64(u32(hdr[42:]))
		var l [30]byte
		if _, err := f.ReadAt(l[:], local); err != nil || string(l[:4]) != "PK\x03\x04" ||
			!bytes.Equal(l[6:10], hdr[8:12]) || u16(l[26:]) != uint16(nameLen) ||
			u16(l[6:])&8 == 0 && !bytes.Equal(l[14:26], hdr[16:28]) {
			return false
		}
		alias := make([]byte, nameLen)
		if _, err := f.ReadAt(alias, local+30); err != nil || !bytes.Equal(name, alias) {
			return false
		}
		if local < prevEnd {
			return false
		}
		prevEnd = local + 30 + nameLen + int64(u16(l[28:])) + int64(u32(hdr[20:]))
		if prevEnd > start {
			return false
		}
		if _, err := rd.Seek(int64(u16(hdr[30:]))+int64(u16(hdr[32:])), io.SeekCurrent); err != nil {
			return false
		}
	}
	pos, err := rd.Seek(0, io.SeekCurrent)
	return err == nil && pos == length
}

// ZIP inspection and manifest readback both derive programDir from the
// approved entry with path.Split. Only the versioned sing-box layout may
// carry libcronet.dll. All runtime files stay in the verified inventory.
func (p Provider) allowsCompanion(programDir, name string) bool {
	if p.kind == Mihomo {
		return false
	}
	if p.kind == SingBox && programDir != "" && name == programDir+"libcronet.dll" {
		return true
	}
	switch name {
	case "wintun.dll", "xray_no_window.vbs", "xray_no_window.cmd", "xray_no_window.ps1":
		return p.kind == Xray
	}
	switch strings.ToLower(path.Ext(name)) {
	case ".txt", ".md", ".json", ".dat", ".yaml", ".yml", ".ini", ".toml", ".csv", ".html", ".png", ".ico":
		return true
	case "":
		return !strings.Contains(path.Base(name), "~")
	}
	return false
}

func inspectManaged(files []*zip.File, p Provider, v string) (string, Issue) {
	if len(files) > maxEntries {
		return "", issue(TooLarge)
	}
	if p.kind == Mihomo && len(files) != 1 {
		return "", issue(UnsafeArchive)
	}
	names := map[string]archiveName{}
	var total uint64
	program := ""
	for _, f := range files {
		name := strings.TrimSuffix(f.Name, "/")
		dir := f.Mode().IsDir()
		if !safeName(name) || strings.Contains(name, "~") || !register(names, name, dir) || f.NonUTF8 ||
			f.Mode().Type()&^fs.ModeDir != 0 || f.ExternalAttrs&(0x40|0x400) != 0 || f.Flags&1 != 0 ||
			(f.Method != zip.Store && f.Method != zip.Deflate) || dir && (f.UncompressedSize64 != 0 || f.CompressedSize64 != 0) {
			return "", issue(UnsafeArchive)
		}
		if f.UncompressedSize64 > maxEntry || f.UncompressedSize64 > maxExpanded-total ||
			f.CompressedSize64 > maxAssetSize || f.UncompressedSize64 > 200*f.CompressedSize64 {
			return "", issue(TooLarge)
		}
		total += f.UncompressedSize64
		if !dir && p.entry(v, name) {
			if program != "" {
				return "", issue(WrongBinary)
			}
			program = name
		}
	}
	// A companion may precede the executable in the ZIP.
	programDir, _ := path.Split(program)
	for _, f := range files {
		if !strings.HasPrefix(f.Name, programDir) ||
			!f.Mode().IsDir() && f.Name != program && !p.allowsCompanion(programDir, f.Name) {
			return "", issue(UnsafeArchive)
		}
	}
	if program == "" {
		return "", issue(WrongBinary)
	}
	return program, Issue{}
}

func unpackManaged(ctx context.Context, f *os.File, p Provider, o Offer, dest *os.Root, report notify) (string, Issue) {
	if !centralOK(f, o.Size) {
		return "", issue(InvalidArchive)
	}
	zr, err := zip.NewReader(f, o.Size)
	if err != nil {
		return "", issue(InvalidArchive)
	}
	program, i := inspectManaged(zr.File, p, o.Version)
	if i.Code != "" {
		return "", i
	}
	report(Extracting, o.Size)
	if children, err := fs.ReadDir(dest.FS(), "."); err != nil || len(children) != 0 {
		return "", issue(RecoveryRequired)
	}
	buf := make([]byte, 128<<10)
	for _, item := range zr.File {
		if ctx.Err() != nil {
			return "", interrupted(ctx)
		}
		rel := filepath.FromSlash(strings.TrimSuffix(item.Name, "/"))
		parent := filepath.Dir(rel)
		if item.Mode().IsDir() {
			parent = rel
		}
		if parent != "." {
			if err := dest.MkdirAll(parent, 0700); err != nil {
				return "", storage(err)
			}
		}
		if !item.Mode().IsDir() {
			if i := extractFile(ctx, item, dest, rel, buf); i.Code != "" {
				return "", i
			}
		}
	}
	return program, interrupted(ctx)
}

// A locally rewritten manifest must not be able to bless replacement bytes.
// Bind every unpacked file to the retained, digest-checked official archive.
func (rec managedRecord) matchesArchive(ctx context.Context, f *os.File) Issue {
	if !centralOK(f, rec.Size) {
		return issue(InvalidArchive)
	}
	z, err := zip.NewReader(f, rec.Size)
	if err != nil {
		return issue(InvalidArchive)
	}
	files := map[string]fingerprint{}
	for _, item := range rec.Files {
		if item.Digest != "" {
			files[item.Name] = item
		}
	}
	buf := make([]byte, 128<<10)
	for _, item := range z.File {
		if ctx.Err() != nil {
			return interrupted(ctx)
		}
		if item.Mode().IsDir() {
			continue
		}
		want, ok := files[item.Name]
		if !ok || item.UncompressedSize64 != uint64(want.Size) || want.Size > maxEntry ||
			item.UncompressedSize64 > 200*item.CompressedSize64 {
			return issue(InvalidInstall)
		}
		reader, err := item.Open()
		if err != nil {
			return issue(InvalidArchive)
		}
		sum := sha256.New()
		var count int64
		for {
			if ctx.Err() != nil {
				reader.Close()
				return interrupted(ctx)
			}
			n, e := reader.Read(buf)
			count += int64(n)
			if count > want.Size || e != nil && e != io.EOF {
				reader.Close()
				return issue(InvalidArchive)
			}
			sum.Write(buf[:n])
			if e == io.EOF {
				break
			}
		}
		if reader.Close() != nil || count != want.Size || "sha256:"+hex.EncodeToString(sum.Sum(nil)) != want.Digest {
			return issue(InvalidInstall)
		}
		delete(files, item.Name)
	}
	if len(files) != 0 {
		return issue(InvalidInstall)
	}
	return interrupted(ctx)
}
