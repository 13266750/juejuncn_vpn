//go:build windows && amd64 && m1real && m6real

package engine

// M6CrashCore simulates unexpected exit of only the current verified child.
// No PID or external program can be supplied to this test helper.
func (s *Supervisor) M6CrashCore(generation string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.view.Generation == generation && s.view.CanOperate() && s.current != nil && s.current.child != nil && s.current.child.owns() && s.current.child.terminateJob()
}
