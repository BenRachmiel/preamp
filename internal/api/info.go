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

	songs := []SongID3{}
	err = sqlitex.ExecuteTransient(conn, `
		SELECT s.id, s.title, s.track, s.disc, s.year, s.genre,
		       s.duration, s.size, s.suffix, s.bitrate, s.content_type, s.path,
		       a.name, a.id, al.name, al.id, al.cover_art,
		       s.rg_track_gain, s.rg_track_peak, s.rg_album_gain, s.rg_album_peak
		FROM play_history ph
		JOIN song s ON s.id = ph.song_id
		JOIN artist a ON a.id = s.artist_id
		JOIN album al ON al.id = s.album_id
		WHERE a.name = ?
		GROUP BY s.id
		ORDER BY COUNT(*) DESC LIMIT ?
	`, &sqlitex.ExecOptions{
		Args: []any{artistName, count},
		ResultFunc: func(stmt *sqlite.Stmt) error {
			songs = append(songs, songFromRow(stmt))
			return nil
		},
	})
	if err != nil {
		return nil, err
	}

	username := usernameFromRequest(r)
	annotateSongs(conn, username, songs)

	resp := ok()
	resp.TopSongs = &TopSongs{Songs: songs}
	return resp, nil
}
