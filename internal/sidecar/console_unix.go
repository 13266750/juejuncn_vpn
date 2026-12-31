//go:build linux || darwin

package sidecar

import "os/exec"

func hideConsole(*exec.Cmd) {}
