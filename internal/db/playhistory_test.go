package db

import (
	"path/filepath"
	"testing"

	"zombiezen.com/go/sqlite"
	"zombiezen.com/go/sqlite/sqlitex"
)

// The ListenBrainz forwarder and the collector resume after a rowid, so a
// deleted play's rowid must never be handed out again.
func TestPlayHistoryRowidsAreNeverReused(t *testing.T) {
	const oldSchema = `
		CREATE TABLE play_history (id TEXT PRIMARY KEY, song_id TEXT NOT NULL, user_id TEXT NOT NULL,
			played_at TEXT NOT NULL DEFAULT '');
		CREATE TABLE listenbrainz_cursor (id INTEGER PRIMARY KEY CHECK (id = 1), last_rowid INTEGER NOT NULL);
		INSERT INTO play_history (rowid, id, song_id, user_id) VALUES (3, 'a', 's', 'u'), (7, 'b', 's', 'u');
		INSERT INTO listenbrainz_cursor VALUES (1, 9);` // 8 and 9 were already deleted

	path := filepath.Join(t.TempDir(), "old.db")
	conn, err := sqlite.OpenConn(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := sqlitex.ExecuteScript(conn, oldSchema, nil); err != nil {
		t.Fatal(err)
	}
	conn.Close()

	var rows []int64
	for i := range 2 { // the migration must also be a no-op the second time
		database, err := Open(path)
		if err != nil {
			t.Fatalf("Open: %v", err)
		}
		conn, put, err := database.WriteConn()
		if err != nil {
			t.Fatal(err)
		}
		// The plays here refer to no song.
		if err := sqlitex.ExecuteTransient(conn, "PRAGMA foreign_keys = OFF", nil); err != nil {
			t.Fatal(err)
		}
		if i == 1 {
			rows = nil
			err = sqlitex.ExecuteScript(conn, `
				DELETE FROM play_history WHERE id = 'c';
				INSERT INTO play_history (id, song_id, user_id) VALUES ('d', 's', 'u');`, nil)
		} else {
			err = sqlitex.ExecuteScript(conn, `
				INSERT INTO play_history (id, song_id, user_id) VALUES ('c', 's', 'u');`, nil)
		}
		if err != nil {
			t.Fatal(err)
		}
		if err := sqlitex.ExecuteTransient(conn, "SELECT rowid FROM play_history ORDER BY rowid",
			&sqlitex.ExecOptions{ResultFunc: func(st *sqlite.Stmt) error { rows = append(rows, st.ColumnInt64(0)); return nil }}); err != nil {
			t.Fatal(err)
		}
		put()
		database.Close()
	}
	if len(rows) != 3 || rows[0] != 3 || rows[1] != 7 || rows[2] != 11 {
		t.Errorf("rowids = %v, want [3 7 11]", rows)
	}
}
