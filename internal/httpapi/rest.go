package httpapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"

	"github.com/all-the-rest/spaces/internal/core"
)

type routeDef struct {
	Method  string
	Path    string
	Summary string
}

var registeredRoutes []routeDef

type publishInput struct {
	Slug                  string
	ConfirmClassification bool
	AllowIndexing         *bool
}

// Only a zero-byte body is equivalent to {}. Validate the entire object before
// publishing: null, duplicate or misspelled options must not imply inheritance.
func readPublishInput(r *http.Request) (publishInput, error) {
	defer r.Body.Close()
	body := &io.LimitedReader{R: r.Body, N: (16 << 20) + 1}
	dec := json.NewDecoder(body)
	var in publishInput
	start, err := dec.Token()
	if err == io.EOF && body.N == (16<<20)+1 {
		return in, nil
	}
	if err != nil || start != json.Delim('{') {
		return publishInput{}, core.ErrInvalid
	}
	seen := make(map[string]bool)
	for dec.More() {
		key, err := dec.Token()
		name, ok := key.(string)
		if err != nil || !ok || seen[name] {
			return publishInput{}, core.ErrInvalid
		}
		seen[name] = true
		value, err := dec.Token()
		if err != nil {
			return publishInput{}, core.ErrInvalid
		}
		switch name {
		case "slug":
			in.Slug, ok = value.(string)
		case "confirm_classification":
			in.ConfirmClassification, ok = value.(bool)
		case "allow_indexing":
			var allowed bool
			allowed, ok = value.(bool)
			in.AllowIndexing = &allowed
		default:
			return publishInput{}, core.ErrInvalid
		}
		if !ok {
			return publishInput{}, core.ErrInvalid
		}
	}
	if end, err := dec.Token(); err != nil || end != json.Delim('}') {
		return publishInput{}, core.ErrInvalid
	}
	if _, err := dec.Token(); err != io.EOF || body.N == 0 {
		return publishInput{}, core.ErrInvalid
	}
	return in, nil
}

