package local

import "os"

// EnsurePrivateDir creates one private application directory without
// initializing any of the legacy desktop layout.
func EnsurePrivateDir(path string) error { return ensurePrivate(path) }

// LockExclusive locks an already opened file across desktop sessions.
// The caller checks the file's ownership and holds the handle until release.
func LockExclusive(f *os.File) error { return tryLock(f) }
