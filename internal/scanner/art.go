package scanner

import (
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
func (s *Scanner) resolveAlbumArt(conn *sqlite.Conn, folderArt map[string]string, reread map[string]bool) error {
	type albumInfo struct {
		id       string
		coverArt string // existing cover_art value (may be empty)
		song     string // path of a sample song
	}
	var albums []albumInfo

	err := sqlitex.ExecuteTransient(conn, `
		SELECT a.id, COALESCE(a.cover_art, ''), MIN(s.path) FROM album a
		JOIN song s ON s.album_id = a.id
		GROUP BY a.id
	`, &sqlitex.ExecOptions{
		ResultFunc: func(stmt *sqlite.Stmt) error {
			albums = append(albums, albumInfo{
				id:       stmt.ColumnText(0),
				coverArt: stmt.ColumnText(1),
				song:     stmt.ColumnText(2),
			})
			return nil
		},
	})
	if err != nil {
		return err
	}

	changed := 0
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
		if art == album.coverArt {
			continue
		}
		if err := setCoverArt(conn, "album", album.id, art); err != nil {
			return err
		}
		changed++
	}

	if changed > 0 {
		s.log.Info("album art resolved", "changed", changed)
	}
	return nil
}

func setCoverArt(conn *sqlite.Conn, table, id, path string) error {
	return sqlitex.ExecuteTransient(conn, `UPDATE `+table+` SET cover_art = NULLIF(?, '') WHERE id = ?`,
		&sqlitex.ExecOptions{Args: []any{path, id}})
}
