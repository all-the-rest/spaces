package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/all-the-rest/spaces/internal/config"
	"github.com/all-the-rest/spaces/internal/core"
)

const (
	sseHeartbeat = 15 * time.Second
	sseMaxStream = 30 * time.Minute
)

type liveGrantExpiryContextKey struct{}

func liveStreamDeadline(now, livePreviewExpiry, grantExpiry time.Time) time.Time {
	deadline := now.Add(sseMaxStream)
	if !livePreviewExpiry.IsZero() && livePreviewExpiry.Before(deadline) {
		deadline = livePreviewExpiry
	}
	if !grantExpiry.IsZero() && grantExpiry.Before(deadline) {
		deadline = grantExpiry
	}
	return deadline
}

// liveHandler dispatches live-preview and reload-helper endpoints before generic
// delivery, only on the origin that owns them. It reports whether it handled r.
func (s *Server) liveHandler(w http.ResponseWriter, r *http.Request, ws config.WorkspaceConfig, kind string) bool {
	switch {
	case kind == "share" && strings.HasPrefix(r.URL.Path, "/live/"):
		parts := strings.SplitN(strings.TrimPrefix(r.URL.Path, "/live/"), "/", 2)
		token := parts[0]
		if len(token) == 64 {
			lp, err := s.App.ResolveLivePreview(token)
			if err != nil {
				http.NotFound(w, r)
				return true
			}
			if ws.ID != s.App.LivePreviewWorkspaceID(lp) {
				http.NotFound(w, r)
				return true
			}
			cookie, cookieErr := r.Cookie("spaces_live_" + token[:16])
			var grantExpiry time.Time
			var grantErr error
			if cookieErr != nil {
				grantErr = cookieErr
			} else {
				grantExpiry, grantErr = s.App.ValidateLiveAccessGrant(cookie.Value, token)
			}
			if grantErr != nil {
				if len(s.App.Cfg.AdminHosts) == 0 || s.App.Cfg.AdminHosts[0] == "" {
					http.NotFound(w, r)
					return true
				}
				scheme := "https"
				if s.App.Cfg.Dev {
					scheme = "http"
				}
				http.Redirect(w, r, scheme+"://"+s.App.Cfg.AdminHosts[0]+"/auth/live-handoff?token="+url.QueryEscape(token), http.StatusFound)
				return true
			}
			r = r.WithContext(context.WithValue(r.Context(), liveGrantExpiryContextKey{}, grantExpiry))
		}
		s.livePreviewHandler(w, r)
		return true
	case kind == "publish" && strings.HasPrefix(r.URL.Path, "/__spaces/"):
		s.spacesReloadHandler(w, r, ws)
		return true
	}
	return false
}

func (s *Server) liveAuthExchange(w http.ResponseWriter, r *http.Request, ws config.WorkspaceConfig) {
	token := strings.Trim(strings.TrimPrefix(r.URL.Path, "/live-auth/"), "/")
	if strings.Contains(token, "/") {
		http.NotFound(w, r)
		return
	}
	grant := r.URL.Query().Get("h")
	sessionToken, _, err := s.App.ConsumeLiveAccessGrant(grant, token, ws.ID)
	if err != nil {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: "spaces_live_" + token[:16], Value: sessionToken, Path: "/live/" + token + "/",
		HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: s.secureCookies(r), MaxAge: 86400,
	})
	http.Redirect(w, r, "/live/"+token+"/", http.StatusSeeOther)
}

func (s *Server) liveHandoff(w http.ResponseWriter, r *http.Request) {
	token := r.URL.Query().Get("token")
	p, err := s.Authenticate(r)
	if err != nil {
		next := "/auth/live-handoff?token=" + token
		http.Redirect(w, r, "/auth/oidc/redirect?next="+url.QueryEscape(next), http.StatusFound)
		return
	}
	if len(token) != 64 {
		http.NotFound(w, r)
		return
	}
	grant, lp, err := s.App.MintLiveAccessGrant(p, token)
	if err != nil {
		writeErr(w, err)
		return
	}
	shareHost := s.App.ShareHostForLivePreview(lp)
	if shareHost == "" {
		http.Error(w, "share host unavailable", http.StatusInternalServerError)
		return
	}
	scheme := "https"
	if s.App.Cfg.Dev {
		scheme = "http"
	}
	http.Redirect(w, r, scheme+"://"+shareHost+"/live-auth/"+token+"?h="+url.QueryEscape(grant), http.StatusFound)
}

