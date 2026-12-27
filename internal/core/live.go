package core

import (
	"database/sql"
	"errors"
	"sync"
	"time"

	"github.com/all-the-rest/spaces/internal/db"
)

const (
	liveMaxSubscribersPerKey = 64
	liveMaxSubscribersTotal  = 128
)

// LivePreview is a non-expiring, revocable session that follows the working
// manifest of a project. Access is gated by short-lived grants. The plaintext
// token is returned only on creation.
type LivePreview struct {
	ID        string `json:"id"`
	ProjectID string `json:"project_id"`
	Token     string `json:"token,omitempty"`
	TokenHash string `json:"token_hash,omitempty"`
	ExpiresAt string `json:"expires_at"`
	RevokedAt string `json:"revoked_at"`
	CreatedBy string `json:"created_by"`
	Label     string `json:"label"`
	CreatedAt string `json:"created_at"`
}

const livePreviewCols = `id,project_id,token_hash,expires_at,revoked_at,created_by,label,created_at`

func scanLivePreview(row interface{ Scan(...any) error }) (LivePreview, error) {
	var lp LivePreview
	err := row.Scan(&lp.ID, &lp.ProjectID, &lp.TokenHash, &lp.ExpiresAt, &lp.RevokedAt,
		&lp.CreatedBy, &lp.Label, &lp.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return LivePreview{}, ErrNotFound
	}
	return lp, err
}

// CreateLivePreview creates a non-expiring, revocable token for live viewing of
// the current working tree. Opening the preview requires a short-lived access
// grant. No snapshot or share is created.
func (a *App) CreateLivePreview(p Principal, projectID string) (LivePreview, error) {
	if !p.Has("shares:write") {
		return LivePreview{}, ErrForbidden
	}
	if _, err := a.GetProject(p, projectID); err != nil {
		return LivePreview{}, err
	}
	if err := a.ExternalAllowed(projectID, true); err != nil {
		return LivePreview{}, err
	}
	token := NewToken()
	lp := LivePreview{
		ID: NewID("lvp_"), ProjectID: projectID, Token: token, TokenHash: HashToken(token),
		CreatedBy: p.DisplayName, Label: "Live preview", CreatedAt: db.Now(),
	}
	_, err := a.DB.Exec(`INSERT INTO live_previews(id,project_id,token_hash,expires_at,revoked_at,created_by,label,created_at)
		VALUES(?,?,?,?,?,?,?,?)`, lp.ID, lp.ProjectID, lp.TokenHash, lp.ExpiresAt, lp.RevokedAt,
		lp.CreatedBy, lp.Label, lp.CreatedAt)
	if err != nil {
		return LivePreview{}, err
	}
	return lp, nil
}

// MintLiveAccessGrant authorizes a principal for a live preview and creates a
// single-use, 24-hour grant for the share-origin handoff.
func (a *App) MintLiveAccessGrant(p Principal, liveToken string) (string, LivePreview, error) {
	lp, err := a.ResolveLivePreview(liveToken)
	if err != nil {
		return "", LivePreview{}, err
	}
	if _, err := a.GetProject(p, lp.ProjectID); err != nil {
		return "", LivePreview{}, err
	}
	if !p.Has("files:read") {
		return "", LivePreview{}, ErrForbidden
	}
	grantToken := NewToken()
	_, err = a.DB.Exec(`INSERT INTO live_access_grants(id,live_preview_id,token_hash,user_id,expires_at,consumed_at,created_at)
		VALUES(?,?,?,?,?,'',?)`,
		NewID("lag_"), lp.ID, HashToken(grantToken), p.UserID,
		FormatTime(timeNow().Add(24*time.Hour)), db.Now())
	if err != nil {
		return "", LivePreview{}, err
	}
	return grantToken, lp, nil
}

