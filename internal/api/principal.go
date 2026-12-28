package api

import (
	"context"
	"errors"
	"net/http"
	"net/url"

	"github.com/BenRachmiel/preamp/internal/db"
)

// principal is who a request is made for, and what the way they came in allows.
type principal struct {
	db.User
	Admin bool
	// Limits of the credential used.
	NoHistory, ReadOnly bool
}

type contextKey string

const principalKey contextKey = "principal"

func (s *Server) access() db.Access { return db.Access{Superadmins: s.cfg.Superadmins} }

func (s *Server) newPrincipal(u db.User) *principal {
	return &principal{User: u, Admin: s.access().Admin(u)}
}

func withPrincipal(r *http.Request, p *principal) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), principalKey, p))
}

// principalFrom is nil only when authentication is off and no user was named.
func principalFrom(r *http.Request) *principal {
	p, _ := r.Context().Value(principalKey).(*principal)
	return p
}

// userID is empty when there is no principal.
func userID(r *http.Request) string {
	if p := principalFrom(r); p != nil {
		return p.ID
	}
	return ""
}

// requireUser is for the top of per-user handlers.
func requireUser(r *http.Request) (*principal, error) {
	if p := principalFrom(r); p != nil {
		return p, nil
	}
	return nil, &apiError{10, "missing parameter: u"}
}

// requireWriter is requireUser for what a read-only credential may not do.
func requireWriter(r *http.Request) (*principal, error) {
	p, err := requireUser(r)
	if err == nil && p.ReadOnly {
		return nil, &apiError{50, "this credential is read-only"}
	}
	return p, err
}

// unescaped decodes a header that rig percent-encodes, as headers are not UTF-8.
func unescaped(value string) string {
	if decoded, err := url.PathUnescape(value); err == nil {
		return decoded
	}
	return value
}

var errNoIdentity = errors.New("missing Remote-User header")

// signInFromHeaders resolves the user the trusted headers name. Remote-User is
// their subject. Only the internal port may believe these.
func (s *Server) signInFromHeaders(r *http.Request) (*principal, error) {
	subject := r.Header.Get("Remote-User")
	if subject == "" {
		subject = r.Header.Get("X-Forwarded-User")
	}
	if subject == "" {
		if !s.cfg.AuthDisabled {
			return nil, errNoIdentity
		}
		subject = "dev"
	}
	u, err := s.db.SignIn(subject, unescaped(r.Header.Get("Remote-Name")), unescaped(r.Header.Get("Remote-Email")), s.access())
	if err != nil {
		return nil, err
	}
	return s.newPrincipal(u), nil
}

// internalMiddleware serves the Subsonic API to rig, on behalf of its user.
func (s *Server) internalMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, err := s.signInFromHeaders(r)
		switch {
		case errors.Is(err, errNoIdentity):
			writeError(w, r, 10, "missing parameter: authentication")
		case errors.Is(err, db.ErrTooManyPending):
			writeError(w, r, 50, err.Error())
		case err != nil:
			s.log.Error("signing in", "err", err)
			writeError(w, r, 0, "internal error")
		case !s.access().Active(p.User):
			writeError(w, r, 50, "account is "+p.Status)
		default:
			next.ServeHTTP(w, withPrincipal(r, p))
		}
	})
}
