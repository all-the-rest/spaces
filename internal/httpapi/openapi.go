package httpapi

import (
	"fmt"
	"sort"
	"strings"
)

// OpenAPISpec combines the documented path schema with all registered REST routes,
// so no live endpoint is missing from the published contract.
func OpenAPISpec() string {
	(&Server{}).restHandler() // ensure routes are registered
	seen := map[string]routeDef{}
	for _, r := range registeredRoutes {
		seen[r.Method+" "+r.Path] = r
	}
	routes := make([]routeDef, 0, len(seen))
	for _, r := range seen {
		routes = append(routes, r)
	}
	sort.Slice(routes, func(i, j int) bool {
		if routes[i].Path != routes[j].Path {
			return routes[i].Path < routes[j].Path
		}
		return routes[i].Method < routes[j].Method
	})
	blocks := map[string]string{}
	cur := ""
	for _, line := range strings.Split(openAPIPaths, "\n") {
		if strings.HasPrefix(line, "  /") {
			cur = strings.TrimSuffix(strings.TrimPrefix(line, "  "), ":")
			blocks[cur] = ""
			continue
		}
		if cur != "" {
			blocks[cur] += line + "\n"
		}
	}
	var missing []routeDef
	for _, r := range routes {
		block, ok := blocks[r.Path]
		if ok && strings.Contains(block, "    "+strings.ToLower(r.Method)+":") {
			continue
		}
		missing = append(missing, r)
	}
	var sb strings.Builder
	sb.WriteString(openAPIHeader)
	sb.WriteString(openAPIPaths)
	if len(missing) > 0 {
		sb.WriteString("  # Additional live endpoints\n")
		last := ""
		for _, r := range missing {
			if r.Path != last {
				fmt.Fprintf(&sb, "  %s:\n", r.Path)
				last = r.Path
			}
			fmt.Fprintf(&sb, "    %s:\n      summary: %s\n      responses: {'200': {description: Success}, '400': {description: Invalid input}, '403': {description: Forbidden}}\n",
				strings.ToLower(r.Method), r.Summary)
		}
	}
	return sb.String()
}

func handlerSummary(pat, method string) string {
	if s, ok := routeSummaries[method+" "+pat]; ok {
		return s
	}
	return method + " " + pat
}

var routeSummaries = map[string]string{
	"GET /workspaces":                   "List accessible workspaces",
	"GET /workspaces/{id}":              "Get workspace",
	"GET /workspaces/{id}/groups":       "List project groups",
	"POST /workspaces/{id}/groups":      "Create project group",
	"GET /projects":                     "List projects",
	"POST /projects":                    "Create project",
	"GET /projects/{id}":                "Get project",
	"PATCH /projects/{id}":              "Update project metadata",
	"DELETE /projects/{id}":             "Delete project (admin)",
	"POST /projects/{id}/archive":       "Archive or unarchive project",
	"POST /projects/{id}/move":          "Move project to another workspace (admin)",
	"POST /projects/{id}/copy":          "Copy project with blob deduplication",
	"GET /projects/{id}/files":          "List working manifest",
	"GET /projects/{id}/files/content":  "Download sandboxed attachment of a working file",
	"GET /projects/{id}/range":          "Read numbered line range",
	"PUT /projects/{id}/files":          "Apply PATCH or SYNC file changes",
	"POST /projects/{id}/patch":         "Preview or apply unified diff / structured patch",
	"GET /projects/{id}/diff":           "Compare two snapshots as unified diff",
	"GET /projects/{id}/snapshots":      "List snapshots",
	"POST /projects/{id}/snapshots":     "Create manual snapshot",
	"POST /snapshots/{id}/restore":      "Restore full snapshot",
	"POST /snapshots/{id}/restore-file": "Restore single file",
	"POST /snapshots/{id}/fork":         "Create project from snapshot",
	"GET /projects/{id}/validate":       "Validate before publication",
	"POST /projects/{id}/publish":       "Publish snapshot to public origin",
	"POST /projects/{id}/unpublish":     "Deactivate public deployments",
	"POST /projects/{id}/preview":       "Create non-expiring, revocable login-gated live preview session",
	"POST /projects/{id}/public-link":   "Create short-lived public preview link",
	"POST /projects/{id}/live-preview":  "Deprecated alias of POST /projects/{id}/preview",
	"POST /live-previews/{id}/revoke":   "Revoke live preview session immediately",
	"GET /projects/{id}/deployments":    "List deployments",
	"POST /deployments/{id}/rollback":   "Rollback to previous deployment",
	"GET /projects/{id}/shares":         "List shares",
	"POST /shares":                      "Create protected share",
	"PATCH /shares/{id}":                "Update share",
	"POST /shares/{id}/revoke":          "Revoke share immediately",
	"GET /assets":                       "List assets",
	"POST /assets":                      "Create versioned asset",
	"GET /assets/{id}":                  "Get asset",
	"POST /assets/{id}/versions":        "Create asset version",
	"GET /assets/{id}/versions":         "List asset versions",
	"POST /projects/{id}/assets/attach": "Attach asset version to project",
	"POST /assets/{id}/instantiate":     "Create project from asset version",
	"GET /stats":                        "Storage and deduplication statistics",
	"GET /projects/{id}/stats":          "Project statistics",
	"POST /gc":                          "Safe unreferenced blob garbage collection (admin)",
	"POST /transfers/upload-sessions":   "Create short-lived upload session",
	"PUT /transfers/upload/{token}":     "Stream binary upload",
	"POST /transfers/complete":          "Atomically attach uploaded blob",
	"POST /transfers/download-url":      "Create single-use download URL",
	"GET /transfers/download/{token}":   "Stream one-time download",
	"POST /transfers/missing-blobs":     "Determine missing authorized blobs",
	"POST /transfers/import":            "Import authorized manifest",
	"GET /keys":                         "List MCP access keys (admin)",
	"POST /keys":                        "Create MCP access key (admin)",
	"DELETE /keys/{id}":                 "Revoke MCP access key (admin)",
	"POST /keys/{id}/secret":            "Reveal MCP access URL (audited, rate-limited, no-store)",
	"POST /setup-link":                  "Create one-time MCP setup token (admin)",
	"GET /openapi.yaml":                 "OpenAPI 3.1 specification",
}

