package parity

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// restRouteMapping maps every functional REST route in internal/httpapi/rest.go
// to the MCP tool(s) exposing equivalent functionality. Several MCP tools can
// share one REST route (e.g. MCP-only convenience facades over the same core
// operation), and several routes can share one MCP tool.
var restRouteMapping = map[string][]string{
	// Workspaces
	"GET /workspaces":              {"list_workspaces"},
	"GET /workspaces/{id}":         {"get_workspace"},
	"GET /workspaces/{id}/groups":  {"get_workspace"},
	"POST /workspaces/{id}/groups": {"create_project"},

	// Projects
	"GET /projects":               {"list_projects", "search_projects"},
	"POST /projects":              {"create_project"},
	"GET /projects/{id}":          {"get_project"},
	"PATCH /projects/{id}":        {"update_project"},
	"DELETE /projects/{id}":       {"delete_project"},
	"POST /projects/{id}/archive": {"archive_project"},
	"POST /projects/{id}/move":    {"move_project"},
	"POST /projects/{id}/copy":    {"copy_project"},

	// Files, patches and diffs
	"GET /projects/{id}/files":         {"list_files"},
	"GET /projects/{id}/files/content": {"read_file", "create_download_url"},
	"GET /projects/{id}/range":         {"read_file_range"},
	"PUT /projects/{id}/files":         {"write_files", "move_files", "delete_files"},
	"POST /projects/{id}/patch":        {"apply_patch", "preview_patch"},
	"GET /projects/{id}/diff":          {"get_diff", "compare_snapshots"},

	// Snapshots
	"GET /projects/{id}/snapshots":      {"list_snapshots"},
	"POST /projects/{id}/snapshots":     {"create_snapshot"},
	"POST /snapshots/{id}/restore":      {"restore_snapshot"},
	"POST /snapshots/{id}/restore-file": {"restore_file"},
	"POST /snapshots/{id}/fork":         {"create_project_from_snapshot"},

	// Validation, publications and deployments
	"GET /projects/{id}/validate":     {"validate_project"},
	"POST /projects/{id}/publish":     {"publish_project"},
	"POST /projects/{id}/unpublish":   {"unpublish_project"},
	"POST /projects/{id}/preview":     {"create_preview"},
	"GET /projects/{id}/deployments":  {"list_deployments"},
	"POST /deployments/{id}/rollback": {"rollback_deployment"},

	// Shares
	"GET /projects/{id}/shares": {"list_shares"},
	"POST /shares":              {"create_share"},
	"PATCH /shares/{id}":        {"update_share"},
	"POST /shares/{id}/revoke":  {"revoke_share"},

	// Assets
	"GET /assets":                       {"list_assets", "search_assets"},
	"GET /assets/{id}":                  {"get_asset"},
	"POST /assets":                      {"create_asset"},
	"POST /assets/{id}/versions":        {"create_asset"},
	"GET /assets/{id}/versions":         {"list_asset_versions"},
	"POST /projects/{id}/assets/attach": {"attach_asset"},
	"POST /assets/{id}/instantiate":     {"create_from_template"},

	// Stats & maintenance
	"GET /stats":               {"get_storage_stats"},
	"GET /projects/{id}/stats": {"get_project_stats"},
	"POST /gc":                 {"garbage_collect"},

	// Binary transfer protocol (authenticated control plane)
	"POST /transfers/upload-sessions": {"create_upload_session"},
	"POST /transfers/complete":        {"complete_upload"},
	"POST /transfers/download-url":    {"create_download_url"},
	"POST /transfers/missing-blobs":   {"get_missing_blobs"},
	"POST /transfers/import":          {"import_files"},

	"POST /projects/{id}/public-link":  {"create_public_link"},
	"POST /projects/{id}/live-preview": {"create_live_preview"},
	"POST /live-previews/{id}/revoke":  {"create_preview", "create_live_preview"},
}

// routeExemptions is the tightly scoped allowlist for endpoints that are not
// MCP capabilities: browser-auth bootstrap/key management, OpenAPI metadata
// and single-use capability URLs issued by MCP transfer tools.
var routeExemptions = map[string]string{
	"GET /keys":                       "browser-auth API key management (MCP credential bootstrap, not an MCP capability)",
	"POST /keys":                      "browser-auth API key management (MCP credential bootstrap, not an MCP capability)",
	"DELETE /keys/{id}":               "browser-auth API key revocation (MCP credential bootstrap, not an MCP capability)",
	"POST /keys/{id}/secret":          "browser-auth audited reveal of the MCP credential URL (not an MCP capability)",
	"POST /setup-link":                "browser-auth setup bootstrap (single-use setup capability URL)",
	"GET /openapi.yaml":               "static OpenAPI document for browser/tooling discovery, no state change",
	"PUT /transfers/upload/{token}":   "single-use capability PUT URL issued by create_upload_session (binary outside MCP context)",
	"GET /transfers/download/{token}": "single-use capability GET URL issued by create_download_url (binary outside MCP context)",
}

