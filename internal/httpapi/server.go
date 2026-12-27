package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"

	"github.com/all-the-rest/spaces/internal/core"
)

type Server struct {
	App *core.App
	MCP http.Handler
	UI  http.Handler
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Write([]byte("ok\n"))
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		if err := s.App.DB.PingContext(r.Context()); err != nil {
			http.Error(w, "db unavailable", http.StatusServiceUnavailable)
			return
		}
		w.Write([]byte("ready\n"))
	})
	mux.HandleFunc("GET /.well-known/oauth-authorization-server", s.oauthMetadata)
	mux.HandleFunc("GET /.well-known/oauth-protected-resource", s.protectedResourceMetadata)
	mux.HandleFunc("GET /auth/oidc/redirect", s.oidcRedirect)
	mux.HandleFunc("GET /auth/oidc/callback", s.oidcCallback)
	mux.HandleFunc("GET /auth/live-handoff", s.liveHandoff)
	mux.HandleFunc("POST /auth/logout", s.logout)
	mux.HandleFunc("GET /auth/me", s.authMe)
	mux.HandleFunc("POST /auth/setup", s.authSetup)
	mux.HandleFunc("GET /oauth/authorize", s.oauthAuthorizeGet)
	mux.HandleFunc("POST /oauth/authorize", s.oauthAuthorizePost)
	mux.HandleFunc("POST /oauth/token", s.oauthToken)
	mux.HandleFunc("POST /oauth/register", s.oauthRegister)
	mux.HandleFunc("POST /share-auth/{token}", s.ShareAuthPost)
	mux.Handle("/mcp", s.MCP)
	mux.Handle("/mcp/{secret}", s.MCP)
	mux.Handle("/mcp/{secret}/{$}", s.MCP)
	mux.Handle("/api/v1/", http.StripPrefix("/api/v1", s.restHandler()))
	mux.HandleFunc("/", s.rootHandler)

	return s.hostRouter(mux)
}

// hostRouter separates management origins from published/share origins.
func (s *Server) hostRouter(admin http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Only successful, explicitly opted-in published files may override this.
		w.Header().Set("X-Robots-Tag", "noindex, nofollow, noarchive")
		setSecurityHeaders(w, "admin", nil)
		host := r.Host
		if s.App.Cfg.IsAdminHost(host) {
			admin.ServeHTTP(w, r)
			return
		}
		if ws, kind := s.App.Cfg.WorkspaceByHost(host); kind != "" {
			if kind == "share" && strings.HasPrefix(r.URL.Path, "/share-auth/") {
				s.ShareAuthPost(w, r)
				return
			}
			if kind == "share" && strings.HasPrefix(r.URL.Path, "/live-auth/") {
				s.liveAuthExchange(w, r, ws)
				return
			}
			if s.liveHandler(w, r, ws, kind) {
				return
			}
			s.deliveryHandler(w, r, ws, kind)
			return
		}
		http.Error(w, "unknown host", http.StatusNotFound)
	})
}

func setSecurityHeaders(w http.ResponseWriter, profile string, frameAncestors []string) {
	h := w.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	if len(frameAncestors) == 0 {
		h.Set("X-Frame-Options", "DENY")
	} else {
		// Values are validated exact origins; only the publish allowlist omits X-Frame-Options.
		h.Del("X-Frame-Options")
	}
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
	frameDirective := "'none'"
	if len(frameAncestors) > 0 {
		frameDirective = strings.Join(frameAncestors, " ")
	}
	switch profile {
	case "static":
		h.Set("Content-Security-Policy", "default-src 'self'; script-src 'none'; object-src 'none'; base-uri 'none'; frame-ancestors "+frameDirective)
	case "interactive":
		h.Set("Content-Security-Policy", "default-src 'self'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; object-src 'none'; base-uri 'none'; frame-ancestors "+frameDirective)
	case "confidential":
		h.Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; connect-src 'self'; form-action 'self'; object-src 'none'; base-uri 'none'; frame-ancestors "+frameDirective)
		h.Set("X-Robots-Tag", "noindex, nofollow, noarchive")
		h.Set("Cache-Control", "private, no-store")
	case "admin":
		h.Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; connect-src 'self'; object-src 'none'; base-uri 'none'; frame-ancestors "+frameDirective)
		h.Set("Cache-Control", "no-store")
	default: // unknown profile: most restrictive
		h.Set("Content-Security-Policy", "default-src 'none'; script-src 'none'; object-src 'none'; base-uri 'none'; frame-ancestors "+frameDirective)
		h.Set("X-Robots-Tag", "noindex, nofollow, noarchive")
		h.Set("Cache-Control", "private, no-store")
	}
}

