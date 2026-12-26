package api

import (
	"net/http"

	"zombiezen.com/go/sqlite/sqlitex"
)

func (s *Server) handleSetRating(r *http.Request) (*SubsonicResponse, error) {
	username, err := requireUsername(r)
	if err != nil {
		return nil, err
	}

	id, err := requireParam(r, "id")
	if err != nil {
		return nil, err
	}

	rating := intParam(r, "rating", -1)
	if rating < 0 || rating > 5 {
		return nil, &apiError{10, "rating must be between 0 and 5"}
	}

	conn, put, err := s.db.WriteConn()
	if err != nil {
		return nil, err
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
		return nil, err
	}

	return ok(), nil
}
