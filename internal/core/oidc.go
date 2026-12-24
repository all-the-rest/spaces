package core

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	oidcHTTPTimeout   = 5 * time.Second
	oidcDiscoveryTTL  = 5 * time.Minute
	oidcMaxBodyBytes  = 1 << 20
	oidcWellKnownPath = "/.well-known/openid-configuration"
)

// oidcHTTPClient fails closed on redirects so discovery, token and JWKS
// requests can never be followed to a foreign origin.
func oidcHTTPClient() *http.Client {
	return &http.Client{
		Timeout: oidcHTTPTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return fmt.Errorf("%w: OIDC redirect rejected", ErrInvalid)
		},
	}
}

// oidcDiscovery holds the OIDC provider metadata required by the authorization
// code flow. All endpoints are bound to the configured issuer's origin.
type oidcDiscovery struct {
	Issuer                string `json:"issuer"`
	AuthorizationEndpoint string `json:"authorization_endpoint"`
	TokenEndpoint         string `json:"token_endpoint"`
	JWKSURI               string `json:"jwks_uri"`
}

type oidcCacheEntry struct {
	issuer    string
	meta      oidcDiscovery
	fetchedAt time.Time
}

// oidcDiscovery loads provider metadata from the configured issuer with a short
// in-memory TTL cache (no background polling, negligible idle cost).
func (a *App) oidcDiscovery() (oidcDiscovery, error) {
	configured := strings.TrimRight(a.Cfg.OIDCIssuer, "/")
	a.oidcMu.Lock()
	if a.oidcCache != nil && a.oidcCache.issuer == configured && time.Since(a.oidcCache.fetchedAt) < oidcDiscoveryTTL {
		meta := a.oidcCache.meta
		a.oidcMu.Unlock()
		return meta, nil
	}
	a.oidcMu.Unlock()

	meta, err := a.fetchOIDCDiscovery(configured)
	if err != nil {
		return oidcDiscovery{}, err
	}
	a.oidcMu.Lock()
	a.oidcCache = &oidcCacheEntry{issuer: configured, meta: meta, fetchedAt: timeNow()}
	a.oidcMu.Unlock()
	return meta, nil
}

func (a *App) fetchOIDCDiscovery(configured string) (oidcDiscovery, error) {
	base, err := url.Parse(configured)
	if err != nil || (base.Scheme != "http" && base.Scheme != "https") || base.Host == "" || base.User != nil {
		return oidcDiscovery{}, fmt.Errorf("%w: invalid OIDC issuer", ErrInvalid)
	}
	resp, err := oidcHTTPClient().Get(configured + oidcWellKnownPath)
	if err != nil {
		return oidcDiscovery{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return oidcDiscovery{}, fmt.Errorf("%w: OIDC discovery returned HTTP %d", ErrInvalid, resp.StatusCode)
	}
	var meta oidcDiscovery
	if err := json.NewDecoder(io.LimitReader(resp.Body, oidcMaxBodyBytes)).Decode(&meta); err != nil {
		return oidcDiscovery{}, fmt.Errorf("%w: invalid OIDC discovery document", ErrInvalid)
	}
	if meta.Issuer == "" || meta.AuthorizationEndpoint == "" || meta.TokenEndpoint == "" || meta.JWKSURI == "" {
		return oidcDiscovery{}, fmt.Errorf("%w: incomplete OIDC discovery document", ErrInvalid)
	}
	// Discovery issuer must match the configured issuer (trailing slash tolerated).
	if strings.TrimRight(meta.Issuer, "/") != configured {
		return oidcDiscovery{}, fmt.Errorf("%w: OIDC discovery issuer mismatch", ErrInvalid)
	}
	// Bind discovered endpoints to the configured issuer's scheme+host so hostile
	// discovery cannot redirect tokens or JWKS requests to another origin.
	for _, endpoint := range []string{meta.AuthorizationEndpoint, meta.TokenEndpoint, meta.JWKSURI} {
		if !sameOIDCOrigin(configured, endpoint) {
			return oidcDiscovery{}, fmt.Errorf("%w: OIDC discovery endpoint origin mismatch", ErrInvalid)
		}
	}
	return meta, nil
}

func sameOIDCOrigin(configured, endpoint string) bool {
	base, err := url.Parse(configured)
	if err != nil || (base.Scheme != "http" && base.Scheme != "https") || base.Host == "" {
		return false
	}
	u, err := url.Parse(endpoint)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return false
	}
	return strings.EqualFold(u.Scheme, base.Scheme) && strings.EqualFold(u.Host, base.Host)
}
