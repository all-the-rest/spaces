package core

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/all-the-rest/spaces/internal/db"
)

// CreateSnapshot persists an immutable snapshot of the current working manifest.
// Identical consecutive manifests do not create a new snapshot.
func (a *App) CreateSnapshot(p Principal, projectID, trigger, author, description string, protected bool) (Snapshot, bool, error) {
	pr, err := a.GetProject(p, projectID)
	if err != nil {
		return Snapshot{}, false, err
	}
	if !p.Has("snapshots:write") {
		return Snapshot{}, false, ErrForbidden
	}
	return a.createSnapshotInternal(pr.ID, trigger, author, description, protected)
}

func (a *App) createSnapshotInternal(projectID, trigger, author, description string, protected bool) (Snapshot, bool, error) {
	manifest, err := a.workingManifest(projectID)
	if err != nil {
		return Snapshot{}, false, err
	}
	mHash := manifest.Hash()
	var lastID, lastHash string
	err = a.DB.QueryRow(`SELECT id,manifest_hash FROM snapshots WHERE project_id=? ORDER BY created_at DESC, rowid DESC LIMIT 1`, projectID).Scan(&lastID, &lastHash)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return Snapshot{}, false, err
	}
	if lastHash == mHash {
		// Identical content: no new snapshot; still clear due marker.
		_, _ = a.DB.Exec(`UPDATE projects SET snapshot_due_at='' WHERE id=?`, projectID)
		return Snapshot{}, false, nil
	}
	stats := map[string]int{"added": 0, "modified": 0, "deleted": 0, "bytes": 0}
	prev, _ := ParseManifest(`[]`)
	if lastID != "" {
		var prevJSON string
		if err := a.DB.QueryRow(`SELECT manifest_json FROM snapshots WHERE id=?`, lastID).Scan(&prevJSON); err == nil {
			prev, _ = ParseManifest(prevJSON)
		}
	}
	prevMap := map[string]FileEntry{}
	for _, e := range prev {
		prevMap[e.Path] = e
	}
	curMap := map[string]FileEntry{}
	for _, e := range manifest {
		curMap[e.Path] = e
		old, ok := prevMap[e.Path]
		if !ok {
			stats["added"]++
		} else if old.SHA256 != e.SHA256 {
			stats["modified"]++
		}
		stats["bytes"] += int(e.Size)
	}
	for path := range prevMap {
		if _, ok := curMap[path]; !ok {
			stats["deleted"]++
		}
	}
	snap := Snapshot{
		ID: NewID("snp_"), ProjectID: projectID, ParentID: lastID,
		Manifest: manifest, ManifestHash: mHash, Trigger: trigger, Author: author,
		Description: description, ChangeStats: stats, Protected: protected, CreatedAt: db.Now(),
	}
	_, err = a.DB.Exec(`INSERT INTO snapshots(id,project_id,parent_id,manifest_json,manifest_hash,trigger,author,description,change_stats_json,protected,created_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?)`, snap.ID, snap.ProjectID, snap.ParentID, MarshalJSON(manifest), snap.ManifestHash,
		snap.Trigger, snap.Author, snap.Description, MarshalJSON(stats), boolInt(snap.Protected), snap.CreatedAt)
	if err != nil {
		return Snapshot{}, false, err
	}
	_, _ = a.DB.Exec(`UPDATE projects SET snapshot_due_at='' WHERE id=?`, projectID)
	a.refreshRefcounts()
	return snap, true, nil
}

