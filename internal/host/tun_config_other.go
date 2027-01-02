//go:build !windows

package host

func tunConfigIdentity(*managedConfig) string { return "" }
