package db

import (
	"errors"
	"fmt"
	"path/filepath"
	"testing"

	"zombiezen.com/go/sqlite"
	"zombiezen.com/go/sqlite/sqlitex"
)

func testDB(t *testing.T) *DB {
	t.Helper()
	database, err := Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { database.Close() })
	return database
}

func signIn(t *testing.T, database *DB, subject, name string, access Access) User {
	t.Helper()
	u, err := database.SignIn(subject, name, "", access)
	if err != nil {
		t.Fatalf("SignIn(%q): %v", subject, err)
	}
	return u
}

func run(t *testing.T, database *DB, script string) {
	t.Helper()
	conn, put, err := database.WriteConn()
	if err != nil {
		t.Fatal(err)
	}
	defer put()
	if err := sqlitex.ExecuteScript(conn, script, nil); err != nil {
		t.Fatal(err)
	}
}

func one(t *testing.T, database *DB, query string) (value string) {
	t.Helper()
	conn, put, err := database.ReadConn()
	if err != nil {
		t.Fatal(err)
	}
	defer put()
	if err := sqlitex.ExecuteTransient(conn, query, &sqlitex.ExecOptions{ResultFunc: func(st *sqlite.Stmt) error {
		value = st.ColumnText(0)
		return nil
	}}); err != nil {
		t.Fatal(err)
	}
	return value
}

func TestSignInWithoutAdminsIsOpen(t *testing.T) {
	database := testDB(t)
	u := signIn(t, database, "sub", "ada", Access{})
	if u.Status != StatusActive || !(Access{}).Admin(u) {
		t.Errorf("user = %+v, want an active admin", u)
	}
}

func TestSignInWaitsForApproval(t *testing.T) {
	database := testDB(t)
	access := Access{Superadmins: []string{"boss"}}

	boss := signIn(t, database, "boss", "ada", access)
	if !access.Admin(boss) {
		t.Errorf("listed user %+v is not an admin", boss)
	}
	u := signIn(t, database, "sub", "grace", access)
	if u.Status != StatusPending || access.Active(u) || access.Admin(u) {
		t.Errorf("user = %+v, want pending", u)
	}
	// Signing in again changes neither their id nor their standing.
	if again := signIn(t, database, "sub", "grace", access); again.ID != u.ID || again.Status != StatusPending {
		t.Errorf("second sign-in = %+v", again)
	}
}

func TestSignInFollowsNamesWithoutSharingThem(t *testing.T) {
	database := testDB(t)
	first := signIn(t, database, "1", "ada", Access{})
	second := signIn(t, database, "2", "ada", Access{})
	if second.Name != "ada-2" {
		t.Errorf("name = %q, want ada-2", second.Name)
	}
	if again := signIn(t, database, "2", "ada", Access{}); again.Name != "ada-2" {
		t.Errorf("name = %q, want it kept", again.Name)
	}

	// Subsonic clients sign in with the name, so a new one upstream changes nothing.
	later := signIn(t, database, "1", "countess", Access{})
	if later.ID != first.ID || later.Name != "ada" {
		t.Errorf("later = %+v, want the name kept", later)
	}
	if other := signIn(t, database, "3", "ADA", Access{}); other.Name == "ADA" {
		t.Errorf("name = %q, want one differing by more than case", other.Name)
	}
	// Whoever was known only by their subject gets a name once it is learned.
	signIn(t, database, "4", "", Access{})
	if named := signIn(t, database, "4", "grace", Access{}); named.Name != "grace" {
		t.Errorf("name = %q, want grace", named.Name)
	}
}

func TestPendingAccountsAreBounded(t *testing.T) {
	database := testDB(t)
	access := Access{Superadmins: []string{"boss"}}
	for i := range maxPendingUsers {
		signIn(t, database, fmt.Sprint(i), "", access)
	}
	if _, err := database.SignIn("one too many", "", "", access); !errors.Is(err, ErrTooManyPending) {
		t.Errorf("err = %v, want ErrTooManyPending", err)
	}
	signIn(t, database, "boss", "ada", access)
}

func TestMergeUsers(t *testing.T) {
	database := testDB(t)
	rig := signIn(t, database, "rig", "rig", Access{})
	me := signIn(t, database, "me", "ada", Access{})
	run(t, database, fmt.Sprintf(`
		INSERT INTO play_history (id, song_id, user_id, played_at) VALUES ('p1', 's', %[1]d, 'a'), ('p2', 's', %[2]d, 'b');
		INSERT INTO rating (user_id, item_id, rating) VALUES (%[1]d, 's', 1), (%[2]d, 's', 5);`, rig.ID, me.ID))

	for range 2 { // the setting stays for a while
		if _, err := database.MergeUsers("rig", "me", Access{}); err != nil {
			t.Fatal(err)
		}
	}
	for query, want := range map[string]string{
		fmt.Sprintf("SELECT count(*) FROM play_history WHERE user_id = %d", me.ID): "2",
		"SELECT group_concat(rating) FROM rating":                                  "5",
		"SELECT group_concat(subject) FROM user":                                   "me",
	} {
		if got := one(t, database, query); got != want {
			t.Errorf("%s = %q, want %q", query, got, want)
		}
	}
	if _, err := database.MergeUsers("me", "me", Access{}); err == nil {
		t.Error("merging a user into themselves succeeded")
	}
}

