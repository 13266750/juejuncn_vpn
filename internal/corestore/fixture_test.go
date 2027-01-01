package corestore

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"debug/pe"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("fixture failed (%T)", err)
	}
}

func expect(t *testing.T, i Issue, want Code) {
	t.Helper()
	if i.Code != want || i.Hint != i.LocalHint() || want != "" && i.Hint == "" {
		t.Fatalf("issue %q, want %q (check local hint)", i.Code, want)
	}
}

func peFixture(t *testing.T, machine uint16) []byte {
	t.Helper()
	le := binary.LittleEndian
	b := new(bytes.Buffer)
	dos := make([]byte, 128)
	copy(dos, "MZ")
	le.PutUint32(dos[60:], 128)
	b.Write(dos)
	b.WriteString("PE\x00\x00")
	must(t, binary.Write(b, le, pe.FileHeader{
		Machine: machine, NumberOfSections: 1, SizeOfOptionalHeader: 240,
		Characteristics: pe.IMAGE_FILE_EXECUTABLE_IMAGE,
	}))
	must(t, binary.Write(b, le, pe.OptionalHeader64{
		Magic: 0x20b, AddressOfEntryPoint: 4096, ImageBase: 1 << 32,
		SizeOfImage: 8192, SizeOfHeaders: 512, SectionAlignment: 4096, FileAlignment: 512, NumberOfRvaAndSizes: 16,
	}))
	must(t, binary.Write(b, le, pe.SectionHeader32{
		Name: [8]byte{'.', 't', 'e', 'x', 't'}, VirtualAddress: 4096, VirtualSize: 512, PointerToRawData: 512,
		SizeOfRawData: 512, Characteristics: pe.IMAGE_SCN_MEM_EXECUTE,
	}))
	b.Write(make([]byte, 1024-b.Len()))
	return b.Bytes()
}

type entry struct {
	name string
	data []byte
	mode os.FileMode
}

func pair(t *testing.T, prefix string) []entry {
	t.Helper()
	return []entry{
		{prefix + mainName, peFixture(t, pe.IMAGE_FILE_MACHINE_AMD64), 0700},
		{prefix + coreName, peFixture(t, pe.IMAGE_FILE_MACHINE_AMD64), 0700},
	}
}

func makeZip(t *testing.T, entries ...entry) []byte {
	t.Helper()
	b := new(bytes.Buffer)
	z := zip.NewWriter(b)
	for _, e := range entries {
		h := &zip.FileHeader{Name: e.name, Method: zip.Store}
		h.SetMode(e.mode)
		f, err := z.CreateHeader(h)
		must(t, err)
		_, err = f.Write(e.data)
		must(t, err)
	}
	must(t, z.Close())
	return b.Bytes()
}

func fixture(t *testing.T) []byte {
	t.Helper()
	return makeZip(t, append(pair(t, "Throne/"),
		entry{"Throne/", nil, os.ModeDir | 0700},
		entry{"Throne/plugins/data", []byte("plugin"), 0600},
		entry{"notes", []byte("release"), 0600})...)
}

func release(tag string, data []byte) githubRelease {
	sum := sha256.Sum256(data)
	return githubRelease{Tag: tag, Name: "Throne " + tag, Assets: []githubAsset{
		{Name: "Throne-" + tag + "-windows64.zip", Size: int64(len(data)), Digest: "sha256:" + hex.EncodeToString(sum[:])},
	}}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (fn roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return fn(r) }

func response(status int, data []byte) *http.Response {
	return &http.Response{StatusCode: status, Header: http.Header{},
		ContentLength: int64(len(data)), Body: io.NopCloser(bytes.NewReader(data))}
}

func apiResponse(t *testing.T, v any) *http.Response {
	t.Helper()
	data, err := json.Marshal(v)
	must(t, err)
	return response(200, data)
}

func serve(t *testing.T, m *Manager, tag string, data []byte) {
	t.Helper()
	g := release(tag, data)
	m.api.Transport = roundTrip(func(req *http.Request) (*http.Response, error) {
		if req.Method != "GET" || req.URL.String() != releasesURL+"/tags/"+tag || req.UserAgent() == "" {
			t.Fatal("unexpected release request")
		}
		return apiResponse(t, g), nil
	})
	m.assets.Transport = roundTrip(func(req *http.Request) (*http.Response, error) {
		if req.Method != "GET" || req.URL.String() != assetURL(tag, g.Assets[0].Name) || req.UserAgent() == "" {
			t.Fatal("unexpected asset request")
		}
		return response(200, data), nil
	})
}

func manager(t *testing.T) *Manager {
	t.Helper()
	parent := t.TempDir()
	app := filepath.Join(parent, "app")
	must(t, os.Mkdir(app, 0700))
	m, i := New(app)
	expect(t, i, "")
	offline := roundTrip(func(*http.Request) (*http.Response, error) {
		t.Fatal("unexpected network request")
		return nil, context.Canceled
	})
	m.api.Transport = offline
	m.assets.Transport = offline
	t.Cleanup(func() {
		for dir, want := range map[string]string{parent: "app", app: "cores"} {
			entries, err := os.ReadDir(dir)
			must(t, err)
			for _, e := range entries {
				if e.Name() != want {
					t.Error("unexpected write outside cores")
				}
			}
		}
		clean(t, m)
	})
	return m
}

func clean(t *testing.T, m *Manager) {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(m.dir, staging))
	if !os.IsNotExist(err) && (err != nil || len(entries) != 0) {
		t.Fatal("leftover staging entries")
	}
}

func read(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	must(t, err)
	return data
}

func install(t *testing.T, m *Manager, tag string) InstalledCore {
	t.Helper()
	serve(t, m, tag, fixture(t))
	core, i := m.Install(t.Context(), tag, nil)
	expect(t, i, "")
	clean(t, m)
	return core
}

func noFiles(t *testing.T, m *Manager, version string) {
	t.Helper()
	for _, p := range []string{version, filepath.Join(downloads, version), stateFile} {
		if _, err := os.Lstat(filepath.Join(m.dir, p)); !os.IsNotExist(err) {
			t.Error("failed job left published files")
		}
	}
	clean(t, m)
}

func checkPrivateDTO(t *testing.T, value any) {
	t.Helper()
	data, err := json.Marshal(value)
	must(t, err)
	for _, s := range []string{"digest", "sha256", "path", "programdir", "https:"} {
		if strings.Contains(strings.ToLower(string(data)), s) {
			t.Error("private data in public DTO")
		}
	}
}
