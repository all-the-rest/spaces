package core

import (
	"errors"
	"testing"
)

func TestIndexingProfileAndRollback(t *testing.T) {
	a, admin := newTestApp(t)
	pr := createTestProject(t, a, admin, "all-the-rest", "policy")
	write := func(body string) {
		t.Helper()
		if _, _, err := a.WriteFiles(admin, pr.ID, "patch", []FileInput{{Path: "index.html", Content: []byte(body)}}, ""); err != nil {
			t.Fatal(err)
		}
	}
	publish := func(pref *bool, want bool) Deployment {
		t.Helper()
		d, _, err := a.PublishProjectWithOptions(admin, pr.ID, "", true, pref)
		if err != nil || d.AllowIndexing != want {
			t.Fatalf("publish: %+v %v", d, err)
		}
		active, err := a.ActiveDeployment(pr.WorkspaceID, pr.Slug)
		if err != nil || active != d {
			t.Fatalf("persisted: %+v %v", active, err)
		}
		return d
	}
	profile := func(value string) {
		t.Helper()
		if _, err := a.UpdateProject(admin, pr.ID, "", "", value, ""); err != nil {
			t.Fatal(err)
		}
	}
	on, off := true, false
	write("one")
	first := publish(&on, true)
	write("two")
	second := publish(&off, false)
	if d, err := a.RollbackDeployment(admin, second.ID); err != nil || d.ID != first.ID || !d.AllowIndexing {
		t.Fatalf("rollback preference: %+v %v", d, err)
	}
	profile("confidential")
	// The working tree is still version two. A new deployment must not inherit true.
	third := publish(nil, false)
	if third.ID == first.ID {
		t.Fatal("expected new deployment")
	}
	if d, err := a.RollbackDeployment(admin, second.ID); err != nil || d.ID != first.ID || d.AllowIndexing {
		t.Fatalf("confidential rollback: %+v %v", d, err)
	}
	profile("interactive")
	write("one")
	publish(nil, false)
	publish(&on, true)
	profile("confidential")
	if d := publish(nil, false); d.ID != first.ID {
		t.Fatal("identity publish replaced deployment")
	}
	profile("interactive")
	publish(nil, false)
	publish(&on, true)
	if _, err := a.UnpublishProject(admin, pr.ID); err != nil {
		t.Fatal(err)
	}
	publish(nil, false)
}

func TestStaleDeploymentWriteConflicts(t *testing.T) {
	a, admin := newTestApp(t)
	pr := createTestProject(t, a, admin, "all-the-rest", "race")
	if _, _, err := a.WriteFiles(admin, pr.ID, "patch", []FileInput{{Path: "index.html", Content: []byte("one")}}, ""); err != nil {
		t.Fatal(err)
	}
	on, off := true, false
	d, _, err := a.PublishProjectWithOptions(admin, pr.ID, "", true, &on)
	if err != nil {
		t.Fatal(err)
	}
	tx, err := a.DB.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := confidentialProject(tx, pr.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := a.PublishProjectWithOptions(admin, pr.ID, "", true, &off); err != nil {
		t.Fatal(err)
	}
	_, err = tx.Exec(`UPDATE deployments SET active=0 WHERE id=?`, d.ID)
	if !errors.Is(deploymentWriteError(err), ErrConflict) {
		t.Fatalf("stale activation: %v", err)
	}
	if active, err := a.ActiveDeployment(pr.WorkspaceID, pr.Slug); err != nil || active.AllowIndexing {
		t.Fatalf("lost opt-out: %+v %v", active, err)
	}
}
