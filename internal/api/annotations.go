package api

import (
	"encoding/json"
	"log/slog"

	"zombiezen.com/go/sqlite"
	"zombiezen.com/go/sqlite/sqlitex"

	"github.com/BenRachmiel/preamp/internal/db"
)

func annotateSongs(conn *sqlite.Conn, userID int64, songs []SongID3) {
	annotate(conn, userID, itemTypeSong, songs, func(s *SongID3) (string, *Annotations) { return s.ID, &s.Annotations })
}

func annotateAlbums(conn *sqlite.Conn, userID int64, albums []AlbumID3) {
	annotate(conn, userID, itemTypeAlbum, albums, func(a *AlbumID3) (string, *Annotations) { return a.ID, &a.Annotations })
}

func annotateArtists(conn *sqlite.Conn, userID int64, artists []ArtistID3) {
	annotate(conn, userID, itemTypeArtist, artists, func(a *ArtistID3) (string, *Annotations) { return a.ID, &a.Annotations })
}

// annotate stamps the user's stars and ratings onto items. Failing to is not
// worth failing the request for: the items are served without them.
func annotate[T any](conn *sqlite.Conn, userID int64, itemType string, items []T, fields func(*T) (id string, a *Annotations)) {
	if userID == 0 || len(items) == 0 {
		return
	}
	ids := make([]string, len(items))
	for i := range items {
		ids[i], _ = fields(&items[i])
	}
	idList, err := json.Marshal(ids)
	if err != nil {
		slog.Warn("encoding ids to annotate", "err", err)
		return
	}

	found := make(map[string]Annotations)
	// The ids go in as one JSON value, since bound parameters are limited in number.
	if err := sqlitex.ExecuteTransient(conn, `
		SELECT ids.value, COALESCE(st.created_at, ''), COALESCE(r.rating, 0)
		FROM json_each(?1) ids
		LEFT JOIN star st ON st.user_id = ?2 AND st.item_id = ids.value AND st.item_type = ?3
		LEFT JOIN rating r ON r.user_id = ?2 AND r.item_id = ids.value
		WHERE st.id IS NOT NULL OR r.rating IS NOT NULL`,
		&sqlitex.ExecOptions{
			Args: []any{string(idList), userID, itemType},
			ResultFunc: func(stmt *sqlite.Stmt) error {
				found[stmt.ColumnText(0)] = Annotations{Starred: db.WithZone(stmt.ColumnText(1)), UserRating: stmt.ColumnInt(2)}
				return nil
			},
		}); err != nil {
		slog.Warn("loading stars and ratings", "err", err)
		return
	}
	for i := range items {
		id, a := fields(&items[i])
		*a = found[id]
	}
}
