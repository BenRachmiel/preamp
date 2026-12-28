package db

import (
	"fmt"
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

func TestOpenRefusesANewerDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "new.db")
	database, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	run(t, database, "UPDATE schema_version SET version = version + 1")
	database.Close()

	if database, err := Open(path); err == nil {
		database.Close()
		t.Fatal("opened a database newer than this preamp")
	}
}

func TestDeletedUserStaysDeleted(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.db")
	database, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	u := signIn(t, database, "s", "ada", Access{})
	run(t, database, fmt.Sprintf(`
		INSERT INTO play_history (id, song_id, user_id) VALUES ('p', 'x', %[1]d);
		INSERT INTO star (id, user_id, item_id, item_type) VALUES ('st', %[1]d, 'x', 'song');`, u.ID))
	if err := database.DeleteUser(u.ID); err != nil {
		t.Fatal(err)
	}

	// Nothing can be left, or written afterwards, under an id with no user.
	conn, put, err := database.WriteConn()
	if err != nil {
		t.Fatal(err)
	}
	err = sqlitex.ExecuteTransient(conn, fmt.Sprintf(
		"INSERT INTO star (id, user_id, item_id, item_type) VALUES ('late', %d, 'x', 'song')", u.ID), nil)
	put()
	if err == nil {
		t.Error("starred as a deleted user")
	}
	database.Close()

	database, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if got := one(t, database, "SELECT (SELECT count(*) FROM user) + (SELECT count(*) FROM star) + (SELECT count(*) FROM play_history)"); got != "0" {
		t.Errorf("rows left = %s", got)
	}
	if again := signIn(t, database, "s", "ada", Access{}); again.ID == u.ID {
		t.Error("the id was reused")
	}
}