func TestMCPParity(t *testing.T) {
	restSrc, err := os.ReadFile(filepath.Join("..", "httpapi", "rest.go"))
	if err != nil {
		t.Fatalf("read REST source: %v", err)
	}
	mcpSrc, err := os.ReadFile(filepath.Join("..", "mcp", "server.go"))
	if err != nil {
		t.Fatalf("read MCP source: %v", err)
	}
	routes, err := extractRESTRoutes(restSrc)
	if err != nil {
		t.Fatalf("extract REST routes: %v", err)
	}
	tools, err := extractMCPTools(mcpSrc)
	if err != nil {
		t.Fatalf("extract MCP tools: %v", err)
	}
	if len(routes) == 0 || len(tools) == 0 {
		t.Fatalf("AST extraction returned no routes (%d) or tools (%d)", len(routes), len(tools))
	}

	violations := checkParity(routes, tools, restRouteMapping, routeExemptions)
	if len(violations) > 0 {
		t.Fatalf("MCP parity violations (%d):\n- %s", len(violations), strings.Join(violations, "\n- "))
	}
}

func TestCheckParityValidSets(t *testing.T) {
	routes := []string{"GET /a", "POST /a", "GET /token/{t}"}
	tools := []string{"list_a", "create_a"}
	mapping := map[string][]string{
		"GET /a":  {"list_a"},
		"POST /a": {"create_a"},
	}
	exemptions := map[string]string{"GET /token/{t}": "single-use capability URL"}
	if got := checkParity(routes, tools, mapping, exemptions); len(got) != 0 {
		t.Fatalf("expected no violations, got: %v", got)
	}
}

