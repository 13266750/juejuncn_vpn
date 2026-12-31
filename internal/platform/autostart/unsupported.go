//go:build !windows && !linux && !darwin

package autostart

func system(string) *Manager { return &Manager{unsupported: true} }
