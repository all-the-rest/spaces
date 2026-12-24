package core

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/all-the-rest/spaces/internal/config"
)

func newTestApp(t *testing.T) (*App, Principal) {
	t.Helper()
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	cfg.DataDir = t.TempDir()
	cfg.Dev = true
	cfg.InactivityInterval = 200 * time.Millisecond
	cfg.TempURLTTL = time.Minute
	a, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.DB.Exec(`INSERT INTO users(id,subject,email,display_name,is_admin,created_at) VALUES('usr_admin','test:admin','admin@example.test','Admin',1,'2026-01-01T00:00:00.000000000Z'),('usr_other','test:other','other@example.test','Other',0,'2026-01-01T00:00:00.000000000Z')`); err != nil {
		t.Fatal(err)
	}
	if _, err := a.DB.Exec(`INSERT INTO workspace_members(workspace_id,user_id,role) VALUES('all-the-rest','usr_other','member')`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	admin := Principal{UserID: "usr_admin", DisplayName: "Admin", IsAdmin: true, Scopes: map[string]bool{"admin": true}}
	for _, s := range AllScopes() {
		admin.Scopes[s] = true
	}
	return a, admin
}

func createTestProject(t *testing.T, a *App, p Principal, workspace, slug string) Project {
	t.Helper()
	pr, err := a.CreateProject(p, workspace, slug, slug, "GREEN", "interactive", "")
	if err != nil {
		t.Fatal(err)
	}
	return pr
}

func TestPatchVsSyncAndDedup(t *testing.T) {
	a, admin := newTestApp(t)
	pr := createTestProject(t, a, admin, "all-the-rest", "alpha")
	content := []byte("<h1>Hello</h1>\n")
	_, stats, err := a.WriteFiles(admin, pr.ID, "patch", []FileInput{
		{Path: "index.html", Content: content},
		{Path: "assets/style.css", Content: []byte("body{}\n")},
	}, "")
	if err != nil || stats.Added != 2 {
		t.Fatalf("initial write: %+v %v", stats, err)
	}
	// PATCH must leave untouched files intact.
	_, stats, err = a.WriteFiles(admin, pr.ID, "patch", []FileInput{{Path: "index.html", Content: []byte("<h1>Changed</h1>\n")}}, "")
	if err != nil || stats.Modified != 1 || stats.Deleted != 0 {
		t.Fatalf("patch: %+v %v", stats, err)
	}
	m, _ := a.ListFiles(admin, pr.ID)
	if len(m) != 2 {
		t.Fatalf("patch removed unmodified files: %v", m)
	}
	// SYNC with a manifest removes everything not listed.
	_, stats, err = a.WriteFiles(admin, pr.ID, "sync", []FileInput{{Path: "index.html", Content: content}}, "")
	if err != nil || stats.Deleted != 1 {
		t.Fatalf("sync: %+v %v", stats, err)
	}
	m, _ = a.ListFiles(admin, pr.ID)
	if len(m) != 1 {
		t.Fatalf("sync left extra files: %v", m)
	}
	// Copy project reuses blobs physically.
	cp, err := a.CopyProject(admin, pr.ID, "photography", "alpha-copy")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := a.GarbageCollection(); err != nil {
		t.Fatal(err)
	}
	phys, count, _ := a.Blob.PhysicalStats()
	if count != 1 || phys != int64(len(content)) {
		t.Fatalf("expected 1 physical blob after copy and GC, got %d blobs / %d bytes", count, phys)
	}
	st, err := a.StorageStats(admin)
	if err != nil {
		t.Fatal(err)
	}
	if st.LogicalBytes != int64(2*len(content)) || st.SavedBytes != int64(len(content)) {
		t.Fatalf("stats: %+v", st)
	}
	_ = cp
}

func TestUnifiedDiffAtomicConflictAndSearchReplace(t *testing.T) {
	a, admin := newTestApp(t)
	pr := createTestProject(t, a, admin, "all-the-rest", "diff-test")
	_, _, err := a.WriteFiles(admin, pr.ID, "patch", []FileInput{{Path: "index.html", Content: []byte("line1\nline2\nline3\n")}}, "")
	if err != nil {
		t.Fatal(err)
	}
	m, _ := a.ListFiles(admin, pr.ID)
	base, _ := m.Find("index.html")

	diff := "--- a/index.html\n+++ b/index.html\n@@ -1,3 +1,3 @@\n line1\n-line2\n+LINE2\n line3\n"
	res, err := a.ApplyPatch(admin, PatchRequest{ProjectID: pr.ID, UnifiedDiff: diff, BaseSHA256: base.SHA256})
	if err != nil || !res.Applied || len(res.Changes) != 1 {
		t.Fatalf("apply diff: %+v %v", res, err)
	}
	e, rc, err := a.OpenFile(admin, pr.ID, "index.html")
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	buf.ReadFrom(rc)
	rc.Close()
	if buf.String() != "line1\nLINE2\nline3\n" {
		t.Fatalf("unexpected content %q", buf.String())
	}
	// Conflicting diff must not modify anything.
	bad := "--- a/index.html\n+++ b/index.html\n@@ -1,2 +1,2 @@\n wrong\n-line2\n+oops\n"
	_, err = a.ApplyPatch(admin, PatchRequest{ProjectID: pr.ID, UnifiedDiff: bad})
	if err == nil {
		t.Fatal("expected conflict")
	}
	var pc *PatchConflict
	if !asPatchConflict(err, &pc) {
		t.Fatalf("expected structured PatchConflict, got %v", err)
	}
	e2, rc2, _ := a.OpenFile(admin, pr.ID, "index.html")
	buf.Reset()
	buf.ReadFrom(rc2)
	rc2.Close()
	if e2.SHA256 != e.SHA256 || buf.String() != "line1\nLINE2\nline3\n" {
		t.Fatal("conflict left partial changes")
	}
	// Structured search_replace with base hash.
	_, err = a.ApplyPatch(admin, PatchRequest{ProjectID: pr.ID, Operations: []PatchOp{
		{Path: "index.html", Op: "search_replace", Search: "LINE2", Replace: "line2-new", BaseSHA256: e.SHA256},
	}})
	if err != nil {
		t.Fatalf("search_replace: %v", err)
	}
	// Read file range with line numbers.
	_, total, lines, err := a.ReadFileRange(admin, pr.ID, "index.html", 2, 2)
	if err != nil || total != 3 || len(lines) != 1 || lines[0] != "line2-new" {
		t.Fatalf("range: %d %v %v", total, lines, err)
	}
}

func asPatchConflict(err error, out **PatchConflict) bool {
	if v, ok := err.(*PatchConflict); ok {
		*out = v
		return true
	}
	return false
}

func TestSnapshotsInactivityAndRestartRecovery(t *testing.T) {
	a, admin := newTestApp(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a.StartScheduler(ctx)
	pr := createTestProject(t, a, admin, "all-the-rest", "snap-test")
	_, _, err := a.WriteFiles(admin, pr.ID, "patch", []FileInput{{Path: "index.html", Content: []byte("v1\n")}}, "")
	if err != nil {
		t.Fatal(err)
	}
	a.NotifyChange()
	waitFor(t, 3*time.Second, func() bool {
		snaps, _ := a.ListSnapshots(admin, pr.ID, 10, 0)
		return len(snaps) >= 1 && snaps[0].Trigger == "inactivity"
	})
	// Identical content produces no additional snapshot.
	snaps, _ := a.ListSnapshots(admin, pr.ID, 10, 0)
	first := snaps[0]
	_, _, err = a.CreateSnapshot(admin, pr.ID, "manual", "Admin", "same", false)
	if err != nil {
		t.Fatal(err)
	}
	snaps, _ = a.ListSnapshots(admin, pr.ID, 10, 0)
	if len(snaps) != 1 {
		t.Fatalf("identical content created duplicate snapshot: %d", len(snaps))
	}
	// Restart simulation: close and reopen with same data dir, pending due snapshot persists.
	dataDir := a.Cfg.DataDir
	a.Close()
	cfg := a.Cfg
	cfg.DataDir = dataDir
	a2, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer a2.Close()
	a2.StartScheduler(ctx)
	_, _, err = a2.WriteFiles(admin, pr.ID, "patch", []FileInput{{Path: "index.html", Content: []byte("v2\n")}}, "")
	if err != nil {
		t.Fatal(err)
	}
	// Simulate server restart before the inactivity timer fires.
	var due string
	_ = a2.DB.QueryRow(`SELECT snapshot_due_at FROM projects WHERE id=?`, pr.ID).Scan(&due)
	if due == "" {
		t.Fatal("no due timestamp persisted")
	}
	a2.Close()
	a3, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer a3.Close()
	a3.StartScheduler(ctx)
	waitFor(t, 3*time.Second, func() bool {
		snaps, _ := a3.ListSnapshots(admin, pr.ID, 10, 0)
		return len(snaps) >= 2 && snaps[0].Trigger == "inactivity"
	})
	snaps, _ = a3.ListSnapshots(admin, pr.ID, 10, 0)
	diff, changes, err := a3.CompareSnapshots(admin, snaps[1].ID, snaps[0].ID)
	if err != nil || !strings.Contains(diff, "-v1") || !strings.Contains(diff, "+v2") || len(changes) != 1 {
		t.Fatalf("compare: %q %+v %v", diff, changes, err)
	}
	_, rev, err := a3.RestoreSnapshot(admin, pr.ID, first.ID)
	if err != nil || rev == 0 {
		t.Fatalf("restore: %d %v", rev, err)
	}
	_, rc, _ := a3.OpenFile(admin, pr.ID, "index.html")
	var buf bytes.Buffer
	buf.ReadFrom(rc)
	rc.Close()
	if buf.String() != "v1\n" {
		t.Fatalf("restore content %q", buf.String())
	}
}

func TestEmptyProjectManifestIsJSONArray(t *testing.T) {
	a, admin := newTestApp(t)

	assertSnapshot := func(name, projectID, id string) {
		t.Helper()
		var raw string
		if err := a.DB.QueryRow(`SELECT manifest_json FROM snapshots WHERE id=?`, id).Scan(&raw); err != nil {
			t.Fatalf("%s: query manifest_json: %v", name, err)
		}
		if raw != "[]" {
			t.Fatalf("%s: stored manifest_json = %q, want []", name, raw)
		}
		s, err := a.GetSnapshot(admin, id)
		if err != nil {
			t.Fatalf("%s: GetSnapshot: %v", name, err)
		}
		if s.Manifest == nil || len(s.Manifest) != 0 {
			t.Fatalf("%s: GetSnapshot manifest = %#v, want empty non-nil", name, s.Manifest)
		}
		b, err := json.Marshal(s)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(b), `"manifest":[]`) || strings.Contains(string(b), `"manifest":null`) {
			t.Fatalf("%s: marshaled snapshot = %s", name, b)
		}
		list, err := a.ListSnapshots(admin, projectID, 10, 0)
		if err != nil || len(list) != 1 || list[0].Manifest == nil || len(list[0].Manifest) != 0 {
			t.Fatalf("%s: ListSnapshots = %#v, %v", name, list, err)
		}
	}

	// Manual snapshot on a freshly created project with no files.
	manualProject := createTestProject(t, a, admin, "all-the-rest", "empty-manual")
	manual, created, err := a.CreateSnapshot(admin, manualProject.ID, "manual", "Admin", "empty", false)
	if err != nil || !created {
		t.Fatalf("manual snapshot: created=%v err=%v", created, err)
	}
	assertSnapshot("manual", manualProject.ID, manual.ID)

	// Inactivity snapshot on a freshly created project with no files.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a.StartScheduler(ctx)
	inactivityProject := createTestProject(t, a, admin, "all-the-rest", "empty-inactivity")
	// Schedule the inactivity timer directly so the project stays empty (no files).
	if _, err := a.DB.Exec(`UPDATE projects SET snapshot_due_at=? WHERE id=?`,
		FormatTime(time.Now().Add(50*time.Millisecond)), inactivityProject.ID); err != nil {
		t.Fatal(err)
	}
	a.NotifyChange()
	var inactivityID string
	waitFor(t, 3*time.Second, func() bool {
		snaps, _ := a.ListSnapshots(admin, inactivityProject.ID, 10, 0)
		if len(snaps) >= 1 && snaps[0].Trigger == "inactivity" {
			inactivityID = snaps[0].ID
			return true
		}
		return false
	})
	assertSnapshot("inactivity", inactivityProject.ID, inactivityID)
}

func waitFor(t *testing.T, d time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatal("condition not met within timeout")
}

func TestSharesPasswordRevocationAndClassification(t *testing.T) {
	a, admin := newTestApp(t)
	pr := createTestProject(t, a, admin, "all-the-rest", "share-test")
	_, _, err := a.WriteFiles(admin, pr.ID, "patch", []FileInput{{Path: "index.html", Content: []byte("<h1>Private</h1>")}}, "")
	if err != nil {
		t.Fatal(err)
	}
	pub, snap, err := a.PublishProject(admin, pr.ID, "", true)
	if err != nil || !pub.Active {
		t.Fatalf("publish: %+v %v", pub, err)
	}
	sh, err := a.CreateShare(admin, ShareOptions{ProjectID: pr.ID, Password: "topsecret", SnapshotID: snap.ID, Label: "client"})
	if err != nil {
		t.Fatal(err)
	}
	resolved, err := a.ResolveShare(sh.Token)
	if err != nil || !a.ValidateSharePassword(resolved, "topsecret") || a.ValidateSharePassword(resolved, "wrong") {
		t.Fatalf("share password: %+v %v", resolved, err)
	}
	m, pr2, err := a.ShareManifest(resolved)
	if err != nil || len(m) != 1 || pr2.ID != pr.ID {
		t.Fatalf("share manifest: %+v %v", m, err)
	}
	if err := a.RevokeShare(admin, sh.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := a.ResolveShare(sh.Token); err != ErrNotFound {
		t.Fatalf("revoked share still resolvable: %v", err)
	}
	// RED classification blocks external release.
	red, err := a.CreateProject(admin, "photography", "red-project", "RED", "RED", "confidential", "")
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = a.WriteFiles(admin, red.ID, "patch", []FileInput{{Path: "index.html", Content: []byte("<h1>Red</h1>")}}, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := a.PublishProject(admin, red.ID, "", true); err != ErrClassified {
		t.Fatalf("RED publication should be blocked, got %v", err)
	}
	if _, err := a.CreateShare(admin, ShareOptions{ProjectID: red.ID}); err != ErrClassified {
		t.Fatalf("RED share should be blocked, got %v", err)
	}
}

func TestUploadSessionMissingBlobsAndTenantIsolation(t *testing.T) {
	a, admin := newTestApp(t)
	pr := createTestProject(t, a, admin, "photography", "upload-test")
	us, err := a.CreateUploadSession(admin, pr.ID, "photo.jpg", "", 11, "http://localhost:8080")
	if err != nil || us.UploadURL == "" {
		t.Fatalf("create upload: %+v %v", us, err)
	}
	got, err := a.ReceiveUpload(us.Token, bytes.NewReader([]byte("photo-bytes")))
	if err != nil {
		t.Fatal(err)
	}
	rev, err := a.CompleteUpload(admin, got.ID)
	if err != nil || rev != 2 {
		t.Fatalf("complete upload: %d %v", rev, err)
	}
	missing, err := a.GetMissingBlobs(admin, pr.ID, Manifest{{Path: "photo.jpg", SHA256: got.BlobSHA, Size: 11}})
	if err != nil || len(missing) != 0 {
		t.Fatalf("expected no missing blobs: %+v %v", missing, err)
	}
	// Another user with no workspace membership must not be able to reference the blob.
	other := Principal{UserID: "usr_other", Scopes: map[string]bool{"projects:read": true, "files:read": true, "files:write": true, "projects:write": true}}
	pr2, err := a.CreateProject(other, "all-the-rest", "other", "", "GREEN", "interactive", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := a.WriteFiles(other, pr2.ID, "patch", []FileInput{{Path: "photo.jpg", SHA256: got.BlobSHA, Size: 11}}, ""); err == nil {
		t.Fatal("cross-tenant blob reference succeeded without authorization")
	}
	// Garbage collection must retain referenced blobs.
	removed, _, err := a.GarbageCollection()
	if err != nil || removed != 0 {
		t.Fatalf("GC removed live blobs: %d %v", removed, err)
	}
}

func TestAssetsAttachAndGarbageCollection(t *testing.T) {
	a, admin := newTestApp(t)
	logo := []byte("<svg>logo</svg>")
	ast, ver, err := a.CreateAsset(admin, "all-the-rest", "Branding", "Logo", []string{"logo"}, "brand", "GREEN", true,
		[]FileInput{{Path: "logo.svg", Content: logo}})
	if err != nil || ver.Version != 1 {
		t.Fatalf("create asset: %+v %+v %v", ast, ver, err)
	}
	pr := createTestProject(t, a, admin, "photography", "use-asset")
	if _, err := a.AttachAsset(admin, pr.ID, ast.ID, "assets", "reference", 1); err != nil {
		t.Fatal(err)
	}
	// A new asset version must not change the attached project's blob.
	ver2, err := a.CreateAssetVersion(admin, ast.ID, []FileInput{{Path: "logo.svg", Content: []byte("<svg>new</svg>")}})
	if err != nil || ver2.Version != 2 {
		t.Fatal(err)
	}
	e, rc, err := a.OpenFile(admin, pr.ID, "assets/logo.svg")
	if err != nil {
		t.Fatal(err)
	}
	rc.Close()
	if e.SHA256 != ver.Manifest[0].SHA256 {
		t.Fatal("published/attached asset changed after new version")
	}
	usages, err := a.AssetUsages(admin, ast.ID)
	if err != nil || len(usages) != 1 {
		t.Fatalf("usages: %v %v", usages, err)
	}
	// Delete project and asset -> GC removes all blobs.
	if err := a.DeleteProject(admin, pr.ID); err != nil {
		t.Fatal(err)
	}
	_, _ = a.DB.Exec(`DELETE FROM assets WHERE id=?`, ast.ID)
	removed, freed, err := a.GarbageCollection()
	if err != nil || removed != 2 || freed != int64(len(logo)+len("<svg>new</svg>")) {
		t.Fatalf("GC: removed=%d freed=%d err=%v", removed, freed, err)
	}
	_, count, _ := a.Blob.PhysicalStats()
	if count != 0 {
		t.Fatalf("expected 0 physical blobs after GC, got %d", count)
	}
}

func TestAPIKeysAndScopes(t *testing.T) {
	a, admin := newTestApp(t)
	key, err := a.CreateAPIKey(admin, "", "agent", []string{"projects:read", "files:read"}, "")
	if err != nil || key.Key == "" {
		t.Fatalf("create key: %+v %v", key, err)
	}
	p, err := a.AuthenticateAPIKey(key.Key)
	if err != nil || !p.Has("projects:read") || p.Has("files:write") {
		t.Fatalf("auth key: %+v %v", p, err)
	}
	if _, err := a.CreateProject(p, "all-the-rest", "denied", "", "GREEN", "", ""); err != ErrForbidden {
		t.Fatalf("scope enforcement failed: %v", err)
	}
	if err := a.RevokeAPIKey(admin, key.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := a.AuthenticateAPIKey(key.Key); err != ErrForbidden {
		t.Fatalf("revoked key accepted: %v", err)
	}
	// OAuth 2.1 PKCE exchange.
	client, err := a.RegisterOAuthClient("ChatGPT", []string{"https://chatgpt.com/cb"}, []string{"projects:read", "files:write"})
	if err != nil {
		t.Fatal(err)
	}
	code, err := a.StartOAuthCode(admin, client.ClientID, "https://chatgpt.com/cb", pkceChallenge("verifier-123"), []string{"projects:read", "files:write"})
	if err != nil {
		t.Fatal(err)
	}
	tok, _, err := a.ExchangeOAuthCode(code, client.ClientID, "https://chatgpt.com/cb", "verifier-123")
	if err != nil {
		t.Fatal(err)
	}
	op, err := a.AuthenticateAPIKey(tok)
	if err != nil || !op.Has("files:write") {
		t.Fatalf("oauth token: %+v %v", op, err)
	}
	b, _ := json.Marshal(op)
	if !strings.Contains(string(b), "files:write") {
		t.Fatal("missing scope in principal")
	}
	_ = fmt.Sprintf("%v", op)
}
