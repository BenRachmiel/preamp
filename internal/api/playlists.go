package api

import (
	"fmt"
	"net/http"
	"strconv"

	"github.com/BenRachmiel/preamp/internal/db"
	"zombiezen.com/go/sqlite"
	"zombiezen.com/go/sqlite/sqlitex"
)

func (s *Server) handleGetPlaylists(r *http.Request) (*SubsonicResponse, error) {
	p, err := requireUser(r)
	if err != nil {
		return nil, err
	}

	conn, put, err := s.db.ReadConn()
	if err != nil {
		return nil, err
	}
	defer put()

	playlists := []PlaylistEntry{}
	err = sqlitex.ExecuteTransient(conn, `
		SELECT p.id, p.name, p.comment, u.name, p.public, p.created_at, p.updated_at,
		       COALESCE(SUM(s.duration), 0), COUNT(s.id)
		FROM playlist p
		JOIN user u ON u.id = p.user_id
		LEFT JOIN playlist_song ps ON ps.playlist_id = p.id
		LEFT JOIN song s ON s.id = ps.song_id
		WHERE p.user_id = ? OR p.public
		GROUP BY p.id
		ORDER BY p.name COLLATE NOCASE
	`, &sqlitex.ExecOptions{
		Args: []any{p.ID},
		ResultFunc: func(stmt *sqlite.Stmt) error {
			playlists = append(playlists, PlaylistEntry{
				ID:        stmt.ColumnText(0),
				Name:      stmt.ColumnText(1),
				Comment:   stmt.ColumnText(2),
				Owner:     stmt.ColumnText(3),
				Public:    stmt.ColumnInt(4) != 0,
				Created:   db.WithZone(stmt.ColumnText(5)),
				Changed:   db.WithZone(stmt.ColumnText(6)),
				Duration:  stmt.ColumnInt(7),
				SongCount: stmt.ColumnInt(8),
			})
			return nil
		},
	})
	if err != nil {
		return nil, err
	}

	resp := ok()
	resp.Playlists = &Playlists{Playlists: playlists}
	return resp, nil
}

func (s *Server) handleGetPlaylist(r *http.Request) (*SubsonicResponse, error) {
	p, err := requireUser(r)
	if err != nil {
		return nil, err
	}

	id, err := requireParam(r, "id")
	if err != nil {
		return nil, err
	}

	conn, put, err := s.db.ReadConn()
	if err != nil {
		return nil, err
	}
	defer put()

	pl, err := loadPlaylist(conn, id, p.ID)
	if err != nil {
		return nil, err
	}

	resp := ok()
	resp.Playlist = pl
	return resp, nil
}

// loadPlaylist returns a playlist with its songs, which carry the user's stars and ratings.
// Another user's playlist is not found unless it is public.
func loadPlaylist(conn *sqlite.Conn, id string, userID int64) (*PlaylistWithSongs, error) {
	var pl PlaylistWithSongs
	found := false
	err := sqlitex.ExecuteTransient(conn, `
		SELECT p.id, p.name, p.comment, u.name, p.public, p.created_at, p.updated_at
		FROM playlist p JOIN user u ON u.id = p.user_id WHERE p.id = ? AND (p.user_id = ? OR p.public)
	`, &sqlitex.ExecOptions{
		Args: []any{id, userID},
		ResultFunc: func(stmt *sqlite.Stmt) error {
			pl.ID = stmt.ColumnText(0)
			pl.Name = stmt.ColumnText(1)
			pl.Comment = stmt.ColumnText(2)
			pl.Owner = stmt.ColumnText(3)
			pl.Public = stmt.ColumnInt(4) != 0
			pl.Created = db.WithZone(stmt.ColumnText(5))
			pl.Changed = db.WithZone(stmt.ColumnText(6))
			found = true
			return nil
		},
	})
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, &apiError{70, "playlist not found"}
	}

	pl.Songs, err = queryAll(conn, songFromRow, songSelect+`
		JOIN playlist_song ps ON ps.song_id = s.id
		WHERE ps.playlist_id = ? ORDER BY ps.position`, id)
	if err != nil {
		return nil, err
	}
	pl.SongCount = len(pl.Songs)
	for _, song := range pl.Songs {
		pl.Duration += song.Duration
	}
	annotateSongs(conn, userID, pl.Songs)
	return &pl, nil
}

