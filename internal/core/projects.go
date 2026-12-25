package core

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"mime"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/all-the-rest/spaces/internal/db"
)

// FileInput describes one file change in PATCH or SYNC mode.
type FileInput struct {
	Path       string `json:"path"`
	Content    []byte `json:"content,omitempty"`
	SHA256     string `json:"sha256,omitempty"`
	Size       int64  `json:"size,omitempty"`
	MIME       string `json:"mime,omitempty"`
	Delete     bool   `json:"delete,omitempty"`
	BaseSHA256 string `json:"base_sha256,omitempty"` // optional optimistic concurrency
}

type ChangeStats struct {
	Added    int   `json:"added"`
	Modified int   `json:"modified"`
	Deleted  int   `json:"deleted"`
	Bytes    int64 `json:"bytes"`
}

// Workspace access and scope checks.

func (a *App) CanAccessWorkspace(p Principal, workspaceID string) bool {
	if p.IsAdmin && p.Has("admin") {
		return true
	}
	var exists int
	err := a.DB.QueryRow(`SELECT 1 FROM workspaces WHERE id = ?`, workspaceID).Scan(&exists)
	if err != nil {
		return false
	}
	if !p.IsAdmin {
		var member int
		if err := a.DB.QueryRow(`SELECT 1 FROM workspace_members WHERE workspace_id=? AND user_id=?`, workspaceID, p.UserID).Scan(&member); err != nil {
			return false
		}
	}
	return true
}

