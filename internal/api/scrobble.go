package api

import (
	"net/http"
	"strconv"
	"time"

	"github.com/BenRachmiel/preamp/internal/db"
	"zombiezen.com/go/sqlite/sqlitex"
)

func (s *Server) handleScrobble(r *http.Request) (_ *SubsonicResponse, err error) {
	p, err := requireUser(r)
	if err != nil {
		return nil, err
	}

	if err := r.ParseForm(); err != nil {
		return nil, &apiError{0, "invalid request"}
	}

	ids := r.Form["id"]
	if len(ids) == 0 {
		return nil, &apiError{10, "missing parameter: id"}
	}

	// submission=false is a now-playing notification, not a play. The spec
	// defaults submission to true.
	if r.Form.Get("submission") == "false" || p.NoHistory {
		return ok(), nil
	}

	// Parse optional time params (epoch ms, one per id).
	times := r.Form["time"]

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

	recorded := 0
	for i, songID := range ids {
		playedAt := time.Now().UTC().Format("2006-01-02T15:04:05")
		if i < len(times) {
			if ms, err := strconv.ParseInt(times[i], 10, 64); err == nil {
				playedAt = time.UnixMilli(ms).UTC().Format("2006-01-02T15:04:05")
			}
		}
		err := sqlitex.ExecuteTransient(conn,
			`INSERT OR IGNORE INTO play_history (id, song_id, user_id, played_at)
			 SELECT ?, id, ?, ? FROM song WHERE id = ?`,
			&sqlitex.ExecOptions{Args: []any{db.NewID(), p.ID, playedAt, songID}})
		if err != nil {
			return nil, err
		}
		if conn.Changes() == 0 {
			// Either sent before, which counts once, or deleted since it was
			// played. The other plays still count.
			if known, err := itemExists(conn, songID, itemTypeSong); err != nil {
				return nil, err
			} else if known {
				recorded++
				continue
			}
			s.log.Warn("play of an unknown song", "song", songID, "user", p.Name)
			continue
		}
		recorded++
	}

	if recorded == 0 {
		return nil, &apiError{70, "song not found"}
	}
	return ok(), nil
}
