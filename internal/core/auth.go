package core

import (
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/all-the-rest/spaces/internal/db"
)

// APIKey is a revocable remote-MCP credential. The raw secret is returned on
// creation and via the audited reveal endpoint; list responses only expose
// secret_available.
type APIKey struct {
	ID              string   `json:"id"`
	UserID          string   `json:"user_id"`
	Name            string   `json:"name"`
	Key             string   `json:"key,omitempty"`
	URL             string   `json:"url,omitempty"`
	Scopes          []string `json:"scopes"`
	ExpiresAt       string   `json:"expires_at"`
	RevokedAt       string   `json:"revoked_at"`
	LastUsedAt      string   `json:"last_used_at"`
	CreatedAt       string   `json:"created_at"`
	SecretAvailable bool     `json:"secret_available"`
}

// APIKeyReveal is the audited result of revealing a stored MCP URL secret.
type APIKeyReveal struct {
	KeyID       string `json:"key_id"`
	Secret      string `json:"secret"`
	RevealedAt  string `json:"revealed_at"`
	RevealCount int    `json:"reveal_count"`
}

func (a *App) userScopes(userID string) (map[string]bool, bool, string, string, error) {
	var isAdmin int
	var email, name string
	err := a.DB.QueryRow(`SELECT is_admin,email,display_name FROM users WHERE id=?`, userID).Scan(&isAdmin, &email, &name)
	if err != nil {
		return nil, false, "", "", err
	}
	scopes := map[string]bool{}
	if isAdmin != 0 {
		for _, s := range AllScopes() {
			scopes[s] = true
		}
	} else {
		for _, s := range []string{"projects:read", "files:read", "assets:read", "shares:read"} {
			scopes[s] = true
		}
	}
	return scopes, isAdmin != 0, email, name, nil
}

func (a *App) CreateAPIKey(p Principal, userID, name string, scopes []string, expiresAt string) (APIKey, error) {
	if !p.IsAdmin || !p.Has("admin") {
		return APIKey{}, ErrForbidden
	}
	if userID == "" {
		userID = p.UserID
	}
	if strings.TrimSpace(name) == "" {
		return APIKey{}, fmt.Errorf("%w: key name required", ErrInvalid)
	}
	if len(scopes) == 0 {
		return APIKey{}, fmt.Errorf("%w: at least one scope required", ErrInvalid)
	}
	for _, s := range scopes {
		if !ValidScope(s) {
			return APIKey{}, fmt.Errorf("%w: unknown scope %q", ErrInvalid, s)
		}
	}
	raw := NewToken()
	ciphertext, err := a.encryptSecret(raw)
	if err != nil {
		return APIKey{}, err
	}
	k := APIKey{
		ID: NewID("key_"), UserID: userID, Name: name, Key: raw,
		Scopes: scopes, ExpiresAt: expiresAt, CreatedAt: db.Now(), SecretAvailable: true,
	}
	_, err = a.DB.Exec(`INSERT INTO mcp_keys(id,user_id,name,key_hash,secret_ciphertext,scopes_json,expires_at,created_at) VALUES(?,?,?,?,?,?,?,?)`,
		k.ID, k.UserID, k.Name, HashToken(raw), ciphertext, MarshalJSON(scopes), expiresAt, k.CreatedAt)
	return k, err
}

