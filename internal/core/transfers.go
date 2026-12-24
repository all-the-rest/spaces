package core

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/all-the-rest/spaces/internal/db"
)

type UploadSession struct {
	ID           string `json:"id"`
	ProjectID    string `json:"project_id"`
	Path         string `json:"path"`
	ExpectedSHA  string `json:"expected_sha256,omitempty"`
	ExpectedSize int64  `json:"expected_size,omitempty"`
	UploadURL    string `json:"upload_url,omitempty"`
	ExpiresAt    string `json:"expires_at"`
	ReuseBlob    bool   `json:"reuse_blob"`
	Token        string `json:"token,omitempty"`
	BlobSHA      string `json:"blob_sha256,omitempty"`
}

// CreateUploadSession implements dedup-aware staging: authorized existing content is
// referenced directly; otherwise a short-lived, single-use PUT URL is issued.
func (a *App) CreateUploadSession(p Principal, projectID, path, expectedSHA string, expectedSize int64, baseURL string) (UploadSession, error) {
	if !p.Has("files:write") {
		return UploadSession{}, ErrForbidden
	}
	pr, err := a.GetProject(p, projectID)
	if err != nil {
		return UploadSession{}, err
	}
	path, err = NormalizePath(path)
	if err != nil {
		return UploadSession{}, err
	}
	if expectedSize > a.Cfg.MaxUploadBytes {
		return UploadSession{}, fmt.Errorf("%w: exceeds upload limit", ErrInvalid)
	}
	if expectedSHA != "" {
		if _, _, err := a.Blob.Open(expectedSHA); err == nil && a.canAccessBlob(p, expectedSHA) {
			return UploadSession{ProjectID: projectID, Path: path, ExpectedSHA: expectedSHA, ExpectedSize: expectedSize, ReuseBlob: true, BlobSHA: expectedSHA}, nil
		}
	}
	token := NewToken()
	s := UploadSession{
		ID: NewID("upl_"), ProjectID: pr.ID, Path: path, ExpectedSHA: expectedSHA,
		ExpectedSize: expectedSize, ExpiresAt: FormatTime(timeNow().Add(a.Cfg.TempURLTTL)), Token: token,
	}
	_, err = a.DB.Exec(`INSERT INTO upload_sessions(id,project_id,user_id,path,expected_sha256,expected_size,expires_at,temp_path)
		VALUES(?,?,?,?,?,?,?,?)`, s.ID, s.ProjectID, p.UserID, s.Path, s.ExpectedSHA, s.ExpectedSize, s.ExpiresAt, HashToken(token))
	if err != nil {
		return UploadSession{}, err
	}
	_, err = a.DB.Exec(`INSERT INTO temp_urls(id,kind,target_id,token_hash,payload_json,expires_at)
		VALUES(?,?,?,?,?,?)`, NewID("turl_"), "upload", s.ID, HashToken(token), MarshalJSON(map[string]string{"project_id": pr.ID}), s.ExpiresAt)
	if err != nil {
		return UploadSession{}, err
	}
	if baseURL != "" {
		s.UploadURL = strings.TrimRight(baseURL, "/") + "/api/v1/transfers/upload/" + token
	}
	return s, nil
}

// ReceiveUpload streams an uploaded body into the blob store and binds it to the session.
func (a *App) ReceiveUpload(token string, r io.Reader) (UploadSession, error) {
	a.gcMu.Lock()
	defer a.gcMu.Unlock()
	var id, targetHash, expires, usedAt, expectedSHA string
	var expectedSize int64
	err := a.DB.QueryRow(`SELECT u.id,u.temp_path,u.expires_at,u.used_at,u.expected_sha256,u.expected_size
		FROM upload_sessions u JOIN temp_urls t ON t.target_id=u.id
		WHERE t.token_hash=? AND t.kind='upload' AND t.used_at='' AND t.revoked_at=''`, HashToken(token)).
		Scan(&id, &targetHash, &expires, &usedAt, &expectedSHA, &expectedSize)
	if err != nil || usedAt != "" || HashToken(token) != targetHash || timeNow().After(ParseTime(expires)) {
		return UploadSession{}, ErrForbidden
	}
	limit := a.Cfg.MaxUploadBytes
	if expectedSize > 0 && expectedSize < limit {
		limit = expectedSize + 1
	}
	sha, size, err := a.Blob.Put(io.LimitReader(r, limit+1), expectedSHA)
	if err != nil {
		return UploadSession{}, err
	}
	if expectedSize > 0 && size != expectedSize {
		return UploadSession{}, fmt.Errorf("%w: size mismatch", ErrInvalid)
	}
	var sid, projectID, path string
	if err := a.DB.QueryRow(`SELECT id,project_id,path FROM upload_sessions WHERE id=?`, id).Scan(&sid, &projectID, &path); err != nil {
		return UploadSession{}, err
	}
	now := db.Now()
	tx, err := a.DB.Begin()
	if err != nil {
		return UploadSession{}, err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`UPDATE upload_sessions SET used_at=?,temp_path=?,expected_size=? WHERE id=?`, now, sha, size, sid); err != nil {
		return UploadSession{}, err
	}
	if _, err := tx.Exec(`UPDATE temp_urls SET used_at=? WHERE token_hash=?`, now, HashToken(token)); err != nil {
		return UploadSession{}, err
	}
	if err := tx.Commit(); err != nil {
		return UploadSession{}, err
	}
	return UploadSession{ID: sid, ProjectID: projectID, Path: path, BlobSHA: sha, ExpectedSize: size}, nil
}

