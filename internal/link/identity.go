package link

import (
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo"
)

const (
	secretService   = "com.datap.app.link"
	secretKeyV1     = "noise-identity-v1"
	secretKeyV2     = "noise-identity-v2"
)

// LoadOrCreateIdentity tries to reuse the 0.3.x keychain identity
// (com.datap.app.link / noise-identity-v1), then noise-identity-v2, and
// generates + persists a new X25519 key if neither exists (plan §5).
func LoadOrCreateIdentity(dataDir string) (Key, error) {
	// 1) Try mygo.Secrets (OS Keychain / Windows Credential Manager).
	svc := mygo.Secrets.Service(secretService)
	for _, name := range []string{secretKeyV1, secretKeyV2} {
		if val, err := svc.Get(name); err == nil && len(val) > 0 {
			if k, ok := decodeHexKey(string(val)); ok {
				return k, nil
			}
		}
	}

	// 2) Fallback file in dataDir (used when OS keychain is unavailable).
	fallbackPath := filepath.Join(dataDir, ".identity-v2.key")
	if raw, err := os.ReadFile(fallbackPath); err == nil {
		if k, ok := decodeHexKey(string(raw)); ok {
			return k, nil
		}
	}

	// 3) Generate a fresh identity key.
	k, err := RandomKey()
	if err != nil {
		return Key{}, err
	}
	encoded := hex.EncodeToString(k[:])
	if err := svc.Set(secretKeyV2, []byte(encoded)); err == nil {
		return k, nil
	}
	if dataDir != "" {
		_ = os.MkdirAll(dataDir, 0o755)
		_ = os.WriteFile(fallbackPath, []byte(encoded), 0o600)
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
