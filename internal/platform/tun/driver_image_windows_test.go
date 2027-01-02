package tun

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func TestDriverPeer(t *testing.T) {
	const root = `C:\Windows`
	const driver = root + `\System32\drivers\wintun.sys`
	const store = root + `\System32\DriverStore\FileRepository\wintun.inf_amd64_8ed20477a29aa8f7\wintun.sys`
	if driverPeer(root, strings.ToUpper(driver)) != store || driverPeer(root, store) != driver {
		t.Fatal("expected driver pair")
	}
	for _, path := range []string{
		`C:\Temp\wintun.sys`, driver + ":stream", driver + ".",
		strings.Replace(store, "8ed20477", "8ed20478", 1),
		strings.Replace(store, "amd64", "x86", 1),
		strings.Replace(store, "FileRepository", "Other", 1),
		strings.Replace(driver, "drivers", `other\..\drivers`, 1),
	} {
		if driverPeer(root, path) != "" {
			t.Error("unexpected hard-link partner")
		}
	}
}

func TestDriverPairIdentity(t *testing.T) {
	root := t.TempDir()
	a, b := filepath.Join(root, "a"), filepath.Join(root, "b")
	c, d := filepath.Join(root, "c"), filepath.Join(root, "d")
	data := []byte("synthetic image")
	sum := sha256.Sum256(data)
	want := hex.EncodeToString(sum[:])
	for _, name := range []string{a, c} {
		if os.WriteFile(name, data, 0600) != nil {
			t.Fatal("image fixture")
		}
	}
	if os.Link(a, b) != nil || os.Link(c, d) != nil {
		t.Fatal("link fixture")
	}
	matches := func(path, digest string) bool {
		t.Helper()
		first, err := openImage(a)
		if err != nil {
			t.Fatal("first handle")
		}
		defer windows.CloseHandle(first)
		second, err := openImage(path)
		if err != nil {
			t.Fatal("second handle")
		}
		defer windows.CloseHandle(second)
		if f, err := os.OpenFile(path, os.O_WRONLY, 0); err == nil {
			f.Close()
			t.Fatal("write not excluded while checking image")
		}
		return sameImage(first, second, digest)
	}
	if !matches(b, want) || matches(b, wintunSHA256) || matches(c, want) {
		t.Fatal("identity and content must both match")
	}
	if os.Link(a, filepath.Join(root, "extra")) != nil || matches(b, want) {
		t.Fatal("third name accepted")
	}
	if os.Remove(filepath.Join(root, "extra")) != nil || os.WriteFile(b, []byte("synthetic other"), 0600) != nil || matches(b, want) {
		t.Fatal("changed image accepted")
	}
}
