package db

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"zombiezen.com/go/sqlite"
	"zombiezen.com/go/sqlite/sqlitex"
)

// migrations take a database from each version to the next; the version is their
// count so far. A change to the schema is a new one: the earlier never run again.
var migrations = []func(*sqlite.Conn) error{toVersion1, toVersion2}

// migrate brings the database up to date in one transaction.
func migrate(conn *sqlite.Conn) (err error) {
	version := 0
	if err := sqlitex.ExecuteTransient(conn, "CREATE TABLE IF NOT EXISTS schema_version (version INTEGER NOT NULL)", nil); err != nil {
		return err
	}
	if err := sqlitex.ExecuteTransient(conn, "SELECT version FROM schema_version", &sqlitex.ExecOptions{
		ResultFunc: func(st *sqlite.Stmt) error { version = st.ColumnInt(0); return nil },
	}); err != nil {
		return err
	}
	switch {
	case version > len(migrations):
		return fmt.Errorf("database is at version %d, newer than this preamp knows (%d)", version, len(migrations))
	case version == len(migrations):
		return nil
	}

	// Rebuilding a table must neither check nor cascade, which can only be set
	// outside a transaction.
	if err := sqlitex.ExecuteTransient(conn, "PRAGMA foreign_keys = OFF", nil); err != nil {
		return err
	}
	defer func() {
		err = errors.Join(err, sqlitex.ExecuteTransient(conn, "PRAGMA foreign_keys = ON", nil))
	}()

	end, err := sqlitex.ImmediateTransaction(conn)
	if err != nil {
		return err
	}
	defer end(&err)

	for v := version; v < len(migrations); v++ {
		if err := migrations[v](conn); err != nil {
			return fmt.Errorf("migrating to version %d: %w", v+1, err)
		}
	}
	return sqlitex.ExecuteScript(conn, fmt.Sprintf(
		"DELETE FROM schema_version; INSERT INTO schema_version VALUES (%d);", len(migrations)), nil)
}

func matches(conn *sqlite.Conn, query string, args ...any) (found bool, err error) {
	err = sqlitex.ExecuteTransient(conn, query, &sqlitex.ExecOptions{
		Args:       args,
		ResultFunc: func(*sqlite.Stmt) error { found = true; return nil },
	})
	return found, err
}

func hasTable(conn *sqlite.Conn, name string) (bool, error) {
	return matches(conn, "SELECT 1 FROM sqlite_master WHERE type = 'table' AND name = ?", name)
}

// toVersion2 remembers when a vanished song was added, to restore it on return.
func toVersion2(conn *sqlite.Conn) error {
	return sqlitex.ExecuteTransient(conn, "ALTER TABLE missing_song ADD COLUMN created_at TEXT NOT NULL DEFAULT ''", nil)
}

// toVersion1 creates the schema, or converts a database from before versions, in
// which data was filed under usernames.
func toVersion1(conn *sqlite.Conn) error {
	exec := func(query string) error { return sqlitex.ExecuteTransient(conn, query, nil) }
	addColumns := func(columns ...string) error {
		for _, col := range columns {
			table, _, _ := strings.Cut(col, " ")
			if found, err := hasTable(conn, table); err != nil {
				return err
			} else if !found {
				continue
			}
			if err := exec("ALTER TABLE " + col); err != nil && !strings.Contains(err.Error(), "duplicate column name") {
				return fmt.Errorf("%q: %w", col, err)
			}
		}
		return nil
	}
	if err := addColumns(
		"song ADD COLUMN file_mtime INTEGER NOT NULL DEFAULT 0",
		"song ADD COLUMN rg_track_gain REAL",
		"song ADD COLUMN rg_track_peak REAL",
		"song ADD COLUMN rg_album_gain REAL",
		"song ADD COLUMN rg_album_peak REAL",
		"song ADD COLUMN fingerprint TEXT NOT NULL DEFAULT ''",
		"song ADD COLUMN lyrics TEXT",
		"artist ADD COLUMN cover_art TEXT",
		"credential ADD COLUMN api_key_digest BLOB",
	); err != nil {
		return err
	}

	// Set the old tables of user data aside, with their indexes' names freed.
	// legacy_alter_table keeps references pointing at the names, not following them.
	var old []string
	if err := exec("PRAGMA legacy_alter_table = ON"); err != nil {
		return err
	}
	for _, table := range append([]string{"playlist_song"}, userData...) {
		if found, err := hasTable(conn, table); err != nil {
			return err
		} else if !found {
			continue
		}
		var indexes []string
		if err := sqlitex.ExecuteTransient(conn, "SELECT name FROM sqlite_master WHERE type = 'index' AND tbl_name = ? AND sql IS NOT NULL",
			&sqlitex.ExecOptions{Args: []any{table}, ResultFunc: func(st *sqlite.Stmt) error {
				indexes = append(indexes, st.ColumnText(0))
				return nil
			}}); err != nil {
			return err
		}
		for _, index := range indexes {
			if err := exec("DROP INDEX " + index); err != nil {
				return err
			}
		}
		if err := exec("ALTER TABLE " + table + " RENAME TO old_" + table); err != nil {
			return err
		}
		old = append(old, table)
	}
	if err := exec("PRAGMA legacy_alter_table = OFF"); err != nil {
		return err
	}

	if err := sqlitex.ExecuteScript(conn, schema, nil); err != nil {
		return err
	}
	return convertUsernames(conn, old)
}

