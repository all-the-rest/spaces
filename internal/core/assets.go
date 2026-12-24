package core

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/all-the-rest/spaces/internal/db"
)

func (a *App) ListAssets(p Principal, workspaceID, query, tag string) ([]Asset, error) {
	if !p.Has("assets:read") {
		return nil, ErrForbidden
	}
	if workspaceID != "" {
		if _, err := a.GetWorkspace(p, workspaceID); err != nil {
			return nil, err
		}
	}
	where := []string{"1=1"}
	args := []any{}
	if workspaceID != "" {
		where = append(where, "(ast.workspace_id=? OR ast.shared_across_workspaces=1)")
		args = append(args, workspaceID)
	} else if !p.IsAdmin {
		where = append(where, "(ast.workspace_id IN (SELECT workspace_id FROM workspace_members WHERE user_id=?) OR ast.shared_across_workspaces=1)")
		args = append(args, p.UserID)
	}
	if query != "" {
		where = append(where, "(ast.name LIKE ? OR ast.description LIKE ? OR ast.tags_json LIKE ?)")
		args = append(args, "%"+query+"%", "%"+query+"%", "%"+query+"%")
	}
	if tag != "" {
		where = append(where, "ast.tags_json LIKE ?")
		args = append(args, "%"+tag+"%")
	}
	rows, err := a.DB.Query(`SELECT ast.id,ast.workspace_id,ast.name,ast.description,ast.tags_json,ast.group_name,
		ast.shared_across_workspaces,ast.classification,ast.created_at,
		COALESCE((SELECT MAX(version) FROM asset_versions WHERE asset_id=ast.id),0)
		FROM assets ast WHERE `+strings.Join(where, " AND ")+` ORDER BY ast.created_at DESC`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Asset{}
	for rows.Next() {
		var ast Asset
		var tagsJSON string
		var shared int
		if err := rows.Scan(&ast.ID, &ast.WorkspaceID, &ast.Name, &ast.Description, &tagsJSON, &ast.GroupName,
			&shared, &ast.Classification, &ast.CreatedAt, &ast.LatestVersion); err != nil {
			return nil, err
		}
		ast.SharedAcrossWorkspaces = shared != 0
		_ = json.Unmarshal([]byte(tagsJSON), &ast.Tags)
		out = append(out, ast)
	}
	return out, rows.Err()
}

func (a *App) GetAsset(p Principal, id string) (Asset, error) {
	if !p.Has("assets:read") {
		return Asset{}, ErrForbidden
	}
	var ast Asset
	var tagsJSON string
	var shared int
	err := a.DB.QueryRow(`SELECT id,workspace_id,name,description,tags_json,group_name,shared_across_workspaces,classification,created_at
		FROM assets WHERE id=?`, id).Scan(&ast.ID, &ast.WorkspaceID, &ast.Name, &ast.Description, &tagsJSON,
		&ast.GroupName, &shared, &ast.Classification, &ast.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Asset{}, ErrNotFound
	}
	if err != nil {
		return Asset{}, err
	}
	if !ast.SharedAcrossWorkspaces {
		if _, err := a.GetWorkspace(p, ast.WorkspaceID); err != nil {
			return Asset{}, ErrForbidden
		}
	}
	ast.SharedAcrossWorkspaces = shared != 0
	_ = json.Unmarshal([]byte(tagsJSON), &ast.Tags)
	_ = a.DB.QueryRow(`SELECT COALESCE(MAX(version),0) FROM asset_versions WHERE asset_id=?`, id).Scan(&ast.LatestVersion)
	return ast, nil
}

func (a *App) CreateAsset(p Principal, workspaceID, name, description string, tags []string, group, classification string, shared bool, files []FileInput) (Asset, AssetVersion, error) {
	if !p.Has("assets:write") {
		return Asset{}, AssetVersion{}, ErrForbidden
	}
	if _, err := a.GetWorkspace(p, workspaceID); err != nil {
		return Asset{}, AssetVersion{}, err
	}
	if strings.TrimSpace(name) == "" {
		return Asset{}, AssetVersion{}, fmt.Errorf("%w: asset name required", ErrInvalid)
	}
	if classification == "" {
		classification = "UNCLASSIFIED"
	}
	if !validClassification(classification) {
		return Asset{}, AssetVersion{}, fmt.Errorf("%w: invalid classification", ErrInvalid)
	}
	if shared && classification == "RED" {
		return Asset{}, AssetVersion{}, ErrClassified
	}
	if tags == nil {
		tags = []string{}
	}
	ast := Asset{
		ID: NewID("ast_"), WorkspaceID: workspaceID, Name: name, Description: description,
		Tags: tags, GroupName: group, SharedAcrossWorkspaces: shared, Classification: classification, CreatedAt: db.Now(),
	}
	_, err := a.DB.Exec(`INSERT INTO assets(id,workspace_id,name,description,tags_json,group_name,shared_across_workspaces,classification,created_at)
		VALUES(?,?,?,?,?,?,?,?,?)`, ast.ID, ast.WorkspaceID, ast.Name, ast.Description, MarshalJSON(tags), ast.GroupName,
		boolInt(shared), ast.Classification, ast.CreatedAt)
	if err != nil {
		return Asset{}, AssetVersion{}, err
	}
	ver, err := a.CreateAssetVersion(p, ast.ID, files)
	return ast, ver, err
}

func (a *App) CreateAssetVersion(p Principal, assetID string, files []FileInput) (AssetVersion, error) {
	a.gcMu.Lock()
	defer a.gcMu.Unlock()
	if !p.Has("assets:write") {
		return AssetVersion{}, ErrForbidden
	}
	ast, err := a.GetAsset(p, assetID)
	if err != nil {
		return AssetVersion{}, err
	}
	var version int
	_ = a.DB.QueryRow(`SELECT COALESCE(MAX(version),0) FROM asset_versions WHERE asset_id=?`, assetID).Scan(&version)
	version++
	m := Manifest{}
	for _, in := range files {
		path, err := NormalizePath(in.Path)
		if err != nil {
			return AssetVersion{}, err
		}
		sha, size := in.SHA256, in.Size
		if in.Content != nil {
			sha, size, err = a.Blob.Put(bytes.NewReader(in.Content), "")
			if err != nil {
				return AssetVersion{}, err
			}
		}
		if in.Content == nil && !a.canAccessBlob(p, sha) {
			return AssetVersion{}, fmt.Errorf("%w: blob %s not authorized", ErrForbidden, sha)
		}
		f, actualSize, err := a.Blob.Open(sha)
		if err != nil {
			return AssetVersion{}, ErrNotFound
		}
		f.Close()
		size = actualSize
		if _, err := a.DB.Exec(`INSERT INTO blobs(sha256,size,refcount,created_at) VALUES(?,?,0,?) ON CONFLICT(sha256) DO NOTHING`, sha, size, db.Now()); err != nil {
			return AssetVersion{}, err
		}
		m = append(m, FileEntry{Path: path, SHA256: sha, Size: size, MIME: in.MIME})
	}
	ver := AssetVersion{ID: NewID("asv_"), AssetID: assetID, Version: version, Manifest: m, CreatedAt: db.Now()}
	tx, err := a.DB.Begin()
	if err != nil {
		return AssetVersion{}, err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`INSERT INTO asset_versions(id,asset_id,version,manifest_json,created_at) VALUES(?,?,?,?,?)`,
		ver.ID, ver.AssetID, ver.Version, MarshalJSON(m), ver.CreatedAt); err != nil {
		return AssetVersion{}, err
	}
	if err := tx.Commit(); err != nil {
		return AssetVersion{}, err
	}
	a.refreshRefcounts()
	_ = ast
	return ver, nil
}

func (a *App) ListAssetVersions(p Principal, assetID string) ([]AssetVersion, error) {
	if _, err := a.GetAsset(p, assetID); err != nil {
		return nil, err
	}
	rows, err := a.DB.Query(`SELECT id,asset_id,version,manifest_json,created_at FROM asset_versions WHERE asset_id=? ORDER BY version DESC`, assetID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AssetVersion{}
	for rows.Next() {
		var v AssetVersion
		var mj string
		if err := rows.Scan(&v.ID, &v.AssetID, &v.Version, &mj, &v.CreatedAt); err != nil {
			return nil, err
		}
		v.Manifest, _ = ParseManifest(mj)
		out = append(out, v)
	}
	return out, rows.Err()
}

// AttachAsset attaches a concrete asset version to a project.
// mode "reference" pins an immutable version; "copy" creates editable project files.
// In both cases published pages never change when a newer asset version is created.
func (a *App) AttachAsset(p Principal, projectID, assetID, targetDir, mode string, version int) (int64, error) {
	if !p.Has("files:write") {
		return 0, ErrForbidden
	}
	pr, err := a.GetProject(p, projectID)
	if err != nil {
		return 0, err
	}
	ast, err := a.GetAsset(p, assetID)
	if err != nil {
		return 0, err
	}
	if ast.WorkspaceID != pr.WorkspaceID && !ast.SharedAcrossWorkspaces {
		return 0, ErrForbidden
	}
	if ast.Classification == "RED" && ast.WorkspaceID != pr.WorkspaceID {
		return 0, ErrClassified
	}
	if version <= 0 {
		_ = a.DB.QueryRow(`SELECT COALESCE(MAX(version),0) FROM asset_versions WHERE asset_id=?`, assetID).Scan(&version)
	}
	var mj string
	err = a.DB.QueryRow(`SELECT manifest_json FROM asset_versions WHERE asset_id=? AND version=?`, assetID, version).Scan(&mj)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	}
	if err != nil {
		return 0, err
	}
	manifest, err := ParseManifest(mj)
	if err != nil {
		return 0, err
	}
	targetDir = strings.Trim(targetDir, "/")
	if mode == "" {
		mode = "copy"
	}
	inputs := make([]FileInput, 0, len(manifest))
	for _, e := range manifest {
		path := e.Path
		if targetDir != "" {
			path = targetDir + "/" + path
		}
		inputs = append(inputs, FileInput{Path: path, SHA256: e.SHA256, Size: e.Size, MIME: e.MIME})
	}
	rev, _, err := a.WriteFiles(p, projectID, "patch", inputs, "")
	if err != nil {
		return 0, err
	}
	_, _ = a.DB.Exec(`INSERT INTO asset_usages(id,asset_id,version,project_id,mode,created_at) VALUES(?,?,?,?,?,?)`,
		NewID("asu_"), assetID, version, projectID, mode, db.Now())
	return rev, nil
}

func (a *App) AssetUsages(p Principal, assetID string) ([]string, error) {
	if _, err := a.GetAsset(p, assetID); err != nil {
		return nil, err
	}
	rows, err := a.DB.Query(`SELECT DISTINCT project_id FROM asset_usages WHERE asset_id=?`, assetID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			out = append(out, id)
		}
	}
	return out, rows.Err()
}

// CreateProjectFromTemplate instantiates an asset version as a new project.
func (a *App) CreateProjectFromTemplate(p Principal, assetID string, version int, workspaceID, slug string) (Project, error) {
	ast, err := a.GetAsset(p, assetID)
	if err != nil {
		return Project{}, err
	}
	if workspaceID == "" {
		workspaceID = ast.WorkspaceID
	}
	pr, err := a.CreateProject(p, workspaceID, slug, ast.Name, ast.Classification, "", "")
	if err != nil {
		return Project{}, err
	}
	if _, err := a.AttachAsset(p, pr.ID, assetID, "", "copy", version); err != nil {
		_, _ = a.DB.Exec(`DELETE FROM projects WHERE id=?`, pr.ID)
		return Project{}, err
	}
	return a.GetProject(p, pr.ID)
}
