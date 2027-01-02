package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/all-the-rest/spaces/internal/core"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

type tool struct {
	Name        string
	Description string
	Scope       string
	ReadOnly    bool
	Destructive bool
	Input       map[string]any
	Call        func(context.Context, core.Principal, map[string]any, map[string]any) (any, error)
}

func object(props map[string]any, required ...string) map[string]any {
	schema := map[string]any{"type": "object", "properties": props}
	if len(required) > 0 {
		schema["required"] = required
	}
	return schema
}

func strProp(desc string) map[string]any {
	return map[string]any{"type": "string", "description": desc}
}
func intProp(desc string) map[string]any {
	return map[string]any{"type": "integer", "description": desc}
}
func boolProp(desc string) map[string]any {
	return map[string]any{"type": "boolean", "description": desc}
}
func arrProp(desc string) map[string]any {
	return map[string]any{"type": "array", "description": desc, "items": map[string]any{"type": "object"}}
}

// Handler returns a stateless Streamable HTTP MCP handler with per-request authorization.
func Handler(app *core.App, auth func(*http.Request) (core.Principal, error)) http.Handler {
	catalog := buildCatalog(app)
	tools := make([]*mcpsdk.Tool, 0, len(catalog))
	for _, t := range catalog {
		ro, dest := t.ReadOnly, t.Destructive
		tools = append(tools, &mcpsdk.Tool{
			Name: t.Name, Description: t.Description, InputSchema: t.Input,
			Annotations: &mcpsdk.ToolAnnotations{
				ReadOnlyHint: ro, DestructiveHint: &dest, OpenWorldHint: &ro,
				Title: t.Name,
			},
		})
	}
	inner := mcpsdk.NewStreamableHTTPHandler(func(r *http.Request) *mcpsdk.Server {
		p, err := auth(r)
		server := mcpsdk.NewServer(&mcpsdk.Implementation{Name: "spaces", Version: "0.1.0"}, nil)
		for i, t := range catalog {
			if err != nil || (t.Scope != "" && !p.Has(t.Scope)) {
				continue // hide unauthorized tools (default deny)
			}
			spec := t
			toolDef := tools[i]
			mcpsdk.AddTool[map[string]any, any](server, toolDef,
				func(ctx context.Context, req *mcpsdk.CallToolRequest, args map[string]any) (*mcpsdk.CallToolResult, any, error) {
					meta := map[string]any{}
					if req.Params != nil {
						b, _ := json.Marshal(req.Params.Meta)
						_ = json.Unmarshal(b, &meta)
					}
					// ChatGPT fileParams compatibility: direct binary transfer via temp URL.
					if fp, ok := meta["openai/fileParams"]; ok {
						if _, exists := args["openai_file_params"]; !exists {
							args["openai_file_params"] = fp
							if spec.Name == "write_files" || spec.Name == "create_upload_session" {
								return nil, map[string]any{
									"transport":          "url",
									"note":               "Use create_upload_session + HTTP PUT for binary content; never pass base64 through MCP context",
									"openai_file_params": fp,
								}, nil
							}
						}
					}
					out, err := spec.Call(ctx, p, args, meta)
					return nil, core.NormalizeListEnvelope(out), err
				})
		}
		return server
	}, &mcpsdk.StreamableHTTPOptions{Stateless: true, JSONResponse: true, DisableLocalhostProtection: app.Cfg.Dev})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		inner.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), hostKey{}, r.Host)))
	})
}

type hostKey struct{}

func requestBaseURL(ctx context.Context, app *core.App) string {
	host, _ := ctx.Value(hostKey{}).(string)
	if host == "" {
		host = app.Cfg.AdminHosts[0]
	}
	scheme := "https"
	if app.Cfg.Dev {
		scheme = "http"
	}
	return scheme + "://" + host
}

func argStr(a map[string]any, key string) string {
	if v, ok := a[key]; ok {
		if s, ok := v.(string); ok {
			return s
		}
		return fmt.Sprintf("%v", v)
	}
	return ""
}

func argInt(a map[string]any, key string) int {
	if v, ok := a[key]; ok {
		switch n := v.(type) {
		case float64:
			return int(n)
		case int:
			return n
		case json.Number:
			i, _ := n.Int64()
			return int(i)
		}
	}
	return 0
}

func argBool(a map[string]any, key string) bool {
	if v, ok := a[key]; ok {
		if b, ok := v.(bool); ok {
			return b
		}
	}
	return false
}

