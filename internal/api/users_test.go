package api

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"zombiezen.com/go/sqlite"
)

// multiUser is a server with one superadmin, "boss".
func multiUser(t *testing.T) *Server {
	t.Helper()
	srv := testServer(t, testServerOpts{collectorToken: "collector"})
	srv.cfg.Superadmins = []string{"boss"}
	seedData(t, srv)
	return srv
}

// internal calls the internal port for user, as rig does.
func internal(t *testing.T, srv *Server, method, target, user, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	req.Header.Set("Remote-User", user)
	req.Header.Set("Remote-Name", "Name%20of%20"+user)
	w := httptest.NewRecorder()
	srv.AdminHandler().ServeHTTP(w, req)
	return w
}

func wantStatus(t *testing.T, w *httptest.ResponseRecorder, status int) {
	t.Helper()
	if w.Code != status {
		t.Errorf("status = %d, want %d: %s", w.Code, status, w.Body)
	}
}

func wantRest(t *testing.T, w *httptest.ResponseRecorder, fragment string) {
	t.Helper()
	if !strings.Contains(w.Body.String(), fragment) {
		t.Errorf("body = %s, want it to contain %q", w.Body, fragment)
	}
}

func userNamed(t *testing.T, srv *Server, subject string) string {
	t.Helper()
	u, err := srv.db.UserBy("WHERE subject = ?", subject)
	if err != nil {
		t.Fatal(err)
	}
	return strconv.FormatInt(u.ID, 10)
}

func TestPendingUserCanDoNothingUntilApproved(t *testing.T) {
	srv := multiUser(t)

	who := decodeJSON[whoami](t, internal(t, srv, "GET", "/admin/whoami", "new", ""))
	if who != (whoami{who.ID, "Name of new", "pending", false}) {
		t.Errorf("whoami = %+v", who)
	}
	wantStatus(t, internal(t, srv, "GET", "/admin/credentials", "new", ""), http.StatusForbidden)
	wantStatus(t, internal(t, srv, "GET", "/admin/stats", "new", ""), http.StatusForbidden)
	wantRest(t, internal(t, srv, "GET", "/rest/getArtists?f=json", "new", ""), "account is pending")

	users := decodeJSON[[]adminUser](t, internal(t, srv, "GET", "/admin/users", "boss", ""))
	if len(users) != 2 || users[0].Status != "pending" || users[0].Locked || !users[1].Locked {
		t.Fatalf("users = %+v", users)
	}
	id := userNamed(t, srv, "new")
	wantStatus(t, internal(t, srv, "PATCH", "/admin/users/"+id, "boss", `{"status":"active"}`), http.StatusOK)

	wantRest(t, internal(t, srv, "GET", "/rest/getArtists?f=json", "new", ""), "ABBA")
	wantStatus(t, internal(t, srv, "GET", "/admin/credentials", "new", ""), http.StatusOK)
	// A listener reads and keeps their own data, but runs nothing.
	wantStatus(t, internal(t, srv, "POST", "/admin/scan", "new", ""), http.StatusForbidden)
	wantStatus(t, internal(t, srv, "GET", "/admin/users", "new", ""), http.StatusForbidden)
	wantStatus(t, internal(t, srv, "GET", "/admin/playhistory", "new", ""), http.StatusForbidden)
	wantRest(t, internal(t, srv, "GET", "/rest/startScan?f=json", "new", ""), "only an admin")
	wantRest(t, internal(t, srv, "GET", "/rest/getUser?f=json&username=Name+of+new", "new", ""), `"adminRole":false`)
	wantRest(t, internal(t, srv, "GET", "/rest/getUser?f=json&username=Name+of+boss", "new", ""), "only an admin")
}

