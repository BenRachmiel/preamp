package api

import "net/http"

func (s *Server) handleGetAlbumList2(r *http.Request) (*SubsonicResponse, error) {
	listType, err := requireParam(r, "type")
	if err != nil {
		return nil, err
	}

	size := intParam(r, "size", 10)
	if size > 500 {
		size = 500
	}
	offset := intParam(r, "offset", 0)

	conn, put, err := s.db.ReadConn()
	if err != nil {
		return nil, err
	}
	defer put()

	var query string
	var args []any

	switch listType {
	case "random":
		query = albumSelect + `
			ORDER BY RANDOM() LIMIT ?`
		args = []any{size}
	case "newest":
		query = albumSelect + `
			ORDER BY al.created_at DESC LIMIT ? OFFSET ?`
		args = []any{size, offset}
	case "alphabeticalByName":
		query = albumSelect + `
			ORDER BY al.name COLLATE NOCASE LIMIT ? OFFSET ?`
		args = []any{size, offset}
	case "alphabeticalByArtist":
		query = albumSelect + `
			ORDER BY a.name COLLATE NOCASE, al.name COLLATE NOCASE LIMIT ? OFFSET ?`
		args = []any{size, offset}
	case "byYear":
		fromYear := intParam(r, "fromYear", 0)
		toYear := intParam(r, "toYear", 9999)
		query = albumSelect + `
			WHERE al.year BETWEEN ? AND ?
			ORDER BY al.year LIMIT ? OFFSET ?`
		args = []any{fromYear, toYear, size, offset}
	case "byGenre":
		genre, err := requireParam(r, "genre")
		if err != nil {
			return nil, err
		}
		query = albumSelect + `
			WHERE al.genre = ?
			ORDER BY al.name COLLATE NOCASE LIMIT ? OFFSET ?`
		args = []any{genre, size, offset}
	case "starred":
		username, err := requireUsername(r)
		if err != nil {
			return nil, err
		}
		query = albumSelect + `
			JOIN star st ON st.item_id = al.id
			WHERE st.user_id = ? AND st.item_type = ?
			ORDER BY st.created_at DESC LIMIT ? OFFSET ?`
		args = []any{username, itemTypeAlbum, size, offset}
	case "recent":
		username, err := requireUsername(r)
		if err != nil {
			return nil, err
		}
		query = albumSelect + `
			JOIN song s ON s.album_id = al.id
			JOIN play_history ph ON ph.song_id = s.id
			WHERE ph.user_id = ?
			GROUP BY al.id
			ORDER BY MAX(ph.played_at) DESC LIMIT ? OFFSET ?`
		args = []any{username, size, offset}
	case "frequent":
		username, err := requireUsername(r)
		if err != nil {
			return nil, err
		}
		query = albumSelect + `
			JOIN song s ON s.album_id = al.id
			JOIN play_history ph ON ph.song_id = s.id
			WHERE ph.user_id = ?
			GROUP BY al.id
			ORDER BY COUNT(*) DESC LIMIT ? OFFSET ?`
		args = []any{username, size, offset}
	default:
		return nil, &apiError{0, "unknown list type: " + listType}
	}

	albums, err := queryAll(conn, albumFromRow, query, args...)
	if err != nil {
		return nil, err
	}

	annotateAlbums(conn, usernameFromRequest(r), albums)

	resp := ok()
	resp.AlbumList2 = &AlbumList2{Albums: albums}
	return resp, nil
}

func (s *Server) handleGetRandomSongs(r *http.Request) (*SubsonicResponse, error) {
	size := intParam(r, "size", 10)
	if size > 500 {
		size = 500
	}

	conn, put, err := s.db.ReadConn()
	if err != nil {
		return nil, err
	}
	defer put()

	songs, err := queryAll(conn, songFromRow, songSelect+`ORDER BY RANDOM() LIMIT ?`, size)
	if err != nil {
		return nil, err
	}

	username := usernameFromRequest(r)
	annotateSongs(conn, username, songs)

	resp := ok()
	resp.RandomSongs = &RandomSongs{Songs: songs}
	return resp, nil
}

func (s *Server) handleGetStarred2(r *http.Request) (*SubsonicResponse, error) {
	username, err := requireUsername(r)
	if err != nil {
		return nil, err
	}

	conn, put, err := s.db.ReadConn()
	if err != nil {
		return nil, err
	}
	defer put()

	var result Starred2
	result.Artists, err = queryAll(conn, artistFromRow, artistSelect+`
		JOIN star st ON st.item_id = a.id
		WHERE st.user_id = ? AND st.item_type = ?
		GROUP BY a.id ORDER BY st.created_at DESC`, username, itemTypeArtist)
	if err != nil {
		return nil, err
	}
	result.Albums, err = queryAll(conn, albumFromRow, albumSelect+`
		JOIN star st ON st.item_id = al.id
		WHERE st.user_id = ? AND st.item_type = ?
		ORDER BY st.created_at DESC`, username, itemTypeAlbum)
	if err != nil {
		return nil, err
	}
	result.Songs, err = queryAll(conn, songFromRow, songSelect+`
		JOIN star st ON st.item_id = s.id
		WHERE st.user_id = ? AND st.item_type = ?
		ORDER BY st.created_at DESC`, username, itemTypeSong)
	if err != nil {
		return nil, err
	}

	annotateSongs(conn, username, result.Songs)
	annotateAlbums(conn, username, result.Albums)
	annotateArtists(conn, username, result.Artists)

	resp := ok()
	resp.Starred2 = &result
	return resp, nil
}

func (s *Server) handleGetSongsByGenre(r *http.Request) (*SubsonicResponse, error) {
	genre, err := requireParam(r, "genre")
	if err != nil {
		return nil, err
	}

	count := intParam(r, "count", 10)
	if count > 500 {
		count = 500
	}
	offset := intParam(r, "offset", 0)

	conn, put, err := s.db.ReadConn()
	if err != nil {
		return nil, err
	}
	defer put()

	songs, err := queryAll(conn, songFromRow, songSelect+`
		WHERE s.genre = ? ORDER BY s.title COLLATE NOCASE LIMIT ? OFFSET ?`, genre, count, offset)
	if err != nil {
		return nil, err
	}

	username := usernameFromRequest(r)
	annotateSongs(conn, username, songs)

	resp := ok()
	resp.SongsByGenre = &SongsByGenre{Songs: songs}
	return resp, nil
}
