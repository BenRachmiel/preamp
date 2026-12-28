package api

import (
	"errors"
	"net/http"

	"github.com/BenRachmiel/preamp/internal/db"
)

// adminAuthMiddleware enforces trusted-header auth for the admin API: only rig
// may reach the port. Whoever is named is signed in, whatever their status;
// admin() and adminOnly() decide what they may do.
func (s *Server) adminAuthMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, err := s.signInFromHeaders(r)
		switch {
		case errors.Is(err, errNoIdentity):
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": err.Error()})
		case errors.Is(err, db.ErrTooManyPending):
			writeJSON(w, http.StatusForbidden, map[string]string{"error": err.Error()})
		case err != nil:
			s.log.Error("signing in", "err", err)
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal error"})
		default:
			next.ServeHTTP(w, withPrincipal(r, p))
		}
	})
}

// activeOnly refuses those still waiting for approval, or disabled.
func (s *Server) activeOnly(next func(http.ResponseWriter, *http.Request) error) func(http.ResponseWriter, *http.Request) error {
	return func(w http.ResponseWriter, r *http.Request) error {
		if p := principalFrom(r); p == nil || !s.access().Active(p.User) {
			return &apiError{http.StatusForbidden, "account is not active"}
		}
		return next(w, r)
	}
}

func (s *Server) adminOnly(next func(http.ResponseWriter, *http.Request) error) func(http.ResponseWriter, *http.Request) error {
	return func(w http.ResponseWriter, r *http.Request) error {
		if p := principalFrom(r); p == nil || !p.Admin {
			return &apiError{http.StatusForbidden, "only an admin can do that"}
		}
		return next(w, r)
	}
}
