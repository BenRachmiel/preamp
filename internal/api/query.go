package api

import (
	"zombiezen.com/go/sqlite"
	"zombiezen.com/go/sqlite/sqlitex"
)

// The start of every query for songs, albums or artists, to be followed by any further
// joins, WHERE and so on. The columns are those that songFromRow, albumFromRow and
// artistFromRow read, in their order.
const (
	songSelect = `
		SELECT s.id, s.title, s.track, s.disc, s.year, s.genre,
		       s.duration, s.size, s.suffix, s.bitrate, s.content_type, s.path,
		       a.name, a.id, al.name, al.id, al.cover_art,
		       s.rg_track_gain, s.rg_track_peak, s.rg_album_gain, s.rg_album_peak, s.created_at
		FROM song s
		JOIN artist a ON a.id = s.artist_id
		JOIN album al ON al.id = s.album_id `
	albumSelect = `
		SELECT al.id, al.name, a.name, a.id, al.year, al.genre,
		       al.cover_art, al.song_count, al.duration, al.created_at
		FROM album al
		JOIN artist a ON a.id = al.artist_id `
	artistSelect = `
		SELECT a.id, a.name, COUNT(al.id), a.cover_art
		FROM artist a
		LEFT JOIN album al ON al.artist_id = a.id `
)

// queryAll returns the rows of a query, or an empty slice if there are none.
func queryAll[T any](conn *sqlite.Conn, fromRow func(*sqlite.Stmt) T, query string, args ...any) ([]T, error) {
	rows := []T{}
	err := sqlitex.ExecuteTransient(conn, query, &sqlitex.ExecOptions{
		Args:       args,
		ResultFunc: func(stmt *sqlite.Stmt) error { rows = append(rows, fromRow(stmt)); return nil },
	})
	return rows, err
}
