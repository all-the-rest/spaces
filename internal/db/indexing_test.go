package db

import "testing"

func TestUpgradeDeploymentIndexing(t *testing.T) {
	dir := t.TempDir()
	conn, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	// Reconstruct the pre-0005 schema with a legacy deployment.
	if _, err := conn.Exec(`ALTER TABLE deployments DROP COLUMN allow_indexing;
		DELETE FROM schema_migrations WHERE version='0005_deployment_indexing.sql';
		PRAGMA foreign_keys=OFF;
		INSERT INTO deployments VALUES('legacy','p','s','demo','url',1,'now');
		PRAGMA foreign_keys=ON;`); err != nil {
		t.Fatal(err)
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	upgraded, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer upgraded.Close()
	var allowed bool
	if err := upgraded.QueryRow(`SELECT allow_indexing FROM deployments WHERE id='legacy' AND active=1`).Scan(&allowed); err != nil || allowed {
		t.Fatalf("legacy deployment: indexing=%v err=%v", allowed, err)
	}
}
