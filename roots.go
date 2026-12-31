//go:build !m1smoke

package main

import "github.com/13266750/juejuncn_vpn/internal/local"

func desktopRoots() (local.Dirs, string, error) {
	dirs, err := local.DefaultDirs()
	return dirs, "com.juejuncn.vpn", err
}
