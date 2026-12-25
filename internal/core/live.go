package core

import (
	"database/sql"
	"errors"
	"sync"

	"github.com/all-the-rest/spaces/internal/db"
)

const (
	liveMaxSubscribersPerKey = 64
	liveMaxSubscribersTotal  = 128
)

// LivePreview is a short-lived, revocable session that follows the working
// manifest of a project. The plaintext token is returned only on creation.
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

// CreateLivePreview creates a token for live viewing of the current working tree.
// No snapshot or share is created.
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
		ExpiresAt: FormatTime(timeNow().Add(a.Cfg.TempURLTTL)),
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
	var host sql.NullString
	_ = a.DB.QueryRow(`SELECT w.share_host FROM projects pr JOIN workspaces w ON w.id=pr.workspace_id WHERE pr.id=?`, lp.ProjectID).Scan(&host)
	if host.String == "" {
		return ""
	}
	scheme := "https"
	if a.Cfg.Dev {
		scheme = "http"
	}
	return scheme + "://" + host.String + "/live/" + lp.Token + "/"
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