func TestAdminManagesUsers(t *testing.T) {
	srv := multiUser(t)
	internal(t, srv, "GET", "/admin/whoami", "boss", "")
	internal(t, srv, "GET", "/admin/whoami", "other", "")
	boss, other := userNamed(t, srv, "boss"), userNamed(t, srv, "other")

	wantStatus(t, internal(t, srv, "PATCH", "/admin/users/"+boss, "boss", `{"status":"disabled"}`), http.StatusForbidden)
	wantStatus(t, internal(t, srv, "PATCH", "/admin/users/"+other, "boss", `{"role":"owner"}`), http.StatusBadRequest)
	wantStatus(t, internal(t, srv, "PATCH", "/admin/users/nobody", "boss", `{}`), http.StatusNotFound)
	wantStatus(t, internal(t, srv, "PATCH", "/admin/users/"+other, "boss", `{"status":"active","role":"admin"}`), http.StatusOK)

	// An admin manages listeners, but not the superadmin, other admins or
	// themselves, and grants no admin.
	internal(t, srv, "GET", "/admin/whoami", "peer", "")
	internal(t, srv, "GET", "/admin/whoami", "new", "")
	peer, listener := userNamed(t, srv, "peer"), userNamed(t, srv, "new")
	wantStatus(t, internal(t, srv, "PATCH", "/admin/users/"+peer, "boss", `{"status":"active","role":"admin"}`), http.StatusOK)
	for _, id := range []string{boss, peer, other} {
		wantStatus(t, internal(t, srv, "PATCH", "/admin/users/"+id, "other", `{"status":"disabled"}`), http.StatusForbidden)
		wantStatus(t, internal(t, srv, "DELETE", "/admin/users/"+id, "other", ""), http.StatusForbidden)
	}
	wantStatus(t, internal(t, srv, "PATCH", "/admin/users/"+listener, "other", `{"role":"admin"}`), http.StatusForbidden)
	// Sending the role they already have, as approval does, is no change to it.
	wantStatus(t, internal(t, srv, "PATCH", "/admin/users/"+listener, "other", `{"status":"active","role":"listener"}`), http.StatusOK)
	wantStatus(t, internal(t, srv, "PATCH", "/admin/users/"+peer, "boss", `{"role":"listener"}`), http.StatusOK)
	wantStatus(t, internal(t, srv, "DELETE", "/admin/users/"+other, "boss", ""), http.StatusNoContent)
}

func TestDisablingStopsCredentialsAtOnce(t *testing.T) {
	srv := multiUser(t)
	srv.cfg.AuthDisabled, srv.cfg.EncryptionKey = false, testEncryptionKey
	seedCredential(t, srv, "grace", "gracepassword", true)
	execSQL(t, srv, "UPDATE user SET status = 'active'")
	wantRest(t, get(t, srv, "/rest/ping?f=json&u=grace&p=gracepassword"), `"ok"`)

	execSQL(t, srv, "UPDATE user SET status = 'disabled'")
	for _, query := range []string{"u=grace&p=gracepassword", "apiKey=gracepassword"} {
		wantRest(t, get(t, srv, "/rest/ping?f=json&"+query), `"failed"`)
	}
}

func TestCredentialLimits(t *testing.T) {
	srv := multiUser(t)
	srv.cfg.AuthDisabled = false
	seedCredential(t, srv, "grace", "gracepassword", true)
	execSQL(t, srv, "UPDATE credential SET no_history = 1, read_only = 1")

	wantRest(t, get(t, srv, "/rest/scrobble?f=json&apiKey=gracepassword&id=s1"), `"ok"`)
	for _, call := range []string{"star?id=s1", "unstar?id=s1", "setRating?id=s1&rating=5", "createPlaylist?name=x", "deletePlaylist?id=x", "updatePlaylist?playlistId=x"} {
		wantRest(t, get(t, srv, "/rest/"+call+"&f=json&apiKey=gracepassword"), "read-only")
	}
	w := internal(t, srv, "GET", "/admin/history", "boss", "")
	if body := strings.TrimSpace(w.Body.String()); body != `{"entries":[]}` {
		t.Errorf("history = %s, want none", body)
	}
}

func TestHistoryIsTheCallersOwn(t *testing.T) {
	srv := multiUser(t)
	addPlayAt(t, srv, "s1", "grace", time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC))
	addPlayAt(t, srv, "s2", "ada", time.Date(2026, 1, 1, 11, 0, 0, 0, time.UTC))
	execSQL(t, srv, "UPDATE user SET status = 'active'")

	mine := decodeJSON[playHistoryResponse](t, internal(t, srv, "GET", "/admin/history", "ada", ""))
	if len(mine.Entries) != 1 || mine.Entries[0].User != "Name of ada" {
		t.Fatalf("history = %+v", mine)
	}
	all := decodeJSON[playHistoryResponse](t, internal(t, srv, "GET", "/admin/playhistory", "boss", ""))
	if len(all.Entries) != 2 {
		t.Errorf("everyone's history = %+v", all)
	}
}

