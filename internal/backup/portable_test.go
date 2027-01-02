package backup

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/13266750/juejuncn_vpn/internal/catalog"
)

const fakePass = "fake-口令-test-only"

func TestPortableAuthentication(t *testing.T) {
	s := fixture()
	now := time.Unix(27, 0)
	first, err := EncodePortable(s, now, fakePass)
	if err != nil || bytes.Contains(first, []byte(marker)) || bytes.Contains(first, []byte(fakePass)) {
		t.Fatal("portable export")
	}
	second, err := EncodePortable(s, now, fakePass)
	if err != nil || bytes.Equal(first, second) {
		t.Fatal("missing randomization")
	}
	got, mode, err := DecodePortable(first, fakePass)
	if err != nil || mode != Portable || got.Revision != 1 || got.Settings.StartOnLogin ||
		got.Active.LastGoodRevision != 0 || len(got.Pending) != 0 || got.Profiles[0].Nodes[0].Auth != s.Profiles[0].Nodes[0].Auth ||
		got.Sources[0].Locator != s.Sources[0].Locator {
		t.Fatal("incomplete portable restore")
	}
	if _, _, err = Decode(first); !errors.Is(err, ErrPassphrase) {
		t.Fatal("opened without passphrase")
	}
	if _, _, err = DecodePortable(first, fakePass+" "); !errors.Is(err, ErrPassphrase) {
		t.Fatal("ignored significant whitespace")
	}
	for _, change := range []func(*archive){
		func(a *archive) { a.Created = a.Created.Add(time.Second) },
		func(a *archive) { a.Protected[1] ^= 1 },
		func(a *archive) { a.Protected[len(a.Protected)-1] ^= 1 },
		func(a *archive) { a.Protected = a.Protected[:12] },
		func(a *archive) { a.Protected[0]++ },
	} {
		var a archive
		if json.Unmarshal(first, &a) != nil {
			t.Fatal("archive fixture")
		}
		change(&a)
		tampered, e := a.marshal()
		if e != nil {
			t.Fatal("canonical edit")
		}
		if _, _, e = DecodePortable(tampered, fakePass); !errors.Is(e, ErrPassphrase) {
			t.Fatal("accepted rechecksummed edit")
		}
	}
}

func TestPortableModesAndLimits(t *testing.T) {
	s := fixture()
	for _, p := range []string{"", "fake-short", strings.Repeat(" ", 12), strings.Repeat("假", 257), fakePass + "\n", fakePass + "\x00"} {
		if data, err := EncodePortable(s, time.Now(), p); !errors.Is(err, ErrPassphrase) || len(data) > 0 {
			t.Fatal("bad passphrase accepted")
		}
	}
	if !catalog.ValidPassphrase(strings.Repeat("假", 12)) || !catalog.ValidPassphrase(strings.Repeat("假", 256)) {
		t.Fatal("Unicode length")
	}
	for _, mode := range []string{Redacted, Local} {
		data, err := Encode(s, mode, time.Now())
		if mode == Local && errors.Is(err, catalog.ErrProtection) {
			continue
		}
		if err != nil {
			t.Fatal("legacy fixture")
		}
		if _, _, err = DecodePortable(data, fakePass); !errors.Is(err, ErrInvalid) {
			t.Fatal("mode confusion")
		}
	}
}
