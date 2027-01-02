package httpapi

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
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
	srv := &Server{App: app}
	srv.MCP = mcp.Handler(app, srv.AuthenticateMCP)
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

func assertNoIndex(t *testing.T, resp *http.Response) {
	t.Helper()
	if got := resp.Header.Get("X-Robots-Tag"); got != "noindex, nofollow, noarchive" {
		t.Fatalf("%s %s: X-Robots-Tag=%q", resp.Request.Host, resp.Status, got)
	}
}

func TestNoIndexAcrossOrigins(t *testing.T) {
	ts, _, token := setupTestServer(t)
	for _, path := range []string{"/", "/readyz", "/auth/me", "/api/v1/projects", "/mcp", "/mcp/invalid", "/.well-known/oauth-authorization-server"} {
		t.Run(path, func(t *testing.T) {
			resp, _ := doReq(t, "GET", ts.URL+path, "spaces.all-the.rest", "", nil)
			assertNoIndex(t, resp)
		})
	}
	resp, _ := doReq(t, "POST", ts.URL+"/api/v1/setup-link", "spaces.all-the.rest", token, nil)
	if resp.StatusCode != 201 {
		t.Fatalf("setup: %s", resp.Status)
	}
	assertNoIndex(t, resp)
	for _, host := range []string{"unknown.example", "publish.all-the.rest", "share.all-the.rest"} {
		resp, _ := doReq(t, "GET", ts.URL+"/missing/", host, "", nil)
		if resp.StatusCode != 404 {
			t.Fatalf("%s: %s", host, resp.Status)
		}
		assertNoIndex(t, resp)
	}
}