func (s *Server) handleCreatePlaylist(r *http.Request) (*SubsonicResponse, error) {
	p, err := requireWriter(r)
	if err != nil {
		return nil, err
	}

	if err := r.ParseForm(); err != nil {
		return nil, &apiError{0, "invalid request"}
	}

	playlistID := r.FormValue("playlistId")
	name := r.FormValue("name")
	songIDs := r.Form["songId"]

	const maxPlaylistSongs = 10_000
	if len(songIDs) > maxPlaylistSongs {
		return nil, &apiError{0, fmt.Sprintf("too many songs: %d (max %d)", len(songIDs), maxPlaylistSongs)}
	}

	// Subsonic spec: playlistId = update existing, otherwise name is required.
	if playlistID == "" && name == "" {
		return nil, &apiError{10, "missing parameter: name or playlistId"}
	}

	conn, put, err := s.db.WriteConn()
	if err != nil {
		return nil, err
	}
	defer put()

	if playlistID != "" {
		if err := requireOwnPlaylist(conn, playlistID, p.ID); err != nil {
			return nil, err
		}
	}

	playlistID, err = savePlaylist(conn, p.ID, playlistID, name, songIDs)
	if err != nil {
		return nil, err
	}

	pl, err := loadPlaylist(conn, playlistID, p.ID)
	if err != nil {
		// Playlist was already committed — read-back is best-effort.
		return ok(), nil
	}

	resp := ok()
	resp.Playlist = pl
	return resp, nil
}

// savePlaylist replaces a playlist's songs, and its name if one is given. Without an
// ID it creates the playlist. It returns the ID.
func savePlaylist(conn *sqlite.Conn, userID int64, playlistID, name string, songIDs []string) (_ string, err error) {
	endFn, err := sqlitex.ImmediateTransaction(conn)
	if err != nil {
		return "", err
	}
	defer endFn(&err)

	if playlistID != "" {
		if name != "" {
			err = sqlitex.ExecuteTransient(conn,
				`UPDATE playlist SET name = ?, updated_at = strftime('%Y-%m-%dT%H:%M:%S', 'now') WHERE id = ? AND user_id = ?`,
				&sqlitex.ExecOptions{Args: []any{name, playlistID, userID}})
			if err != nil {
				return "", err
			}
		}
	} else {
		playlistID = db.NewID()
		err = sqlitex.ExecuteTransient(conn,
			`INSERT INTO playlist (id, user_id, name) VALUES (?, ?, ?)`,
			&sqlitex.ExecOptions{Args: []any{playlistID, userID, name}})
		if err != nil {
			return "", err
		}
	}

	// The new list is of what could be seen, so entries of missing songs stay.
	entries, err := playlistEntries(conn, playlistID)
	if err != nil {
		return "", err
	}
	for _, e := range entries {
		if e.missing {
			songIDs = append(songIDs, e.songID)
		}
	}
	return playlistID, setPlaylistSongs(conn, playlistID, songIDs)
}

// setPlaylistSongs replaces a playlist's songs and marks it as changed.
func setPlaylistSongs(conn *sqlite.Conn, playlistID string, songIDs []string) error {
	err := sqlitex.ExecuteTransient(conn,
		`UPDATE playlist SET updated_at = strftime('%Y-%m-%dT%H:%M:%S', 'now') WHERE id = ?`,
		&sqlitex.ExecOptions{Args: []any{playlistID}})
	if err != nil {
		return err
	}
	err = sqlitex.ExecuteTransient(conn,
		`DELETE FROM playlist_song WHERE playlist_id = ?`,
		&sqlitex.ExecOptions{Args: []any{playlistID}})
	if err != nil {
		return err
	}
	for i, songID := range songIDs {
		err = sqlitex.ExecuteTransient(conn,
			`INSERT INTO playlist_song (playlist_id, song_id, position) SELECT ?1, ?2, ?3
			 WHERE EXISTS (SELECT 1 FROM song WHERE id = ?2) OR EXISTS (SELECT 1 FROM missing_song WHERE id = ?2)`,
			&sqlitex.ExecOptions{Args: []any{playlistID, songID, i}})
		if err != nil {
			return err
		}
		if conn.Changes() == 0 {
			return &apiError{70, "song not found"}
		}
	}
	return nil
}

