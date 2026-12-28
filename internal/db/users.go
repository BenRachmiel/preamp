package db

import (
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"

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
	ID                                            int64
	Subject, Name, Email, Status, Role, CreatedAt string
}

// Access is the rule for who may do what, in three tiers. Superadmins lists the
// subjects that decide who is an admin; admins approve and manage the listeners.
// With no superadmin listed, everyone is one.
type Access struct{ Superadmins []string }

// Listed reports whether configuration makes u a superadmin, which nothing can undo.
func (a Access) Listed(u User) bool { return slices.Contains(a.Superadmins, u.Subject) }

func (a Access) Superadmin(u User) bool { return len(a.Superadmins) == 0 || a.Listed(u) }

func (a Access) Active(u User) bool { return a.Listed(u) || u.Status == StatusActive }

// MaySetRole reports whether by may grant and remove the admin role.
func (a Access) MaySetRole(by User) bool { return a.Superadmin(by) }

// Effective is u as they are treated: a listed superadmin is an active admin,
// whatever is stored.
func (a Access) Effective(u User) User {
	if a.Listed(u) {
		u.Status, u.Role = StatusActive, RoleAdmin
	}
	return u
}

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
			users = append(users, User{st.ColumnInt64(0), st.ColumnText(1), st.ColumnText(2), st.ColumnText(3),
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
// following changes of email. The name is what Subsonic clients sign in with, so
// it is set once: here, or later for a user still going by their subject.
// A new user is pending if access names admins and they are not one.
func (db *DB) SignIn(subject, name, email string, access Access) (User, error) {
	u, err := db.UserBy("WHERE subject = ?", subject)
	switch {
	case err == nil && (u.Name != u.Subject || name == "" && email == "" || name == u.Name) && (email == "" || email == u.Email):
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
	// A provider with no username, such as Google, leaves the address to go by.
	if name == "" {
		name, _, _ = strings.Cut(email, "@")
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
		if name, err = freeName(conn, name, 0); err != nil {
			return User{}, err
		}
		if err := exec("INSERT INTO user (subject, name, email, status, role) VALUES (?, ?, ?, ?, ?)",
			subject, name, email, status, RoleListener); err != nil {
			return User{}, err
		}
		// The subject is what PREAMP_SUPERADMINS takes, and this is where to find it.
		slog.Info("new user", "name", name, "subject", subject, "status", status)
		return OneUser(conn, "WHERE subject = ?", subject)
	case err != nil:
		return User{}, err
	}

	if name != "" && name != u.Name && u.Name == u.Subject {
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
func freeName(conn *sqlite.Conn, name string, ownID int64) (string, error) {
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

// UpdateUser writes only what is given, so that two changes at once both hold.
func (db *DB) UpdateUser(id int64, status, role *string) (User, error) {
	conn, put, err := db.WriteConn()
	if err != nil {
		return User{}, err
	}
	defer put()

	// The driver does not bind a nil pointer as NULL.
	value := func(p *string) any {
		if p == nil {
			return nil
		}
		return *p
	}
	if err := sqlitex.ExecuteTransient(conn, "UPDATE user SET status = COALESCE(?, status), role = COALESCE(?, role) WHERE id = ?",
		&sqlitex.ExecOptions{Args: []any{value(status), value(role), id}}); err != nil {
		return User{}, err
	}
	return OneUser(conn, "WHERE id = ?", id)
}

// DeleteUser removes a user and, by cascade, everything that is theirs.
func (db *DB) DeleteUser(id int64) error {
	conn, put, err := db.WriteConn()
	if err != nil {
		return err
	}
	defer put()

	if err := sqlitex.ExecuteTransient(conn, "DELETE FROM user WHERE id = ?", &sqlitex.ExecOptions{Args: []any{id}}); err != nil {
		return err
	}
	if conn.Changes() == 0 {
		return ErrNoUser
	}
	return nil
}

// MergeUsers moves all that one subject has to another, whose stars and ratings
// win over duplicates, and removes the first. A missing source is not an error,
// so the setting that asks for this can stay a while.
func (db *DB) MergeUsers(from, to string, access Access) (moved int, err error) {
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
	target, err := OneUser(conn, "WHERE subject = ?", to)
	// A mistyped subject must not get a user made for it, and the data with them.
	if errors.Is(err, ErrNoUser) && access.Listed(User{Subject: to}) {
		target, err = saveUser(conn, to, "", "", access)
	}
	if err != nil {
		return 0, err
	}

	exec := func(query string, args ...any) error {
		return sqlitex.ExecuteTransient(conn, query, &sqlitex.ExecOptions{Args: args})
	}
	for _, table := range userData {
		if err := exec("UPDATE OR IGNORE "+table+" SET user_id = ?2 WHERE user_id = ?1", source.ID, target.ID); err != nil {
			return 0, err
		}
		moved += conn.Changes()
	}
	// What is left duplicates something the target has, and goes with the source.
	return moved, exec("DELETE FROM user WHERE id = ?", source.ID)
}
