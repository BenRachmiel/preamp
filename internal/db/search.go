package db

import (
	"zombiezen.com/go/sqlite"
	"zombiezen.com/go/sqlite/sqlitex"
)

// RebuildSearch fills the search tables from the library. Contentless FTS5 tables
// don't support DELETE, so they are dropped and recreated. The script runs in a
// transaction: concurrent reads see either the old or the new tables.
func RebuildSearch(conn *sqlite.Conn) error {
	return sqlitex.ExecuteScript(conn, `
		DROP TABLE IF EXISTS song_fts;
		DROP TABLE IF EXISTS artist_fts;
		DROP TABLE IF EXISTS album_fts;`+searchTables+`
		INSERT INTO song_fts(rowid, title, artist_name, album_name)
			SELECT s.rowid, s.title, a.name, al.name
			FROM song s
			JOIN artist a ON a.id = s.artist_id
			JOIN album al ON al.id = s.album_id;
		INSERT INTO artist_fts(rowid, name) SELECT rowid, name FROM artist;
		INSERT INTO album_fts(rowid, name, artist_name)
			SELECT al.rowid, al.name, a.name FROM album al JOIN artist a ON a.id = al.artist_id;`, nil)
}
