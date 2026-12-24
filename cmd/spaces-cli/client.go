package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const apiPrefix = "/api/v1"

// APIError carries the structured error envelope returned by the Spaces REST API.
type APIError struct {
	Status  int
	Code    string
	Message string
	Details json.RawMessage
}

func (e *APIError) Error() string {
	if e.Message != "" {
		return fmt.Sprintf("api error %d (%s): %s", e.Status, e.Code, e.Message)
	}
	return fmt.Sprintf("api error %d (%s)", e.Status, e.Code)
}

func (e *APIError) IsConflict() bool { return e.Status == http.StatusConflict }

func asAPIError(err error) (*APIError, bool) {
	var ae *APIError
	ok := errors.As(err, &ae)
	return ae, ok
}

func isRetryableStatus(status int) bool {
	return status == http.StatusTooManyRequests || status >= 500
}

func isRetryable(err error) bool {
	if err == nil {
		return false
	}
	var ae *APIError
	if errors.As(err, &ae) {
		return isRetryableStatus(ae.Status)
	}
	return true // network/transport error
}

// Client speaks the Spaces management REST API. It never logs credentials.
type Client struct {
	Server string
	Key    string
	HTTP   *http.Client
	// Retries is the number of retries for transient failures (0 = no retries).
	Retries int
}

func newClient(cfg Config) *Client {
	return &Client{
		Server:  strings.TrimRight(cfg.Server, "/"),
		Key:     cfg.APIKey,
		HTTP:    &http.Client{Timeout: 2 * time.Minute},
		Retries: 3,
	}
}

func (c *Client) apiURL(path string) string {
	return c.Server + apiPrefix + path
}

