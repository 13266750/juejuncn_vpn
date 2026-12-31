package autostart

import (
	"bytes"
	"encoding/xml"
	"path"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
)

func safe(s string) bool {
	return s != "" && utf8.ValidString(s) && !strings.ContainsRune(s, utf8.RuneError) && strings.IndexFunc(s, unicode.IsControl) < 0
}
func windowsCommand(exe string) string {
	if !safe(exe) || len(exe) < 7 || !((exe[0] >= 'a' && exe[0] <= 'z') || (exe[0] >= 'A' && exe[0] <= 'Z')) || exe[1:3] != `:\` || strings.ContainsAny(exe[3:], `":/*?<>|`) || !strings.HasSuffix(strings.ToLower(exe), ".exe") || len(utf16.Encode([]rune(exe)))+2 > 260 {
		return ""
	}
	for _, part := range strings.Split(exe[3:], `\`) {
		if part == "" || part != strings.TrimRight(part, ". ") {
			return ""
		}
	}
	return `"` + exe + `"`
}

func unixExecutable(exe string) bool {
	return safe(exe) && path.IsAbs(exe) && path.Clean(exe) == exe && exe != "/"
}

func launchAgent(exe string) string {
	if !unixExecutable(exe) {
		return ""
	}
	var buf bytes.Buffer
	if xml.EscapeText(&buf, []byte(exe)) != nil {
		return ""
	}
	return `<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0">
<dict>
  <key>Label</key><string>` + name + `</string>
  <key>ProgramArguments</key><array><string>` + buf.String() + `</string></array>
  <key>RunAtLoad</key><true/>
</dict>
</plist>
`
}

func desktopEntry(exe string) string {
	if !unixExecutable(exe) || strings.Contains(exe, "=") {
		return ""
	}
	// Exec is unescaped twice, once as a desktop string, then as a quoted
	// argument. Percent signs must not introduce field codes.
	arg := strings.NewReplacer("\\", "\\\\", "\"", "\\\"", "$", "\\$", "`", "\\`", "%", "%%").Replace(exe)
	arg = strings.ReplaceAll(arg, "\\", "\\\\")
	return "[Desktop Entry]\nType=Application\nName=" + name + "\nExec=\"" + arg + "\"\nTerminal=false\n"
}

func agentPath(home string) string {
	return filepath.Join(home, "Library", "LaunchAgents", name+".plist")
}
func desktopPath(home, config string) string {
	if !filepath.IsAbs(config) {
		config = filepath.Join(home, ".config")
	}
	return filepath.Join(config, "autostart", name+".desktop")
}
