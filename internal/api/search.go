package api

import (
	"net/http"
	"strconv"
	"strings"
)

// maxSearchCount bounds one page of each kind. It is well above what a client
// syncing by pages asks for, which would take a shorter page to be the last.
const maxSearchCount = 10000

func (s *Server) handleSearch3(r *http.Request) (*SubsonicResponse, error) {
	// Strip surrounding quotes — Symfonium sends query="" (literal quotes).
	query := strings.TrimSpace(strings.Trim(r.FormValue("query"), "\""))
	matching, containing := ftsQuery(query), "%"+likeEscaper.Replace(query)+"%"

	artistCount := min(intParam(r, "artistCount", 20), maxSearchCount)
	albumCount := min(intParam(r, "albumCount", 20), maxSearchCount)
	songCount := min(intParam(r, "songCount", 20), maxSearchCount)
	artistOffset := intParam(r, "artistOffset", 0)
	albumOffset := intParam(r, "albumOffset", 0)
	songOffset := intParam(r, "songOffset", 0)

	conn, put, err := s.db.ReadConn()
	if err != nil {
		return nil, err
	}
	defer put()

	// An empty query lists everything.
	var result SearchResult3
	if query == "" {
		result.Artists, err = queryAll(conn, artistFromRow, artistSelect+`
			GROUP BY a.id HAVING COUNT(al.id) > 0
			ORDER BY a.name COLLATE NOCASE LIMIT ? OFFSET ?`, artistCount, artistOffset)
	} else {
		result.Artists, err = queryAll(conn, artistFromRow, artistSelect+`
			WHERE a.rowid IN (SELECT rowid FROM artist_fts WHERE artist_fts MATCH ?)
			   OR a.name LIKE ? ESCAPE '\'
			GROUP BY a.id HAVING COUNT(al.id) > 0
			ORDER BY a.name = ? COLLATE NOCASE DESC, a.name COLLATE NOCASE
			LIMIT ? OFFSET ?`, matching, containing, query, artistCount, artistOffset)
	}
	if err != nil {
		return nil, err
	}

	if query == "" {
		result.Albums, err = queryAll(conn, albumFromRow, albumSelect+`
			ORDER BY al.name COLLATE NOCASE LIMIT ? OFFSET ?`, albumCount, albumOffset)
	} else {
		result.Albums, err = queryAll(conn, albumFromRow, albumSelect+`
			WHERE al.rowid IN (SELECT rowid FROM album_fts WHERE album_fts MATCH ?1)
			   OR al.name LIKE ?2 ESCAPE '\'
			ORDER BY al.name = ?3 COLLATE NOCASE DESC, al.name LIKE ?2 ESCAPE '\' DESC, al.name COLLATE NOCASE
			LIMIT ?4 OFFSET ?5`, matching, containing, query, albumCount, albumOffset)
	}
	if err != nil {
		return nil, err
	}

	if query == "" {
		result.Songs, err = queryAll(conn, songFromRow, songSelect+`
			ORDER BY s.title COLLATE NOCASE LIMIT ? OFFSET ?`, songCount, songOffset)
	} else {
		result.Songs, err = queryAll(conn, songFromRow, songSelect+`
			JOIN song_fts ON song_fts.rowid = s.rowid
			WHERE song_fts MATCH ?
			ORDER BY rank LIMIT ? OFFSET ?`, matching, songCount, songOffset)
	}
	if err != nil {
		return nil, err
	}

	viewer := userID(r)
	annotateSongs(conn, viewer, result.Songs)
	annotateAlbums(conn, viewer, result.Albums)
	annotateArtists(conn, viewer, result.Artists)

	resp := ok()
	resp.SearchResult3 = &result
	return resp, nil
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
