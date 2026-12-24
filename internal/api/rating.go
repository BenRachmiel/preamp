package api

import (
	"net/http"

	"zombiezen.com/go/sqlite/sqlitex"
)

func (s *Server) handleSetRating(w http.ResponseWriter, r *http.Request) {
	username, have := requireUsername(w, r)
	if !have {
		return
	}

	id := r.FormValue("id")
	if id == "" {
		writeError(w, r, 10, "missing parameter: id")
		return
	}

	rating := intParam(r, "rating", -1)
	if rating < 0 || rating > 5 {
		writeError(w, r, 10, "rating must be between 0 and 5")
		return
	}

	conn, put, err := s.db.WriteConn()
	if err != nil {
		writeError(w, r, 0, "database error")
		return
	}
	defer put()

	if rating == 0 {
		err = sqlitex.ExecuteTransient(conn,
			`DELETE FROM rating WHERE user_id = ? AND item_id = ?`,
			&sqlitex.ExecOptions{Args: []any{username, id}})
	} else {
		err = sqlitex.ExecuteTransient(conn,
			`INSERT INTO rating (user_id, item_id, rating) VALUES (?, ?, ?)
			 ON CONFLICT(user_id, item_id) DO UPDATE SET rating = excluded.rating`,
			&sqlitex.ExecOptions{Args: []any{username, id, rating}})
	}
	if err != nil {
		writeError(w, r, 0, "database error")
		return
	}

	writeOK(w, r)
}
