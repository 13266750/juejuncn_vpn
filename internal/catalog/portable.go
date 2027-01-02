package catalog

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"strings"
	"unicode/utf8"
)

// Portable v1 fixes the KDF cost in code. Never accept a work factor from
// the archive. The protected field is version || salt || nonce || ciphertext || tag.
const (
	portableVersion = 1
	saltBytes       = 16
	iterations      = 600_000
)

func ValidPassphrase(passphrase string) bool {
	if len(passphrase) > 256*utf8.UTFMax || !utf8.ValidString(passphrase) ||
		strings.ContainsAny(passphrase, "\r\n\x00") || strings.TrimSpace(passphrase) == "" {
		return false
	}
	n := utf8.RuneCountInString(passphrase)
	return n >= 12 && n <= 256
}

// The canonical archive header is authenticated along with the full record.
// This protection is never selected as a fallback for userProtect.
func portableProtection(passphrase string, header []byte) protection {
	return func(data []byte, seal bool) ([]byte, error) {
		if !ValidPassphrase(passphrase) || len(header) == 0 {
			return nil, ErrProtection
		}
		var prefix []byte
		if seal {
			prefix = make([]byte, 1+saltBytes)
			prefix[0] = portableVersion
			rand.Read(prefix[1:])
		} else {
			if len(data) <= 1+saltBytes+28 || data[0] != portableVersion {
				return nil, ErrProtection
			}
			prefix, data = data[:1+saltBytes], data[1+saltBytes:]
		}
		key, err := pbkdf2.Key(sha256.New, passphrase, prefix[1:], iterations, 32)
		if err != nil {
			return nil, ErrProtection
		}
		defer clear(key)
		block, err := aes.NewCipher(key)
		if err != nil {
			return nil, ErrProtection
		}
		aead, err := cipher.NewGCMWithRandomNonce(block)
		if err != nil {
			return nil, ErrProtection
		}
		if seal {
			return aead.Seal(prefix, nil, data, header), nil
		}
		return aead.Open(nil, nil, data, header)
	}
}

func SealPortableBackup(s Snapshot, passphrase string, header []byte) ([]byte, error) {
	return sealBackup(s, portableProtection(passphrase, header))
}

func OpenPortableBackup(data []byte, passphrase string, header []byte) (Snapshot, error) {
	return openBackup(data, portableProtection(passphrase, header))
}
