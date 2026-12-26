package api

import (
	"net/http"

	"zombiezen.com/go/sqlite"
	"zombiezen.com/go/sqlite/sqlitex"
)

func (s *Server) handleGetArtistInfo2(r *http.Request) (*SubsonicResponse, error) {
	id, err := requireParam(r, "id")
	if err != nil {
		return nil, err
	}

	conn, put, err := s.db.ReadConn()
	if err != nil {
		return nil, err
	}
	defer put()

	found := false
	if err := sqlitex.ExecuteTransient(conn,
		`SELECT 1 FROM artist WHERE id = ?`,
		&sqlitex.ExecOptions{
			Args: []any{id},
			ResultFunc: func(stmt *sqlite.Stmt) error { found = true; return nil },
		}); err != nil {
		return nil, err
	}
	if !found {
		return nil, &apiError{70, "artist not found"}
	}

	resp := ok()
	resp.ArtistInfo2 = &ArtistInfo2{SimilarArtist: []ArtistID3{}}
	return resp, nil
}

func (s *Server) handleGetAlbumInfo2(r *http.Request) (*SubsonicResponse, error) {
	id, err := requireParam(r, "id")
	if err != nil {
		return nil, err
	}

	conn, put, err := s.db.ReadConn()
	if err != nil {
		return nil, err
	}
	defer put()

	found := false
	if err := sqlitex.ExecuteTransient(conn,
		`SELECT 1 FROM album WHERE id = ?`,
		&sqlitex.ExecOptions{
			Args: []any{id},
			ResultFunc: func(stmt *sqlite.Stmt) error { found = true; return nil },
		}); err != nil {
		return nil, err
	}
	if !found {
		return nil, &apiError{70, "album not found"}
	}

	resp := ok()
	resp.AlbumInfo = &AlbumInfo{}
	return resp, nil
}

func (s *Server) handleGetSimilarSongs2(r *http.Request) (*SubsonicResponse, error) {
	id, err := requireParam(r, "id")
	if err != nil {
		return nil, err
	}

	conn, put, err := s.db.ReadConn()
	if err != nil {
		return nil, err
	}
	defer put()

	found := false
	if err := sqlitex.ExecuteTransient(conn,
		`SELECT 1 FROM song WHERE id = ?`,
		&sqlitex.ExecOptions{
			Args: []any{id},
			ResultFunc: func(stmt *sqlite.Stmt) error { found = true; return nil },
		}); err != nil {
		return nil, err
	}
	if !found {
		return nil, &apiError{70, "song not found"}
	}

	resp := ok()
	resp.SimilarSongs2 = &SimilarSongs2{Songs: []SongID3{}}
	return resp, nil
}

func (s *Server) handleGetTopSongs(r *http.Request) (*SubsonicResponse, error) {
	artistName, err := requireParam(r, "artist")
	if err != nil {
		return nil, err
	}

	count := intParam(r, "count", 50)
	if count > 500 {
		count = 500
	}

	conn, put, err := s.db.ReadConn()
	if err != nil {
		return nil, err
	}
	defer put()

	songs, err := queryAll(conn, songFromRow, songSelect+`
		JOIN play_history ph ON ph.song_id = s.id
		WHERE a.name = ? GROUP BY s.id ORDER BY COUNT(*) DESC LIMIT ?`, artistName, count)
	if err != nil {
		return nil, err
	}

	username := usernameFromRequest(r)
	annotateSongs(conn, username, songs)

	resp := ok()
	resp.TopSongs = &TopSongs{Songs: songs}
	return resp, nil
}