func TestCheckParityUnmappedNewRESTRoute(t *testing.T) {
	routes := []string{"GET /a", "DELETE /a/new"}
	tools := []string{"list_a"}
	mapping := map[string][]string{"GET /a": {"list_a"}}
	got := checkParity(routes, tools, mapping, nil)
	want := []string{"REST route DELETE /a/new has no MCP tool mapping"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestCheckParityRenamedOrMissingMCPTool(t *testing.T) {
	routes := []string{"GET /a"}
	tools := []string{"list_a_renamed"}
	mapping := map[string][]string{"GET /a": {"list_a"}}
	got := checkParity(routes, tools, mapping, nil)
	want := []string{
		"REST route GET /a maps to MCP tool list_a, which is absent from the MCP catalog",
		"MCP tool list_a_renamed has no REST route mapping",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestCheckParityStaleExemption(t *testing.T) {
	routes := []string{"GET /a", "GET /token/{t}"}
	tools := []string{"list_a"}
	mapping := map[string][]string{"GET /a": {"list_a"}}
	exemptions := map[string]string{
		"GET /removed":   "single-use capability URL",
		"GET /token/{t}": "",
	}
	got := checkParity(routes, tools, mapping, exemptions)
	if len(got) != 2 {
		t.Fatalf("expected 2 violations, got %v", got)
	}
	if !strings.Contains(got[0], "exemption for REST route GET /token/{t} has no rationale") {
		t.Errorf("unexpected first violation: %s", got[0])
	}
	if !strings.Contains(got[1], "stale exemption for REST route GET /removed") {
		t.Errorf("unexpected second violation: %s", got[1])
	}
}

func TestCheckParityDuplicateTool(t *testing.T) {
	routes := []string{"GET /a"}
	tools := []string{"list_a", "list_a"}
	mapping := map[string][]string{"GET /a": {"list_a"}}
	got := checkParity(routes, tools, mapping, nil)
	want := []string{"duplicate MCP tool name list_a (2 definitions)"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestCheckParityStaleMapping(t *testing.T) {
	routes := []string{"GET /a"}
	tools := []string{"list_a"}
	mapping := map[string][]string{
		"GET /a":       {"list_a"},
		"GET /removed": {"list_removed"},
	}
	got := checkParity(routes, tools, mapping, nil)
	want := []string{"stale mapping for REST route GET /removed (no longer registered)"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestCheckParityBothMappedAndExempted(t *testing.T) {
	routes := []string{"GET /a"}
	tools := []string{"list_a"}
	mapping := map[string][]string{"GET /a": {"list_a"}}
	exemptions := map[string]string{"GET /a": "browser-auth"}
	got := checkParity(routes, tools, mapping, exemptions)
	want := []string{"REST route GET /a is both mapped and exempted"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestExtractRESTRoutesFixture(t *testing.T) {
	src := []byte(`package httpapi
func (s *Server) restHandler() http.Handler {
	m := http.NewServeMux()
	get := func(pat string, h handlerFunc) {}
	mut := func(method, pat string, h handlerFunc) {}
	get("/workspaces", nil)
	mut("POST", "/projects/{id}/archive", nil)
	m.HandleFunc("PUT /transfers/upload/{token}", nil)
	m.HandleFunc("GET "+"/dynamic", nil)
	return m
}
func other() { get("/not-a-route", nil) }
`)
	got, err := extractRESTRoutes(src)
	if err != nil {
		t.Fatalf("extract REST routes: %v", err)
	}
	want := []string{
		"GET /dynamic",
		"GET /workspaces",
		"POST /projects/{id}/archive",
		"PUT /transfers/upload/{token}",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestNewRESTRouteFailsWithRealSources(t *testing.T) {
	restSrc, err := os.ReadFile(filepath.Join("..", "httpapi", "rest.go"))
	if err != nil {
		t.Fatalf("read REST source: %v", err)
	}
	mcpSrc, err := os.ReadFile(filepath.Join("..", "mcp", "server.go"))
	if err != nil {
		t.Fatalf("read MCP source: %v", err)
	}
	patched := strings.Replace(string(restSrc), "\treturn m\n}", "\tmut(\"POST\", \"/projects/{id}/surprise\", nil)\n\treturn m\n}", 1)
	if patched == string(restSrc) {
		t.Fatal("failed to inject simulated REST route into source copy")
	}
	routes, err := extractRESTRoutes([]byte(patched))
	if err != nil {
		t.Fatalf("extract REST routes: %v", err)
	}
	tools, err := extractMCPTools(mcpSrc)
	if err != nil {
		t.Fatalf("extract MCP tools: %v", err)
	}
	violations := checkParity(routes, tools, restRouteMapping, routeExemptions)
	if len(violations) != 1 || !strings.Contains(violations[0], "REST route POST /projects/{id}/surprise has no MCP tool mapping") {
		t.Fatalf("expected exactly the unmapped new route violation, got %v", violations)
	}
}

func TestRenamedMCPToolFailsWithRealSources(t *testing.T) {
	restSrc, err := os.ReadFile(filepath.Join("..", "httpapi", "rest.go"))
	if err != nil {
		t.Fatalf("read REST source: %v", err)
	}
	mcpSrc, err := os.ReadFile(filepath.Join("..", "mcp", "server.go"))
	if err != nil {
		t.Fatalf("read MCP source: %v", err)
	}
	patched := strings.Replace(string(mcpSrc), `{Name: "create_project",`, `{Name: "create_project_renamed",`, 1)
	if patched == string(mcpSrc) {
		t.Fatal("failed to rename simulated MCP tool in source copy")
	}
	routes, err := extractRESTRoutes(restSrc)
	if err != nil {
		t.Fatalf("extract REST routes: %v", err)
	}
	tools, err := extractMCPTools([]byte(patched))
	if err != nil {
		t.Fatalf("extract MCP tools: %v", err)
	}
	violations := checkParity(routes, tools, restRouteMapping, routeExemptions)
	joined := strings.Join(violations, "\n")
	if !strings.Contains(joined, "MCP tool create_project_renamed has no REST route mapping") ||
		!strings.Contains(joined, "maps to MCP tool create_project, which is absent") {
		t.Fatalf("expected missing/renamed tool violations, got %v", violations)
	}
}

func TestExtractMCPToolsFixture(t *testing.T) {
	src := []byte(`package mcp
func Handler() {
	_ = &mcpsdk.Implementation{Name: "spaces", Version: "0.1.0"}
	_ = &mcpsdk.Tool{Name: t.Name, Description: t.Description, InputSchema: t.Input}
	c := []tool{
		{Name: "list_workspaces", Description: "List workspaces.", Scope: "projects:read"},
		{Name: "create_project", Description: "Create a project.", Scope: "projects:write", Destructive: true},
	}
	_ = c
}
`)
	got, err := extractMCPTools(src)
	if err != nil {
		t.Fatalf("extract MCP tools: %v", err)
	}
	want := []string{"list_workspaces", "create_project"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}
