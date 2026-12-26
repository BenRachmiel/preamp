package api

import (
	"net/http"

	"github.com/BenRachmiel/preamp/internal/db"
	"zombiezen.com/go/sqlite"
	"zombiezen.com/go/sqlite/sqlitex"
)

const (
	itemTypeSong   = "song"
	itemTypeAlbum  = "album"
	itemTypeArtist = "artist"
)

// starItems maps param names to their item_type for star/unstar operations.
var starParams = []struct {
	param    string
	itemType string
}{
	{"id", itemTypeSong},
	{"albumId", itemTypeAlbum},
	{"artistId", itemTypeArtist},
}

func (s *Server) handleStar(r *http.Request) (*SubsonicResponse, error) {
	return s.changeStars(r, func(conn *sqlite.Conn, username, id, itemType string) error {
		return sqlitex.ExecuteTransient(conn,
			`INSERT OR IGNORE INTO star (id, user_id, item_id, item_type) VALUES (?, ?, ?, ?)`,
			&sqlitex.ExecOptions{Args: []any{db.NewID(), username, id, itemType}})
	})
}

func (s *Server) handleUnstar(r *http.Request) (*SubsonicResponse, error) {
	return s.changeStars(r, func(conn *sqlite.Conn, username, id, itemType string) error {
		return sqlitex.ExecuteTransient(conn,
			`DELETE FROM star WHERE user_id = ? AND item_id = ? AND item_type = ?`,
			&sqlitex.ExecOptions{Args: []any{username, id, itemType}})
	})
}

// changeStars applies change to every item in the request, in one transaction.
func (s *Server) changeStars(r *http.Request, change func(conn *sqlite.Conn, username, id, itemType string) error) (_ *SubsonicResponse, err error) {
	username, err := requireUsername(r)
	if err != nil {
		return nil, err
	}

	if err := r.ParseForm(); err != nil {
		return nil, &apiError{0, "invalid request"}
	}
	if len(r.Form["id"])+len(r.Form["albumId"])+len(r.Form["artistId"]) == 0 {
		return nil, &apiError{10, "missing parameter: id, albumId, or artistId"}
	}

	conn, put, err := s.db.WriteConn()
	if err != nil {
		return nil, err
	}
	defer put()

	endFn, err := sqlitex.ImmediateTransaction(conn)
	if err != nil {
		return nil, err
	}
	defer endFn(&err)

	for _, sp := range starParams {
		for _, id := range r.Form[sp.param] {
			if err := change(conn, username, id, sp.itemType); err != nil {
				return nil, err
			}
		}
	}
	return ok(), nil
}
