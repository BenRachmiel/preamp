package db

import (
	"fmt"

	"zombiezen.com/go/sqlite/sqlitex"
)

// RenameUser moves everything filed under one username to another, merging with
// what the target already has: its star or rating wins over a duplicate. It
// returns the number of rows moved, and can be run again safely.
func (db *DB) RenameUser(from, to string) (moved int, err error) {
	if from == "" || to == "" || from == to {
		return 0, fmt.Errorf("cannot rename user %q to %q", from, to)
	}

	conn, put, err := db.WriteConn()
	if err != nil {
		return 0, err
	}
	defer put()
	defer sqlitex.Save(conn)(&err)

	for _, update := range []string{
		"UPDATE credential SET username = ?2 WHERE username = ?1",
		"UPDATE play_history SET user_id = ?2 WHERE user_id = ?1",
		"UPDATE playlist SET user_id = ?2 WHERE user_id = ?1",
		"UPDATE OR IGNORE star SET user_id = ?2 WHERE user_id = ?1",
		"UPDATE OR IGNORE rating SET user_id = ?2 WHERE user_id = ?1",
	} {
		if err := sqlitex.ExecuteTransient(conn, update, &sqlitex.ExecOptions{Args: []any{from, to}}); err != nil {
			return 0, err
		}
		moved += conn.Changes()
	}
	// What is left duplicates something the target has.
	for _, remove := range []string{
		"DELETE FROM star WHERE user_id = ?",
		"DELETE FROM rating WHERE user_id = ?",
	} {
		if err := sqlitex.ExecuteTransient(conn, remove, &sqlitex.ExecOptions{Args: []any{from}}); err != nil {
			return 0, err
		}
	}
	return moved, nil
}
