package httpapi

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/all-the-rest/spaces/internal/config"
	"github.com/all-the-rest/spaces/internal/core"
	"github.com/all-the-rest/spaces/internal/mcp"
)

func setupTestServer(t *testing.T) (*httptest.Server, *core.App, string) {
	return setupTestServerWithConfig(t, nil)
}

func setupTestServerWithConfig(t *testing.T, configure func(*config.Config)) (*httptest.Server, *core.App, string) {
	t.Helper()
	cfg, _ := config.Load()
	cfg.DataDir = t.TempDir()
	cfg.Dev = true
	cfg.InactivityInterval = time.Minute
	if configure != nil {
		configure(&cfg)
	}
	app, err := core.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { app.Close() })
	if _, err := app.DB.Exec(`INSERT INTO users(id,subject,email,display_name,is_admin,created_at) VALUES('usr_admin','test:admin','admin@example.test','Admin',1,'2026-01-01T00:00:00.000000000Z')`); err != nil {
		t.Fatal(err)
	}
	key, err := app.CreateAPIKey(core.Principal{UserID: "usr_admin", IsAdmin: true, Scopes: map[string]bool{"admin": true}}, "usr_admin", "test", core.AllScopes(), "")
	if err != nil {
		t.Fatal(err)
	}
	auth := func(r *http.Request) (core.Principal, error) {
		return app.AuthenticateAPIKey(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
	}
	srv := &Server{App: app, MCP: mcp.Handler(app, auth)}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return ts, app, key.Key
}

func doReq(t *testing.T, method, url, host, token string, body any) (*http.Response, []byte) {
	t.Helper()
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, url, r)
	if err != nil {
		t.Fatal(err)
	}
	if host != "" {
		req.Host = host
	}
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
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	return resp, b
}

