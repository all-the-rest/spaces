package httpapi

import (
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"strings"

	"github.com/all-the-rest/spaces/internal/core"
)

func (s *Server) oauthMetadata(w http.ResponseWriter, r *http.Request) {
	base := s.baseURL(r)
	writeJSON(w, http.StatusOK, map[string]any{
		"issuer":                                base,
		"authorization_endpoint":                base + "/oauth/authorize",
		"token_endpoint":                        base + "/oauth/token",
		"registration_endpoint":                 base + "/oauth/register",
		"response_types_supported":              []string{"code"},
		"grant_types_supported":                 []string{"authorization_code"},
		"code_challenge_methods_supported":      []string{"S256"},
		"token_endpoint_auth_methods_supported": []string{"none", "client_secret_post"},
		"scopes_supported":                      core.AllScopes(),
	})
}

func (s *Server) protectedResourceMetadata(w http.ResponseWriter, r *http.Request) {
	base := s.baseURL(r)
	writeJSON(w, http.StatusOK, map[string]any{
		"resource":                 base + "/mcp",
		"authorization_servers":    []string{base},
		"bearer_methods_supported": []string{"header"},
		"scopes_supported":         core.AllScopes(),
	})
}

func (s *Server) baseURL(r *http.Request) string {
	if s.App.Cfg.Dev && r.TLS == nil {
		return "http://" + r.Host
	}
	return "https://" + r.Host
}

func validOIDCReturnPath(next string) bool {
	if next == "" || strings.HasPrefix(next, "//") || strings.Contains(next, "\\") {
		return false
	}
	parsed, err := url.Parse(next)
	return err == nil && parsed.Scheme == "" && parsed.Host == "" &&
		strings.HasPrefix(parsed.Path, "/") && !strings.HasPrefix(parsed.Path, "//") &&
		!strings.Contains(parsed.Path, "\\")
}

func (s *Server) applyOIDCNextCookie(w http.ResponseWriter, r *http.Request, next string) {
	cookie := &http.Cookie{
		Name: "spaces_oidc_next", Path: "/auth/oidc", HttpOnly: true,
		SameSite: http.SameSiteLaxMode, Secure: s.secureCookies(r), MaxAge: -1,
	}
	if validOIDCReturnPath(next) {
		cookie.Value = next
		cookie.MaxAge = 600
	}
	http.SetCookie(w, cookie)
}

func (s *Server) oidcRedirect(w http.ResponseWriter, r *http.Request) {
	flow, location, err := s.App.BeginOIDC()
	if err != nil {
		s.applyOIDCNextCookie(w, r, "")
		writeErr(w, err)
		return
	}
	s.applyOIDCNextCookie(w, r, r.URL.Query().Get("next"))
	http.SetCookie(w, &http.Cookie{
		Name: "spaces_oidc_tx", Value: flow.State, Path: "/auth/oidc",
		HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: s.secureCookies(r), MaxAge: 600,
	})
	http.Redirect(w, r, location, http.StatusFound)
}

func (s *Server) oidcCallback(w http.ResponseWriter, r *http.Request) {
	next := ""
	if nextCookie, err := r.Cookie("spaces_oidc_next"); err == nil && validOIDCReturnPath(nextCookie.Value) {
		next = nextCookie.Value
	}
	http.SetCookie(w, &http.Cookie{
		Name: "spaces_oidc_next", Value: "", Path: "/auth/oidc",
		HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: s.secureCookies(r), MaxAge: -1,
	})
	c, err := r.Cookie("spaces_oidc_tx")
	if err != nil {
		http.Error(w, "invalid oidc transaction", http.StatusForbidden)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: "spaces_oidc_tx", Value: "", Path: "/auth/oidc", MaxAge: -1})
	state := r.URL.Query().Get("state")
	if state != c.Value {
		http.Error(w, "invalid state", http.StatusForbidden)
		return
	}
	sess, err := s.App.CompleteOIDC(r.URL.Query().Get("code"), state)
	if err != nil {
		http.Error(w, "oidc authentication failed", http.StatusForbidden)
		return
	}
	s.setSessionCookie(w, r, sess.Token)
	if next == "" {
		next = "/"
	}
	http.Redirect(w, r, next, http.StatusFound)
}

func (s *Server) setSessionCookie(w http.ResponseWriter, r *http.Request, token string) {
	http.SetCookie(w, &http.Cookie{
		Name: "spaces_session", Value: token, Path: "/",
		HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: s.secureCookies(r),
		MaxAge: int(s.App.Cfg.SessionTTL.Seconds()),
	})
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie("spaces_session"); err == nil {
		_ = s.App.EndSession(c.Value)
	}
	http.SetCookie(w, &http.Cookie{Name: "spaces_session", Value: "", Path: "/", MaxAge: -1})
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) authMe(w http.ResponseWriter, r *http.Request) {
	p, err := s.Authenticate(r)
	if err != nil {
		writeErr(w, core.ErrForbidden)
		return
	}
	csrf := ""
	if c, err := r.Cookie("spaces_session"); err == nil {
		csrf, _ = s.App.SessionCSRF(c.Value)
	}
	writeJSON(w, http.StatusOK, map[string]any{"principal": p, "csrf_token": csrf, "oidc_enabled": s.App.OIDCEnabled()})
}

