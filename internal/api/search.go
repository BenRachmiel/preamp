package api

import (
	"net/http"
	"strconv"
	"strings"

	"zombiezen.com/go/sqlite"
	"zombiezen.com/go/sqlite/sqlitex"
)

func (s *Server) handleSearch3(w http.ResponseWriter, r *http.Request) {
	// Strip surrounding quotes — Symfonium sends query="" (literal quotes).
	query := strings.TrimSpace(strings.Trim(r.FormValue("query"), "\""))
	matching, containing := ftsQuery(query), "%"+likeEscaper.Replace(query)+"%"

	artistCount := intParam(r, "artistCount", 20)
	albumCount := intParam(r, "albumCount", 20)
	songCount := intParam(r, "songCount", 20)
	artistOffset := intParam(r, "artistOffset", 0)
	albumOffset := intParam(r, "albumOffset", 0)
	songOffset := intParam(r, "songOffset", 0)

	conn, put, err := s.db.ReadConn()
	if err != nil {
		writeError(w, r, 0, "database error")
		return
	}
	defer put()

	result := SearchResult3{
		Artists: []ArtistID3{},
		Albums:  []AlbumID3{},
		Songs:   []SongID3{},
	}

	// Search artists
	var artistSQL string
	var artistArgs []any
	if query == "" {
		artistSQL = `
			SELECT a.id, a.name, COUNT(al.id) as album_count, a.cover_art
			FROM artist a
			JOIN album al ON al.artist_id = a.id
			GROUP BY a.id
			ORDER BY a.name COLLATE NOCASE
			LIMIT ? OFFSET ?`
		artistArgs = []any{artistCount, artistOffset}
	} else {
		artistSQL = `
			SELECT a.id, a.name, COUNT(al.id) as album_count, a.cover_art
			FROM artist a
			JOIN album al ON al.artist_id = a.id
			WHERE a.rowid IN (SELECT rowid FROM artist_fts WHERE artist_fts MATCH ?)
			   OR a.name LIKE ? ESCAPE '\'
			GROUP BY a.id
			ORDER BY a.name = ? COLLATE NOCASE DESC, a.name COLLATE NOCASE
			LIMIT ? OFFSET ?`
		artistArgs = []any{matching, containing, query, artistCount, artistOffset}
	}
	err = sqlitex.ExecuteTransient(conn, artistSQL, &sqlitex.ExecOptions{
		Args: artistArgs,
		ResultFunc: func(stmt *sqlite.Stmt) error {
			result.Artists = append(result.Artists, artistFromRow(stmt))
			return nil
		},
	})
	if err != nil {
		writeError(w, r, 0, "query error")
		return
	}

	// Search albums
	var albumSQL string
	var albumArgs []any
	if query == "" {
		albumSQL = `
			SELECT al.id, al.name, a.name, a.id, al.year, al.genre,
			       al.cover_art, al.song_count, al.duration, al.created_at
			FROM album al
			JOIN artist a ON a.id = al.artist_id
			ORDER BY al.name COLLATE NOCASE
			LIMIT ? OFFSET ?`
		albumArgs = []any{albumCount, albumOffset}
	} else {
		albumSQL = `
			SELECT al.id, al.name, a.name, a.id, al.year, al.genre,
			       al.cover_art, al.song_count, al.duration, al.created_at
			FROM album al
			JOIN artist a ON a.id = al.artist_id
			WHERE al.rowid IN (SELECT rowid FROM album_fts WHERE album_fts MATCH ?1)
			   OR al.name LIKE ?2 ESCAPE '\'
			ORDER BY al.name = ?3 COLLATE NOCASE DESC, al.name LIKE ?2 ESCAPE '\' DESC, al.name COLLATE NOCASE
			LIMIT ?4 OFFSET ?5`
		albumArgs = []any{matching, containing, query, albumCount, albumOffset}
	}
	err = sqlitex.ExecuteTransient(conn, albumSQL, &sqlitex.ExecOptions{
		Args: albumArgs,
		ResultFunc: func(stmt *sqlite.Stmt) error {
			result.Albums = append(result.Albums, albumFromRow(stmt))
			return nil
		},
	})
	if err != nil {
		writeError(w, r, 0, "query error")
		return
	}

	// Search songs — use FTS5 when query is non-empty, plain scan otherwise.
	var songSQL string
	var songArgs []any
	if query == "" {
		songSQL = `
			SELECT s.id, s.title, s.track, s.disc, s.year, s.genre,
			       s.duration, s.size, s.suffix, s.bitrate, s.content_type, s.path,
			       a.name, a.id, al.name, al.id, al.cover_art,
			       s.rg_track_gain, s.rg_track_peak, s.rg_album_gain, s.rg_album_peak
			FROM song s
			JOIN artist a ON a.id = s.artist_id
			JOIN album al ON al.id = s.album_id
			ORDER BY s.title COLLATE NOCASE
			LIMIT ? OFFSET ?`
		songArgs = []any{songCount, songOffset}
	} else {
		songSQL = `
			SELECT s.id, s.title, s.track, s.disc, s.year, s.genre,
			       s.duration, s.size, s.suffix, s.bitrate, s.content_type, s.path,
			       a.name, a.id, al.name, al.id, al.cover_art,
			       s.rg_track_gain, s.rg_track_peak, s.rg_album_gain, s.rg_album_peak
			FROM song_fts fts
			JOIN song s ON s.rowid = fts.rowid
			JOIN artist a ON a.id = s.artist_id
			JOIN album al ON al.id = s.album_id
			WHERE song_fts MATCH ?
			ORDER BY rank
			LIMIT ? OFFSET ?`
		songArgs = []any{matching, songCount, songOffset}
	}
	err = sqlitex.ExecuteTransient(conn, songSQL, &sqlitex.ExecOptions{
		Args: songArgs,
		ResultFunc: func(stmt *sqlite.Stmt) error {
			result.Songs = append(result.Songs, songFromRow(stmt))
			return nil
		},
	})
	if err != nil {
		writeError(w, r, 0, "query error")
		return
	}

	username := usernameFromRequest(r)
	annotateSongs(conn, username, result.Songs)
	annotateAlbums(conn, username, result.Albums)
	annotateArtists(conn, username, result.Artists)

	resp := ok()
	resp.SearchResult3 = &result
	writeResponse(w, r, resp)
}

// ftsQuery matches rows that have every word of the query at the start of a word,
// in any order and column. The words are quoted, so none is taken for FTS5 syntax.
func ftsQuery(query string) string {
	words := strings.Fields(query)
	for i, word := range words {
		words[i] = `"` + strings.ReplaceAll(word, `"`, `""`) + `"*`
	}
	return strings.Join(words, " ")
}

// likeEscaper escapes a string for use in a LIKE pattern with ESCAPE '\'.
var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

func intParam(r *http.Request, name string, fallback int) int {
	v := r.FormValue(name)
	if v == "" {
		return fallback
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 {
		return fallback
	}
	return n
}
