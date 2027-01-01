package local

import (
	"bytes"
	"crypto/rand"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestArchiveSealAndNonReplacingPublish(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal("temp dir")
	}
	dir := filepath.Join(root, "chosen")
	if ensurePrivate(dir) != nil {
		t.Fatal("fixture")
	}
	path := filepath.Join(dir, "test.archive")
	marker := make([]byte, 13)
	rand.Read(marker)
	for _, mode := range []string{"empty", "size", "collision", "saved"} {
		tmp, err := NewArchiveTemp(path)
		if err != nil {
			t.Fatal("temp create")
		}
		if mode == "empty" {
			if tmp.Seal(0) == nil || tmp.Discard() != nil {
				t.Fatal("empty file")
			}
			continue
		}
		n, err := tmp.Write(marker)
		if n != len(marker) || err != nil {
			t.Fatal("temp write")
		}
		if mode == "size" {
			if tmp.Seal(int64(n+1)) == nil || tmp.Discard() != nil {
				t.Fatal("size mismatch")
			}
			continue
		}
		if tmp.Seal(int64(n)) != nil {
			t.Fatal("seal")
		}
		wrong := bytes.Clone(marker)
		wrong[0] ^= 1
		if tmp.Verify(wrong) == nil || tmp.Verify(marker) != nil {
			t.Fatal("sealed readback")
		}
		if mode == "collision" {
			if os.WriteFile(path, nil, 0600) != nil || tmp.Commit() == nil || tmp.Discard() != nil {
				t.Fatal("name collision")
			}
			if st, err := os.Stat(path); err != nil || st.Size() != 0 {
				t.Fatal("occupied target changed")
			}
			if os.Remove(path) != nil {
				t.Fatal("fixture cleanup")
			}
			continue
		}
		if tmp.Commit() != nil || tmp.Commit() == nil || tmp.Discard() != nil || CheckPrivate(path, false) != nil {
			t.Fatal("publish")
		}
	}
	if _, err := NewArchiveTemp(path); err == nil {
		t.Fatal("existing target")
	}
	f, err := OpenArchive(path)
	if err != nil {
		t.Fatal("reopen")
	}
	data, err := io.ReadAll(f)
	if f.Close() != nil || err != nil || !bytes.Equal(data, marker) {
		t.Fatal("readback")
	}
}

func TestArchivePrivateCreation(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal("temp dir")
	}
	dir = filepath.Join(dir, "private")
	if ensurePrivate(dir) != nil {
		t.Fatal("fixture directory")
	}
	f, err := os.Open(dir)
	if err != nil {
		t.Fatal("open dir")
	}
	defer f.Close()
	path := filepath.Join(dir, "fixture.archive")
	if !plainPath(path) || !validArchiveName(path) {
		t.Fatal("not plain")
	}
	if !archiveDir(f) {
		t.Fatal("untrusted directory")
	}
	tmp, err := NewArchiveTemp(path)
	if tmp == nil {
		t.Fatal("creation failed", err)
	}
	if err != nil || CheckPrivate(filepath.Join(dir, tmp.name), false) != nil || tmp.Commit() == nil {
		t.Error("unprotected or unsealed stream")
	}
	if tmp.Discard() != nil {
		t.Fatal("cleanup failed")
	}
}

func TestArchiveSymlinkAndDirectorySafety(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal("temp dir")
	}
	private := filepath.Join(dir, "chosen")
	if ensurePrivate(private) != nil {
		t.Fatal("fixture")
	}
	if _, err := OpenArchive(private); err == nil {
		t.Fatal("directory accepted")
	}
	if _, err := NewArchiveTemp("relative"); err == nil {
		t.Fatal("relative destination")
	}
	path := filepath.Join(private, "source")
	if os.WriteFile(path, nil, 0600) != nil {
		t.Fatal("source")
	}
	alias := filepath.Join(dir, "alias")
	if err := os.Symlink(private, alias); err != nil {
		t.Skip("test account cannot create symbolic links")
	}
	if _, err := OpenArchive(filepath.Join(alias, "source")); err == nil {
		t.Fatal("linked parent accepted")
	}
	if _, err := NewArchiveTemp(filepath.Join(alias, "output")); err == nil {
		t.Fatal("linked parent destination")
	}
	link := filepath.Join(private, "link")
	if os.Symlink(path, link) != nil {
		t.Fatal("linked fixture")
	}
	if _, err := OpenArchive(link); err == nil {
		t.Fatal("linked source accepted")
	}
	if _, err := NewArchiveTemp(link); err == nil {
		t.Fatal("linked destination accepted")
	}
}
