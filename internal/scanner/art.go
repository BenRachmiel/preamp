package scanner

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/dhowden/tag"
	"zombiezen.com/go/sqlite"
	"zombiezen.com/go/sqlite/sqlitex"
)

// A cover_art column holds the path of an image, or of an audio file with the
// image embedded.

// folderArtNames lists common cover art filenames to look for in album directories.
var folderArtNames = []string{
	"cover.jpg", "cover.png",
	"folder.jpg", "folder.png",
	"front.jpg", "front.png",
}

// IsAudio reports whether a path is that of an audio file, going by its extension.
func IsAudio(path string) bool {
	_, ok := supportedExts[strings.ToLower(filepath.Ext(path))]
	return ok
}

// EmbeddedArt returns the picture embedded in an audio file, or nil if it has none.
func EmbeddedArt(r io.ReadSeeker) (picture []byte, err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("panic reading tags: %v", p)
		}
	}()
	meta, err := tag.ReadFrom(r)
	if errors.Is(err, tag.ErrNoTagsFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	pic := meta.Picture()
	if pic == nil || !strings.HasPrefix(http.DetectContentType(pic.Data), "image/") {
		return nil, nil
	}
	return pic.Data, nil
}

// hasEmbeddedArt is EmbeddedArt for a path. A file that cannot be read has none.
func (s *Scanner) hasEmbeddedArt(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		s.log.Debug("looking for embedded art", "path", path, "err", err)
		return false
	}
	defer f.Close()
	picture, err := EmbeddedArt(f)
	if err != nil {
		s.log.Debug("looking for embedded art", "path", path, "err", err)
	}
	return picture != nil
}

// resolveAlbumArt points each album at its folder art, or failing that at a track
// with art embedded. reread holds the tracks whose tags may have changed.
func (s *Scanner) resolveAlbumArt(folderArt map[string]string, reread map[string]bool) error {
	albums, err := s.albumArt()
	if err != nil {
		return err
	}

	// Looking at the files comes first, without the write connection.
	changed := make(map[string]string) // album id → art
	for _, album := range albums {
		art := folderArt[filepath.Dir(album.song)]
		if art == "" && album.coverArt != "" && !reread[album.coverArt] {
			// Keep what is there, unless it is gone.
			if _, err := os.Stat(album.coverArt); err == nil {
				art = album.coverArt
			}
		}
		if art == "" && s.hasEmbeddedArt(album.song) {
			art = album.song
		}
		if art != album.coverArt {
			changed[album.id] = art
		}
	}
	if len(changed) == 0 {
		return nil
	}

	conn, put, err := s.db.WriteConn()
	if err != nil {
		return err
	}
	defer put()
	for id, art := range changed {
		if err := setCoverArt(conn, "album", id, art); err != nil {
			return err
		}
	}
	s.log.Info("album art resolved", "changed", len(changed))
	return nil
}

type albumArt struct {
	id       string
	coverArt string // existing cover_art value (may be empty)
	song     string // path of a sample song
}

func (s *Scanner) albumArt() (albums []albumArt, err error) {
	conn, put, err := s.db.ReadConn()
	if err != nil {
		return nil, err
	}
	defer put()

	err = sqlitex.ExecuteTransient(conn, `
		SELECT a.id, COALESCE(a.cover_art, ''), MIN(s.path) FROM album a
		JOIN song s ON s.album_id = a.id
		GROUP BY a.id
	`, &sqlitex.ExecOptions{
		ResultFunc: func(stmt *sqlite.Stmt) error {
			albums = append(albums, albumArt{stmt.ColumnText(0), stmt.ColumnText(1), stmt.ColumnText(2)})
			return nil
		},
	})
	return albums, err
}

// artistArtNames lists the names of an artist's picture, in any directory between
// the library root and their songs.
var artistArtNames = []string{"artist.jpg", "artist.png"}

// resolveArtistArt gives each artist their picture, or failing that the cover of
// their latest album that has one.
func (s *Scanner) resolveArtistArt(conn *sqlite.Conn, artistArt map[string]string) error {
	type artistInfo struct {
		id, coverArt        string
		picture, albumCover string
	}
	var artists []*artistInfo

	err := sqlitex.ExecuteTransient(conn, `
		SELECT ar.id, COALESCE(ar.cover_art, ''), COALESCE(al.cover_art, ''), COALESCE(MIN(s.path), '')
		FROM artist ar
		LEFT JOIN album al ON al.artist_id = ar.id
		LEFT JOIN song s ON s.album_id = al.id
		GROUP BY ar.id, al.id
		ORDER BY ar.id, al.year DESC, al.name
	`, &sqlitex.ExecOptions{
		ResultFunc: func(stmt *sqlite.Stmt) error {
			id := stmt.ColumnText(0)
			if len(artists) == 0 || artists[len(artists)-1].id != id {
				artists = append(artists, &artistInfo{id: id, coverArt: stmt.ColumnText(1)})
			}
			artist := artists[len(artists)-1]
			artist.albumCover = cmp.Or(artist.albumCover, stmt.ColumnText(2))
			artist.picture = cmp.Or(artist.picture, s.artAbove(artistArt, stmt.ColumnText(3)))
			return nil
		},
	})
	if err != nil {
		return err
	}
	for _, artist := range artists {
		art := cmp.Or(artist.picture, artist.albumCover)
		if art == artist.coverArt {
			continue
		}
		if err := setCoverArt(conn, "artist", artist.id, art); err != nil {
			return err
		}
	}
	return nil
}

// artAbove returns the art of the nearest directory holding path that has any,
// short of the library root.
func (s *Scanner) artAbove(art map[string]string, path string) string {
	for dir := filepath.Dir(path); len(dir) > len(s.musicDir); dir = filepath.Dir(dir) {
		if found := art[dir]; found != "" {
			return found
		}
	}
	return ""
}

func setCoverArt(conn *sqlite.Conn, table, id, path string) error {
	return sqlitex.ExecuteTransient(conn, `UPDATE `+table+` SET cover_art = NULLIF(?, '') WHERE id = ?`,
		&sqlitex.ExecOptions{Args: []any{path, id}})
}