// CompleteUpload atomically attaches an uploaded blob to the project's working manifest.
func (a *App) CompleteUpload(p Principal, sessionID string) (int64, error) {
	if !p.Has("files:write") {
		return 0, ErrForbidden
	}
	var projectID, path, sha, usedAt string
	var size int64
	err := a.DB.QueryRow(`SELECT project_id,path,temp_path,expected_size,used_at FROM upload_sessions WHERE id=?`, sessionID).
		Scan(&projectID, &path, &sha, &size, &usedAt)
	if err != nil {
		return 0, ErrNotFound
	}
	if usedAt == "" {
		return 0, fmt.Errorf("%w: upload not yet received", ErrConflict)
	}
	if _, err := a.GetProject(p, projectID); err != nil {
		return 0, err
	}
	rev, _, err := a.WriteFiles(p, projectID, "patch", []FileInput{{Path: path, SHA256: sha, Size: size}}, "")
	return rev, err
}

type MissingBlob struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size,omitempty"`
}

// GetMissingBlobs reports paths whose content must be uploaded.
// A blob known from another tenant only via its hash is still reported as missing,
// preventing a content-presence oracle across authorization boundaries.
func (a *App) GetMissingBlobs(p Principal, projectID string, manifest Manifest) ([]MissingBlob, error) {
	if !p.Has("files:read") {
		return nil, ErrForbidden
	}
	if _, err := a.GetProject(p, projectID); err != nil {
		return nil, err
	}
	current, err := a.ListFiles(p, projectID)
	if err != nil {
		return nil, err
	}
	out := []MissingBlob{}
	for _, e := range manifest {
		if old, ok := current.Find(e.Path); ok && old.SHA256 == e.SHA256 {
			continue
		}
		if _, _, err := a.Blob.Open(e.SHA256); err == nil && a.canAccessBlob(p, e.SHA256) {
			continue
		}
		out = append(out, MissingBlob{Path: e.Path, SHA256: e.SHA256, Size: e.Size})
	}
	return out, nil
}

// ImportFiles references authorized blobs in a manifest (dedup without re-upload).
func (a *App) ImportFiles(p Principal, projectID string, manifest Manifest, mode string) (int64, error) {
	inputs := make([]FileInput, 0, len(manifest))
	for _, e := range manifest {
		inputs = append(inputs, FileInput{Path: e.Path, SHA256: e.SHA256, Size: e.Size, MIME: e.MIME})
	}
	rev, _, err := a.WriteFiles(p, projectID, mode, inputs, "")
	return rev, err
}

// CreateDownloadURL issues a short-lived, single-use GET URL for a file.
// The payload pins the authorized blob, so later handlers never re-evaluate privileges.
func (a *App) CreateDownloadURL(p Principal, projectID, path, baseURL string) (string, error) {
	e, _, err := a.OpenFile(p, projectID, path)
	if err != nil {
		return "", err
	}
	token := NewToken()
	payload := map[string]string{"project_id": projectID, "path": path, "sha256": e.SHA256, "mime": e.MIME}
	_, err = a.DB.Exec(`INSERT INTO temp_urls(id,kind,target_id,token_hash,payload_json,expires_at)
		VALUES(?,?,?,?,?,?)`, NewID("turl_"), "download", projectID, HashToken(token),
		MarshalJSON(payload), FormatTime(timeNow().Add(a.Cfg.TempURLTTL)))
	if err != nil {
		return "", err
	}
	return strings.TrimRight(baseURL, "/") + "/api/v1/transfers/download/" + token, nil
}

type TempURLTarget struct {
	Kind      string
	ProjectID string
	Path      string
	SHA256    string
	MIME      string
}

func (a *App) ResolveTempURL(token, expectedKind string) (TempURLTarget, error) {
	var kind, targetID, payload, expires, usedAt, revokedAt string
	err := a.DB.QueryRow(`SELECT kind,target_id,payload_json,expires_at,used_at,revoked_at FROM temp_urls WHERE token_hash=?`, HashToken(token)).
		Scan(&kind, &targetID, &payload, &expires, &usedAt, &revokedAt)
	if err != nil || kind != expectedKind || usedAt != "" || revokedAt != "" || timeNow().After(ParseTime(expires)) {
		return TempURLTarget{}, ErrForbidden
	}
	var p struct {
		ProjectID string `json:"project_id"`
		Path      string `json:"path"`
		SHA256    string `json:"sha256"`
		MIME      string `json:"mime"`
	}
	_ = json.Unmarshal([]byte(payload), &p)
	if p.ProjectID == "" {
		p.ProjectID = targetID
	}
	_, err = a.DB.Exec(`UPDATE temp_urls SET used_at=? WHERE token_hash=?`, db.Now(), HashToken(token))
	if err != nil {
		return TempURLTarget{}, err
	}
	return TempURLTarget{Kind: kind, ProjectID: p.ProjectID, Path: p.Path, SHA256: p.SHA256, MIME: p.MIME}, nil
}

func (a *App) RevokeTempURL(token string) error {
	_, err := a.DB.Exec(`UPDATE temp_urls SET revoked_at=? WHERE token_hash=?`, db.Now(), HashToken(token))
	return err
}
