package api

import (
	"errors"
	"net/http"
)

// apiError is a failure to report to the client. In the Subsonic API the code is
// the protocol's own; in the admin API it is the HTTP status.
type apiError struct {
	code int
	msg  string
}

func (e *apiError) Error() string { return e.msg }

// clientError returns what to tell the client about err. Anything but an apiError
// is logged and reported as an internal error with the given code.
func (s *Server) clientError(r *http.Request, err error, internal int) *apiError {
	var e *apiError
	if errors.As(err, &e) {
		return e
	}
	s.log.Error("request failed", "path", r.URL.Path, "err", err)
	return &apiError{internal, "internal error"}
}

// subsonic answers with the response a handler returns.
func (s *Server) subsonic(h func(*http.Request) (*SubsonicResponse, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		resp, err := h(r)
		if err != nil {
			e := s.clientError(r, err, 0)
			resp = errResponse(e.code, e.msg)
		}
		writeResponse(w, r, resp)
	}
}

// media is for handlers that send a file. They must not fail once they have started to.
func (s *Server) media(h func(http.ResponseWriter, *http.Request) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if err := h(w, r); err != nil {
			e := s.clientError(r, err, 0)
			writeError(w, r, e.code, e.msg)
		}
	}
}

// admin answers a handler's error as JSON.
func (s *Server) admin(h func(http.ResponseWriter, *http.Request) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if err := h(w, r); err != nil {
			e := s.clientError(r, err, http.StatusInternalServerError)
			writeJSON(w, e.code, map[string]string{"error": e.msg})
		}
	}
}

// requireParam returns a request parameter, which must not be empty.
func requireParam(r *http.Request, name string) (string, error) {
	v := r.FormValue(name)
	if v == "" {
		return "", &apiError{10, "missing parameter: " + name}
	}
	return v, nil
}
