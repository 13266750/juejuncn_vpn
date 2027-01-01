package sidecar

import (
	"context"
	"strings"
	"testing"

	throne "github.com/throneproj/Throne-api"
)

func TestSupportedVersionLifecycle(t *testing.T) {
	for _, version := range []string{"1.4.0", "1.4.7", "1.5.0", "1.5.1", "1.6.0", "1.10.0", "2.0.0"} {
		t.Run(version, func(t *testing.T) {
			check := strings.Replace(cleanCheck, "1.5.0", version, 1)
			if !SupportedVersion(version) || ParseCheck([]byte(check), 0).Version != version {
				t.Fatal("compatible build not recognized")
			}
			b := &fakeBackend{check: check, ownerVersion: version}
			b.status = func(context.Context, int32) (*throne.Status, error) {
				st := goodStatus()
				st.Version = version
				return st, nil
			}
			s := fake(t, b)
			if s.Start(t.Context()) != nil || s.Refresh(t.Context()) != nil {
				t.Fatal("supported version could not start or refresh")
			}
			v := s.Snapshot()
			if !v.CanOperate() || v.Version != version || v.Preflight.Version != version || b.reads.Load() != 2 {
				t.Fatal("unexpected version evidence")
			}
			if s.Shutdown(t.Context()) != nil || b.stops.Load() != 1 {
				t.Fatal("compatible owner could not shut down")
			}
		})
	}
	if v := ParseCheck([]byte("[INFO] build: Throne v1.5.1"), 0).Version; v != "1.5.1" {
		t.Fatal("build label not normalized")
	}
	hint := Problem{Code: Unsupported}.Hint()
	if !strings.Contains(hint, "1.4.0") || !strings.Contains(hint, "1.5.0") || ThroneVersion != "1.5.0" {
		t.Fatal("missing minimum or baseline")
	}
}

func TestUnsupportedVersionsBlockLaunchAndStatus(t *testing.T) {
	for _, version := range []string{
		"0.99.0", "1.3.0", "1.3.2", "1.3.9999", "", "1.5", "1.5.0.1", "1.5.x", "-1.5.0",
		"01.5.0", "1.05.0", "1.5.00", "1.5.0-dev", "1.5.0-beta.1", "1.5.0+build",
		"1.5.0 garbage", "1.5.0 ", strings.Repeat("9", 61) + ".0.0",
	} {
		if SupportedVersion(version) {
			t.Errorf("accepted invalid or old version %q", version)
		}
		b := &fakeBackend{check: strings.Replace(cleanCheck, "1.5.0", version, 1)}
		s := fake(t, b)
		if problemCode(s.Start(t.Context())) != Unsupported || b.launches.Load() != 0 {
			t.Errorf("preflight did not block %q", version)
		}
		v := Snapshot{Preflight: Check{Version: version}}
		st := goodStatus()
		st.Version = version
		if _, p := ProjectNode(v, st); p.Code != Unsupported {
			t.Errorf("invalid matching status accepted for %q", version)
		}
	}
	if SupportedVersion("v1.5.1") || SupportedVersion(" 1.5.1") {
		t.Fatal("runtime version must be canonical")
	}
}

func TestSupportedVersionsMustMatchPreflight(t *testing.T) {
	for _, atRefresh := range []bool{false, true} {
		b := &fakeBackend{}
		b.status = func(_ context.Context, n int32) (*throne.Status, error) {
			st := goodStatus()
			if !atRefresh || n > 1 {
				st.Version = "1.5.1"
			}
			return st, nil
		}
		s := fake(t, b)
		err := s.Start(t.Context())
		if atRefresh {
			if err != nil {
				t.Fatal(err)
			}
			err = s.Refresh(t.Context())
		}
		if problemCode(err) != Unsupported || s.Snapshot().CanOperate() || s.Snapshot().Phase != Failed {
			t.Fatal("different supported status version trusted")
		}
	}
}

func TestOwnerVersionMustMatchBeforeConnectAndStop(t *testing.T) {
	b := &fakeBackend{ownerVersion: "1.4.7"}
	s := fake(t, b)
	if problemCode(s.Start(t.Context())) != Unsupported || b.connections.Load() != 0 {
		t.Fatal("connected to owner with different build")
	}
	b.ownerVersion = "1.5.0"
	if err := s.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	b.ownerVersion = "1.5.1"
	if problemCode(s.Shutdown(t.Context())) != Unsupported || b.stops.Load() != 0 {
		t.Fatal("sent stop to owner with different build")
	}
}