func argFiles(a map[string]any) ([]core.FileInput, error) {
	raw, ok := a["files"]
	if !ok {
		return nil, fmt.Errorf("%w: files required", core.ErrInvalid)
	}
	b, err := json.Marshal(raw)
	if err != nil {
		return nil, err
	}
	// MCP agents send text content as plain strings (not base64); binary files use upload sessions.
	var tmp []struct {
		Path       string `json:"path"`
		Content    string `json:"content"`
		SHA256     string `json:"sha256"`
		Size       int64  `json:"size"`
		MIME       string `json:"mime"`
		Delete     bool   `json:"delete"`
		BaseSHA256 string `json:"base_sha256"`
	}
	if err := json.Unmarshal(b, &tmp); err != nil {
		return nil, fmt.Errorf("%w: %v", core.ErrInvalid, err)
	}
	out := make([]core.FileInput, 0, len(tmp))
	for _, f := range tmp {
		var content []byte
		if f.Content != "" {
			content = []byte(f.Content)
		}
		out = append(out, core.FileInput{
			Path: f.Path, Content: content, SHA256: f.SHA256, Size: f.Size,
			MIME: f.MIME, Delete: f.Delete, BaseSHA256: f.BaseSHA256,
		})
	}
	return out, nil
}

func argManifest(a map[string]any) (core.Manifest, error) {
	raw, ok := a["manifest"]
	if !ok {
		return nil, fmt.Errorf("%w: manifest required", core.ErrInvalid)
	}
	b, _ := json.Marshal(raw)
	var out core.Manifest
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, fmt.Errorf("%w: %v", core.ErrInvalid, err)
	}
	return out, nil
}

func argStringSlice(a map[string]any, key string) []string {
	raw, ok := a[key]
	if !ok {
		return nil
	}
	b, _ := json.Marshal(raw)
	var out []string
	_ = json.Unmarshal(b, &out)
	return out
}

