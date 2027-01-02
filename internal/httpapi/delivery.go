package httpapi

import (
	"fmt"
	"html"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/all-the-rest/spaces/internal/config"
	"github.com/all-the-rest/spaces/internal/core"
)

func (s *Server) deliveryHandler(w http.ResponseWriter, r *http.Request, ws config.WorkspaceConfig, kind string) {
	parts := strings.SplitN(strings.Trim(r.URL.Path, "/"), "/", 2)
	key := parts[0]
	if key == "" {
		http.NotFound(w, r)
		return
	}
	sub := ""
	if len(parts) > 1 {
		sub = parts[1]
	}
	if sub == "" || strings.HasSuffix(sub, "/") {
		sub += "index.html"
	}
	var manifest core.Manifest
	var profile string
	var protected, allowIndexing bool
	cacheControl := "public, no-cache"

	if kind == "publish" {
		dep, err := s.App.ActiveDeployment(ws.ID, key)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		profile, err = s.App.PublicationProfile(dep.ProjectID, ws.ID)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		snap, err := core.GetSnapshotByID(s.App.DB, dep.SnapshotID)
		if err != nil || snap.ProjectID != dep.ProjectID {
			http.NotFound(w, r)
			return
		}
		manifest = snap.Manifest
		allowIndexing = dep.AllowIndexing && (profile == "static" || profile == "interactive")
	} else {
		sh, err := s.App.ResolveShare(key)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		if !s.shareAuthorized(w, r, sh, key) {
			return
		}
		manifest, _, err = s.App.ShareManifest(sh)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		profile = "confidential"
		protected = true
		cacheControl = "private, no-store"
		w.Header().Set("X-Robots-Tag", "noindex, nofollow, noarchive")
	}
	if profile == "confidential" {
		cacheControl = "private, no-store"
	}

	var frameAncestors []string
	if kind == "publish" {
		frameAncestors = ws.FrameAncestors
	}
	setSecurityHeaders(w, profile, frameAncestors)
	if protected {
		// Shares use the confidential profile CSP (same-origin scripts/styles,
		// like publish) but always stay uncacheable and unindexable. Framing
		// remains denied via frame-ancestors 'none' from setSecurityHeaders.
		w.Header().Set("Cache-Control", "private, no-store")
	} else {
		w.Header().Set("Cache-Control", cacheControl)
	}
	entry, ok := manifest.Find(sub)
	if !ok {
		http.NotFound(w, r)
		return
	}
	f, _, err := s.App.Blob.Open(entry.SHA256)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	if kind == "publish" {
		// A 304 cannot remove a cached X-Robots-Tag. Change validators
		// when indexing changes, even for identical file bytes.
		policy := "noindex"
		if allowIndexing {
			policy = "index"
			w = indexableFileWriter{w}
		}
		w.Header().Set("ETag", `"`+entry.SHA256+"-"+policy+`"`)
	}
	serveStream(w, r, f, entry, cacheControl)
}

// Keep the default noindex on stream errors (including invalid ranges).
type indexableFileWriter struct{ http.ResponseWriter }

func (w indexableFileWriter) WriteHeader(status int) {
	if status == http.StatusOK || status == http.StatusPartialContent || status == http.StatusNotModified {
		w.Header().Del("X-Robots-Tag")
	}
	w.ResponseWriter.WriteHeader(status)
}

func (s *Server) shareAuthorized(w http.ResponseWriter, r *http.Request, sh core.Share, token string) bool {
	if sh.PasswordHash == "" {
		return true
	}
	c, err := r.Cookie("spaces_share_" + token[:16])
	want := core.HashToken(token + ":" + sh.PasswordHash)
	if err == nil && core.ConstantTimeEqual(c.Value, want) {
		return true
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusUnauthorized)
	fmt.Fprintf(w, `<!doctype html><html lang="de"><meta charset="utf-8"><title>Spaces — Passwort</title>
<body style="font:16px system-ui;max-width:26rem;margin:4rem auto;padding:0 1rem">
<h1>Geschützte Freigabe</h1><form method="post" action="/share-auth/%s">
<label>Passwort <input type="password" name="password" required autofocus style="padding:.4rem"></label>
<button type="submit" style="padding:.4rem 1rem">Öffnen</button></form></body></html>`, html.EscapeString(token))
	return false
}

