package local

import "path/filepath"

func xdgDirs(home string, getenv func(string) string) Dirs {
	base := func(key, fallback string) string {
		path := getenv(key)
		if !filepath.IsAbs(path) {
			path = filepath.Join(home, fallback)
		}
		return filepath.Join(path, appDir)
	}
	return Dirs{
		UI:    base("XDG_CONFIG_HOME", ".config"),
		State: base("XDG_STATE_HOME", ".local/state"),
		Data:  filepath.Join(base("XDG_DATA_HOME", ".local/share"), "managed"),
	}
}