func (s *Server) restHandler() http.Handler {
	m := http.NewServeMux()
	get := func(pat string, h handlerFunc) {
		m.HandleFunc("GET "+pat, s.authHandle(false, h))
		registeredRoutes = append(registeredRoutes, routeDef{"GET", pat, handlerSummary(pat, "Get")})
	}
	mut := func(method, pat string, h handlerFunc) {
		m.HandleFunc(method+" "+pat, s.authHandle(true, h))
		registeredRoutes = append(registeredRoutes, routeDef{method, pat, handlerSummary(pat, method)})
	}

	get("/workspaces", func(w http.ResponseWriter, r *http.Request, p core.Principal) {
		ws, err := s.App.ListWorkspaces(p)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, ws)
	})
	get("/workspaces/{id}", func(w http.ResponseWriter, r *http.Request, p core.Principal) {
		ws, err := s.App.GetWorkspace(p, r.PathValue("id"))
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, ws)
	})
	get("/workspaces/{id}/groups", func(w http.ResponseWriter, r *http.Request, p core.Principal) {
		g, err := s.App.ProjectGroups(p, r.PathValue("id"))
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, g)
	})
	mut("POST", "/workspaces/{id}/groups", func(w http.ResponseWriter, r *http.Request, p core.Principal) {
		var in struct {
			Name string `json:"name"`
		}
		if err := readJSON(r, &in); err != nil {
			writeErr(w, err)
			return
		}
		id, err := s.App.CreateProjectGroup(p, r.PathValue("id"), in.Name)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, map[string]string{"id": id})
	})

	get("/projects", func(w http.ResponseWriter, r *http.Request, p core.Principal) {
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
		pr, err := s.App.ListProjects(p, r.URL.Query().Get("workspace"), r.URL.Query().Get("q"), limit, offset)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, pr)
	})
	mut("POST", "/projects", func(w http.ResponseWriter, r *http.Request, p core.Principal) {
		var in struct {
			WorkspaceID    string `json:"workspace_id"`
			Slug           string `json:"slug"`
			Title          string `json:"title"`
			Classification string `json:"classification"`
			Profile        string `json:"profile"`
			GroupID        string `json:"group_id"`
		}
		if err := readJSON(r, &in); err != nil {
			writeErr(w, err)
			return
		}
		pr, err := s.App.CreateProject(p, in.WorkspaceID, in.Slug, in.Title, in.Classification, in.Profile, in.GroupID)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, pr)
	})
	get("/projects/{id}", func(w http.ResponseWriter, r *http.Request, p core.Principal) {
		pr, err := s.App.GetProject(p, r.PathValue("id"))
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, pr)
	})
	mut("PATCH", "/projects/{id}", func(w http.ResponseWriter, r *http.Request, p core.Principal) {
		var in struct {
			Title          string `json:"title"`
			Classification string `json:"classification"`
			Profile        string `json:"profile"`
			GroupID        string `json:"group_id"`
		}
		if err := readJSON(r, &in); err != nil {
			writeErr(w, err)
			return
		}
		pr, err := s.App.UpdateProject(p, r.PathValue("id"), in.Title, in.Classification, in.Profile, in.GroupID)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, pr)
	})
	mut("DELETE", "/projects/{id}", func(w http.ResponseWriter, r *http.Request, p core.Principal) {
		if err := s.App.DeleteProject(p, r.PathValue("id")); err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
	})
	mut("POST", "/projects/{id}/archive", func(w http.ResponseWriter, r *http.Request, p core.Principal) {
		var in struct {
			Archive bool `json:"archive"`
		}
		_ = readJSON(r, &in)
		if err := s.App.ArchiveProject(p, r.PathValue("id"), in.Archive); err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"archived": in.Archive})
	})
	mut("POST", "/projects/{id}/move", func(w http.ResponseWriter, r *http.Request, p core.Principal) {
		var in struct {
			WorkspaceID string `json:"workspace_id"`
		}
		if err := readJSON(r, &in); err != nil {
			writeErr(w, err)
			return
		}
		pr, err := s.App.MoveProject(p, r.PathValue("id"), in.WorkspaceID)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, pr)
	})
	mut("POST", "/projects/{id}/copy", func(w http.ResponseWriter, r *http.Request, p core.Principal) {
		var in struct {
			WorkspaceID string `json:"workspace_id"`
			Slug        string `json:"slug"`
		}
		if err := readJSON(r, &in); err != nil {
			writeErr(w, err)
			return
		}
		pr, err := s.App.CopyProject(p, r.PathValue("id"), in.WorkspaceID, in.Slug)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, pr)
	})

	get("/projects/{id}/files", func(w http.ResponseWriter, r *http.Request, p core.Principal) {
		m, err := s.App.ListFiles(p, r.PathValue("id"))
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, m)
	})
	get("/projects/{id}/files/content", func(w http.ResponseWriter, r *http.Request, p core.Principal) {
		e, rc, err := s.App.OpenFile(p, r.PathValue("id"), r.URL.Query().Get("path"))
		if err != nil {
			writeErr(w, err)
			return
		}
		defer rc.Close()
		// Untrusted project bytes must never execute on the management origin.
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", `attachment; filename="download.bin"`)
		w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'; script-src 'none'")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("ETag", `"`+e.SHA256+`"`)
		_, _ = io.Copy(w, rc)
	})
	get("/projects/{id}/range", func(w http.ResponseWriter, r *http.Request, p core.Principal) {
		from, _ := strconv.Atoi(r.URL.Query().Get("from"))
		to, _ := strconv.Atoi(r.URL.Query().Get("to"))
		e, total, lines, err := s.App.ReadFileRange(p, r.PathValue("id"), r.URL.Query().Get("path"), from, to)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"path": e.Path, "sha256": e.SHA256, "total_lines": total, "from": from, "lines": lines})
	})
	mut("PUT", "/projects/{id}/files", func(w http.ResponseWriter, r *http.Request, p core.Principal) {
		var in struct {
			Mode         string           `json:"mode"`
			BaseRevision string           `json:"base_revision"`
			Files        []core.FileInput `json:"files"`
		}
		if err := readJSON(r, &in); err != nil {
			writeErr(w, err)
			return
		}
		rev, stats, err := s.App.WriteFiles(p, r.PathValue("id"), in.Mode, in.Files, in.BaseRevision)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"revision": rev, "changes": stats})
	})
	mut("POST", "/projects/{id}/patch", func(w http.ResponseWriter, r *http.Request, p core.Principal) {
		var in core.PatchRequest
		if err := readJSON(r, &in); err != nil {
			writeErr(w, err)
			return
		}
		in.ProjectID = r.PathValue("id")
		res, err := s.App.ApplyPatch(p, in)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, res)
	})
	get("/projects/{id}/diff", func(w http.ResponseWriter, r *http.Request, p core.Principal) {
		left, err := s.App.GetSnapshot(p, r.URL.Query().Get("from"))
		if err != nil {
			writeErr(w, err)
			return
		}
		right, err := s.App.GetSnapshot(p, r.URL.Query().Get("to"))
		if err != nil {
			writeErr(w, err)
			return
		}
		diff, changes, err := s.App.CompareSnapshots(p, left.ID, right.ID)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"diff": diff, "changes": changes})
	})

	get("/projects/{id}/snapshots", func(w http.ResponseWriter, r *http.Request, p core.Principal) {
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
		snaps, err := s.App.ListSnapshots(p, r.PathValue("id"), limit, offset)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, snaps)
	})
	mut("POST", "/projects/{id}/snapshots", func(w http.ResponseWriter, r *http.Request, p core.Principal) {
		var in struct {
			Description string `json:"description"`
		}
		_ = readJSON(r, &in)
		// Trigger, author and protected flag are server-controlled for API callers.
		snap, created, err := s.App.CreateSnapshot(p, r.PathValue("id"), "manual", p.DisplayName, in.Description, false)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{"snapshot": snap, "created": created})
	})
	mut("POST", "/snapshots/{id}/restore", func(w http.ResponseWriter, r *http.Request, p core.Principal) {
		snap, err := s.App.GetSnapshot(p, r.PathValue("id"))
		if err != nil {
			writeErr(w, err)
			return
		}
		created, rev, err := s.App.RestoreSnapshot(p, snap.ProjectID, snap.ID)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"revision": rev, "snapshot": created})
	})
	mut("POST", "/snapshots/{id}/restore-file", func(w http.ResponseWriter, r *http.Request, p core.Principal) {
		var in struct {
			Path string `json:"path"`
		}
		if err := readJSON(r, &in); err != nil {
			writeErr(w, err)
			return
		}
		snap, err := s.App.GetSnapshot(p, r.PathValue("id"))
		if err != nil {
			writeErr(w, err)
			return
		}
		rev, err := s.App.RestoreFile(p, snap.ProjectID, snap.ID, in.Path)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"revision": rev})
	})
	mut("POST", "/snapshots/{id}/fork", func(w http.ResponseWriter, r *http.Request, p core.Principal) {
		var in struct {
			WorkspaceID string `json:"workspace_id"`
			Slug        string `json:"slug"`
		}
		if err := readJSON(r, &in); err != nil {
			writeErr(w, err)
			return
		}
		pr, err := s.App.CreateProjectFromSnapshot(p, r.PathValue("id"), in.WorkspaceID, in.Slug)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, pr)
	})

	get("/projects/{id}/validate", func(w http.ResponseWriter, r *http.Request, p core.Principal) {
		issues, err := s.App.ValidateProject(p, r.PathValue("id"))
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"valid": len(issues) == 0, "issues": issues})
	})
	mut("POST", "/projects/{id}/publish", func(w http.ResponseWriter, r *http.Request, p core.Principal) {
		in, err := readPublishInput(r)
		if err != nil {
			writeErr(w, err)
			return
		}
		dep, snap, err := s.App.PublishProjectWithOptions(p, r.PathValue("id"), in.Slug, in.ConfirmClassification, in.AllowIndexing)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"deployment": dep, "snapshot": snap})
	})
	mut("POST", "/projects/{id}/unpublish", func(w http.ResponseWriter, r *http.Request, p core.Principal) {
		n, err := s.App.UnpublishProject(p, r.PathValue("id"))
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"unpublished": n})
	})
	mut("POST", "/projects/{id}/public-link", func(w http.ResponseWriter, r *http.Request, p core.Principal) {
		sh, err := s.App.CreatePreview(p, r.PathValue("id"))
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{"token": sh.Token, "expires_at": sh.ExpiresAt, "url": s.App.PreviewURL(sh)})
	})
	createPreview := func(w http.ResponseWriter, r *http.Request, p core.Principal) {
		lp, err := s.App.CreateLivePreview(p, r.PathValue("id"))
		if err != nil {
			writeErr(w, err)
			return
		}
		lp.TokenHash = ""
		writeJSON(w, http.StatusCreated, struct {
			core.LivePreview
			URL string `json:"url"`
		}{LivePreview: lp, URL: s.App.LivePreviewURL(lp)})
	}
	mut("POST", "/projects/{id}/preview", createPreview)
	mut("POST", "/projects/{id}/live-preview", createPreview)
	mut("POST", "/live-previews/{id}/revoke", func(w http.ResponseWriter, r *http.Request, p core.Principal) {
		if err := s.App.RevokeLivePreview(p, r.PathValue("id")); err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"revoked": true})
	})
	get("/projects/{id}/deployments", func(w http.ResponseWriter, r *http.Request, p core.Principal) {
		deps, err := s.App.ListDeployments(p, r.PathValue("id"))
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, deps)
	})
	mut("POST", "/deployments/{id}/rollback", func(w http.ResponseWriter, r *http.Request, p core.Principal) {
		dep, err := s.App.RollbackDeployment(p, r.PathValue("id"))
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, dep)
	})

	get("/projects/{id}/shares", func(w http.ResponseWriter, r *http.Request, p core.Principal) {
		sh, err := s.App.ListShares(p, r.PathValue("id"))
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, sh)
	})
	mut("POST", "/shares", func(w http.ResponseWriter, r *http.Request, p core.Principal) {
		var in core.ShareOptions
		if err := readJSON(r, &in); err != nil {
			writeErr(w, err)
			return
		}
		sh, err := s.App.CreateShare(p, in)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, sh)
	})
	mut("PATCH", "/shares/{id}", func(w http.ResponseWriter, r *http.Request, p core.Principal) {
		var in struct {
			Label     string `json:"label"`
			Password  string `json:"password"`
			ExpiresAt string `json:"expires_at"`
		}
		if err := readJSON(r, &in); err != nil {
			writeErr(w, err)
			return
		}
		sh, err := s.App.UpdateShare(p, r.PathValue("id"), in.Label, in.Password, in.ExpiresAt)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, sh)
	})
	mut("POST", "/shares/{id}/revoke", func(w http.ResponseWriter, r *http.Request, p core.Principal) {
		if err := s.App.RevokeShare(p, r.PathValue("id")); err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"revoked": true})
	})

	get("/assets", func(w http.ResponseWriter, r *http.Request, p core.Principal) {
		assets, err := s.App.ListAssets(p, r.URL.Query().Get("workspace"), r.URL.Query().Get("q"), r.URL.Query().Get("tag"))
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, assets)
	})
	get("/assets/{id}", func(w http.ResponseWriter, r *http.Request, p core.Principal) {
		ast, err := s.App.GetAsset(p, r.PathValue("id"))
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, ast)
	})
	mut("POST", "/assets", func(w http.ResponseWriter, r *http.Request, p core.Principal) {
		var in struct {
			WorkspaceID            string           `json:"workspace_id"`
			Name                   string           `json:"name"`
			Description            string           `json:"description"`
			Group                  string           `json:"group"`
			Classification         string           `json:"classification"`
			Tags                   []string         `json:"tags"`
			SharedAcrossWorkspaces bool             `json:"shared_across_workspaces"`
			Files                  []core.FileInput `json:"files"`
		}
		if err := readJSON(r, &in); err != nil {
			writeErr(w, err)
			return
		}
		ast, ver, err := s.App.CreateAsset(p, in.WorkspaceID, in.Name, in.Description, in.Tags, in.Group,
			in.Classification, in.SharedAcrossWorkspaces, in.Files)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{"asset": ast, "version": ver})
	})
	mut("POST", "/assets/{id}/versions", func(w http.ResponseWriter, r *http.Request, p core.Principal) {
		var in struct {
			Files []core.FileInput `json:"files"`
		}
		if err := readJSON(r, &in); err != nil {
			writeErr(w, err)
			return
		}
		ver, err := s.App.CreateAssetVersion(p, r.PathValue("id"), in.Files)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, ver)
	})
	get("/assets/{id}/versions", func(w http.ResponseWriter, r *http.Request, p core.Principal) {
		vers, err := s.App.ListAssetVersions(p, r.PathValue("id"))
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, vers)
	})
	mut("POST", "/projects/{id}/assets/attach", func(w http.ResponseWriter, r *http.Request, p core.Principal) {
		var in struct {
			AssetID   string `json:"asset_id"`
			TargetDir string `json:"target_dir"`
			Mode      string `json:"mode"`
			Version   int    `json:"version"`
		}
		if err := readJSON(r, &in); err != nil {
			writeErr(w, err)
			return
		}
		rev, err := s.App.AttachAsset(p, r.PathValue("id"), in.AssetID, in.TargetDir, in.Mode, in.Version)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"revision": rev})
	})
	mut("POST", "/assets/{id}/instantiate", func(w http.ResponseWriter, r *http.Request, p core.Principal) {
		var in struct {
			Version     int    `json:"version"`
			WorkspaceID string `json:"workspace_id"`
			Slug        string `json:"slug"`
		}
		if err := readJSON(r, &in); err != nil {
			writeErr(w, err)
			return
		}
		pr, err := s.App.CreateProjectFromTemplate(p, r.PathValue("id"), in.Version, in.WorkspaceID, in.Slug)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, pr)
	})

	get("/stats", func(w http.ResponseWriter, r *http.Request, p core.Principal) {
		st, err := s.App.StorageStats(p)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, st)
	})
	get("/projects/{id}/stats", func(w http.ResponseWriter, r *http.Request, p core.Principal) {
		st, err := s.App.ProjectStats(p, r.PathValue("id"))
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, st)
	})
	mut("POST", "/gc", func(w http.ResponseWriter, r *http.Request, p core.Principal) {
		if !p.Has("admin") {
			writeErr(w, core.ErrForbidden)
			return
		}
		removed, freed, err := s.App.GarbageCollection()
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"removed": removed, "freed_bytes": freed})
	})

	// Temporary upload/download protocol
	mut("POST", "/transfers/upload-sessions", func(w http.ResponseWriter, r *http.Request, p core.Principal) {
		var in struct {
			ProjectID string `json:"project_id"`
			Path      string `json:"path"`
			SHA256    string `json:"sha256"`
			Size      int64  `json:"size"`
		}
		if err := readJSON(r, &in); err != nil {
			writeErr(w, err)
			return
		}
		us, err := s.App.CreateUploadSession(p, in.ProjectID, in.Path, in.SHA256, in.Size, s.baseURL(r))
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, us)
	})
	m.HandleFunc("PUT /transfers/upload/{token}", func(w http.ResponseWriter, r *http.Request) {
		us, err := s.App.ReceiveUpload(r.PathValue("token"), r.Body)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, us)
	})
	m.HandleFunc("GET /transfers/download/{token}", func(w http.ResponseWriter, r *http.Request) {
		target, err := s.App.ResolveTempURL(r.PathValue("token"), "download")
		if err != nil || target.SHA256 == "" {
			writeErr(w, core.ErrForbidden)
			return
		}
		f, size, err := s.App.Blob.Open(target.SHA256)
		if err != nil {
			writeErr(w, core.ErrNotFound)
			return
		}
		defer f.Close()
		// Stored bytes may be HTML/JS: never execute them on the management
		// origin when a browser navigates to the one-time link.
		w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'; script-src 'none'")
		serveStream(w, r, f, core.FileEntry{Path: target.Path, SHA256: target.SHA256, Size: size, MIME: target.MIME}, "private, no-store")
	})
	mut("POST", "/transfers/complete", func(w http.ResponseWriter, r *http.Request, p core.Principal) {
		var in struct {
			SessionID string `json:"session_id"`
		}
		if err := readJSON(r, &in); err != nil {
			writeErr(w, err)
			return
		}
		rev, err := s.App.CompleteUpload(p, in.SessionID)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"revision": rev})
	})
	mut("POST", "/transfers/download-url", func(w http.ResponseWriter, r *http.Request, p core.Principal) {
		var in struct {
			ProjectID string `json:"project_id"`
			Path      string `json:"path"`
		}
		if err := readJSON(r, &in); err != nil {
			writeErr(w, err)
			return
		}
		u, err := s.App.CreateDownloadURL(p, in.ProjectID, in.Path, s.baseURL(r))
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"url": u})
	})
	mut("POST", "/transfers/missing-blobs", func(w http.ResponseWriter, r *http.Request, p core.Principal) {
		var in struct {
			ProjectID string        `json:"project_id"`
			Manifest  core.Manifest `json:"manifest"`
		}
		if err := readJSON(r, &in); err != nil {
			writeErr(w, err)
			return
		}
		missing, err := s.App.GetMissingBlobs(p, in.ProjectID, in.Manifest)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, missing)
	})
	mut("POST", "/transfers/import", func(w http.ResponseWriter, r *http.Request, p core.Principal) {
		var in struct {
			ProjectID string        `json:"project_id"`
			Mode      string        `json:"mode"`
			Manifest  core.Manifest `json:"manifest"`
		}
		if err := readJSON(r, &in); err != nil {
			writeErr(w, err)
			return
		}
		if in.Mode == "" {
			in.Mode = "sync"
		}
		rev, err := s.App.ImportFiles(p, in.ProjectID, in.Manifest, in.Mode)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"revision": rev})
	})

	get("/keys", func(w http.ResponseWriter, r *http.Request, p core.Principal) {
		keys, err := s.App.ListAPIKeys(p)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, keys)
	})
	mut("POST", "/keys", func(w http.ResponseWriter, r *http.Request, p core.Principal) {
		var in struct {
			UserID    string   `json:"user_id"`
			Name      string   `json:"name"`
			Scopes    []string `json:"scopes"`
			ExpiresAt string   `json:"expires_at"`
		}
		if err := readJSON(r, &in); err != nil {
			writeErr(w, err)
			return
		}
		key, err := s.App.CreateAPIKey(p, in.UserID, in.Name, in.Scopes, in.ExpiresAt)
		if err != nil {
			writeErr(w, err)
			return
		}
		key.URL = s.mcpURL(r, key.Key)
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusCreated, key)
	})
	mut("POST", "/keys/{id}/secret", func(w http.ResponseWriter, r *http.Request, p core.Principal) {
		rev, err := s.App.RevealAPIKey(p, r.PathValue("id"), clientIP(r))
		if errors.Is(err, core.ErrRateLimited) {
			w.Header().Set("Retry-After", strconv.Itoa(core.RevealRetryAfterSeconds))
		}
		if err != nil {
			writeErr(w, err)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusOK, map[string]any{
			"key_id": rev.KeyID, "secret": rev.Secret, "url": s.mcpURL(r, rev.Secret),
			"revealed_at": rev.RevealedAt, "reveal_count": rev.RevealCount,
		})
	})
	mut("POST", "/setup-link", func(w http.ResponseWriter, r *http.Request, p core.Principal) {
		tok, err := s.createSetupLink(p)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, map[string]string{"setup_token": tok, "redeem_endpoint": "/auth/setup", "expires_in": "5m"})
	})
	mut("DELETE", "/keys/{id}", func(w http.ResponseWriter, r *http.Request, p core.Principal) {
		if err := s.App.RevokeAPIKey(p, r.PathValue("id")); err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"revoked": true})
	})
	get("/openapi.yaml", func(w http.ResponseWriter, r *http.Request, p core.Principal) {
		w.Header().Set("Content-Type", "application/yaml")
		fmt.Fprint(w, OpenAPISpec())
	})
	return m
}

func (s *Server) mcpURL(r *http.Request, secret string) string {
	return s.baseURL(r) + "/mcp/" + secret
}

// clientIP returns the unforgeable TCP peer address for reveal audit rows.
// Forwarded headers (X-Forwarded-For/X-Real-IP) are deliberately not trusted:
// any caller could spoof them and corrupt audit attribution.
func clientIP(r *http.Request) string {
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		return host
	}
	return r.RemoteAddr
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

var _ = json.Marshal
var _ = strings.TrimSpace
