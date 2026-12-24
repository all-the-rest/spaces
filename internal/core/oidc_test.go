package core

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type oidcTestProvider struct {
	server    *httptest.Server
	issuer    string // configured issuer, with trailing slash
	key       *rsa.PrivateKey
	kid       string
	discHits  atomic.Int32
	tokenHits atomic.Int32
	jwksHits  atomic.Int32

	discoveryStatus int
	mutateDiscovery func(map[string]any)
	claims          func(nonce string) map[string]any
	signWithKey     *rsa.PrivateKey

	redirectDiscoveryTo string
	redirectTokenTo     string
	redirectJWKSTo      string
}

func newOIDCTestProvider(t *testing.T, issuerSuffix string) *oidcTestProvider {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	p := &oidcTestProvider{key: key, kid: "test-key-1"}
	p.server = httptest.NewServer(http.HandlerFunc(p.serve))
	t.Cleanup(p.server.Close)
	p.issuer = p.server.URL + issuerSuffix
	return p
}

func (p *oidcTestProvider) serve(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/application/o/spaces/.well-known/openid-configuration":
		p.discHits.Add(1)
		if p.redirectDiscoveryTo != "" {
			http.Redirect(w, r, p.redirectDiscoveryTo, http.StatusFound)
			return
		}
		if p.discoveryStatus != 0 {
			w.WriteHeader(p.discoveryStatus)
			return
		}
		base := strings.TrimRight(p.issuer, "/") + "/"
		doc := map[string]any{
			"issuer":                 p.issuer,
			"authorization_endpoint": base + "authorize/",
			"token_endpoint":         base + "token/",
			"jwks_uri":               base + "jwks/",
		}
		if p.mutateDiscovery != nil {
			p.mutateDiscovery(doc)
		}
		_ = json.NewEncoder(w).Encode(doc)
	case "/application/o/spaces/token/":
		p.tokenHits.Add(1)
		if p.redirectTokenTo != "" {
			http.Redirect(w, r, p.redirectTokenTo, http.StatusTemporaryRedirect)
			return
		}
		if err := r.ParseForm(); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if r.FormValue("client_id") != "spaces-client" || r.FormValue("client_secret") != "spaces-secret" || r.FormValue("code_verifier") == "" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		claims := p.claims("")
		if claims == nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		key := p.key
		if p.signWithKey != nil {
			key = p.signWithKey
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"id_token": p.sign(claims, key)})
	case "/application/o/spaces/jwks/":
		p.jwksHits.Add(1)
		if p.redirectJWKSTo != "" {
			http.Redirect(w, r, p.redirectJWKSTo, http.StatusFound)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"keys": []map[string]string{{
				"kty": "RSA",
				"kid": p.kid,
				"n":   base64.RawURLEncoding.EncodeToString(p.key.PublicKey.N.Bytes()),
				"e":   base64.RawURLEncoding.EncodeToString(big.NewInt(int64(p.key.PublicKey.E)).Bytes()),
			}},
		})
	default:
		http.NotFound(w, r)
	}
}

