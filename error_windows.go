package main

import "golang.org/x/sys/windows"

// Storage can fail before a WebView can safely use its data directory.
func showStartupError(message string) {
	text, _ := windows.UTF16PtrFromString(message)
	caption, _ := windows.UTF16PtrFromString(title)
	_, _ = windows.MessageBox(0, text, caption, windows.MB_OK|windows.MB_ICONERROR)
}
