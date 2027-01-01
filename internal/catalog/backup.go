package catalog

// Use a distinct record identity so neither a protected revision nor a
// protected backup can be substituted for the other. The caller resets
// all local revision numbers before sealing.
var backupRef = reference{1, "jvbackup/v1"}

func SealBackup(s Snapshot) ([]byte, error) {
	return sealBackup(s, userProtect)
}

func sealBackup(s Snapshot, protect protection) ([]byte, error) {
	if s.Revision != backupRef.Revision || s.Validate() != nil {
		return nil, ErrIntegrity
	}
	b, err := encode(backupRef, s)
	if err != nil {
		return nil, err
	}
	defer clear(b)
	return protect(b, true)
}

func OpenBackup(sealed []byte) (Snapshot, error) {
	return openBackup(sealed, userProtect)
}

func openBackup(sealed []byte, protect protection) (Snapshot, error) {
	if len(sealed) == 0 || len(sealed) > maxSealed {
		return Snapshot{}, ErrIntegrity
	}
	b, err := protect(sealed, false)
	if err != nil {
		return Snapshot{}, ErrProtection
	}
	defer clear(b)
	if len(b) == 0 || len(b) > maxPlain {
		return Snapshot{}, ErrIntegrity
	}
	return decode(backupRef, b)
}