func (a *App) ListAPIKeys(p Principal) ([]APIKey, error) {
	if !p.IsAdmin || !p.Has("admin") {
		return nil, ErrForbidden
	}
	rows, err := a.DB.Query(`SELECT id,user_id,name,scopes_json,expires_at,revoked_at,last_used_at,created_at,secret_ciphertext,key_hash FROM mcp_keys ORDER BY created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []APIKey{}
	for rows.Next() {
		var k APIKey
		var scopes, ciphertext, keyHash string
		if err := rows.Scan(&k.ID, &k.UserID, &k.Name, &scopes, &k.ExpiresAt, &k.RevokedAt, &k.LastUsedAt, &k.CreatedAt, &ciphertext, &keyHash); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(scopes), &k.Scopes)
		_, k.SecretAvailable = a.revealableSecret(ciphertext, keyHash)
		out = append(out, k)
	}
	return out, rows.Err()
}

func (a *App) RevokeAPIKey(p Principal, id string) error {
	if !p.IsAdmin || !p.Has("admin") {
		return ErrForbidden
	}
	_, err := a.DB.Exec(`UPDATE mcp_keys SET revoked_at=? WHERE id=?`, db.Now(), id)
	return err
}

const (
	revealRateLimit  = 10
	revealRateWindow = time.Minute
)

// RevealRetryAfterSeconds is the Retry-After value advertised with 429
// responses from the reveal endpoint (single source of truth for the window).
const RevealRetryAfterSeconds = int(revealRateWindow / time.Second)

// RevealAPIKey decrypts a stored MCP URL secret. Only browser-session
// principals with admin management authority may reveal: delegated
// credentials (MCP keys, OAuth tokens) are refused even for the owning user,
// so a read-only token can never escalate to a higher-scope key's secret.
// Every successful reveal is audited; missing/foreign/revoked/expired or
// non-revealable keys fail closed with ErrNotFound (uniform, no oracle).
// Reveals are rate-limited per user and key (10 per minute). RevealCount
// counts retained audit rows (90-day pruning), not lifetime reveals.
func (a *App) RevealAPIKey(p Principal, id, ip string) (APIKeyReveal, error) {
	var userID, ciphertext, keyHash, expiresAt, revokedAt string
	err := a.DB.QueryRow(`SELECT user_id,secret_ciphertext,key_hash,expires_at,revoked_at FROM mcp_keys WHERE id=?`, id).
		Scan(&userID, &ciphertext, &keyHash, &expiresAt, &revokedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return APIKeyReveal{}, ErrNotFound
	}
	if err != nil {
		return APIKeyReveal{}, err
	}
	// Allowlist: only browser-session principals ("oidc" from the HTTP layer;
	// "" for direct core callers/tests) may reveal. Delegated credentials
	// (MCP keys, OAuth tokens, any future source) are refused by default.
	if p.Source != "oidc" && p.Source != "" {
		return APIKeyReveal{}, ErrNotFound
	}
	if !p.IsAdmin || !p.Has("admin") {
		return APIKeyReveal{}, ErrNotFound
	}
	_ = userID
	if revokedAt != "" {
		return APIKeyReveal{}, ErrNotFound
	}
	if expiresAt != "" {
		if exp := ParseTime(expiresAt); !exp.IsZero() && timeNow().After(exp) {
			return APIKeyReveal{}, ErrNotFound
		}
	}
	secret, ok := a.revealableSecret(ciphertext, keyHash)
	if !ok {
		return APIKeyReveal{}, ErrNotFound
	}

	a.revealMu.Lock()
	defer a.revealMu.Unlock()
	now := db.Now()
	cutoff := FormatTime(timeNow().Add(-revealRateWindow))
	var recent int
	if err := a.DB.QueryRow(`SELECT COUNT(*) FROM mcp_key_reveals WHERE key_id=? AND user_id=? AND created_at>=?`, id, p.UserID, cutoff).Scan(&recent); err != nil {
		return APIKeyReveal{}, err
	}
	if recent >= revealRateLimit {
		return APIKeyReveal{}, ErrRateLimited
	}
	if len(ip) > 45 {
		ip = ip[:45]
	}
	tx, err := a.DB.Begin()
	if err != nil {
		return APIKeyReveal{}, err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`INSERT INTO mcp_key_reveals(id,key_id,user_id,ip_address,created_at) VALUES(?,?,?,?,?)`,
		NewID("mkr_"), id, p.UserID, ip, now); err != nil {
		return APIKeyReveal{}, err
	}
	var total int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM mcp_key_reveals WHERE key_id=?`, id).Scan(&total); err != nil {
		return APIKeyReveal{}, err
	}
	if err := tx.Commit(); err != nil {
		return APIKeyReveal{}, err
	}
	return APIKeyReveal{KeyID: id, Secret: secret, RevealedAt: now, RevealCount: total}, nil
}