func TestRESTWorkflowDeliveryAndRanges(t *testing.T) {
	ts, _, token := setupTestServer(t)
	adminHost := "spaces.all-the.rest"

	// Health & readiness on admin host.
	resp, b := doReq(t, "GET", ts.URL+"/readyz", adminHost, "", nil)
	if resp.StatusCode != 200 || !strings.Contains(string(b), "ready") {
		t.Fatalf("readyz: %d %s", resp.StatusCode, b)
	}
	// Reject unknown host.
	resp, _ = doReq(t, "GET", ts.URL+"/api/v1/workspaces", "evil.example", token, nil)
	if resp.StatusCode != 404 {
		t.Fatalf("unknown host accepted: %d", resp.StatusCode)
	}
	// Unauthenticated API access denied.
	resp, _ = doReq(t, "GET", ts.URL+"/api/v1/workspaces", adminHost, "", nil)
	if resp.StatusCode != 403 {
		t.Fatalf("unauth api status: %d", resp.StatusCode)
	}
	// OpenAPI + OAuth metadata.
	resp, b = doReq(t, "GET", ts.URL+"/api/v1/openapi.yaml", adminHost, token, nil)
	if resp.StatusCode != 200 || !strings.Contains(string(b), "openapi: 3.1.0") {
		t.Fatalf("openapi: %d %s", resp.StatusCode, b)
	}
	resp, b = doReq(t, "GET", ts.URL+"/.well-known/oauth-authorization-server", adminHost, "", nil)
	if resp.StatusCode != 200 || !strings.Contains(string(b), "authorization_endpoint") {
		t.Fatalf("oauth metadata: %d %s", resp.StatusCode, b)
	}

	// Create project + write files via REST.
	resp, b = doReq(t, "POST", ts.URL+"/api/v1/projects", adminHost, token, map[string]any{
		"workspace_id": "all-the-rest", "slug": "architecture", "title": "Architecture", "classification": "GREEN",
	})
	if resp.StatusCode != 201 {
		t.Fatalf("create project: %d %s", resp.StatusCode, b)
	}
	var pr core.Project
	_ = json.Unmarshal(b, &pr)
	content := []byte("line one\nline two\nline three\n")
	resp, b = doReq(t, "PUT", ts.URL+"/api/v1/projects/"+pr.ID+"/files", adminHost, token, map[string]any{
		"mode": "patch", "files": []any{map[string]any{"path": "index.html", "content": b64(content), "mime": "text/html"}},
	})
	if resp.StatusCode != 200 {
		t.Fatalf("write files: %d %s", resp.StatusCode, b)
	}
	resp, b = doReq(t, "GET", ts.URL+"/api/v1/projects/"+pr.ID+"/files", adminHost, token, nil)
	if resp.StatusCode != 200 || !strings.Contains(string(b), "index.html") {
		t.Fatalf("list files: %d %s", resp.StatusCode, b)
	}
	resp, b = doReq(t, "GET", ts.URL+"/api/v1/projects/"+pr.ID+"/range?path=index.html&from=2&to=2", adminHost, token, nil)
	if resp.StatusCode != 200 || !strings.Contains(string(b), "line two") {
		t.Fatalf("range: %d %s", resp.StatusCode, b)
	}

	// Binary upload session -> PUT -> complete.
	resp, b = doReq(t, "POST", ts.URL+"/api/v1/transfers/upload-sessions", adminHost, token, map[string]any{
		"project_id": pr.ID, "path": "assets/photo.bin", "size": 10,
	})
	if resp.StatusCode != 201 {
		t.Fatalf("upload session: %d %s", resp.StatusCode, b)
	}
	var us core.UploadSession
	_ = json.Unmarshal(b, &us)
	putReq, _ := http.NewRequest("PUT", ts.URL+"/api/v1/transfers/upload/"+us.Token, bytes.NewReader([]byte("0123456789")))
	putReq.Host = adminHost
	putResp, putBody, _ := readResp(http.DefaultClient.Do(putReq))
	if putResp.StatusCode != 200 {
		t.Fatalf("receive upload: %d %s", putResp.StatusCode, putBody)
	}
	resp, b = doReq(t, "POST", ts.URL+"/api/v1/transfers/complete", adminHost, token, map[string]any{"session_id": us.ID})
	if resp.StatusCode != 200 {
		t.Fatalf("complete upload: %d %s", resp.StatusCode, b)
	}
	// Single-use temp URL.
	resp, b = doReq(t, "POST", ts.URL+"/api/v1/transfers/download-url", adminHost, token, map[string]any{"project_id": pr.ID, "path": "assets/photo.bin"})
	if resp.StatusCode != 200 {
		t.Fatalf("download url: %d %s", resp.StatusCode, b)
	}
	var du struct {
		URL string `json:"url"`
	}
	_ = json.Unmarshal(b, &du)
	dlPath := du.URL[strings.Index(du.URL, "/api/v1"):]
	resp, b = doReq(t, "GET", ts.URL+dlPath, adminHost, "", nil)
	if resp.StatusCode != 200 || string(b) != "0123456789" {
		t.Fatalf("download: %d %q", resp.StatusCode, b)
	}
	resp, _ = doReq(t, "GET", ts.URL+dlPath, adminHost, "", nil)
	if resp.StatusCode != 403 {
		t.Fatalf("single-use URL reused: %d", resp.StatusCode)
	}

	// Publish + static delivery with ETag, 304 and Range.
	resp, b = doReq(t, "POST", ts.URL+"/api/v1/projects/"+pr.ID+"/publish", adminHost, token, map[string]any{"confirm_classification": true})
	if resp.StatusCode != 200 {
		t.Fatalf("publish: %d %s", resp.StatusCode, b)
	}
	pubReq, _ := http.NewRequest("GET", ts.URL+"/architecture/", nil)
	pubReq.Host = "publish.all-the.rest"
	pubResp, pubBody, _ := readResp(http.DefaultClient.Do(pubReq))
	if pubResp.StatusCode != 200 || string(pubBody) != string(content) {
		t.Fatalf("public delivery: %d %q", pubResp.StatusCode, pubBody)
	}
	etag := pubResp.Header.Get("ETag")
	if etag == "" || !strings.Contains(pubResp.Header.Get("Content-Security-Policy"), "default-src") {
		t.Fatalf("missing ETag or CSP: %v", pubResp.Header)
	}
	if pubResp.Header.Get("X-Frame-Options") != "DENY" || !strings.Contains(pubResp.Header.Get("Content-Security-Policy"), "frame-ancestors 'none'") {
		t.Fatalf("publish framing must be denied without allowlist: %v", pubResp.Header)
	}
	condReq, _ := http.NewRequest("GET", ts.URL+"/architecture/", nil)
	condReq.Host = "publish.all-the.rest"
	condReq.Header.Set("If-None-Match", etag)
	condResp, _, _ := readResp(http.DefaultClient.Do(condReq))
	if condResp.StatusCode != 304 {
		t.Fatalf("conditional request: %d", condResp.StatusCode)
	}
	rangeReq, _ := http.NewRequest("GET", ts.URL+"/architecture/", nil)
	rangeReq.Host = "publish.all-the.rest"
	rangeReq.Header.Set("Range", "bytes=0-7")
	rangeResp, rangeBody, _ := readResp(http.DefaultClient.Do(rangeReq))
	if rangeResp.StatusCode != 206 || string(rangeBody) != "line one" || rangeResp.Header.Get("Content-Range") != "bytes 0-7/"+itoa(len(content)) {
		t.Fatalf("range: %d %q %s", rangeResp.StatusCode, rangeBody, rangeResp.Header.Get("Content-Range"))
	}
	// Direct asset on public origin under same authorization.
	assetReq, _ := http.NewRequest("GET", ts.URL+"/architecture/assets/photo.bin", nil)
	assetReq.Host = "publish.all-the.rest"
	assetResp, assetBody, _ := readResp(http.DefaultClient.Do(assetReq))
	if assetResp.StatusCode != 200 || string(assetBody) != "0123456789" {
		t.Fatalf("public asset: %d %q", assetResp.StatusCode, assetBody)
	}

	// Password-protected share: 401 without cookie, 200 after /share-auth.
	resp, b = doReq(t, "POST", ts.URL+"/api/v1/shares", adminHost, token, map[string]any{
		"project_id": pr.ID, "password": "secret", "label": "client", "confirm_classification": true,
	})
	if resp.StatusCode != 201 {
		t.Fatalf("create share: %d %s", resp.StatusCode, b)
	}
	var sh core.Share
	_ = json.Unmarshal(b, &sh)
	sReq, _ := http.NewRequest("GET", ts.URL+"/"+sh.Token+"/", nil)
	sReq.Host = "share.all-the.rest"
	sResp, _, _ := readResp(http.DefaultClient.Do(sReq))
	if sResp.StatusCode != 401 {
		t.Fatalf("protected share without password: %d", sResp.StatusCode)
	}
	form := strings.NewReader("password=secret")
	authReq, _ := http.NewRequest("POST", ts.URL+"/share-auth/"+sh.Token, form)
	authReq.Host = "share.all-the.rest"
	authReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	aResp, _, _ := readResp(client.Do(authReq))
	if aResp.StatusCode != 303 {
		t.Fatalf("share auth: %d", aResp.StatusCode)
	}
	cookies := aResp.Cookies()
	sReq2, _ := http.NewRequest("GET", ts.URL+"/"+sh.Token+"/", nil)
	sReq2.Host = "share.all-the.rest"
	for _, c := range cookies {
		sReq2.AddCookie(c)
	}
	sResp2, sBody, _ := readResp(http.DefaultClient.Do(sReq2))
	if sResp2.StatusCode != 200 || string(sBody) != string(content) {
		t.Fatalf("authenticated share: %d %q", sResp2.StatusCode, sBody)
	}
	if !strings.Contains(sResp2.Header.Get("Cache-Control"), "no-store") || !strings.Contains(sResp2.Header.Get("X-Robots-Tag"), "noindex") {
		t.Fatalf("protected caching/indexing headers missing: %v", sResp2.Header)
	}
	// Revoke share -> immediate 404.
	resp, _ = doReq(t, "POST", ts.URL+"/api/v1/shares/"+sh.ID+"/revoke", adminHost, token, nil)
	if resp.StatusCode != 200 {
		t.Fatalf("revoke: %d", resp.StatusCode)
	}
	sReq3, _ := http.NewRequest("GET", ts.URL+"/"+sh.Token+"/", nil)
	sReq3.Host = "share.all-the.rest"
	for _, c := range cookies {
		sReq3.AddCookie(c)
	}
	sResp3, _, _ := readResp(http.DefaultClient.Do(sReq3))
	if sResp3.StatusCode != 404 {
		t.Fatalf("revoked share still served: %d", sResp3.StatusCode)
	}
}

