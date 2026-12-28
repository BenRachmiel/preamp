package db

import (
	"errors"
	"fmt"
	"log/slog"
	"slices"

	"zombiezen.com/go/sqlite"
	"zombiezen.com/go/sqlite/sqlitex"
)

// A user's status says whether they may do anything at all; their role, what.
const (
	StatusPending  = "pending" // signed in, waiting for an admin
	StatusActive   = "active"
	StatusDisabled = "disabled"

	RoleAdmin    = "admin"
	RoleListener = "listener"
)

// maxPendingUsers bounds what strangers can add by signing in.
const maxPendingUsers = 100

var (
	ErrNoUser         = errors.New("no such user")
	ErrTooManyPending = errors.New("too many accounts are waiting for approval")
)

// User is someone who has signed in. Subject is the sign-in provider's permanent
// id for them; Name is what they are called, which may change.
type User struct {
	ID, Subject, Name, Email, Status, Role, CreatedAt string
}

// Access is the rule for who may do what, in three tiers. Superadmins lists the
// subjects that decide who is an admin; admins approve and manage the listeners.
// With no superadmin listed, everyone is one.
type Access struct{ Superadmins []string }

// Listed reports whether configuration makes u a superadmin, which nothing can undo.
func (a Access) Listed(u User) bool { return slices.Contains(a.Superadmins, u.Subject) }

func (a Access) Superadmin(u User) bool { return len(a.Superadmins) == 0 || a.Listed(u) }

func (a Access) Active(u User) bool { return a.Listed(u) || u.Status == StatusActive }

func (a Access) Admin(u User) bool {
	return a.Active(u) && (a.Superadmin(u) || u.Role == RoleAdmin)
}

// Manages reports whether by may change u's account or revoke their credentials:
// an admin those of listeners, a superadmin those of anyone but superadmins.
// Nobody manages themselves, so no one can lock themselves out.
func (a Access) Manages(by, u User) bool {
	return by.ID != u.ID && a.Admin(by) && !a.Listed(u) && (a.Superadmin(by) || u.Role != RoleAdmin)
}

const userSelect = "SELECT id, subject, name, email, status, role, created_at FROM user "

// Users runs userSelect followed by rest, which filters and orders.
func Users(conn *sqlite.Conn, rest string, args ...any) (users []User, err error) {
	err = sqlitex.ExecuteTransient(conn, userSelect+rest, &sqlitex.ExecOptions{
		Args: args,
		ResultFunc: func(st *sqlite.Stmt) error {
			users = append(users, User{st.ColumnText(0), st.ColumnText(1), st.ColumnText(2), st.ColumnText(3),
				st.ColumnText(4), st.ColumnText(5), st.ColumnText(6)})
			return nil
		},
	})
	return users, err
}

// OneUser is the user matching rest, or ErrNoUser.
func OneUser(conn *sqlite.Conn, rest string, args ...any) (User, error) {
	users, err := Users(conn, rest, args...)
	if err != nil {
		return User{}, err
	}
	if len(users) == 0 {
		return User{}, ErrNoUser
	}
	return users[0], nil
}

// UserBy finds a user outside a transaction of the caller's own.
func (db *DB) UserBy(rest string, args ...any) (User, error) {
	conn, put, err := db.ReadConn()
	if err != nil {
		return User{}, err
	}
	defer put()
	return OneUser(conn, rest, args...)
}

// SignIn returns the user with this subject, creating one the first time and
// following changes of name and email. An empty name or email changes nothing.
// A new user is pending if access names admins and they are not one.
func (db *DB) SignIn(subject, name, email string, access Access) (User, error) {
	u, err := db.UserBy("WHERE subject = ?", subject)
	switch {
	case err == nil && (name == "" || name == u.Name || isSuffixed(u.Name, name)) && (email == "" || email == u.Email):
		return u, nil // the usual case, without the write connection
	case err != nil && !errors.Is(err, ErrNoUser):
		return User{}, err
	}

	conn, put, err := db.WriteConn()
	if err != nil {
		return User{}, err
	}
	defer put()
	return saveUser(conn, subject, name, email, access)
}

func saveUser(conn *sqlite.Conn, subject, name, email string, access Access) (u User, err error) {
	defer sqlitex.Save(conn)(&err)

	exec := func(query string, args ...any) error {
		return sqlitex.ExecuteTransient(conn, query, &sqlitex.ExecOptions{Args: args})
	}
	u, err = OneUser(conn, "WHERE subject = ?", subject)
	switch {
	case errors.Is(err, ErrNoUser):
		status := StatusActive
		if len(access.Superadmins) > 0 && !slices.Contains(access.Superadmins, subject) {
			status = StatusPending
			pending, err := Users(conn, "WHERE status = ?", StatusPending)
			if err != nil {
				return User{}, err
			}
			if len(pending) >= maxPendingUsers {
				return User{}, ErrTooManyPending
			}
		}
		if name == "" {
			name = subject
		}
		if name, err = freeName(conn, name, ""); err != nil {
			return User{}, err
		}
		id := NewID()
		if err := exec("INSERT INTO user (id, subject, name, email, status, role) VALUES (?, ?, ?, ?, ?, ?)",
			id, subject, name, email, status, RoleListener); err != nil {
			return User{}, err
		}
		// The subject is what PREAMP_SUPERADMINS takes, and this is where to find it.
		slog.Info("new user", "name", name, "subject", subject, "status", status)
		return OneUser(conn, "WHERE id = ?", id)
	case err != nil:
		return User{}, err
	}

	if name != "" && name != u.Name {
		if u.Name, err = freeName(conn, name, u.ID); err != nil {
			return User{}, err
		}
	}
	if email != "" {
		u.Email = email
	}
	return u, exec("UPDATE user SET name = ?, email = ? WHERE id = ?", u.Name, u.Email, u.ID)
}