func (s *Server) handleUpdatePlaylist(r *http.Request) (_ *SubsonicResponse, err error) {
	p, err := requireWriter(r)
	if err != nil {
		return nil, err
	}

	if err := r.ParseForm(); err != nil {
		return nil, &apiError{0, "invalid request"}
	}

	playlistID, err := requireParam(r, "playlistId")
	if err != nil {
		return nil, err
	}

	conn, put, err := s.db.WriteConn()
	if err != nil {
		return nil, err
	}
	defer put()

	if err := requireOwnPlaylist(conn, playlistID, p.ID); err != nil {
		return nil, err
	}

	endFn, err := sqlitex.ImmediateTransaction(conn)
	if err != nil {
		return nil, err
	}
	defer endFn(&err)

	// Update metadata fields if provided.
	if name := r.FormValue("name"); name != "" {
		err = sqlitex.ExecuteTransient(conn,
			`UPDATE playlist SET name = ?, updated_at = strftime('%Y-%m-%dT%H:%M:%S', 'now') WHERE id = ? AND user_id = ?`,
			&sqlitex.ExecOptions{Args: []any{name, playlistID, p.ID}})
		if err != nil {
			return nil, err
		}
	}
	if comment, ok := r.Form["comment"]; ok {
		err = sqlitex.ExecuteTransient(conn,
			`UPDATE playlist SET comment = ?, updated_at = strftime('%Y-%m-%dT%H:%M:%S', 'now') WHERE id = ? AND user_id = ?`,
			&sqlitex.ExecOptions{Args: []any{comment[0], playlistID, p.ID}})
		if err != nil {
			return nil, err
		}
	}
	if pub, ok := r.Form["public"]; ok {
		pubVal := 0
		if pub[0] == "true" {
			pubVal = 1
		}
		err = sqlitex.ExecuteTransient(conn,
			`UPDATE playlist SET public = ?, updated_at = strftime('%Y-%m-%dT%H:%M:%S', 'now') WHERE id = ? AND user_id = ?`,
			&sqlitex.ExecOptions{Args: []any{pubVal, playlistID, p.ID}})
		if err != nil {
			return nil, err
		}
	}

	remove, add := r.Form["songIndexToRemove"], r.Form["songIdToAdd"]
	if len(remove)+len(add) > 0 {
		entries, err := playlistEntries(conn, playlistID)
		if err != nil {
			return nil, err
		}
		// An index counts the songs as listed, which leaves out missing ones.
		drop := make(map[int]bool, len(remove))
		for _, index := range remove {
			if i, err := strconv.Atoi(index); err == nil {
				drop[i] = true
			}
		}
		kept := []string{}
		listed := 0
		for _, e := range entries {
			if e.missing || !drop[listed] {
				kept = append(kept, e.songID)
			}
			if !e.missing {
				listed++
			}
		}
		if err := setPlaylistSongs(conn, playlistID, append(kept, add...)); err != nil {
			return nil, err
		}
	}

	return ok(), nil
}

func (s *Server) handleDeletePlaylist(r *http.Request) (_ *SubsonicResponse, err error) {
	p, err := requireWriter(r)
	if err != nil {
		return nil, err
	}

	id, err := requireParam(r, "id")
	if err != nil {
		return nil, err
	}

	conn, put, err := s.db.WriteConn()
	if err != nil {
		return nil, err
	}
	defer put()

	if err := requireOwnPlaylist(conn, id, p.ID); err != nil {
		return nil, err
	}

	endFn, err := sqlitex.ImmediateTransaction(conn)
	if err != nil {
		return nil, err
	}
	defer endFn(&err)

	// Delete songs first (no CASCADE without PRAGMA foreign_keys).
	err = sqlitex.ExecuteTransient(conn,
		`DELETE FROM playlist_song WHERE playlist_id = ?`,
		&sqlitex.ExecOptions{Args: []any{id}})
	if err != nil {
		return nil, err
	}

	err = sqlitex.ExecuteTransient(conn,
		`DELETE FROM playlist WHERE id = ? AND user_id = ?`,
		&sqlitex.ExecOptions{Args: []any{id, p.ID}})
	if err != nil {
		return nil, err
	}

	return ok(), nil
}

// requireOwnPlaylist fails unless the playlist exists and belongs to the user.
func requireOwnPlaylist(conn *sqlite.Conn, playlistID string, userID int64) error {
	found := false
	err := sqlitex.ExecuteTransient(conn, `SELECT 1 FROM playlist WHERE id = ? AND user_id = ?`, &sqlitex.ExecOptions{
		Args:       []any{playlistID, userID},
		ResultFunc: func(*sqlite.Stmt) error { found = true; return nil },
	})
	if err != nil {
		return err
	}
	if !found {
		return &apiError{70, "playlist not found"}
	}
	return nil
}

type playlistEntry struct {
	songID  string
	missing bool // its file is gone, so it is not listed
}

// playlistEntries returns the entries of a playlist in order.
func playlistEntries(conn *sqlite.Conn, playlistID string) ([]playlistEntry, error) {
	return queryAll(conn, func(stmt *sqlite.Stmt) playlistEntry {
		return playlistEntry{stmt.ColumnText(0), stmt.ColumnInt(1) == 1}
	}, `SELECT ps.song_id, s.id IS NULL FROM playlist_song ps LEFT JOIN song s ON s.id = ps.song_id
		WHERE ps.playlist_id = ? ORDER BY ps.position`, playlistID)
}