func (s *Server) oauthRegister(w http.ResponseWriter, r *http.Request) {
	p, err := s.Authenticate(r)
	if err != nil || !p.Has("admin") {
		writeErr(w, core.ErrForbidden)
		return
	}
	var in struct {
		Name         string   `json:"client_name"`
		RedirectURIs []string `json:"redirect_uris"`
		Scopes       []string `json:"scope"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	for _, sc := range in.Scopes {
		if !p.Has(sc) {
			writeErr(w, core.ErrForbidden)
			return
		}
	}
	client, err := s.App.RegisterOAuthClient(in.Name, in.RedirectURIs, in.Scopes)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"client_id": client.ClientID, "client_name": client.Name,
		"redirect_uris": client.RedirectURIs, "scope": strings.Join(client.AllowedScopes, " "),
		"token_endpoint_auth_method": "none", "grant_types": []string{"authorization_code"},
		"response_types": []string{"code"},
	})
}

func (s *Server) oauthAuthorizeGet(w http.ResponseWriter, r *http.Request) {
	p, err := s.Authenticate(r)
	if err != nil {
		http.Redirect(w, r, "/auth/oidc/redirect", http.StatusFound)
		return
	}
	clientID := r.URL.Query().Get("client_id")
	redirectURI := r.URL.Query().Get("redirect_uri")
	challenge := r.URL.Query().Get("code_challenge")
	scopes := strings.Fields(r.URL.Query().Get("scope"))
	c, err := s.App.GetOAuthClient(clientID)
	if err != nil || !contains(c.RedirectURIs, redirectURI) || challenge == "" {
		http.Error(w, "invalid oauth request", http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	fmt.Fprintf(w, `<!doctype html><html lang="de"><meta charset="utf-8"><title>Spaces — Freigabe</title>
<body style="font:16px system-ui;max-width:34rem;margin:4rem auto;padding:0 1rem">
<h1>Spaces: Zugriff freigeben</h1><p>Anwendung: <strong>%s</strong></p><p>Berechtigungen: %s</p>
<form method="post" action="/oauth/authorize">
<input type="hidden" name="client_id" value="%s"><input type="hidden" name="redirect_uri" value="%s">
<input type="hidden" name="code_challenge" value="%s"><input type="hidden" name="scope" value="%s">
<input type="hidden" name="state" value="%s"><input type="hidden" name="csrf_token" value="%s">
<button type="submit" style="padding:.6rem 1.2rem">Erlauben</button>
</form></body></html>`, html.EscapeString(c.Name), html.EscapeString(strings.Join(scopes, ", ")),
		html.EscapeString(clientID), html.EscapeString(redirectURI), html.EscapeString(challenge), html.EscapeString(strings.Join(scopes, " ")),
		html.EscapeString(r.URL.Query().Get("state")), html.EscapeString(s.csrfFromRequest(r)))
	_ = p
}

func (s *Server) oauthAuthorizePost(w http.ResponseWriter, r *http.Request) {
	p, err := s.Authenticate(r)
	if err != nil {
		writeErr(w, core.ErrForbidden)
		return
	}
	if err := s.requireCSRF(r, p, true); err != nil {
		writeErr(w, core.ErrForbidden)
		return
	}
	if err := r.ParseForm(); err != nil {
		writeErr(w, core.ErrInvalid)
		return
	}
	code, err := s.App.StartOAuthCode(p, r.FormValue("client_id"), r.FormValue("redirect_uri"),
		r.FormValue("code_challenge"), strings.Fields(r.FormValue("scope")))
	if err != nil {
		writeErr(w, err)
		return
	}
	u, _ := url.Parse(r.FormValue("redirect_uri"))
	q := u.Query()
	q.Set("code", code)
	q.Set("state", r.FormValue("state"))
	u.RawQuery = q.Encode()
	http.Redirect(w, r, u.String(), http.StatusFound)
}

func (s *Server) csrfFromRequest(r *http.Request) string {
	if c, err := r.Cookie("spaces_session"); err == nil {
		v, _ := s.App.SessionCSRF(c.Value)
		return v
	}
	return ""
}

func (s *Server) oauthToken(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		writeErr(w, core.ErrInvalid)
		return
	}
	if r.FormValue("grant_type") != "authorization_code" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unsupported_grant_type"})
		return
	}
	tok, scopes, err := s.App.ExchangeOAuthCode(r.FormValue("code"), r.FormValue("client_id"),
		r.FormValue("redirect_uri"), r.FormValue("code_verifier"))
	if err != nil {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "invalid_grant"})
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{
		"access_token": tok, "token_type": "Bearer", "expires_in": 3600,
		"scope": strings.Join(scopes, " "),
	})
}

// authSetup redeems a one-time, short-lived setup token for a scoped MCP key.
func (s *Server) authSetup(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Token  string   `json:"token"`
		Name   string   `json:"name"`
		Scopes []string `json:"scopes"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	if in.Name == "" {
		in.Name = "mcp-client"
	}
	key, err := s.App.RedeemSetupToken(in.Token, in.Name, in.Scopes)
	if err != nil {
		writeErr(w, err)
		return
	}
	key.URL = s.mcpURL(r, key.Key)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusCreated, key)
}

// One-time MCP setup link: issues a revocable, single-use setup token for enrollment.
func (s *Server) createSetupLink(p core.Principal) (string, error) {
	return s.App.CreateSetupToken(p)
}

var _ = json.Marshal