// convertUsernames copies the data set aside in old_ tables, making a user of
// each username. The name stands in for the subject until they next sign in.
func convertUsernames(conn *sqlite.Conn, old []string) error {
	var names []string
	for _, table := range old {
		if table == "playlist_song" {
			continue
		}
		column := "user_id"
		if table == "credential" {
			column = "username"
		}
		if err := sqlitex.ExecuteTransient(conn, "SELECT DISTINCT "+column+" FROM old_"+table, &sqlitex.ExecOptions{
			ResultFunc: func(st *sqlite.Stmt) error { names = append(names, st.ColumnText(0)); return nil },
		}); err != nil {
			return err
		}
	}
	slices.Sort(names)
	for _, name := range slices.Compact(names) {
		if _, err := saveUser(conn, name, "", "", Access{}); err != nil {
			return err
		}
	}

	// In the order that satisfies references.
	for _, c := range []struct{ table, query string }{
		{"credential", `INSERT INTO credential (id, user_id, hashed_api_key, encrypted_password, client_name, legacy_auth, expires_at, created_at, api_key_digest)
			SELECT o.id, u.id, o.hashed_api_key, o.encrypted_password, o.client_name, o.legacy_auth, o.expires_at, o.created_at, o.api_key_digest
			FROM old_credential o JOIN user u ON u.subject = o.username`},
		{"star", `INSERT OR IGNORE INTO star (id, user_id, item_id, item_type, created_at)
			SELECT o.id, u.id, o.item_id, o.item_type, o.created_at FROM old_star o JOIN user u ON u.subject = o.user_id`},
		{"rating", `INSERT OR IGNORE INTO rating (user_id, item_id, rating)
			SELECT u.id, o.item_id, o.rating FROM old_rating o JOIN user u ON u.subject = o.user_id`},
		{"playlist", `INSERT INTO playlist (id, user_id, name, comment, public, created_at, updated_at)
			SELECT o.id, u.id, o.name, o.comment, o.public, o.created_at, o.updated_at
			FROM old_playlist o JOIN user u ON u.subject = o.user_id`},
		{"playlist_song", `INSERT INTO playlist_song (playlist_id, song_id, position)
			SELECT playlist_id, song_id, position FROM old_playlist_song WHERE playlist_id IN (SELECT id FROM playlist)`},
		// Plays keep their numbers, which the ListenBrainz cursor and since= refer
		// to. Numbering resumes past both, even if the newest plays are gone.
		{"play_history", `INSERT OR IGNORE INTO play_history (seq, id, song_id, user_id, played_at)
			SELECT o.rowid, o.id, o.song_id, u.id, o.played_at FROM old_play_history o JOIN user u ON u.subject = o.user_id
			ORDER BY o.rowid`},
	} {
		if !slices.Contains(old, c.table) {
			continue
		}
		if err := sqlitex.ExecuteTransient(conn, c.query, nil); err != nil {
			return fmt.Errorf("copying %s: %w", c.table, err)
		}
	}
	if slices.Contains(old, "play_history") {
		var last int64
		if err := sqlitex.ExecuteTransient(conn, `SELECT MAX(
				COALESCE((SELECT MAX(seq) FROM play_history), 0),
				COALESCE((SELECT last_rowid FROM listenbrainz_cursor), 0),
				COALESCE((SELECT MAX(seq) FROM sqlite_sequence WHERE name IN ('play_history', 'old_play_history')), 0))`,
			&sqlitex.ExecOptions{ResultFunc: func(st *sqlite.Stmt) error { last = st.ColumnInt64(0); return nil }}); err != nil {
			return err
		}
		if err := sqlitex.ExecuteTransient(conn, "DELETE FROM sqlite_sequence WHERE name IN ('play_history', 'old_play_history')", nil); err != nil {
			return err
		}
		if err := sqlitex.ExecuteTransient(conn, "INSERT INTO sqlite_sequence (name, seq) VALUES ('play_history', ?)",
			&sqlitex.ExecOptions{Args: []any{last}}); err != nil {
			return err
		}
	}

	// playlist_song was set aside first, so it goes before what it references.
	for _, table := range old {
		if err := sqlitex.ExecuteTransient(conn, "DROP TABLE old_"+table, nil); err != nil {
			return err
		}
	}
	return nil
}
