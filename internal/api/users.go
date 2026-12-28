package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"

	"zombiezen.com/go/sqlite/sqlitex"

	"github.com/BenRachmiel/preamp/internal/db"
)

type adminUser struct {
	ID         int64  `json:"id,string"`
	Name       string `json:"name"`
	Email      string `json:"email"`
	Status     string `json:"status"`
	Role       string `json:"role"`
	CreatedAt  string `json:"createdAt"`
	Superadmin bool   `json:"superadmin"` // by configuration
	// Locked users are not the caller's to change, and RoleLocked roles not theirs to set.
	Locked     bool `json:"locked"`
	RoleLocked bool `json:"roleLocked"`
}

func (s *Server) adminUserView(u db.User, caller *principal) adminUser {
	listed := s.access().Listed(u)
	if listed {
		u.Status, u.Role = db.StatusActive, db.RoleAdmin
	}
	locked := !s.access().Manages(caller.User, u)
	return adminUser{u.ID, u.Name, u.Email, u.Status, u.Role, db.WithZone(u.CreatedAt), listed,
		locked, locked || !s.access().Superadmin(caller.User)}
}

// handleAdminListUsers lists those waiting for approval first.
func (s *Server) handleAdminListUsers(w http.ResponseWriter, r *http.Request) error {
	conn, put, err := s.db.ReadConn()
	if err != nil {
		return err
	}
	defer put()

	users, err := db.Users(conn, "ORDER BY status != ?, name COLLATE NOCASE", db.StatusPending)
	if err != nil {
		return err
	}
	views := []adminUser{}
	for _, u := range users {
		views = append(views, s.adminUserView(u, principalFrom(r)))
	}
	writeJSON(w, http.StatusOK, views)
	return nil
}

// changeable is the user the request names, if the caller may change them.
func (s *Server) changeable(r *http.Request) (db.User, error) {
	u, err := s.db.UserBy("WHERE id = ?", r.PathValue("id"))
	switch {
	case errors.Is(err, db.ErrNoUser):
		return u, &apiError{http.StatusNotFound, err.Error()}
	case err != nil:
		return u, err
	case !s.access().Manages(principalFrom(r).User, u):
		return u, &apiError{http.StatusForbidden, "this account is not yours to change"}
	}
	return u, nil
}

// handleAdminUpdateUser approves, disables or changes the role of a user.
func (s *Server) handleAdminUpdateUser(w http.ResponseWriter, r *http.Request) error {
	var req struct {
		Status *string `json:"status"`
		Role   *string `json:"role"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		return &apiError{http.StatusBadRequest, "invalid JSON body"}
	}
	u, err := s.changeable(r)
	if err != nil {
		return err
	}
	if req.Status != nil {
		u.Status = *req.Status
	}
	if req.Role != nil && *req.Role != u.Role {
		if !s.access().Superadmin(principalFrom(r).User) {
			return &apiError{http.StatusForbidden, "only a superadmin can grant or remove admin"}
		}
		u.Role = *req.Role
	}
	if !slices.Contains([]string{db.StatusActive, db.StatusDisabled, db.StatusPending}, u.Status) ||
		!slices.Contains([]string{db.RoleAdmin, db.RoleListener}, u.Role) {
		return &apiError{http.StatusBadRequest, "unknown status or role"}
	}

	conn, put, err := s.db.WriteConn()
	if err != nil {
		return err
	}
	defer put()
	if err := sqlitex.ExecuteTransient(conn, "UPDATE user SET status = ?, role = ? WHERE id = ?",
		&sqlitex.ExecOptions{Args: []any{u.Status, u.Role, u.ID}}); err != nil {
		return err
	}
	s.audit(r, u, "changed account", "status", u.Status, "role", u.Role)
	writeJSON(w, http.StatusOK, s.adminUserView(u, principalFrom(r)))
	return nil
}

// handleAdminDeleteUser removes a user with their data. Signing in again makes a
// new account.
func (s *Server) handleAdminDeleteUser(w http.ResponseWriter, r *http.Request) error {
	u, err := s.changeable(r)
	if err != nil {
		return err
	}
	if err := s.db.DeleteUser(u.ID); err != nil {
		return err
	}
	s.audit(r, u, "deleted account")
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// audit records who did what to whose account or keys.
func (s *Server) audit(r *http.Request, target db.User, what string, args ...any) {
	s.log.Info(what, append([]any{"by", principalFrom(r).Name, "of", target.Name, "of_id", target.ID}, args...)...)
}