// freeName is name, or name-2 and so on if other users hold it: a name that was
// given up and taken by someone else must not lead them to its former data.
func freeName(conn *sqlite.Conn, name, ownID string) (string, error) {
	candidate := name
	for n := 2; ; n++ {
		holder, err := OneUser(conn, "WHERE name = ?", candidate)
		if errors.Is(err, ErrNoUser) || (err == nil && holder.ID == ownID) {
			return candidate, nil
		}
		if err != nil {
			return "", err
		}
		candidate = fmt.Sprintf("%s-%d", name, n)
	}
}

// isSuffixed reports whether held is name as freeName had to alter it.
func isSuffixed(held, name string) bool {
	var n int
	_, err := fmt.Sscanf(held, name+"-%d", &n)
	return err == nil && held == fmt.Sprintf("%s-%d", name, n)
}

// userTables hold a user's id in user_id.
var userTables = []string{"credential", "play_history", "playlist", "star", "rating"}

// DeleteUser removes a user and everything that is theirs.
func (db *DB) DeleteUser(id string) (err error) {
	conn, put, err := db.WriteConn()
	if err != nil {
		return err
	}
	defer put()
	defer sqlitex.Save(conn)(&err)

	for _, query := range []string{
		"DELETE FROM playlist_song WHERE playlist_id IN (SELECT id FROM playlist WHERE user_id = ?)",
		"DELETE FROM credential WHERE user_id = ?",
		"DELETE FROM play_history WHERE user_id = ?",
		"DELETE FROM playlist WHERE user_id = ?",
		"DELETE FROM star WHERE user_id = ?",
		"DELETE FROM rating WHERE user_id = ?",
		"DELETE FROM user WHERE id = ?",
	} {
		if err := sqlitex.ExecuteTransient(conn, query, &sqlitex.ExecOptions{Args: []any{id}}); err != nil {
			return err
		}
	}
	if conn.Changes() == 0 {
		return ErrNoUser
	}
	return nil
}

// MergeUsers moves all that one subject has to another, whose stars and ratings
// win over duplicates, and removes the first. A missing source is not an error,
// so the setting that asks for this can stay a while.
func (db *DB) MergeUsers(from, to string) (moved int, err error) {
	if from == "" || to == "" || from == to {
		return 0, fmt.Errorf("cannot merge user %q into %q", from, to)
	}

	conn, put, err := db.WriteConn()
	if err != nil {
		return 0, err
	}
	defer put()
	defer sqlitex.Save(conn)(&err)

	source, err := OneUser(conn, "WHERE subject = ?", from)
	if errors.Is(err, ErrNoUser) {
		return 0, nil
	} else if err != nil {
		return 0, err
	}
	target, err := saveUser(conn, to, "", "", Access{})
	if err != nil {
		return 0, err
	}

	exec := func(query string, args ...any) error {
		return sqlitex.ExecuteTransient(conn, query, &sqlitex.ExecOptions{Args: args})
	}
	for _, table := range userTables {
		if err := exec("UPDATE OR IGNORE "+table+" SET user_id = ?2 WHERE user_id = ?1", source.ID, target.ID); err != nil {
			return 0, err
		}
		moved += conn.Changes()
	}
	// What is left duplicates something the target has.
	for _, query := range []string{
		"DELETE FROM star WHERE user_id = ?",
		"DELETE FROM rating WHERE user_id = ?",
		"DELETE FROM user WHERE id = ?",
	} {
		if err := exec(query, source.ID); err != nil {
			return 0, err
		}
	}
	return moved, nil
}

// adoptUsernames turns the usernames that data used to be filed under into users,
// taking the name for the subject until they next sign in. It finds nothing to do
// once every user_id is a user's id.
func adoptUsernames(conn *sqlite.Conn) (err error) {
	defer sqlitex.Save(conn)(&err)

	union := ""
	for i, table := range userTables {
		if i > 0 {
			union += " UNION "
		}
		union += "SELECT user_id FROM " + table
	}
	var names []string
	if err := sqlitex.ExecuteTransient(conn,
		"SELECT user_id FROM ("+union+") WHERE user_id NOT IN (SELECT id FROM user)",
		&sqlitex.ExecOptions{ResultFunc: func(st *sqlite.Stmt) error { names = append(names, st.ColumnText(0)); return nil }}); err != nil {
		return err
	}
	for _, name := range names {
		u, err := saveUser(conn, name, "", "", Access{})
		if err != nil {
			return err
		}
		for _, table := range userTables {
			if err := sqlitex.ExecuteTransient(conn, "UPDATE "+table+" SET user_id = ? WHERE user_id = ?",
				&sqlitex.ExecOptions{Args: []any{u.ID, name}}); err != nil {
				return err
			}
		}
	}
	return nil
}