// ShareAuthPost validates a share password and sets a scoped HttpOnly cookie.
func (s *Server) ShareAuthPost(w http.ResponseWriter, r *http.Request) {
	token := r.PathValue("token")
	if token == "" {
		token = strings.Trim(strings.TrimPrefix(r.URL.Path, "/share-auth/"), "/")
	}
	sh, err := s.App.ResolveShare(token)
	if err != nil || !s.App.ValidateSharePassword(sh, r.FormValue("password")) {
		http.Error(w, "invalid password", http.StatusUnauthorized)
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: "spaces_share_" + token[:16], Value: core.HashToken(token + ":" + sh.PasswordHash),
		Path: "/" + token + "/", HttpOnly: true, SameSite: http.SameSiteLaxMode,
		Secure: s.secureCookies(r), MaxAge: 3600,
	})
	http.Redirect(w, r, "/"+token+"/", http.StatusSeeOther)
}

func (s *Server) secureCookies(r *http.Request) bool {
	return r.TLS != nil || !s.App.Cfg.Dev
}

// serveStream implements ETag, conditional requests, Range and streaming delivery.
func serveStream(w http.ResponseWriter, r *http.Request, f io.ReadSeeker, e core.FileEntry, cacheControl string) {
	etag := w.Header().Get("ETag")
	if etag == "" {
		etag = `"` + e.SHA256 + `"`
		w.Header().Set("ETag", etag)
	}
	w.Header().Set("Accept-Ranges", "bytes")
	w.Header().Set("Cache-Control", cacheControl)
	if e.MIME != "" {
		w.Header().Set("Content-Type", e.MIME)
	} else {
		w.Header().Set("Content-Type", "application/octet-stream")
	}
	if r.Header.Get("If-None-Match") == etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	start, end := int64(0), e.Size-1
	partial := false
	rng := r.Header.Get("Range")
	if ifRange := r.Header.Get("If-Range"); ifRange != "" && ifRange != etag {
		rng = "" // resource changed: serve full representation
	}
	if strings.HasPrefix(rng, "bytes=") {
		spec := strings.TrimPrefix(rng, "bytes=")
		parts := strings.SplitN(spec, ",", 2)
		spec = parts[0]
		var err error
		if strings.HasPrefix(spec, "-") {
			suffix, parseErr := strconv.ParseInt(spec[1:], 10, 64)
			if parseErr != nil || suffix <= 0 || e.Size == 0 {
				w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", e.Size))
				w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
				return
			}
			start = e.Size - suffix
			if start < 0 {
				start = 0
			}
		} else {
			p := strings.SplitN(spec, "-", 2)
			start, err = strconv.ParseInt(p[0], 10, 64)
			if err != nil || start < 0 || start >= e.Size {
				w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", e.Size))
				w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
				return
			}
			if len(p) > 1 && p[1] != "" {
				end, err = strconv.ParseInt(p[1], 10, 64)
				if err != nil || end < start {
					end = e.Size - 1
				}
			}
		}
		if end >= e.Size {
			end = e.Size - 1
		}
		if start > end {
			w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", e.Size))
			w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
			return
		}
		partial = true
	}
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		http.Error(w, "seek failed", http.StatusInternalServerError)
		return
	}
	if partial {
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, e.Size))
		w.Header().Set("Content-Length", strconv.FormatInt(end-start+1, 10))
		w.WriteHeader(http.StatusPartialContent)
		_, _ = io.Copy(w, io.LimitReader(f, end-start+1))
		return
	}
	w.Header().Set("Content-Length", strconv.FormatInt(e.Size, 10))
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, f)
}
