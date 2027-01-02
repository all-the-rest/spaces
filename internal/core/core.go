package core

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/all-the-rest/spaces/internal/config"
	"github.com/all-the-rest/spaces/internal/db"
	"github.com/all-the-rest/spaces/internal/store"
)

var (
	ErrForbidden   = errors.New("forbidden")
	ErrNotFound    = errors.New("not found")
	ErrConflict    = errors.New("conflict")
	ErrInvalid     = errors.New("invalid input")
	ErrClassified  = errors.New("external sharing blocked by classification")
	ErrTooLarge    = store.ErrTooLarge
	ErrRateLimited = errors.New("too many requests")
)

// Principal is the authenticated actor for every operation.
type Principal struct {
	UserID      string
	Email       string
	DisplayName string
	IsAdmin     bool
	Scopes      map[string]bool
	Source      string // oidc | mcp_key | oauth
}

func (p Principal) Has(scope string) bool {
	if p.Scopes == nil {
		return false
	}
	return p.Scopes[scope] || p.Scopes["*"]
}

func AllScopes() []string {
	return []string{
		"projects:read", "projects:write", "files:read", "files:write",
		"assets:read", "assets:write", "snapshots:write", "deployments:write",
		"shares:read", "shares:write", "admin",
	}
}

func IsClassified(err error) bool { return errors.Is(err, ErrClassified) }

func validSHA(s string) bool {
	if len(s) != 64 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

func validSecurityProfile(s string) bool {
	switch s {
	case "", "static", "interactive", "confidential":
		return true
	}
	return false
}

func ValidScope(s string) bool {
	for _, a := range AllScopes() {
		if a == s {
			return true
		}
	}
	return false
}

// FileEntry is one path in a project or asset manifest.
type FileEntry struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
	MIME   string `json:"mime"`
}

// Manifest is a sorted list of file entries.
type Manifest []FileEntry

// Workspace, Project, Snapshot, Deployment, Share, Asset mirror the DB rows.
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
	GroupID         string `json:"group_id,omitempty"`
	Slug            string `json:"slug"`
	Title           string `json:"title"`
	PublishDomain   string `json:"publish_domain"`
	PublishURL      string `json:"publish_url"`
	SecurityProfile string `json:"security_profile"`
	Classification  string `json:"classification"`
	CurrentRevision int64  `json:"current_revision"`
	LastChangeAt    string `json:"last_change_at"`
	SnapshotDueAt   string `json:"snapshot_due_at"`
	CreatedAt       string `json:"created_at"`
	UpdatedAt       string `json:"updated_at"`
	Archived        bool   `json:"archived"`
}

type Snapshot struct {
	ID           string         `json:"id"`
	ProjectID    string         `json:"project_id"`
	ParentID     string         `json:"parent_id"`
	Manifest     Manifest       `json:"manifest"`
	ManifestHash string         `json:"manifest_hash"`
	Trigger      string         `json:"trigger"`
	Author       string         `json:"author"`
	Description  string         `json:"description"`
	ChangeStats  map[string]int `json:"change_stats"`
	Protected    bool           `json:"protected"`
	CreatedAt    string         `json:"created_at"`
}

type Deployment struct {
	ID            string `json:"id"`
	ProjectID     string `json:"project_id"`
	SnapshotID    string `json:"snapshot_id"`
	Slug          string `json:"slug"`
	PublishURL    string `json:"publish_url"`
	Active        bool   `json:"active"`
	AllowIndexing bool   `json:"allow_indexing"`
	CreatedAt     string `json:"created_at"`
}

type Share struct {
	ID           string `json:"id"`
	ProjectID    string `json:"project_id"`
	Token        string `json:"token,omitempty"` // shown only on creation
	TokenHash    string `json:"token_hash,omitempty"`
	PasswordHash string `json:"-"`
	ExpiresAt    string `json:"expires_at"`
	RevokedAt    string `json:"revoked_at"`
	SnapshotID   string `json:"snapshot_id"`
	DeploymentID string `json:"deployment_id"`
	EmailHash    string `json:"email_hash,omitempty"`
	Label        string `json:"label"`
	CreatedAt    string `json:"created_at"`
}