// AuthenticateAPIKey validates a Bearer key and intersects its scopes with live user roles.
func (a *App) AuthenticateAPIKey(raw string) (Principal, error) {
	if len(raw) != 64 {
		return Principal{}, ErrForbidden
	}
	var id, userID, scopesJSON, expiresAt, revokedAt string
	err := a.DB.QueryRow(`SELECT id,user_id,scopes_json,expires_at,revoked_at FROM mcp_keys WHERE key_hash=?`, HashToken(raw)).
		Scan(&id, &userID, &scopesJSON, &expiresAt, &revokedAt)
	if err != nil {
		return Principal{}, ErrForbidden
	}
	if revokedAt != "" {
		return Principal{}, ErrForbidden
	}
	if expiresAt != "" {
		if exp := ParseTime(expiresAt); !exp.IsZero() && timeNow().After(exp) {
			return Principal{}, ErrForbidden
		}
	}
	var allowed []string
	if err := json.Unmarshal([]byte(scopesJSON), &allowed); err != nil {
		return Principal{}, ErrForbidden
	}
	userScopes, isAdmin, email, name, err := a.userScopes(userID)
	if err != nil {
		return Principal{}, ErrForbidden
	}
	effective := map[string]bool{}
	for _, s := range allowed {
		if userScopes[s] {
			effective[s] = true
		}
	}
	_, _ = a.DB.Exec(`UPDATE mcp_keys SET last_used_at=? WHERE id=?`, db.Now(), id)
	return Principal{UserID: userID, Email: email, DisplayName: name, IsAdmin: isAdmin, Scopes: effective, Source: "mcp_key"}, nil
}

// Sessions (browser admin UI)

type Session struct {
	Token   string `json:"token"`
	CSRF    string `json:"csrf_token"`
	Expires string `json:"expires_at"`
}

func (a *App) StartSession(userID string) (Session, error) {
	raw := NewToken()
	s := Session{Token: raw, CSRF: NewToken()[:32], Expires: FormatTime(timeNow().Add(a.Cfg.SessionTTL))}
	_, err := a.DB.Exec(`INSERT INTO sessions(token_hash,user_id,csrf_token,expires_at,created_at) VALUES(?,?,?,?,?)`,
		HashToken(raw), userID, s.CSRF, s.Expires, db.Now())
	return s, err
}

func (a *App) AuthenticateSession(raw string) (Principal, error) {
	if len(raw) != 64 {
		return Principal{}, ErrForbidden
	}
	var userID string
	var expires string
	err := a.DB.QueryRow(`SELECT user_id,expires_at FROM sessions WHERE token_hash=?`, HashToken(raw)).Scan(&userID, &expires)
	if err != nil {
		return Principal{}, ErrForbidden
	}
	if exp := ParseTime(expires); exp.IsZero() || timeNow().After(exp) {
		return Principal{}, ErrForbidden
	}
	scopes, isAdmin, email, name, err := a.userScopes(userID)
	if err != nil {
		return Principal{}, ErrForbidden
	}
	return Principal{UserID: userID, Email: email, DisplayName: name, IsAdmin: isAdmin, Scopes: scopes, Source: "oidc"}, nil
}

func (a *App) SessionCSRF(raw string) (string, error) {
	var csrf string
	err := a.DB.QueryRow(`SELECT csrf_token FROM sessions WHERE token_hash=?`, HashToken(raw)).Scan(&csrf)
	return csrf, err
}

func (a *App) EndSession(raw string) error {
	_, err := a.DB.Exec(`DELETE FROM sessions WHERE token_hash=?`, HashToken(raw))
	return err
}

// OIDC (Authentik): Authorization Code + PKCE + local RS256 ID-token validation.

type OIDCFlow struct {
	State    string
	Nonce    string
	Verifier string
}

func (a *App) OIDCEnabled() bool { return a.Cfg.OIDCIssuer != "" }

func (a *App) BeginOIDC() (OIDCFlow, string, error) {
	if !a.OIDCEnabled() {
		return OIDCFlow{}, "", fmt.Errorf("%w: OIDC not configured", ErrInvalid)
	}
	meta, err := a.oidcDiscovery()
	if err != nil {
		return OIDCFlow{}, "", err
	}
	flow := OIDCFlow{State: NewToken(), Nonce: NewToken(), Verifier: NewToken()}
	challenge := pkceChallenge(flow.Verifier)
	_, err = a.DB.Exec(`INSERT INTO oidc_flows(state_hash,nonce,verifier,expires_at) VALUES(?,?,?,?)`,
		HashToken(flow.State), flow.Nonce, flow.Verifier, FormatTime(timeNow().Add(10*time.Minute)))
	if err != nil {
		return OIDCFlow{}, "", err
	}
	q := url.Values{}
	q.Set("response_type", "code")
	q.Set("client_id", a.Cfg.OIDCClientID)
	q.Set("redirect_uri", a.Cfg.OIDCRedirectURL)
	q.Set("scope", "openid profile email")
	q.Set("state", flow.State)
	q.Set("nonce", flow.Nonce)
	q.Set("code_challenge", challenge)
	q.Set("code_challenge_method", "S256")
	sep := "?"
	if strings.Contains(meta.AuthorizationEndpoint, "?") {
		sep = "&"
	}
	return flow, meta.AuthorizationEndpoint + sep + q.Encode(), nil
}

func pkceChallenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func (a *App) CompleteOIDC(code, state string) (Session, error) {
	if !a.OIDCEnabled() {
		return Session{}, ErrForbidden
	}
	var nonce, verifier, expires string
	var used int
	err := a.DB.QueryRow(`SELECT nonce,verifier,expires_at,used FROM oidc_flows WHERE state_hash=?`, HashToken(state)).
		Scan(&nonce, &verifier, &expires, &used)
	if err != nil || used != 0 || timeNow().After(ParseTime(expires)) {
		return Session{}, ErrForbidden
	}
	res, err := a.DB.Exec(`UPDATE oidc_flows SET used=1 WHERE state_hash=? AND used=0`, HashToken(state))
	if err != nil {
		return Session{}, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return Session{}, ErrForbidden
	}
	meta, err := a.oidcDiscovery()
	if err != nil {
		return Session{}, err
	}
	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("code", code)
	form.Set("redirect_uri", a.Cfg.OIDCRedirectURL)
	form.Set("client_id", a.Cfg.OIDCClientID)
	form.Set("client_secret", a.Cfg.OIDCClientSecret)
	form.Set("code_verifier", verifier)
	resp, err := oidcHTTPClient().PostForm(meta.TokenEndpoint, form)
	if err != nil {
		return Session{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return Session{}, ErrForbidden
	}
	var tr struct {
		IDToken string `json:"id_token"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, oidcMaxBodyBytes)).Decode(&tr); err != nil || tr.IDToken == "" {
		return Session{}, ErrForbidden
	}
	claims, err := a.verifyIDToken(tr.IDToken, nonce, meta.JWKSURI)
	if err != nil {
		return Session{}, err
	}
	sub, _ := claims["sub"].(string)
	if sub == "" {
		return Session{}, ErrForbidden
	}
	email, _ := claims["email"].(string)
	name, _ := claims["name"].(string)
	subject := meta.Issuer + "|" + sub
	isAdmin := 0
	if a.Cfg.BootstrapAdminEmail != "" && strings.EqualFold(email, a.Cfg.BootstrapAdminEmail) {
		isAdmin = 1
	}
	var userID string
	err = a.DB.QueryRow(`SELECT id FROM users WHERE subject=?`, subject).Scan(&userID)
	if errors.Is(err, sql.ErrNoRows) {
		userID = NewID("usr_")
		_, err = a.DB.Exec(`INSERT INTO users(id,subject,email,display_name,is_admin,created_at) VALUES(?,?,?,?,?,?)`,
			userID, subject, email, name, isAdmin, db.Now())
	} else if err == nil && isAdmin == 1 {
		_, err = a.DB.Exec(`UPDATE users SET is_admin=1,email=?,display_name=? WHERE id=?`, email, name, userID)
	}
	if err != nil {
		return Session{}, err
	}
	return a.StartSession(userID)
}

func (a *App) verifyIDToken(token, wantNonce, jwksURI string) (map[string]any, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return nil, ErrForbidden
	}
	decode := func(s string) ([]byte, error) {
		return base64.RawURLEncoding.DecodeString(s)
	}
	headBytes, err := decode(parts[0])
	if err != nil {
		return nil, ErrForbidden
	}
	var head struct{ Alg, Kid string }
	if err := json.Unmarshal(headBytes, &head); err != nil || head.Alg != "RS256" {
		return nil, ErrForbidden
	}
	payloadBytes, err := decode(parts[1])
	if err != nil {
		return nil, ErrForbidden
	}
	var claims map[string]any
	if err := json.Unmarshal(payloadBytes, &claims); err != nil {
		return nil, ErrForbidden
	}
	// Trailing slashes in iss are tolerated without loosening the issuer binding.
	if iss, _ := claims["iss"].(string); strings.TrimRight(iss, "/") != strings.TrimRight(a.Cfg.OIDCIssuer, "/") {
		return nil, ErrForbidden
	}
	switch aud := claims["aud"].(type) {
	case string:
		if aud != a.Cfg.OIDCClientID {
			return nil, ErrForbidden
		}
	case []any:
		found := false
		for _, v := range aud {
			if s, ok := v.(string); ok && s == a.Cfg.OIDCClientID {
				found = true
			}
		}
		if !found {
			return nil, ErrForbidden
		}
	default:
		return nil, ErrForbidden
	}
	if nonce, _ := claims["nonce"].(string); nonce != wantNonce {
		return nil, ErrForbidden
	}
	exp, _ := claims["exp"].(float64)
	if exp == 0 || timeNow().After(time.Unix(int64(exp), 0).Add(60*time.Second)) {
		return nil, ErrForbidden
	}
	key, err := a.jwksKey(jwksURI, head.Kid)
	if err != nil {
		return nil, err
	}
	sig, err := decode(parts[2])
	if err != nil {
		return nil, ErrForbidden
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(key, crypto.SHA256, digest[:], sig); err != nil {
		return nil, ErrForbidden
	}
	return claims, nil
}

func (a *App) jwksKey(jwksURI, kid string) (*rsa.PublicKey, error) {
	if !sameOIDCOrigin(a.Cfg.OIDCIssuer, jwksURI) {
		return nil, ErrForbidden
	}
	resp, err := oidcHTTPClient().Get(jwksURI)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, ErrForbidden
	}
	var jwks struct {
		Keys []struct {
			Kty string `json:"kty"`
			Kid string `json:"kid"`
			N   string `json:"n"`
			E   string `json:"e"`
		} `json:"keys"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, oidcMaxBodyBytes)).Decode(&jwks); err != nil {
		return nil, ErrForbidden
	}
	for _, k := range jwks.Keys {
		if k.Kty != "RSA" || (kid != "" && k.Kid != kid) {
			continue
		}
		nb, err := base64.RawURLEncoding.DecodeString(k.N)
		if err != nil {
			continue
		}
		eb, err := base64.RawURLEncoding.DecodeString(k.E)
		if err != nil {
			continue
		}
		var exp int
		for _, b := range eb {
			exp = exp<<8 | int(b)
		}
		return &rsa.PublicKey{N: new(big.Int).SetBytes(nb), E: exp}, nil
	}
	return nil, ErrForbidden
}

