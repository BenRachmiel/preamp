package api

import (
	"net/http"
	"strconv"
	"time"

	"github.com/BenRachmiel/preamp/internal/db"
	"zombiezen.com/go/sqlite/sqlitex"
)

func (s *Server) handleScrobble(w http.ResponseWriter, r *http.Request) {
	username, have := requireUsername(w, r)
	if !have {
		return
	}

	if err := r.ParseForm(); err != nil {
		writeError(w, r, 0, "invalid request")
		return
	}

	ids := r.Form["id"]
	if len(ids) == 0 {
		writeError(w, r, 10, "missing parameter: id")
		return
	}

	// submission=false is a now-playing notification, not a play. The spec
	// defaults submission to true.
	if r.Form.Get("submission") == "false" {
		writeOK(w, r)
		return
	}

	// Parse optional time params (epoch ms, one per id).
	times := r.Form["time"]

	conn, put, err := s.db.WriteConn()
	if err != nil {
		writeError(w, r, 0, "database error")
		return
	}
	defer put()

	if err := sqlitex.ExecuteTransient(conn, "BEGIN", nil); err != nil {
		writeError(w, r, 0, "database error")
		return
	}

	recorded := 0
	for i, songID := range ids {
		playedAt := time.Now().UTC().Format("2006-01-02T15:04:05")
		if i < len(times) {
			if ms, err := strconv.ParseInt(times[i], 10, 64); err == nil {
				playedAt = time.UnixMilli(ms).UTC().Format("2006-01-02T15:04:05")
			}
		}
		err := sqlitex.ExecuteTransient(conn,
			`INSERT INTO play_history (id, song_id, user_id, played_at)
			 SELECT ?, id, ?, ? FROM song WHERE id = ?`,
			&sqlitex.ExecOptions{Args: []any{db.NewID(), username, playedAt, songID}})
		if err != nil {
			sqlitex.ExecuteTransient(conn, "ROLLBACK", nil)
			writeError(w, r, 0, "database error")
			return
		}
		if conn.Changes() == 0 {
			// Deleted since it was played. The other plays still count.
			s.log.Warn("play of an unknown song", "song", songID, "user", username)
			continue
		}
		recorded++
	}

	if err := sqlitex.ExecuteTransient(conn, "COMMIT", nil); err != nil {
		writeError(w, r, 0, "database error")
		return
	}

	if recorded == 0 {
		writeError(w, r, 70, "song not found")
		return
	}
	writeOK(w, r)
}
