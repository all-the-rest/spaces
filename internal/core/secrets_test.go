package core

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/all-the-rest/spaces/internal/config"
)

func TestAPIKeySecretRevealAuditAndRateLimit(t *testing.T) {
	a, admin := newTestApp(t)
	key, err := a.CreateAPIKey(admin, "", "chatgpt", []string{"projects:read"}, "")
	if err != nil || !key.SecretAvailable || key.Key == "" {
		t.Fatalf("create key: %+v %v", key, err)
	}
	keys, err := a.ListAPIKeys(admin)
	if err != nil || len(keys) != 1 || !keys[0].SecretAvailable {
		t.Fatalf("list keys: %+v %v", keys, err)
	}
	if keys[0].Key != "" || keys[0].URL != "" {
		t.Fatalf("list leaked secret material: %+v", keys[0])
	}
	// Raw list JSON must not contain the secret, ciphertext or hash.
	listedBytes, _ := json.Marshal(keys)
	listed := string(listedBytes)
	for _, forbidden := range []string{key.Key, HashToken(key.Key), "v1:"} {
		if strings.Contains(listed, forbidden) {
			t.Fatalf("list leaked %q: %s", forbidden, listed)
		}
	}

	rev, err := a.RevealAPIKey(admin, key.ID, "192.0.2.10")
	if err != nil || rev.Secret != key.Key || rev.KeyID != key.ID || rev.RevealCount != 1 {
		t.Fatalf("reveal: %+v %v", rev, err)
	}
	var reveals int
	if err := a.DB.QueryRow(`SELECT COUNT(*) FROM mcp_key_reveals WHERE key_id=? AND user_id=?`, key.ID, admin.UserID).Scan(&reveals); err != nil || reveals != 1 {
		t.Fatalf("audit rows: %d %v", reveals, err)
	}
	rev, err = a.RevealAPIKey(admin, key.ID, "192.0.2.11")
	if err != nil || rev.RevealCount != 2 {
		t.Fatalf("second reveal: %+v %v", rev, err)
	}
	// A different user cannot reveal someone else's key (uniform not found).
	other := Principal{UserID: "usr_other", Scopes: map[string]bool{"projects:read": true}}
	if _, err := a.RevealAPIKey(other, key.ID, ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign reveal should be hidden: %v", err)
	}
	// Per-user reveal limit is 10 within the window (2 already used).
	for i := 0; i < 8; i++ {
		if _, err := a.RevealAPIKey(admin, key.ID, "192.0.2.10"); err != nil {
			t.Fatalf("reveal %d: %v", i+3, err)
		}
	}
	if _, err := a.RevealAPIKey(admin, key.ID, "192.0.2.10"); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("11th reveal should be rate limited: %v", err)
	}
	// Revoked and expired keys are never revealable.
	if err := a.RevokeAPIKey(admin, key.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := a.RevealAPIKey(admin, key.ID, "192.0.2.10"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("revoked key reveal: %v", err)
	}
	expired, err := a.CreateAPIKey(admin, "", "expired", []string{"projects:read"}, "2000-01-01T00:00:00.000000000Z")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.RevealAPIKey(admin, expired.ID, ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expired key reveal: %v", err)
	}
	if _, err := a.AuthenticateAPIKey(expired.Key); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expired key authenticated: %v", err)
	}
}