// ConsumeLiveAccessGrant burns a single-use handoff grant and rotates it into
// a consumed session grant for the live preview it was minted for.
func (a *App) ConsumeLiveAccessGrant(grantToken, liveToken, expectedWorkspaceID string) (string, LivePreview, error) {
	lp, err := a.ResolveLivePreview(liveToken)
	if err != nil {
		return "", LivePreview{}, ErrNotFound
	}
	if a.LivePreviewWorkspaceID(lp) != expectedWorkspaceID {
		return "", LivePreview{}, ErrForbidden
	}
	var id, userID, expiresAt, consumedAt string
	err = a.DB.QueryRow(`SELECT live_preview_id,user_id,expires_at,consumed_at FROM live_access_grants WHERE token_hash=?`,
		HashToken(grantToken)).Scan(&id, &userID, &expiresAt, &consumedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return "", LivePreview{}, ErrForbidden
	}
	if err != nil {
		return "", LivePreview{}, err
	}
	if id != lp.ID || consumedAt != "" {
		return "", LivePreview{}, ErrForbidden
	}
	exp, parseErr := db.ParseTime(expiresAt)
	if parseErr != nil || !timeNow().Before(exp) {
		return "", LivePreview{}, ErrForbidden
	}
	now := db.Now()
	result, err := a.DB.Exec(`UPDATE live_access_grants SET consumed_at=?,expires_at=? WHERE token_hash=? AND live_preview_id=? AND consumed_at='' AND expires_at>?`,
		now, now, HashToken(grantToken), lp.ID, now)
	if err != nil {
		return "", LivePreview{}, err
	}
	updated, err := result.RowsAffected()
	if err != nil {
		return "", LivePreview{}, err
	}
	if updated != 1 {
		return "", LivePreview{}, ErrForbidden
	}
	sessionToken := NewToken()
	_, err = a.DB.Exec(`INSERT INTO live_access_grants(id,live_preview_id,token_hash,user_id,expires_at,consumed_at,created_at)
		VALUES(?,?,?,?,?,?,?)`,
		NewID("lag_"), lp.ID, HashToken(sessionToken), userID,
		FormatTime(timeNow().Add(24*time.Hour)), now, db.Now())
	if err != nil {
		return "", LivePreview{}, err
	}
	return sessionToken, lp, nil
}

// ValidateLiveAccessGrant checks a rotated, consumed session grant on the share
// origin and returns its expiry.
func (a *App) ValidateLiveAccessGrant(grantToken, liveToken string) (time.Time, error) {
	lp, err := a.ResolveLivePreview(liveToken)
	if err != nil {
		return time.Time{}, ErrNotFound
	}
	var id, expiresAt, consumedAt string
	err = a.DB.QueryRow(`SELECT live_preview_id,expires_at,consumed_at FROM live_access_grants WHERE token_hash=?`,
		HashToken(grantToken)).Scan(&id, &expiresAt, &consumedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, ErrForbidden
	}
	if err != nil {
		return time.Time{}, err
	}
	if id != lp.ID || consumedAt == "" {
		return time.Time{}, ErrForbidden
	}
	exp, parseErr := db.ParseTime(expiresAt)
	if parseErr != nil || !timeNow().Before(exp) {
		return time.Time{}, ErrForbidden
	}
	return exp, nil
}

// LivePreviewWorkspaceID returns the workspace containing a live preview's project.
func (a *App) LivePreviewWorkspaceID(lp LivePreview) string {
	var workspaceID string
	_ = a.DB.QueryRow(`SELECT workspace_id FROM projects WHERE id=?`, lp.ProjectID).Scan(&workspaceID)
	return workspaceID
}

// ResolveLivePreview validates a plaintext live-preview token.
func (a *App) ResolveLivePreview(token string) (LivePreview, error) {
	if len(token) != 64 {
		return LivePreview{}, ErrNotFound
	}
	lp, err := scanLivePreview(a.DB.QueryRow(`SELECT `+livePreviewCols+` FROM live_previews WHERE token_hash=?`, HashToken(token)))
	if err != nil {
		return LivePreview{}, ErrNotFound
	}
	if lp.RevokedAt != "" {
		return LivePreview{}, ErrNotFound
	}
	if exp := ParseTime(lp.ExpiresAt); !exp.IsZero() && timeNow().After(exp) {
		return LivePreview{}, ErrNotFound
	}
	return lp, nil
}

// RevokeLivePreview invalidates a live-preview session immediately.
func (a *App) RevokeLivePreview(p Principal, id string) error {
	if !p.Has("shares:write") {
		return ErrForbidden
	}
	lp, err := scanLivePreview(a.DB.QueryRow(`SELECT `+livePreviewCols+` FROM live_previews WHERE id=?`, id))
	if err != nil {
		return err
	}
	if _, err := a.GetProject(p, lp.ProjectID); err != nil {
		return err
	}
	_, err = a.DB.Exec(`UPDATE live_previews SET revoked_at=? WHERE id=?`, db.Now(), id)
	return err
}

// LivePreviewManifest resolves the current working manifest and revision of a
// validated live preview, analogous to ShareManifest.
func (a *App) LivePreviewManifest(lp LivePreview) (Manifest, Project, int64, error) {
	pr, err := scanProject(a.DB.QueryRow(`SELECT `+projectCols+` FROM projects WHERE id=?`, lp.ProjectID))
	if err != nil {
		return nil, pr, 0, ErrNotFound
	}
	if err := a.ExternalAllowed(pr.ID, true); err != nil && pr.Classification == "RED" {
		return nil, pr, 0, ErrClassified
	}
	rows, err := a.DB.Query(`SELECT path, blob_sha256, size, mime FROM manifests WHERE project_id=? ORDER BY path`, pr.ID)
	if err != nil {
		return nil, pr, 0, err
	}
	defer rows.Close()
	m := Manifest{}
	for rows.Next() {
		var e FileEntry
		if err := rows.Scan(&e.Path, &e.SHA256, &e.Size, &e.MIME); err != nil {
			return nil, pr, 0, err
		}
		m = append(m, e)
	}
	if err := rows.Err(); err != nil {
		return nil, pr, 0, err
	}
	return m, pr, pr.CurrentRevision, nil
}

