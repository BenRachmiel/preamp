package api

import (
	"net/http"

	"zombiezen.com/go/sqlite"
	"zombiezen.com/go/sqlite/sqlitex"
)

// The info and similar-songs endpoints have nothing to tell, but clients expect an
// answer for any item that exists.

func (s *Server) handleGetArtistInfo2(r *http.Request) (*SubsonicResponse, error) {
	resp := ok()
	resp.ArtistInfo2 = &ArtistInfo2{SimilarArtist: []ArtistID3{}}
	return resp, s.requireItem(r, itemTypeArtist)
}

func (s *Server) handleGetAlbumInfo2(r *http.Request) (*SubsonicResponse, error) {
	resp := ok()
	resp.AlbumInfo = &AlbumInfo{}
	return resp, s.requireItem(r, itemTypeAlbum)
}

func (s *Server) handleGetSimilarSongs2(r *http.Request) (*SubsonicResponse, error) {
	resp := ok()
	resp.SimilarSongs2 = &SimilarSongs2{Songs: []SongID3{}}
	return resp, s.requireItem(r, itemTypeSong)
}

// requireItem fails unless the requested item exists. Item types are also table names.
func (s *Server) requireItem(r *http.Request, itemType string) error {
	id, err := requireParam(r, "id")
	if err != nil {
		return err
	}

	conn, put, err := s.db.ReadConn()
	if err != nil {
		return err
	}
	defer put()

	found := false
	err = sqlitex.ExecuteTransient(conn, "SELECT 1 FROM "+itemType+" WHERE id = ?", &sqlitex.ExecOptions{
		Args:       []any{id},
		ResultFunc: func(*sqlite.Stmt) error { found = true; return nil },
	})
	if err != nil {
		return err
	}
	if !found {
		return &apiError{70, itemType + " not found"}
	}
	return nil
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