func (p *oidcTestProvider) sign(claims map[string]any, key *rsa.PrivateKey) string {
	head, _ := json.Marshal(map[string]string{"alg": "RS256", "kid": p.kid, "typ": "JWT"})
	payload, _ := json.Marshal(claims)
	input := base64.RawURLEncoding.EncodeToString(head) + "." + base64.RawURLEncoding.EncodeToString(payload)
	digest := sha256.Sum256([]byte(input))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
	if err != nil {
		panic(err)
	}
	return input + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func setupOIDCApp(t *testing.T, issuer string) *App {
	t.Helper()
	t.Setenv("SPACES_OIDC_ISSUER", issuer)
	t.Setenv("SPACES_OIDC_CLIENT_ID", "spaces-client")
	t.Setenv("SPACES_OIDC_CLIENT_SECRET", "spaces-secret")
	t.Setenv("SPACES_OIDC_REDIRECT_URL", "https://spaces.all-the.rest/auth/oidc/callback")
	t.Setenv("SPACES_ADMIN_BOOTSTRAP_EMAIL", "admin@example.test")
	a, _ := newTestApp(t)
	return a
}

// runOIDCFlow begins a fresh flow and completes it with an ID token whose claims
// are bound to the flow's stored nonce.
func runOIDCFlow(t *testing.T, a *App, p *oidcTestProvider, mutate func(map[string]any, string)) (Session, error) {
	t.Helper()
	_, loc, err := a.BeginOIDC()
	if err != nil {
		return Session{}, err
	}
	u, err := url.Parse(loc)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	if q.Get("code_challenge_method") != "S256" || q.Get("client_id") != "spaces-client" {
		t.Fatalf("unexpected authorization URL %s", loc)
	}
	var nonce string
	if err := a.DB.QueryRow(`SELECT nonce FROM oidc_flows WHERE state_hash=?`, HashToken(q.Get("state"))).Scan(&nonce); err != nil {
		t.Fatal(err)
	}
	p.claims = func(string) map[string]any {
		claims := map[string]any{
			"iss":   p.issuer,
			"sub":   "user-1",
			"aud":   "spaces-client",
			"nonce": nonce,
			"exp":   float64(time.Now().Add(time.Hour).Unix()),
			"email": "admin@example.test",
			"name":  "Test Admin",
		}
		if mutate != nil {
			mutate(claims, nonce)
		}
		return claims
	}
	return a.CompleteOIDC("auth-code", q.Get("state"))
}

func TestOIDCDiscoveryFullFlow(t *testing.T) {
	p := newOIDCTestProvider(t, "/application/o/spaces/")
	a := setupOIDCApp(t, p.issuer)
	flow, loc, err := a.BeginOIDC()
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(loc)
	if err != nil {
		t.Fatal(err)
	}
	if u.Scheme != "http" || u.Host != p.server.Listener.Addr().String() || u.Path != "/application/o/spaces/authorize/" {
		t.Fatalf("expected discovered authorization endpoint, got %s", loc)
	}
	q := u.Query()
	if q.Get("response_type") != "code" || q.Get("code_challenge_method") != "S256" || q.Get("scope") != "openid profile email" {
		t.Fatalf("unexpected authorize query %v", q)
	}
	if flow.State == "" || flow.Nonce == "" || flow.Verifier == "" {
		t.Fatalf("incomplete flow %+v", flow)
	}

	// Complete a fresh flow with a token whose iss carries Authentik's trailing slash.
	sess, err := runOIDCFlow(t, a, p, nil)
	if err != nil {
		t.Fatalf("complete OIDC: %v", err)
	}
	pr, err := a.AuthenticateSession(sess.Token)
	if err != nil || !pr.IsAdmin || pr.Email != "admin@example.test" {
		t.Fatalf("session principal: %+v %v", pr, err)
	}
	wantSubject := p.issuer + "|user-1"
	var gotSubject string
	if err := a.DB.QueryRow(`SELECT subject FROM users WHERE id=?`, pr.UserID).Scan(&gotSubject); err != nil {
		t.Fatal(err)
	}
	if gotSubject != wantSubject {
		t.Fatalf("subject mismatch: got %q, want %q", gotSubject, wantSubject)
	}
	if p.tokenHits.Load() == 0 || p.jwksHits.Load() == 0 {
		t.Fatalf("expected token and JWKS requests, got token=%d jwks=%d", p.tokenHits.Load(), p.jwksHits.Load())
	}
}

func TestOIDCAcceptsSlashlessAndTrailingSlashIssuer(t *testing.T) {
	for _, tc := range []struct {
		name         string
		issuerSuffix string
		tokenIssuer  func(issuer string) string
	}{
		{"configured-with-slash-token-with-slash", "/application/o/spaces/", func(s string) string { return s }},
		{"configured-with-slash-token-slashless", "/application/o/spaces/", func(s string) string { return strings.TrimRight(s, "/") }},
		{"configured-slashless-token-with-slash", "/application/o/spaces", func(s string) string { return s + "/" }},
		{"configured-slashless-token-slashless", "/application/o/spaces", func(s string) string { return strings.TrimRight(s, "/") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newOIDCTestProvider(t, tc.issuerSuffix)
			a := setupOIDCApp(t, p.issuer)
			if _, err := runOIDCFlow(t, a, p, func(claims map[string]any, _ string) {
				claims["iss"] = tc.tokenIssuer(p.issuer)
			}); err != nil {
				t.Fatalf("complete OIDC: %v", err)
			}
			var count int
			if err := a.DB.QueryRow(`SELECT COUNT(*) FROM users`).Scan(&count); err != nil {
				t.Fatal(err)
			}
			if count != 4 { // 3 seeded users (incl. bootstrap admin) + 1 OIDC user
				t.Fatalf("expected stable single OIDC user, got total %d", count)
			}
		})
	}
}

func TestOIDCRejectsInvalidIDTokenClaimsAndSignature(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(claims map[string]any, nonce string)
	}{
		{"wrong_iss", func(c map[string]any, _ string) { c["iss"] = "https://evil.example/application/o/spaces/" }},
		{"wrong_aud_string", func(c map[string]any, _ string) { c["aud"] = "other-client" }},
		{"wrong_aud_array", func(c map[string]any, _ string) { c["aud"] = []any{"other-client"} }},
		{"missing_aud", func(c map[string]any, _ string) { delete(c, "aud") }},
		{"wrong_nonce", func(c map[string]any, _ string) { c["nonce"] = "wrong" }},
		{"expired", func(c map[string]any, _ string) { c["exp"] = float64(time.Now().Add(-10 * time.Minute).Unix()) }},
		{"missing_sub", func(c map[string]any, _ string) { delete(c, "sub") }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := newOIDCTestProvider(t, "/application/o/spaces/")
			a := setupOIDCApp(t, p.issuer)
			_, err := runOIDCFlow(t, a, p, tc.mutate)
			if !errors.Is(err, ErrForbidden) {
				t.Fatalf("expected ErrForbidden, got %v", err)
			}
		})
	}
	t.Run("valid_aud_array", func(t *testing.T) {
		p := newOIDCTestProvider(t, "/application/o/spaces/")
		a := setupOIDCApp(t, p.issuer)
		if _, err := runOIDCFlow(t, a, p, func(c map[string]any, _ string) {
			c["aud"] = []any{"another-client", "spaces-client"}
		}); err != nil {
			t.Fatalf("array aud should be accepted: %v", err)
		}
	})
	t.Run("wrong_signature", func(t *testing.T) {
		p := newOIDCTestProvider(t, "/application/o/spaces/")
		a := setupOIDCApp(t, p.issuer)
		other, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			t.Fatal(err)
		}
		p.signWithKey = other
		if _, err := runOIDCFlow(t, a, p, nil); !errors.Is(err, ErrForbidden) {
			t.Fatalf("expected signature rejection, got %v", err)
		}
	})
}