func (a *App) canAccessBlob(p Principal, sha string) bool {
	if len(sha) != 64 {
		return false
	}
	if p.IsAdmin && p.Has("admin") {
		return true
	}
	var hit int
	// Blobs received by this principal's own upload sessions are authorized.
	if a.DB.QueryRow(`SELECT 1 FROM upload_sessions WHERE user_id=? AND temp_path=? LIMIT 1`, p.UserID, sha).Scan(&hit) == nil {
		return true
	}
	// Working manifests of projects in workspaces the user belongs to.
	if a.DB.QueryRow(`SELECT 1 FROM manifests m JOIN projects pr ON pr.id=m.project_id
		WHERE m.blob_sha256=? AND (pr.workspace_id IN (SELECT workspace_id FROM workspace_members WHERE user_id=?) OR ? = 1)
		LIMIT 1`, sha, p.UserID, boolInt(p.IsAdmin)).Scan(&hit) == nil {
		return true
	}
	// Immutable snapshots of accessible projects (needed for restore/fork).
	if a.DB.QueryRow(`SELECT 1 FROM snapshots s JOIN projects pr ON pr.id=s.project_id
		WHERE s.manifest_json LIKE ? AND (pr.workspace_id IN (SELECT workspace_id FROM workspace_members WHERE user_id=?) OR ? = 1)
		LIMIT 1`, "%"+sha+"%", p.UserID, boolInt(p.IsAdmin)).Scan(&hit) == nil {
		return true
	}
	// Accessible asset versions, including explicitly workspace-shared assets.
	return a.DB.QueryRow(`SELECT 1 FROM asset_versions av JOIN assets ast ON ast.id=av.asset_id
		WHERE av.manifest_json LIKE ? AND (ast.workspace_id IN (SELECT workspace_id FROM workspace_members WHERE user_id=?) OR ast.shared_across_workspaces=1 OR ? = 1)
		LIMIT 1`, "%"+sha+"%", p.UserID, boolInt(p.IsAdmin)).Scan(&hit) == nil
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func (a *App) ListWorkspaces(p Principal) ([]Workspace, error) {
	if !p.Has("projects:read") {
		return nil, ErrForbidden
	}
	rows, err := a.DB.Query(`SELECT id,name,base_domain,publish_host,share_host,classification_policy,security_profile,created_at FROM workspaces ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Workspace{}
	for rows.Next() {
		var w Workspace
		if err := rows.Scan(&w.ID, &w.Name, &w.BaseDomain, &w.PublishHost, &w.ShareHost, &w.ClassificationPolicy, &w.SecurityProfile, &w.CreatedAt); err != nil {
			return nil, err
		}
		if a.CanAccessWorkspace(p, w.ID) {
			out = append(out, w)
		}
	}
	return out, rows.Err()
}

func (a *App) GetWorkspace(p Principal, id string) (Workspace, error) {
	if !p.Has("projects:read") {
		return Workspace{}, ErrForbidden
	}
	if !a.CanAccessWorkspace(p, id) {
		return Workspace{}, ErrForbidden
	}
	var w Workspace
	err := a.DB.QueryRow(`SELECT id,name,base_domain,publish_host,share_host,classification_policy,security_profile,created_at FROM workspaces WHERE id=?`, id).
		Scan(&w.ID, &w.Name, &w.BaseDomain, &w.PublishHost, &w.ShareHost, &w.ClassificationPolicy, &w.SecurityProfile, &w.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Workspace{}, ErrNotFound
	}
	return w, err
}

func scanProject(row interface{ Scan(...any) error }) (Project, error) {
	var p Project
	var archived int
	err := row.Scan(&p.ID, &p.WorkspaceID, &p.GroupID, &p.Slug, &p.Title, &p.PublishDomain, &p.PublishURL,
		&p.SecurityProfile, &p.Classification, &p.CurrentRevision, &p.LastChangeAt, &p.SnapshotDueAt,
		&p.CreatedAt, &p.UpdatedAt, &archived)
	p.Archived = archived != 0
	if errors.Is(err, sql.ErrNoRows) {
		return p, ErrNotFound
	}
	return p, err
}

const projectCols = `id,workspace_id,COALESCE(group_id,''),slug,title,publish_domain,publish_url,security_profile,classification,current_revision,last_change_at,snapshot_due_at,created_at,updated_at,archived`

func (a *App) GetProject(p Principal, id string) (Project, error) {
	if !p.Has("projects:read") {
		return Project{}, ErrForbidden
	}
	pr, err := scanProject(a.DB.QueryRow(`SELECT `+projectCols+` FROM projects WHERE id=?`, id))
	if err != nil {
		return pr, err
	}
	if !a.CanAccessWorkspace(p, pr.WorkspaceID) {
		return Project{}, ErrForbidden
	}
	return pr, nil
}

func (a *App) ListProjects(p Principal, workspaceID, query string, limit, offset int) ([]Project, error) {
	if !p.Has("projects:read") {
		return nil, ErrForbidden
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	if offset < 0 {
		offset = 0
	}
	where := []string{"1=1"}
	args := []any{}
	if workspaceID != "" {
		if !a.CanAccessWorkspace(p, workspaceID) {
			return nil, ErrForbidden
		}
		where = append(where, "workspace_id=?")
		args = append(args, workspaceID)
	} else if !p.IsAdmin {
		where = append(where, "workspace_id IN (SELECT workspace_id FROM workspace_members WHERE user_id=?)")
		args = append(args, p.UserID)
	}
	if query != "" {
		where = append(where, "(slug LIKE ? OR title LIKE ?)")
		args = append(args, "%"+query+"%", "%"+query+"%")
	}
	q := `SELECT ` + projectCols + ` FROM projects WHERE ` + strings.Join(where, " AND ") + ` ORDER BY updated_at DESC LIMIT ? OFFSET ?`
	args = append(args, limit, offset)
	rows, err := a.DB.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Project{}
	for rows.Next() {
		pr, err := scanProject(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, pr)
	}
	return out, rows.Err()
}

func validSlug(s string) bool {
	if s == "" || len(s) > 120 || strings.HasPrefix(s, ".") || strings.HasSuffix(s, ".") || strings.Contains(s, "..") || strings.ContainsAny(s, "/\\?#% \t\r\n") {
		return false
	}
	return true
}

func (a *App) CreateProject(p Principal, workspaceID, slug, title, classification, profile, groupID string) (Project, error) {
	if !p.Has("projects:write") {
		return Project{}, ErrForbidden
	}
	if !a.CanAccessWorkspace(p, workspaceID) {
		return Project{}, ErrForbidden
	}
	if !validSlug(slug) {
		return Project{}, fmt.Errorf("%w: invalid slug", ErrInvalid)
	}
	w, err := a.GetWorkspace(p, workspaceID)
	if err != nil {
		return Project{}, err
	}
	if profile == "" {
		profile = w.SecurityProfile
	}
	if classification == "" {
		classification = "UNCLASSIFIED"
	}
	if !validClassification(classification) {
		return Project{}, fmt.Errorf("%w: invalid classification", ErrInvalid)
	}
	if !validSecurityProfile(profile) {
		return Project{}, fmt.Errorf("%w: unknown security profile", ErrInvalid)
	}
	now := db.Now()
	id := NewID("prj_")
	_, err = a.DB.Exec(`INSERT INTO projects(id,workspace_id,group_id,slug,title,publish_domain,publish_url,security_profile,classification,last_change_at,created_at,updated_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`, id, workspaceID, nullStr(groupID), slug, title, w.BaseDomain,
		"https://"+w.PublishHost+"/"+slug+"/", profile, classification, now, now, now)
	if isUniqueErr(err) {
		return Project{}, fmt.Errorf("%w: slug already exists", ErrConflict)
	}
	if err != nil {
		return Project{}, err
	}
	return a.GetProject(p, id)
}

func nullStr(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func isUniqueErr(err error) bool {
	return err != nil && strings.Contains(strings.ToLower(err.Error()), "unique")
}

func (a *App) UpdateProject(p Principal, id, title, classification, profile, groupID string) (Project, error) {
	pr, err := a.GetProject(p, id)
	if err != nil {
		return pr, err
	}
	if !p.Has("projects:write") {
		return Project{}, ErrForbidden
	}
	if title != "" {
		pr.Title = title
	}
	if classification != "" {
		if !validClassification(classification) {
			return Project{}, fmt.Errorf("%w: invalid classification", ErrInvalid)
		}
		if pr.Classification == "RED" && classification != "RED" {
			return Project{}, fmt.Errorf("%w: RED classification cannot be downgraded", ErrClassified)
		}
		pr.Classification = classification
	}
	if profile != "" {
		if !validSecurityProfile(profile) {
			return Project{}, fmt.Errorf("%w: unknown security profile", ErrInvalid)
		}
		pr.SecurityProfile = profile
	}
	if groupID != "" {
		pr.GroupID = groupID
	}
	_, err = a.DB.Exec(`UPDATE projects SET title=?,classification=?,security_profile=?,group_id=?,updated_at=? WHERE id=?`,
		pr.Title, pr.Classification, pr.SecurityProfile, nullStr(pr.GroupID), db.Now(), id)
	if err != nil {
		return Project{}, err
	}
	return a.GetProject(p, id)
}

func (a *App) ArchiveProject(p Principal, id string, archive bool) error {
	if !p.Has("projects:write") {
		return ErrForbidden
	}
	if _, err := a.GetProject(p, id); err != nil {
		return err
	}
	_, err := a.DB.Exec(`UPDATE projects SET archived=?, updated_at=? WHERE id=?`, boolInt(archive), db.Now(), id)
	return err
}

func (a *App) DeleteProject(p Principal, id string) error {
	if !p.IsAdmin || !p.Has("admin") {
		return ErrForbidden
	}
	if _, err := a.GetProject(p, id); err != nil {
		return err
	}
	_, err := a.DB.Exec(`DELETE FROM projects WHERE id=?`, id)
	if err == nil {
		a.refreshRefcounts()
	}
	return err
}

// MoveProject moves a project to another workspace, keeping its blobs and history.
func (a *App) MoveProject(p Principal, id, targetWorkspaceID string) (Project, error) {
	if !p.IsAdmin || !p.Has("admin") {
		return Project{}, ErrForbidden
	}
	pr, err := a.GetProject(p, id)
	if err != nil {
		return pr, err
	}
	w, err := a.GetWorkspace(p, targetWorkspaceID)
	if err != nil {
		return Project{}, err
	}
	_, err = a.DB.Exec(`UPDATE projects SET workspace_id=?, group_id=NULL, publish_domain=?, publish_url=?, updated_at=? WHERE id=?`,
		targetWorkspaceID, w.BaseDomain, "https://"+w.PublishHost+"/"+pr.Slug+"/", db.Now(), id)
	if isUniqueErr(err) {
		return Project{}, fmt.Errorf("%w: slug already exists in target workspace", ErrConflict)
	}
	if err != nil {
		return Project{}, err
	}
	return a.GetProject(p, id)
}

// CopyProject copies a project including its manifest and snapshots; blobs are reused (dedup).
func (a *App) CopyProject(p Principal, id, targetWorkspaceID, newSlug string) (Project, error) {
	if !p.Has("projects:write") {
		return Project{}, ErrForbidden
	}
	src, err := a.GetProject(p, id)
	if err != nil {
		return Project{}, err
	}
	if targetWorkspaceID == "" {
		targetWorkspaceID = src.WorkspaceID
	}
	if _, err := a.GetWorkspace(p, targetWorkspaceID); err != nil {
		return Project{}, err
	}
	if newSlug == "" {
		newSlug = src.Slug + "-copy"
	}
	dst, err := a.CreateProject(p, targetWorkspaceID, newSlug, src.Title, src.Classification, src.SecurityProfile, "")
	if err != nil {
		return Project{}, err
	}
	manifest, err := a.ListFiles(p, id)
	if err != nil {
		return Project{}, err
	}
	inputs := make([]FileInput, 0, len(manifest))
	for _, e := range manifest {
		inputs = append(inputs, FileInput{Path: e.Path, SHA256: e.SHA256, Size: e.Size, MIME: e.MIME})
	}
	if _, _, err := a.WriteFiles(p, dst.ID, "sync", inputs, ""); err != nil {
		return Project{}, err
	}
	return a.GetProject(p, dst.ID)
}

func (a *App) ListFiles(p Principal, projectID string) (Manifest, error) {
	pr, err := a.GetProject(p, projectID)
	if err != nil {
		return nil, err
	}
	if !p.Has("files:read") {
		return nil, ErrForbidden
	}
	rows, err := a.DB.Query(`SELECT path,blob_sha256,size,mime FROM manifests WHERE project_id=? ORDER BY path`, pr.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	m := Manifest{}
	for rows.Next() {
		var e FileEntry
		if err := rows.Scan(&e.Path, &e.SHA256, &e.Size, &e.MIME); err != nil {
			return nil, err
		}
		m = append(m, e)
	}
	return m, rows.Err()
}

func (a *App) readManifestTx(tx *sql.Tx, projectID string) (Manifest, error) {
	rows, err := tx.Query(`SELECT path,blob_sha256,size,mime FROM manifests WHERE project_id=? ORDER BY path`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var m Manifest
	for rows.Next() {
		var e FileEntry
		if err := rows.Scan(&e.Path, &e.SHA256, &e.Size, &e.MIME); err != nil {
			return nil, err
		}
		m = append(m, e)
	}
	return m, rows.Err()
}

// OpenFile verifies access and returns the file's metadata and a streaming reader.
func (a *App) OpenFile(p Principal, projectID, path string) (FileEntry, io.ReadCloser, error) {
	if _, err := a.GetProject(p, projectID); err != nil {
		return FileEntry{}, nil, err
	}
	manifest, err := a.ListFiles(p, projectID)
	if err != nil {
		return FileEntry{}, nil, err
	}
	e, ok := manifest.Find(path)
	if !ok {
		return FileEntry{}, nil, ErrNotFound
	}
	f, _, err := a.Blob.Open(e.SHA256)
	if err != nil {
		return FileEntry{}, nil, err
	}
	return e, f, nil
}

// WriteFiles atomically applies a PATCH or SYNC change set to the working manifest.
// mode must be "patch" or "sync". baseRevision, if > 0, enforces optimistic concurrency.
func (a *App) WriteFiles(p Principal, projectID, mode string, files []FileInput, baseRevision string) (int64, ChangeStats, error) {
	a.gcMu.Lock()
	defer a.gcMu.Unlock()
	if !p.Has("files:write") {
		return 0, ChangeStats{}, ErrForbidden
	}
	pr, err := a.GetProject(p, projectID)
	if err != nil {
		return 0, ChangeStats{}, err
	}
	if mode != "patch" && mode != "sync" {
		return 0, ChangeStats{}, fmt.Errorf("%w: mode must be patch or sync", ErrInvalid)
	}
	if baseRevision != "" && fmt.Sprintf("%d", pr.CurrentRevision) != baseRevision {
		return 0, ChangeStats{}, fmt.Errorf("%w: revision mismatch", ErrConflict)
	}

	// Resolve and stream blobs before opening the DB transaction.
	type resolved struct {
		entry FileEntry
		del   bool
	}
	resolvedFiles := make([]resolved, 0, len(files))
	seen := map[string]bool{}
	for _, in := range files {
		path, err := NormalizePath(in.Path)
		if err != nil {
			return 0, ChangeStats{}, err
		}
		if seen[path] {
			return 0, ChangeStats{}, fmt.Errorf("%w: duplicate path %s", ErrInvalid, path)
		}
		seen[path] = true
		if in.Delete {
			resolvedFiles = append(resolvedFiles, resolved{del: true, entry: FileEntry{Path: path}})
			continue
		}
		mimeType := in.MIME
		if mimeType == "" {
			mimeType = mime.TypeByExtension(filepath.Ext(path))
		}
		if mimeType == "" {
			mimeType = "application/octet-stream"
		}
		var sha string
		var size int64
		if in.Content != nil {
			sha, size, err = a.Blob.Put(bytes.NewReader(in.Content), "")
			if err != nil {
				return 0, ChangeStats{}, err
			}
		} else {
			if in.SHA256 == "" {
				return 0, ChangeStats{}, fmt.Errorf("%w: missing content or sha256 for %s", ErrInvalid, path)
			}
			f, blobSize, err := a.Blob.Open(in.SHA256)
			if err != nil {
				return 0, ChangeStats{}, fmt.Errorf("%w: blob %s unavailable", ErrNotFound, in.SHA256)
			}
			f.Close()
			// A blob hash alone never grants access: the caller must already be entitled
			// to a reference (own project or accessible workspace/asset/upload).
			if !a.canAccessBlob(p, in.SHA256) {
				return 0, ChangeStats{}, fmt.Errorf("%w: blob %s not authorized", ErrForbidden, in.SHA256)
			}
			sha, size = in.SHA256, blobSize
			if in.Size > 0 && in.Size != size {
				return 0, ChangeStats{}, fmt.Errorf("%w: size mismatch for %s", ErrInvalid, path)
			}
		}
		resolvedFiles = append(resolvedFiles, resolved{entry: FileEntry{Path: path, SHA256: sha, Size: size, MIME: mimeType}})
	}

	tx, err := a.DB.Begin()
	if err != nil {
		return 0, ChangeStats{}, err
	}
	defer tx.Rollback()

	current, err := a.readManifestTx(tx, projectID)
	if err != nil {
		return 0, ChangeStats{}, err
	}
	curMap := map[string]FileEntry{}
	for _, e := range current {
		curMap[e.Path] = e
	}
	target := map[string]FileEntry{}
	if mode == "patch" {
		for k, v := range curMap {
			target[k] = v
		}
	}
	for _, rf := range resolvedFiles {
		if rf.del {
			delete(target, rf.entry.Path)
		} else {
			target[rf.entry.Path] = rf.entry
		}
	}

	stats := ChangeStats{}
	for path, e := range target {
		old, existed := curMap[path]
		if !existed {
			stats.Added++
			stats.Bytes += e.Size
		} else if old.SHA256 != e.SHA256 {
			stats.Modified++
			stats.Bytes += e.Size
		}
	}
	for path := range curMap {
		if _, ok := target[path]; !ok {
			stats.Deleted++
		}
	}
	if stats.Added+stats.Modified+stats.Deleted == 0 {
		return pr.CurrentRevision, stats, nil
	}

	// Upsert blob rows.
	blobSet := map[string]int64{}
	for _, e := range target {
		blobSet[e.SHA256] = e.Size
	}
	for sha, size := range blobSet {
		if _, err := tx.Exec(`INSERT INTO blobs(sha256,size,refcount,created_at) VALUES(?,?,0,?) ON CONFLICT(sha256) DO NOTHING`, sha, size, db.Now()); err != nil {
			return 0, ChangeStats{}, err
		}
	}
	// Replace manifest rows.
	if _, err := tx.Exec(`DELETE FROM manifests WHERE project_id=?`, projectID); err != nil {
		return 0, ChangeStats{}, err
	}
	paths := make([]string, 0, len(target))
	for path := range target {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	for _, path := range paths {
		e := target[path]
		if _, err := tx.Exec(`INSERT INTO manifests(project_id,path,blob_sha256,size,mime) VALUES(?,?,?,?,?)`,
			projectID, e.Path, e.SHA256, e.Size, e.MIME); err != nil {
			return 0, ChangeStats{}, err
		}
	}
	now := db.Now()
	due := FormatTime(time.Now().Add(a.Cfg.InactivityInterval))
	rev := pr.CurrentRevision + 1
	if _, err := tx.Exec(`UPDATE projects SET current_revision=?,last_change_at=?,snapshot_due_at=?,updated_at=? WHERE id=?`,
		rev, now, due, now, projectID); err != nil {
		return 0, ChangeStats{}, err
	}
	if err := tx.Commit(); err != nil {
		return 0, ChangeStats{}, err
	}
	a.refreshRefcounts()
	a.NotifyChange()
	a.NotifyProjectRevision(projectID)
	return rev, stats, nil
}

// refreshRefcounts keeps the blobs.refcount column in sync with all live references.
func (a *App) refreshRefcounts() {
	_, _ = a.DB.Exec(`WITH refs AS (
		SELECT blob_sha256 AS sha FROM manifests
		UNION ALL SELECT json_extract(value,'$.sha256') FROM snapshots, json_each(snapshots.manifest_json)
		UNION ALL SELECT json_extract(value,'$.sha256') FROM asset_versions, json_each(asset_versions.manifest_json)
		UNION ALL SELECT temp_path AS sha FROM upload_sessions WHERE temp_path != '' AND used_at = ''
	), counts AS (SELECT sha, COUNT(*) AS n FROM refs WHERE sha IS NOT NULL GROUP BY sha)
	UPDATE blobs SET refcount = COALESCE((SELECT n FROM counts WHERE counts.sha = blobs.sha256), 0)`)
}

func (a *App) MoveFiles(p Principal, projectID string, moves []struct{ From, To string }) (int64, ChangeStats, error) {
	m, err := a.ListFiles(p, projectID)
	if err != nil {
		return 0, ChangeStats{}, err
	}
	inputs := []FileInput{}
	for _, mv := range moves {
		e, ok := m.Find(mv.From)
		if !ok {
			return 0, ChangeStats{}, ErrNotFound
		}
		inputs = append(inputs, FileInput{Path: mv.From, Delete: true})
		inputs = append(inputs, FileInput{Path: mv.To, SHA256: e.SHA256, Size: e.Size, MIME: e.MIME})
	}
	return a.WriteFiles(p, projectID, "patch", inputs, "")
}

// GroupInfo is a workspace project group as exposed by the REST API.
type GroupInfo struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func (a *App) ProjectGroups(p Principal, workspaceID string) ([]GroupInfo, error) {
	if _, err := a.GetWorkspace(p, workspaceID); err != nil {
		return nil, err
	}
	rows, err := a.DB.Query(`SELECT id,name FROM project_groups WHERE workspace_id=? ORDER BY name`, workspaceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []GroupInfo{}
	for rows.Next() {
		var g GroupInfo
		if err := rows.Scan(&g.ID, &g.Name); err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

func (a *App) CreateProjectGroup(p Principal, workspaceID, name string) (string, error) {
	if !p.Has("projects:write") {
		return "", ErrForbidden
	}
	if _, err := a.GetWorkspace(p, workspaceID); err != nil {
		return "", err
	}
	if strings.TrimSpace(name) == "" {
		return "", fmt.Errorf("%w: empty group name", ErrInvalid)
	}
	id := NewID("grp_")
	_, err := a.DB.Exec(`INSERT INTO project_groups(id,workspace_id,name) VALUES(?,?,?)`, id, workspaceID, name)
	if isUniqueErr(err) {
		return "", fmt.Errorf("%w: group exists", ErrConflict)
	}
	return id, err
}

// Context returns a background context for callers needing one.
func Context() context.Context { return context.Background() }