// LivePreviewURL returns the absolute share-origin viewer URL for a live preview.
func (a *App) LivePreviewURL(lp LivePreview) string {
	host := a.ShareHostForLivePreview(lp)
	if host == "" {
		return ""
	}
	scheme := "https"
	if a.Cfg.Dev {
		scheme = "http"
	}
	return scheme + "://" + host + "/live/" + lp.Token + "/"
}

// ShareHostForLivePreview returns the configured share host for a live preview's project.
func (a *App) ShareHostForLivePreview(lp LivePreview) string {
	var host sql.NullString
	_ = a.DB.QueryRow(`SELECT w.share_host FROM projects pr JOIN workspaces w ON w.id=pr.workspace_id WHERE pr.id=?`, lp.ProjectID).Scan(&host)
	return host.String
}

// Revision returns the current working revision of a project for SSE streams.
func (a *App) Revision(projectID string) (int64, error) {
	var rev int64
	err := a.DB.QueryRow(`SELECT current_revision FROM projects WHERE id=?`, projectID).Scan(&rev)
	return rev, err
}

// Central on-demand event broker: no polling loops and no per-project goroutines.
// Subscribers receive a non-blocking signal on a buffered channel of size 1.

func (a *App) subscribe(key string) (<-chan struct{}, func(), error) {
	ch := make(chan struct{}, 1)
	a.liveMu.Lock()
	if a.liveSubs == nil {
		a.liveSubs = make(map[string]map[chan struct{}]struct{})
	}
	total := 0
	for _, subs := range a.liveSubs {
		total += len(subs)
	}
	if len(a.liveSubs[key]) >= liveMaxSubscribersPerKey || total >= liveMaxSubscribersTotal {
		a.liveMu.Unlock()
		return nil, nil, ErrTooLarge
	}
	if a.liveSubs[key] == nil {
		a.liveSubs[key] = make(map[chan struct{}]struct{})
	}
	a.liveSubs[key][ch] = struct{}{}
	a.liveMu.Unlock()
	var once sync.Once
	cancel := func() {
		once.Do(func() {
			a.liveMu.Lock()
			defer a.liveMu.Unlock()
			delete(a.liveSubs[key], ch)
			if len(a.liveSubs[key]) == 0 {
				delete(a.liveSubs, key)
			}
		})
	}
	return ch, cancel, nil
}

func (a *App) notify(key string) {
	a.liveMu.Lock()
	chans := make([]chan struct{}, 0, len(a.liveSubs[key]))
	for ch := range a.liveSubs[key] {
		chans = append(chans, ch)
	}
	a.liveMu.Unlock()
	for _, ch := range chans {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

func closedSignal() <-chan struct{} {
	ch := make(chan struct{})
	close(ch)
	return ch
}

// SubscribeProjectErr signals on working-revision changes and reports capacity exhaustion.
func (a *App) SubscribeProjectErr(projectID string) (<-chan struct{}, func(), error) {
	return a.subscribe("rev:" + projectID)
}

// SubscribeDeploymentErr signals on active-deployment changes and reports capacity exhaustion.
func (a *App) SubscribeDeploymentErr(workspaceID, slug string) (<-chan struct{}, func(), error) {
	return a.subscribe("dep:" + workspaceID + ":" + slug)
}

// SubscribeProject signals on working-revision changes. On capacity exhaustion
// it returns an already-closed channel so the caller can reject the stream.
func (a *App) SubscribeProject(projectID string) (<-chan struct{}, func()) {
	ch, cancel, err := a.SubscribeProjectErr(projectID)
	if err != nil {
		return closedSignal(), func() {}
	}
	return ch, cancel
}

// SubscribeDeployment signals on active-deployment changes for a slug.
func (a *App) SubscribeDeployment(workspaceID, slug string) (<-chan struct{}, func()) {
	ch, cancel, err := a.SubscribeDeploymentErr(workspaceID, slug)
	if err != nil {
		return closedSignal(), func() {}
	}
	return ch, cancel
}

// NotifyProjectRevision broadcasts a working-tree revision change.
func (a *App) NotifyProjectRevision(projectID string) { a.notify("rev:" + projectID) }

// NotifyDeploymentChange broadcasts an active-deployment change.
func (a *App) NotifyDeploymentChange(workspaceID, slug string) {
	a.notify("dep:" + workspaceID + ":" + slug)
}
