//go:build !windows && !linux && !darwin

package sysproxy

type unavailable struct{}

func systemBackend() backend                       { return unavailable{} }
func newJournal(string) journal                    { return unavailable{} }
func (unavailable) kind() string                   { return "unsupported" }
func (unavailable) services() ([]string, Code)     { return nil, UnsupportedPlatform }
func (unavailable) read([]string) (snapshot, Code) { return snapshot{}, UnsupportedPlatform }
func (unavailable) write(change) Code              { return UnsupportedPlatform }
func (unavailable) load() (*record, Code)          { return nil, "" }
func (unavailable) save(*record) Code              { return UnsupportedPlatform }
func (unavailable) clear([16]byte) Code            { return UnsupportedPlatform }
func (unavailable) lock() (func(), Code)           { return nil, UnsupportedPlatform }
