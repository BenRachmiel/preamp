package db

import (
	"fmt"
	"testing"

	"zombiezen.com/go/sqlite"
	"zombiezen.com/go/sqlite/sqlitex"
)

func TestRenameUser(t *testing.T) {
	database, err := Open(t.TempDir() + "/test.db")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer database.Close()

	exec := func(script string) {
		t.Helper()
		conn, put, err := database.WriteConn()
		if err != nil {
			t.Fatalf("WriteConn: %v", err)
		}
		defer put()
		if err := sqlitex.ExecuteScript(conn, script, nil); err != nil {
			t.Fatalf("exec: %v", err)
		}
	}
	rows := func(query string) (got []string) {
		t.Helper()
		conn, put, err := database.ReadConn()
		if err != nil {
			t.Fatalf("ReadConn: %v", err)
		}
		defer put()
		if err := sqlitex.ExecuteTransient(conn, query, &sqlitex.ExecOptions{
			ResultFunc: func(st *sqlite.Stmt) error { got = append(got, st.ColumnText(0)); return nil },
		}); err != nil {
			t.Fatalf("query: %v", err)
		}
		return got
	}

	exec(`
		INSERT INTO artist (id, name) VALUES ('ar', 'A');
		INSERT INTO album (id, artist_id, name) VALUES ('al', 'ar', 'B');
		INSERT INTO song (id, album_id, artist_id, title, suffix, content_type, path)
			VALUES ('s', 'al', 'ar', 'C', 'mp3', 'audio/mpeg', '/c.mp3');
		INSERT INTO credential (id, username, hashed_api_key) VALUES ('c', 'old', x'00');
		INSERT INTO play_history (id, song_id, user_id) VALUES ('p1', 's', 'old'), ('p2', 's', 'other');
		INSERT INTO playlist (id, user_id, name) VALUES ('pl', 'old', 'mix');
		INSERT INTO star (id, user_id, item_id, item_type) VALUES
			('1', 'old', 's', 'song'), ('2', 'new', 's', 'song'), ('3', 'old', 'al', 'album');
		INSERT INTO rating (user_id, item_id, rating) VALUES ('old', 's', 1), ('new', 's', 5), ('old', 'al', 3);
	`)

	moved, err := database.RenameUser("old", "new")
	if err != nil {
		t.Fatalf("RenameUser: %v", err)
	}
	if moved != 5 { // credential, play, playlist, one star, one rating
		t.Errorf("moved = %d, want 5", moved)
	}
	for query, want := range map[string]string{
		"SELECT username FROM credential":                                                "[new]",
		"SELECT user_id FROM play_history ORDER BY id":                                   "[new other]",
		"SELECT user_id FROM playlist":                                                   "[new]",
		"SELECT user_id || ':' || item_id FROM star ORDER BY item_id":                    "[new:al new:s]",
		"SELECT user_id || ':' || item_id || ':' || rating FROM rating ORDER BY item_id": "[new:al:3 new:s:5]",
	} {
		if got := fmt.Sprint(rows(query)); got != want {
			t.Errorf("%s = %s, want %s", query, got, want)
		}
	}

	if moved, err := database.RenameUser("old", "new"); err != nil || moved != 0 {
		t.Errorf("second run moved %d, err %v; want 0, nil", moved, err)
	}
	// Renaming to itself would delete the user's stars and ratings.
	if _, err := database.RenameUser("new", "new"); err == nil {
		t.Error("renaming a user to itself should fail")
	}
	if got := len(rows("SELECT id FROM star")); got != 2 {
		t.Errorf("stars = %d, want 2", got)
	}
}