func (s *Server) livePreviewHandler(w http.ResponseWriter, r *http.Request) {
	parts := strings.SplitN(strings.TrimPrefix(r.URL.Path, "/live/"), "/", 2)
	token := parts[0]
	rest := ""
	if len(parts) > 1 {
		rest = parts[1]
	}
	if token == "" {
		http.NotFound(w, r)
		return
	}
	switch {
	case rest == "" || rest == "/":
		s.livePreviewViewer(w, r, token)
	case rest == "events":
		s.livePreviewEvents(w, r, token)
	case rest == "content" || strings.HasPrefix(rest, "content/"):
		sub := strings.TrimPrefix(strings.TrimPrefix(rest, "content"), "/")
		s.livePreviewContent(w, r, token, sub)
	default:
		http.NotFound(w, r)
	}
}

// livePreviewViewer serves a Spaces-controlled trusted HTML viewer (no user content).
func (s *Server) livePreviewViewer(w http.ResponseWriter, r *http.Request, token string) {
	lp, err := s.App.ResolveLivePreview(token)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	_, pr, _, err := s.App.LivePreviewManifest(lp)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	t := html.EscapeString(token)
	name := html.EscapeString(pr.Title)
	if name == "" {
		name = html.EscapeString(pr.Slug)
	}
	// Only interactive/confidential projects run scripts in preview; static
	// and empty/unknown profiles fail closed, like on publish.
	sandbox := "allow-same-origin"
	if pr.SecurityProfile == "interactive" || pr.SecurityProfile == "confidential" {
		sandbox = "allow-same-origin allow-scripts"
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("X-Robots-Tag", "noindex, nofollow, noarchive")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; frame-src 'self'; connect-src 'self'; base-uri 'none'; frame-ancestors 'none'")
	fmt.Fprintf(w, `<!doctype html><html lang="de"><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>Spaces — Live-Vorschau · %s</title>
<style>body{margin:0;font:14px system-ui,sans-serif;background:#18181b;color:#fafafa}header{display:flex;align-items:center;justify-content:space-between;gap:1rem;padding:.5rem .85rem;background:#111114;border-bottom:1px solid #3f3f46}#status{font-weight:600}#status.expired{color:#fca5a5}iframe{display:block;width:100vw;height:calc(100vh - 2.75rem);border:0;background:#fff}</style>
</head><body data-token="%s" data-revision="%d">
<header><span id="status">Live · Revision %d</span><span class="muted">%s</span></header>
<iframe id="p" src="/live/%s/content/" sandbox="%s" title="Live-Vorschau"></iframe>
<script>
(function(){
  var token=document.body.dataset.token, frame=document.getElementById('p'), status=document.getElementById('status'), last=Number(document.body.dataset.revision);
  var es=new EventSource('/live/'+token+'/events');
  es.addEventListener('rev',function(ev){
    try{var d=JSON.parse(ev.data);var rev=Number(d.revision);
      if(isFinite(rev)&&rev!==last){last=rev;frame.src='/live/'+token+'/content/?rev='+rev;status.textContent='Live · Revision '+rev;status.classList.remove('expired');}
    }catch(e){}
  });
  es.onerror=function(){es.close();status.textContent='Vorschau abgelaufen';status.classList.add('expired');};
})();
</script></body></html>`, name, t, pr.CurrentRevision, pr.CurrentRevision, name, t, sandbox)
}

// livePreviewContent resolves the current working manifest for every request.
func (s *Server) livePreviewContent(w http.ResponseWriter, r *http.Request, token, sub string) {
	lp, err := s.App.ResolveLivePreview(token)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	manifest, pr, _, err := s.App.LivePreviewManifest(lp)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if sub == "" || strings.HasSuffix(sub, "/") {
		sub += "index.html"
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
	// Controlled framing exception: only the same-origin trusted viewer may
	// frame this content. Scripts follow the project profile like on
	// publish/share; the CSP sandbox keeps its restrictions even if framed
	// same-origin code strips the iframe sandbox attribute and reloads.
	// Fail closed like publish: only interactive/confidential run scripts;
	// static and empty/unknown profiles stay script-less.
	csp := "default-src 'self'; script-src 'none'; sandbox; object-src 'none'; base-uri 'none'; frame-ancestors 'self'; form-action 'none'"
	switch pr.SecurityProfile {
	case "confidential":
		csp = "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; sandbox allow-scripts allow-same-origin; object-src 'none'; base-uri 'none'; frame-ancestors 'self'; form-action 'none'"
	case "interactive":
		csp = "default-src 'self'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; sandbox allow-scripts allow-same-origin; object-src 'none'; base-uri 'none'; frame-ancestors 'self'; form-action 'none'"
	}
	w.Header().Del("X-Frame-Options")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Robots-Tag", "noindex, nofollow, noarchive")
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Content-Security-Policy", csp)
	serveStream(w, r, f, entry, "private, no-store")
}

// livePreviewEvents streams only the current working revision over SSE.
// Token validity and classification are re-checked on every notification so
// revocation terminates an already-open stream immediately.
func (s *Server) livePreviewEvents(w http.ResponseWriter, r *http.Request, token string) {
	lp, err := s.App.ResolveLivePreview(token)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	ch, cancel, err := s.App.SubscribeProjectErr(lp.ProjectID)
	if err != nil {
		http.Error(w, "too many subscribers", http.StatusTooManyRequests)
		return
	}
	defer cancel()
	grantExpiry, _ := r.Context().Value(liveGrantExpiryContextKey{}).(time.Time)
	ctx, cancelDeadline := context.WithDeadline(r.Context(),
		liveStreamDeadline(time.Now(), core.ParseTime(lp.ExpiresAt), grantExpiry))
	defer cancelDeadline()
	_, _, rev, err := s.App.LivePreviewManifest(lp)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	setSSEHeaders(w)
	if writeSSE(w, "rev", map[string]any{"revision": rev}) != nil {
		return
	}
	flushSSE(w)
	ticker := time.NewTicker(sseHeartbeat)
	defer ticker.Stop()
	ended := func() {
		if writeSSE(w, "ended", map[string]string{"reason": "unavailable"}) == nil {
			flushSSE(w)
		}
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			// No DB polling on heartbeat; expiry is enforced by the context deadline.
			if writeKeepalive(w) != nil {
				return
			}
			flushSSE(w)
		case _, ok := <-ch:
			if !ok {
				return
			}
			if _, err := s.App.ResolveLivePreview(token); err != nil {
				ended()
				return
			}
			if err := s.App.ExternalAllowed(lp.ProjectID, true); err != nil && core.IsClassified(err) {
				ended()
				return
			}
			next, err := s.App.Revision(lp.ProjectID)
			if err != nil {
				ended()
				return
			}
			if next != rev {
				rev = next
				if writeSSE(w, "rev", map[string]any{"revision": rev}) != nil {
					return
				}
				flushSSE(w)
			}
		}
	}
}

func (s *Server) spacesReloadHandler(w http.ResponseWriter, r *http.Request, ws config.WorkspaceConfig) {
	path := strings.TrimPrefix(r.URL.Path, "/__spaces/")
	switch {
	case path == "reload.js":
		w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
		w.Header().Set("Cache-Control", "public, max-age=300")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		fmt.Fprint(w, reloadScript)
	case strings.HasPrefix(path, "version/"):
		slug := strings.TrimPrefix(path, "version/")
		if slug == "" || strings.Contains(slug, "/") {
			http.NotFound(w, r)
			return
		}
		dep, err := s.App.ActiveDeployment(ws.ID, slug)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		if err := s.App.ExternalAllowed(dep.ProjectID, true); err != nil && core.IsClassified(err) {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("ETag", `"`+dep.ID+`"`)
		_ = json.NewEncoder(w).Encode(map[string]string{"deployment_id": dep.ID})
	case strings.HasPrefix(path, "events/"):
		slug := strings.TrimPrefix(path, "events/")
		if slug == "" || strings.Contains(slug, "/") {
			http.NotFound(w, r)
			return
		}
		s.deploymentEvents(w, r, ws.ID, slug)
	default:
		http.NotFound(w, r)
	}
}

// deploymentEvents streams only the active deployment ID over SSE.
func (s *Server) deploymentEvents(w http.ResponseWriter, r *http.Request, workspaceID, slug string) {
	// Subscribe before reading initial state to avoid a TOCTOU gap.
	ch, cancel, err := s.App.SubscribeDeploymentErr(workspaceID, slug)
	if err != nil {
		http.Error(w, "too many subscribers", http.StatusTooManyRequests)
		return
	}
	defer cancel()
	ctx, expire := context.WithTimeout(r.Context(), sseMaxStream)
	defer expire()
	dep, err := s.App.ActiveDeployment(workspaceID, slug)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if err := s.App.ExternalAllowed(dep.ProjectID, true); err != nil && core.IsClassified(err) {
		http.NotFound(w, r)
		return
	}
	setSSEHeaders(w)
	lastSent := dep.ID
	if writeSSE(w, "deployment", map[string]string{"deployment_id": lastSent}) != nil {
		return
	}
	flushSSE(w)
	ticker := time.NewTicker(sseHeartbeat)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if writeKeepalive(w) != nil {
				return
			}
			flushSSE(w)
		case _, ok := <-ch:
			if !ok {
				return
			}
			nextDep, err := s.App.ActiveDeployment(workspaceID, slug)
			if err != nil {
				// Deactivated: emit empty ID once and release the broker slot.
				if lastSent != "" {
					if writeSSE(w, "deployment", map[string]string{"deployment_id": ""}) == nil {
						flushSSE(w)
					}
				}
				return
			}
			if err := s.App.ExternalAllowed(nextDep.ProjectID, true); err != nil && core.IsClassified(err) {
				if writeSSE(w, "ended", map[string]string{"reason": "unavailable"}) == nil {
					flushSSE(w)
				}
				return
			}
			if nextDep.ID != lastSent {
				lastSent = nextDep.ID
				if writeSSE(w, "deployment", map[string]string{"deployment_id": lastSent}) != nil {
					return
				}
				flushSSE(w)
			}
		}
	}
}

