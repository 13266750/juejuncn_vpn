package sysproxy

import (
	"context"
	"os"
	"syscall"
	"time"
)

type darwinBackend struct{}

func systemBackend() backend       { return darwinBackend{} }
func (darwinBackend) kind() string { return mac }
func consoleUser() bool {
	st, err := os.Stat("/dev/console")
	if err != nil || os.Geteuid() == 0 {
		return false
	}
	owner, ok := st.Sys().(*syscall.Stat_t)
	return ok && owner.Uid == uint32(os.Geteuid())
}
func macSession() (macAdapter, context.CancelFunc) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	return macAdapter{systemCommand(ctx), unixOwner(os.Geteuid(), "SystemConfiguration")}, cancel
}
func (darwinBackend) services() ([]string, Code) {
	if !consoleUser() {
		return nil, NoSession
	}
	a, stop := macSession()
	defer stop()
	return a.services()
}
func (darwinBackend) read(names []string) (snapshot, Code) {
	a, stop := macSession()
	defer stop()
	if !consoleUser() {
		return snapshot{}, NoSession
	}
	return a.read(names)
}
func (darwinBackend) write(ch change) Code {
	if !consoleUser() {
		return NoSession
	}
	a, stop := macSession()
	defer stop()
	return a.write(ch)
}