// OAuth 2.1 authorization-code flow with PKCE for remote MCP clients (e.g. ChatGPT).

type OAuthClient struct {
	ClientID      string   `json:"client_id"`
	Name          string   `json:"name"`
	RedirectURIs  []string `json:"redirect_uris"`
	AllowedScopes []string `json:"allowed_scopes"`
}

func (a *App) RegisterOAuthClient(name string, redirects, scopes []string) (OAuthClient, error) {
	if len(redirects) == 0 || len(scopes) == 0 {
		return OAuthClient{}, fmt.Errorf("%w: redirect_uris and scopes required", ErrInvalid)
	}
	c := OAuthClient{ClientID: NewID("ocl_"), Name: name, RedirectURIs: redirects, AllowedScopes: scopes}
	_, err := a.DB.Exec(`INSERT INTO oauth_clients(client_id,name,redirect_uris_json,allowed_scopes_json) VALUES(?,?,?,?)`,
		c.ClientID, c.Name, MarshalJSON(redirects), MarshalJSON(scopes))
	return c, err
}

func (a *App) GetOAuthClient(id string) (OAuthClient, error) {
	var c OAuthClient
	var r, s string
	err := a.DB.QueryRow(`SELECT client_id,name,redirect_uris_json,allowed_scopes_json FROM oauth_clients WHERE client_id=?`, id).Scan(&c.ClientID, &c.Name, &r, &s)
	if errors.Is(err, sql.ErrNoRows) {
		return c, ErrNotFound
	}
	if err != nil {
		return c, err
	}
	_ = json.Unmarshal([]byte(r), &c.RedirectURIs)
	_ = json.Unmarshal([]byte(s), &c.AllowedScopes)
	return c, nil
}

func (a *App) StartOAuthCode(p Principal, clientID, redirectURI, challenge string, scopes []string) (string, error) {
	c, err := a.GetOAuthClient(clientID)
	if err != nil {
		return "", err
	}
	if !containsStr(c.RedirectURIs, redirectURI) || challenge == "" {
		return "", fmt.Errorf("%w: invalid redirect_uri or PKCE challenge", ErrInvalid)
	}
	valid := []string{}
	for _, s := range scopes {
		if containsStr(c.AllowedScopes, s) && p.Has(s) {
			valid = append(valid, s)
		}
	}
	if len(valid) == 0 {
		return "", ErrForbidden
	}
	code := NewToken()
	_, err = a.DB.Exec(`INSERT INTO oauth_codes(code_hash,user_id,client_id,redirect_uri,code_challenge,scopes_json,expires_at)
		VALUES(?,?,?,?,?,?,?)`, HashToken(code), p.UserID, clientID, redirectURI, challenge, MarshalJSON(valid),
		FormatTime(timeNow().Add(5*time.Minute)))
	return code, err
}

