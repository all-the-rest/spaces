package core

import (
	"errors"
	"sync"
	"testing"
	"time"
)

func TestLivePreviewCreateResolveExpireRevoke(t *testing.T) {
	a, admin := newTestApp(t)
	pr := createTestProject(t, a, admin, "all-the-rest", "live")
	if _, _, err := a.WriteFiles(admin, pr.ID, "patch", []FileInput{
		{Path: "index.html", Content: []byte("<h1>v1</h1>"), MIME: "text/html"},
	}, ""); err != nil {
		t.Fatal(err)
	}
	lp, err := a.CreateLivePreview(admin, pr.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(lp.Token) != 64 || lp.TokenHash != HashToken(lp.Token) || lp.TokenHash == lp.Token {
		t.Fatalf("invalid token properties: %+v", lp)
	}
	if lp.Label != "Live preview" || lp.CreatedBy != "Admin" || lp.RevokedAt != "" || lp.ExpiresAt != "" {
		t.Fatalf("unexpected live preview metadata: %+v", lp)
	}
	if len(lp.ID) < 8 || lp.ID[:4] != "lvp_" {
		t.Fatalf("unexpected id: %s", lp.ID)
	}
	url := a.LivePreviewURL(lp)
	if url != "http://share.all-the.rest/live/"+lp.Token+"/" {
		t.Fatalf("unexpected live preview URL: %s", url)
	}
	got, err := a.ResolveLivePreview(lp.Token)
	if err != nil || got.ID != lp.ID || got.Token != "" {
		t.Fatalf("resolve: %+v %v", got, err)
	}
	if _, err := a.ResolveLivePreview("short"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("short token accepted: %v", err)
	}
	wrongToken := lp.Token
	if wrongToken[0] == '0' {
		wrongToken = "1" + wrongToken[1:]
	} else {
		wrongToken = "0" + wrongToken[1:]
	}
	if _, err := a.ResolveLivePreview(wrongToken); !errors.Is(err, ErrNotFound) {
		t.Fatalf("wrong token accepted: %v", err)
	}

	// Scope and authorization checks.
	foreign, err := a.CreateProject(admin, "photography", "foreign-live", "", "GREEN", "confidential", "")
	if err != nil {
		t.Fatal(err)
	}
	noScope := Principal{UserID: "usr_admin", IsAdmin: true, Scopes: map[string]bool{"admin": true}}
	if _, err := a.CreateLivePreview(noScope, pr.ID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("missing shares:write accepted: %v", err)
	}
	if _, err := a.CreateLivePreview(memberPrincipal(), foreign.ID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("foreign project preview accepted: %v", err)
	}
	foreignLP, err := a.CreateLivePreview(admin, foreign.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.RevokeLivePreview(memberPrincipal(), foreignLP.ID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("foreign project revoke accepted: %v", err)
	}

	// Expiry is enforced on resolve.
	if _, err := a.DB.Exec(`UPDATE live_previews SET expires_at=? WHERE id=?`, FormatTime(timeNow().Add(-time.Minute)), lp.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := a.ResolveLivePreview(lp.Token); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expired token accepted: %v", err)
	}
	if _, err := a.DB.Exec(`UPDATE live_previews SET expires_at=? WHERE id=?`, FormatTime(timeNow().Add(time.Hour)), lp.ID); err != nil {
		t.Fatal(err)
	}
	if err := a.RevokeLivePreview(admin, lp.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := a.ResolveLivePreview(lp.Token); !errors.Is(err, ErrNotFound) {
		t.Fatalf("revoked token accepted: %v", err)
	}
}

func TestLiveAccessGrantAuthorizationAndSingleUse(t *testing.T) {
	a, admin := newTestApp(t)
	pr := createTestProject(t, a, admin, "all-the-rest", "live-grant")
	lp, err := a.CreateLivePreview(admin, pr.ID)
	if err != nil {
		t.Fatal(err)
	}
	member := memberPrincipal()
	projectReadOnly := Principal{UserID: member.UserID, Scopes: map[string]bool{"projects:read": true}}
	if _, _, err := a.MintLiveAccessGrant(projectReadOnly, lp.Token); !errors.Is(err, ErrForbidden) {
		t.Fatalf("grant minted without files:read: %v", err)
	}
	projectAndFilesRead := Principal{UserID: member.UserID, Scopes: map[string]bool{
		"projects:read": true, "files:read": true,
	}}
	if _, _, err := a.MintLiveAccessGrant(projectAndFilesRead, lp.Token); err != nil {
		t.Fatalf("grant rejected with project and file read access: %v", err)
	}
	noAccess := Principal{UserID: "usr_no_workspace_member", Scopes: map[string]bool{"projects:read": true}}
	if _, _, err := a.MintLiveAccessGrant(noAccess, lp.Token); !errors.Is(err, ErrForbidden) {
		t.Fatalf("grant minted without project access: %v", err)
	}

	grant, got, err := a.MintLiveAccessGrant(admin, lp.Token)
	if err != nil || got.ID != lp.ID || len(grant) != 64 {
		t.Fatalf("mint grant: lp=%+v grant length=%d err=%v", got, len(grant), err)
	}
	if _, err := a.ValidateLiveAccessGrant(grant, lp.Token); !errors.Is(err, ErrForbidden) {
		t.Fatalf("unconsumed grant validated: %v", err)
	}
	other, err := a.CreateLivePreview(admin, pr.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := a.ConsumeLiveAccessGrant(grant, other.Token, pr.WorkspaceID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("grant consumed for another preview: %v", err)
	}
	if _, _, err := a.ConsumeLiveAccessGrant(grant, lp.Token, "photography"); !errors.Is(err, ErrForbidden) {
		t.Fatalf("grant consumed on another workspace: %v", err)
	}
	sessionToken, consumed, err := a.ConsumeLiveAccessGrant(grant, lp.Token, pr.WorkspaceID)
	if err != nil || consumed.ID != lp.ID || sessionToken == "" || sessionToken == grant {
		t.Fatalf("consume/rotate grant: lp=%+v session length=%d err=%v", consumed, len(sessionToken), err)
	}
	if _, err := a.ValidateLiveAccessGrant(grant, lp.Token); !errors.Is(err, ErrForbidden) {
		t.Fatalf("burned handoff grant validated: %v", err)
	}
	sessionExpiry, err := a.ValidateLiveAccessGrant(sessionToken, lp.Token)
	if err != nil || !sessionExpiry.After(timeNow()) {
		t.Fatalf("rotated session grant did not validate: expiry=%v err=%v", sessionExpiry, err)
	}
	if _, err := a.ValidateLiveAccessGrant(sessionToken, other.Token); !errors.Is(err, ErrForbidden) {
		t.Fatalf("grant accepted for another live preview: %v", err)
	}
	if _, _, err := a.ConsumeLiveAccessGrant(grant, lp.Token, pr.WorkspaceID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("handoff grant replay accepted: %v", err)
	}

	concurrentGrant, _, err := a.MintLiveAccessGrant(admin, lp.Token)
	if err != nil {
		t.Fatal(err)
	}
	type consumeResult struct {
		session string
		err     error
	}
	results := make(chan consumeResult, 2)
	var wg sync.WaitGroup
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			session, _, err := a.ConsumeLiveAccessGrant(concurrentGrant, lp.Token, pr.WorkspaceID)
			results <- consumeResult{session: session, err: err}
		}()
	}
	wg.Wait()
	close(results)
	successes := 0
	for result := range results {
		if result.err == nil && result.session != "" {
			successes++
		}
	}
	if successes != 1 {
		t.Fatalf("concurrent handoff consume successes=%d, want 1", successes)
	}

	expired, _, err := a.MintLiveAccessGrant(admin, lp.Token)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.DB.Exec(`UPDATE live_access_grants SET expires_at=? WHERE token_hash=?`,
		FormatTime(timeNow().Add(-time.Minute)), HashToken(expired)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := a.ConsumeLiveAccessGrant(expired, lp.Token, pr.WorkspaceID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expired grant accepted: %v", err)
	}
}

func TestLivePreviewClassificationAndCleanup(t *testing.T) {
	a, admin := newTestApp(t)
	red, err := a.CreateProject(admin, "photography", "red-live", "", "RED", "confidential", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.CreateLivePreview(admin, red.ID); !IsClassified(err) {
		t.Fatalf("RED live preview allowed: %v", err)
	}
	pr := createTestProject(t, a, admin, "all-the-rest", "green-live")
	lp, err := a.CreateLivePreview(admin, pr.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.DB.Exec(`UPDATE live_previews SET expires_at=? WHERE id=?`, FormatTime(timeNow().Add(-time.Minute)), lp.ID); err != nil {
		t.Fatal(err)
	}
	a.cleanupExpired()
	var count int
	if err := a.DB.QueryRow(`SELECT COUNT(*) FROM live_previews WHERE id=?`, lp.ID).Scan(&count); err != nil || count != 0 {
		t.Fatalf("expired live preview not purged: count=%d err=%v", count, err)
	}
	expiringLP, err := a.CreateLivePreview(admin, pr.ID)
	if err != nil {
		t.Fatal(err)
	}
	expiredGrant, _, err := a.MintLiveAccessGrant(admin, expiringLP.Token)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.DB.Exec(`UPDATE live_access_grants SET expires_at=? WHERE token_hash=?`,
		FormatTime(timeNow().Add(-time.Minute)), HashToken(expiredGrant)); err != nil {
		t.Fatal(err)
	}
	revokedLP, err := a.CreateLivePreview(admin, pr.ID)
	if err != nil {
		t.Fatal(err)
	}
	revokedGrant, _, err := a.MintLiveAccessGrant(admin, revokedLP.Token)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.RevokeLivePreview(admin, revokedLP.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := a.DB.Exec(`UPDATE live_previews SET revoked_at=? WHERE id=?`,
		FormatTime(timeNow().Add(-91*24*time.Hour)), revokedLP.ID); err != nil {
		t.Fatal(err)
	}
	a.cleanupExpired()
	for _, token := range []string{expiredGrant, revokedGrant} {
		if err := a.DB.QueryRow(`SELECT COUNT(*) FROM live_access_grants WHERE token_hash=?`,
			HashToken(token)).Scan(&count); err != nil || count != 0 {
			t.Fatalf("expired/revoked live grant not purged: count=%d err=%v", count, err)
		}
	}
	if err := a.DB.QueryRow(`SELECT COUNT(*) FROM live_previews WHERE id=?`, revokedLP.ID).Scan(&count); err != nil || count != 0 {
		t.Fatalf("old revoked live preview not purged: count=%d err=%v", count, err)
	}
	// Classification change to RED is also enforced when resolving the working manifest.
	lp2, err := a.CreateLivePreview(admin, pr.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.UpdateProject(admin, pr.ID, "", "RED", "", ""); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := a.LivePreviewManifest(lp2); !IsClassified(err) {
		t.Fatalf("RED working manifest served: %v", err)
	}
}

func TestLivePreviewManifestFollowsWritesWithoutSnapshots(t *testing.T) {
	a, admin := newTestApp(t)
	pr := createTestProject(t, a, admin, "all-the-rest", "live-follow")
	lp, err := a.CreateLivePreview(admin, pr.ID)
	if err != nil {
		t.Fatal(err)
	}
	var snaps int
	if err := a.DB.QueryRow(`SELECT COUNT(*) FROM snapshots`).Scan(&snaps); err != nil {
		t.Fatal(err)
	}
	for i, body := range []string{"<h1>one</h1>", "<h1>two</h1>", "<h1>three</h1>"} {
		if _, _, err := a.WriteFiles(admin, pr.ID, "patch", []FileInput{
			{Path: "index.html", Content: []byte(body), MIME: "text/html"},
		}, ""); err != nil {
			t.Fatal(err)
		}
		m, gotPr, rev, err := a.LivePreviewManifest(lp)
		if err != nil {
			t.Fatal(err)
		}
		if gotPr.ID != pr.ID || rev != int64(i+2) {
			t.Fatalf("step %d: project=%s rev=%d", i, gotPr.ID, rev)
		}
		e, ok := m.Find("index.html")
		if !ok || e.MIME != "text/html" {
			t.Fatalf("step %d: missing index.html in %v", i, m)
		}
		f, size, err := a.Blob.Open(e.SHA256)
		if err != nil {
			t.Fatal(err)
		}
		buf := make([]byte, size)
		_, _ = f.Read(buf)
		f.Close()
		if string(buf) != body {
			t.Fatalf("step %d: got %q want %q", i, buf, body)
		}
	}
	var after int
	if err := a.DB.QueryRow(`SELECT COUNT(*) FROM snapshots`).Scan(&after); err != nil {
		t.Fatal(err)
	}
	if after != snaps {
		t.Fatalf("live preview created snapshots: %d -> %d", snaps, after)
	}
}

func TestLiveBrokerSubscribeNotifyUnsubscribeAndCaps(t *testing.T) {
	a, _ := newTestApp(t)
	ch, cancel := a.SubscribeProject("prj_broker")
	depCh, depCancel := a.SubscribeDeployment("ws_1", "site")
	defer depCancel()
	a.NotifyProjectRevision("prj_other")
	a.NotifyDeploymentChange("ws_1", "other")
	select {
	case <-ch:
		t.Fatal("unrelated project notification leaked")
	default:
	}
	a.NotifyProjectRevision("prj_broker")
	a.NotifyDeploymentChange("ws_1", "site")
	select {
	case <-ch:
	default:
		t.Fatal("missing project notification")
	}
	select {
	case <-depCh:
	default:
		t.Fatal("missing deployment notification")
	}
	// Buffered size 1: additional notifications never block the publisher.
	for i := 0; i < 20; i++ {
		a.NotifyProjectRevision("prj_broker")
	}
	select {
	case <-ch:
	default:
		t.Fatal("expected buffered project notification")
	}
	cancel()
	cancel() // idempotent
	a.NotifyProjectRevision("prj_broker")
	select {
	case <-ch:
		t.Fatal("notification delivered after unsubscribe")
	default:
	}

	var cancels []func()
	for i := 0; i < liveMaxSubscribersPerKey; i++ {
		c, cancelFn := a.SubscribeProject("prj_caps")
		cancels = append(cancels, cancelFn)
		select {
		case _, ok := <-c:
			t.Fatalf("unexpected signal on fresh subscriber %d (open=%v)", i, ok)
		default:
		}
	}
	over, overCancel := a.SubscribeProject("prj_caps")
	select {
	case _, ok := <-over:
		if ok {
			t.Fatal("expected closed channel on per-key cap")
		}
	default:
		t.Fatal("expected closed channel on per-key cap")
	}
	overCancel()
	for _, fn := range cancels {
		fn()
	}

	// Total cap across distinct keys.
	var all []func()
	for i := 0; i < liveMaxSubscribersTotal; i++ {
		_, fn := a.SubscribeProject("prj_total_" + string(rune('a'+i%26)) + "_" + itoaTest(i))
		all = append(all, fn)
	}
	over2, fn2 := a.SubscribeDeployment("ws_total", "slug")
	select {
	case _, ok := <-over2:
		if ok {
			t.Fatal("expected closed channel on total cap")
		}
	default:
		t.Fatal("expected closed channel on total cap")
	}
	fn2()
	for _, fn := range all {
		fn()
	}
	ch2, fn3 := a.SubscribeDeployment("ws_after", "slug")
	defer fn3()
	a.NotifyDeploymentChange("ws_after", "slug")
	select {
	case <-ch2:
	default:
		t.Fatal("broker unusable after releasing all subscriptions")
	}
}

func TestLiveBrokerConcurrentRaceSafety(t *testing.T) {
	a, admin := newTestApp(t)
	pr := createTestProject(t, a, admin, "all-the-rest", "live-race")
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				ch, cancel := a.SubscribeProject(pr.ID)
				a.NotifyProjectRevision(pr.ID)
				select {
				case <-ch:
				default:
				}
				cancel()
			}
		}(i)
	}
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 10; j++ {
				if _, _, err := a.WriteFiles(admin, pr.ID, "patch", []FileInput{
					{Path: "index.html", Content: []byte("<h1>race</h1>"), MIME: "text/html"},
				}, ""); err != nil {
					t.Error(err)
					return
				}
			}
		}()
	}
	wg.Wait()
}

func TestPublishIdentityDeploymentAndRollbackDoNotNotify(t *testing.T) {
	a, admin := newTestApp(t)
	pr := createTestProject(t, a, admin, "all-the-rest", "identity-site")
	write := func(body string) {
		t.Helper()
		if _, _, err := a.WriteFiles(admin, pr.ID, "patch", []FileInput{
			{Path: "index.html", Content: []byte(body), MIME: "text/html"},
		}, ""); err != nil {
			t.Fatal(err)
		}
	}
	countDeployments := func() int {
		t.Helper()
		var n int
		if err := a.DB.QueryRow(`SELECT COUNT(*) FROM deployments`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	write("<h1>A</h1>")
	dep1, _, err := a.PublishProject(admin, pr.ID, "", true)
	if err != nil {
		t.Fatal(err)
	}
	ch, cancel, err := a.SubscribeDeploymentErr(pr.WorkspaceID, "identity-site")
	if err != nil {
		t.Fatal(err)
	}
	defer cancel()

	// Republishing identical content must be a no-op: no new deployment, no event.
	dep2, _, err := a.PublishProject(admin, pr.ID, "", true)
	if err != nil {
		t.Fatal(err)
	}
	if dep2.ID != dep1.ID || countDeployments() != 1 {
		t.Fatalf("identity publish created a deployment: %s vs %s (count=%d)", dep2.ID, dep1.ID, countDeployments())
	}
	select {
	case <-ch:
		t.Fatal("identity publish notified subscribers")
	default:
	}

	// Changed content creates a new deployment and notifies.
	write("<h1>B</h1>")
	_, _, err = a.PublishProject(admin, pr.ID, "", true)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-ch:
	default:
		t.Fatal("changed publish did not notify")
	}
	write("<h1>C</h1>")
	depC, _, err := a.PublishProject(admin, pr.ID, "", true)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-ch:
	default:
		t.Fatal("changed publish did not notify")
	}

	// Construct a deployment whose snapshot hash equals its predecessor's to
	// exercise RollbackDeployment's identity guard.
	if _, err := a.DB.Exec(`UPDATE deployments SET active=0 WHERE id=?`, depC.ID); err != nil {
		t.Fatal(err)
	}
	dup := Deployment{
		ID: NewID("dep_"), ProjectID: pr.ID, SnapshotID: depC.SnapshotID,
		Slug: "identity-site", PublishURL: depC.PublishURL, Active: true,
		CreatedAt: FormatTime(time.Now().Add(time.Second)),
	}
	if _, err := a.DB.Exec(`INSERT INTO deployments(id,project_id,snapshot_id,slug,publish_url,active,created_at) VALUES(?,?,?,?,?,1,?)`,
		dup.ID, dup.ProjectID, dup.SnapshotID, dup.Slug, dup.PublishURL, dup.CreatedAt); err != nil {
		t.Fatal(err)
	}
	if _, err := a.RollbackDeployment(admin, dup.ID); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ch:
		t.Fatal("identity rollback notified subscribers")
	default:
	}
	// Positive control: rolling back to B from C must notify.
	if _, err := a.RollbackDeployment(admin, depC.ID); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ch:
	default:
		t.Fatal("content-changing rollback did not notify")
	}
}

func itoaTest(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}