func TestAdminOriginSandboxAndConfidentialCache(t *testing.T) {
	ts, _, token := setupTestServer(t)
	adminHost := "spaces.all-the.rest"
	resp, b := doReq(t, "POST", ts.URL+"/api/v1/projects", adminHost, token, map[string]any{
		"workspace_id": "photography", "slug": "confidential", "classification": "GREEN", "profile": "confidential",
	})
	if resp.StatusCode != 201 {
		t.Fatalf("create: %d %s", resp.StatusCode, b)
	}
	var pr core.Project
	_ = json.Unmarshal(b, &pr)
	_, b = doReq(t, "PUT", ts.URL+"/api/v1/projects/"+pr.ID+"/files", adminHost, token, map[string]any{
		"mode": "patch", "files": []any{map[string]any{"path": "index.html", "content": b64([]byte("<script>alert(1)</script>")), "mime": "text/html"}},
	})
	if !strings.Contains(string(b), "revision") {
		t.Fatalf("write: %s", b)
	}
	// Direct admin-origin file read must never execute script.
	fReq, _ := http.NewRequest("GET", ts.URL+"/api/v1/projects/"+pr.ID+"/files/content?path=index.html", nil)
	fReq.Host = adminHost
	fReq.Header.Set("Authorization", "Bearer "+token)
	fResp, _, _ := readResp(http.DefaultClient.Do(fReq))
	if fResp.StatusCode != 200 || fResp.Header.Get("Content-Disposition") == "" ||
		!strings.Contains(fResp.Header.Get("Content-Security-Policy"), "sandbox") ||
		fResp.Header.Get("Content-Type") != "application/octet-stream" {
		t.Fatalf("admin file delivery unsafe: %d %v", fResp.StatusCode, fResp.Header)
	}
	// One-time setup token cannot be replayed.
	setupResp, setupBody := doReq(t, "POST", ts.URL+"/api/v1/setup-link", adminHost, token, nil)
	if setupResp.StatusCode != 201 {
		t.Fatalf("setup link: %d %s", setupResp.StatusCode, setupBody)
	}
	var setup struct {
		SetupToken string `json:"setup_token"`
	}
	_ = json.Unmarshal(setupBody, &setup)
	redeemResp, redeemBody := doReq(t, "POST", ts.URL+"/auth/setup", adminHost, "", map[string]any{"token": setup.SetupToken, "name": "test-client"})
	if redeemResp.StatusCode != 201 {
		t.Fatalf("redeem: %d %s", redeemResp.StatusCode, redeemBody)
	}
	replayResp, _ := doReq(t, "POST", ts.URL+"/auth/setup", adminHost, "", map[string]any{"token": setup.SetupToken, "name": "replay"})
	if replayResp.StatusCode != 403 {
		t.Fatalf("replay accepted: %d", replayResp.StatusCode)
	}
	// Confidential publication must not be publicly cacheable.
	pubResp, pubBody := doReq(t, "POST", ts.URL+"/api/v1/projects/"+pr.ID+"/publish", adminHost, token, map[string]any{"confirm_classification": true})
	if pubResp.StatusCode != 200 {
		t.Fatalf("publish: %d %s", pubResp.StatusCode, pubBody)
	}
	delReq, _ := http.NewRequest("GET", ts.URL+"/confidential/", nil)
	delReq.Host = "publish.reisinger.pictures"
	delResp, _, _ := readResp(http.DefaultClient.Do(delReq))
	if delResp.StatusCode != 200 || !strings.Contains(delResp.Header.Get("Cache-Control"), "no-store") || !strings.Contains(delResp.Header.Get("X-Robots-Tag"), "noindex") {
		t.Fatalf("confidential cache/index headers: %d %v", delResp.StatusCode, delResp.Header)
	}
}

