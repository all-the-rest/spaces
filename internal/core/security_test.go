package core

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func memberPrincipal() Principal {
	return Principal{UserID: "usr_other", DisplayName: "Other", Scopes: map[string]bool{
		"projects:read": true, "projects:write": true, "files:read": true, "files:write": true,
		"assets:read": true, "assets:write": true, "snapshots:write": true, "shares:write": true,
		"deployments:write": true,
	}}
}

func TestNonAdminUploadRestoreAndSnapshotAccess(t *testing.T) {
	a, admin := newTestApp(t)
	u := memberPrincipal()
	pr, err := a.CreateProject(u, "all-the-rest", "member-project", "", "GREEN", "interactive", "")
	if err != nil {
		t.Fatal(err)
	}
	us, err := a.CreateUploadSession(u, pr.ID, "images/photo.bin", "", 7, "")
	if err != nil || us.Token == "" {
		t.Fatalf("upload session: %+v %v", us, err)
	}
	got, err := a.ReceiveUpload(us.Token, bytes.NewReader([]byte("1234567")))
	if err != nil {
		t.Fatal(err)
	}
	rev, err := a.CompleteUpload(u, got.ID)
	if err != nil || rev != 2 {
		t.Fatalf("complete upload for non-admin: %d %v", rev, err)
	}
	e, rc, err := a.OpenFile(u, pr.ID, "images/photo.bin")
	if err != nil {
		t.Fatal(err)
	}
	rc.Close()
	if e.Size != 7 {
		t.Fatalf("expected actual size 7, got %d", e.Size)
	}
	// GC must not remove a received but not-yet-completed upload blob.
	us2, err := a.CreateUploadSession(u, pr.ID, "images/second.bin", "", 3, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.ReceiveUpload(us2.Token, bytes.NewReader([]byte("abc"))); err != nil {
		t.Fatal(err)
	}
	if n, _, err := a.GarbageCollection(); err != nil || n != 0 {
		t.Fatalf("GC deleted staged upload: %d %v", n, err)
	}
	// Manual snapshot, then overwrite and restore for non-admin.
	snap, created, err := a.CreateSnapshot(u, pr.ID, "manual", "Other", "v1", true)
	if err != nil || !created {
		t.Fatalf("snapshot: %+v %v", snap, err)
	}
	if _, _, err := a.WriteFiles(u, pr.ID, "patch", []FileInput{{Path: "images/photo.bin", Delete: true}}, ""); err != nil {
		t.Fatal(err)
	}
	if _, _, err := a.RestoreSnapshot(u, pr.ID, snap.ID); err != nil {
		t.Fatalf("restore for non-admin: %v", err)
	}
	if _, _, err := a.OpenFile(u, pr.ID, "images/photo.bin"); err != nil {
		t.Fatalf("restored file missing: %v", err)
	}
	// Fork from snapshot for non-admin.
	if _, err := a.CreateProjectFromSnapshot(u, snap.ID, "all-the-rest", "forked"); err != nil {
		t.Fatalf("fork for non-admin: %v", err)
	}
	_ = admin
}

func TestShareSnapshotInjectionAndClassificationDowngrade(t *testing.T) {
	a, admin := newTestApp(t)
	green := createTestProject(t, a, admin, "all-the-rest", "green")
	red, err := a.CreateProject(admin, "photography", "red", "", "RED", "confidential", "")
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = a.WriteFiles(admin, red.ID, "patch", []FileInput{{Path: "index.html", Content: []byte("<h1>RED</h1>")}}, "")
	if err != nil {
		t.Fatal(err)
	}
	redSnap, _, err := a.CreateSnapshot(admin, red.ID, "manual", "Admin", "secret", true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.CreateShare(admin, ShareOptions{ProjectID: green.ID, SnapshotID: redSnap.ID}); err == nil {
		t.Fatal("cross-project snapshot injection allowed")
	}
	if _, err := a.UpdateProject(admin, red.ID, "", "GREEN", "", ""); !errors.Is(err, ErrClassified) {
		t.Fatalf("RED downgrade allowed: %v", err)
	}
	if _, err := a.UpdateProject(admin, green.ID, "", "GREEN", "bogus", ""); !errors.Is(err, ErrInvalid) {
		t.Fatalf("invalid security profile allowed: %v", err)
	}
}

func TestAssetSHAIsolationAndSetupToken(t *testing.T) {
	a, admin := newTestApp(t)
	priv, err := a.CreateProject(admin, "photography", "private", "", "RED", "confidential", "")
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = a.WriteFiles(admin, priv.ID, "patch", []FileInput{{Path: "secret.jpg", Content: []byte("secret-bytes")}}, "")
	if err != nil {
		t.Fatal(err)
	}
	m, _ := a.ListFiles(admin, priv.ID)
	secretSHA := m[0].SHA256
	u := memberPrincipal()
	_, _, err = a.CreateAsset(u, "all-the-rest", "stolen", "", nil, "", "GREEN", true,
		[]FileInput{{Path: "copy.jpg", SHA256: secretSHA, Size: 999}})
	if err == nil {
		t.Fatal("cross-tenant asset blob reference allowed")
	}
	tok, err := a.CreateSetupToken(admin)
	if err != nil || len(tok) != 64 {
		t.Fatalf("setup token: %v", err)
	}
	key, err := a.RedeemSetupToken(tok, "chatgpt", []string{"projects:read"})
	if err != nil || key.Key == "" {
		t.Fatalf("redeem: %+v %v", key, err)
	}
	if _, err := a.RedeemSetupToken(tok, "replay", []string{"projects:read"}); err != ErrForbidden {
		t.Fatalf("one-time setup token replayed: %v", err)
	}
}

func TestMultiHunkPatch(t *testing.T) {
	a, admin := newTestApp(t)
	pr := createTestProject(t, a, admin, "all-the-rest", "multi-hunk")
	initial := "a\nb\nc\nd\ne\nf\ng\nh\n"
	if _, _, err := a.WriteFiles(admin, pr.ID, "patch", []FileInput{{Path: "index.txt", Content: []byte(initial)}}, ""); err != nil {
		t.Fatal(err)
	}
	diff := "--- a/index.txt\n+++ b/index.txt\n@@ -1,2 +1,3 @@\n a\n+X\n b\n@@ -7,2 +8,2 @@\n g\n-h\n+H\n"
	res, err := a.ApplyPatch(admin, PatchRequest{ProjectID: pr.ID, UnifiedDiff: diff})
	if err != nil || !res.Applied {
		t.Fatalf("multi-hunk patch failed: %+v", err)
	}
	_, rc, _ := a.OpenFile(admin, pr.ID, "index.txt")
	var buf bytes.Buffer
	buf.ReadFrom(rc)
	rc.Close()
	want := "a\nX\nb\nc\nd\ne\nf\ng\nH\n"
	if buf.String() != want {
		t.Fatalf("got %q, want %q", buf.String(), want)
	}
}

func TestPreviewDoesNotMutateForeignProject(t *testing.T) {
	a, admin := newTestApp(t)
	foreign := createTestProject(t, a, admin, "photography", "foreign-preview")
	before, _ := a.ListSnapshots(admin, foreign.ID, 0, 0)
	u := memberPrincipal()
	if _, err := a.CreatePreview(u, foreign.ID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("foreign preview allowed: %v", err)
	}
	after, _ := a.ListSnapshots(admin, foreign.ID, 0, 0)
	if len(after) != len(before) {
		t.Fatalf("foreign preview created a snapshot: %d -> %d", len(before), len(after))
	}
	readOnly := Principal{UserID: "usr_other", Scopes: map[string]bool{"projects:read": true}}
	if _, _, err := a.CreateSnapshot(readOnly, foreign.ID, "inactivity", "system", "forged", true); !errors.Is(err, ErrForbidden) {
		t.Fatalf("read-only principal created snapshot: %v", err)
	}
	if _, err := a.CreateProjectGroup(admin, "all-the-rest", "Gruppe A"); err != nil {
		t.Fatal(err)
	}
	groups, err := a.ProjectGroups(admin, "all-the-rest")
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(groups)
	if !strings.Contains(string(raw), `"id":`) || !strings.Contains(string(raw), `"name":`) {
		t.Fatalf("groups JSON not snake_case: %s", raw)
	}
}

func TestPreviewURLAndDiffGuards(t *testing.T) {
	a, admin := newTestApp(t)
	pr := createTestProject(t, a, admin, "photography", "url-check")
	sh, err := a.CreateShare(admin, ShareOptions{ProjectID: pr.ID, Label: "test"})
	if err != nil {
		t.Fatal(err)
	}
	want := "/share.reisinger.pictures/" + sh.Token + "/"
	if got := a.PreviewURL(sh); !strings.HasSuffix(got, want) || !strings.HasPrefix(got, "http") {
		t.Fatalf("preview URL = %q, want suffix %q", got, want)
	}
	if _, _, err := a.WriteFiles(admin, pr.ID, "patch", []FileInput{{Path: "index.txt", Content: []byte("a\nb\n")}}, ""); err != nil {
		t.Fatal(err)
	}
	// New-file diff against an existing file must conflict.
	newFileDiff := "--- /dev/null\n+++ b/index.txt\n@@ -0,0 +1 @@\n+other\n"
	if _, err := a.ApplyPatch(admin, PatchRequest{ProjectID: pr.ID, UnifiedDiff: newFileDiff}); err == nil {
		t.Fatal("new-file diff applied to existing file")
	}
	// Deletion diff with mismatched content must conflict.
	badDel := "--- a/index.txt\n+++ /dev/null\n@@ -1,2 +0,0 @@\n-x\n-y\n"
	if _, err := a.ApplyPatch(admin, PatchRequest{ProjectID: pr.ID, UnifiedDiff: badDel}); err == nil {
		t.Fatal("mismatched deletion diff applied")
	}
	goodDel := "--- a/index.txt\n+++ /dev/null\n@@ -1,2 +0,0 @@\n-a\n-b\n"
	if _, err := a.ApplyPatch(admin, PatchRequest{ProjectID: pr.ID, UnifiedDiff: goodDel}); err != nil {
		t.Fatalf("valid deletion diff failed: %v", err)
	}
}
