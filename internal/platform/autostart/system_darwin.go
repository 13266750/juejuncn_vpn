package autostart

import "os"

func system(exe string) *Manager {
	m := &Manager{expected: launchAgent(exe)}
	if home, err := os.UserHomeDir(); err == nil {
		m.entry = fileEntry{agentPath(home)}
	}
	return m
}
