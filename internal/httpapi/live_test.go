package httpapi

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/all-the-rest/spaces/internal/config"
	"github.com/all-the-rest/spaces/internal/core"
	"github.com/all-the-rest/spaces/internal/mcp"
)

func hostReq(t *testing.T, method, url, host, token string, body any) *http.Response {
	t.Helper()
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		r = strings.NewReader(string(b))
	}
	req, err := http.NewRequest(method, url, r)
	if err != nil {
		t.Fatal(err)
	}
	req.Host = host
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func hostReqNoRedirect(t *testing.T, method, target, host, token string, body any, cookie *http.Cookie) *http.Response {
	t.Helper()
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		r = strings.NewReader(string(b))
	}
	req, err := http.NewRequest(method, target, r)
	if err != nil {
		t.Fatal(err)
	}
	req.Host = host
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if cookie != nil {
		req.AddCookie(cookie)
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func liveAccessCookie(t *testing.T, baseURL, adminHost, shareHost, key, liveToken string) *http.Cookie {
	t.Helper()
	handoff := hostReqNoRedirect(t, "GET", baseURL+"/auth/live-handoff?token="+liveToken, adminHost, key, nil, nil)
	readBody(t, handoff)
	if handoff.StatusCode != http.StatusFound {
		t.Fatalf("live handoff: %d %v", handoff.StatusCode, handoff.Header)
	}
	location, err := url.Parse(handoff.Header.Get("Location"))
	if err != nil || location.Scheme != "http" || location.Host != shareHost || location.Path != "/live-auth/"+liveToken {
		t.Fatalf("unexpected live handoff location: %q (%v)", handoff.Header.Get("Location"), err)
	}
	handoffGrant := location.Query().Get("h")
	if handoffGrant == "" {
		t.Fatal("live handoff URL has no grant")
	}
	exchange := hostReqNoRedirect(t, "GET", baseURL+location.RequestURI(), shareHost, "", nil, nil)
	readBody(t, exchange)
	if exchange.StatusCode != http.StatusSeeOther {
		t.Fatalf("live grant exchange: %d %v", exchange.StatusCode, exchange.Header)
	}
	var liveCookie *http.Cookie
	for _, cookie := range exchange.Cookies() {
		if cookie.Name == "spaces_live_"+liveToken[:16] {
			if !cookie.HttpOnly || cookie.Secure || cookie.Path != "/live/"+liveToken+"/" || cookie.MaxAge != 86400 ||
				cookie.SameSite != http.SameSiteLaxMode {
				t.Fatalf("unexpected live access cookie attributes: %+v", cookie)
			}
			liveCookie = cookie
			break
		}
	}
	if liveCookie == nil {
		t.Fatalf("live access cookie missing: %v", exchange.Header)
	}
	if liveCookie.Value == handoffGrant {
		t.Fatal("live handoff grant was not rotated before setting the cookie")
	}
	replayed := hostReqNoRedirect(t, "GET", baseURL+location.RequestURI(), shareHost, "", nil, nil)
	readBody(t, replayed)
	if replayed.StatusCode != http.StatusForbidden {
		t.Fatalf("burned handoff URL replay status: %d", replayed.StatusCode)
	}
	return liveCookie
}

func readBody(t *testing.T, resp *http.Response) string {
	t.Helper()
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func openSSE(t *testing.T, url, host string, cookies ...*http.Cookie) (*http.Response, *bufio.Reader, context.CancelFunc) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	req.Host = host
	if len(cookies) > 0 && cookies[0] != nil {
		req.AddCookie(cookies[0])
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	if resp.StatusCode != 200 {
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		cancel()
		t.Fatalf("SSE status %d: %s", resp.StatusCode, b)
	}
	return resp, bufio.NewReader(resp.Body), cancel
}

func readSSEEvent(t *testing.T, rd *bufio.Reader) (string, string) {
	t.Helper()
	var event, data string
	for {
		line, err := rd.ReadString('\n')
		if err != nil {
			t.Fatalf("SSE read failed: %v", err)
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			if event != "" && data != "" {
				return event, data
			}
			continue
		}
		if strings.HasPrefix(line, "event: ") {
			event = strings.TrimPrefix(line, "event: ")
		} else if strings.HasPrefix(line, "data: ") {
			data = strings.TrimPrefix(line, "data: ")
		}
	}
}

func TestLiveStreamDeadline(t *testing.T) {
	now := time.Date(2026, time.December, 27, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		name        string
		liveExpiry  time.Time
		grantExpiry time.Time
		want        time.Time
	}{
		{
			name:        "grant earliest wins",
			liveExpiry:  now.Add(20 * time.Minute),
			grantExpiry: now.Add(5 * time.Minute),
			want:        now.Add(5 * time.Minute),
		},
		{
			name:        "live preview earliest wins",
			liveExpiry:  now.Add(5 * time.Minute),
			grantExpiry: now.Add(20 * time.Minute),
			want:        now.Add(5 * time.Minute),
		},
		{
			name:        "cap wins",
			liveExpiry:  now.Add(time.Hour),
			grantExpiry: now.Add(2 * time.Hour),
			want:        now.Add(sseMaxStream),
		},
		{
			name: "zero expiries ignored",
			want: now.Add(sseMaxStream),
		},
		{
			name:       "zero grant ignored",
			liveExpiry: now.Add(10 * time.Minute),
			want:       now.Add(10 * time.Minute),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := liveStreamDeadline(now, tc.liveExpiry, tc.grantExpiry)
			if !got.Equal(tc.want) {
				t.Fatalf("deadline=%s, want %s", got, tc.want)
			}
		})
	}
}

func TestOIDCReturnPathValidation(t *testing.T) {
	cases := []struct {
		path  string
		valid bool
	}{
		{path: "/", valid: true},
		{path: "/auth/live-handoff?token=abc", valid: true},
		{path: "relative/path", valid: false},
		{path: "https://evil.example/x", valid: false},
		{path: "//evil", valid: false},
		{path: `\evil`, valid: false},
		{path: `/auth\evil`, valid: false},
		{path: "/%5cevil", valid: false},
		{path: "/%2f%2fevil", valid: false},
	}
	for _, tc := range cases {
		t.Run(tc.path, func(t *testing.T) {
			if got := validOIDCReturnPath(tc.path); got != tc.valid {
				t.Fatalf("validOIDCReturnPath(%q)=%t, want %t", tc.path, got, tc.valid)
			}
		})
	}
}

func TestApplyOIDCNextCookie(t *testing.T) {
	_, app, _ := setupTestServer(t)
	server := &Server{App: app}
	for _, tc := range []struct {
		name       string
		next       string
		wantValue  string
		wantMaxAge int
	}{
		{name: "valid", next: "/auth/live-handoff?token=abc", wantValue: "/auth/live-handoff?token=abc", wantMaxAge: 600},
		{name: "absent", wantMaxAge: -1},
		{name: "hostile", next: "https://evil.example/x", wantMaxAge: -1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			req := httptest.NewRequest("GET", "http://spaces.all.the.rest/auth/oidc/redirect", nil)
			server.applyOIDCNextCookie(recorder, req, tc.next)
			cookies := recorder.Result().Cookies()
			if len(cookies) != 1 {
				t.Fatalf("got %d cookies, want 1", len(cookies))
			}
			cookie := cookies[0]
			if cookie.Name != "spaces_oidc_next" || cookie.Value != tc.wantValue ||
				cookie.Path != "/auth/oidc" || !cookie.HttpOnly || cookie.Secure ||
				cookie.SameSite != http.SameSiteLaxMode || cookie.MaxAge != tc.wantMaxAge {
				t.Fatalf("unexpected OIDC next cookie: %+v", cookie)
			}
		})
	}
}

