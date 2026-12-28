package db

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"math/rand/v2"
	"strings"

	"zombiezen.com/go/sqlite"
	"zombiezen.com/go/sqlite/sqlitex"
)

const readPoolSize = 4

// DB holds separate write and read connection pools per design constraints.
type DB struct {
	write *sqlitex.Pool
	read  *sqlitex.Pool
}

func Open(path string) (*DB, error) {
	write, err := sqlitex.NewPool(path, sqlitex.PoolOptions{
		PoolSize: 1,
		Flags:    sqlite.OpenReadWrite | sqlite.OpenCreate | sqlite.OpenWAL,
	})
	if err != nil {
		return nil, fmt.Errorf("opening write pool: %w", err)
	}

	read, err := sqlitex.NewPool(path, sqlitex.PoolOptions{
		PoolSize: readPoolSize,
		Flags:    sqlite.OpenReadOnly | sqlite.OpenWAL,
	})
	if err != nil {
		write.Close()
		return nil, fmt.Errorf("opening read pool: %w", err)
	}

	db := &DB{write: write, read: read}
	if err := db.init(); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

func (db *DB) init() error {
	conn, err := db.write.Take(context.Background())
	if err != nil {
		return fmt.Errorf("taking write conn: %w", err)
	}
	defer db.write.Put(conn)

	for _, pragma := range []string{
		"PRAGMA foreign_keys = ON",
		"PRAGMA busy_timeout = 5000",
		"PRAGMA synchronous = NORMAL",
		"PRAGMA journal_mode = WAL",
		"PRAGMA cache_size = -64000",
		"PRAGMA mmap_size = 30000000",
		"PRAGMA temp_store = MEMORY",
	} {
		if err := sqlitex.ExecuteTransient(conn, pragma, nil); err != nil {
			return fmt.Errorf("pragma %q: %w", pragma, err)
		}
	}

	if err := renameUsernameColumn(conn); err != nil {
		return fmt.Errorf("renaming credential.username: %w", err)
	}

	if err := sqlitex.ExecuteScript(conn, schema, nil); err != nil {
		return err
	}

	// Idempotent column migrations — SQLite has no ADD COLUMN IF NOT EXISTS.
	// Only ignore "duplicate column name" errors; propagate anything else.
	for _, col := range []string{
		"song ADD COLUMN file_mtime INTEGER NOT NULL DEFAULT 0",
		"song ADD COLUMN rg_track_gain REAL",
		"song ADD COLUMN rg_track_peak REAL",
		"song ADD COLUMN rg_album_gain REAL",
		"song ADD COLUMN rg_album_peak REAL",
		"credential ADD COLUMN api_key_digest BLOB",
		"song ADD COLUMN fingerprint TEXT NOT NULL DEFAULT ''",
		"artist ADD COLUMN cover_art TEXT",
		"song ADD COLUMN lyrics TEXT",
		"credential ADD COLUMN no_history INTEGER NOT NULL DEFAULT 0",
		"credential ADD COLUMN read_only INTEGER NOT NULL DEFAULT 0",
	} {
		if err := sqlitex.ExecuteTransient(conn, "ALTER TABLE "+col, nil); err != nil &&
			!strings.Contains(err.Error(), "duplicate column name") {
			return fmt.Errorf("migration %q: %w", col, err)
		}
	}

	// Indexes on migrated columns cannot live in schema, which runs first.
	if err := sqlitex.ExecuteTransient(conn,
		"CREATE INDEX IF NOT EXISTS idx_credential_key_digest ON credential(api_key_digest)", nil); err != nil {
		return fmt.Errorf("indexing key digest: %w", err)
	}

	if err := migratePlayHistory(conn); err != nil {
		return fmt.Errorf("migrating play history: %w", err)
	}
	if err := migratePlaylistSong(conn); err != nil {
		return fmt.Errorf("migrating playlist songs: %w", err)
	}
	if err := adoptUsernames(conn); err != nil {
		return fmt.Errorf("turning usernames into users: %w", err)
	}

	if err := upgradeIndex(conn); err != nil {
		return fmt.Errorf("upgrading index: %w", err)
	}

	// Set busy_timeout on all read connections so they retry instead of
	// failing immediately when the writer holds the WAL lock.
	for range readPoolSize {
		rc, err := db.read.Take(context.Background())
		if err != nil {
			return fmt.Errorf("taking read conn for pragma: %w", err)
		}
		if err := sqlitex.ExecuteTransient(rc, "PRAGMA busy_timeout = 5000", nil); err != nil {
			db.read.Put(rc)
			return fmt.Errorf("read pragma busy_timeout: %w", err)
		}
		db.read.Put(rc)
	}

	return nil
}

func matches(conn *sqlite.Conn, query string) (found bool, err error) {
	err = sqlitex.ExecuteTransient(conn, query,
		&sqlitex.ExecOptions{ResultFunc: func(*sqlite.Stmt) error { found = true; return nil }})
	return found, err
}

// renameUsernameColumn runs ahead of the schema, which indexes the new name.
func renameUsernameColumn(conn *sqlite.Conn) error {
	old, err := matches(conn, "SELECT 1 FROM pragma_table_info('credential') WHERE name = 'username'")
	if err != nil || !old {
		return err
	}
	return sqlitex.ExecuteTransient(conn, "ALTER TABLE credential RENAME COLUMN username TO user_id", nil)
}

// migratePlaylistSong rebuilds a playlist_song table that has a foreign key to
// song, which would forbid keeping the entry of a missing one.
func migratePlaylistSong(conn *sqlite.Conn) error {
	old, err := matches(conn, "SELECT 1 FROM sqlite_master WHERE name = 'playlist_song' AND sql LIKE '%REFERENCES song%'")
	if err != nil || !old {
		return err
	}
	return sqlitex.ExecuteScript(conn, `
		ALTER TABLE playlist_song RENAME TO playlist_song_old;`+playlistSong+`
		INSERT INTO playlist_song SELECT playlist_id, song_id, position FROM playlist_song_old;
		DROP TABLE playlist_song_old;
	`, nil)
}

// migratePlayHistory rebuilds a play_history table whose rowids could be reused,
// or that has a foreign key to song, keeping every rowid. Numbering resumes after
// the ListenBrainz cursor, which may already be past the newest remaining play.
func migratePlayHistory(conn *sqlite.Conn) (err error) {
	done, err := matches(conn, `SELECT 1 FROM sqlite_master
		WHERE name = 'play_history' AND sql LIKE '%AUTOINCREMENT%' AND sql NOT LIKE '%REFERENCES%'`)
	if err != nil || done {
		return err
	}

	// Copying must not fail on a play whose song is already missing.
	if err := sqlitex.ExecuteTransient(conn, "PRAGMA foreign_keys = OFF", nil); err != nil {
		return err
	}
	defer func() {
		err = errors.Join(err, sqlitex.ExecuteTransient(conn, "PRAGMA foreign_keys = ON", nil))
	}()

	// ExecuteScript is atomic. Dropping the old table drops its indexes, so
	// playHistory runs again to create them.
	return sqlitex.ExecuteScript(conn, `
		ALTER TABLE play_history RENAME TO play_history_old;`+playHistory+`
		INSERT INTO play_history (seq, id, song_id, user_id, played_at)
			SELECT rowid, id, song_id, user_id, played_at FROM play_history_old;
		DROP TABLE play_history_old;`+playHistory+`
		DELETE FROM sqlite_sequence WHERE name = 'play_history';
		INSERT INTO sqlite_sequence (name, seq) SELECT 'play_history', MAX(
			COALESCE((SELECT MAX(seq) FROM play_history), 0),
			COALESCE((SELECT last_rowid FROM listenbrainz_cursor), 0));
	`, nil)
}

// readerVersion is bumped when the tag reader starts reading existing files
// differently, so that the next scan re-reads files that have not changed.
const readerVersion = 4

func upgradeIndex(conn *sqlite.Conn) error {
	var version int
	if err := sqlitex.ExecuteTransient(conn, "PRAGMA user_version", &sqlitex.ExecOptions{
		ResultFunc: func(stmt *sqlite.Stmt) error { version = stmt.ColumnInt(0); return nil },
	}); err != nil {
		return err
	}
	if version >= readerVersion {
		return nil
	}
	return sqlitex.ExecuteScript(conn, fmt.Sprintf(
		"UPDATE song SET file_mtime = 0; PRAGMA user_version = %d;", readerVersion), nil)
}

// WriteConn borrows the single write connection. Caller must call put when done.
func (db *DB) WriteConn() (conn *sqlite.Conn, put func(), err error) {
	c, err := db.write.Take(context.Background())
	if err != nil {
		return nil, nil, err
	}
	return c, func() { db.write.Put(c) }, nil
}

// ReadConn borrows a read connection. Caller must call put when done.
func (db *DB) ReadConn() (conn *sqlite.Conn, put func(), err error) {
	c, err := db.read.Take(context.Background())
	if err != nil {
		return nil, nil, err
	}
	return c, func() { db.read.Put(c) }, nil
}

func (db *DB) Close() {
	if db.write != nil {
		db.write.Close()
	}
	if db.read != nil {
		db.read.Close()
	}
}

// NewID generates a random 16-byte hex ID using a fast PRNG.
// These IDs are internal primary keys, not security tokens — crypto/rand
// is unnecessary and its per-call syscall overhead is significant during scans.
func NewID() string {
	var b [16]byte
	binary.LittleEndian.PutUint64(b[:8], rand.Uint64())
	binary.LittleEndian.PutUint64(b[8:], rand.Uint64())
	return hex.EncodeToString(b[:])
}