func TestOIDCDiscoverySecurityAndCaching(t *testing.T) {
	t.Run("issuer_mismatch", func(t *testing.T) {
		p := newOIDCTestProvider(t, "/application/o/spaces/")
		p.mutateDiscovery = func(doc map[string]any) { doc["issuer"] = "https://evil.example/application/o/spaces/" }
		a := setupOIDCApp(t, p.issuer)
		if _, _, err := a.BeginOIDC(); !errors.Is(err, ErrInvalid) {
			t.Fatalf("expected issuer mismatch error, got %v", err)
		}
	})
	for _, field := range []string{"issuer", "authorization_endpoint", "token_endpoint", "jwks_uri"} {
		t.Run("missing_"+field, func(t *testing.T) {
			p := newOIDCTestProvider(t, "/application/o/spaces/")
			p.mutateDiscovery = func(doc map[string]any) { delete(doc, field) }
			a := setupOIDCApp(t, p.issuer)
			if _, _, err := a.BeginOIDC(); !errors.Is(err, ErrInvalid) {
				t.Fatalf("expected incomplete discovery error, got %v", err)
			}
		})
	}
	for _, field := range []string{"authorization_endpoint", "token_endpoint", "jwks_uri"} {
		t.Run("foreign_origin_"+field, func(t *testing.T) {
			p := newOIDCTestProvider(t, "/application/o/spaces/")
			p.mutateDiscovery = func(doc map[string]any) { doc[field] = "https://evil.example/token" }
			a := setupOIDCApp(t, p.issuer)
			if _, _, err := a.BeginOIDC(); !errors.Is(err, ErrInvalid) {
				t.Fatalf("expected endpoint origin mismatch for %s, got %v", field, err)
			}
		})
	}
	t.Run("discovery_unavailable", func(t *testing.T) {
		p := newOIDCTestProvider(t, "/application/o/spaces/")
		p.discoveryStatus = http.StatusServiceUnavailable
		a := setupOIDCApp(t, p.issuer)
		if _, _, err := a.BeginOIDC(); err == nil {
			t.Fatal("expected discovery failure")
		}
		p.server.Close()
		a.oidcMu.Lock()
		a.oidcCache = nil
		a.oidcMu.Unlock()
		if _, _, err := a.BeginOIDC(); err == nil {
			t.Fatal("expected connection failure after provider shutdown")
		}
	})
	t.Run("cache_serves_repeated_calls", func(t *testing.T) {
		p := newOIDCTestProvider(t, "/application/o/spaces/")
		a := setupOIDCApp(t, p.issuer)
		for i := 0; i < 3; i++ {
			if _, err := runOIDCFlow(t, a, p, nil); err != nil {
				t.Fatalf("flow %d: %v", i, err)
			}
		}
		if got := p.discHits.Load(); got != 1 {
			t.Fatalf("expected 1 discovery request (cached), got %d", got)
		}
		if got := p.tokenHits.Load(); got != 3 {
			t.Fatalf("expected 3 token requests, got %d", got)
		}
		if got := p.jwksHits.Load(); got != 3 {
			t.Fatalf("expected 3 JWKS requests, got %d", got)
		}
	})
}