func setSSEHeaders(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	w.Header().Set("X-Content-Type-Options", "nosniff")
}

func writeSSE(w http.ResponseWriter, event string, data any) error {
	b, _ := json.Marshal(data)
	_, err := io.WriteString(w, "event: "+event+"\ndata: "+string(b)+"\n\n")
	return err
}

func writeKeepalive(w http.ResponseWriter) error {
	_, err := io.WriteString(w, ": keepalive\n\n")
	return err
}

func flushSSE(w http.ResponseWriter) {
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
}

// reloadScript is trusted, static Spaces code served on publish origins only.
const reloadScript = `(function(){
  var script=document.currentScript;
  var mode=(script&&script.dataset&&script.dataset.spacesReload)||'prompt';
  var slug=(window.location.pathname.split('/')[1]||'');
  if(!slug)return;
  var initial=null;
  function targetUrl(id){var u=new URL(window.location.href);u.searchParams.set('_spaces_v',id);return u.href;}
  function banner(id){
    if(document.getElementById('spaces-reload-banner'))return;
    var box=document.createElement('div');box.id='spaces-reload-banner';
    box.setAttribute('role','status');box.setAttribute('aria-live','polite');
    box.style.cssText='position:fixed;bottom:1rem;right:1rem;z-index:2147483647;background:#111;color:#fff;padding:.75rem 1rem;border-radius:.5rem;font:14px system-ui,sans-serif;box-shadow:0 2px 12px rgba(0,0,0,.3);display:flex;gap:.75rem;align-items:center';
    var text=document.createElement('span');text.textContent='Neue Version verfügbar';
    var btn=document.createElement('button');btn.type='button';btn.textContent='Neu laden';
    btn.style.cssText='background:#fff;color:#111;border:0;border-radius:.25rem;padding:.35rem .7rem;font:inherit;cursor:pointer';
    btn.addEventListener('click',function(){window.location.href=targetUrl(id);});
    box.appendChild(text);box.appendChild(btn);document.body.appendChild(box);
  }
  var es=new EventSource('/__spaces/events/'+encodeURIComponent(slug));
  es.addEventListener('deployment',function(ev){
    var data;try{data=JSON.parse(ev.data);}catch(e){return;}
    var id=data&&typeof data.deployment_id==='string'?data.deployment_id:'';
    if(initial===null){initial=id;return;}
    if(id===initial)return;
    initial=id;
    if(!id)return;
    if(mode==='auto'){window.location.href=targetUrl(id);}else{banner(id);}
  });
})();
`
