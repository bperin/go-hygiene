// Package cache provides a tiny SHA-256 disk cache in the OS temp directory.
package cache

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
)

// Hash returns the lowercase hex SHA-256 digest of payload.
func Hash(payload []byte) string {
	sum := sha256.Sum256(payload)
	return hex.EncodeToString(sum[:])
}

// Read returns cached JSON bytes for key under dir, or (nil, false) on miss.
func Read(dir, key string) ([]byte, bool) {
	data, err := os.ReadFile(filepath.Join(dir, key+".json"))
	if err != nil {
		return nil, false
	}
	return data, true
}

// Write persists data as key.json under dir with owner-only permissions.
func Write(dir, key string, data []byte) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, key+".json"), data, 0o600)
}
