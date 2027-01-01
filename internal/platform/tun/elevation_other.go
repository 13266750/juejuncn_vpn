//go:build !windows

package tun

func elevated() bool { return false }
