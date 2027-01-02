package core

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/all-the-rest/spaces/internal/db"
)

func validClassification(c string) bool {
	switch c {
	case "GREEN", "YELLOW", "RED", "UNCLASSIFIED":
		return true
	}
	return false
}

// ExternalAllowed enforces GREEN/YELLOW/RED/UNCLASSIFIED and workspace policy.
func (a *App) ExternalAllowed(projectID string, explicitConfirm bool) error {
	_, err := a.externalProfile(projectID, "", explicitConfirm)
	return err
}

// PublicationProfile resolves the current profile only after checking that the
// project still belongs to the requested host and may be served externally.
func (a *App) PublicationProfile(projectID, workspaceID string) (string, error) {
	return a.externalProfile(projectID, workspaceID, true)
}

func (a *App) externalProfile(projectID, workspaceID string, explicitConfirm bool) (string, error) {
	admin := Principal{IsAdmin: true, Scopes: map[string]bool{"admin": true, "projects:read": true}}
	pr, err := a.GetProject(admin, projectID)
	if err != nil {
		return "", err
	}
	if workspaceID != "" && pr.WorkspaceID != workspaceID {
		return "", ErrNotFound
	}
	w, err := a.GetWorkspace(admin, pr.WorkspaceID)
	if err != nil {
		return "", err
	}
	if err := classificationAllowed(pr.Classification, w.ClassificationPolicy, explicitConfirm); err != nil {
		return "", err
	}
	if pr.SecurityProfile != "" {
		return pr.SecurityProfile, nil
	}
	return w.SecurityProfile, nil
}

func classificationAllowed(classification, policy string, explicitConfirm bool) error {
	switch classification {
	case "RED":
		return ErrClassified
	case "YELLOW":
		if !explicitConfirm {
			return fmt.Errorf("%w: YELLOW requires explicit confirmation", ErrClassified)
		}
		return nil
	case "GREEN":
		return nil
	default: // UNCLASSIFIED or empty
		switch policy {
		case "restrictive":
			return ErrClassified
		case "confirm":
			if !explicitConfirm {
				return fmt.Errorf("%w: workspace policy requires confirmation", ErrClassified)
			}
			return nil
		default:
			return nil
		}
	}
}

// ValidateProject checks a working manifest before publication.
func (a *App) ValidateProject(p Principal, projectID string) ([]string, error) {
	pr, err := a.GetProject(p, projectID)
	if err != nil {
		return nil, err
	}
	manifest, err := a.ListFiles(p, projectID)
	if err != nil {
		return nil, err
	}
	issues := []string{}
	if len(manifest) == 0 {
		issues = append(issues, "project has no files")
	}
	hasIndex := false
	for _, e := range manifest {
		if e.Path == "index.html" {
			hasIndex = true
		}
		if strings.HasPrefix(e.Path, ".") || strings.Contains(e.Path, "//") {
			issues = append(issues, "unsafe path: "+e.Path)
		}
	}
	if !hasIndex {
		issues = append(issues, "missing index.html")
	}
	if err := a.ExternalAllowed(projectID, true); err != nil && pr.Classification == "RED" {
		issues = append(issues, "RED classification blocks external release")
	}
	return issues, nil
}

// PublishProject creates an immutable snapshot and atomically activates a deployment.
func (a *App) PublishProject(p Principal, projectID, slug string, explicitConfirm bool) (Deployment, Snapshot, error) {
	return a.PublishProjectWithOptions(p, projectID, slug, explicitConfirm, nil)
}

