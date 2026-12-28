package api

import (
	"net/http"
	"time"

	"zombiezen.com/go/sqlite"

	"github.com/BenRachmiel/preamp/internal/db"
)

type playCount struct {
	SongID string `json:"songId"`
	Plays  int    `json:"plays"`
	Last   string `json:"last"`
}

// handlePlayCounts counts plays per song, for a client to join with the song
// list. from (inclusive) and to (exclusive) are optional RFC 3339 instants, and
// user is as for listening. Songs without plays in the range are left out.
func (s *Server) handlePlayCounts(w http.ResponseWriter, r *http.Request) error {
	user, err := whosePlays(r)
	if err != nil {
		return err
	}
	where, args := playedBy("play_history", user), []any{user}
	for _, bound := range []struct{ param, op string }{{"from", ">="}, {"to", "<"}} {
		v := r.URL.Query().Get(bound.param)
		if v == "" {
			continue
		}
		at, err := time.Parse(time.RFC3339, v)
		if err != nil {
			return &apiError{http.StatusBadRequest, bound.param + " must be an RFC 3339 time"}
		}
		where += " AND played_at " + bound.op + " ?"
		args = append(args, at.UTC().Format(playedAtLayout))
	}

	conn, put, err := s.db.ReadConn()
	if err != nil {
		return err
	}
	defer put()

	counts, err := queryAll(conn, func(st *sqlite.Stmt) playCount {
		return playCount{st.ColumnText(0), st.ColumnInt(1), db.WithZone(st.ColumnText(2))}
	}, "SELECT song_id, COUNT(*), MAX(played_at) FROM play_history WHERE "+where+" GROUP BY song_id", args...)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"counts": counts})
	return nil
}
