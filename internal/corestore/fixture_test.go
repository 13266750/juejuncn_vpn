package corestore

import (
	"archive/zip"
	"bytes"
	"debug/pe"
	"encoding/binary"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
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

func manager(t *testing.T) *Manager {
	t.Helper()
	parent := t.TempDir()
	app := filepath.Join(parent, "app")
	must(t, os.Mkdir(app, 0700))
	m, i := New(app)
	expect(t, i, "")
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
