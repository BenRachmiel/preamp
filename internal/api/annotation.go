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

// itemExists reports whether there is an item of any of the types with this id.
// The types are table names, never a client's words.
func itemExists(conn *sqlite.Conn, id string, itemTypes ...string) (found bool, err error) {
	for _, table := range itemTypes {
		err := sqlitex.ExecuteTransient(conn, "SELECT 1 FROM "+table+" WHERE id = ?", &sqlitex.ExecOptions{
			Args:       []any{id},
			ResultFunc: func(*sqlite.Stmt) error { found = true; return nil },
		})
		if err != nil || found {
			return found, err
		}
	}
	return false, nil
}

func (s *Server) handleStar(r *http.Request) (*SubsonicResponse, error) {
	return s.changeStars(r, func(conn *sqlite.Conn, userID int64, id, itemType string) error {
		if known, err := itemExists(conn, id, itemType); err != nil {
			return err
		} else if !known {
			return &apiError{70, itemType + " not found"}
		}
		return sqlitex.ExecuteTransient(conn,
			`INSERT OR IGNORE INTO star (id, user_id, item_id, item_type) VALUES (?, ?, ?, ?)`,
			&sqlitex.ExecOptions{Args: []any{db.NewID(), userID, id, itemType}})
	})
}

func (s *Server) handleUnstar(r *http.Request) (*SubsonicResponse, error) {
	return s.changeStars(r, func(conn *sqlite.Conn, userID int64, id, itemType string) error {
		return sqlitex.ExecuteTransient(conn,
			`DELETE FROM star WHERE user_id = ? AND item_id = ? AND item_type = ?`,
			&sqlitex.ExecOptions{Args: []any{userID, id, itemType}})
	})
}

// changeStars applies change to every item in the request, in one transaction.
func (s *Server) changeStars(r *http.Request, change func(conn *sqlite.Conn, userID int64, id, itemType string) error) (_ *SubsonicResponse, err error) {
	p, err := requireWriter(r)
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
			if err := change(conn, p.ID, id, sp.itemType); err != nil {
				return nil, err
			}
		}
	}
	return ok(), nil
}