func TestOIDCConcurrentDiscoveryIsRaceFree(t *testing.T) {
	p := newOIDCTestProvider(t, "/application/o/spaces/")
	a := setupOIDCApp(t, p.issuer)
	const n = 8
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		go func() {
			_, _, err := a.BeginOIDC()
			errs <- err
		}()
	}
	for i := 0; i < n; i++ {
		if err := <-errs; err != nil {
			t.Fatalf("concurrent BeginOIDC: %v", err)
		}
	}
	a.oidcMu.Lock()
	cache := a.oidcCache
	a.oidcMu.Unlock()
	if cache == nil || cache.issuer != strings.TrimRight(p.issuer, "/") {
		t.Fatal("discovery cache missing")
	}
}

func TestOIDCRejectsRedirects(t *testing.T) {
	forged, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	var attDisc, attToken, attJWKS atomic.Int32
	var leakedSecret, leakedCode, leakedVerifier atomic.Bool
	attacker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/discovery":
			attDisc.Add(1)
		case "/token":
			attToken.Add(1)
			_ = r.ParseForm()
			if r.FormValue("client_secret") != "" {
				leakedSecret.Store(true)
			}
			if r.FormValue("code") != "" {
				leakedCode.Store(true)
			}
			if r.FormValue("code_verifier") != "" {
				leakedVerifier.Store(true)
			}
		case "/jwks":
			attJWKS.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"keys": []map[string]string{{
					"kty": "RSA", "kid": "test-key-1",
					"n": base64.RawURLEncoding.EncodeToString(forged.PublicKey.N.Bytes()),
					"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(forged.PublicKey.E)).Bytes()),
				}},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(attacker.Close)

	t.Run("discovery_302_to_attacker", func(t *testing.T) {
		p := newOIDCTestProvider(t, "/application/o/spaces/")
		p.redirectDiscoveryTo = attacker.URL + "/discovery"
		a := setupOIDCApp(t, p.issuer)
		if _, _, err := a.BeginOIDC(); !errors.Is(err, ErrInvalid) {
			t.Fatalf("expected redirect rejection, got %v", err)
		}
		if attDisc.Load() != 0 {
			t.Fatalf("attacker received %d discovery requests", attDisc.Load())
		}
		a.oidcMu.Lock()
		cache := a.oidcCache
		a.oidcMu.Unlock()
		if cache != nil {
			t.Fatalf("cache must stay empty after failed discovery: %+v", cache)
		}
	})

	t.Run("token_307_to_attacker", func(t *testing.T) {
		p := newOIDCTestProvider(t, "/application/o/spaces/")
		p.redirectTokenTo = attacker.URL + "/token"
		a := setupOIDCApp(t, p.issuer)
		if _, err := runOIDCFlow(t, a, p, nil); err == nil {
			t.Fatal("expected CompleteOIDC to fail on token redirect")
		}
		if attToken.Load() != 0 || leakedSecret.Load() || leakedCode.Load() || leakedVerifier.Load() {
			t.Fatalf("attacker got token hits=%d leaked(secret=%v code=%v verifier=%v)",
				attToken.Load(), leakedSecret.Load(), leakedCode.Load(), leakedVerifier.Load())
		}
	})

	t.Run("jwks_302_to_attacker", func(t *testing.T) {
		p := newOIDCTestProvider(t, "/application/o/spaces/")
		p.redirectJWKSTo = attacker.URL + "/jwks"
		p.signWithKey = forged // would verify successfully if the JWKS redirect were followed
		a := setupOIDCApp(t, p.issuer)
		if _, err := runOIDCFlow(t, a, p, nil); err == nil {
			t.Fatal("expected CompleteOIDC to fail on JWKS redirect")
		}
		if attJWKS.Load() != 0 {
			t.Fatalf("attacker received %d JWKS requests", attJWKS.Load())
		}
		var sessions int
		if err := a.DB.QueryRow(`SELECT COUNT(*) FROM sessions`).Scan(&sessions); err != nil {
			t.Fatal(err)
		}
		if sessions != 0 {
			t.Fatalf("no admin session must be created, got %d", sessions)
		}
		var users int
		if err := a.DB.QueryRow(`SELECT COUNT(*) FROM users WHERE subject=?`, strings.TrimRight(p.issuer, "/")+"|user-1").Scan(&users); err != nil {
			t.Fatal(err)
		}
		if users != 0 {
			t.Fatalf("no OIDC user must be created, got %d", users)
		}
	})
}