func TestOpenAPICoversAllRegisteredRoutes(t *testing.T) {
	spec := OpenAPISpec()
	for _, r := range registeredRoutes {
		if !strings.Contains(spec, "  "+r.Path+":") {
			t.Errorf("OpenAPI missing path %s", r.Path)
		}
	}
	if !strings.Contains(spec, "openapi: 3.1.0") {
		t.Fatal("missing OpenAPI version")
	}
}

func TestEmptyProjectsListReturnsJSONArray(t *testing.T) {
	ts, _, token := setupTestServer(t)
	resp, b := doReq(t, "GET", ts.URL+"/api/v1/projects", "spaces.all-the.rest", token, nil)
	if resp.StatusCode != 200 {
		t.Fatalf("list projects: %d %s", resp.StatusCode, b)
	}
	if strings.TrimSpace(string(b)) != "[]" {
		t.Fatalf("empty project list must be a JSON array, got %s", b)
	}
}

func TestPublishFrameAncestorsAllowlist(t *testing.T) {
	ts, _, token := setupTestServerWithConfig(t, func(cfg *config.Config) {
		for i := range cfg.Workspaces {
			if cfg.Workspaces[i].ID == "all-the-rest" {
				cfg.Workspaces[i].FrameAncestors = []string{"https://parent.example", "https://other.example"}
			}
		}
	})
	adminHost := "spaces.all-the.rest"

	resp, b := doReq(t, "POST", ts.URL+"/api/v1/projects", adminHost, token, map[string]any{
		"workspace_id": "all-the-rest", "slug": "embeddable", "title": "Embeddable", "classification": "GREEN",
	})
	if resp.StatusCode != 201 {
		t.Fatalf("create project: %d %s", resp.StatusCode, b)
	}
	var pr core.Project
	_ = json.Unmarshal(b, &pr)
	content := []byte("<h1>Embedded</h1>\n")
	resp, b = doReq(t, "PUT", ts.URL+"/api/v1/projects/"+pr.ID+"/files", adminHost, token, map[string]any{
		"mode": "patch", "files": []any{map[string]any{"path": "index.html", "content": b64(content), "mime": "text/html"}},
	})
	if resp.StatusCode != 200 {
		t.Fatalf("write files: %d %s", resp.StatusCode, b)
	}
	resp, b = doReq(t, "POST", ts.URL+"/api/v1/projects/"+pr.ID+"/publish", adminHost, token, map[string]any{"confirm_classification": true})
	if resp.StatusCode != 200 {
		t.Fatalf("publish: %d %s", resp.StatusCode, b)
	}

	pubReq, _ := http.NewRequest("GET", ts.URL+"/embeddable/", nil)
	pubReq.Host = "publish.all-the.rest"
	pubResp, pubBody, _ := readResp(http.DefaultClient.Do(pubReq))
	if pubResp.StatusCode != 200 || string(pubBody) != string(content) {
		t.Fatalf("public delivery: %d %q", pubResp.StatusCode, pubBody)
	}
	wantFrame := "frame-ancestors https://parent.example https://other.example"
	if !strings.Contains(pubResp.Header.Get("Content-Security-Policy"), wantFrame) {
		t.Fatalf("publish CSP missing allowlist %q: %v", wantFrame, pubResp.Header)
	}
	if pubResp.Header.Get("X-Frame-Options") != "" {
		t.Fatalf("publish X-Frame-Options must be omitted: %v", pubResp.Header)
	}

	// Share origin always denies framing, even for the same project.
	resp, b = doReq(t, "POST", ts.URL+"/api/v1/shares", adminHost, token, map[string]any{
		"project_id": pr.ID, "label": "unprotected", "confirm_classification": true,
	})
	if resp.StatusCode != 201 {
		t.Fatalf("create share: %d %s", resp.StatusCode, b)
	}
	var sh core.Share
	_ = json.Unmarshal(b, &sh)
	shareReq, _ := http.NewRequest("GET", ts.URL+"/"+sh.Token+"/", nil)
	shareReq.Host = "share.all-the.rest"
	shareResp, _, _ := readResp(http.DefaultClient.Do(shareReq))
	if shareResp.StatusCode != 200 {
		t.Fatalf("share delivery: %d", shareResp.StatusCode)
	}
	if shareResp.Header.Get("X-Frame-Options") != "DENY" || !strings.Contains(shareResp.Header.Get("Content-Security-Policy"), "frame-ancestors 'none'") {
		t.Fatalf("share framing must be denied: %v", shareResp.Header)
	}

	// Admin origin keeps DENY via hostRouter.
	adminResp, _ := doReq(t, "GET", ts.URL+"/readyz", adminHost, "", nil)
	if adminResp.Header.Get("X-Frame-Options") != "DENY" || !strings.Contains(adminResp.Header.Get("Content-Security-Policy"), "frame-ancestors 'none'") {
		t.Fatalf("admin framing must be denied: %v", adminResp.Header)
	}
}

func readResp(resp *http.Response, err error) (*http.Response, []byte, error) {
	if err != nil {
		return nil, nil, err
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	return resp, b, nil
}

func b64(b []byte) string { return base64.StdEncoding.EncodeToString(b) }

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}