type Asset struct {
	ID                     string   `json:"id"`
	WorkspaceID            string   `json:"workspace_id"`
	Name                   string   `json:"name"`
	Description            string   `json:"description"`
	Tags                   []string `json:"tags"`
	GroupName              string   `json:"group_name"`
	SharedAcrossWorkspaces bool     `json:"shared_across_workspaces"`
	Classification         string   `json:"classification"`
	CreatedAt              string   `json:"created_at"`
	LatestVersion          int      `json:"latest_version,omitempty"`
}

type AssetVersion struct {
	ID        string   `json:"id"`
	AssetID   string   `json:"asset_id"`
	Version   int      `json:"version"`
	Manifest  Manifest `json:"manifest"`
	CreatedAt string   `json:"created_at"`
}

// App holds shared dependencies for all interfaces.
type App struct {
	DB            *sql.DB
	Blob          *store.Store
	Cfg           config.Config
	secretKey     []byte // 256-bit key for recoverable MCP URL secrets
	wakeMu        sync.Mutex
	revealMu      sync.Mutex // serializes key reveal rate-limit checks
	gcMu          sync.Mutex // serializes GC against blob-referencing commits
	oidcMu        sync.Mutex
	oidcCache     *oidcCacheEntry
	liveMu        sync.Mutex
	liveSubs      map[string]map[chan struct{}]struct{}
	wakeScheduler func()
}

func (a *App) setWakeScheduler(fn func()) {
	a.wakeMu.Lock()
	defer a.wakeMu.Unlock()
	a.wakeScheduler = fn
}

func New(cfg config.Config) (*App, error) {
	conn, err := db.Open(cfg.DataDir)
	if err != nil {
		return nil, err
	}
	blobs, err := store.New(cfg.DataDir, cfg.MaxUploadBytes)
	if err != nil {
		conn.Close()
		return nil, err
	}
	// A missing secret key on a database that already stores revealable
	// ciphertexts must fail startup: silently generating a fresh key would
	// permanently orphan every stored MCP URL secret (fail closed, ADR-008).
	if _, statErr := os.Stat(filepath.Join(cfg.DataDir, "mcp-secrets.key")); errors.Is(statErr, os.ErrNotExist) {
		var stored int
		if qErr := conn.QueryRow(`SELECT COUNT(*) FROM mcp_keys WHERE secret_ciphertext <> ''`).Scan(&stored); qErr != nil {
			conn.Close()
			return nil, qErr
		}
		if stored > 0 {
			conn.Close()
			return nil, fmt.Errorf("mcp-secrets.key missing but %d MCP keys have stored secrets; restore the key file (refusing silent key rotation)", stored)
		}
	}
	secretKey, err := loadOrCreateSecretKey(cfg.DataDir)
	if err != nil {
		conn.Close()
		return nil, err
	}
	a := &App{DB: conn, Blob: blobs, Cfg: cfg, secretKey: secretKey}
	if err := a.seed(); err != nil {
		conn.Close()
		return nil, err
	}
	return a, nil
}

func (a *App) Close() error { return a.DB.Close() }

func timeNow() time.Time { return time.Now().UTC() }

func randomFill(b []byte) {
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
}

