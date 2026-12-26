package api

import (
	"net/http"
	"slices"
	"strings"
	"unicode"

	"zombiezen.com/go/sqlite"
	"zombiezen.com/go/sqlite/sqlitex"

	"github.com/BenRachmiel/preamp/internal/db"
)

func (s *Server) handleGetArtists(r *http.Request) (*SubsonicResponse, error) {
	conn, put, err := s.db.ReadConn()
	if err != nil {
		return nil, err
	}
	defer put()

	// The albumless are left out
	all, err := queryAll(conn, artistFromRow, artistSelect+`GROUP BY a.id HAVING COUNT(al.id) > 0 ORDER BY a.name COLLATE NOCASE`)
	if err != nil {
		return nil, err
	}

	annotateArtists(conn, usernameFromRequest(r), all)

	indexMap := make(map[string][]ArtistID3)
	for _, artist := range all {
		letter := indexLetter(artist.Name)
		indexMap[letter] = append(indexMap[letter], artist)
	}
	indices := []IndexID3{}
	for letter, artists := range indexMap {
		indices = append(indices, IndexID3{Name: letter, Artists: artists})
	}
	sortIndices(indices)

	// Move "#" to end if present.
	if len(indices) > 0 && indices[0].Name == "#" {
		indices = append(indices[1:], indices[0])
	}

	resp := ok()
	resp.Artists = &ArtistsID3{Index: indices}
	return resp, nil
}

func (s *Server) handleGetArtist(r *http.Request) (*SubsonicResponse, error) {
	id, err := requireParam(r, "id")
	if err != nil {
		return nil, err
	}

	conn, put, err := s.db.ReadConn()
	if err != nil {
		return nil, err
	}
	defer put()

	var artist ArtistWithAlbumsID3
	found := false

	err = sqlitex.ExecuteTransient(conn, `SELECT id, name, 0, cover_art FROM artist WHERE id = ?`, &sqlitex.ExecOptions{
		Args: []any{id},
		ResultFunc: func(stmt *sqlite.Stmt) error {
			a := artistFromRow(stmt)
			artist.ID, artist.Name, artist.CoverArt = a.ID, a.Name, a.CoverArt
			found = true
			return nil
		},
	})
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, &apiError{70, "artist not found"}
	}

	artist.Albums, err = queryAll(conn, albumFromRow, albumSelect+`WHERE al.artist_id = ? ORDER BY al.year, al.name`, id)
	if err != nil {
		return nil, err
	}

	artist.AlbumCount = len(artist.Albums)

	username := usernameFromRequest(r)
	annotateAlbums(conn, username, artist.Albums)
	self := []ArtistID3{{ID: artist.ID}}
	annotateArtists(conn, username, self)
	artist.Annotations = self[0].Annotations

	resp := ok()
	resp.Artist = &artist
	return resp, nil
}

func (s *Server) handleGetAlbum(r *http.Request) (*SubsonicResponse, error) {
	id, err := requireParam(r, "id")
	if err != nil {
		return nil, err
	}

	conn, put, err := s.db.ReadConn()
	if err != nil {
		return nil, err
	}
	defer put()

	var album AlbumWithSongsID3
	found := false

	err = sqlitex.ExecuteTransient(conn, albumSelect+`WHERE al.id = ?`, &sqlitex.ExecOptions{
		Args: []any{id},
		ResultFunc: func(stmt *sqlite.Stmt) error {
			al := albumFromRow(stmt)
			album.ID = al.ID
			album.Name = al.Name
			album.Artist = al.Artist
			album.ArtistID = al.ArtistID
			album.Year = al.Year
			album.Genre = al.Genre
			album.CoverArt = al.CoverArt
			album.SongCount = al.SongCount
			album.Duration = al.Duration
			album.Created = al.Created
			found = true
			return nil
		},
	})
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, &apiError{70, "album not found"}
	}

	album.Songs, err = queryAll(conn, songFromRow, songSelect+`
		WHERE s.album_id = ? ORDER BY MAX(COALESCE(s.disc, 0), 1), s.track, s.path`, id)
	if err != nil {
		return nil, err
	}

	username := usernameFromRequest(r)
	annotateSongs(conn, username, album.Songs)
	self := []AlbumID3{{ID: album.ID}}
	annotateAlbums(conn, username, self)
	album.Annotations = self[0].Annotations

	resp := ok()
	resp.Album = &album
	return resp, nil
}

