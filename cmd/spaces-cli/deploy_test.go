package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
)

type fakeSpaces struct {
	mu             sync.Mutex
	t              *testing.T
	server         *httptest.Server
	project        Project
	files          Manifest
	revision       int64
	blobs          map[string][]byte
	uploadTokens   map[string]string // token -> path
	uploadSessions map[string]string // session ID -> path
	requests       []string
	failNextPUT    int
	conflictPut    bool
	bumpOnUpload   bool
}

func newFakeSpaces(t *testing.T) *fakeSpaces {
	t.Helper()
	f := &fakeSpaces{
		t:              t,
		project:        Project{ID: "prj_test123", Slug: "demo", WorkspaceID: "photography", CurrentRevision: 7},
		revision:       7,
		blobs:          map[string][]byte{},
		uploadTokens:   map[string]string{},
		uploadSessions: map[string]string{},
	}
	f.server = httptest.NewServer(http.HandlerFunc(f.handle))
	t.Cleanup(f.server.Close)
	return f
}

func (f *fakeSpaces) client() *Client {
	c := newClient(Config{Server: f.server.URL, APIKey: "test-api-key"})
	c.Retries = 1
	return c
}

func (f *fakeSpaces) record(r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = append(f.requests, r.Method+" "+r.URL.Path)
}