func (a *App) seed() error {
	ctx := context.Background()
	for _, w := range a.Cfg.Workspaces {
		_, err := a.DB.ExecContext(ctx, `INSERT INTO workspaces(id,name,base_domain,publish_host,share_host,classification_policy,security_profile,created_at)
			VALUES(?,?,?,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET
			name=excluded.name, base_domain=excluded.base_domain, publish_host=excluded.publish_host,
			share_host=excluded.share_host, classification_policy=excluded.classification_policy,
			security_profile=excluded.security_profile`,
			w.ID, w.Name, w.BaseDomain, w.PublishHost, w.ShareHost, w.ClassificationPolicy, w.SecurityProfile, db.Now())
		if err != nil {
			return err
		}
	}
	if a.Cfg.BootstrapAdminEmail != "" {
		sub := "bootstrap:" + strings.ToLower(a.Cfg.BootstrapAdminEmail)
		_, err := a.DB.ExecContext(ctx, `INSERT INTO users(id,subject,email,display_name,is_admin,created_at) VALUES(?,?,?,?,1,?)
			ON CONFLICT(subject) DO UPDATE SET is_admin=1, email=excluded.email`,
			NewID("usr_"), sub, a.Cfg.BootstrapAdminEmail, "Administrator", db.Now())
		if err != nil {
			return err
		}
	}
	return nil
}

// NewID returns a prefixed cryptographically random identifier.
func NewID(prefix string) string {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return prefix + hex.EncodeToString(b[:])
}

// NewToken returns a URL-safe 256-bit random token.
func NewToken() string {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b[:])
}

func SHA256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func HashToken(s string) string { return SHA256Hex(s) }

func MarshalJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// NonNilSlice replaces a top-level nil slice with a typed empty slice so JSON
// encoders emit [] instead of null. Other values are returned unchanged.
func NonNilSlice(v any) any {
	if v == nil {
		return nil
	}
	rv := reflect.ValueOf(v)
	if rv.Kind() == reflect.Slice && rv.IsNil() {
		return reflect.MakeSlice(rv.Type(), 0, 0).Interface()
	}
	return v
}

// NormalizeListEnvelope substitutes typed empty slices for nil slice values in a
// map[string]any response envelope (used by MCP tools). Struct fields are left
// untouched so optional null fields keep their meaning.
func NormalizeListEnvelope(v any) any {
	m, ok := v.(map[string]any)
	if !ok {
		return NonNilSlice(v)
	}
	for k, val := range m {
		if val == nil {
			continue
		}
		rv := reflect.ValueOf(val)
		if rv.Kind() == reflect.Slice && rv.IsNil() {
			m[k] = reflect.MakeSlice(rv.Type(), 0, 0).Interface()
		}
	}
	return m
}

func NormalizePath(p string) (string, error) {
	if p == "" || strings.HasPrefix(p, "/") || strings.Contains(p, "\\") || strings.Contains(p, "..") || strings.ContainsRune(p, '\x00') {
		return "", fmt.Errorf("%w: unsafe path %q", ErrInvalid, p)
	}
	parts := strings.Split(p, "/")
	for _, part := range parts {
		if part == "" || part == "." || part == ".." {
			return "", fmt.Errorf("%w: unsafe path %q", ErrInvalid, p)
		}
	}
	return strings.Join(parts, "/"), nil
}

func ParseTime(s string) time.Time {
	if s == "" {
		return time.Time{}
	}
	t, err := db.ParseTime(s)
	if err != nil {
		// Accept RFC3339Nano too (e.g. millisecond timestamps from the admin
		// UI's toISOString) so expiry checks never silently become lenient.
		t, err := time.Parse(time.RFC3339Nano, s)
		if err != nil {
			return time.Time{}
		}
		return t
	}
	return t
}

func FormatTime(t time.Time) string {
	return t.UTC().Format("2006-01-02T15:04:05.000000000Z")
}

func (m Manifest) Hash() string {
	b, _ := json.Marshal(m)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func (m Manifest) Find(path string) (FileEntry, bool) {
	for _, e := range m {
		if e.Path == path {
			return e, true
		}
	}
	return FileEntry{}, false
}

func ParseManifest(s string) (Manifest, error) {
	var m Manifest
	if err := json.Unmarshal([]byte(s), &m); err != nil {
		return nil, err
	}
	return m, nil
}
