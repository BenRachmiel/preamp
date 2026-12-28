package manage

import "net/http"

// Identity is who signed in: the provider's permanent id, and what to call them.
type Identity struct{ Subject, Name, Email string }

// Authenticator defines how the management UI authenticates users.
// Exactly one implementation is active per deployment.
type Authenticator interface {
	// LoginHandler serves the login page (GET) or initiates the auth flow (e.g. OIDC redirect).
	LoginHandler(w http.ResponseWriter, r *http.Request)

	// CallbackHandler processes the auth response (form POST or OIDC callback).
	// Returns who signed in on success.
	CallbackHandler(w http.ResponseWriter, r *http.Request) (Identity, error)
}
