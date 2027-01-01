//go:build m1smoke

package main

import (
	"os"
	"path/filepath"

	"github.com/13266750/juejuncn_vpn/internal/local"
)

// Smoke binaries are built in disposable directories. Never redirect Windows
// known folders or accept a data root from WebView, arguments or environment.
func desktopRoots() (local.Dirs, string, error) {
	exe, err := os.Executable()
	base := filepath.Join(filepath.Dir(exe), "juejuncn_vpn")
	return local.Dirs{UI: filepath.Join(base, "ui"), State: filepath.Join(base, "state"), Data: filepath.Join(base, "managed")}, "com.juejuncn.vpn.smoke", err
}
