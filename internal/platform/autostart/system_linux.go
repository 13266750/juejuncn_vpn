package autostart

import "os"

func system(exe string) *Manager {
	m := &Manager{expected: desktopEntry(exe)}
	if home, err := os.UserHomeDir(); err == nil {
		m.entry = fileEntry{desktopPath(home, os.Getenv("XDG_CONFIG_HOME"))}
	}
	return m
}