// PublishProjectWithOptions is PublishProject with an optional per-deployment
// search-indexing opt-in (#47). nil inherits the previous active deployment
// for the same slug (default false = noindex). Confidential profiles can
// never be opted in.
func (a *App) PublishProjectWithOptions(p Principal, projectID, slug string, explicitConfirm bool, allowIndexing *bool) (Deployment, Snapshot, error) {
	if !p.Has("deployments:write") {
		return Deployment{}, Snapshot{}, ErrForbidden
	}
	pr, err := a.GetProject(p, projectID)
	if err != nil {
		return Deployment{}, Snapshot{}, err
	}
	if err := a.ExternalAllowed(projectID, explicitConfirm); err != nil {
		return Deployment{}, Snapshot{}, err
	}
	issues, err := a.ValidateProject(p, projectID)
	if err != nil {
		return Deployment{}, Snapshot{}, err
	}
	if len(issues) > 0 {
		return Deployment{}, Snapshot{}, fmt.Errorf("%w: %s", ErrInvalid, strings.Join(issues, "; "))
	}
	if slug == "" {
		slug = pr.Slug
	}
	if !validSlug(slug) {
		return Deployment{}, Snapshot{}, fmt.Errorf("%w: invalid slug", ErrInvalid)
	}
	w, err := a.GetWorkspace(p, pr.WorkspaceID)
	if err != nil {
		return Deployment{}, Snapshot{}, err
	}
	if allowIndexing != nil && *allowIndexing {
		profile := w.SecurityProfile
		if pr.SecurityProfile != "" {
			profile = pr.SecurityProfile
		}
		if profile == "confidential" {
			return Deployment{}, Snapshot{}, fmt.Errorf("%w: search indexing cannot be enabled for confidential profiles", ErrInvalid)
		}
	}
	snap, _, err := a.createSnapshotInternal(projectID, "publish", p.DisplayName, "Snapshot at publication", true)
	if err != nil {
		return Deployment{}, Snapshot{}, err
	}
	// If manifest is identical to last snapshot, createSnapshotInternal returned zero Snapshot.
	if snap.ID == "" {
		var sid string
		if err := a.DB.QueryRow(`SELECT id FROM snapshots WHERE project_id=? ORDER BY created_at DESC, rowid DESC LIMIT 1`, projectID).Scan(&sid); err != nil {
			return Deployment{}, Snapshot{}, err
		}
		snap, err = a.GetSnapshot(p, sid)
		if err != nil {
			return Deployment{}, Snapshot{}, err
		}
	}
	// Read policy and active deployment in the same SQLite snapshot as activation.
	// A competing writer invalidates the snapshot rather than losing an opt-out.
	tx, err := a.DB.Begin()
	if err != nil {
		return Deployment{}, Snapshot{}, err
	}
	defer tx.Rollback()
	confidential, err := confidentialProject(tx, projectID)
	if err != nil {
		return Deployment{}, Snapshot{}, err
	}
	if confidential && allowIndexing != nil && *allowIndexing {
		return Deployment{}, Snapshot{}, ErrInvalid
	}
	active, err := scanDeployment(tx.QueryRow(`SELECT `+deploymentCols+`
		FROM deployments WHERE project_id=? AND slug=? AND active=1 LIMIT 1`, projectID, slug))
	if err != nil && !errors.Is(err, ErrNotFound) {
		return Deployment{}, Snapshot{}, err
	}
	effectiveAllowIndexing := false
	if allowIndexing != nil {
		effectiveAllowIndexing = *allowIndexing
	} else if err == nil && !confidential {
		effectiveAllowIndexing = active.AllowIndexing
	}
	if err == nil {
		var activeHash string
		snapErr := tx.QueryRow(`SELECT manifest_hash FROM snapshots WHERE id=?`, active.SnapshotID).Scan(&activeHash)
		if snapErr != nil {
			return Deployment{}, Snapshot{}, snapErr
		}
		if activeHash == snap.ManifestHash {
			if effectiveAllowIndexing != active.AllowIndexing {
				if _, err := tx.Exec(`UPDATE deployments SET allow_indexing=? WHERE id=?`, boolInt(effectiveAllowIndexing), active.ID); err != nil {
					return Deployment{}, Snapshot{}, deploymentWriteError(err)
				}
				active.AllowIndexing = effectiveAllowIndexing
			}
			return active, snap, tx.Commit()
		}
	}
	publishURL := "https://" + w.PublishHost + "/" + slug + "/"
	dep := Deployment{ID: NewID("dep_"), ProjectID: projectID, SnapshotID: snap.ID, Slug: slug, PublishURL: publishURL, Active: true, AllowIndexing: effectiveAllowIndexing, CreatedAt: db.Now()}
	if _, err := tx.Exec(`UPDATE deployments SET active=0 WHERE project_id=? AND slug=?`, projectID, slug); err != nil {
		return Deployment{}, Snapshot{}, deploymentWriteError(err)
	}
	if _, err := tx.Exec(`INSERT INTO deployments(id,project_id,snapshot_id,slug,publish_url,active,allow_indexing,created_at) VALUES(?,?,?,?,?,1,?,?)`,
		dep.ID, dep.ProjectID, dep.SnapshotID, dep.Slug, dep.PublishURL, boolInt(dep.AllowIndexing), dep.CreatedAt); err != nil {
		return Deployment{}, Snapshot{}, err
	}
	if _, err := tx.Exec(`UPDATE projects SET publish_domain=?,publish_url=?,updated_at=? WHERE id=?`, w.BaseDomain, publishURL, db.Now(), projectID); err != nil {
		return Deployment{}, Snapshot{}, err
	}
	if err := tx.Commit(); err != nil {
		return Deployment{}, Snapshot{}, err
	}
	a.NotifyDeploymentChange(w.ID, dep.Slug)
	return dep, snap, nil
}