func TestPublishFailsClosedOnPolicyErrors(t *testing.T) {
	for name, fault := range map[string]string{
		"project":        `ALTER TABLE projects RENAME COLUMN title TO unavailable`,
		"workspace":      `ALTER TABLE workspaces RENAME COLUMN classification_policy TO unavailable`,
		"classification": `UPDATE projects SET classification='RED'`,
	} {
		t.Run(name, func(t *testing.T) {
			ts, app, token := setupTestServer(t)
			admin, err := app.AuthenticateAPIKey(token)
			if err != nil {
				t.Fatal(err)
			}
			pr, err := app.CreateProject(admin, "all-the-rest", "policy", "Policy", "GREEN", "interactive", "")
			if err != nil {
				t.Fatal(err)
			}
			if _, _, err := app.WriteFiles(admin, pr.ID, "patch", []core.FileInput{{Path: "index.html", Content: []byte("public")}}, ""); err != nil {
				t.Fatal(err)
			}
			on := true
			if _, _, err := app.PublishProjectWithOptions(admin, pr.ID, "", true, &on); err != nil {
				t.Fatal(err)
			}
			const host = "publish.all-the.rest"
			resp, body := doReq(t, "GET", ts.URL+"/policy/", host, "", nil)
			if resp.StatusCode != 200 || string(body) != "public" || resp.Header.Get("X-Robots-Tag") != "" {
				t.Fatalf("opt-in: %s %s", resp.Status, body)
			}
			missing, notFound := doReq(t, "GET", ts.URL+"/policy/missing", host, "", nil)
			assertNoIndex(t, missing)
			req, err := http.NewRequest("GET", ts.URL+"/policy/", nil)
			if err != nil {
				t.Fatal(err)
			}
			req.Host = host
			req.Header.Set("Range", "bytes=999-")
			ranged, _, err := readResp(http.DefaultClient.Do(req))
			if err != nil || ranged.StatusCode != 416 {
				t.Fatalf("range: %v %v", ranged, err)
			}
			assertNoIndex(t, ranged)
			if _, err := app.DB.Exec(fault); err != nil {
				t.Fatal(err)
			}
			if _, err := app.ActiveDeployment(pr.WorkspaceID, pr.Slug); err != nil {
				t.Fatalf("fixture must still resolve active deployment: %v", err)
			}
			resp, body = doReq(t, "GET", ts.URL+"/policy/", host, "", nil)
			if resp.StatusCode != 404 || !bytes.Equal(body, notFound) || resp.Header.Get("ETag") != "" {
				t.Fatalf("policy error: %s %s", resp.Status, body)
			}
			assertNoIndex(t, resp)
		})
	}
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
	if !strings.Contains(resp.Header.Get("Content-Security-Policy"), "sandbox") || !strings.Contains(resp.Header.Get("Content-Security-Policy"), "script-src 'none'") {
		t.Fatalf("temp download must stay sandboxed on admin origin: %v", resp.Header)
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
	assertNoIndex(t, sResp)
	form := strings.NewReader("password=secret")
	authReq, _ := http.NewRequest("POST", ts.URL+"/share-auth/"+sh.Token, form)
	authReq.Host = "share.all-the.rest"
	authReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	aResp, _, _ := readResp(client.Do(authReq))
	if aResp.StatusCode != 303 {
		t.Fatalf("share auth: %d", aResp.StatusCode)
	}
	assertNoIndex(t, aResp)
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
	assertNoIndex(t, redeemResp)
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
	// Shares run the confidential profile like publish: same-origin scripts and
	// styles load, but the content stays private and unindexable.
	shareCSP := shareResp.Header.Get("Content-Security-Policy")
	if !strings.Contains(shareCSP, "script-src 'self';") || !strings.Contains(shareCSP, "style-src 'self' 'unsafe-inline'") || strings.Contains(shareCSP, "script-src 'none'") {
		t.Fatalf("share CSP must allow same-origin scripts/styles: %q", shareCSP)
	}
	if !strings.Contains(shareResp.Header.Get("Cache-Control"), "no-store") || !strings.Contains(shareResp.Header.Get("X-Robots-Tag"), "noindex") {
		t.Fatalf("share must stay no-store/noindex: %v", shareResp.Header)
	}

	// Admin origin keeps DENY via hostRouter.
	adminResp, _ := doReq(t, "GET", ts.URL+"/readyz", adminHost, "", nil)
	if adminResp.Header.Get("X-Frame-Options") != "DENY" || !strings.Contains(adminResp.Header.Get("Content-Security-Policy"), "frame-ancestors 'none'") {
		t.Fatalf("admin framing must be denied: %v", adminResp.Header)
	}
}

func TestPublishAllowIndexingOptIn(t *testing.T) {
	ts, app, token := setupTestServer(t)
	adminHost := "spaces.all-the.rest"
	publishHost := "publish.all-the.rest"

	resp, b := doReq(t, "POST", ts.URL+"/api/v1/projects", adminHost, token, map[string]any{
		"workspace_id": "all-the-rest", "slug": "indexing-demo", "title": "Indexing Demo", "classification": "GREEN",
	})
	if resp.StatusCode != 201 {
		t.Fatalf("create project: %d %s", resp.StatusCode, b)
	}
	var pr core.Project
	_ = json.Unmarshal(b, &pr)

	writeIndex := func(content string) {
		t.Helper()
		resp, b := doReq(t, "PUT", ts.URL+"/api/v1/projects/"+pr.ID+"/files", adminHost, token, map[string]any{
			"mode": "patch", "files": []any{map[string]any{"path": "index.html", "content": b64([]byte(content)), "mime": "text/html"}},
		})
		if resp.StatusCode != 200 {
			t.Fatalf("write files: %d %s", resp.StatusCode, b)
		}
	}
	writeIndex("<h1>indexing demo v1</h1>\n")

	publish := func(body map[string]any) (core.Deployment, []byte, int) {
		t.Helper()
		resp, b := doReq(t, "POST", ts.URL+"/api/v1/projects/"+pr.ID+"/publish", adminHost, token, body)
		if resp.StatusCode != 200 {
			return core.Deployment{}, b, resp.StatusCode
		}
		var out struct {
			Deployment core.Deployment `json:"deployment"`
			Snapshot   core.Snapshot   `json:"snapshot"`
		}
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatalf("decode publish response: %v (%s)", err, b)
		}
		return out.Deployment, b, resp.StatusCode
	}
	var validator string
	deliver := func() (*http.Response, []byte) {
		t.Helper()
		req, _ := http.NewRequest("GET", ts.URL+"/indexing-demo/", nil)
		req.Host = publishHost
		req.Header.Set("If-None-Match", validator)
		r, body, err := readResp(http.DefaultClient.Do(req))
		if err != nil {
			t.Fatal(err)
		}
		next := r.Header.Get("ETag")
		if next == "" || next == validator || !strings.Contains(r.Header.Get("Cache-Control"), "no-cache") {
			t.Fatalf("expected fresh validator and mandatory revalidation: %v", r.Header)
		}
		validator = next
		req.Header.Set("If-None-Match", validator)
		cached, _, err := readResp(http.DefaultClient.Do(req))
		if err != nil || cached.StatusCode != 304 || cached.Header.Get("X-Robots-Tag") != r.Header.Get("X-Robots-Tag") {
			t.Fatalf("unchanged policy: %v %v", cached, err)
		}
		return r, body
	}
	assertRobots := func(wantNoindex bool) []byte {
		t.Helper()
		r, body := deliver()
		if r.StatusCode != 200 {
			t.Fatalf("delivery: %d %s", r.StatusCode, body)
		}
		_, present := r.Header["X-Robots-Tag"]
		if wantNoindex {
			if !present || !strings.Contains(r.Header.Get("X-Robots-Tag"), "noindex") {
				t.Fatalf("expected noindex header, got %v", r.Header)
			}
		} else if present {
			t.Fatalf("expected X-Robots-Tag absent, got %q", r.Header.Get("X-Robots-Tag"))
		}
		return body
	}

	reject := func(raw string, want core.Deployment) {
		t.Helper()
		req, err := http.NewRequest("POST", ts.URL+"/api/v1/projects/"+pr.ID+"/publish", strings.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		req.Host = adminHost
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		r, body, err := readResp(http.DefaultClient.Do(req))
		if err != nil || r.StatusCode != 400 || !strings.Contains(string(body), "invalid_input") {
			t.Fatalf("publish %q: %v %s %v", raw, r, body, err)
		}
		deps, err := app.ListDeployments(core.Principal{IsAdmin: true, Scopes: map[string]bool{"projects:read": true}}, pr.ID)
		if err != nil || (want.ID == "" && len(deps) != 0) || (want.ID != "" && (len(deps) != 1 || deps[0] != want)) {
			t.Fatalf("publish %q changed deployment: %+v, want %+v (%v)", raw, deps, want, err)
		}
	}
	reject(`{"allow_indexing":true`, core.Deployment{})
	// A genuinely empty body retains the original no-options behavior.
	resp, b = doReq(t, "POST", ts.URL+"/api/v1/projects/"+pr.ID+"/publish", adminHost, token, nil)
	if resp.StatusCode != 200 {
		t.Fatalf("empty publish: %d %s", resp.StatusCode, b)
	}
	dep, _, status := publish(map[string]any{"confirm_classification": true})
	if status != 200 {
		t.Fatalf("initial publish: %d", status)
	}
	if dep.AllowIndexing {
		t.Fatalf("initial deployment must default allow_indexing=false: %+v", dep)
	}
	assertRobots(true)
	firstID := dep.ID

	// Identity republish with explicit opt-in updates the active row in place.
	dep, _, status = publish(map[string]any{"confirm_classification": true, "allow_indexing": true})
	if status != 200 {
		t.Fatalf("opt-in publish: %d", status)
	}
	if !dep.AllowIndexing {
		t.Fatalf("opt-in deployment must show allow_indexing=true: %+v", dep)
	}
	if dep.ID != firstID {
		t.Fatalf("identity opt-in must update in place, got new deployment %s (was %s)", dep.ID, firstID)
	}
	assertRobots(false)
	reject(`{"allow_indexing":false,"slug":42}`, dep)

	// Publishing changed content without the field inherits the opt-in.
	writeIndex("<h1>indexing demo v2</h1>\n")
	for _, raw := range []string{
		" ", "null", "[]", `{"allow_indexing":fal`, `{"allow_indexing":"false"}`,
		`{"allow_indexing":null}`, `{"allow_indexing":false} {}`, `{} junk`,
		`{"allow_indexing":false,"allow_indexing":true}`, `{"allow_indxing":false}`,
		`{"confirm_classification":1}`,
	} {
		reject(raw, dep)
	}
	dep, _, status = publish(map[string]any{"confirm_classification": true})
	if status != 200 {
		t.Fatalf("inherited publish: %d", status)
	}
	if !dep.AllowIndexing {
		t.Fatalf("inherited deployment must keep allow_indexing=true: %+v", dep)
	}
	if body := assertRobots(false); string(body) != "<h1>indexing demo v2</h1>\n" {
		t.Fatalf("inherited delivery body: %q", body)
	}

	// Explicit opt-out restores noindex (identity publish on unchanged v2).
	dep, _, status = publish(map[string]any{"confirm_classification": true, "allow_indexing": false})
	if status != 200 {
		t.Fatalf("opt-out publish: %d", status)
	}
	if dep.AllowIndexing {
		t.Fatalf("opt-out deployment must show allow_indexing=false: %+v", dep)
	}
	assertRobots(true)

	// Negative: confidential workspace (photography) must reject allow_indexing=true.
	resp, b = doReq(t, "POST", ts.URL+"/api/v1/projects", adminHost, token, map[string]any{
		"workspace_id": "photography", "slug": "confidential-index", "classification": "GREEN", "profile": "confidential",
	})
	if resp.StatusCode != 201 {
		t.Fatalf("create confidential project: %d %s", resp.StatusCode, b)
	}
	var cpr core.Project
	_ = json.Unmarshal(b, &cpr)
	resp, b = doReq(t, "PUT", ts.URL+"/api/v1/projects/"+cpr.ID+"/files", adminHost, token, map[string]any{
		"mode": "patch", "files": []any{map[string]any{"path": "index.html", "content": b64([]byte("<h1>secret</h1>\n")), "mime": "text/html"}},
	})
	if resp.StatusCode != 200 {
		t.Fatalf("write confidential files: %d %s", resp.StatusCode, b)
	}
	resp, b = doReq(t, "POST", ts.URL+"/api/v1/projects/"+cpr.ID+"/publish", adminHost, token, map[string]any{
		"confirm_classification": true, "allow_indexing": true,
	})
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(b), "invalid_input") {
		t.Fatalf("confidential opt-in must be 400 invalid_input, got %d %s", resp.StatusCode, b)
	}
	var n int
	if err := app.DB.QueryRow(`SELECT COUNT(*) FROM deployments WHERE project_id=?`, cpr.ID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("confidential opt-in must not create a deployment, count=%d", n)
	}
	req, _ := http.NewRequest("GET", ts.URL+"/confidential-index/", nil)
	req.Host = "publish.reisinger.pictures"
	r, _, _ := readResp(http.DefaultClient.Do(req))
	if r.StatusCode != 404 {
		t.Fatalf("confidential opt-in must not activate a deployment, delivery=%d", r.StatusCode)
	}
}