func (f *fakeSpaces) writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (f *fakeSpaces) handle(w http.ResponseWriter, r *http.Request) {
	f.record(r)
	p := r.URL.Path
	switch {
	case r.Method == http.MethodGet && p == "/api/v1/projects":
		f.writeJSON(w, 200, []Project{f.project})
	case r.Method == http.MethodGet && p == "/api/v1/projects/"+f.project.ID:
		f.mu.Lock()
		pr := f.project
		pr.CurrentRevision = f.revision
		f.mu.Unlock()
		f.writeJSON(w, 200, pr)
	case r.Method == http.MethodGet && p == "/api/v1/projects/"+f.project.ID+"/files":
		f.mu.Lock()
		files := append(Manifest{}, f.files...)
		f.mu.Unlock()
		f.writeJSON(w, 200, files)
	case r.Method == http.MethodPost && p == "/api/v1/transfers/missing-blobs":
		var in struct {
			ProjectID string   `json:"project_id"`
			Manifest  Manifest `json:"manifest"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			f.writeJSON(w, 400, map[string]any{"error": map[string]string{"code": "invalid_input", "message": err.Error()}})
			return
		}
		f.mu.Lock()
		var missing []MissingBlob
		for _, e := range in.Manifest {
			if _, ok := f.blobs[e.SHA256]; !ok {
				missing = append(missing, MissingBlob{Path: e.Path, SHA256: e.SHA256, Size: e.Size})
			}
		}
		f.mu.Unlock()
		f.writeJSON(w, 200, missing)
	case r.Method == http.MethodPost && p == "/api/v1/transfers/upload-sessions":
		var in struct {
			ProjectID string `json:"project_id"`
			Path      string `json:"path"`
			SHA256    string `json:"sha256"`
			Size      int64  `json:"size"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		f.mu.Lock()
		if _, ok := f.blobs[in.SHA256]; ok {
			f.mu.Unlock()
			f.writeJSON(w, 201, UploadSession{ID: "upl_reuse", ReuseBlob: true, BlobSHA: in.SHA256})
			return
		}
		token := fmt.Sprintf("tok_%d", len(f.uploadTokens)+1)
		sid := fmt.Sprintf("upl_%d", len(f.uploadSessions)+1)
		f.uploadTokens[token] = in.Path
		f.uploadSessions[sid] = in.Path
		f.mu.Unlock()
		f.writeJSON(w, 201, UploadSession{
			ID: sid, Path: in.Path, Token: token,
			UploadURL: f.server.URL + "/api/v1/transfers/upload/" + token,
		})
	case r.Method == http.MethodPut && strings.HasPrefix(p, "/api/v1/transfers/upload/"):
		token := strings.TrimPrefix(p, "/api/v1/transfers/upload/")
		f.mu.Lock()
		path, ok := f.uploadTokens[token]
		shouldFail := f.failNextPUT > 0
		if shouldFail {
			f.failNextPUT--
		}
		f.mu.Unlock()
		if !ok {
			f.writeJSON(w, 403, map[string]any{"error": map[string]string{"code": "forbidden", "message": "unknown token"}})
			return
		}
		if shouldFail {
			f.writeJSON(w, 503, map[string]any{"error": map[string]string{"code": "internal_error", "message": "temporary failure"}})
			return
		}
		data, err := io.ReadAll(io.LimitReader(r.Body, 16<<20))
		if err != nil {
			f.writeJSON(w, 400, map[string]any{"error": map[string]string{"code": "invalid_input", "message": err.Error()}})
			return
		}
		sha := shaOfString(data)
		f.mu.Lock()
		f.blobs[sha] = data
		if f.bumpOnUpload {
			f.revision++ // simulate a concurrent writer during upload
		}
		f.mu.Unlock()
		f.writeJSON(w, 200, UploadSession{Path: path, BlobSHA: sha})
	case r.Method == http.MethodPost && p == "/api/v1/transfers/complete":
		var in struct {
			SessionID string `json:"session_id"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		f.mu.Lock()
		f.revision++
		f.mu.Unlock()
		f.writeJSON(w, 200, map[string]any{"revision": f.revision})
	case r.Method == http.MethodPut && p == "/api/v1/projects/"+f.project.ID+"/files":
		var in struct {
			Mode         string      `json:"mode"`
			BaseRevision string      `json:"base_revision"`
			Files        []FileInput `json:"files"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			f.writeJSON(w, 400, map[string]any{"error": map[string]string{"code": "invalid_input"}})
			return
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.conflictPut || (in.BaseRevision != "" && in.BaseRevision != strconv.FormatInt(f.revision, 10)) {
			f.writeJSON(w, 409, map[string]any{"error": map[string]string{"code": "conflict", "message": "revision mismatch"}})
			return
		}
		m := Manifest{}
		if in.Mode == "patch" {
			m = append(m, f.files...)
		}
		idx := map[string]int{}
		for i, e := range m {
			idx[e.Path] = i
		}
		for _, inFile := range in.Files {
			if inFile.Delete {
				if i, ok := idx[inFile.Path]; ok {
					m = append(m[:i], m[i+1:]...)
					idx = map[string]int{}
					for j, e := range m {
						idx[e.Path] = j
					}
				}
				continue
			}
			e := FileEntry{Path: inFile.Path, SHA256: inFile.SHA256, Size: inFile.Size, MIME: inFile.MIME}
			if i, ok := idx[e.Path]; ok {
				m[i] = e
			} else {
				idx[e.Path] = len(m)
				m = append(m, e)
			}
		}
		f.files = m
		f.revision++
		f.writeJSON(w, 200, map[string]any{"revision": f.revision, "changes": ChangeStats{Added: len(in.Files)}})
	case r.Method == http.MethodGet && p == "/api/v1/projects/"+f.project.ID+"/diff":
		f.writeJSON(w, 200, map[string]any{
			"diff": "--- a/index.html\n+++ b/index.html\n",
			"changes": []PreviewChange{
				{Path: "index.html", Operation: "update", BeforeSHA: "aaa", AfterSHA: "bbb"},
			},
		})
	case r.Method == http.MethodPost && p == "/api/v1/projects/"+f.project.ID+"/publish":
		f.writeJSON(w, 200, map[string]any{
			"deployment": Deployment{ID: "dep_1", ProjectID: f.project.ID, Slug: f.project.Slug, PublishURL: "https://publish.example/demo/", Active: true},
		})
	case r.Method == http.MethodGet && p == "/auth/me":
		f.writeJSON(w, 200, map[string]any{"principal": map[string]any{"display_name": "Test Admin"}})
	case r.Method == http.MethodGet && p == "/api/v1/auth/me":
		f.writeJSON(w, 200, map[string]any{"principal": map[string]any{"display_name": "Test Admin"}})
	default:
		f.writeJSON(w, 404, map[string]any{"error": map[string]string{"code": "not_found", "message": "unexpected " + r.Method + " " + p}})
	}
}

func shaOfString(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func TestDryRunNoWrites(t *testing.T) {
	f := newFakeSpaces(t)
	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, "index.html"), "hello")
	writeTestFile(t, filepath.Join(dir, "css", "app.css"), "body{}")
	// Seed one unchanged remote file to exercise the modified/added/deleted report.
	f.files = Manifest{{Path: "index.html", SHA256: shaOf("old"), Size: 3}, {Path: "old.txt", SHA256: shaOf("old"), Size: 3}}

	var out, progress bytes.Buffer
	res, err := runDeploy(context.Background(), f.client(), DeployOptions{
		Dir: dir, Project: "demo", DryRun: true, Draft: false,
	}, ProjectConfig{}, &out, &progress)
	if err != nil {
		t.Fatalf("runDeploy dry-run: %v", err)
	}
	if !res.DryRun || res.Added != 1 || res.Modified != 1 || res.Deleted != 1 {
		t.Fatalf("unexpected dry-run result: %+v", res)
	}
	if !strings.Contains(out.String(), "dry-run: no changes made") || !strings.Contains(out.String(), "would publish") {
		t.Errorf("unexpected dry-run output: %s", out.String())
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, req := range f.requests {
		if !strings.HasPrefix(req, "GET ") {
			t.Errorf("dry-run performed non-GET request: %s", req)
		}
	}
	if f.revision != 7 || len(f.files) != 2 {
		t.Fatalf("dry-run mutated server state: rev=%d files=%d", f.revision, len(f.files))
	}
}

func TestDeployProtocol(t *testing.T) {
	f := newFakeSpaces(t)
	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, "index.html"), "<h1>hi</h1>")
	writeTestFile(t, filepath.Join(dir, "assets", "app.js"), "console.log(1)")
	// Pre-seed one blob so missing-blobs reports only the changed files.
	f.blobs[shaOf("<h1>hi</h1>")] = []byte("<h1>hi</h1>")
	f.files = Manifest{{Path: "index.html", SHA256: shaOf("<h1>hi</h1>"), Size: 11}, {Path: "obsolete.txt", SHA256: shaOf("gone"), Size: 4}}

	var out, progress bytes.Buffer
	res, err := runDeploy(context.Background(), f.client(), DeployOptions{
		Dir: dir, Project: "demo", Retries: 1,
	}, ProjectConfig{}, &out, &progress)
	if err != nil {
		t.Fatalf("runDeploy: %v", err)
	}
	if res.Uploaded != 1 || res.Reused != 0 || res.Published == nil {
		t.Fatalf("unexpected result: %+v", res)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.files) != 2 {
		t.Fatalf("expected synced manifest with 2 files, got %+v", f.files)
	}
	for _, e := range f.files {
		if e.Path == "obsolete.txt" {
			t.Errorf("obsolete file was not deleted in sync mode")
		}
	}
	if f.revision != 8 {
		t.Errorf("expected a single atomic manifest commit (revision 8), got %d", f.revision)
	}
	if !containsRequest(f.requests, "POST /api/v1/transfers/missing-blobs") ||
		!containsRequest(f.requests, "POST /api/v1/transfers/upload-sessions") ||
		!containsRequest(f.requests, "PUT /api/v1/projects/prj_test123/files") ||
		!containsRequest(f.requests, "POST /api/v1/projects/prj_test123/publish") {
		t.Errorf("protocol requests incomplete: %v", f.requests)
	}
	if containsRequest(f.requests, "POST /api/v1/transfers/complete") {
		t.Errorf("deployment must commit the full manifest atomically, not per-blob")
	}
}