func (s *Server) rootHandler(w http.ResponseWriter, r *http.Request) {
	if s.UI != nil && (r.URL.Path == "/" || !strings.HasPrefix(r.URL.Path, "/api/") && !strings.HasPrefix(r.URL.Path, "/auth/") && !strings.HasPrefix(r.URL.Path, "/oauth/")) {
		s.UI.ServeHTTP(w, r)
		return
	}
	http.NotFound(w, r)
}

// Authenticate resolves a request to a Principal from Bearer key or browser session.
func (s *Server) Authenticate(r *http.Request) (core.Principal, error) {
	auth := r.Header.Get("Authorization")
	if strings.HasPrefix(auth, "Bearer ") {
		return s.App.AuthenticateAPIKey(strings.TrimPrefix(auth, "Bearer "))
	}
	if c, err := r.Cookie("spaces_session"); err == nil {
		return s.App.AuthenticateSession(c.Value)
	}
	return core.Principal{}, core.ErrForbidden
}

// AuthenticateMCP resolves MCP credentials from the random URL secret
// (/mcp/<secret>), a Bearer API key, or a browser session. A path secret is
// authoritative: a wrong URL secret never falls back to another credential.
func (s *Server) AuthenticateMCP(r *http.Request) (core.Principal, error) {
	if secret := r.PathValue("secret"); secret != "" {
		return s.App.AuthenticateAPIKey(secret)
	}
	return s.Authenticate(r)
}

func (s *Server) requireCSRF(r *http.Request, p core.Principal, allowNullOrigin bool) error {
	if p.Source == "mcp_key" || p.Source == "oauth" {
		return nil
	}
	c, err := r.Cookie("spaces_session")
	if err != nil {
		return core.ErrForbidden
	}
	want, err := s.App.SessionCSRF(c.Value)
	got := r.Header.Get("X-CSRF-Token")
	if got == "" && strings.HasPrefix(r.Header.Get("Content-Type"), "application/x-www-form-urlencoded") {
		_ = r.ParseForm()
		got = r.FormValue("csrf_token")
	}
	if err != nil || !core.ConstantTimeEqual(got, want) {
		return core.ErrForbidden
	}
	origin := r.Header.Get("Origin")
	if origin != "" {
		// Behind Caddy TLS termination r.TLS is nil; production always uses https.
		expected := "https://" + r.Host
		if s.App.Cfg.Dev && r.TLS == nil {
			expected = "http://" + r.Host
		}
		// Only the OAuth consent form may arrive with an opaque "Origin: null"
		// (Referrer-Policy: no-referrer; confirmed with ChatGPT's login POST).
		// The allowance is scoped to that endpoint — every other mutating
		// route keeps strict origin equality (defense in depth).
		if origin != expected && !(allowNullOrigin && origin == "null") {
			return core.ErrForbidden
		}
	}
	return nil
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(core.NormalizeListEnvelope(v))
}

func writeErr(w http.ResponseWriter, err error) {
	status := http.StatusInternalServerError
	code := "internal_error"
	switch {
	case errors.Is(err, core.ErrForbidden):
		status, code = http.StatusForbidden, "forbidden"
	case errors.Is(err, core.ErrNotFound):
		status, code = http.StatusNotFound, "not_found"
	case errors.Is(err, core.ErrConflict):
		status, code = http.StatusConflict, "conflict"
	case errors.Is(err, core.ErrInvalid):
		status, code = http.StatusBadRequest, "invalid_input"
	case errors.Is(err, core.ErrClassified):
		status, code = http.StatusForbidden, "classification_blocked"
	case errors.Is(err, core.ErrTooLarge):
		status, code = http.StatusRequestEntityTooLarge, "too_large"
	case errors.Is(err, core.ErrRateLimited):
		status, code = http.StatusTooManyRequests, "rate_limited"
	}
	var pc *core.PatchConflict
	if errors.As(err, &pc) {
		status, code = http.StatusConflict, "patch_conflict"
		writeJSON(w, status, map[string]any{"error": map[string]any{"code": code, "message": err.Error(), "details": pc}})
		return
	}
	if status >= 500 {
		slog.Error("request failed", "err", err)
	}
	writeJSON(w, status, map[string]any{"error": map[string]any{"code": code, "message": err.Error()}})
}

func readJSON(r *http.Request, dst any) error {
	defer r.Body.Close()
	dec := json.NewDecoder(io.LimitReader(r.Body, 16<<20))
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("%w: %v", core.ErrInvalid, err)
	}
	return nil
}

type handlerFunc func(w http.ResponseWriter, r *http.Request, p core.Principal)

func (s *Server) authHandle(mutating bool, h handlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p, err := s.Authenticate(r)
		if err != nil {
			writeErr(w, core.ErrForbidden)
			return
		}
		if mutating {
			if err := s.requireCSRF(r, p, false); err != nil {
				writeErr(w, core.ErrForbidden)
				return
			}
		}
		h(w, r, p)
	}
}

var _ = context.Background
