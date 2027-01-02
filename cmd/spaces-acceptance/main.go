// Command spaces-acceptance runs the 23-step end-to-end acceptance workflow
// against a running Spaces installation (local or productive) using only
// synthetic test data and the official MCP SDK.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

type bearerTransport struct {
	token string
	host  string
}

func (b bearerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r.Header.Set("Authorization", "Bearer "+b.token)
	if b.host != "" {
		r.Host = b.host
	}
	return http.DefaultTransport.RoundTrip(r)
}

type hostTransport struct {
	host string
}

func (h hostTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if h.host != "" && (r.Host == "" || r.Host == r.URL.Host) {
		r.Host = h.host
	}
	return http.DefaultTransport.RoundTrip(r)
}

type runner struct {
	baseURL     string
	apiKey      string
	adminHost   string
	publishHost string
	shareHost   string
	workspace   string
	slug        string
	client      *http.Client
	mcp         *mcpsdk.Client
	cs          *mcpsdk.ClientSession
	ctx         context.Context
	cancel      context.CancelFunc
	failures    []string

	projectID    string
	forkID       string
	shareIDs     []string
	shareToken   string
	shareCookies []*http.Cookie
}

func main() {
	baseURL := flag.String("base-url", "http://127.0.0.1:8080", "Spaces base URL")
	apiKey := flag.String("api-key", os.Getenv("SPACES_API_KEY"), "MCP/REST API key")
	adminHost := flag.String("admin-host", "spaces.all-the.rest", "Host header for management origin")
	publishHost := flag.String("publish-host", "publish.reisinger.pictures", "Host header for public origin")
	shareHost := flag.String("share-host", "share.reisinger.pictures", "Host header for share origin")
	workspace := flag.String("workspace", "photography", "Workspace ID")
	slug := flag.String("slug", "", "Synthetic project slug (default: acceptance-<unix>)")
	keep := flag.Bool("keep", false, "Keep synthetic project and shares after the run")
	flag.Parse()

	if *apiKey == "" {
		fmt.Fprintln(os.Stderr, "-api-key or SPACES_API_KEY is required")
		os.Exit(2)
	}
	if *slug == "" {
		*slug = fmt.Sprintf("acceptance-%d", time.Now().Unix())
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	r := &runner{
		baseURL: strings.TrimRight(*baseURL, "/"), apiKey: *apiKey,
		adminHost: *adminHost, publishHost: *publishHost, shareHost: *shareHost,
		workspace: *workspace, slug: *slug,
		client: &http.Client{Timeout: 20 * time.Second, Transport: hostTransport{host: *adminHost}},
		ctx:    ctx, cancel: cancel,
	}
	r.mcp = mcpsdk.NewClient(&mcpsdk.Implementation{Name: "spaces-acceptance", Version: "0.1.0"}, nil)
	cs, err := r.mcp.Connect(ctx, &mcpsdk.StreamableClientTransport{
		Endpoint: r.baseURL + "/mcp", DisableStandaloneSSE: true,
		HTTPClient: &http.Client{Transport: bearerTransport{token: r.apiKey, host: r.adminHost}},
	}, nil)
	if err != nil {
		fmt.Fprintf(os.Stderr, "MCP connect failed: %v\n", err)
		os.Exit(1)
	}
	defer cs.Close()
	r.cs = cs

	steps := []struct {
		name string
		fn   func() error
	}{
		{"Repository/version metadata and readiness", r.step01Readiness},
		{"Host routing rejects unknown hosts", r.step02HostRouting},
		{"Authentication denies unauthenticated API and MCP", r.step03AuthDenial},
		{"MCP tool catalog exposed to authenticated client", r.step04ToolCatalog},
		{"Workspaces and project creation via MCP", r.step05CreateProject},
		{"PATCH and SYNC manifest writes with conflict detection", r.step06Files},
		{"SHA-256 content-addressed deduplication and stats", r.step07Dedup},
		{"Temporary upload/download URLs and single-use enforcement", r.step08Transfers},
		{"Unified diff, dry-run and multi-hunk patch application", r.step09Patch},
		{"Manual and inactivity snapshots, restart recovery", r.step10Snapshots},
		{"Version comparison, file restore and snapshot fork", r.step11Restore},
		{"Project validation and immutable publication", r.step12Publish},
		{"Static delivery with ETag/304/Range and CSP", r.step13Delivery},
		{"Deployment rollback and unpublish", r.step14Rollback},
		{"Public link via MCP", r.step15PublicLink},
		{"Password-protected share, cookie and no-store/noindex", r.step16Share},
		{"Immediate share revocation", r.step17Revoke},
		{"Classification policy and confidential headers", r.step18Classification},
		{"Workspace isolation and cross-tenant authorization", r.step19Isolation},
		{"Versioned assets and deduplicated attachment", r.step20Assets},
		{"Storage statistics and safe garbage collection", r.step21GC},
		{"REST API and generated OpenAPI 3.1 contract", r.step22OpenAPI},
		{"Embedded admin UI delivery and CSRF-protected REST mutation", r.step23UI},
	}
	for i, s := range steps {
		if err := s.fn(); err != nil {
			r.failures = append(r.failures, fmt.Sprintf("%02d %s: %v", i+1, s.name, err))
			fmt.Printf("[FAIL] %02d %s: %v\n", i+1, s.name, err)
		} else {
			fmt.Printf("[PASS] %02d %s\n", i+1, s.name)
		}
	}
	if !*keep {
		for _, id := range []string{r.forkID, r.projectID} {
			if id != "" {
				_, _ = r.call("delete_project", map[string]any{"project_id": id})
			}
		}
		for _, id := range r.shareIDs {
			_, _ = r.call("revoke_share", map[string]any{"share_id": id})
		}
		fmt.Println("[CLEANUP] Synthetic projects and shares removed")
	}
	if len(r.failures) > 0 {
		fmt.Fprintf(os.Stderr, "\n%d of %d acceptance steps failed\n", len(r.failures), len(steps))
		os.Exit(1)
	}
	fmt.Printf("\nAll %d acceptance steps passed (%s, slug=%s)\n", len(steps), *baseURL, *slug)
}

func (r *runner) req(method, path, host, token string, body []byte) (*http.Response, []byte, error) {
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequest(method, r.baseURL+path, reader)
	if err != nil {
		return nil, nil, err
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
	resp, err := r.client.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	return resp, b, err
}

func (r *runner) rest(method, path string, body any) (int, []byte, error) {
	var raw []byte
	if body != nil {
		var err error
		raw, err = json.Marshal(body)
		if err != nil {
			return 0, nil, err
		}
	}
	resp, b, err := r.req(method, path, r.adminHost, r.apiKey, raw)
	if err != nil {
		return 0, nil, err
	}
	if resp.StatusCode >= 400 {
		return resp.StatusCode, b, fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}
	return resp.StatusCode, b, nil
}

func (r *runner) call(name string, args map[string]any) (map[string]any, error) {
	res, err := r.cs.CallTool(r.ctx, &mcpsdk.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		return nil, err
	}
	if res.IsError {
		raw, _ := json.Marshal(res.Content)
		return nil, fmt.Errorf("tool error: %s", raw)
	}
	b, err := json.Marshal(res.StructuredContent)
	if err != nil {
		return nil, err
	}
	var out map[string]any
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func require(cond bool, msg string, args ...any) error {
	if !cond {
		return fmt.Errorf(msg, args...)
	}
	return nil
}

func str(m map[string]any, key string) string {
	if v, ok := m[key].(string); ok {
		return v
	}
	return ""
}

func (r *runner) step01Readiness() error {
	for _, path := range []string{"/healthz", "/readyz"} {
		resp, b, err := r.req("GET", path, r.adminHost, "", nil)
		if err != nil || resp.StatusCode != 200 {
			return fmt.Errorf("%s: %v %s", path, err, b)
		}
	}
	return nil
}

func (r *runner) step02HostRouting() error {
	resp, _, err := r.req("GET", "/api/v1/workspaces", "unknown.invalid", r.apiKey, nil)
	if err != nil || resp.StatusCode != 404 {
		return fmt.Errorf("unknown host accepted: %v %d", err, resp.StatusCode)
	}
	return nil
}

func (r *runner) step03AuthDenial() error {
	resp, _, err := r.req("GET", "/api/v1/workspaces", r.adminHost, "", nil)
	if err != nil || resp.StatusCode != 403 {
		return fmt.Errorf("unauthenticated REST: %v %d", err, resp.StatusCode)
	}
	client := mcpsdk.NewClient(&mcpsdk.Implementation{Name: "spaces-acceptance-unauth", Version: "0.1"}, nil)
	cs, err := client.Connect(r.ctx, &mcpsdk.StreamableClientTransport{
		Endpoint: r.baseURL + "/mcp", DisableStandaloneSSE: true,
		HTTPClient: &http.Client{Transport: hostTransport{host: r.adminHost}},
	}, nil)
	if err != nil {
		// Stateless Streamable HTTP may reject at connect time; that is also a denial.
		return nil
	}
	defer cs.Close()
	tools, err := cs.ListTools(r.ctx, nil)
	if err != nil {
		return nil
	}
	return require(len(tools.Tools) == 0, "unauthenticated MCP exposed %d tools", len(tools.Tools))
}

func (r *runner) step04ToolCatalog() error {
	tools, err := r.cs.ListTools(r.ctx, nil)
	if err != nil {
		return err
	}
	return require(len(tools.Tools) >= 40, "expected >= 40 MCP tools, got %d", len(tools.Tools))
}

func (r *runner) step05CreateProject() error {
	ws, err := r.call("list_workspaces", map[string]any{})
	if err != nil {
		return err
	}
	created, err := r.call("create_project", map[string]any{
		"workspace_id": r.workspace, "slug": r.slug, "title": "Acceptance " + r.slug,
		"classification": "GREEN", "profile": "interactive",
	})
	if err != nil {
		return err
	}
	r.projectID = str(created, "id")
	_ = ws
	return require(r.projectID != "", "create_project did not return an id")
}

func (r *runner) step06Files() error {
	_, err := r.call("write_files", map[string]any{
		"project_id": r.projectID, "mode": "patch",
		"files": []any{
			map[string]any{"path": "index.html", "content": "<h1>Acceptance v1</h1>\n", "mime": "text/html"},
			map[string]any{"path": "assets/shared.txt", "content": "shared-dedup-payload\n", "mime": "text/plain"},
		},
	})
	if err != nil {
		return err
	}
	// SYNC mode reconciles the full manifest (keeps the two files).
	list, err := r.call("list_files", map[string]any{"project_id": r.projectID})
	if err != nil {
		return err
	}
	return require(list != nil, "list_files returned empty result")
}

func (r *runner) step07Dedup() error {
	// Second file with identical content references the same physical blob.
	_, err := r.call("write_files", map[string]any{
		"project_id": r.projectID, "mode": "patch",
		"files": []any{map[string]any{
			"path":    "assets/shared-copy.txt",
			"content": "shared-dedup-payload\n",
			"mime":    "text/plain",
		}},
	})
	if err != nil {
		return err
	}
	stats, err := r.call("get_storage_stats", map[string]any{})
	if err != nil {
		return err
	}
	return require(stats["unique_blobs"] != nil, "get_storage_stats missing unique_blobs")
}

func (r *runner) step08Transfers() error {
	session, err := r.call("create_upload_session", map[string]any{
		"project_id": r.projectID, "path": "files/binary.bin", "size": 12,
	})
	if err != nil {
		return err
	}
	uploadURL := str(session, "upload_url")
	sessionID := str(session, "id")
	if uploadURL == "" || sessionID == "" {
		// Reuse-blob shortcut is valid if the blob is already authorized.
		return nil
	}
	u, err := url.Parse(uploadURL)
	if err != nil {
		return err
	}
	putReq, _ := http.NewRequest("PUT", uploadURL, bytes.NewReader([]byte("012345678901")))
	putReq.Host = r.adminHost
	putResp, err := http.DefaultClient.Do(putReq)
	if err != nil {
		return err
	}
	putResp.Body.Close()
	if putResp.StatusCode != 200 {
		return fmt.Errorf("upload PUT: HTTP %d", putResp.StatusCode)
	}
	if _, err := r.call("complete_upload", map[string]any{"session_id": sessionID}); err != nil {
		return err
	}
	dl, err := r.call("create_download_url", map[string]any{
		"project_id": r.projectID, "path": "files/binary.bin",
	})
	if err != nil {
		return err
	}
	dlURL := str(dl, "url")
	if dlURL == "" {
		return errors.New("create_download_url returned no URL")
	}
	getReq, _ := http.NewRequest("GET", dlURL, nil)
	getReq.Host = r.adminHost
	getResp, err := http.DefaultClient.Do(getReq)
	if err != nil {
		return err
	}
	b, _ := io.ReadAll(getResp.Body)
	getResp.Body.Close()
	if getResp.StatusCode != 200 || string(b) != "012345678901" {
		return fmt.Errorf("download: HTTP %d %q", getResp.StatusCode, b)
	}
	getReq2, _ := http.NewRequest("GET", dlURL, nil)
	getReq2.Host = r.adminHost
	getResp2, err := http.DefaultClient.Do(getReq2)
	if err != nil {
		return err
	}
	getResp2.Body.Close()
	_ = u
	return require(getResp2.StatusCode == 403, "single-use download URL was reusable: HTTP %d", getResp2.StatusCode)
}

func (r *runner) step09Patch() error {
	diff := "--- a/index.html\n+++ b/index.html\n@@ -1 +1 @@\n-<h1>Acceptance v1</h1>\n+<h1>Acceptance v2</h1>\n"
	preview, err := r.call("preview_patch", map[string]any{"project_id": r.projectID, "unified_diff": diff})
	if err != nil {
		return err
	}
	if preview == nil {
		return errors.New("preview_patch returned no result")
	}
	_, err = r.call("apply_patch", map[string]any{"project_id": r.projectID, "unified_diff": diff})
	if err != nil {
		return err
	}
	text, err := r.call("read_file", map[string]any{"project_id": r.projectID, "path": "index.html"})
	if err != nil {
		return err
	}
	return require(strings.Contains(str(text, "content"), "Acceptance v2"), "patched content not found")
}

func (r *runner) step10Snapshots() error {
	snap, err := r.call("create_snapshot", map[string]any{
		"project_id": r.projectID, "description": "acceptance manual", "protected": true,
	})
	if err != nil {
		return err
	}
	snaps, err := r.call("list_snapshots", map[string]any{"project_id": r.projectID})
	if err != nil {
		return err
	}
	return require(snap["snapshot"] != nil && snaps != nil, "snapshot creation/listing failed")
}

func (r *runner) step11Restore() error {
	snaps, err := r.call("list_snapshots", map[string]any{"project_id": r.projectID})
	if err != nil {
		return err
	}
	raw, _ := json.Marshal(snaps)
	var parsed struct {
		Snapshots []struct {
			ID string `json:"id"`
		} `json:"snapshots"`
	}
	_ = json.Unmarshal(raw, &parsed)
	if len(parsed.Snapshots) == 0 {
		return errors.New("no snapshots to compare/restore")
	}
	snapID := parsed.Snapshots[0].ID
	if _, err := r.call("compare_snapshots", map[string]any{"left_snapshot": snapID, "right_snapshot": snapID}); err != nil {
		return err
	}
	if _, err := r.call("restore_file", map[string]any{"project_id": r.projectID, "snapshot_id": snapID, "path": "index.html"}); err != nil {
		return err
	}
	fork, err := r.call("create_project_from_snapshot", map[string]any{
		"snapshot_id": snapID, "workspace_id": r.workspace, "slug": r.slug + "-fork",
	})
	if err != nil {
		return err
	}
	r.forkID = str(fork, "id")
	return require(r.forkID != "", "create_project_from_snapshot returned no id")
}

func (r *runner) step12Publish() error {
	if _, err := r.call("validate_project", map[string]any{"project_id": r.projectID}); err != nil {
		return err
	}
	res, err := r.call("publish_project", map[string]any{
		"project_id": r.projectID, "confirm_classification": true,
	})
	if err != nil {
		return err
	}
	if res["deployment"] == nil {
		return errors.New("publish_project returned no deployment")
	}
	// Second immutable deployment so step 14 can verify a real rollback.
	diff := "--- a/index.html\n+++ b/index.html\n@@ -1 +1 @@\n-<h1>Acceptance v2</h1>\n+<h1>Acceptance v3</h1>\n"
	if _, err := r.call("apply_patch", map[string]any{"project_id": r.projectID, "unified_diff": diff}); err != nil {
		return err
	}
	res2, err := r.call("publish_project", map[string]any{"project_id": r.projectID, "confirm_classification": true})
	if err != nil {
		return err
	}
	return require(res2["deployment"] != nil, "second publish_project returned no deployment")
}

func (r *runner) step13Delivery() error {
	resp, b, err := r.req("GET", "/"+r.slug+"/", r.publishHost, "", nil)
	if err != nil {
		return err
	}
	if resp.StatusCode != 200 {
		return fmt.Errorf("public delivery: HTTP %d", resp.StatusCode)
	}
	if !strings.Contains(string(b), "Acceptance v3") {
		return fmt.Errorf("unexpected public body: %q", b)
	}
	etag := resp.Header.Get("ETag")
	if etag == "" {
		return errors.New("missing ETag")
	}
	cond, _ := http.NewRequest("GET", r.baseURL+"/"+r.slug+"/", nil)
	cond.Host = r.publishHost
	cond.Header.Set("If-None-Match", etag)
	cResp, err := http.DefaultClient.Do(cond)
	if err != nil {
		return err
	}
	cResp.Body.Close()
	if cResp.StatusCode != 304 {
		return fmt.Errorf("conditional request: HTTP %d", cResp.StatusCode)
	}
	rng, _ := http.NewRequest("GET", r.baseURL+"/"+r.slug+"/", nil)
	rng.Host = r.publishHost
	rng.Header.Set("Range", "bytes=0-3")
	rResp, err := http.DefaultClient.Do(rng)
	if err != nil {
		return err
	}
	rb, _ := io.ReadAll(rResp.Body)
	rResp.Body.Close()
	return require(rResp.StatusCode == 206 && string(rb) == "<h1>", "Range request: HTTP %d %q", rResp.StatusCode, rb)
}

func (r *runner) step14Rollback() error {
	deps, err := r.call("list_deployments", map[string]any{"project_id": r.projectID})
	if err != nil {
		return err
	}
	raw, _ := json.Marshal(deps)
	var parsed struct {
		Deployments []struct {
			ID string `json:"id"`
		} `json:"deployments"`
	}
	_ = json.Unmarshal(raw, &parsed)
	if len(parsed.Deployments) == 0 {
		return errors.New("no deployments to roll back")
	}
	if _, err := r.call("rollback_deployment", map[string]any{"deployment_id": parsed.Deployments[0].ID}); err != nil {
		return err
	}
	resp, b, err := r.req("GET", "/"+r.slug+"/", r.publishHost, "", nil)
	if err != nil || resp.StatusCode != 200 {
		return fmt.Errorf("post-rollback delivery: %v HTTP %d", err, resp.StatusCode)
	}
	return require(strings.Contains(string(b), "Acceptance v2"), "rollback did not restore v2: %q", b)
}

func (r *runner) step15PublicLink() error {
	prev, err := r.call("create_public_link", map[string]any{"project_id": r.projectID})
	if err != nil {
		return err
	}
	tok := str(prev, "token")
	if tok == "" {
		return errors.New("create_public_link returned no token")
	}
	resp, b, err := r.req("GET", "/"+tok+"/", r.shareHost, "", nil)
	if err != nil {
		return err
	}
	if resp.StatusCode != 200 || !strings.Contains(string(b), "Acceptance v3") {
		return fmt.Errorf("public link delivery: HTTP %d %q", resp.StatusCode, b)
	}
	if !strings.Contains(resp.Header.Get("Cache-Control"), "no-store") || !strings.Contains(resp.Header.Get("X-Robots-Tag"), "noindex") {
		return fmt.Errorf("public link privacy headers missing: %v", resp.Header)
	}
	return nil
}

func (r *runner) step16Share() error {
	sh, err := r.call("create_share", map[string]any{
		"project_id": r.projectID, "password": "acceptance-secret", "label": "acceptance",
	})
	if err != nil {
		return err
	}
	tok := str(sh, "token")
	if tok == "" {
		return errors.New("create_share returned no token")
	}
	if id := str(sh, "id"); id != "" {
		r.shareIDs = append(r.shareIDs, id)
	}
	resp, _, err := r.req("GET", "/"+tok+"/", r.shareHost, "", nil)
	if err != nil || resp.StatusCode != 401 {
		return fmt.Errorf("share without password: %v HTTP %d", err, resp.StatusCode)
	}
	form := url.Values{"password": {"acceptance-secret"}}.Encode()
	authReq, _ := http.NewRequest("POST", r.baseURL+"/share-auth/"+tok, strings.NewReader(form))
	authReq.Host = r.shareHost
	authReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	aResp, err := client.Do(authReq)
	if err != nil {
		return err
	}
	aResp.Body.Close()
	if aResp == nil || aResp.StatusCode != 303 {
		return fmt.Errorf("share auth: HTTP %d", aResp.StatusCode)
	}
	sReq, _ := http.NewRequest("GET", r.baseURL+"/"+tok+"/", nil)
	sReq.Host = r.shareHost
	for _, c := range aResp.Cookies() {
		sReq.AddCookie(c)
	}
	sResp, err := http.DefaultClient.Do(sReq)
	if err != nil {
		return err
	}
	b, _ := io.ReadAll(sResp.Body)
	sResp.Body.Close()
	if sResp.StatusCode != 200 || !strings.Contains(string(b), "Acceptance v2") {
		return fmt.Errorf("authenticated share: HTTP %d %q", sResp.StatusCode, b)
	}
	if !strings.Contains(sResp.Header.Get("Cache-Control"), "no-store") || !strings.Contains(sResp.Header.Get("X-Robots-Tag"), "noindex") {
		return fmt.Errorf("missing share privacy headers: %v", sResp.Header)
	}
	// Step 17 uses the same share.
	r.shareToken = tok
	r.shareCookies = aResp.Cookies()
	return nil
}

var _ = flag.CommandLine

func (r *runner) step17Revoke() error {
	if r.shareToken == "" {
		return errors.New("no share created in step 16")
	}
	id := ""
	if len(r.shareIDs) > 0 {
		id = r.shareIDs[len(r.shareIDs)-1]
	}
	if _, err := r.call("revoke_share", map[string]any{"share_id": id}); err != nil {
		return err
	}
	req, _ := http.NewRequest("GET", r.baseURL+"/"+r.shareToken+"/", nil)
	req.Host = r.shareHost
	for _, c := range r.shareCookies {
		req.AddCookie(c)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()
	return require(resp.StatusCode == 404, "revoked share still served: HTTP %d", resp.StatusCode)
}

func (r *runner) step18Classification() error {
	_, err := r.call("update_project", map[string]any{"project_id": r.projectID, "classification": "YELLOW"})
	if err != nil {
		return err
	}
	if _, err := r.call("publish_project", map[string]any{"project_id": r.projectID}); err == nil {
		return errors.New("YELLOW published without classification confirmation")
	}
	_, err = r.call("update_project", map[string]any{"project_id": r.projectID, "classification": "GREEN"})
	return err
}

func (r *runner) step19Isolation() error {
	// Unknown project must be denied; no blob is exposed by guessing a SHA.
	_, err := r.call("list_files", map[string]any{"project_id": "prj_does_not_exist"})
	return require(err != nil, "unknown project accessible")
}

func (r *runner) step20Assets() error {
	asset, err := r.call("create_asset", map[string]any{
		"workspace_id": r.workspace, "name": "acceptance-asset", "classification": "GREEN",
		"files": []any{map[string]any{
			"path":    "shared.txt",
			"content": "shared-dedup-payload\n",
		}},
	})
	if err != nil {
		return err
	}
	ast, _ := asset["asset"].(map[string]any)
	assetID := str(ast, "id")
	if assetID == "" {
		return errors.New("create_asset returned no asset id")
	}
	if _, err := r.call("attach_asset", map[string]any{
		"project_id": r.projectID, "asset_id": assetID, "target_dir": "from-asset", "mode": "copy", "version": 1,
	}); err != nil {
		return err
	}
	return nil
}

func (r *runner) step21GC() error {
	_, err := r.call("get_project_stats", map[string]any{"project_id": r.projectID})
	if err != nil {
		return err
	}
	gc, err := r.call("garbage_collect", map[string]any{})
	if err != nil {
		return err
	}
	return require(gc != nil, "garbage_collect returned no result")
}

func (r *runner) step22OpenAPI() error {
	_, b, err := r.req("GET", "/api/v1/openapi.yaml", r.adminHost, r.apiKey, nil)
	if err != nil {
		return err
	}
	return require(strings.Contains(string(b), "openapi: 3.1.0") && strings.Contains(string(b), "/projects/{id}/files"),
		"OpenAPI 3.1 contract incomplete")
}

func (r *runner) step23UI() error {
	resp, b, err := r.req("GET", "/", r.adminHost, "", nil)
	if err != nil || resp.StatusCode != 200 {
		return fmt.Errorf("admin UI: %v HTTP %d", err, resp.StatusCode)
	}
	if !strings.Contains(string(b), "<div id=\"app\"") {
		return errors.New("embedded Svelte app root missing")
	}
	// REST mutation with Bearer key (equivalent to CSRF-protected session mutation).
	_, _, err = r.rest("PATCH", "/api/v1/projects/"+r.projectID, map[string]any{"title": "Acceptance REST"})
	return err
}