func TestDeployDraftAndRetry(t *testing.T) {
	f := newFakeSpaces(t)
	f.failNextPUT = 1
	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, "index.html"), "draft content")

	var out, progress bytes.Buffer
	res, err := runDeploy(context.Background(), f.client(), DeployOptions{
		Dir: dir, Project: "demo", Draft: true, Retries: 2,
	}, ProjectConfig{}, &out, &progress)
	if err != nil {
		t.Fatalf("runDeploy with transient PUT failure: %v", err)
	}
	if res.Published != nil || res.Uploaded != 1 {
		t.Fatalf("unexpected draft result: %+v", res)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if containsRequest(f.requests, "POST /api/v1/projects/prj_test123/publish") {
		t.Errorf("draft must not publish")
	}
	putUploads := 0
	for _, r := range f.requests {
		if strings.HasPrefix(r, "PUT /api/v1/transfers/upload/") {
			putUploads++
		}
	}
	if putUploads != 2 {
		t.Errorf("expected 2 PUT attempts (one retry), got %d: %v", putUploads, f.requests)
	}
}

func TestDeployConflict(t *testing.T) {
	f := newFakeSpaces(t)
	f.conflictPut = true
	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, "index.html"), "conflict content")

	var out, progress bytes.Buffer
	_, err := runDeploy(context.Background(), f.client(), DeployOptions{
		Dir: dir, Project: "demo", Draft: true,
	}, ProjectConfig{}, &out, &progress)
	if err == nil || !strings.Contains(err.Error(), "conflict") {
		t.Fatalf("expected conflict error, got %v", err)
	}
}

