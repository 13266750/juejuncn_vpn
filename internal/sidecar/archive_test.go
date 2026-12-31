package sidecar

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"testing"
	"time"

	throne "github.com/throneproj/Throne-api"
)

func TestBusinessAccessWrapsOfficialArchiveClient(t *testing.T) {
	// A zero-value client is enough to check identity. No SDK method runs.
	sdk := new(throne.Client)
	s := &Supervisor{
		current: &run{ctx: t.Context(), api: sdk},
		view: Snapshot{Phase: Ready, UpdatedAt: time.Now(), Generation: 1,
			ProcessAlive: true, APIReachable: true, CoreAlive: true, Capabilities: Capabilities{Headless: true}},
	}
	a, p := s.AcquireBusiness(1)
	if p.Code != "" {
		t.Fatal("could not lease the official client")
	}
	defer a.Release(false)
	wrapped, ok := a.BusinessClient.(archiveClient)
	if !ok || wrapped.businessSDK != sdk || wrapped.call == nil {
		t.Fatal("archive requests did not reuse the authenticated client")
	}
	if _, generic := a.BusinessClient.(interface {
		Call(context.Context, string, string, map[string]string, any, any) error
	}); generic {
		t.Fatal("business lease exposes raw calls")
	}
}

func TestArchiveClientFixedSDKRequests(t *testing.T) {
	// No transport. The only generic method is on the SDK side of this
	// adapter, never on the interface leased to the business session.
	data := bytes.Repeat([]byte{'~'}, 3)
	sum := sha256.Sum256(data)
	step := 0
	missing := &throne.APIError{Status: 404, Code: throne.CodeNotFound}
	a := archiveClient{call: func(ctx context.Context, method, path string, query map[string]string, body, out any) error {
		step++
		if ctx != t.Context() || step != 4 && query != nil {
			t.Fatal("wrong context or query")
		}
		switch step {
		case 1:
			b := body.(map[string]any)
			if method != "POST" || path != "/v1/restores" || len(b) != 2 || b["size"] != int64(6) ||
				b["sha256"] != hex.EncodeToString(sum[:]) {
				t.Fatal("unexpected opening request")
			}
			r := out.(*RestoreStart)
			if r.ID != -1 {
				t.Fatal("missing ID could become zero")
			}
			r.ID, r.ChunkLimit = 4, 3
		case 2, 3:
			b := body.(map[string]any)
			wait, hasWait := b["wait"]
			if method != "PUT" || path != "/v1/restores/4" || b["offset"] != int64(3*(step-2)) ||
				!bytes.Equal(b["data"].([]byte), data) || len(b) != step || hasWait != (step == 3) || hasWait && wait != false {
				t.Fatal("unexpected upload request")
			}
			r := out.(*throne.RestoreUpload)
			r.ID = 4
		case 4:
			if method != "GET" || path != "/v1/backups/7" || len(query) != 1 || query["length"] != "1" || body != nil || out != nil {
				t.Fatal("cleanup check exposed content or repeated deletion")
			}
			return missing
		}
		return nil
	}}
	open, err := a.OpenRestore(t.Context(), 6, sum)
	if err != nil || open.ID != 4 || open.ChunkLimit != 3 {
		t.Fatal("lost opening acknowledgement")
	}
	for i := range 2 {
		r, err := a.PutRestore(t.Context(), open.ID, int64(i*3), data, i == 1)
		if err != nil || r.ID != 4 {
			t.Fatal("lost chunk response")
		}
	}
	if !errors.Is(a.ProbeBackup(t.Context(), 7), missing) || step != 4 {
		t.Fatal("cleanup check or request count")
	}
}
