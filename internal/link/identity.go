package link

import (
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
)

// LoadOrCreateIdentity loads or generates the local X25519 link identity key
// stored in <dataDir>/.identity-v2.key with 0600 permissions.
//
// Storing the key in the user's app data directory (mode 0600) instead of macOS
// Keychain avoids repeated Keychain password prompts on ad-hoc signed builds
// (where every rebuild changes the binary's cdhash).
func LoadOrCreateIdentity(dataDir string) (Key, error) {
	keyPath := filepath.Join(dataDir, ".identity-v2.key")
	if raw, err := os.ReadFile(keyPath); err == nil {
		if k, ok := decodeHexKey(string(raw)); ok {
			return k, nil
		}
	}

	k, err := RandomKey()
	if err != nil {
		return Key{}, err
	}
	if dataDir != "" {
		_ = os.MkdirAll(dataDir, 0o755)
		_ = os.WriteFile(keyPath, []byte(hex.EncodeToString(k[:])), 0o600)
	}
	return k, nil
}

func decodeHexKey(s string) (Key, bool) {
	b, err := hex.DecodeString(strings.TrimSpace(s))
	if err != nil || len(b) != 32 {
		return Key{}, false
	}
	var k Key
	copy(k[:], b)
	return k, true
}
