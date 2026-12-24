package api

import (
	"testing"

	"zombiezen.com/go/sqlite"
	"zombiezen.com/go/sqlite/sqlitex"
)

// A client that queues plays offline may send songs deleted since.
func TestScrobbleSkipsUnknownSongs(t *testing.T) {
	srv := testServer(t)
	seedData(t, srv)

	resp := getJSON(t, srv, "/rest/scrobble?u=alice&id=s1&id=gone&id=s3&time=1700000000000&time=1700000100000&time=1700000200000")
	if resp["status"] != "ok" {
		t.Fatalf("status = %v, want ok: %v", resp["status"], resp["error"])
	}
	want := map[string]string{"s1": "2023-11-14T22:13:20", "s3": "2023-11-14T22:16:40"}
	if got := plays(t, srv); len(got) != 2 || got["s1"] != want["s1"] || got["s3"] != want["s3"] {
		t.Errorf("plays = %v, want %v", got, want)
	}

	resp = getJSON(t, srv, "/rest/scrobble?u=alice&id=gone")
	if resp["status"] != "failed" || resp["error"].(map[string]any)["code"] != 70.0 {
		t.Errorf("only unknown songs: got %v, want error 70", resp)
	}
}

// plays returns the recorded play time of each song.
func plays(t *testing.T, srv *Server) map[string]string {
	t.Helper()
	conn, put, err := srv.db.ReadConn()
	if err != nil {
		t.Fatal(err)
	}
	defer put()
	got := map[string]string{}
	if err := sqlitex.ExecuteTransient(conn, "SELECT song_id, played_at FROM play_history", &sqlitex.ExecOptions{
		ResultFunc: func(stmt *sqlite.Stmt) error { got[stmt.ColumnText(0)] = stmt.ColumnText(1); return nil },
	}); err != nil {
		t.Fatal(err)
	}
	return got
}