// doSessionReq issues a browser-session request (cookie + CSRF), the only
// credential class allowed to reveal MCP URL secrets.
func doSessionReq(t *testing.T, method, url, host string, sess core.Session, body any) (*http.Response, []byte) {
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
	req.Host = host
	req.AddCookie(&http.Cookie{Name: "spaces_session", Value: sess.Token})
	req.Header.Set("X-CSRF-Token", sess.CSRF)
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

func TestMCPKeyURLRevealAuditAndRateLimit(t *testing.T) {
	ts, app, initialToken := setupTestServer(t)
	adminHost := "spaces.all-the.rest"

	// Create returns both raw key and full random MCP URL.
	resp, b := doReq(t, "POST", ts.URL+"/api/v1/keys", adminHost, initialToken, map[string]any{
		"name": "chatgpt", "scopes": []string{"projects:read", "files:read"},
	})
	if resp.StatusCode != 201 {
		t.Fatalf("create key: %d %s", resp.StatusCode, b)
	}
	var created core.APIKey
	if err := json.Unmarshal(b, &created); err != nil {
		t.Fatal(err)
	}
	if len(created.Key) != 64 || !created.SecretAvailable ||
		!strings.HasSuffix(created.URL, "/mcp/"+created.Key) {
		t.Fatalf("create response missing secret URL: %s", b)
	}
	if !strings.Contains(resp.Header.Get("Cache-Control"), "no-store") {
		t.Fatalf("create response cacheable: %v", resp.Header)
	}

	// List exposes only secret_available, never raw key/ciphertext/hash.
	resp, b = doReq(t, "GET", ts.URL+"/api/v1/keys", adminHost, initialToken, nil)
	if resp.StatusCode != 200 {
		t.Fatalf("list keys: %d %s", resp.StatusCode, b)
	}
	if strings.Contains(string(b), created.Key) || strings.Contains(string(b), "v1:") ||
		strings.Contains(string(b), core.HashToken(created.Key)) {
		t.Fatalf("list leaked secret material: %s", b)
	}
	var listed []core.APIKey
	_ = json.Unmarshal(b, &listed)
	found := false
	for _, k := range listed {
		if k.ID == created.ID {
			found = true
			if !k.SecretAvailable || k.Key != "" || k.URL != "" {
				t.Fatalf("listed key fields: %+v", k)
			}
		}
	}
	if !found {
		t.Fatalf("created key missing from list: %s", b)
	}

	sess, err := app.StartSession("usr_admin")
	if err != nil {
		t.Fatal(err)
	}
	// Delegated credentials must never reveal secrets, not even admin-scoped
	// MCP keys or read-only keys of the same user (privilege escalation).
	resp, b = doReq(t, "POST", ts.URL+"/api/v1/keys/"+created.ID+"/secret", adminHost, initialToken, nil)
	if resp.StatusCode != 404 || strings.Contains(string(b), created.Key) {
		t.Fatalf("admin MCP key reveal must be refused: %d %s", resp.StatusCode, b)
	}
	readonly, err := app.CreateAPIKey(core.Principal{UserID: "usr_admin", IsAdmin: true, Scopes: map[string]bool{"admin": true}}, "usr_admin", "readonly", []string{"projects:read"}, "")
	if err != nil {
		t.Fatal(err)
	}
	resp, b = doReq(t, "POST", ts.URL+"/api/v1/keys/"+created.ID+"/secret", adminHost, readonly.Key, nil)
	if resp.StatusCode != 404 || strings.Contains(string(b), created.Key) {
		t.Fatalf("readonly MCP key reveal must be refused: %d %s", resp.StatusCode, b)
	}

	// Audited reveal returns URL/secret with no-store and increments count.
	resp, b = doSessionReq(t, "POST", ts.URL+"/api/v1/keys/"+created.ID+"/secret", adminHost, sess, nil)
	if resp.StatusCode != 200 || !strings.Contains(resp.Header.Get("Cache-Control"), "no-store") {
		t.Fatalf("reveal: %d %v %s", resp.StatusCode, resp.Header, b)
	}
	var reveal struct {
		KeyID       string `json:"key_id"`
		Secret      string `json:"secret"`
		URL         string `json:"url"`
		RevealedAt  string `json:"revealed_at"`
		RevealCount int    `json:"reveal_count"`
	}
	if err := json.Unmarshal(b, &reveal); err != nil {
		t.Fatal(err)
	}
	if reveal.KeyID != created.ID || reveal.Secret != created.Key || reveal.URL != created.URL ||
		reveal.RevealCount != 1 || reveal.RevealedAt == "" {
		t.Fatalf("reveal body: %s", b)
	}
	var audits int
	if err := app.DB.QueryRow(`SELECT COUNT(*) FROM mcp_key_reveals WHERE key_id=?`, created.ID).Scan(&audits); err != nil || audits != 1 {
		t.Fatalf("audit row: %d %v", audits, err)
	}

	// Legacy/non-revealable keys hide existence with 404.
	legacy := core.NewToken()
	if _, err := app.DB.Exec(`INSERT INTO mcp_keys(id,user_id,name,key_hash,secret_ciphertext,scopes_json,expires_at,revoked_at,last_used_at,created_at)
		VALUES('key_legacy','usr_admin','legacy',?,'','["projects:read"]','','','','2026-01-01T00:00:00.000000000Z')`, core.HashToken(legacy)); err != nil {
		t.Fatal(err)
	}
	resp, _ = doSessionReq(t, "POST", ts.URL+"/api/v1/keys/key_legacy/secret", adminHost, sess, nil)
	if resp.StatusCode != 404 {
		t.Fatalf("legacy reveal status: %d", resp.StatusCode)
	}

	// Reveal is rate-limited per user/key (10/min) and advertises Retry-After.
	for i := 0; i < 9; i++ {
		resp, b = doSessionReq(t, "POST", ts.URL+"/api/v1/keys/"+created.ID+"/secret", adminHost, sess, nil)
		if resp.StatusCode != 200 {
			t.Fatalf("reveal %d: %d %s", i+2, resp.StatusCode, b)
		}
	}
	resp, b = doSessionReq(t, "POST", ts.URL+"/api/v1/keys/"+created.ID+"/secret", adminHost, sess, nil)
	if resp.StatusCode != 429 || resp.Header.Get("Retry-After") != "60" || !strings.Contains(string(b), "rate_limited") {
		t.Fatalf("rate limit: %d %v %s", resp.StatusCode, resp.Header, b)
	}

	// Revoke makes the key unrevealable.
	resp, b = doReq(t, "DELETE", ts.URL+"/api/v1/keys/"+created.ID, adminHost, initialToken, nil)
	if resp.StatusCode != 200 {
		t.Fatalf("revoke: %d %s", resp.StatusCode, b)
	}
	resp, _ = doSessionReq(t, "POST", ts.URL+"/api/v1/keys/"+created.ID+"/secret", adminHost, sess, nil)
	if resp.StatusCode != 404 {
		t.Fatalf("revoked reveal status: %d", resp.StatusCode)
	}
}

func TestOAuthAuthorizePostAcceptsNullOriginWithValidCSRF(t *testing.T) {
	ts, app, _ := setupTestServer(t)
	adminHost := "spaces.all-the.rest"
	sess, err := app.StartSession("usr_admin")
	if err != nil {
		t.Fatal(err)
	}
	client, err := app.RegisterOAuthClient("ChatGPT", []string{"https://chatgpt.com/cb"}, []string{"projects:read"})
	if err != nil {
		t.Fatal(err)
	}
	form := url.Values{
		"client_id":      {client.ClientID},
		"redirect_uri":   {"https://chatgpt.com/cb"},
		"code_challenge": {base64.RawURLEncoding.EncodeToString(make([]byte, 32))},
		"scope":          {"projects:read"},
		"state":          {"oauth-state"},
		"csrf_token":     {sess.CSRF},
	}
	post := func(origin, csrf string) *http.Response {
		body := url.Values{}
		for k, v := range form {
			body[k] = append([]string(nil), v...)
		}
		if csrf == "" {
			body.Del("csrf_token")
		} else {
			body.Set("csrf_token", csrf)
		}
		req, err := http.NewRequest("POST", ts.URL+"/oauth/authorize", strings.NewReader(body.Encode()))
		if err != nil {
			t.Fatal(err)
		}
		req.Host = adminHost
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		req.AddCookie(&http.Cookie{Name: "spaces_session", Value: sess.Token})
		c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		resp, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp
	}
	// Real cross-origin Origin and missing CSRF remain forbidden.
	if r := post("https://evil.example", sess.CSRF); r.StatusCode != 403 {
		t.Fatalf("cross-origin OAuth POST accepted: %d", r.StatusCode)
	}
	if r := post("null", ""); r.StatusCode != 403 {
		t.Fatalf("OAuth POST without CSRF accepted: %d", r.StatusCode)
	}
	// Referrer-Policy: no-referrer makes browsers submit Origin: null; valid CSRF
	// must allow the consent form to complete.
	r := post("null", sess.CSRF)
	if r.StatusCode != 302 {
		t.Fatalf("Origin: null OAuth POST: %d", r.StatusCode)
	}
	// The Origin: null allowance is scoped to the OAuth authorize POST; a
	// normal mutating API route must still reject opaque origins.
	nullReq, err := http.NewRequest("POST", ts.URL+"/api/v1/keys", strings.NewReader(`{"name":"x","scopes":["projects:read"]}`))
	if err != nil {
		t.Fatal(err)
	}
	nullReq.Host = adminHost
	nullReq.Header.Set("Content-Type", "application/json")
	nullReq.Header.Set("Origin", "null")
	nullReq.Header.Set("X-CSRF-Token", sess.CSRF)
	nullReq.AddCookie(&http.Cookie{Name: "spaces_session", Value: sess.Token})
	nullResp, err := http.DefaultClient.Do(nullReq)
	if err != nil {
		t.Fatal(err)
	}
	nullResp.Body.Close()
	if nullResp.StatusCode != 403 {
		t.Fatalf("Origin: null on /api/v1/keys accepted: %d", nullResp.StatusCode)
	}
	loc := r.Header.Get("Location")
	if !strings.HasPrefix(loc, "https://chatgpt.com/cb?") || !strings.Contains(loc, "code=") || !strings.Contains(loc, "state=oauth-state") {
		t.Fatalf("OAuth redirect missing code/state: %q", loc)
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