var openAPIHeader = `openapi: 3.1.0
info:
  title: Spaces API
  version: 0.1.0
  description: Management API for the self-hosted Spaces static-site platform. MCP and UI share the same core logic and permissions.
servers:
  - url: https://spaces.all-the.rest/api/v1
security:
  - bearerAuth: []
  - sessionAuth: []
components:
  securitySchemes:
    bearerAuth:
      type: http
      scheme: bearer
    sessionAuth:
      type: apiKey
      in: cookie
      name: spaces_session
  schemas:
    FileEntry:
      type: object
      required: [path, sha256, size]
      properties:
        path: {type: string}
        sha256: {type: string}
        size: {type: integer, format: int64}
        mime: {type: string}
    FileInput:
      type: object
      required: [path]
      properties:
        path: {type: string}
        content: {type: string, format: byte}
        sha256: {type: string}
        size: {type: integer, format: int64}
        mime: {type: string}
        delete: {type: boolean}
`

var openAPIPaths = `paths:
  /workspaces:
    get:
      summary: List accessible workspaces
      responses: {'200': {description: Workspaces}}
  /workspaces/{id}:
    get:
      summary: Get workspace
      parameters: [{name: id, in: path, required: true, schema: {type: string}}]
      responses: {'200': {description: Workspace}}
  /projects:
    get:
      summary: List projects
      parameters:
        - {name: workspace, in: query, schema: {type: string}}
        - {name: q, in: query, schema: {type: string}}
        - {name: limit, in: query, schema: {type: integer}}
        - {name: offset, in: query, schema: {type: integer}}
      responses: {'200': {description: Projects}}
    post:
      summary: Create project
      responses: {'201': {description: Created project}}
  /projects/{id}:
    get: {summary: Get project, responses: {'200': {description: Project}}}
    patch: {summary: Update project metadata, responses: {'200': {description: Project}}}
    delete: {summary: Delete project (admin), responses: {'200': {description: Deleted}}}
  /projects/{id}/files:
    get: {summary: List working manifest, responses: {'200': {description: Manifest}}}
    put: {summary: Apply PATCH or SYNC file changes, responses: {'200': {description: Revision and changes}}}
  /projects/{id}/files/content:
    get: {summary: Stream a single file, responses: {'200': {description: File bytes}}}
  /projects/{id}/range:
    get: {summary: Read numbered line range, responses: {'200': {description: Lines}}}
  /projects/{id}/patch:
    post: {summary: Preview or apply unified diff / structured patch, responses: {'200': {description: Patch result}}}
  /projects/{id}/diff:
    get: {summary: Compare two snapshots as unified diff, responses: {'200': {description: Diff}}}
  /projects/{id}/snapshots:
    get: {summary: List snapshots, responses: {'200': {description: Snapshots}}}
    post: {summary: Create manual snapshot, responses: {'201': {description: Snapshot}}}
  /snapshots/{id}/restore:
    post: {summary: Restore full snapshot, responses: {'200': {description: Revision}}}
  /snapshots/{id}/restore-file:
    post: {summary: Restore single file, responses: {'200': {description: Revision}}}
  /snapshots/{id}/fork:
    post: {summary: Create project from snapshot, responses: {'201': {description: Project}}}
  /projects/{id}/validate:
    get: {summary: Validate before publication, responses: {'200': {description: Validation issues}}}
  /projects/{id}/publish:
    post: {summary: Publish snapshot to public origin, responses: {'200': {description: Deployment}}}
  /projects/{id}/unpublish:
    post: {summary: Deactivate public deployment, responses: {'200': {description: Count}}}
  /projects/{id}/preview:
    post: {summary: "Create non-expiring, revocable login-gated live preview session", responses: {'201': {description: Live preview token and URL}}}
  /projects/{id}/public-link:
    post: {summary: "Create short-lived public preview link", responses: {'201': {description: Preview token}}}
  /projects/{id}/live-preview:
    post: {summary: "Deprecated alias of POST /projects/{id}/preview", deprecated: true, responses: {'201': {description: Live preview token and URL}}}
  /live-previews/{id}/revoke:
    post: {summary: Revoke live preview session immediately, responses: {'200': {description: Revoked}}}
  /projects/{id}/deployments:
    get: {summary: List deployments, responses: {'200': {description: Deployments}}}
  /deployments/{id}/rollback:
    post: {summary: Rollback to previous deployment, responses: {'200': {description: Deployment}}}
  /projects/{id}/shares:
    get: {summary: List shares, responses: {'200': {description: Shares}}}
  /shares:
    post: {summary: Create protected share, responses: {'201': {description: Share}}}
  /shares/{id}:
    patch: {summary: Update share, responses: {'200': {description: Share}}}
  /shares/{id}/revoke:
    post: {summary: Revoke share immediately, responses: {'200': {description: Revoked}}}
  /assets:
    get: {summary: List assets, responses: {'200': {description: Assets}}}
    post: {summary: Create asset, responses: {'201': {description: Asset}}}
  /assets/{id}/versions:
    get: {summary: List asset versions, responses: {'200': {description: Versions}}}
    post: {summary: Create asset version, responses: {'201': {description: Version}}}
  /projects/{id}/assets/attach:
    post: {summary: Attach asset version to project, responses: {'200': {description: Revision}}}
  /stats:
    get: {summary: Storage and deduplication statistics, responses: {'200': {description: Stats}}}
  /gc:
    post: {summary: Safe unreferenced blob garbage collection, responses: {'200': {description: Collected}}}
  /transfers/upload-sessions:
    post: {summary: Create short-lived upload session, responses: {'201': {description: Upload session}}}
  /transfers/upload/{token}:
    put: {summary: Stream binary upload, responses: {'200': {description: Uploaded blob}}}
  /transfers/complete:
    post: {summary: Atomically attach uploaded blob, responses: {'200': {description: Revision}}}
  /transfers/download-url:
    post: {summary: Create single-use download URL, responses: {'200': {description: URL}}}
  /transfers/missing-blobs:
    post: {summary: Determine missing authorized blobs, responses: {'200': {description: Missing blobs}}}
  /transfers/import:
    post: {summary: Import authorized manifest, responses: {'200': {description: Revision}}}
  /keys:
    get: {summary: List MCP access keys, responses: {'200': {description: Keys}}}
    post: {summary: Create MCP access key, responses: {'201': {description: Key}}}
  /keys/{id}:
    delete: {summary: Revoke key, responses: {'200': {description: Revoked}}}
  /keys/{id}/secret:
    post:
      summary: Reveal MCP access URL (audited, rate-limited, no-store)
      responses: {'200': {description: Secret URL and reveal metadata}, '404': {description: Not revealable}, '429': {description: Rate limited}}
`