func buildCatalog(app *core.App) []tool {
	preview := tool{Name: "create_preview", Description: "Create a permanent, login-gated live preview link that follows the current working state via SSE. Does not expire; revoke to disable.", Scope: "shares:write",
		Input: object(map[string]any{"project_id": strProp("Project ID")}, "project_id"),
		Call: func(_ context.Context, p core.Principal, a map[string]any, _ map[string]any) (any, error) {
			projectID := argStr(a, "project_id")
			lp, err := app.CreateLivePreview(p, projectID)
			if err != nil {
				return nil, err
			}
			return map[string]any{"token": lp.Token, "expires_at": lp.ExpiresAt, "url": app.LivePreviewURL(lp), "project_id": projectID}, nil
		}}

	publishInput := object(map[string]any{
		"project_id":             strProp("Project ID"),
		"slug":                   strProp("Optional public slug"),
		"confirm_classification": boolProp("Explicit confirmation for YELLOW"),
		"allow_indexing":         boolProp("Explicitly allow search engines to index this published link (default: inherit previous deployment, otherwise noindex)"),
	}, "project_id")
	// A misspelled opt-out must not silently inherit an active opt-in.
	publishInput["additionalProperties"] = false
	c := []tool{
		// Workspaces
		{Name: "list_workspaces", Description: "List all workspaces accessible to the authenticated principal.", Scope: "projects:read", ReadOnly: true,
			Input: object(map[string]any{}),
			Call: func(_ context.Context, p core.Principal, _ map[string]any, _ map[string]any) (any, error) {
				v, err := app.ListWorkspaces(p)
				if err != nil {
					return nil, err
				}
				return map[string]any{"workspaces": v}, nil
			}},
		{Name: "get_workspace", Description: "Get one workspace with its publishing domains and policies.", Scope: "projects:read", ReadOnly: true,
			Input: object(map[string]any{"workspace_id": strProp("Workspace ID, e.g. photography or all-the-rest")}, "workspace_id"),
			Call: func(_ context.Context, p core.Principal, a map[string]any, _ map[string]any) (any, error) {
				return app.GetWorkspace(p, argStr(a, "workspace_id"))
			}},

		// Projects
		{Name: "list_projects", Description: "List projects with pagination and optional workspace filter.", Scope: "projects:read", ReadOnly: true,
			Input: object(map[string]any{"workspace_id": strProp("Optional workspace filter"), "limit": intProp("Max items (1-200)"), "offset": intProp("Offset")}),
			Call: func(_ context.Context, p core.Principal, a map[string]any, _ map[string]any) (any, error) {
				v, err := app.ListProjects(p, argStr(a, "workspace_id"), "", argInt(a, "limit"), argInt(a, "offset"))
				if err != nil {
					return nil, err
				}
				return map[string]any{"projects": v}, nil
			}},
		{Name: "search_projects", Description: "Search projects by slug or title within accessible workspaces.", Scope: "projects:read", ReadOnly: true,
			Input: object(map[string]any{"query": strProp("Search term"), "workspace_id": strProp("Optional workspace filter")}, "query"),
			Call: func(_ context.Context, p core.Principal, a map[string]any, _ map[string]any) (any, error) {
				v, err := app.ListProjects(p, argStr(a, "workspace_id"), argStr(a, "query"), 50, 0)
				if err != nil {
					return nil, err
				}
				return map[string]any{"projects": v}, nil
			}},
		{Name: "get_project", Description: "Get project metadata, slug, publish URL and current revision.", Scope: "projects:read", ReadOnly: true,
			Input: object(map[string]any{"project_id": strProp("Project ID")}, "project_id"),
			Call: func(_ context.Context, p core.Principal, a map[string]any, _ map[string]any) (any, error) {
				return app.GetProject(p, argStr(a, "project_id"))
			}},
		{Name: "create_project", Description: "Create an empty project in a workspace. Slug is unique within the workspace URL namespace.", Scope: "projects:write",
			Input: object(map[string]any{"workspace_id": strProp("Workspace ID"), "slug": strProp("URL slug"), "title": strProp("Human title"),
				"classification": strProp("GREEN|YELLOW|RED|UNCLASSIFIED"), "profile": strProp("static|interactive|confidential")}, "workspace_id", "slug"),
			Call: func(_ context.Context, p core.Principal, a map[string]any, _ map[string]any) (any, error) {
				return app.CreateProject(p, argStr(a, "workspace_id"), argStr(a, "slug"), argStr(a, "title"),
					argStr(a, "classification"), argStr(a, "profile"), argStr(a, "group_id"))
			}},
		{Name: "update_project", Description: "Update project title, classification, delivery profile or group.", Scope: "projects:write",
			Input: object(map[string]any{"project_id": strProp("Project ID"), "title": strProp("New title"), "classification": strProp("GREEN|YELLOW|RED|UNCLASSIFIED"),
				"profile": strProp("static|interactive|confidential"), "group_id": strProp("Optional group ID")}, "project_id"),
			Call: func(_ context.Context, p core.Principal, a map[string]any, _ map[string]any) (any, error) {
				return app.UpdateProject(p, argStr(a, "project_id"), argStr(a, "title"), argStr(a, "classification"), argStr(a, "profile"), argStr(a, "group_id"))
			}},
		{Name: "copy_project", Description: "Copy a project (optionally to another workspace); blobs are deduplicated physically.", Scope: "projects:write",
			Input: object(map[string]any{"project_id": strProp("Source project ID"), "workspace_id": strProp("Target workspace (default: same)"), "slug": strProp("New slug")}, "project_id"),
			Call: func(_ context.Context, p core.Principal, a map[string]any, _ map[string]any) (any, error) {
				return app.CopyProject(p, argStr(a, "project_id"), argStr(a, "workspace_id"), argStr(a, "slug"))
			}},
		{Name: "move_project", Description: "Move a project to another workspace (admin).", Scope: "admin",
			Input: object(map[string]any{"project_id": strProp("Project ID"), "workspace_id": strProp("Target workspace ID")}, "project_id", "workspace_id"),
			Call: func(_ context.Context, p core.Principal, a map[string]any, _ map[string]any) (any, error) {
				return app.MoveProject(p, argStr(a, "project_id"), argStr(a, "workspace_id"))
			}},
		{Name: "archive_project", Description: "Archive or unarchive a project.", Scope: "projects:write",
			Input: object(map[string]any{"project_id": strProp("Project ID"), "archive": boolProp("true to archive, false to restore")}, "project_id"),
			Call: func(_ context.Context, p core.Principal, a map[string]any, _ map[string]any) (any, error) {
				return map[string]bool{"ok": true}, app.ArchiveProject(p, argStr(a, "project_id"), argBool(a, "archive"))
			}},
		{Name: "delete_project", Description: "Permanently delete a project (admin, destructive).", Scope: "admin", Destructive: true,
			Input: object(map[string]any{"project_id": strProp("Project ID")}, "project_id"),
			Call: func(_ context.Context, p core.Principal, a map[string]any, _ map[string]any) (any, error) {
				return map[string]bool{"deleted": true}, app.DeleteProject(p, argStr(a, "project_id"))
			}},

		// Files
		{Name: "list_files", Description: "List the working manifest (relative paths, SHA-256, size, MIME).", Scope: "files:read", ReadOnly: true,
			Input: object(map[string]any{"project_id": strProp("Project ID")}, "project_id"),
			Call: func(_ context.Context, p core.Principal, a map[string]any, _ map[string]any) (any, error) {
				v, err := app.ListFiles(p, argStr(a, "project_id"))
				if err != nil {
					return nil, err
				}
				return map[string]any{"files": v}, nil
			}},
		{Name: "read_file", Description: "Read a small text file. For binary files use create_download_url instead.", Scope: "files:read", ReadOnly: true,
			Input: object(map[string]any{"project_id": strProp("Project ID"), "path": strProp("Relative file path")}, "project_id", "path"),
			Call: func(_ context.Context, p core.Principal, a map[string]any, _ map[string]any) (any, error) {
				e, f, err := app.OpenFile(p, argStr(a, "project_id"), argStr(a, "path"))
				if err != nil {
					return nil, err
				}
				defer f.Close()
				if e.Size > core.MaxTextBytes {
					return nil, fmt.Errorf("%w: file too large for MCP text read; use create_download_url", core.ErrTooLarge)
				}
				var sb strings.Builder
				buf := make([]byte, 32*1024)
				for {
					n, err := f.Read(buf)
					sb.Write(buf[:n])
					if err != nil {
						break
					}
				}
				if strings.ContainsRune(sb.String(), 0) {
					return nil, fmt.Errorf("%w: binary file; use create_download_url", core.ErrInvalid)
				}
				return map[string]any{"path": e.Path, "sha256": e.SHA256, "size": e.Size, "mime": e.MIME, "content": sb.String()}, nil
			}},
		{Name: "read_file_range", Description: "Read numbered lines [from,to] (1-based) to minimize agent context.", Scope: "files:read", ReadOnly: true,
			Input: object(map[string]any{"project_id": strProp("Project ID"), "path": strProp("Relative file path"), "from": intProp("First line"), "to": intProp("Last line")}, "project_id", "path"),
			Call: func(_ context.Context, p core.Principal, a map[string]any, _ map[string]any) (any, error) {
				e, total, lines, err := app.ReadFileRange(p, argStr(a, "project_id"), argStr(a, "path"), argInt(a, "from"), argInt(a, "to"))
				if err != nil {
					return nil, err
				}
				return map[string]any{"path": e.Path, "sha256": e.SHA256, "total_lines": total, "from": argInt(a, "from"), "lines": lines}, nil
			}},
		{Name: "write_files", Description: "Write text files into the working tree (mode=patch keeps untouched files; mode=sync reconciles full manifest).", Scope: "files:write",
			Input: object(map[string]any{"project_id": strProp("Project ID"), "mode": strProp("patch|sync"), "base_revision": strProp("Optional expected revision"),
				"files": arrProp("Array of {path, content|sha256, size?, mime?, delete?}")}, "project_id", "files"),
			Call: func(_ context.Context, p core.Principal, a map[string]any, _ map[string]any) (any, error) {
				files, err := argFiles(a)
				if err != nil {
					return nil, err
				}
				mode := argStr(a, "mode")
				if mode == "" {
					mode = "patch"
				}
				rev, stats, err := app.WriteFiles(p, argStr(a, "project_id"), mode, files, argStr(a, "base_revision"))
				if err != nil {
					return nil, err
				}
				return map[string]any{"revision": rev, "changes": stats}, nil
			}},
		{Name: "apply_patch", Description: "Atomically apply a unified diff and/or structured operations; conflicts leave no partial changes.", Scope: "files:write",
			Input: object(map[string]any{"project_id": strProp("Project ID"), "unified_diff": strProp("Standard unified diff"),
				"operations":  arrProp("Structured ops: create|replace|insert|delete|remove_file|search_replace"),
				"base_sha256": strProp("Optional single-file base hash")}, "project_id"),
			Call: func(_ context.Context, p core.Principal, a map[string]any, _ map[string]any) (any, error) {
				return app.ApplyPatch(p, patchRequestFromArgs(a, false))
			}},
		{Name: "preview_patch", Description: "Dry-run a unified diff or structured patch; returns resulting changes without modifying files.", Scope: "files:read", ReadOnly: true,
			Input: object(map[string]any{"project_id": strProp("Project ID"), "unified_diff": strProp("Standard unified diff"),
				"operations": arrProp("Structured patch operations")}, "project_id"),
			Call: func(_ context.Context, p core.Principal, a map[string]any, _ map[string]any) (any, error) {
				return app.ApplyPatch(p, patchRequestFromArgs(a, true))
			}},
		{Name: "move_files", Description: "Rename or move multiple files atomically.", Scope: "files:write",
			Input: object(map[string]any{"project_id": strProp("Project ID"), "moves": arrProp("Array of {from,to}")}, "project_id", "moves"),
			Call: func(_ context.Context, p core.Principal, a map[string]any, _ map[string]any) (any, error) {
				b, _ := json.Marshal(a["moves"])
				var moves []struct{ From, To string }
				if err := json.Unmarshal(b, &moves); err != nil {
					return nil, fmt.Errorf("%w: moves", core.ErrInvalid)
				}
				rev, stats, err := app.MoveFiles(p, argStr(a, "project_id"), moves)
				if err != nil {
					return nil, err
				}
				return map[string]any{"revision": rev, "changes": stats}, nil
			}},
		{Name: "delete_files", Description: "Delete files from the working manifest.", Scope: "files:write", Destructive: true,
			Input: object(map[string]any{"project_id": strProp("Project ID"), "paths": arrProp("Array of path strings")}, "project_id", "paths"),
			Call: func(_ context.Context, p core.Principal, a map[string]any, _ map[string]any) (any, error) {
				var paths []string
				b, _ := json.Marshal(a["paths"])
				_ = json.Unmarshal(b, &paths)
				inputs := make([]core.FileInput, 0, len(paths))
				for _, path := range paths {
					inputs = append(inputs, core.FileInput{Path: path, Delete: true})
				}
				rev, stats, err := app.WriteFiles(p, argStr(a, "project_id"), "patch", inputs, "")
				if err != nil {
					return nil, err
				}
				return map[string]any{"revision": rev, "changes": stats}, nil
			}},
		{Name: "get_diff", Description: "Return a unified diff between two snapshots of a project.", Scope: "files:read", ReadOnly: true,
			Input: object(map[string]any{"project_id": strProp("Project ID"), "from_snapshot": strProp("Older snapshot ID"), "to_snapshot": strProp("Newer snapshot ID")}, "project_id", "from_snapshot", "to_snapshot"),
			Call: func(_ context.Context, p core.Principal, a map[string]any, _ map[string]any) (any, error) {
				diff, changes, err := app.CompareSnapshots(p, argStr(a, "from_snapshot"), argStr(a, "to_snapshot"))
				if err != nil {
					return nil, err
				}
				return map[string]any{"diff": diff, "changes": changes}, nil
			}},

		// Transfers
		{Name: "create_upload_session", Description: "Stage a binary file without base64: returns a short-lived PUT URL or reuses authorized existing blob.", Scope: "files:write",
			Input: object(map[string]any{"project_id": strProp("Project ID"), "path": strProp("Relative path"), "sha256": strProp("Optional expected SHA-256"),
				"size": intProp("Expected byte size")}, "project_id", "path"),
			Call: func(ctx context.Context, p core.Principal, a map[string]any, _ map[string]any) (any, error) {
				return app.CreateUploadSession(p, argStr(a, "project_id"), argStr(a, "path"), argStr(a, "sha256"), int64(argInt(a, "size")), requestBaseURL(ctx, app))
			}},
		{Name: "complete_upload", Description: "Atomically attach a received upload session to the working tree.", Scope: "files:write",
			Input: object(map[string]any{"session_id": strProp("Upload session ID")}, "session_id"),
			Call: func(_ context.Context, p core.Principal, a map[string]any, _ map[string]any) (any, error) {
				rev, err := app.CompleteUpload(p, argStr(a, "session_id"))
				if err != nil {
					return nil, err
				}
				return map[string]any{"revision": rev}, nil
			}},
		{Name: "create_download_url", Description: "Create a short-lived, single-use download URL for a file.", Scope: "files:read", ReadOnly: true,
			Input: object(map[string]any{"project_id": strProp("Project ID"), "path": strProp("Relative path")}, "project_id", "path"),
			Call: func(ctx context.Context, p core.Principal, a map[string]any, _ map[string]any) (any, error) {
				u, err := app.CreateDownloadURL(p, argStr(a, "project_id"), argStr(a, "path"), requestBaseURL(ctx, app))
				if err != nil {
					return nil, err
				}
				return map[string]string{"url": u}, nil
			}},
		{Name: "get_missing_blobs", Description: "Given a manifest, return only paths whose blobs must be uploaded (dedup-aware, authorization-preserving).", Scope: "files:read", ReadOnly: true,
			Input: object(map[string]any{"project_id": strProp("Project ID"), "manifest": arrProp("Manifest entries")}, "project_id", "manifest"),
			Call: func(_ context.Context, p core.Principal, a map[string]any, _ map[string]any) (any, error) {
				m, err := argManifest(a)
				if err != nil {
					return nil, err
				}
				v, err := app.GetMissingBlobs(p, argStr(a, "project_id"), m)
				if err != nil {
					return nil, err
				}
				return map[string]any{"missing": v}, nil
			}},
		{Name: "import_files", Description: "Attach authorized blobs from a manifest without re-uploading (patch or sync).", Scope: "files:write",
			Input: object(map[string]any{"project_id": strProp("Project ID"), "manifest": arrProp("Manifest entries"), "mode": strProp("patch|sync")}, "project_id", "manifest"),
			Call: func(_ context.Context, p core.Principal, a map[string]any, _ map[string]any) (any, error) {
				m, err := argManifest(a)
				if err != nil {
					return nil, err
				}
				mode := argStr(a, "mode")
				if mode == "" {
					mode = "sync"
				}
				rev, err := app.ImportFiles(p, argStr(a, "project_id"), m, mode)
				if err != nil {
					return nil, err
				}
				return map[string]any{"revision": rev}, nil
			}},

		// Snapshots
		{Name: "create_snapshot", Description: "Create an immutable manual snapshot of the current working tree.", Scope: "snapshots:write",
			Input: object(map[string]any{"project_id": strProp("Project ID"), "description": strProp("Optional description")}, "project_id"),
			Call: func(_ context.Context, p core.Principal, a map[string]any, _ map[string]any) (any, error) {
				// Snapshot protection is server-controlled (publication/restore only).
				s, created, err := app.CreateSnapshot(p, argStr(a, "project_id"), "manual", p.DisplayName, argStr(a, "description"), false)
				if err != nil {
					return nil, err
				}
				return map[string]any{"snapshot": s, "created": created}, nil
			}},
		{Name: "list_snapshots", Description: "List snapshots with pagination.", Scope: "projects:read", ReadOnly: true,
			Input: object(map[string]any{"project_id": strProp("Project ID"), "limit": intProp("Max items"), "offset": intProp("Offset")}, "project_id"),
			Call: func(_ context.Context, p core.Principal, a map[string]any, _ map[string]any) (any, error) {
				v, err := app.ListSnapshots(p, argStr(a, "project_id"), argInt(a, "limit"), argInt(a, "offset"))
				if err != nil {
					return nil, err
				}
				return map[string]any{"snapshots": v}, nil
			}},
		{Name: "compare_snapshots", Description: "Compare two snapshots and return unified diff plus structured changes.", Scope: "projects:read", ReadOnly: true,
			Input: object(map[string]any{"left_snapshot": strProp("Older snapshot ID"), "right_snapshot": strProp("Newer snapshot ID")}, "left_snapshot", "right_snapshot"),
			Call: func(_ context.Context, p core.Principal, a map[string]any, _ map[string]any) (any, error) {
				diff, changes, err := app.CompareSnapshots(p, argStr(a, "left_snapshot"), argStr(a, "right_snapshot"))
				if err != nil {
					return nil, err
				}
				return map[string]any{"diff": diff, "changes": changes}, nil
			}},
		{Name: "restore_snapshot", Description: "Restore a full snapshot into the working tree (takes a pre-restore snapshot first).", Scope: "files:write",
			Input: object(map[string]any{"project_id": strProp("Project ID"), "snapshot_id": strProp("Snapshot ID")}, "project_id", "snapshot_id"),
			Call: func(_ context.Context, p core.Principal, a map[string]any, _ map[string]any) (any, error) {
				s, rev, err := app.RestoreSnapshot(p, argStr(a, "project_id"), argStr(a, "snapshot_id"))
				if err != nil {
					return nil, err
				}
				return map[string]any{"revision": rev, "pre_restore_snapshot": s.ID}, nil
			}},
		{Name: "restore_file", Description: "Restore one file from a snapshot.", Scope: "files:write",
			Input: object(map[string]any{"project_id": strProp("Project ID"), "snapshot_id": strProp("Snapshot ID"), "path": strProp("Relative path")}, "project_id", "snapshot_id", "path"),
			Call: func(_ context.Context, p core.Principal, a map[string]any, _ map[string]any) (any, error) {
				rev, err := app.RestoreFile(p, argStr(a, "project_id"), argStr(a, "snapshot_id"), argStr(a, "path"))
				if err != nil {
					return nil, err
				}
				return map[string]any{"revision": rev}, nil
			}},
		{Name: "create_project_from_snapshot", Description: "Fork a new project at a specific snapshot.", Scope: "projects:write",
			Input: object(map[string]any{"snapshot_id": strProp("Snapshot ID"), "workspace_id": strProp("Target workspace"), "slug": strProp("New slug")}, "snapshot_id", "slug"),
			Call: func(_ context.Context, p core.Principal, a map[string]any, _ map[string]any) (any, error) {
				return app.CreateProjectFromSnapshot(p, argStr(a, "snapshot_id"), argStr(a, "workspace_id"), argStr(a, "slug"))
			}},

		// Publications
		preview,
		{Name: "create_live_preview", Description: "Deprecated alias of create_preview: create a permanent, login-gated live preview that follows the working state via SSE. Revoke to disable.", Scope: "shares:write",
			Input: preview.Input, Call: preview.Call},
		{Name: "create_public_link", Description: "Create a short-lived public link to the current working state. Anyone with the link can open it until it expires; no login required.", Scope: "shares:write",
			Input: object(map[string]any{"project_id": strProp("Project ID")}, "project_id"),
			Call: func(_ context.Context, p core.Principal, a map[string]any, _ map[string]any) (any, error) {
				sh, err := app.CreatePreview(p, argStr(a, "project_id"))
				if err != nil {
					return nil, err
				}
				return map[string]any{"token": sh.Token, "expires_at": sh.ExpiresAt, "url": app.PreviewURL(sh)}, nil
			}},
		{Name: "validate_project", Description: "Check whether a project can be published (manifest, index.html, classification).", Scope: "projects:read", ReadOnly: true,
			Input: object(map[string]any{"project_id": strProp("Project ID")}, "project_id"),
			Call: func(_ context.Context, p core.Principal, a map[string]any, _ map[string]any) (any, error) {
				issues, err := app.ValidateProject(p, argStr(a, "project_id"))
				if err != nil {
					return nil, err
				}
				return map[string]any{"valid": len(issues) == 0, "issues": issues}, nil
			}},
		{Name: "publish_project", Description: "Create an immutable snapshot and activate a public deployment on publish.<domain>/<slug>/.", Scope: "deployments:write",
			Input: publishInput,
			Call: func(_ context.Context, p core.Principal, a map[string]any, _ map[string]any) (any, error) {
				var allowIndexing *bool
				if v, ok := a["allow_indexing"]; ok {
					b, ok := v.(bool)
					if !ok {
						return nil, core.ErrInvalid
					}
					allowIndexing = &b
				}
				dep, snap, err := app.PublishProjectWithOptions(p, argStr(a, "project_id"), argStr(a, "slug"), argBool(a, "confirm_classification"), allowIndexing)
				if err != nil {
					return nil, err
				}
				return map[string]any{"deployment": dep, "snapshot": snap}, nil
			}},
		{Name: "unpublish_project", Description: "Deactivate all public deployments of a project.", Scope: "deployments:write", Destructive: true,
			Input: object(map[string]any{"project_id": strProp("Project ID")}, "project_id"),
			Call: func(_ context.Context, p core.Principal, a map[string]any, _ map[string]any) (any, error) {
				n, err := app.UnpublishProject(p, argStr(a, "project_id"))
				if err != nil {
					return nil, err
				}
				return map[string]any{"unpublished": n}, nil
			}},
		{Name: "list_deployments", Description: "List deployments of a project.", Scope: "projects:read", ReadOnly: true,
			Input: object(map[string]any{"project_id": strProp("Project ID")}, "project_id"),
			Call: func(_ context.Context, p core.Principal, a map[string]any, _ map[string]any) (any, error) {
				v, err := app.ListDeployments(p, argStr(a, "project_id"))
				if err != nil {
					return nil, err
				}
				return map[string]any{"deployments": v}, nil
			}},
		{Name: "rollback_deployment", Description: "Roll back a deployment to its predecessor.", Scope: "deployments:write",
			Input: object(map[string]any{"deployment_id": strProp("Deployment ID")}, "deployment_id"),
			Call: func(_ context.Context, p core.Principal, a map[string]any, _ map[string]any) (any, error) {
				return app.RollbackDeployment(p, argStr(a, "deployment_id"))
			}},

		// Shares
		{Name: "create_share", Description: "Create an independent protected share (password, expiry, specific snapshot or deployment).", Scope: "shares:write",
			Input: object(map[string]any{"project_id": strProp("Project ID"), "label": strProp("Label"), "password": strProp("Optional password"),
				"expires_at": strProp("RFC3339 expiry timestamp"), "snapshot_id": strProp("Optional snapshot ID"),
				"deployment_id": strProp("Optional deployment ID"), "confirm_classification": boolProp("Explicit confirmation for YELLOW")}, "project_id"),
			Call: func(_ context.Context, p core.Principal, a map[string]any, _ map[string]any) (any, error) {
				return app.CreateShare(p, core.ShareOptions{
					ProjectID: argStr(a, "project_id"), Label: argStr(a, "label"), Password: argStr(a, "password"),
					ExpiresAt: argStr(a, "expires_at"), SnapshotID: argStr(a, "snapshot_id"),
					DeploymentID: argStr(a, "deployment_id"), ConfirmClass: argBool(a, "confirm_classification"),
				})
			}},
		{Name: "list_shares", Description: "List shares of a project (tokens are never revealed again).", Scope: "shares:read", ReadOnly: true,
			Input: object(map[string]any{"project_id": strProp("Project ID")}, "project_id"),
			Call: func(_ context.Context, p core.Principal, a map[string]any, _ map[string]any) (any, error) {
				v, err := app.ListShares(p, argStr(a, "project_id"))
				if err != nil {
					return nil, err
				}
				return map[string]any{"shares": v}, nil
			}},
		{Name: "update_share", Description: "Update share label, password or expiry.", Scope: "shares:write",
			Input: object(map[string]any{"share_id": strProp("Share ID"), "label": strProp("New label"), "password": strProp("New password"), "expires_at": strProp("New expiry")}, "share_id"),
			Call: func(_ context.Context, p core.Principal, a map[string]any, _ map[string]any) (any, error) {
				return app.UpdateShare(p, argStr(a, "share_id"), argStr(a, "label"), argStr(a, "password"), argStr(a, "expires_at"))
			}},
		{Name: "revoke_share", Description: "Immediately revoke a share.", Scope: "shares:write", Destructive: true,
			Input: object(map[string]any{"share_id": strProp("Share ID")}, "share_id"),
			Call: func(_ context.Context, p core.Principal, a map[string]any, _ map[string]any) (any, error) {
				return map[string]bool{"revoked": true}, app.RevokeShare(p, argStr(a, "share_id"))
			}},

		// Assets
		{Name: "list_assets", Description: "List reusable assets in a workspace or shared across workspaces.", Scope: "assets:read", ReadOnly: true,
			Input: object(map[string]any{"workspace_id": strProp("Workspace ID"), "tag": strProp("Tag filter")}),
			Call: func(_ context.Context, p core.Principal, a map[string]any, _ map[string]any) (any, error) {
				v, err := app.ListAssets(p, argStr(a, "workspace_id"), "", argStr(a, "tag"))
				if err != nil {
					return nil, err
				}
				return map[string]any{"assets": v}, nil
			}},
		{Name: "search_assets", Description: "Search assets by name, description or tags.", Scope: "assets:read", ReadOnly: true,
			Input: object(map[string]any{"query": strProp("Search term"), "workspace_id": strProp("Optional workspace")}, "query"),
			Call: func(_ context.Context, p core.Principal, a map[string]any, _ map[string]any) (any, error) {
				v, err := app.ListAssets(p, argStr(a, "workspace_id"), argStr(a, "query"), "")
				if err != nil {
					return nil, err
				}
				return map[string]any{"assets": v}, nil
			}},
		{Name: "get_asset", Description: "Get asset metadata including latest version.", Scope: "assets:read", ReadOnly: true,
			Input: object(map[string]any{"asset_id": strProp("Asset ID")}, "asset_id"),
			Call: func(_ context.Context, p core.Principal, a map[string]any, _ map[string]any) (any, error) {
				return app.GetAsset(p, argStr(a, "asset_id"))
			}},
		{Name: "create_asset", Description: "Create a versioned reusable asset (files are deduplicated).", Scope: "assets:write",
			Input: object(map[string]any{"workspace_id": strProp("Workspace ID"), "name": strProp("Asset name"), "description": strProp("Description"),
				"tags": arrProp("Tags"), "group": strProp("Group"), "classification": strProp("GREEN|YELLOW|RED|UNCLASSIFIED"),
				"shared_across_workspaces": boolProp("Allow use in other workspaces"), "files": arrProp("Asset files")}, "workspace_id", "name", "files"),
			Call: func(_ context.Context, p core.Principal, a map[string]any, _ map[string]any) (any, error) {
				files, err := argFiles(a)
				if err != nil {
					return nil, err
				}
				ast, ver, err := app.CreateAsset(p, argStr(a, "workspace_id"), argStr(a, "name"), argStr(a, "description"),
					argStringSlice(a, "tags"), argStr(a, "group"), argStr(a, "classification"), argBool(a, "shared_across_workspaces"), files)
				if err != nil {
					return nil, err
				}
				return map[string]any{"asset": ast, "version": ver}, nil
			}},
		{Name: "attach_asset", Description: "Attach a concrete asset version to a project (reference or editable copy).", Scope: "files:write",
			Input: object(map[string]any{"project_id": strProp("Project ID"), "asset_id": strProp("Asset ID"), "version": intProp("Concrete version (default latest)"),
				"target_dir": strProp("Optional target directory"), "mode": strProp("reference|copy")}, "project_id", "asset_id"),
			Call: func(_ context.Context, p core.Principal, a map[string]any, _ map[string]any) (any, error) {
				rev, err := app.AttachAsset(p, argStr(a, "project_id"), argStr(a, "asset_id"), argStr(a, "target_dir"),
					argStr(a, "mode"), argInt(a, "version"))
				if err != nil {
					return nil, err
				}
				return map[string]any{"revision": rev}, nil
			}},
		{Name: "list_asset_versions", Description: "List versions of an asset.", Scope: "assets:read", ReadOnly: true,
			Input: object(map[string]any{"asset_id": strProp("Asset ID")}, "asset_id"),
			Call: func(_ context.Context, p core.Principal, a map[string]any, _ map[string]any) (any, error) {
				v, err := app.ListAssetVersions(p, argStr(a, "asset_id"))
				if err != nil {
					return nil, err
				}
				return map[string]any{"versions": v}, nil
			}},
		{Name: "create_from_template", Description: "Instantiate an asset version as a new project.", Scope: "projects:write",
			Input: object(map[string]any{"asset_id": strProp("Asset ID"), "version": intProp("Version"), "workspace_id": strProp("Workspace ID"), "slug": strProp("New slug")}, "asset_id", "slug"),
			Call: func(_ context.Context, p core.Principal, a map[string]any, _ map[string]any) (any, error) {
				return app.CreateProjectFromTemplate(p, argStr(a, "asset_id"), argInt(a, "version"), argStr(a, "workspace_id"), argStr(a, "slug"))
			}},

		// Stats & maintenance
		{Name: "get_storage_stats", Description: "Report logical, physical, saved bytes, unique blobs, history and reclaimable bytes.", Scope: "projects:read", ReadOnly: true,
			Input: object(map[string]any{}),
			Call: func(_ context.Context, p core.Principal, _ map[string]any, _ map[string]any) (any, error) {
				return app.StorageStats(p)
			}},
		{Name: "get_project_stats", Description: "Report per-project file bytes, history, snapshots, shares and deployments.", Scope: "projects:read", ReadOnly: true,
			Input: object(map[string]any{"project_id": strProp("Project ID")}, "project_id"),
			Call: func(_ context.Context, p core.Principal, a map[string]any, _ map[string]any) (any, error) {
				return app.ProjectStats(p, argStr(a, "project_id"))
			}},
		{Name: "garbage_collect", Description: "Remove unreferenced blobs safely (admin).", Scope: "admin", Destructive: true,
			Input: object(map[string]any{}),
			Call: func(_ context.Context, _ core.Principal, _ map[string]any, _ map[string]any) (any, error) {
				removed, freed, err := app.GarbageCollection()
				if err != nil {
					return nil, err
				}
				return map[string]any{"removed": removed, "freed_bytes": freed}, nil
			}},
	}
	return c
}

func patchRequestFromArgs(a map[string]any, dryRun bool) core.PatchRequest {
	var ops []core.PatchOp
	if raw, ok := a["operations"]; ok {
		b, _ := json.Marshal(raw)
		_ = json.Unmarshal(b, &ops)
	}
	return core.PatchRequest{
		ProjectID: argStr(a, "project_id"), UnifiedDiff: argStr(a, "unified_diff"),
		Operations: ops, BaseSHA256: argStr(a, "base_sha256"), DryRun: dryRun,
	}
}
