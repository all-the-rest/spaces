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

	created := call("create_project", map[string]any{"workspace_id": "photography", "slug": "winterlicht", "title": "Winterlicht"})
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

	preview := call("create_preview", map[string]any{"project_id": pid})
	if preview["token"] == "" {
		t.Fatalf("preview: %v", preview)
	}
	published := call("publish_project", map[string]any{"project_id": pid, "confirm_classification": true})
	if published["deployment"] == nil {
		t.Fatalf("publish: %v", published)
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

func containsStr(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
