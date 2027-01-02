package mcp_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/all-the-rest/spaces/internal/config"
	"github.com/all-the-rest/spaces/internal/core"
	"github.com/all-the-rest/spaces/internal/httpapi"
	"github.com/all-the-rest/spaces/internal/mcp"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

type bearerTransport struct{ token string }

func (b bearerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r.Header.Set("Authorization", "Bearer "+b.token)
	r.Host = "spaces.all-the.rest"
	return http.DefaultTransport.RoundTrip(r)
}

func TestMCPVerticalWorkflow(t *testing.T) {
	cfg, _ := config.Load()
	cfg.DataDir = t.TempDir()
	cfg.Dev = true
	cfg.InactivityInterval = time.Minute
	app, err := core.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	if _, err := app.DB.Exec(`INSERT INTO users(id,subject,email,display_name,is_admin,created_at) VALUES('usr_admin','test:admin','admin@example.test','Admin',1,'2026-01-01T00:00:00.000000000Z')`); err != nil {
		t.Fatal(err)
	}
	auth := func(r *http.Request) (core.Principal, error) {
		return app.AuthenticateAPIKey("missing")
	}
	key, err := app.CreateAPIKey(core.Principal{UserID: "usr_admin", IsAdmin: true, Scopes: map[string]bool{"admin": true}}, "usr_admin", "test", core.AllScopes(), "")
	if err != nil {
		t.Fatal(err)
	}
	auth = func(r *http.Request) (core.Principal, error) {
		return app.AuthenticateAPIKey(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
	}
	srv := &httpapi.Server{App: app, MCP: mcp.Handler(app, auth)}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	client := mcpsdk.NewClient(&mcpsdk.Implementation{Name: "spaces-test", Version: "0.1"}, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cs, err := client.Connect(ctx, &mcpsdk.StreamableClientTransport{
		Endpoint: ts.URL + "/mcp", DisableStandaloneSSE: true,
		HTTPClient: &http.Client{Transport: bearerTransport{token: key.Key}},
	}, nil)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer cs.Close()

	tools, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("list tools: %v", err)
	}
	if len(tools.Tools) < 40 {
		t.Fatalf("expected full tool catalog, got %d", len(tools.Tools))
	}

	call := func(name string, args map[string]any) map[string]any {
		t.Helper()
		res, err := cs.CallTool(ctx, &mcpsdk.CallToolParams{Name: name, Arguments: args})
		if err != nil {
			t.Fatalf("call %s: %v", name, err)
		}
		if res.IsError {
			t.Fatalf("tool %s returned error: %v", name, res.Content)
		}
		b, _ := json.Marshal(res.StructuredContent)
		var out map[string]any
		_ = json.Unmarshal(b, &out)
		return out
	}

	created := call("create_project", map[string]any{"workspace_id": "photography", "slug": "winterlicht", "title": "Winterlicht", "profile": "static"})
	pid, _ := created["id"].(string)
	if pid == "" {
		t.Fatalf("create_project: %v", created)
	}

	call("write_files", map[string]any{"project_id": pid, "mode": "patch", "files": []any{
		map[string]any{"path": "index.html", "content": "<h1>Winterlicht</h1>\n"},
		map[string]any{"path": "style.css", "content": "body { color: #222; }\n"},
	}})
	files := call("list_files", map[string]any{"project_id": pid})
	if b, _ := json.Marshal(files); len(b) < 50 {
		t.Fatalf("list_files: %s", b)
	}

	call("apply_patch", map[string]any{"project_id": pid, "unified_diff": "--- a/index.html\n+++ b/index.html\n@@ -1,1 +1,1 @@\n-<h1>Winterlicht</h1>\n+<h1>Winterlicht 2026</h1>\n"})
	ranged := call("read_file_range", map[string]any{"project_id": pid, "path": "index.html", "from": 1, "to": 1})
	if b, _ := json.Marshal(ranged); !containsStr(string(b), "Winterlicht 2026") {
		t.Fatalf("range: %s", b)
	}

	argStr := func(result map[string]any, key string) string {
		value, _ := result[key].(string)
		return value
	}
	for _, name := range []string{"create_preview", "create_live_preview"} {
		live := call(name, map[string]any{"project_id": pid})
		if argStr(live, "token") == "" || argStr(live, "url") == "" || live["expires_at"] != "" || live["project_id"] != pid {
			t.Fatalf("%s: expected permanent live preview for project %s", name, pid)
		}
	}
	public := call("create_public_link", map[string]any{"project_id": pid})
	if argStr(public, "token") == "" || argStr(public, "url") == "" || argStr(public, "expires_at") == "" {
		t.Fatal("create_public_link: expected token, URL and expiration")
	}
	published := call("publish_project", map[string]any{"project_id": pid, "confirm_classification": true})
	if published["deployment"] == nil {
		t.Fatalf("publish: %v", published)
	}
	for _, step := range []struct{ explicit, want bool }{{true, true}, {false, true}, {true, false}} {
		args := map[string]any{"project_id": pid, "confirm_classification": true}
		if step.explicit {
			args["allow_indexing"] = step.want
		}
		dep, _ := call("publish_project", args)["deployment"].(map[string]any)
		if dep["allow_indexing"] != step.want {
			t.Fatalf("publish %v: %v", args, dep)
		}
		if step.explicit && step.want {
			// A mistaken opt-out would otherwise publish new content with indexing enabled.
			call("write_files", map[string]any{"project_id": pid, "mode": "patch", "files": []any{
				map[string]any{"path": "index.html", "content": "unpublished change"},
			}})
			before, err := app.ActiveDeployment("photography", "winterlicht")
			if err != nil || !before.AllowIndexing {
				t.Fatalf("expected active opt-in: %+v %v", before, err)
			}
			for _, bad := range []map[string]any{
				{"allow_indxing": false}, {"allow_indexing": "false"}, {"allow_indexing": nil},
				{"slug": false}, {"confirm_classification": "true"},
			} {
				bad["project_id"] = pid
				if _, exists := bad["confirm_classification"]; !exists {
					bad["confirm_classification"] = true
				}
				res, err := cs.CallTool(ctx, &mcpsdk.CallToolParams{Name: "publish_project", Arguments: bad})
				if err != nil || !res.IsError {
					t.Fatalf("expected MCP validation error for %v: %v %v", bad, res, err)
				}
				after, err := app.ActiveDeployment("photography", "winterlicht")
				if err != nil || after != before {
					t.Fatalf("invalid publish %v changed deployment: %+v %v", bad, after, err)
				}
			}
		}
	}
	share := call("create_share", map[string]any{"project_id": pid, "password": "geheim", "label": "Kunde", "confirm_classification": true})
	if share["token"] == "" {
		t.Fatalf("share: %v", share)
	}
	stats := call("get_storage_stats", map[string]any{})
	if stats["unique_blobs"] == nil {
		t.Fatalf("stats: %v", stats)
	}

	// Verify public delivery on publish host and password-protected share delivery.
	pubReq, _ := http.NewRequest("GET", ts.URL+"/winterlicht/", nil)
	pubReq.Host = "publish.reisinger.pictures"
	pubResp, err := http.DefaultClient.Do(pubReq)
	if err != nil || pubResp.StatusCode != http.StatusOK {
		t.Fatalf("public delivery: %v %v", pubResp, err)
	}
	pubResp.Body.Close()

	// Unauthorized MCP must see no tools.
	unauth := mcpsdk.NewClient(&mcpsdk.Implementation{Name: "unauth", Version: "0.1"}, nil)
	ucs, err := unauth.Connect(ctx, &mcpsdk.StreamableClientTransport{
		Endpoint: ts.URL + "/mcp", DisableStandaloneSSE: true,
		HTTPClient: &http.Client{Transport: bearerTransport{token: "0000000000000000000000000000000000000000000000000000000000000000"}},
	}, nil)
	if err == nil {
		ut, err := ucs.ListTools(ctx, nil)
		if err != nil || len(ut.Tools) != 0 {
			t.Fatalf("unauthenticated tools visible: %v %v", ut, err)
		}
		ucs.Close()
	}
}

func TestMCPEmptyListsReturnJSONArrays(t *testing.T) {
	cfg, _ := config.Load()
	cfg.DataDir = t.TempDir()
	cfg.Dev = true
	cfg.InactivityInterval = time.Minute
	app, err := core.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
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
	srv := &httpapi.Server{App: app, MCP: mcp.Handler(app, auth)}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	client := mcpsdk.NewClient(&mcpsdk.Implementation{Name: "spaces-test", Version: "0.1"}, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cs, err := client.Connect(ctx, &mcpsdk.StreamableClientTransport{
		Endpoint: ts.URL + "/mcp", DisableStandaloneSSE: true,
		HTTPClient: &http.Client{Transport: bearerTransport{token: key.Key}},
	}, nil)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer cs.Close()

	type listCase struct {
		tool string
		args map[string]any
		key  string
	}
	runCases := func(cases []listCase) {
		t.Helper()
		for _, tc := range cases {
			res, err := cs.CallTool(ctx, &mcpsdk.CallToolParams{Name: tc.tool, Arguments: tc.args})
			if err != nil || res.IsError {
				t.Fatalf("call %s: %v (isError=%v)", tc.tool, err, res.IsError)
			}
			b, _ := json.Marshal(res.StructuredContent)
			assertMCPArrayField(t, tc.tool, string(b), tc.key)
		}
	}
	// Global list tools on a fresh DB; workspaces are seeded by config.
	runCases([]listCase{
		{"list_workspaces", map[string]any{}, "workspaces"},
		{"list_projects", map[string]any{}, "projects"},
		{"search_projects", map[string]any{"query": "no-such-project"}, "projects"},
		{"list_assets", map[string]any{}, "assets"},
		{"search_assets", map[string]any{"query": "no-such-asset"}, "assets"},
	})
	// Project-scoped tools require an existing project (but no children).
	resp, err := http.DefaultClient.Do(func() *http.Request {
		r, _ := http.NewRequest("POST", ts.URL+"/api/v1/projects", strings.NewReader(`{"workspace_id":"all-the-rest","slug":"empty","title":"Empty","classification":"GREEN"}`))
		r.Host = "spaces.all-the.rest"
		r.Header.Set("Authorization", "Bearer "+key.Key)
		r.Header.Set("Content-Type", "application/json")
		return r
	}())
	if err != nil {
		t.Fatal(err)
	}
	var pr core.Project
	if err := json.NewDecoder(resp.Body).Decode(&pr); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	runCases([]listCase{
		{"list_files", map[string]any{"project_id": pr.ID}, "files"},
		{"list_snapshots", map[string]any{"project_id": pr.ID}, "snapshots"},
		{"list_deployments", map[string]any{"project_id": pr.ID}, "deployments"},
		{"list_shares", map[string]any{"project_id": pr.ID}, "shares"},
		{"get_missing_blobs", map[string]any{"project_id": pr.ID, "manifest": []any{}}, "missing"},
	})
}

func assertMCPArrayField(t *testing.T, tool, body, key string) {
	t.Helper()
	var env map[string]json.RawMessage
	if err := json.Unmarshal([]byte(body), &env); err != nil {
		t.Fatalf("%s: invalid structured content %s: %v", tool, body, err)
	}
	raw, ok := env[key]
	if !ok {
		t.Fatalf("%s: missing %s in %s", tool, key, body)
	}
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil || items == nil {
		t.Fatalf("%s: expected %s as JSON array, got %s (err=%v)", tool, key, body, err)
	}
	if key != "workspaces" && strings.TrimSpace(string(raw)) != "[]" {
		t.Fatalf("%s: expected %s:[], got %s", tool, key, body)
	}
}

func containsStr(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

type hostHeaderTransport struct {
	host  string
	token string
}

func (h hostHeaderTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r.Host = h.host
	if h.token != "" {
		r.Header.Set("Authorization", "Bearer "+h.token)
	}
	return http.DefaultTransport.RoundTrip(r)
}

func TestMCPRandomURLSecretAuthAndNoFallback(t *testing.T) {
	cfg, _ := config.Load()
	cfg.DataDir = t.TempDir()
	cfg.Dev = true
	cfg.InactivityInterval = time.Minute
	app, err := core.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	if _, err := app.DB.Exec(`INSERT INTO users(id,subject,email,display_name,is_admin,created_at) VALUES('usr_admin','test:admin','admin@example.test','Admin',1,'2026-01-01T00:00:00.000000000Z')`); err != nil {
		t.Fatal(err)
	}
	admin := core.Principal{UserID: "usr_admin", IsAdmin: true, Scopes: map[string]bool{"admin": true}}
	for _, s := range core.AllScopes() {
		admin.Scopes[s] = true
	}
	key, err := app.CreateAPIKey(admin, "", "url-client", []string{"projects:read"}, "")
	if err != nil {
		t.Fatal(err)
	}
	srv := &httpapi.Server{App: app}
	srv.MCP = mcp.Handler(app, srv.AuthenticateMCP)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	connect := func(endpoint, token string) (*mcpsdk.ClientSession, error) {
		client := mcpsdk.NewClient(&mcpsdk.Implementation{Name: "spaces-test", Version: "0.1"}, nil)
		return client.Connect(ctx, &mcpsdk.StreamableClientTransport{
			Endpoint: endpoint, DisableStandaloneSSE: true,
			HTTPClient: &http.Client{Transport: hostHeaderTransport{host: "spaces.all-the.rest", token: token}},
		}, nil)
	}

	// Random URL authenticates without any Authorization header.
	cs, err := connect(ts.URL+"/mcp/"+key.Key, "")
	if err != nil {
		t.Fatalf("connect via secret URL: %v", err)
	}
	tools, err := cs.ListTools(ctx, nil)
	if err != nil || len(tools.Tools) == 0 {
		t.Fatalf("secret URL tools: %d %v", len(tools.Tools), err)
	}
	ws, err := cs.CallTool(ctx, &mcpsdk.CallToolParams{Name: "list_workspaces", Arguments: map[string]any{}})
	if err != nil || ws.IsError {
		t.Fatalf("secret URL tool call: %v %v", ws, err)
	}
	cs.Close()

	// A wrong URL secret must not fall back to a valid Bearer header.
	wrong, err := connect(ts.URL+"/mcp/"+strings.Repeat("f", 64), key.Key)
	if err != nil {
		t.Fatalf("connect wrong URL: %v", err)
	}
	wt, err := wrong.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("list wrong URL: %v", err)
	}
	if len(wt.Tools) != 0 {
		t.Fatalf("wrong URL fell back to Bearer auth: %d tools", len(wt.Tools))
	}
	wrong.Close()

	// Revocation immediately disables the random URL.
	if err := app.RevokeAPIKey(admin, key.ID); err != nil {
		t.Fatal(err)
	}
	revoked, err := connect(ts.URL+"/mcp/"+key.Key, "")
	if err != nil {
		t.Fatalf("connect revoked URL: %v", err)
	}
	rt, err := revoked.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("list revoked URL: %v", err)
	}
	if len(rt.Tools) != 0 {
		t.Fatalf("revoked secret URL still authorized: %d tools", len(rt.Tools))
	}
	revoked.Close()
}
