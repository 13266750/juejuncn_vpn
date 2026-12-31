package sysproxy

import (
	"context"
	"errors"
	"os"
	"time"
)

type linuxBackend struct{}

func systemBackend() backend                    { return linuxBackend{} }
func (linuxBackend) kind() string               { return gnome }
func (linuxBackend) services() ([]string, Code) { return nil, "" }

func gnomeSession(ctx context.Context) (gnomeAdapter, Code) {
	var a gnomeAdapter
	session := os.Getenv("XDG_SESSION_ID")
	if os.Geteuid() == 0 || session == "" || !desktopGNOME(os.Getenv("XDG_CURRENT_DESKTOP")) || os.Getenv("DBUS_SESSION_BUS_ADDRESS") == "" {
		return a, NoSession
	}
	if os.Getenv("DCONF_PROFILE") != "" || os.Getenv("GSETTINGS_SCHEMA_DIR") != "" {
		return a, Irreversible
	}
	if b := os.Getenv("GSETTINGS_BACKEND"); b != "" && b != "dconf" {
		return a, Irreversible
	}
	// dconf read with a system-db profile would conflate inherited values with
	// explicit ones. Refuse ambiguous profiles instead of losing inheritance.
	data, err := os.ReadFile("/etc/dconf/profile/user")
	if err != nil && !errors.Is(err, os.ErrNotExist) || err == nil && !userProfile(string(data)) {
		return a, Irreversible
	}
	a.run = systemCommand(ctx, "DBUS_SESSION_BUS_ADDRESS", "HOME", "XDG_RUNTIME_DIR", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_DATA_DIRS", "GSETTINGS_BACKEND")
	a.owner = unixOwner(os.Geteuid(), session)
	out, ok := a.run(gdbus, "call", "--session", "--dest", "org.freedesktop.DBus", "--object-path", "/org/freedesktop/DBus", "--method", "org.freedesktop.DBus.NameHasOwner", "org.gnome.Shell")
	if !ok || out != "(true,)" {
		return a, NoSession
	}
	return a, ""
}

func (linuxBackend) read(names []string) (snapshot, Code) {
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	a, c := gnomeSession(ctx)
	if c != "" {
		return snapshot{Platform: gnome}, c
	}
	return a.read(names)
}
func (linuxBackend) write(ch change) Code {
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	a, c := gnomeSession(ctx)
	if c != "" {
		return c
	}
	return a.write(ch)
}
