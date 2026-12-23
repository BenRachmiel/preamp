package db

import (
	"path/filepath"
	"testing"

	"zombiezen.com/go/sqlite"
	"zombiezen.com/go/sqlite/sqlitex"
)

func TestOpenAddsKeyDigestToExistingDB(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	conn, err := sqlite.OpenConn(path)
	if err != nil {
		t.Fatalf("OpenConn: %v", err)
	}
	if err := sqlitex.ExecuteScript(conn, `
		CREATE TABLE credential (id TEXT PRIMARY KEY, username TEXT NOT NULL, hashed_api_key BLOB NOT NULL,
			encrypted_password BLOB, client_name TEXT NOT NULL DEFAULT '', legacy_auth INTEGER NOT NULL DEFAULT 0,
			expires_at TEXT, created_at TEXT NOT NULL DEFAULT '');
		INSERT INTO credential (id, username, hashed_api_key) VALUES ('c1', 'alice', x'00');`, nil); err != nil {
		t.Fatalf("old schema: %v", err)
	}
	conn.Close()

	for range 2 { // the migration must also be a no-op the second time
		database, err := Open(path)
		if err != nil {
			t.Fatalf("Open: %v", err)
		}
		rc, put, err := database.ReadConn()
		if err != nil {
			t.Fatalf("ReadConn: %v", err)
		}
		var rows int
		err = sqlitex.ExecuteTransient(rc, "SELECT 1 FROM credential WHERE api_key_digest IS NULL",
			&sqlitex.ExecOptions{ResultFunc: func(*sqlite.Stmt) error { rows++; return nil }})
		put()
		database.Close()
		if err != nil || rows != 1 {
			t.Fatalf("rows = %d, err = %v, want the old credential", rows, err)
		}
	}
}
