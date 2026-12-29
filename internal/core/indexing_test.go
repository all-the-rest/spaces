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

// The API's ordered list and predecessor selection must agree even if several
// deployments share their timestamp. The earliest deployment has no predecessor.
func TestRollbackPredecessorOrderMatchesDeploymentList(t *testing.T) {
	a, admin := newTestApp(t)
	pr := createTestProject(t, a, admin, "all-the-rest", "rollback-order")
	var deployments []Deployment
	for _, body := range []string{"one", "two", "three"} {
		if _, _, err := a.WriteFiles(admin, pr.ID, "patch", []FileInput{{Path: "index.html", Content: []byte(body)}}, ""); err != nil {
			t.Fatal(err)
		}
		d, _, err := a.PublishProjectWithOptions(admin, pr.ID, "", true, nil)
		if err != nil {
			t.Fatal(err)
		}
		deployments = append(deployments, d)
	}
	if _, err := a.DB.Exec("UPDATE deployments SET created_at=? WHERE project_id=?", "2026-12-29T12:00:00Z", pr.ID); err != nil {
		t.Fatal(err)
	}
	list, err := a.ListDeployments(admin, pr.ID)
	if err != nil || len(list) != 3 {
		t.Fatalf("list: %+v %v", list, err)
	}
	for i, want := range []Deployment{deployments[2], deployments[1], deployments[0]} {
		if list[i].ID != want.ID {
			t.Fatalf("list order at %d: got %s want %s", i, list[i].ID, want.ID)
		}
	}
	for i := 2; i > 0; i-- {
		d, err := a.RollbackDeployment(admin, deployments[i].ID)
		if err != nil || d.ID != deployments[i-1].ID || !d.Active {
			t.Fatalf("rollback from %s: %+v %v", deployments[i].ID, d, err)
		}
	}
	if _, err := a.RollbackDeployment(admin, deployments[0].ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("oldest rollback: %v", err)
	}
}