func TestPlaylistsOfOthersAndMissingSongs(t *testing.T) {
	srv := multiUser(t)
	for _, who := range []string{"ada", "grace"} {
		internal(t, srv, "GET", "/admin/whoami", who, "")
	}
	execSQL(t, srv, "UPDATE user SET status = 'active'")
	wantRest(t, internal(t, srv, "GET", "/rest/createPlaylist?f=json&name=mix&songId=s1&songId=s2&songId=s3", "ada", ""), `"songCount":3`)

	wantRest(t, internal(t, srv, "GET", "/rest/getPlaylists?f=json", "grace", ""), `"playlist":[]`)
	execSQL(t, srv, "UPDATE playlist SET public = 1")
	wantRest(t, internal(t, srv, "GET", "/rest/getPlaylists?f=json", "grace", ""), `"owner":"Name of ada"`)

	// s2 goes missing: it is not listed, and an edit by index does not lose it.
	execSQL(t, srv, "INSERT INTO missing_song (id, fingerprint, path, title, artist, album) VALUES ('s2', '', '', '', '', '')")
	execSQL(t, srv, "DELETE FROM song WHERE id = 's2'")
	wantRest(t, internal(t, srv, "GET", "/rest/getPlaylists?f=json", "ada", ""), `"songCount":2`)
	id := playlistID(t, srv)
	wantRest(t, internal(t, srv, "GET", "/rest/updatePlaylist?f=json&playlistId="+id+"&songIndexToRemove=1", "ada", ""), `"ok"`)
	wantRest(t, internal(t, srv, "GET", "/rest/createPlaylist?f=json&playlistId="+id+"&songId=s1", "ada", ""), `"songCount":1`)

	conn, put, err := srv.db.ReadConn()
	if err != nil {
		t.Fatal(err)
	}
	defer put()
	entries, err := playlistEntries(conn, id)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 || entries[0].songID != "s1" || entries[1].songID != "s2" {
		t.Errorf("entries = %+v, want s1 and the missing s2", entries)
	}
}

func playlistID(t *testing.T, srv *Server) string {
	t.Helper()
	conn, put, err := srv.db.ReadConn()
	if err != nil {
		t.Fatal(err)
	}
	defer put()
	ids, err := queryAll(conn, func(st *sqlite.Stmt) string { return st.ColumnText(0) }, "SELECT id FROM playlist")
	if err != nil || len(ids) != 1 {
		t.Fatalf("playlists = %v, %v", ids, err)
	}
	return ids[0]
}

func TestAdminSeesAndRevokesCredentialsBelowThem(t *testing.T) {
	srv := multiUser(t)
	theirs := seedCredential(t, srv, "grace", "gracepassword", false)
	mine := seedCredential(t, srv, "ada", "adapassword", false)
	execSQL(t, srv, "UPDATE user SET status = 'active'")

	list := func(user, query string) []adminCredential {
		return decodeJSON[[]adminCredential](t, internal(t, srv, "GET", "/admin/credentials"+query, user, ""))
	}
	if got := list("boss", "?scope=all"); len(got) != 2 {
		t.Errorf("everyone's = %+v", got)
	}
	if got := list("boss", ""); len(got) != 0 {
		t.Errorf("boss's own = %+v", got)
	}
	wantStatus(t, internal(t, srv, "GET", "/admin/credentials?scope=all", "ada", ""), http.StatusForbidden)
	wantStatus(t, internal(t, srv, "DELETE", "/admin/credentials/"+theirs, "ada", ""), http.StatusNotFound)
	// Renewing would extend someone's access for them.
	wantStatus(t, internal(t, srv, "POST", "/admin/credentials/"+mine+"/renew", "boss", ""), http.StatusNotFound)
	// An admin revokes listeners' keys, not a superadmin's or another admin's.
	bosses := seedCredential(t, srv, "boss", "bosspassword", false)
	execSQL(t, srv, "UPDATE user SET role = 'admin' WHERE subject = 'ada'")
	wantStatus(t, internal(t, srv, "DELETE", "/admin/credentials/"+bosses, "ada", ""), http.StatusNotFound)
	execSQL(t, srv, "UPDATE user SET role = 'admin' WHERE subject = 'grace'")
	wantStatus(t, internal(t, srv, "DELETE", "/admin/credentials/"+theirs, "ada", ""), http.StatusNotFound)
	wantStatus(t, internal(t, srv, "DELETE", "/admin/credentials/"+theirs, "boss", ""), http.StatusNoContent)
}