func (a *App) ExchangeOAuthCode(code, clientID, redirectURI, verifier string) (string, []string, error) {
	var userID, storedClient, storedRedirect, challenge, scopesJSON, expires string
	var used int
	err := a.DB.QueryRow(`SELECT user_id,client_id,redirect_uri,code_challenge,scopes_json,expires_at,used FROM oauth_codes WHERE code_hash=?`, HashToken(code)).
		Scan(&userID, &storedClient, &storedRedirect, &challenge, &scopesJSON, &expires, &used)
	if err != nil || used != 0 || storedClient != clientID || storedRedirect != redirectURI || timeNow().After(ParseTime(expires)) {
		return "", nil, ErrForbidden
	}
	if pkceChallenge(verifier) != challenge {
		return "", nil, ErrForbidden
	}
	var scopes []string
	if err := json.Unmarshal([]byte(scopesJSON), &scopes); err != nil {
		return "", nil, ErrForbidden
	}
	if _, err := a.DB.Exec(`UPDATE oauth_codes SET used=1 WHERE code_hash=?`, HashToken(code)); err != nil {
		return "", nil, err
	}
	key, err := a.CreateAPIKey(Principal{IsAdmin: true, Scopes: map[string]bool{"admin": true}}, userID, "oauth:"+clientID, scopes,
		FormatTime(timeNow().Add(time.Hour)))
	return key.Key, scopes, err
}

func containsStr(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// CreateSetupToken issues a one-time, short-lived enrollment token (never a permanent key).
func (a *App) CreateSetupToken(p Principal) (string, error) {
	if !p.Has("admin") {
		return "", ErrForbidden
	}
	tok := NewToken()
	payload := map[string]string{"user_id": p.UserID}
	_, err := a.DB.Exec(`INSERT INTO temp_urls(id,kind,target_id,token_hash,payload_json,expires_at)
		VALUES(?,?,?,?,?,?)`, NewID("turl_"), "setup", p.UserID, HashToken(tok), MarshalJSON(payload),
		FormatTime(timeNow().Add(5*time.Minute)))
	return tok, err
}

// RedeemSetupToken consumes a one-time setup token and mints a scoped API key.
func (a *App) RedeemSetupToken(tok, name string, scopes []string) (APIKey, error) {
	if len(tok) != 64 {
		return APIKey{}, ErrForbidden
	}
	var payload, expires, usedAt, revokedAt, kind string
	err := a.DB.QueryRow(`SELECT kind,payload_json,expires_at,used_at,revoked_at FROM temp_urls WHERE token_hash=?`, HashToken(tok)).
		Scan(&kind, &payload, &expires, &usedAt, &revokedAt)
	if err != nil || kind != "setup" || usedAt != "" || revokedAt != "" || timeNow().After(ParseTime(expires)) {
		return APIKey{}, ErrForbidden
	}
	var data struct {
		UserID string `json:"user_id"`
	}
	_ = json.Unmarshal([]byte(payload), &data)
	if data.UserID == "" {
		return APIKey{}, ErrForbidden
	}
	userScopes, _, _, _, err := a.userScopes(data.UserID)
	if err != nil {
		return APIKey{}, ErrForbidden
	}
	if len(scopes) == 0 {
		for s := range userScopes {
			scopes = append(scopes, s)
		}
	}
	for _, s := range scopes {
		if !userScopes[s] {
			return APIKey{}, ErrForbidden
		}
	}
	tx, err := a.DB.Begin()
	if err != nil {
		return APIKey{}, err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`UPDATE temp_urls SET used_at=? WHERE token_hash=? AND used_at=''`, db.Now(), HashToken(tok))
	if err != nil {
		return APIKey{}, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return APIKey{}, ErrForbidden
	}
	if err := tx.Commit(); err != nil {
		return APIKey{}, err
	}
	return a.CreateAPIKey(Principal{IsAdmin: true, Scopes: map[string]bool{"admin": true}}, data.UserID, name, scopes,
		FormatTime(timeNow().Add(time.Hour)))
}

func ConstantTimeEqual(a, b string) bool {
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}