func (a *App) workingManifest(projectID string) (Manifest, error) {
	rows, err := a.DB.Query(`SELECT path,blob_sha256,size,mime FROM manifests WHERE project_id=? ORDER BY path`, projectID)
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

func scanSnapshot(row interface{ Scan(...any) error }) (Snapshot, error) {
	var s Snapshot
	var mJSON, statsJSON string
	var protected int
	err := row.Scan(&s.ID, &s.ProjectID, &s.ParentID, &mJSON, &s.ManifestHash, &s.Trigger,
		&s.Author, &s.Description, &statsJSON, &protected, &s.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return s, ErrNotFound
	}
	if err != nil {
		return s, err
	}
	s.Manifest, _ = ParseManifest(mJSON)
	s.ChangeStats = map[string]int{}
	_ = jsonUnmarshal(statsJSON, &s.ChangeStats)
	s.Protected = protected != 0
	return s, nil
}

const snapshotCols = `id,project_id,parent_id,manifest_json,manifest_hash,trigger,author,description,change_stats_json,protected,created_at`

func (a *App) GetSnapshot(p Principal, id string) (Snapshot, error) {
	s, err := scanSnapshot(a.DB.QueryRow(`SELECT `+snapshotCols+` FROM snapshots WHERE id=?`, id))
	if err != nil {
		return s, err
	}
	if _, err := a.GetProject(p, s.ProjectID); err != nil {
		return Snapshot{}, err
	}
	return s, nil
}

func (a *App) ListSnapshots(p Principal, projectID string, limit, offset int) ([]Snapshot, error) {
	if _, err := a.GetProject(p, projectID); err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := a.DB.Query(`SELECT `+snapshotCols+` FROM snapshots WHERE project_id=? ORDER BY created_at DESC LIMIT ? OFFSET ?`, projectID, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Snapshot{}
	for rows.Next() {
		s, err := scanSnapshot(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

func (a *App) CompareSnapshots(p Principal, leftID, rightID string) (string, []PreviewChange, error) {
	left, err := a.GetSnapshot(p, leftID)
	if err != nil {
		return "", nil, err
	}
	right, err := a.GetSnapshot(p, rightID)
	if err != nil {
		return "", nil, err
	}
	if left.ProjectID != right.ProjectID {
		return "", nil, fmt.Errorf("%w: snapshots belong to different projects", ErrInvalid)
	}
	changes := manifestChanges(left.Manifest, right.Manifest)
	diff, err := a.GenerateUnifiedDiff(p, left.ProjectID, left.Manifest, right.Manifest)
	return diff, changes, err
}

func manifestChanges(before, after Manifest) []PreviewChange {
	bm, am := map[string]FileEntry{}, map[string]FileEntry{}
	for _, e := range before {
		bm[e.Path] = e
	}
	for _, e := range after {
		am[e.Path] = e
	}
	out := []PreviewChange{}
	for path, e := range am {
		b, ok := bm[path]
		op := "create"
		if ok && b.SHA256 != e.SHA256 {
			op = "update"
		} else if ok {
			continue
		}
		out = append(out, PreviewChange{Path: path, BeforeSHA: b.SHA256, AfterSHA: e.SHA256, BeforeSize: b.Size, AfterSize: e.Size, Operation: op})
	}
	for path, b := range bm {
		if _, ok := am[path]; !ok {
			out = append(out, PreviewChange{Path: path, BeforeSHA: b.SHA256, BeforeSize: b.Size, Operation: "delete"})
		}
	}
	return out
}

// RestoreSnapshot restores an entire snapshot into the working tree (with a pre-restore snapshot).
func (a *App) RestoreSnapshot(p Principal, projectID, snapshotID string) (Snapshot, int64, error) {
	if !p.Has("files:write") {
		return Snapshot{}, 0, ErrForbidden
	}
	if _, err := a.GetProject(p, projectID); err != nil {
		return Snapshot{}, 0, err
	}
	target, err := a.GetSnapshot(p, snapshotID)
	if err != nil {
		return Snapshot{}, 0, err
	}
	if target.ProjectID != projectID {
		return Snapshot{}, 0, fmt.Errorf("%w: snapshot does not belong to project", ErrInvalid)
	}
	if _, _, err := a.createSnapshotInternal(projectID, "before_restore", p.DisplayName, "Automatic snapshot before restore", true); err != nil {
		return Snapshot{}, 0, err
	}
	inputs := make([]FileInput, 0, len(target.Manifest))
	for _, e := range target.Manifest {
		inputs = append(inputs, FileInput{Path: e.Path, SHA256: e.SHA256, Size: e.Size, MIME: e.MIME})
	}
	rev, _, err := a.WriteFiles(p, projectID, "sync", inputs, "")
	if err != nil {
		return Snapshot{}, 0, err
	}
	created, _, err := a.createSnapshotInternal(projectID, "restore", p.DisplayName, "Restored snapshot "+snapshotID, false)
	return created, rev, err
}

// RestoreFile restores a single file from a snapshot.
func (a *App) RestoreFile(p Principal, projectID, snapshotID, path string) (int64, error) {
	if !p.Has("files:write") {
		return 0, ErrForbidden
	}
	snap, err := a.GetSnapshot(p, snapshotID)
	if err != nil {
		return 0, err
	}
	if snap.ProjectID != projectID {
		return 0, fmt.Errorf("%w: snapshot mismatch", ErrInvalid)
	}
	e, ok := snap.Manifest.Find(path)
	if !ok {
		return 0, ErrNotFound
	}
	rev, _, err := a.WriteFiles(p, projectID, "patch", []FileInput{{Path: path, SHA256: e.SHA256, Size: e.Size, MIME: e.MIME}}, "")
	return rev, err
}

// CreateProjectFromSnapshot forks a project at a specific snapshot state.
func (a *App) CreateProjectFromSnapshot(p Principal, snapshotID, targetWorkspaceID, slug string) (Project, error) {
	snap, err := a.GetSnapshot(p, snapshotID)
	if err != nil {
		return Project{}, err
	}
	src, err := a.GetProject(p, snap.ProjectID)
	if err != nil {
		return Project{}, err
	}
	if targetWorkspaceID == "" {
		targetWorkspaceID = src.WorkspaceID
	}
	dst, err := a.CreateProject(p, targetWorkspaceID, slug, src.Title, src.Classification, src.SecurityProfile, "")
	if err != nil {
		return Project{}, err
	}
	inputs := make([]FileInput, 0, len(snap.Manifest))
	for _, e := range snap.Manifest {
		inputs = append(inputs, FileInput{Path: e.Path, SHA256: e.SHA256, Size: e.Size, MIME: e.MIME})
	}
	if _, _, err := a.WriteFiles(p, dst.ID, "sync", inputs, ""); err != nil {
		return Project{}, err
	}
	return a.GetProject(p, dst.ID)
}

// PruneSnapshots removes unprotected, unreferenced snapshots older than retention.
func (a *App) PruneSnapshots(retention time.Duration) (int, error) {
	if retention <= 0 {
		return 0, nil
	}
	cutoff := FormatTime(time.Now().Add(-retention))
	res, err := a.DB.Exec(`DELETE FROM snapshots WHERE created_at < ? AND protected=0
		AND id NOT IN (SELECT snapshot_id FROM deployments)
		AND id NOT IN (SELECT snapshot_id FROM shares WHERE snapshot_id IS NOT NULL)`, cutoff)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	if n > 0 {
		a.refreshRefcounts()
	}
	return int(n), nil
}

// StartScheduler runs one central, demand-driven timer for due inactivity snapshots and
// expired temporary resources. No per-project goroutines or permanent polling loops.
func (a *App) StartScheduler(ctx context.Context) {
	wake := make(chan struct{}, 1)
	timer := time.NewTimer(time.Hour)
	if !timer.Stop() {
		select {
		case <-timer.C:
		default:
		}
	}
	reset := func() {
		var earliest sql.NullString
		_ = a.DB.QueryRow(`SELECT MIN(snapshot_due_at) FROM projects WHERE snapshot_due_at != ''`).Scan(&earliest)
		d := time.Hour
		if earliest.Valid {
			if due := ParseTime(earliest.String); !due.IsZero() {
				d = time.Until(due)
				if d < 0 {
					d = 0
				}
			}
		}
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		timer.Reset(d)
	}
	reset()
	go func() {
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-wake:
				reset()
			case <-timer.C:
				a.runDueSnapshots()
				a.cleanupExpired()
				reset()
			}
		}
	}()
	a.setWakeScheduler(func() {
		select {
		case wake <- struct{}{}:
		default:
		}
	})
}

func (a *App) runDueSnapshots() {
	rows, err := a.DB.Query(`SELECT id FROM projects WHERE snapshot_due_at != '' AND snapshot_due_at <= ?`, db.Now())
	if err != nil {
		return
	}
	var ids []string
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()
	for _, id := range ids {
		if _, _, err := a.createSnapshotInternal(id, "inactivity", "system", "Automatic inactivity snapshot", false); err != nil {
			slog.Warn("inactivity snapshot failed", "project", id, "err", err)
		}
	}
}

func (a *App) cleanupExpired() {
	now := db.Now()
	_, _ = a.DB.Exec(`DELETE FROM temp_urls WHERE expires_at != '' AND expires_at < ?`, now)
	_, _ = a.DB.Exec(`DELETE FROM upload_sessions WHERE expires_at < ?`, now)
	_, _ = a.DB.Exec(`DELETE FROM sessions WHERE expires_at < ?`, now)
	_, _ = a.DB.Exec(`DELETE FROM oidc_flows WHERE expires_at < ?`, now)
	_, _ = a.DB.Exec(`DELETE FROM oauth_codes WHERE expires_at < ?`, now)
	_, _ = a.DB.Exec(`DELETE FROM live_previews WHERE expires_at != '' AND expires_at <= ?`, now)
	_, _ = a.DB.Exec(`DELETE FROM live_access_grants WHERE expires_at < ?`, now)
	_, _ = a.DB.Exec(`DELETE FROM live_previews WHERE revoked_at != '' AND revoked_at < ?`,
		FormatTime(timeNow().Add(-90*24*time.Hour)))
	_, _ = a.DB.Exec(`DELETE FROM mcp_key_reveals WHERE created_at < ?`, FormatTime(timeNow().Add(-90*24*time.Hour)))
	_, _ = a.Blob.CleanTemps(2 * a.Cfg.TempURLTTL)
	if a.Cfg.SnapshotRetention > 0 {
		_, _ = a.PruneSnapshots(a.Cfg.SnapshotRetention)
	}
}

func jsonUnmarshal(s string, v any) error {
	return json.Unmarshal([]byte(s), v)
}

// NotifyChange wakes the central scheduler after a working-tree modification.
func (a *App) NotifyChange() {
	a.wakeMu.Lock()
	fn := a.wakeScheduler
	a.wakeMu.Unlock()
	if fn != nil {
		fn()
	}
}