func (c *Client) newRequest(ctx context.Context, method, rawURL string, body []byte) (*http.Request, error) {
	var r io.Reader
	if body != nil {
		r = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, rawURL, r)
	if err != nil {
		return nil, err
	}
	if c.Key != "" {
		req.Header.Set("Authorization", "Bearer "+c.Key)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")
	return req, nil
}

func backoff(ctx context.Context, attempt int) error {
	d := time.Duration(100<<attempt) * time.Millisecond
	if d > 2*time.Second {
		d = 2 * time.Second
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

// Do sends a JSON request with bounded retries for transient errors.
func (c *Client) Do(ctx context.Context, method, path string, in, out any) error {
	return c.doURL(ctx, method, c.apiURL(path), in, out)
}

func (c *Client) doURL(ctx context.Context, method, rawURL string, in, out any) error {
	var body []byte
	if in != nil {
		var err error
		body, err = json.Marshal(in)
		if err != nil {
			return fmt.Errorf("encode request: %w", err)
		}
	}
	for attempt := 0; ; attempt++ {
		req, err := c.newRequest(ctx, method, rawURL, body)
		if err != nil {
			return err
		}
		resp, err := c.HTTP.Do(req)
		if err == nil {
			defer resp.Body.Close()
			payload, readErr := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
			if readErr != nil {
				err = readErr
			} else if resp.StatusCode < 200 || resp.StatusCode >= 300 {
				err = parseAPIError(resp.StatusCode, payload)
			} else if out != nil && len(payload) > 0 {
				if err := json.Unmarshal(payload, out); err != nil {
					return fmt.Errorf("decode response: %w", err)
				}
			}
			if err == nil {
				return nil
			}
		}
		if attempt >= c.Retries || !isRetryable(err) {
			return err
		}
		if err := backoff(ctx, attempt); err != nil {
			return err
		}
	}
}

func parseAPIError(status int, payload []byte) error {
	var env struct {
		Error struct {
			Code    string          `json:"code"`
			Message string          `json:"message"`
			Details json.RawMessage `json:"details"`
		} `json:"error"`
	}
	_ = json.Unmarshal(payload, &env)
	if env.Error.Code == "" {
		env.Error.Code = http.StatusText(status)
	}
	if env.Error.Message == "" {
		env.Error.Message = strings.TrimSpace(string(payload))
	}
	return &APIError{Status: status, Code: env.Error.Code, Message: env.Error.Message, Details: env.Error.Details}
}

func resolveURL(server, raw string) string {
	if raw == "" {
		return ""
	}
	if strings.HasPrefix(raw, "http://") || strings.HasPrefix(raw, "https://") {
		return raw
	}
	if strings.HasPrefix(raw, "/") {
		return strings.TrimRight(server, "/") + raw
	}
	return raw
}

// PutBlob streams a local file to a single-use upload URL, then validates the returned hash.
func (c *Client) PutBlob(ctx context.Context, uploadURL string, entry FileEntry, open func() (io.ReadCloser, error)) (UploadSession, error) {
	for attempt := 0; ; attempt++ {
		rc, err := open()
		if err != nil {
			return UploadSession{}, fmt.Errorf("open %s: %w", entry.Path, err)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPut, uploadURL, rc)
		if err != nil {
			rc.Close()
			return UploadSession{}, err
		}
		req.ContentLength = entry.Size
		req.Header.Set("Content-Type", "application/octet-stream")
		resp, err := c.HTTP.Do(req)
		if err != nil {
			rc.Close()
		} else {
			payload, readErr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
			resp.Body.Close()
			rc.Close()
			if readErr != nil {
				err = readErr
			} else if resp.StatusCode < 200 || resp.StatusCode >= 300 {
				err = parseAPIError(resp.StatusCode, payload)
			} else {
				var sess UploadSession
				if err := json.Unmarshal(payload, &sess); err != nil {
					return UploadSession{}, fmt.Errorf("decode upload response: %w", err)
				}
				if sess.BlobSHA != "" && sess.BlobSHA != entry.SHA256 {
					return UploadSession{}, fmt.Errorf("upload hash mismatch for %s: server returned %s, local %s", entry.Path, sess.BlobSHA, entry.SHA256)
				}
				return sess, nil
			}
		}
		if attempt >= c.Retries || !isRetryable(err) {
			return UploadSession{}, err
		}
		if err := backoff(ctx, attempt); err != nil {
			return UploadSession{}, err
		}
	}
}

// Domain types mirroring the Spaces REST API.

type Workspace struct {
	ID                   string `json:"id"`
	Name                 string `json:"name"`
	BaseDomain           string `json:"base_domain"`
	PublishHost          string `json:"publish_host"`
	ShareHost            string `json:"share_host"`
	ClassificationPolicy string `json:"classification_policy"`
	SecurityProfile      string `json:"security_profile"`
	CreatedAt            string `json:"created_at"`
}

type Project struct {
	ID              string `json:"id"`
	WorkspaceID     string `json:"workspace_id"`
	Slug            string `json:"slug"`
	Title           string `json:"title"`
	PublishDomain   string `json:"publish_domain"`
	PublishURL      string `json:"publish_url"`
	SecurityProfile string `json:"security_profile"`
	Classification  string `json:"classification"`
	CurrentRevision int64  `json:"current_revision"`
	Archived        bool   `json:"archived"`
}

type FileInput struct {
	Path       string `json:"path"`
	SHA256     string `json:"sha256,omitempty"`
	Size       int64  `json:"size,omitempty"`
	MIME       string `json:"mime,omitempty"`
	Delete     bool   `json:"delete,omitempty"`
	BaseSHA256 string `json:"base_sha256,omitempty"`
}

type UploadSession struct {
	ID        string `json:"id"`
	Path      string `json:"path"`
	UploadURL string `json:"upload_url"`
	ReuseBlob bool   `json:"reuse_blob"`
	BlobSHA   string `json:"blob_sha256"`
	Token     string `json:"token,omitempty"`
}

type MissingBlob struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size,omitempty"`
}

type ChangeStats struct {
	Added    int   `json:"added"`
	Modified int   `json:"modified"`
	Deleted  int   `json:"deleted"`
	Bytes    int64 `json:"bytes"`
}

type Snapshot struct {
	ID           string         `json:"id"`
	ProjectID    string         `json:"project_id"`
	ManifestHash string         `json:"manifest_hash"`
	Trigger      string         `json:"trigger"`
	Description  string         `json:"description"`
	ChangeStats  map[string]int `json:"change_stats"`
	Protected    bool           `json:"protected"`
	CreatedAt    string         `json:"created_at"`
}

type Deployment struct {
	ID         string `json:"id"`
	ProjectID  string `json:"project_id"`
	SnapshotID string `json:"snapshot_id"`
	Slug       string `json:"slug"`
	PublishURL string `json:"publish_url"`
	Active     bool   `json:"active"`
	CreatedAt  string `json:"created_at"`
}

type Share struct {
	ID           string `json:"id"`
	ProjectID    string `json:"project_id"`
	Token        string `json:"token,omitempty"`
	ExpiresAt    string `json:"expires_at"`
	SnapshotID   string `json:"snapshot_id"`
	DeploymentID string `json:"deployment_id"`
	Label        string `json:"label"`
	CreatedAt    string `json:"created_at"`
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

func (c *Client) AuthMe(ctx context.Context) (map[string]any, error) {
	var out map[string]any
	err := c.doURL(ctx, http.MethodGet, c.Server+"/auth/me", nil, &out)
	return out, err
}

func (c *Client) ListWorkspaces(ctx context.Context) ([]Workspace, error) {
	var out []Workspace
	err := c.Do(ctx, http.MethodGet, "/workspaces", nil, &out)
	return out, err
}

func (c *Client) GetWorkspace(ctx context.Context, id string) (Workspace, error) {
	var out Workspace
	err := c.Do(ctx, http.MethodGet, "/workspaces/"+url.PathEscape(id), nil, &out)
	return out, err
}

func (c *Client) ListProjects(ctx context.Context, workspace, query string) ([]Project, error) {
	q := url.Values{}
	q.Set("limit", "200")
	if workspace != "" {
		q.Set("workspace", workspace)
	}
	if query != "" {
		q.Set("q", query)
	}
	var out []Project
	err := c.Do(ctx, http.MethodGet, "/projects?"+q.Encode(), nil, &out)
	return out, err
}

func (c *Client) GetProject(ctx context.Context, id string) (Project, error) {
	var out Project
	err := c.Do(ctx, http.MethodGet, "/projects/"+url.PathEscape(id), nil, &out)
	return out, err
}

func (c *Client) CreateProject(ctx context.Context, in map[string]string) (Project, error) {
	var out Project
	err := c.Do(ctx, http.MethodPost, "/projects", in, &out)
	return out, err
}

func (c *Client) ListFiles(ctx context.Context, projectID string) (Manifest, error) {
	var out Manifest
	err := c.Do(ctx, http.MethodGet, "/projects/"+url.PathEscape(projectID)+"/files", nil, &out)
	return out, err
}

func (c *Client) MissingBlobs(ctx context.Context, projectID string, manifest Manifest) ([]MissingBlob, error) {
	var out []MissingBlob
	in := map[string]any{"project_id": projectID, "manifest": manifest}
	err := c.Do(ctx, http.MethodPost, "/transfers/missing-blobs", in, &out)
	return out, err
}

func (c *Client) CreateUploadSession(ctx context.Context, projectID string, entry FileEntry) (UploadSession, error) {
	var out UploadSession
	in := map[string]any{
		"project_id": projectID,
		"path":       entry.Path,
		"sha256":     entry.SHA256,
		"size":       entry.Size,
	}
	err := c.Do(ctx, http.MethodPost, "/transfers/upload-sessions", in, &out)
	return out, err
}

func (c *Client) CompleteUpload(ctx context.Context, sessionID string) (int64, error) {
	var out struct {
		Revision int64 `json:"revision"`
	}
	err := c.Do(ctx, http.MethodPost, "/transfers/complete", map[string]string{"session_id": sessionID}, &out)
	return out.Revision, err
}

func (c *Client) WriteFiles(ctx context.Context, projectID, mode, baseRevision string, files []FileInput) (int64, ChangeStats, error) {
	var out struct {
		Revision int64       `json:"revision"`
		Changes  ChangeStats `json:"changes"`
	}
	in := map[string]any{"mode": mode, "base_revision": baseRevision, "files": files}
	err := c.Do(ctx, http.MethodPut, "/projects/"+url.PathEscape(projectID)+"/files", in, &out)
	return out.Revision, out.Changes, err
}

func (c *Client) PublishProject(ctx context.Context, projectID, slug string, confirm bool) (Deployment, Snapshot, error) {
	var out struct {
		Deployment Deployment `json:"deployment"`
		Snapshot   Snapshot   `json:"snapshot"`
	}
	in := map[string]any{"slug": slug, "confirm_classification": confirm}
	err := c.Do(ctx, http.MethodPost, "/projects/"+url.PathEscape(projectID)+"/publish", in, &out)
	return out.Deployment, out.Snapshot, err
}

func (c *Client) ListDeployments(ctx context.Context, projectID string) ([]Deployment, error) {
	var out []Deployment
	err := c.Do(ctx, http.MethodGet, "/projects/"+url.PathEscape(projectID)+"/deployments", nil, &out)
	return out, err
}

func (c *Client) RollbackDeployment(ctx context.Context, deploymentID string) (Deployment, error) {
	var out Deployment
	err := c.Do(ctx, http.MethodPost, "/deployments/"+url.PathEscape(deploymentID)+"/rollback", nil, &out)
	return out, err
}

func (c *Client) CreateSnapshot(ctx context.Context, projectID, description string) (Snapshot, bool, error) {
	var out struct {
		Snapshot Snapshot `json:"snapshot"`
		Created  bool     `json:"created"`
	}
	in := map[string]any{"description": description}
	err := c.Do(ctx, http.MethodPost, "/projects/"+url.PathEscape(projectID)+"/snapshots", in, &out)
	return out.Snapshot, out.Created, err
}

type PreviewChange struct {
	Path       string `json:"path"`
	BeforeSHA  string `json:"before_sha256,omitempty"`
	AfterSHA   string `json:"after_sha256,omitempty"`
	BeforeSize int64  `json:"before_size,omitempty"`
	AfterSize  int64  `json:"after_size,omitempty"`
	Operation  string `json:"operation"`
}

func (c *Client) SnapshotDiff(ctx context.Context, projectID, from, to string) (string, []PreviewChange, error) {
	q := url.Values{}
	q.Set("from", from)
	q.Set("to", to)
	var out struct {
		Diff    string          `json:"diff"`
		Changes []PreviewChange `json:"changes"`
	}
	err := c.Do(ctx, http.MethodGet, "/projects/"+url.PathEscape(projectID)+"/diff?"+q.Encode(), nil, &out)
	return out.Diff, out.Changes, err
}

func (c *Client) CreateShare(ctx context.Context, opts ShareOptions) (Share, error) {
	var out Share
	err := c.Do(ctx, http.MethodPost, "/shares", opts, &out)
	return out, err
}