func TestOIDCRedirectClearsNextCookieWhenOIDCUnavailable(t *testing.T) {
	ts, app, _ := setupTestServerWithConfig(t, func(cfg *config.Config) {
		cfg.OIDCIssuer = ""
	})
	adminHost := app.Cfg.AdminHosts[0]
	for _, next := range []string{"/auth/live-handoff?token=abc", ""} {
		t.Run(next, func(t *testing.T) {
			target := ts.URL + "/auth/oidc/redirect"
			if next != "" {
				target += "?next=" + url.QueryEscape(next)
			}
			resp := hostReqNoRedirect(t, "GET", target, adminHost, "", nil, nil)
			readBody(t, resp)
			var lastNextCookie *http.Cookie
			for _, cookie := range resp.Cookies() {
				if cookie.Name == "spaces_oidc_next" {
					lastNextCookie = cookie
				}
			}
			if lastNextCookie == nil || lastNextCookie.Value != "" || lastNextCookie.MaxAge >= 0 {
				t.Fatalf("OIDC error left an active next cookie: header=%v cookie=%+v", resp.Header, lastNextCookie)
			}
		})
	}
}

func TestLivePreviewDeliveryHeadersSSEAndPersistence(t *testing.T) {
	ts, app, key := setupTestServer(t)
	adminHost := "spaces.all-the.rest"
	shareHost := "share.all-the.rest"

	resp := hostReq(t, "POST", ts.URL+"/api/v1/projects", adminHost, key, map[string]any{
		"workspace_id": "all-the-rest", "slug": "live-site", "title": "Live Site", "classification": "GREEN",
	})
	body := readBody(t, resp)
	if resp.StatusCode != 201 {
		t.Fatalf("create project: %d %s", resp.StatusCode, body)
	}
	var pr core.Project
	_ = json.Unmarshal([]byte(body), &pr)

	resp = hostReq(t, "PUT", ts.URL+"/api/v1/projects/"+pr.ID+"/files", adminHost, key, map[string]any{
		"mode": "patch", "files": []any{
			map[string]any{"path": "index.html", "content": b64([]byte("<h1>One</h1>")), "mime": "text/html"},
			map[string]any{"path": "assets/style.css", "content": b64([]byte("body{}")), "mime": "text/css"},
		},
	})
	body = readBody(t, resp)
	if resp.StatusCode != 200 {
		t.Fatalf("write files: %d %s", resp.StatusCode, body)
	}

	resp = hostReq(t, "POST", ts.URL+"/api/v1/projects/"+pr.ID+"/live-preview", adminHost, key, nil)
	body = readBody(t, resp)
	if resp.StatusCode != 201 {
		t.Fatalf("create live preview: %d %s", resp.StatusCode, body)
	}
	var created struct {
		core.LivePreview
		URL string `json:"url"`
	}
	_ = json.Unmarshal([]byte(body), &created)
	if len(created.Token) != 64 || created.URL != "http://share.all-the.rest/live/"+created.Token+"/" || created.ExpiresAt != "" {
		t.Fatalf("bad live preview response: %s", body)
	}
	if strings.Contains(body, created.TokenHash) && created.TokenHash != "" {
		t.Fatalf("token hash leaked in REST response: %s", body)
	}
	tok := created.Token
	liveRequest := func(method, target string, cookie *http.Cookie) *http.Response {
		t.Helper()
		return hostReqNoRedirect(t, method, target, shareHost, "", nil, cookie)
	}

	// Requests without a grant bounce to admin; dead tokens fail closed.
	resp = liveRequest("GET", ts.URL+"/live/"+tok+"/", nil)
	readBody(t, resp)
	location := resp.Header.Get("Location")
	hasExpectedAdminHandoff := strings.Contains(location, "/auth/live-handoff?token=")
	hasLiveToken := strings.Contains(location, tok)
	if resp.StatusCode != http.StatusFound || !hasExpectedAdminHandoff || !hasLiveToken {
		t.Fatalf("viewer without cookie did not redirect to handoff: %d location=%q token=%q handoff=%t token=%t",
			resp.StatusCode, location, tok, hasExpectedAdminHandoff, hasLiveToken)
	}
	adminRedirect, err := url.Parse(location)
	if err != nil || len(app.Cfg.AdminHosts) == 0 || adminRedirect.Host != app.Cfg.AdminHosts[0] {
		t.Fatalf("handoff did not target first admin host: %q err=%v", location, err)
	}
	resp = liveRequest("GET", ts.URL+"/live/"+tok+"/content/", nil)
	readBody(t, resp)
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("content without cookie did not redirect: %d", resp.StatusCode)
	}
	resp = hostReqNoRedirect(t, "GET", ts.URL+"/auth/live-handoff?token="+tok, adminHost, "", nil, nil)
	readBody(t, resp)
	oidcRedirect, oidcErr := url.Parse(resp.Header.Get("Location"))
	if resp.StatusCode != http.StatusFound || oidcErr != nil || oidcRedirect.Path != "/auth/oidc/redirect" ||
		oidcRedirect.Query().Get("next") != "/auth/live-handoff?token="+tok {
		t.Fatalf("unauthenticated handoff: %d %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	if _, err := app.DB.Exec(`INSERT INTO users(id,subject,email,display_name,is_admin,created_at)
		VALUES('usr_guest','test:guest','guest@example.test','Guest',0,'2026-01-01T00:00:00.000000000Z')`); err != nil {
		t.Fatal(err)
	}
	guestKey, err := app.CreateAPIKey(core.Principal{UserID: "usr_admin", IsAdmin: true, Scopes: map[string]bool{"admin": true}},
		"usr_guest", "guest", []string{"projects:read"}, "")
	if err != nil {
		t.Fatal(err)
	}
	resp = hostReqNoRedirect(t, "GET", ts.URL+"/auth/live-handoff?token="+tok, adminHost, guestKey.Key, nil, nil)
	readBody(t, resp)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("handoff without project access: %d", resp.StatusCode)
	}
	resp = hostReqNoRedirect(t, "GET", ts.URL+"/auth/live-handoff?token="+strings.Repeat("0", 64), adminHost, key, nil, nil)
	readBody(t, resp)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("handoff for unknown live token: %d", resp.StatusCode)
	}
	resp = liveRequest("GET", ts.URL+"/live-auth/"+tok+"?h=wrong-grant", nil)
	readBody(t, resp)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("exchange with wrong grant: %d", resp.StatusCode)
	}
	liveCookie := liveAccessCookie(t, ts.URL, adminHost, shareHost, key, tok)
	resp = liveRequest("GET", ts.URL+"/live-auth/"+tok+"?h="+url.QueryEscape(liveCookie.Value), nil)
	readBody(t, resp)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("replayed live grant: %d", resp.StatusCode)
	}
	wrongShareHost := "share.reisinger.pictures"
	for _, path := range []string{"/live/" + tok + "/", "/live/" + tok + "/content/"} {
		resp = hostReqNoRedirect(t, "GET", ts.URL+path, wrongShareHost, "", nil, liveCookie)
		readBody(t, resp)
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("live request on wrong share workspace %q: %d", path, resp.StatusCode)
		}
	}
	wrongHostHandoff := hostReqNoRedirect(t, "GET", ts.URL+"/auth/live-handoff?token="+tok, adminHost, key, nil, nil)
	readBody(t, wrongHostHandoff)
	wrongHostLocation, err := url.Parse(wrongHostHandoff.Header.Get("Location"))
	if wrongHostHandoff.StatusCode != http.StatusFound || err != nil {
		t.Fatalf("mint cross-workspace test grant: %d %q", wrongHostHandoff.StatusCode, wrongHostHandoff.Header.Get("Location"))
	}
	wrongHostExchangeURL := ts.URL + wrongHostLocation.RequestURI()
	resp = hostReqNoRedirect(t, "GET", wrongHostExchangeURL, wrongShareHost, "", nil, nil)
	readBody(t, resp)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-workspace grant exchange: %d", resp.StatusCode)
	}
	resp = hostReqNoRedirect(t, "GET", wrongHostExchangeURL, shareHost, "", nil, nil)
	readBody(t, resp)
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("correct-workspace exchange after wrong-host attempt: %d", resp.StatusCode)
	}

	// Trusted viewer page headers and CSP.
	resp = liveRequest("GET", ts.URL+"/live/"+tok+"/", liveCookie)
	body = readBody(t, resp)
	if resp.StatusCode != 200 {
		t.Fatalf("viewer: %d %s", resp.StatusCode, body)
	}
	h := resp.Header
	if h.Get("X-Frame-Options") != "DENY" || h.Get("X-Content-Type-Options") != "nosniff" ||
		!strings.Contains(h.Get("X-Robots-Tag"), "noindex") || !strings.Contains(h.Get("Cache-Control"), "no-store") {
		t.Fatalf("viewer security headers: %v", h)
	}
	csp := h.Get("Content-Security-Policy")
	for _, part := range []string{"default-src 'none'", "script-src 'unsafe-inline'", "frame-src 'self'", "connect-src 'self'", "frame-ancestors 'none'"} {
		if !strings.Contains(csp, part) {
			t.Fatalf("viewer CSP missing %q: %s", part, csp)
		}
	}
	if !strings.Contains(body, `<iframe id="p" src="/live/`+tok+`/content/" sandbox="allow-same-origin allow-scripts"`) ||
		!strings.Contains(body, "EventSource('/live/'+token+'/events')") ||
		!strings.Contains(body, "Live · Revision") || !strings.Contains(body, "Vorschau abgelaufen") {
		t.Fatalf("viewer HTML unexpected: %s", body)
	}
	if strings.Contains(body, "allow-forms") || strings.Contains(body, "allow-top-navigation") {
		t.Fatalf("viewer sandbox must not allow forms/top-navigation: %s", body)
	}

	// Content headers, framing exception and current working manifest.
	resp = liveRequest("GET", ts.URL+"/live/"+tok+"/content/", liveCookie)
	body = readBody(t, resp)
	if resp.StatusCode != 200 || body != "<h1>One</h1>" {
		t.Fatalf("live content: %d %q", resp.StatusCode, body)
	}
	ch := resp.Header
	if ch.Get("X-Frame-Options") != "" || ch.Get("X-Content-Type-Options") != "nosniff" ||
		!strings.Contains(ch.Get("X-Robots-Tag"), "noindex") || !strings.Contains(ch.Get("Cache-Control"), "no-store") {
		t.Fatalf("content security headers: %v", ch)
	}
	ccsp := ch.Get("Content-Security-Policy")
	for _, part := range []string{"default-src 'self'", "script-src 'self'", "style-src 'self' 'unsafe-inline'", "img-src 'self' data:", "sandbox allow-scripts allow-same-origin", "frame-ancestors 'self'", "form-action 'none'"} {
		if !strings.Contains(ccsp, part) {
			t.Fatalf("content CSP missing %q: %s", part, ccsp)
		}
	}
	resp = liveRequest("GET", ts.URL+"/live/"+tok+"/content/assets/style.css", liveCookie)
	body = readBody(t, resp)
	if resp.StatusCode != 200 || body != "body{}" {
		t.Fatalf("content subpath: %d %q", resp.StatusCode, body)
	}

	// Static-profile projects stay script-less in preview, like on publish.
	resp = hostReq(t, "POST", ts.URL+"/api/v1/projects", adminHost, key, map[string]any{
		"workspace_id": "all-the-rest", "slug": "live-static", "title": "Live Static", "classification": "GREEN", "profile": "static",
	})
	body = readBody(t, resp)
	if resp.StatusCode != 201 {
		t.Fatalf("create static project: %d %s", resp.StatusCode, body)
	}
	var pr2 core.Project
	_ = json.Unmarshal([]byte(body), &pr2)
	resp = hostReq(t, "PUT", ts.URL+"/api/v1/projects/"+pr2.ID+"/files", adminHost, key, map[string]any{
		"mode": "patch", "files": []any{
			map[string]any{"path": "index.html", "content": b64([]byte("<h1>Static</h1>")), "mime": "text/html"},
			map[string]any{"path": "app.js", "content": b64([]byte("void 0")), "mime": "text/javascript"},
		},
	})
	body = readBody(t, resp)
	if resp.StatusCode != 200 {
		t.Fatalf("write static files: %d %s", resp.StatusCode, body)
	}
	resp = hostReq(t, "POST", ts.URL+"/api/v1/projects/"+pr2.ID+"/live-preview", adminHost, key, nil)
	body = readBody(t, resp)
	if resp.StatusCode != 201 {
		t.Fatalf("create static live preview: %d %s", resp.StatusCode, body)
	}
	var created2 struct {
		core.LivePreview
		URL string `json:"url"`
	}
	_ = json.Unmarshal([]byte(body), &created2)
	staticCookie := liveAccessCookie(t, ts.URL, adminHost, shareHost, key, created2.Token)
	resp = liveRequest("GET", ts.URL+"/live/"+created2.Token+"/", staticCookie)
	body = readBody(t, resp)
	if resp.StatusCode != 200 || !strings.Contains(body, `sandbox="allow-same-origin"`) || strings.Contains(body, "allow-scripts") {
		t.Fatalf("static viewer must omit allow-scripts: %d %s", resp.StatusCode, body)
	}
	resp = liveRequest("GET", ts.URL+"/live/"+created2.Token+"/content/", staticCookie)
	body = readBody(t, resp)
	if resp.StatusCode != 200 || body != "<h1>Static</h1>" {
		t.Fatalf("static live content: %d %q", resp.StatusCode, body)
	}
	scsp := resp.Header.Get("Content-Security-Policy")
	if !strings.Contains(scsp, "script-src 'none'") || !strings.Contains(scsp, "sandbox;") || strings.Contains(scsp, "allow-scripts") {
		t.Fatalf("static content CSP must deny scripts: %q", scsp)
	}

	// Invalid / expired tokens return 404.
	resp = liveRequest("GET", ts.URL+"/live/"+strings.Repeat("0", 64)+"/", nil)
	readBody(t, resp)
	if resp.StatusCode != 404 {
		t.Fatalf("invalid viewer token: %d", resp.StatusCode)
	}
	resp = liveRequest("GET", ts.URL+"/live/short/content/", nil)
	readBody(t, resp)
	if resp.StatusCode != 404 {
		t.Fatalf("short content token: %d", resp.StatusCode)
	}
	// SSE: initial revision and update after write_files.
	sseResp, rd, cancel := openSSE(t, ts.URL+"/live/"+tok+"/events", shareHost, liveCookie)
	if sseResp.Header.Get("Content-Type") != "text/event-stream" ||
		sseResp.Header.Get("X-Accel-Buffering") != "no" || sseResp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("SSE headers: %v", sseResp.Header)
	}
	ev, data := readSSEEvent(t, rd)
	if ev != "rev" || !strings.Contains(data, `"revision":2`) {
		t.Fatalf("initial SSE: %s %s", ev, data)
	}
	resp = hostReq(t, "PUT", ts.URL+"/api/v1/projects/"+pr.ID+"/files", adminHost, key, map[string]any{
		"mode": "patch", "files": []any{map[string]any{"path": "index.html", "content": b64([]byte("<h1>Two</h1>")), "mime": "text/html"}},
	})
	readBody(t, resp)
	ev, data = readSSEEvent(t, rd)
	if ev != "rev" || !strings.Contains(data, `"revision":3`) {
		t.Fatalf("updated SSE: %s %s", ev, data)
	}
	resp = liveRequest("GET", ts.URL+"/live/"+tok+"/content/", liveCookie)
	body = readBody(t, resp)
	if body != "<h1>Two</h1>" {
		t.Fatalf("live content did not follow write: %q", body)
	}
	cancel()
	sseResp.Body.Close()

	// Revoke via REST -> 404 immediately.
	resp = hostReq(t, "POST", ts.URL+"/api/v1/live-previews/"+created.ID+"/revoke", adminHost, key, nil)
	body = readBody(t, resp)
	if resp.StatusCode != 200 || !strings.Contains(body, `"revoked":true`) {
		t.Fatalf("revoke: %d %s", resp.StatusCode, body)
	}
	resp = liveRequest("GET", ts.URL+"/live/"+tok+"/content/", liveCookie)
	readBody(t, resp)
	if resp.StatusCode != 404 {
		t.Fatalf("revoked live preview still served: %d", resp.StatusCode)
	}

	// Expired token returns 404 on viewer and SSE stream.
	resp = hostReq(t, "POST", ts.URL+"/api/v1/projects/"+pr.ID+"/live-preview", adminHost, key, nil)
	body = readBody(t, resp)
	var expired struct {
		core.LivePreview
		URL string `json:"url"`
	}
	_ = json.Unmarshal([]byte(body), &expired)
	expiredCookie := liveAccessCookie(t, ts.URL, adminHost, shareHost, key, expired.Token)
	if _, err := app.DB.Exec(`UPDATE live_previews SET expires_at=? WHERE id=?`, core.FormatTime(time.Now().Add(-time.Minute)), expired.ID); err != nil {
		t.Fatal(err)
	}
	resp = liveRequest("GET", ts.URL+"/live/"+expired.Token+"/events", expiredCookie)
	readBody(t, resp)
	if resp.StatusCode != 404 {
		t.Fatalf("expired SSE token: %d", resp.StatusCode)
	}

	// /__spaces/* must be 404 on share host.
	resp = hostReq(t, "GET", ts.URL+"/__spaces/reload.js", shareHost, "", nil)
	readBody(t, resp)
	if resp.StatusCode != 404 {
		t.Fatalf("/__spaces on share host: %d", resp.StatusCode)
	}

	// Persistence across App.Close() + New().
	cfg := app.Cfg
	if err := app.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := core.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	srv2 := &Server{App: reopened, MCP: mcp.Handler(reopened, func(*http.Request) (core.Principal, error) { return core.Principal{}, core.ErrForbidden })}
	ts2 := httptest.NewServer(srv2.Handler())
	defer ts2.Close()
	resp = hostReqNoRedirect(t, "GET", ts2.URL+"/live/"+tok+"/content/", shareHost, "", nil, liveCookie)
	readBody(t, resp)
	if resp.StatusCode != 404 {
		t.Fatalf("revoked state lost after restart: %d", resp.StatusCode)
	}
	// Create a fresh live preview directly on the reopened app to prove token persistence.
	admin := core.Principal{UserID: "usr_admin", IsAdmin: true, Scopes: map[string]bool{"admin": true, "projects:read": true, "shares:write": true}}
	persisted, err := reopened.CreateLivePreview(admin, pr.ID)
	if err != nil {
		t.Fatal(err)
	}
	persistedCookie := liveAccessCookie(t, ts2.URL, adminHost, shareHost, key, persisted.Token)
	resp = hostReqNoRedirect(t, "GET", ts2.URL+"/live/"+persisted.Token+"/content/", shareHost, "", nil, persistedCookie)
	body = readBody(t, resp)
	if resp.StatusCode != 200 || body != "<h1>Two</h1>" {
		t.Fatalf("persisted live content after restart: %d %q", resp.StatusCode, body)
	}
}

func TestPublishedReloadEndpointSSEAndScript(t *testing.T) {
	ts, _, key := setupTestServer(t)
	adminHost := "spaces.all-the.rest"
	pubHost := "publish.all-the.rest"

	resp := hostReq(t, "POST", ts.URL+"/api/v1/projects", adminHost, key, map[string]any{
		"workspace_id": "all-the-rest", "slug": "reload-site", "title": "Reload Site", "classification": "GREEN",
	})
	body := readBody(t, resp)
	if resp.StatusCode != 201 {
		t.Fatalf("create project: %d %s", resp.StatusCode, body)
	}
	var pr core.Project
	_ = json.Unmarshal([]byte(body), &pr)
	resp = hostReq(t, "PUT", ts.URL+"/api/v1/projects/"+pr.ID+"/files", adminHost, key, map[string]any{
		"mode": "patch", "files": []any{map[string]any{"path": "index.html", "content": b64([]byte("<h1>Release 1</h1>")), "mime": "text/html"}},
	})
	readBody(t, resp)
	resp = hostReq(t, "POST", ts.URL+"/api/v1/projects/"+pr.ID+"/publish", adminHost, key, map[string]any{"confirm_classification": true})
	body = readBody(t, resp)
	if resp.StatusCode != 200 {
		t.Fatalf("publish 1: %d %s", resp.StatusCode, body)
	}
	var dep1 struct {
		Deployment core.Deployment `json:"deployment"`
	}
	_ = json.Unmarshal([]byte(body), &dep1)

	// Published content may be stored but must revalidate its indexing policy.
	resp = hostReq(t, "GET", ts.URL+"/reload-site/", pubHost, "", nil)
	body = readBody(t, resp)
	if resp.StatusCode != 200 || body != "<h1>Release 1</h1>" ||
		resp.Header.Get("Cache-Control") != "public, no-cache" || resp.Header.Get("ETag") == "" {
		t.Fatalf("publish delivery changed: %d %q %v", resp.StatusCode, body, resp.Header)
	}

	// Version endpoint.
	resp = hostReq(t, "GET", ts.URL+"/__spaces/version/reload-site", pubHost, "", nil)
	body = readBody(t, resp)
	if resp.StatusCode != 200 || !strings.Contains(body, dep1.Deployment.ID) ||
		resp.Header.Get("ETag") != `"`+dep1.Deployment.ID+`"` ||
		resp.Header.Get("Cache-Control") != "no-store" || resp.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("version endpoint: %d %s %v", resp.StatusCode, body, resp.Header)
	}

	// Reload script headers & content.
	resp = hostReq(t, "GET", ts.URL+"/__spaces/reload.js", pubHost, "", nil)
	body = readBody(t, resp)
	if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "application/javascript; charset=utf-8" ||
		resp.Header.Get("Cache-Control") != "public, max-age=300" || resp.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("reload.js headers: %d %v", resp.StatusCode, resp.Header)
	}
	for _, snippet := range []string{"__spaces/events/", "spacesReload", "Neue Version verfügbar", "Neu laden", "_spaces_v"} {
		if !strings.Contains(body, snippet) {
			t.Fatalf("reload.js missing %q", snippet)
		}
	}

	// Deployment SSE: initial, update after publish, empty after unpublish.
	sseResp, rd, cancel := openSSE(t, ts.URL+"/__spaces/events/reload-site", pubHost)
	if sseResp.Header.Get("Content-Type") != "text/event-stream" || sseResp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("deployment SSE headers: %v", sseResp.Header)
	}
	ev, data := readSSEEvent(t, rd)
	if ev != "deployment" || !strings.Contains(data, dep1.Deployment.ID) {
		t.Fatalf("initial deployment SSE: %s %s", ev, data)
	}

	resp = hostReq(t, "PUT", ts.URL+"/api/v1/projects/"+pr.ID+"/files", adminHost, key, map[string]any{
		"mode": "patch", "files": []any{map[string]any{"path": "index.html", "content": b64([]byte("<h1>Release 2</h1>")), "mime": "text/html"}},
	})
	readBody(t, resp)
	resp = hostReq(t, "POST", ts.URL+"/api/v1/projects/"+pr.ID+"/publish", adminHost, key, map[string]any{"confirm_classification": true})
	body = readBody(t, resp)
	if resp.StatusCode != 200 {
		t.Fatalf("publish 2: %d %s", resp.StatusCode, body)
	}
	var dep2 struct {
		Deployment core.Deployment `json:"deployment"`
	}
	_ = json.Unmarshal([]byte(body), &dep2)
	if dep2.Deployment.ID == dep1.Deployment.ID {
		t.Fatal("expected a new deployment ID")
	}
	ev, data = readSSEEvent(t, rd)
	if ev != "deployment" || !strings.Contains(data, dep2.Deployment.ID) {
		t.Fatalf("updated deployment SSE: %s %s", ev, data)
	}
	resp = hostReq(t, "GET", ts.URL+"/__spaces/version/reload-site", pubHost, "", nil)
	body = readBody(t, resp)
	if !strings.Contains(body, dep2.Deployment.ID) {
		t.Fatalf("version did not advance: %s", body)
	}

	resp = hostReq(t, "POST", ts.URL+"/api/v1/projects/"+pr.ID+"/unpublish", adminHost, key, nil)
	readBody(t, resp)
	ev, data = readSSEEvent(t, rd)
	if ev != "deployment" || !strings.Contains(data, `"deployment_id":""`) {
		t.Fatalf("deactivation deployment SSE: %s %s", ev, data)
	}
	cancel()
	sseResp.Body.Close()
	resp = hostReq(t, "GET", ts.URL+"/__spaces/version/reload-site", pubHost, "", nil)
	readBody(t, resp)
	if resp.StatusCode != 404 {
		t.Fatalf("version after unpublish: %d", resp.StatusCode)
	}
	resp = hostReq(t, "GET", ts.URL+"/__spaces/events/reload-site", pubHost, "", nil)
	readBody(t, resp)
	if resp.StatusCode != 404 {
		t.Fatalf("events after unpublish: %d", resp.StatusCode)
	}

	// /live/* on publish host falls through to normal delivery (404 when not published).
	resp = hostReq(t, "GET", ts.URL+"/live/some-token/", pubHost, "", nil)
	readBody(t, resp)
	if resp.StatusCode != 404 {
		t.Fatalf("live path on publish host: %d", resp.StatusCode)
	}
}

func TestPublishedReloadIdentityPublishAndRollbackNoHint(t *testing.T) {
	ts, app, key := setupTestServer(t)
	adminHost := "spaces.all-the.rest"
	pubHost := "publish.all-the.rest"

	resp := hostReq(t, "POST", ts.URL+"/api/v1/projects", adminHost, key, map[string]any{
		"workspace_id": "all-the-rest", "slug": "identity", "title": "Identity", "classification": "GREEN",
	})
	body := readBody(t, resp)
	if resp.StatusCode != 201 {
		t.Fatalf("create project: %d %s", resp.StatusCode, body)
	}
	var pr core.Project
	_ = json.Unmarshal([]byte(body), &pr)
	write := func(content string) {
		t.Helper()
		resp := hostReq(t, "PUT", ts.URL+"/api/v1/projects/"+pr.ID+"/files", adminHost, key, map[string]any{
			"mode": "patch", "files": []any{map[string]any{"path": "index.html", "content": b64([]byte(content)), "mime": "text/html"}},
		})
		b := readBody(t, resp)
		if resp.StatusCode != 200 {
			t.Fatalf("write %q: %d %s", content, resp.StatusCode, b)
		}
	}
	publish := func() core.Deployment {
		t.Helper()
		resp := hostReq(t, "POST", ts.URL+"/api/v1/projects/"+pr.ID+"/publish", adminHost, key, map[string]any{"confirm_classification": true})
		b := readBody(t, resp)
		if resp.StatusCode != 200 {
			t.Fatalf("publish: %d %s", resp.StatusCode, b)
		}
		var out struct {
			Deployment core.Deployment `json:"deployment"`
		}
		_ = json.Unmarshal([]byte(b), &out)
		return out.Deployment
	}

	write("<h1>A</h1>")
	depA := publish()
	sseResp, rd, cancel := openSSE(t, ts.URL+"/__spaces/events/identity", pubHost)
	defer func() { cancel(); sseResp.Body.Close() }()
	ev, data := readSSEEvent(t, rd)
	if ev != "deployment" || !strings.Contains(data, depA.ID) {
		t.Fatalf("initial SSE: %s %s", ev, data)
	}

	// Identical republish: same deployment ID, no new deployment row, no SSE event.
	again := publish()
	if again.ID != depA.ID {
		t.Fatalf("identity publish created a new deployment: %s vs %s", again.ID, depA.ID)
	}
	var count int
	if err := app.DB.QueryRow(`SELECT COUNT(*) FROM deployments`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("expected 1 deployment after identity publish, got %d (%v)", count, err)
	}
	resp = hostReq(t, "GET", ts.URL+"/__spaces/version/identity", pubHost, "", nil)
	body = readBody(t, resp)
	if !strings.Contains(body, depA.ID) {
		t.Fatalf("version changed on identity publish: %s", body)
	}

	write("<h1>B</h1>")
	depB := publish()
	ev, data = readSSEEvent(t, rd)
	if ev != "deployment" || !strings.Contains(data, depB.ID) {
		t.Fatalf("expected first hint to be new deployment %s, got %s %s", depB.ID, ev, data)
	}

	// Synthetic deployment with the same snapshot hash as its predecessor:
	// rollback must not emit a hint.
	if _, err := app.DB.Exec(`UPDATE deployments SET active=0 WHERE id=?`, depB.ID); err != nil {
		t.Fatal(err)
	}
	dup := core.Deployment{
		ID: core.NewID("dep_"), ProjectID: pr.ID, SnapshotID: depB.SnapshotID,
		Slug: "identity", PublishURL: depB.PublishURL, Active: true,
		CreatedAt: core.FormatTime(time.Now().Add(time.Second)),
	}
	if _, err := app.DB.Exec(`INSERT INTO deployments(id,project_id,snapshot_id,slug,publish_url,active,created_at) VALUES(?,?,?,?,?,1,?)`,
		dup.ID, dup.ProjectID, dup.SnapshotID, dup.Slug, dup.PublishURL, dup.CreatedAt); err != nil {
		t.Fatal(err)
	}
	resp = hostReq(t, "POST", ts.URL+"/api/v1/deployments/"+dup.ID+"/rollback", adminHost, key, nil)
	body = readBody(t, resp)
	if resp.StatusCode != 200 || !strings.Contains(body, depB.ID) {
		t.Fatalf("identity rollback: %d %s", resp.StatusCode, body)
	}
	write("<h1>C</h1>")
	depC := publish()
	ev, data = readSSEEvent(t, rd)
	if ev != "deployment" || !strings.Contains(data, depC.ID) {
		t.Fatalf("expected first hint after identity rollback to be %s, got %s %s", depC.ID, ev, data)
	}
}

func TestDeploymentSSECapAndDisconnectRelease(t *testing.T) {
	ts, _, key := setupTestServer(t)
	adminHost := "spaces.all-the.rest"
	pubHost := "publish.all-the.rest"
	resp := hostReq(t, "POST", ts.URL+"/api/v1/projects", adminHost, key, map[string]any{
		"workspace_id": "all-the-rest", "slug": "cap-site", "title": "Cap", "classification": "GREEN",
	})
	body := readBody(t, resp)
	if resp.StatusCode != 201 {
		t.Fatalf("create project: %d %s", resp.StatusCode, body)
	}
	var pr core.Project
	_ = json.Unmarshal([]byte(body), &pr)
	resp = hostReq(t, "PUT", ts.URL+"/api/v1/projects/"+pr.ID+"/files", adminHost, key, map[string]any{
		"mode": "patch", "files": []any{map[string]any{"path": "index.html", "content": b64([]byte("<h1>Cap</h1>")), "mime": "text/html"}},
	})
	readBody(t, resp)
	resp = hostReq(t, "POST", ts.URL+"/api/v1/projects/"+pr.ID+"/publish", adminHost, key, map[string]any{"confirm_classification": true})
	readBody(t, resp)

	// Per-key cap is 64 (global cap 128 is covered by core broker tests).
	const perKeyCap = 64
	type stream struct {
		cancel context.CancelFunc
		resp   *http.Response
	}
	var mu sync.Mutex
	streams := make([]stream, 0, perKeyCap)
	var wg sync.WaitGroup
	errs := make(chan error, perKeyCap)
	for i := 0; i < perKeyCap; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			req, err := http.NewRequestWithContext(ctx, "GET", ts.URL+"/__spaces/events/cap-site", nil)
			if err != nil {
				cancel()
				errs <- err
				return
			}
			req.Host = pubHost
			r, err := http.DefaultClient.Do(req)
			if err != nil {
				cancel()
				errs <- err
				return
			}
			if r.StatusCode != 200 {
				b, _ := io.ReadAll(r.Body)
				r.Body.Close()
				cancel()
				errs <- fmt.Errorf("unexpected SSE status %d: %s", r.StatusCode, b)
				return
			}
			rd := bufio.NewReader(r.Body)
			gotData := false
			for !gotData {
				line, err := rd.ReadString('\n')
				if err != nil {
					r.Body.Close()
					cancel()
					errs <- err
					return
				}
				if strings.HasPrefix(line, "data: ") {
					gotData = true
				}
			}
			mu.Lock()
			streams = append(streams, stream{cancel: cancel, resp: r})
			mu.Unlock()
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("opening SSE stream: %v", err)
	}
	if len(streams) != perKeyCap {
		t.Fatalf("expected %d active SSE streams, got %d", perKeyCap, len(streams))
	}
	defer func() {
		for _, st := range streams {
			st.cancel()
			st.resp.Body.Close()
		}
	}()

	// Next connection is rejected by the broker cap.
	resp = hostReq(t, "GET", ts.URL+"/__spaces/events/cap-site", pubHost, "", nil)
	readBody(t, resp)
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("expected 429 on connection cap, got %d", resp.StatusCode)
	}

	// Client disconnect releases a broker slot.
	streams[0].cancel()
	streams[0].resp.Body.Close()
	deadline := time.Now().Add(3 * time.Second)
	for {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		req, _ := http.NewRequestWithContext(ctx, "GET", ts.URL+"/__spaces/events/cap-site", nil)
		req.Host = pubHost
		r, err := http.DefaultClient.Do(req)
		if err != nil {
			cancel()
			t.Fatalf("replacement SSE request: %v", err)
		}
		if r.StatusCode == 200 {
			rd := bufio.NewReader(r.Body)
			line, err := rd.ReadString('\n')
			cancel()
			r.Body.Close()
			if err != nil || !strings.HasPrefix(line, "event: deployment") {
				t.Fatalf("unexpected replacement SSE start: %q %v", line, err)
			}
			break
		}
		b, _ := io.ReadAll(r.Body)
		r.Body.Close()
		cancel()
		if time.Now().After(deadline) {
			t.Fatalf("slot not released after client disconnect: %d %s", r.StatusCode, b)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestSSERevocationAndClassificationChecks(t *testing.T) {
	ts, app, key := setupTestServer(t)
	adminHost := "spaces.all-the.rest"
	shareHost := "share.all-the.rest"
	pubHost := "publish.all-the.rest"

	resp := hostReq(t, "POST", ts.URL+"/api/v1/projects", adminHost, key, map[string]any{
		"workspace_id": "all-the-rest", "slug": "class-site", "title": "Class", "classification": "GREEN",
	})
	body := readBody(t, resp)
	if resp.StatusCode != 201 {
		t.Fatalf("create project: %d %s", resp.StatusCode, body)
	}
	var pr core.Project
	_ = json.Unmarshal([]byte(body), &pr)
	write := func(content string) {
		t.Helper()
		resp := hostReq(t, "PUT", ts.URL+"/api/v1/projects/"+pr.ID+"/files", adminHost, key, map[string]any{
			"mode": "patch", "files": []any{map[string]any{"path": "index.html", "content": b64([]byte(content)), "mime": "text/html"}},
		})
		readBody(t, resp)
	}
	write("<h1>v1</h1>")
	resp = hostReq(t, "POST", ts.URL+"/api/v1/projects/"+pr.ID+"/publish", adminHost, key, map[string]any{"confirm_classification": true})
	readBody(t, resp)

	// Revocation terminates an already-open live SSE stream on the next notification.
	resp = hostReq(t, "POST", ts.URL+"/api/v1/projects/"+pr.ID+"/live-preview", adminHost, key, nil)
	body = readBody(t, resp)
	var lp struct {
		core.LivePreview
		URL string `json:"url"`
	}
	_ = json.Unmarshal([]byte(body), &lp)
	liveCookie := liveAccessCookie(t, ts.URL, adminHost, shareHost, key, lp.Token)
	sseResp, rd, cancel := openSSE(t, ts.URL+"/live/"+lp.Token+"/events", shareHost, liveCookie)
	ev, data := readSSEEvent(t, rd)
	if ev != "rev" || !strings.Contains(data, `"revision":2`) {
		t.Fatalf("initial live SSE: %s %s", ev, data)
	}
	resp = hostReq(t, "POST", ts.URL+"/api/v1/live-previews/"+lp.ID+"/revoke", adminHost, key, nil)
	readBody(t, resp)
	write("<h1>v2</h1>")
	ev, data = readSSEEvent(t, rd)
	if ev != "ended" || !strings.Contains(data, `"reason":"unavailable"`) {
		t.Fatalf("revoked live SSE did not end: %s %s", ev, data)
	}
	cancel()
	sseResp.Body.Close()

	// Reclassification RED terminates open live SSE and blocks metadata endpoints.
	resp = hostReq(t, "POST", ts.URL+"/api/v1/projects/"+pr.ID+"/live-preview", adminHost, key, nil)
	body = readBody(t, resp)
	var lp2 struct {
		core.LivePreview
		URL string `json:"url"`
	}
	_ = json.Unmarshal([]byte(body), &lp2)
	liveCookie2 := liveAccessCookie(t, ts.URL, adminHost, shareHost, key, lp2.Token)
	sseResp, rd, cancel = openSSE(t, ts.URL+"/live/"+lp2.Token+"/events", shareHost, liveCookie2)
	ev, data = readSSEEvent(t, rd)
	if ev != "rev" {
		t.Fatalf("initial live SSE: %s %s", ev, data)
	}
	depSSE, depRD, depCancel := openSSE(t, ts.URL+"/__spaces/events/class-site", pubHost)
	ev, data = readSSEEvent(t, depRD)
	if ev != "deployment" {
		t.Fatalf("initial deployment SSE: %s %s", ev, data)
	}
	resp = hostReq(t, "PATCH", ts.URL+"/api/v1/projects/"+pr.ID, adminHost, key, map[string]any{"classification": "RED"})
	readBody(t, resp)
	write("<h1>v3</h1>")
	ev, data = readSSEEvent(t, rd)
	if ev != "ended" || !strings.Contains(data, `"reason":"unavailable"`) {
		t.Fatalf("RED live SSE did not end: %s %s", ev, data)
	}
	cancel()
	sseResp.Body.Close()

	resp = hostReq(t, "GET", ts.URL+"/__spaces/version/class-site", pubHost, "", nil)
	readBody(t, resp)
	if resp.StatusCode != 404 {
		t.Fatalf("version endpoint on RED project: %d", resp.StatusCode)
	}
	resp = hostReq(t, "GET", ts.URL+"/__spaces/events/class-site", pubHost, "", nil)
	readBody(t, resp)
	if resp.StatusCode != 404 {
		t.Fatalf("events endpoint on RED project: %d", resp.StatusCode)
	}
	app.NotifyDeploymentChange(pr.WorkspaceID, "class-site")
	ev, data = readSSEEvent(t, depRD)
	if ev != "ended" || !strings.Contains(data, `"reason":"unavailable"`) {
		t.Fatalf("RED deployment SSE did not end: %s %s", ev, data)
	}
	depCancel()
	depSSE.Body.Close()
}
