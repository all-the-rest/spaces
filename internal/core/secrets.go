package core

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// loadOrCreateSecretKey returns the persistent 256-bit key used to encrypt
// recoverable MCP URLs at rest. The key lives outside SQLite in the data
// directory (0600) so a database copy alone cannot reveal credentials.
func loadOrCreateSecretKey(dataDir string) ([]byte, error) {
	path := filepath.Join(dataDir, "mcp-secrets.key")
	if raw, err := os.ReadFile(path); err == nil {
		key, err := hex.DecodeString(strings.TrimSpace(string(raw)))
		if err != nil || len(key) != 32 {
			return nil, fmt.Errorf("invalid MCP secret key file %s", path)
		}
		return key, nil
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		// A concurrent startup may have created it first; read that key.
		if os.IsExist(err) {
			raw, readErr := os.ReadFile(path)
			if readErr != nil {
				return nil, readErr
			}
			decoded, decodeErr := hex.DecodeString(strings.TrimSpace(string(raw)))
			if decodeErr != nil || len(decoded) != 32 {
				return nil, fmt.Errorf("invalid MCP secret key file %s", path)
			}
			return decoded, nil
		}
		return nil, err
	}
	_, writeErr := f.WriteString(hex.EncodeToString(key) + "\n")
	if writeErr == nil {
		writeErr = f.Sync()
	}
	closeErr := f.Close()
	if writeErr != nil {
		_ = os.Remove(path)
		return nil, writeErr
	}
	if closeErr != nil {
		_ = os.Remove(path)
		return nil, closeErr
	}
	return key, nil
}

func (a *App) encryptSecret(secret string) (string, error) {
	if len(a.secretKey) != 32 {
		return "", ErrForbidden
	}
	block, err := aes.NewCipher(a.secretKey)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	sealed := gcm.Seal(nonce, nonce, []byte(secret), []byte("spaces:mcp-key:v1"))
	return "v1:" + base64.RawURLEncoding.EncodeToString(sealed), nil
}

// revealableSecret decrypts the stored copy and verifies it against key_hash.
// Any missing, legacy, corrupt or mismatched value fails closed with false.
func (a *App) revealableSecret(ciphertext, keyHash string) (string, bool) {
	if ciphertext == "" || len(a.secretKey) != 32 || !strings.HasPrefix(ciphertext, "v1:") {
		return "", false
	}
	sealed, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(ciphertext, "v1:"))
	if err != nil {
		return "", false
	}
	block, err := aes.NewCipher(a.secretKey)
	if err != nil {
		return "", false
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil || len(sealed) < gcm.NonceSize() {
		return "", false
	}
	nonce, body := sealed[:gcm.NonceSize()], sealed[gcm.NonceSize():]
	plain, err := gcm.Open(nil, nonce, body, []byte("spaces:mcp-key:v1"))
	if err != nil {
		return "", false
	}
	secret := string(plain)
	if len(secret) != 64 || !ConstantTimeEqual(HashToken(secret), keyHash) {
		return "", false
	}
	return secret, true
}