func deploymentWriteError(err error) error {
	var sqliteErr interface{ Code() int }
	if errors.As(err, &sqliteErr) && sqliteErr.Code()&0xff == 5 { // SQLITE_BUSY, including BUSY_SNAPSHOT
		return fmt.Errorf("%w: concurrent deployment change; retry", ErrConflict)
	}
	return err
}

func confidentialProject(tx *sql.Tx, id string) (bool, error) {
	var profile string
	err := tx.QueryRow(`SELECT COALESCE(NULLIF(p.security_profile,''),w.security_profile)
		FROM projects p JOIN workspaces w ON w.id=p.workspace_id WHERE p.id=?`, id).Scan(&profile)
	return profile == "confidential", err
}

func (a *App) UnpublishProject(p Principal, projectID string) (int64, error) {
	if !p.Has("deployments:write") {
		return 0, ErrForbidden
	}
	pr, err := a.GetProject(p, projectID)
	if err != nil {
		return 0, err
	}
	rows, err := a.DB.Query(`SELECT DISTINCT slug FROM deployments WHERE project_id=? AND active=1`, projectID)
	if err != nil {
		return 0, err
	}
	var slugs []string
	for rows.Next() {
		var slug string
		if rows.Scan(&slug) == nil {
			slugs = append(slugs, slug)
		}
	}
	rows.Close()
	res, err := a.DB.Exec(`UPDATE deployments SET active=0 WHERE project_id=? AND active=1`, projectID)
	if err != nil {
		return 0, err
	}
	for _, slug := range slugs {
		a.NotifyDeploymentChange(pr.WorkspaceID, slug)
	}
	return res.RowsAffected()
}

const deploymentCols = `id,project_id,snapshot_id,slug,publish_url,active,created_at,allow_indexing`

func scanDeployment(row interface{ Scan(...any) error }) (Deployment, error) {
	var d Deployment
	var active, allowIndexing int
	err := row.Scan(&d.ID, &d.ProjectID, &d.SnapshotID, &d.Slug, &d.PublishURL, &active, &d.CreatedAt, &allowIndexing)
	d.Active = active != 0
	d.AllowIndexing = allowIndexing != 0
	if errors.Is(err, sql.ErrNoRows) {
		return d, ErrNotFound
	}
	return d, err
}