func TestConfigSaveLoadAndLoginNoSecretLeak(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	t.Setenv("SPACES_CONFIG", cfgPath)
	t.Setenv("SPACES_API_KEY", "")
	t.Setenv("SPACES_SERVER", "")

	f := newFakeSpaces(t)
	var out, errOut bytes.Buffer
	err := run(context.Background(), []string{"login", "--server", f.server.URL, "--key", "super-secret-key"}, &out, &errOut)
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	if strings.Contains(out.String(), "super-secret-key") || strings.Contains(errOut.String(), "super-secret-key") {
		t.Fatalf("login leaked API key to output: stdout=%q stderr=%q", out.String(), errOut.String())
	}
	info, err := os.Stat(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("config mode = %o, want 0600", info.Mode().Perm())
	}
	cfg, err := loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.APIKey != "super-secret-key" || cfg.Server != f.server.URL {
		t.Fatalf("loaded config mismatch: server=%q key=%q", cfg.Server, cfg.APIKey)
	}
}

func TestSnapshotDiff(t *testing.T) {
	f := newFakeSpaces(t)
	t.Setenv("SPACES_CONFIG", filepath.Join(t.TempDir(), "config.json"))
	t.Setenv("SPACES_SERVER", f.server.URL)
	t.Setenv("SPACES_API_KEY", "test-api-key")
	var out, errOut bytes.Buffer
	err := run(context.Background(), []string{"diff", "--project", "demo", "--from", "snp_a", "--to", "snp_b"}, &out, &errOut)
	if err != nil {
		t.Fatalf("snapshot diff: %v", err)
	}
	if !strings.Contains(out.String(), "1 update") || !strings.Contains(out.String(), "--- a/index.html") {
		t.Errorf("unexpected diff output: %s", out.String())
	}
}

func TestParseFlagsAfterPositional(t *testing.T) {
	fs := newFlagSet("deploy")
	draft := fs.Bool("draft", false, "")
	dryRun := fs.Bool("dry-run", false, "")
	project := fs.String("project", "", "")
	if err := parseFlags(fs, []string{"./dist", "--project", "demo", "--dry-run", "--draft"}); err != nil {
		t.Fatal(err)
	}
	if fs.Arg(0) != "./dist" || *project != "demo" || !*dryRun || !*draft {
		t.Fatalf("parsed arg=%q project=%q dryRun=%v draft=%v", fs.Arg(0), *project, *dryRun, *draft)
	}
}

func containsRequest(reqs []string, want string) bool {
	for _, r := range reqs {
		if r == want {
			return true
		}
	}
	return false
}

func TestDeployDetectsConcurrentWriterDuringUpload(t *testing.T) {
	f := newFakeSpaces(t)
	f.bumpOnUpload = true
	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, "index.html"), "concurrent change")

	var out, progress bytes.Buffer
	_, err := runDeploy(context.Background(), f.client(), DeployOptions{
		Dir: dir, Project: "demo", Draft: true,
	}, ProjectConfig{}, &out, &progress)
	if err == nil || !strings.Contains(err.Error(), "conflict") {
		t.Fatalf("expected conflict on concurrent revision change, got %v", err)
	}
	if f.revision != 8 || len(f.files) != 0 {
		t.Fatalf("conflicting deployment mutated state: rev=%d files=%v", f.revision, f.files)
	}
}