func TestMergeUsersWillNotInventATarget(t *testing.T) {
	database := testDB(t)
	signIn(t, database, "rig", "rig", Access{})

	if _, err := database.MergeUsers("rig", "typo", Access{Superadmins: []string{"me"}}); err == nil {
		t.Error("merged into a user nobody is")
	}
	// A superadmin need not have signed in yet.
	if _, err := database.MergeUsers("rig", "me", Access{Superadmins: []string{"me"}}); err != nil {
		t.Error(err)
	}
}

func TestDeleteUser(t *testing.T) {
	database := testDB(t)
	u := signIn(t, database, "sub", "ada", Access{})
	run(t, database, fmt.Sprintf(`
		INSERT INTO playlist (id, user_id, name) VALUES ('l', %[1]d, 'mix');
		INSERT INTO playlist_song VALUES ('l', 's', 0);
		INSERT INTO play_history (id, song_id, user_id) VALUES ('p', 's', %[1]d);`, u.ID))

	if err := database.DeleteUser(u.ID); err != nil {
		t.Fatal(err)
	}
	if got := one(t, database, "SELECT (SELECT count(*) FROM user) + (SELECT count(*) FROM playlist_song) + (SELECT count(*) FROM play_history)"); got != "0" {
		t.Errorf("rows left = %s", got)
	}
	if err := database.DeleteUser(u.ID); !errors.Is(err, ErrNoUser) {
		t.Errorf("err = %v, want ErrNoUser", err)
	}
}

// A database from before there were users: data filed under usernames, and
// foreign keys to song.
func TestOpenAdoptsUsernames(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	conn, err := sqlite.OpenConn(path)
	if err != nil {
		t.Fatal(err)
	}
	err = sqlitex.ExecuteScript(conn, `
		CREATE TABLE credential (id TEXT PRIMARY KEY, username TEXT NOT NULL, hashed_api_key BLOB NOT NULL,
			encrypted_password BLOB, client_name TEXT NOT NULL DEFAULT '', legacy_auth INTEGER NOT NULL DEFAULT 0,
			created_at TEXT NOT NULL DEFAULT '', expires_at TEXT);
		CREATE INDEX idx_credential_username ON credential(username);
		CREATE TABLE playlist (id TEXT PRIMARY KEY, user_id TEXT NOT NULL, name TEXT NOT NULL,
			comment TEXT NOT NULL DEFAULT '', public INTEGER NOT NULL DEFAULT 0,
			created_at TEXT NOT NULL DEFAULT '', updated_at TEXT NOT NULL DEFAULT '');
		CREATE TABLE playlist_song (playlist_id TEXT NOT NULL, song_id TEXT NOT NULL REFERENCES song(id),
			position INTEGER NOT NULL, PRIMARY KEY (playlist_id, position));
		INSERT INTO credential (id, username, hashed_api_key) VALUES ('c', 'ada', x'00');
		INSERT INTO playlist (id, user_id, name) VALUES ('l', 'grace', 'mix');
		INSERT INTO playlist_song VALUES ('l', 's', 0);
		CREATE TABLE play_history (id TEXT PRIMARY KEY, song_id TEXT NOT NULL, user_id TEXT NOT NULL, played_at TEXT NOT NULL);
		INSERT INTO play_history VALUES ('p1', 's', 'ada', 't'), ('p2', 's', 'ada', 't'), ('p3', 's', 'ada', 'u');`, nil)
	conn.Close()
	if err != nil {
		t.Fatal(err)
	}

	for range 2 {
		database, err := Open(path)
		if err != nil {
			t.Fatalf("Open: %v", err)
		}
		for query, want := range map[string]string{
			"SELECT group_concat(subject || ':' || name || ':' || status) FROM (SELECT * FROM user ORDER BY name)": "ada:ada:active,grace:grace:active",
			"SELECT u.name FROM credential c JOIN user u ON u.id = c.user_id":                                      "ada",
			"SELECT u.name FROM playlist p JOIN user u ON u.id = p.user_id":                                        "grace",
			"SELECT group_concat(id) FROM play_history":                                                            "p1,p3", // sent twice, kept once
			"SELECT count(*) FROM sqlite_master WHERE name LIKE 'old!_%' ESCAPE '!'":                               "0",
			"SELECT count(*) FROM pragma_foreign_key_check":                                                        "0",
			"SELECT song_id FROM playlist_song":                                                                    "s",
			"SELECT count(*) FROM sqlite_master WHERE name = 'playlist_song' AND sql LIKE '%REFERENCES song%'":     "0",
		} {
			if got := one(t, database, query); got != want {
				t.Errorf("%s = %q, want %q", query, got, want)
			}
		}
		database.Close()
	}
}
