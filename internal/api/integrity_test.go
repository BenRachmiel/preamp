package api

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"zombiezen.com/go/sqlite"
)

func TestScrobbleSentTwiceCountsOnce(t *testing.T) {
	srv := testServer(t)
	seedData(t, srv)

	for range 2 {
		if got := getJSON(t, srv, "/rest/scrobble?u=testuser&id=s1&time=1700000000000")["status"]; got != "ok" {
			t.Fatalf("status = %v, want ok: a client retrying must not be told to keep trying", got)
		}
	}
	// A repeat in a batch does not hide the song that is new.
	getJSON(t, srv, "/rest/scrobble?u=testuser&id=s1&time=1700000000000&id=s2&time=1700000001000")

	conn, put, err := srv.db.ReadConn()
	if err != nil {
		t.Fatal(err)
	}
	defer put()
	plays, err := queryAll(conn, func(st *sqlite.Stmt) string { return st.ColumnText(0) }, "SELECT song_id FROM play_history ORDER BY song_id")
	if err != nil || len(plays) != 2 {
		t.Errorf("plays = %v, err = %v, want one each of s1 and s2", plays, err)
	}
}

func TestAnnotatingNothingIsRefused(t *testing.T) {
	srv := testServer(t)
	seedData(t, srv)

	for _, path := range []string{
		"/rest/star?id=nope", "/rest/star?albumId=s1", "/rest/setRating?id=nope&rating=3",
	} {
		resp := getJSON(t, srv, path+"&u=testuser")
		if e, _ := resp["error"].(map[string]any); e == nil || e["code"] != float64(70) {
			t.Errorf("%s = %v, want error 70", path, resp)
		}
	}
	for _, path := range []string{
		"/rest/star?albumId=alb1", "/rest/setRating?id=art1&rating=3", "/rest/unstar?id=nope", "/rest/setRating?id=nope&rating=0",
	} {
		if got := getJSON(t, srv, path+"&u=testuser")["status"]; got != "ok" {
			t.Errorf("%s = %v, want ok", path, got)
		}
	}
}

func TestProfilingIsNotOnTheAdminPort(t *testing.T) {
	srv := multiUser(t)
	w := internal(t, srv, "GET", "/debug/pprof/", "boss", "")
	wantStatus(t, w, http.StatusNotFound)

	w = httptest.NewRecorder()
	DebugHandler().ServeHTTP(w, httptest.NewRequest("GET", "/debug/pprof/", nil))
	wantStatus(t, w, http.StatusOK)
}
