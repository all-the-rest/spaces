package core

import (
	"database/sql"
	"errors"
)

type StorageStats struct {
	LogicalBytes   int64            `json:"logical_bytes"`
	PhysicalBytes  int64            `json:"physical_bytes"`
	SavedBytes     int64            `json:"saved_bytes"`
	UniqueBlobs    int              `json:"unique_blobs"`
	HistoryBytes   int64            `json:"history_bytes"`
	Reclaimable    int64            `json:"reclaimable_bytes"`
	PerProject     map[string]int64 `json:"per_project_bytes"`
	ProjectHistory map[string]int64 `json:"history_per_project_bytes"`
}

// StorageStats computes logical, physical and deduplication savings.
func (a *App) StorageStats(p Principal) (StorageStats, error) {
	if !p.Has("projects:read") {
		return StorageStats{}, ErrForbidden
	}
	st := StorageStats{PerProject: map[string]int64{}, ProjectHistory: map[string]int64{}}
	scope := `FROM manifests m JOIN projects pr ON pr.id=m.project_id
		WHERE (? = 1 OR pr.workspace_id IN (SELECT workspace_id FROM workspace_members WHERE user_id=?))`
	adminFlag := 0
	if p.IsAdmin && p.Has("admin") {
		adminFlag = 1
	}
	rows, err := a.DB.Query(`SELECT m.project_id,COUNT(*),COALESCE(SUM(m.size),0) `+scope+` GROUP BY m.project_id`, adminFlag, p.UserID)
	if err != nil {
		return st, err
	}
	for rows.Next() {
		var pid string
		var n int
		var bytes int64
		if rows.Scan(&pid, &n, &bytes) == nil {
			st.LogicalBytes += bytes
			st.PerProject[pid] = bytes
		}
	}
	rows.Close()
	rows, err = a.DB.Query(`SELECT s.project_id,COALESCE(SUM(json_extract(value,'$.size')),0)
		FROM snapshots s, json_each(s.manifest_json) JOIN projects pr ON pr.id=s.project_id
		WHERE (? = 1 OR pr.workspace_id IN (SELECT workspace_id FROM workspace_members WHERE user_id=?))
		GROUP BY s.project_id`, adminFlag, p.UserID)
	if err == nil {
		for rows.Next() {
			var pid string
			var bytes int64
			if rows.Scan(&pid, &bytes) == nil {
				st.HistoryBytes += bytes
				st.ProjectHistory[pid] = bytes
			}
		}
		rows.Close()
	}
	phys, count, err := a.Blob.PhysicalStats()
	if err != nil {
		return st, err
	}
	st.PhysicalBytes = phys
	st.UniqueBlobs = count
	saved := st.LogicalBytes - phys
	if saved < 0 {
		saved = 0
	}
	st.SavedBytes = saved

	referenced := map[string]bool{}
	for _, q := range []string{
		`SELECT DISTINCT blob_sha256 FROM manifests`,
	} {
		r, err := a.DB.Query(q)
		if err != nil {
			return st, err
		}
		for r.Next() {
			var sha string
			if r.Scan(&sha) == nil {
				referenced[sha] = true
			}
		}
		r.Close()
	}
	r, err := a.DB.Query(`SELECT DISTINCT json_extract(value,'$.sha256') FROM snapshots, json_each(snapshots.manifest_json)`)
	if err == nil {
		for r.Next() {
			var sha sql.NullString
			if r.Scan(&sha) == nil && sha.Valid {
				referenced[sha.String] = true
			}
		}
		r.Close()
	}
	r, err = a.DB.Query(`SELECT DISTINCT json_extract(value,'$.sha256') FROM asset_versions, json_each(asset_versions.manifest_json)`)
	if err == nil {
		for r.Next() {
			var sha sql.NullString
			if r.Scan(&sha) == nil && sha.Valid {
				referenced[sha.String] = true
			}
		}
		r.Close()
	}
	r, err = a.DB.Query(`SELECT DISTINCT temp_path FROM upload_sessions WHERE temp_path != ''`)
	if err == nil {
		for r.Next() {
			var sha string
			if r.Scan(&sha) == nil {
				referenced[sha] = true
			}
		}
		r.Close()
	}
	var unreferencedBytes int64
	r, err = a.DB.Query(`SELECT sha256,size FROM blobs WHERE refcount=0`)
	if err == nil {
		for r.Next() {
			var sha string
			var size int64
			if r.Scan(&sha, &size) == nil && !referenced[sha] {
				unreferencedBytes += size
			}
		}
		r.Close()
	}
	st.Reclaimable = unreferencedBytes
	return st, nil
}

// GarbageCollection safely removes blobs without any remaining live reference.
func (a *App) GarbageCollection() (int, int64, error) {
	a.gcMu.Lock()
	defer a.gcMu.Unlock()
	a.refreshRefcounts()
	rows, err := a.DB.Query(`SELECT sha256,size FROM blobs WHERE refcount=0`)
	if err != nil {
		return 0, 0, err
	}
	var candidates []struct {
		sha  string
		size int64
	}
	for rows.Next() {
		var c struct {
			sha  string
			size int64
		}
		if rows.Scan(&c.sha, &c.size) == nil {
			candidates = append(candidates, c)
		}
	}
	rows.Close()
	removed, freed := 0, int64(0)
	for _, c := range candidates {
		if err := a.Blob.Delete(c.sha); err == nil {
			_, _ = a.DB.Exec(`DELETE FROM blobs WHERE sha256=?`, c.sha)
			removed++
			freed += c.size
		} else if !errors.Is(err, ErrNotFound) {
			return removed, freed, err
		}
	}
	_, _ = a.Blob.CleanTemps(2 * a.Cfg.TempURLTTL)
	return removed, freed, nil
}

func (a *App) ProjectStats(p Principal, projectID string) (map[string]any, error) {
	pr, err := a.GetProject(p, projectID)
	if err != nil {
		return nil, err
	}
	st, err := a.StorageStats(p)
	if err != nil {
		return nil, err
	}
	snaps, err := a.ListSnapshots(p, projectID, 200, 0)
	if err != nil {
		return nil, err
	}
	shares, err := a.ListShares(p, projectID)
	if err != nil {
		return nil, err
	}
	deps, err := a.ListDeployments(p, projectID)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"project": pr, "files": st.PerProject[projectID], "history": st.ProjectHistory[projectID],
		"snapshots": len(snaps), "shares": len(shares), "deployments": len(deps),
	}, nil
}