func (s *Server) handleGetSong(r *http.Request) (*SubsonicResponse, error) {
	id, err := requireParam(r, "id")
	if err != nil {
		return nil, err
	}

	conn, put, err := s.db.ReadConn()
	if err != nil {
		return nil, err
	}
	defer put()

	songs, err := queryAll(conn, songFromRow, songSelect+`WHERE s.id = ?`, id)
	if err != nil {
		return nil, err
	}
	if len(songs) == 0 {
		return nil, &apiError{70, "song not found"}
	}
	annotateSongs(conn, usernameFromRequest(r), songs)

	resp := ok()
	resp.Song = &songs[0]
	return resp, nil
}

func (s *Server) handleGetGenres(r *http.Request) (*SubsonicResponse, error) {
	conn, put, err := s.db.ReadConn()
	if err != nil {
		return nil, err
	}
	defer put()

	genres, err := queryAll(conn, func(stmt *sqlite.Stmt) Genre {
		return Genre{Name: stmt.ColumnText(0), SongCount: stmt.ColumnInt(1), AlbumCount: stmt.ColumnInt(2)}
	}, `SELECT genre, COUNT(*), COUNT(DISTINCT album_id) FROM song WHERE genre != '' GROUP BY genre ORDER BY genre`)
	if err != nil {
		return nil, err
	}

	resp := ok()
	resp.Genres = &Genres{Genres: genres}
	return resp, nil
}

// artistFromRow maps a row of an artistSelect query.
func artistFromRow(stmt *sqlite.Stmt) ArtistID3 {
	a := ArtistID3{
		ID:         stmt.ColumnText(0),
		Name:       stmt.ColumnText(1),
		AlbumCount: stmt.ColumnInt(2),
	}
	if stmt.ColumnText(3) != "" {
		a.CoverArt = artistArtPrefix + a.ID
	}
	return a
}

// albumFromRow maps a row of an albumSelect query.
func albumFromRow(stmt *sqlite.Stmt) AlbumID3 {
	a := AlbumID3{
		ID:        stmt.ColumnText(0),
		Name:      stmt.ColumnText(1),
		Artist:    stmt.ColumnText(2),
		ArtistID:  stmt.ColumnText(3),
		Year:      stmt.ColumnInt(4),
		Genre:     stmt.ColumnText(5),
		SongCount: stmt.ColumnInt(7),
		Duration:  stmt.ColumnInt(8),
		Created:   db.WithZone(stmt.ColumnText(9)),
	}
	if stmt.ColumnText(6) != "" {
		a.CoverArt = "al-" + a.ID
	}
	return a
}

// songFromRow maps a row of a songSelect query.
func songFromRow(stmt *sqlite.Stmt) SongID3 {
	s := SongID3{
		ID:          stmt.ColumnText(0),
		Title:       stmt.ColumnText(1),
		Track:       stmt.ColumnInt(2),
		Disc:        stmt.ColumnInt(3),
		Year:        stmt.ColumnInt(4),
		Genre:       stmt.ColumnText(5),
		Duration:    stmt.ColumnInt(6),
		Size:        stmt.ColumnInt64(7),
		Suffix:      stmt.ColumnText(8),
		BitRate:     stmt.ColumnInt(9),
		ContentType: stmt.ColumnText(10),
		Path:        stmt.ColumnText(11),
		Artist:      stmt.ColumnText(12),
		ArtistID:    stmt.ColumnText(13),
		Album:       stmt.ColumnText(14),
		AlbumID:     stmt.ColumnText(15),
		Type:        "music",
		ReplayGain: &ReplayGain{
			TrackGain: columnFloat(stmt, 17),
			TrackPeak: columnFloat(stmt, 18),
			AlbumGain: columnFloat(stmt, 19),
			AlbumPeak: columnFloat(stmt, 20),
		},
	}
	if stmt.ColumnText(16) != "" {
		s.CoverArt = "al-" + s.AlbumID
	}
	return s
}

// columnFloat returns nil for a NULL column.
func columnFloat(stmt *sqlite.Stmt, col int) *float64 {
	if stmt.ColumnType(col) == sqlite.TypeNull {
		return nil
	}
	v := stmt.ColumnFloat(col)
	return &v
}

func indexLetter(name string) string {
	if name == "" {
		return "#"
	}
	r := unicode.ToUpper([]rune(name)[0])
	if unicode.IsLetter(r) {
		return string(r)
	}
	return "#"
}

func sortIndices(indices []IndexID3) {
	slices.SortFunc(indices, func(a, b IndexID3) int {
		return strings.Compare(a.Name, b.Name)
	})
}