func TestLegacyAndCorruptSecretsFailClosed(t *testing.T) {
	a, admin := newTestApp(t)
	legacy := NewToken()
	res, err := a.DB.Exec(`INSERT INTO mcp_keys(id,user_id,name,key_hash,secret_ciphertext,scopes_json,expires_at,created_at)
		VALUES('key_legacy',?,?,?,'',?,'','2026-01-01T00:00:00.000000000Z')`,
		admin.UserID, "legacy", HashToken(legacy), MarshalJSON([]string{"projects:read"}))
	if err != nil {
		t.Fatal(err)
	}
	_, _ = res.RowsAffected()
	keys, err := a.ListAPIKeys(admin)
	if err != nil || len(keys) != 1 || keys[0].SecretAvailable {
		t.Fatalf("legacy key should not be revealable: %+v %v", keys, err)
	}
	if _, err := a.RevealAPIKey(admin, "key_legacy", ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("legacy reveal: %v", err)
	}
	// Existing bearer auth still works for legacy keys.
	if _, err := a.AuthenticateAPIKey(legacy); err != nil {
		t.Fatalf("legacy bearer auth: %v", err)
	}

	key, err := a.CreateAPIKey(admin, "", "corrupt", []string{"projects:read"}, "")
	if err != nil {
		t.Fatal(err)
	}
	// Corrupt ciphertext fails closed even though the hash still authenticates.
	if _, err := a.DB.Exec(`UPDATE mcp_keys SET secret_ciphertext='v1:AAAA' WHERE id=?`, key.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := a.RevealAPIKey(admin, key.ID, ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("corrupt ciphertext reveal: %v", err)
	}
	// Mismatched valid ciphertext from another key also fails the hash check.
	other, err := a.CreateAPIKey(admin, "", "other", []string{"projects:read"}, "")
	if err != nil {
		t.Fatal(err)
	}
	var cipher string
	if err := a.DB.QueryRow(`SELECT secret_ciphertext FROM mcp_keys WHERE id=?`, other.ID).Scan(&cipher); err != nil {
		t.Fatal(err)
	}
	if _, err := a.DB.Exec(`UPDATE mcp_keys SET secret_ciphertext=? WHERE id=?`, cipher, key.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := a.RevealAPIKey(admin, key.ID, ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("mismatched ciphertext reveal: %v", err)
	}
}

func TestMCPSecretKeyFilePersistenceAndCorruption(t *testing.T) {
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	cfg.DataDir = t.TempDir()
	a, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	keyPath := filepath.Join(cfg.DataDir, "mcp-secrets.key")
	info, err := os.Stat(keyPath)
	if err != nil || info.Mode().Perm() != 0o600 || info.Size() == 0 {
		t.Fatalf("secret key file: %+v %v", info, err)
	}
	if _, err := a.DB.Exec(`INSERT INTO users(id,subject,email,display_name,is_admin,created_at) VALUES('usr_admin','test:admin','admin@example.test','Admin',1,'2026-01-01T00:00:00.000000000Z')`); err != nil {
		t.Fatal(err)
	}
	admin := Principal{UserID: "usr_admin", IsAdmin: true, Scopes: map[string]bool{"admin": true, "projects:read": true}}
	key, err := a.CreateAPIKey(admin, "", "persist", []string{"projects:read"}, "")
	if err != nil {
		t.Fatal(err)
	}
	a.Close()

	// Reopening with the same data directory keeps the key revealable.
	b, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if rev, err := b.RevealAPIKey(admin, key.ID, ""); err != nil || rev.Secret != key.Key {
		t.Fatalf("reveal after reopen: %+v %v", rev, err)
	}
	b.Close()

	// Missing key file on a DB with stored ciphertexts must fail startup:
	// generating a fresh key would silently orphan every stored secret.
	if err := os.Remove(keyPath); err != nil {
		t.Fatal(err)
	}
	if c, err := New(cfg); err == nil {
		c.Close()
		t.Fatal("startup silently rotated a missing secret key file")
	}

	// Corrupt key file must fail startup (fail closed, never silently rotate).
	if err := os.WriteFile(keyPath, []byte("not-hex\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if c, err := New(cfg); err == nil {
		c.Close()
		t.Fatal("startup accepted corrupt secret key file")
	}
}

func TestRevealRefusesDelegatedCredentials(t *testing.T) {
	a, admin := newTestApp(t)
	key, err := a.CreateAPIKey(admin, "", "full", AllScopes(), "")
	if err != nil {
		t.Fatal(err)
	}
	// MCP-key and OAuth principals are refused even with admin authority.
	for _, src := range []string{"mcp_key", "oauth"} {
		delegated := admin
		delegated.Source = src
		if _, err := a.RevealAPIKey(delegated, key.ID, ""); !errors.Is(err, ErrNotFound) {
			t.Fatalf("source %s reveal: %v", src, err)
		}
	}
	// Session principals with admin authority still reveal.
	session := admin
	session.Source = "oidc"
	if rev, err := a.RevealAPIKey(session, key.ID, ""); err != nil || rev.Secret != key.Key {
		t.Fatalf("session reveal: %+v %v", rev, err)
	}
	// Millisecond-formatted expiry (admin UI toISOString) is enforced.
	expired, err := a.CreateAPIKey(admin, "", "millis", []string{"projects:read"}, "2000-01-01T00:00:00.000Z")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.AuthenticateAPIKey(expired.Key); !errors.Is(err, ErrForbidden) {
		t.Fatalf("millis-expired key authenticated: %v", err)
	}
	if _, err := a.RevealAPIKey(session, expired.ID, ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("millis-expired key revealed: %v", err)
	}
}

func TestRevealAuditRetentionPrune(t *testing.T) {
	a, admin := newTestApp(t)
	key, err := a.CreateAPIKey(admin, "", "retention", []string{"projects:read"}, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.RevealAPIKey(admin, key.ID, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := a.DB.Exec(`UPDATE mcp_key_reveals SET created_at='2000-01-01T00:00:00.000000000Z'`); err != nil {
		t.Fatal(err)
	}
	a.cleanupExpired()
	var remaining int
	if err := a.DB.QueryRow(`SELECT COUNT(*) FROM mcp_key_reveals`).Scan(&remaining); err != nil || remaining != 0 {
		t.Fatalf("old reveal audit rows not pruned: %d %v", remaining, err)
	}
}