func (a *App) ListDeployments(p Principal, projectID string) ([]Deployment, error) {
	if _, err := a.GetProject(p, projectID); err != nil {
		return nil, err
	}
	rows, err := a.DB.Query(`SELECT id,project_id,snapshot_id,slug,publish_url,active,created_at,allow_indexing FROM deployments WHERE project_id=? ORDER BY created_at DESC, rowid DESC`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Deployment{}
	for rows.Next() {
		d, err := scanDeployment(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// RollbackDeployment reactivates the deployment preceding the given one.
func (a *App) RollbackDeployment(p Principal, deploymentID string) (Deployment, error) {
	if !p.Has("deployments:write") {
		return Deployment{}, ErrForbidden
	}
	cur, err := scanDeployment(a.DB.QueryRow(`SELECT id,project_id,snapshot_id,slug,publish_url,active,created_at,allow_indexing FROM deployments WHERE id=?`, deploymentID))
	if err != nil {
		return Deployment{}, err
	}
	if _, err := a.GetProject(p, cur.ProjectID); err != nil {
		return Deployment{}, err
	}
	prev, err := scanDeployment(a.DB.QueryRow(`SELECT id,project_id,snapshot_id,slug,publish_url,active,created_at,allow_indexing
		FROM deployments WHERE project_id=? AND slug=? AND
		(created_at<? OR (created_at=? AND rowid < (SELECT rowid FROM deployments WHERE id=?)))
		ORDER BY created_at DESC, rowid DESC LIMIT 1`,
		cur.ProjectID, cur.Slug, cur.CreatedAt, cur.CreatedAt, cur.ID))
	if err != nil {
		return Deployment{}, fmt.Errorf("%w: no previous deployment to roll back to", ErrNotFound)
	}
	// Compare content hashes of the active deployment and the predecessor: an
	// identity rollback must not notify open pages.
	var activeHash, prevHash string
	if active, err := scanDeployment(a.DB.QueryRow(`SELECT `+deploymentCols+`
		FROM deployments WHERE project_id=? AND slug=? AND active=1 LIMIT 1`, cur.ProjectID, cur.Slug)); err == nil {
		if s, err := GetSnapshotByID(a.DB, active.SnapshotID); err == nil {
			activeHash = s.ManifestHash
		}
	}
	if s, err := GetSnapshotByID(a.DB, prev.SnapshotID); err == nil {
		prevHash = s.ManifestHash
	}
	tx, err := a.DB.Begin()
	if err != nil {
		return Deployment{}, err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`UPDATE deployments SET active=0 WHERE project_id=? AND slug=?`, cur.ProjectID, cur.Slug); err != nil {
		return Deployment{}, err
	}
	confidential, err := confidentialProject(tx, cur.ProjectID)
	if err != nil {
		return Deployment{}, err
	}
	if err := tx.QueryRow(`UPDATE deployments SET active=1,allow_indexing=CASE WHEN ? THEN 0 ELSE allow_indexing END
		WHERE id=? RETURNING allow_indexing`, confidential, prev.ID).Scan(&prev.AllowIndexing); err != nil {
		return Deployment{}, err
	}
	if err := tx.Commit(); err != nil {
		return Deployment{}, err
	}
	if activeHash != prevHash {
		var workspaceID string
		_ = a.DB.QueryRow(`SELECT workspace_id FROM projects WHERE id=?`, cur.ProjectID).Scan(&workspaceID)
		a.NotifyDeploymentChange(workspaceID, prev.Slug)
	}
	prev.Active = true
	return prev, nil
}

// ActiveDeployment resolves a public slug on a workspace's publish host.
func (a *App) ActiveDeployment(workspaceID, slug string) (Deployment, error) {
	return scanDeployment(a.DB.QueryRow(`SELECT d.id,d.project_id,d.snapshot_id,d.slug,d.publish_url,d.active,d.created_at,d.allow_indexing
		FROM deployments d JOIN projects pr ON pr.id=d.project_id
		WHERE pr.workspace_id=? AND d.slug=? AND d.active=1 LIMIT 1`, workspaceID, slug))
}

type ShareOptions struct {
	ProjectID    string `json:"project_id"`
	Label        string `json:"label"`
	Password     string `json:"password,omitempty"`
	ExpiresAt    string `json:"expires_at,omitempty"`
	SnapshotID   string `json:"snapshot_id,omitempty"`
	DeploymentID string `json:"deployment_id,omitempty"`
	Email        string `json:"email,omitempty"`
	ConfirmClass bool   `json:"confirm_classification,omitempty"`
}

// CreateShare creates an independent, cryptographically random protected share.
func (a *App) CreateShare(p Principal, opts ShareOptions) (Share, error) {
	if !p.Has("shares:write") {
		return Share{}, ErrForbidden
	}
	_, err := a.GetProject(p, opts.ProjectID)
	if err != nil {
		return Share{}, err
	}
	// A share may never reference a snapshot or deployment from another project.
	if opts.SnapshotID != "" {
		var owner string
		if err := a.DB.QueryRow(`SELECT project_id FROM snapshots WHERE id=?`, opts.SnapshotID).Scan(&owner); err != nil || owner != opts.ProjectID {
			return Share{}, fmt.Errorf("%w: snapshot does not belong to project", ErrInvalid)
		}
	}
	if opts.DeploymentID != "" {
		var owner string
		if err := a.DB.QueryRow(`SELECT project_id FROM deployments WHERE id=?`, opts.DeploymentID).Scan(&owner); err != nil || owner != opts.ProjectID {
			return Share{}, fmt.Errorf("%w: deployment does not belong to project", ErrInvalid)
		}
	}
	if err := a.ExternalAllowed(opts.ProjectID, opts.ConfirmClass); err != nil {
		return Share{}, err
	}
	token := NewToken()
	s := Share{
		ID: NewID("shr_"), ProjectID: opts.ProjectID, Token: token, TokenHash: HashToken(token),
		ExpiresAt: opts.ExpiresAt, SnapshotID: opts.SnapshotID, DeploymentID: opts.DeploymentID,
		Label: opts.Label, CreatedAt: db.Now(),
	}
	if opts.Password != "" {
		s.PasswordHash, err = hashPassword(opts.Password)
		if err != nil {
			return Share{}, err
		}
	}
	if opts.Email != "" {
		s.EmailHash = HashToken(strings.ToLower(opts.Email))
	}
	_, err = a.DB.Exec(`INSERT INTO shares(id,project_id,token_hash,password_hash,expires_at,snapshot_id,deployment_id,email_hash,label,created_at)
		VALUES(?,?,?,?,?,?,?,?,?,?)`, s.ID, s.ProjectID, s.TokenHash, s.PasswordHash, s.ExpiresAt,
		nullStr(s.SnapshotID), nullStr(s.DeploymentID), s.EmailHash, s.Label, s.CreatedAt)
	if err != nil {
		return Share{}, err
	}
	return s, nil
}

// CreatePreview creates a short-lived private preview share of the current working state.
func (a *App) CreatePreview(p Principal, projectID string) (Share, error) {
	if !p.Has("shares:write") {
		return Share{}, ErrForbidden
	}
	if _, err := a.GetProject(p, projectID); err != nil {
		return Share{}, err
	}
	snap, _, err := a.createSnapshotInternal(projectID, "preview", p.DisplayName, "Private preview", false)
	if err != nil {
		return Share{}, err
	}
	sid := snap.ID
	if sid == "" {
		_ = a.DB.QueryRow(`SELECT id FROM snapshots WHERE project_id=? ORDER BY created_at DESC LIMIT 1`, projectID).Scan(&sid)
	}
	return a.CreateShare(p, ShareOptions{
		ProjectID: projectID, Label: "Private preview", SnapshotID: sid,
		ExpiresAt: FormatTime(time.Now().Add(a.Cfg.TempURLTTL)), ConfirmClass: true,
	})
}

// PreviewURL returns the absolute share-origin URL for a newly created share.
func (a *App) PreviewURL(sh Share) string {
	var host sql.NullString
	_ = a.DB.QueryRow(`SELECT w.share_host FROM projects pr JOIN workspaces w ON w.id=pr.workspace_id WHERE pr.id=?`, sh.ProjectID).Scan(&host)
	shareHost := host.String
	if shareHost == "" {
		return ""
	}
	scheme := "https"
	if a.Cfg.Dev {
		scheme = "http"
	}
	return scheme + "://" + shareHost + "/" + sh.Token + "/"
}

func scanShare(row interface{ Scan(...any) error }) (Share, error) {
	var s Share
	err := row.Scan(&s.ID, &s.ProjectID, &s.TokenHash, &s.PasswordHash, &s.ExpiresAt, &s.RevokedAt,
		&s.SnapshotID, &s.DeploymentID, &s.EmailHash, &s.Label, &s.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return s, ErrNotFound
	}
	return s, err
}

const shareCols = `id,project_id,token_hash,password_hash,expires_at,revoked_at,COALESCE(snapshot_id,''),COALESCE(deployment_id,''),email_hash,label,created_at`

func (a *App) ListShares(p Principal, projectID string) ([]Share, error) {
	if _, err := a.GetProject(p, projectID); err != nil {
		return nil, err
	}
	rows, err := a.DB.Query(`SELECT `+shareCols+` FROM shares WHERE project_id=? ORDER BY created_at DESC`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Share{}
	for rows.Next() {
		s, err := scanShare(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

func (a *App) UpdateShare(p Principal, id, label, password, expiresAt string) (Share, error) {
	if !p.Has("shares:write") {
		return Share{}, ErrForbidden
	}
	s, err := scanShare(a.DB.QueryRow(`SELECT `+shareCols+` FROM shares WHERE id=?`, id))
	if err != nil {
		return Share{}, err
	}
	if _, err := a.GetProject(p, s.ProjectID); err != nil {
		return Share{}, err
	}
	if label != "" {
		s.Label = label
	}
	if expiresAt != "" {
		s.ExpiresAt = expiresAt
	}
	if password != "" {
		s.PasswordHash, err = hashPassword(password)
		if err != nil {
			return Share{}, err
		}
	}
	_, err = a.DB.Exec(`UPDATE shares SET label=?,password_hash=?,expires_at=? WHERE id=?`, s.Label, s.PasswordHash, s.ExpiresAt, s.ID)
	return s, err
}

func (a *App) RevokeShare(p Principal, id string) error {
	if !p.Has("shares:write") {
		return ErrForbidden
	}
	s, err := scanShare(a.DB.QueryRow(`SELECT `+shareCols+` FROM shares WHERE id=?`, id))
	if err != nil {
		return err
	}
	if _, err := a.GetProject(p, s.ProjectID); err != nil {
		return err
	}
	_, err = a.DB.Exec(`UPDATE shares SET revoked_at=? WHERE id=?`, db.Now(), id)
	return err
}

// ResolveShare returns a valid share by its token. Caller must validate password if required.
func (a *App) ResolveShare(token string) (Share, error) {
	if len(token) != 64 {
		return Share{}, ErrNotFound
	}
	s, err := scanShare(a.DB.QueryRow(`SELECT `+shareCols+` FROM shares WHERE token_hash=?`, HashToken(token)))
	if err != nil {
		return Share{}, ErrNotFound
	}
	if s.RevokedAt != "" {
		return Share{}, ErrNotFound
	}
	if s.ExpiresAt != "" {
		exp := ParseTime(s.ExpiresAt)
		if !exp.IsZero() && timeNow().After(exp) {
			return Share{}, ErrNotFound
		}
	}
	return s, nil
}

// ShareManifest resolves the immutable manifest a share serves (snapshot or deployment).
func (a *App) ShareManifest(s Share) (Manifest, Project, error) {
	var pr Project
	pr, err := scanProject(a.DB.QueryRow(`SELECT `+projectCols+` FROM projects WHERE id=?`, s.ProjectID))
	if err != nil {
		return nil, pr, ErrNotFound
	}
	if err := a.ExternalAllowed(pr.ID, true); err != nil && pr.Classification == "RED" {
		return nil, pr, ErrClassified
	}
	var snapID string
	if s.SnapshotID != "" {
		snapID = s.SnapshotID
	} else if s.DeploymentID != "" {
		_ = a.DB.QueryRow(`SELECT snapshot_id FROM deployments WHERE id=?`, s.DeploymentID).Scan(&snapID)
	} else {
		_ = a.DB.QueryRow(`SELECT snapshot_id FROM deployments WHERE project_id=? AND active=1 LIMIT 1`, pr.ID).Scan(&snapID)
	}
	if snapID == "" {
		return nil, pr, ErrNotFound
	}
	snap, err := GetSnapshotByID(a.DB, snapID)
	if err != nil || snap.ProjectID != pr.ID {
		return nil, pr, ErrNotFound
	}
	return snap.Manifest, pr, nil
}

func GetSnapshotByID(conn *sql.DB, id string) (Snapshot, error) {
	return scanSnapshot(conn.QueryRow(`SELECT `+snapshotCols+` FROM snapshots WHERE id=?`, id))
}

func (a *App) ValidateSharePassword(s Share, password string) bool {
	if s.PasswordHash == "" {
		return true
	}
	ok, err := verifyPassword(s.PasswordHash, password)
	return err == nil && ok
}

// PBKDF2-HMAC-SHA256 password hashing (stdlib only, no external crypto dependency).
func hashPassword(pw string) (string, error) {
	salt := make([]byte, 16)
	randomFill(salt)
	dk := pbkdf2([]byte(pw), salt, 100000, 32)
	return fmt.Sprintf("pbkdf2$100000$%s$%s", base64.RawStdEncoding.EncodeToString(salt), base64.RawStdEncoding.EncodeToString(dk)), nil
}

func verifyPassword(stored, pw string) (bool, error) {
	parts := strings.Split(stored, "$")
	if len(parts) != 4 || parts[0] != "pbkdf2" {
		return false, errors.New("invalid password hash")
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[2])
	if err != nil {
		return false, err
	}
	want, err := base64.RawStdEncoding.DecodeString(parts[3])
	if err != nil {
		return false, err
	}
	got := pbkdf2([]byte(pw), salt, 100000, len(want))
	return subtle.ConstantTimeCompare(got, want) == 1, nil
}

func pbkdf2(password, salt []byte, iter, keyLen int) []byte {
	var out []byte
	for block := uint32(1); len(out) < keyLen; block++ {
		mac := hmac.New(sha256.New, password)
		mac.Write(salt)
		var b [4]byte
		binary.BigEndian.PutUint32(b[:], block)
		mac.Write(b[:])
		u := mac.Sum(nil)
		t := append([]byte{}, u...)
		for i := 1; i < iter; i++ {
			mac.Reset()
			mac.Write(u)
			u = mac.Sum(nil)
			for j := range t {
				t[j] ^= u[j]
			}
		}
		out = append(out, t...)
	}
	return out[:keyLen]
}
