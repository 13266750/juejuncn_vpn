//go:build linux || darwin

package catalog

// Do not fall back to a plaintext catalog while there is no keychain adapter.
func userProtect([]byte, bool) ([]byte, error) { return nil, ErrProtection }

func syncDirectory(s *Store) error {
	f, err := s.root.Open(".")
	if err != nil {
		return ErrStorage
	}
	defer f.Close()
	if f.Sync() != nil {
		return ErrStorage
	}
	return nil
}
