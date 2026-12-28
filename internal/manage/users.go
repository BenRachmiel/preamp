package manage

import (
	"errors"
	"net/http"
	"slices"

	"github.com/BenRachmiel/preamp/internal/db"
)

// The rules are db.Access's, the same as the admin API's.

type userView struct {
	db.User
	Superadmin           bool
	Manageable, RoleOpen bool
}

// listUsers is everyone, those waiting first, or nothing for a listener.
func (s *ManageServer) listUsers(callerID int64) ([]userView, error) {
	caller, err := s.db.UserBy("WHERE id = ?", callerID)
	if err != nil || !s.access().Admin(caller) {
		return nil, err
	}
	conn, put, err := s.db.ReadConn()
	if err != nil {
		return nil, err
	}
	defer put()

	users, err := db.Users(conn, "ORDER BY status != ?, name COLLATE NOCASE", db.StatusPending)
	if err != nil {
		return nil, err
	}
	var views []userView
	for _, u := range users {
		manageable := s.access().Manages(caller, u)
		views = append(views, userView{s.access().Effective(u), s.access().Listed(u), manageable, manageable && s.access().MaySetRole(caller)})
	}
	return views, nil
}

// changeable is the caller and the user the request names, if the one may change
// the other. Otherwise it has answered the request.
func (s *ManageServer) changeable(w http.ResponseWriter, r *http.Request) (caller, u db.User, ok bool) {
	sess, _ := s.sessions.Get(r)
	caller, err := s.db.UserBy("WHERE id = ?", sess.UserID)
	if err == nil {
		u, err = s.db.UserBy("WHERE id = ?", r.PathValue("id"))
	}
	switch {
	case errors.Is(err, db.ErrNoUser):
		http.Error(w, err.Error(), http.StatusNotFound)
	case err != nil:
		s.log.Error("loading user", "err", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
	case !s.access().Manages(caller, u):
		http.Error(w, "this account is not yours to change", http.StatusForbidden)
	default:
		return caller, u, true
	}
	return caller, u, false
}

// handleUpdateUser sets the status or the role, whichever the form carries.
func (s *ManageServer) handleUpdateUser(w http.ResponseWriter, r *http.Request) {
	caller, u, ok := s.changeable(w, r)
	if !ok {
		return
	}
	optional := func(field string, allowed ...string) (*string, bool) {
		v := r.PostFormValue(field)
		if v == "" {
			return nil, true
		}
		return &v, slices.Contains(allowed, v)
	}
	status, statusOK := optional("status", db.StatusActive, db.StatusDisabled)
	role, roleOK := optional("role", db.RoleAdmin, db.RoleListener)
	if !statusOK || !roleOK {
		http.Error(w, "unknown status or role", http.StatusBadRequest)
		return
	}
	if role != nil && !s.access().MaySetRole(caller) {
		http.Error(w, "only a superadmin can grant or remove admin", http.StatusForbidden)
		return
	}
	u, err := s.db.UpdateUser(u.ID, status, role)
	if err != nil {
		s.log.Error("updating user", "err", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	s.log.Info("changed account", "by", caller.Name, "of", u.Name, "of_id", u.ID, "status", u.Status, "role", u.Role)
	refresh(w)
}

// handleDeleteUser removes a user with their data.
func (s *ManageServer) handleDeleteUser(w http.ResponseWriter, r *http.Request) {
	caller, u, ok := s.changeable(w, r)
	if !ok {
		return
	}
	if err := s.db.DeleteUser(u.ID); err != nil {
		s.log.Error("deleting user", "err", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	s.log.Info("deleted account", "by", caller.Name, "of", u.Name, "of_id", u.ID)
	refresh(w)
}

// refresh tells HTMX to reload the page, which shows what changed.
func refresh(w http.ResponseWriter) {
	w.Header().Set("HX-Refresh", "true")
	w.WriteHeader(http.StatusNoContent)
}
