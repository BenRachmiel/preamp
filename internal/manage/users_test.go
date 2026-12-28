package manage

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/BenRachmiel/preamp/internal/db"
)

func send(srv *ManageServer, cookie *http.Cookie, method, target string, form url.Values) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(cookie)
	w := httptest.NewRecorder()
	srv.mux.ServeHTTP(w, req)
	return w
}

func newUser(t *testing.T, srv *ManageServer, subject string) db.User {
	t.Helper()
	u, err := srv.db.SignIn(subject, subject, "", srv.access())
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func path(u db.User) string { return "/manage/users/" + strconv.FormatInt(u.ID, 10) }

func TestApproveDisableAndRemove(t *testing.T) {
	srv, _ := testManageServer(t)
	srv.cfg.Superadmins = []string{"admin"}
	cookie := login(t, srv)
	grace := newUser(t, srv, "grace")

	if body := send(srv, cookie, "GET", "/manage/", nil).Body.String(); !strings.Contains(body, "grace") || !strings.Contains(body, "Approve") {
		t.Fatal("dashboard does not offer to approve a pending user")
	}

	for _, change := range []struct{ field, value string }{
		{"status", db.StatusActive}, {"role", db.RoleAdmin}, {"status", db.StatusDisabled},
	} {
		w := send(srv, cookie, "POST", path(grace), url.Values{change.field: {change.value}})
		if w.Code != http.StatusNoContent || w.Header().Get("HX-Refresh") != "true" {
			t.Fatalf("set %s=%s: status %d: %s", change.field, change.value, w.Code, w.Body)
		}
	}
	got, err := srv.db.UserBy("WHERE id = ?", grace.ID)
	if err != nil || got.Status != db.StatusDisabled || got.Role != db.RoleAdmin {
		t.Fatalf("after changes: %+v, %v", got, err)
	}

	if w := send(srv, cookie, "POST", path(grace), url.Values{"status": {"nonsense"}}); w.Code != http.StatusBadRequest {
		t.Errorf("unknown status: %d", w.Code)
	}
	if w := send(srv, cookie, "DELETE", path(grace), nil); w.Code != http.StatusNoContent {
		t.Fatalf("delete: %d", w.Code)
	}
	if _, err := srv.db.UserBy("WHERE id = ?", grace.ID); err != db.ErrNoUser {
		t.Errorf("after delete: %v", err)
	}
}

func TestUserAdministrationFollowsRoles(t *testing.T) {
	srv, _ := testManageServer(t)
	srv.cfg.Superadmins = []string{"root"}
	root := newUser(t, srv, "root")
	signedIn := newUser(t, srv, "admin")
	other := newUser(t, srv, "grace")
	active := db.StatusActive
	if _, err := srv.db.UpdateUser(signedIn.ID, &active, nil); err != nil {
		t.Fatal(err)
	}
	cookie := login(t, srv)

	// A listener sees no users and may change none.
	if body := send(srv, cookie, "GET", "/manage/", nil).Body.String(); strings.Contains(body, "grace") {
		t.Error("a listener sees other users")
	}
	if w := send(srv, cookie, "POST", path(other), url.Values{"status": {"active"}}); w.Code != http.StatusForbidden {
		t.Errorf("listener approving: %d", w.Code)
	}

	// An admin manages listeners, but neither grants admin nor touches superadmins.
	role := db.RoleAdmin
	if _, err := srv.db.UpdateUser(signedIn.ID, nil, &role); err != nil {
		t.Fatal(err)
	}
	if w := send(srv, cookie, "POST", path(other), url.Values{"status": {"active"}}); w.Code != http.StatusNoContent {
		t.Errorf("admin approving: %d", w.Code)
	}
	if w := send(srv, cookie, "POST", path(other), url.Values{"role": {"admin"}}); w.Code != http.StatusForbidden {
		t.Errorf("admin granting admin: %d", w.Code)
	}
	if w := send(srv, cookie, "DELETE", path(root), nil); w.Code != http.StatusForbidden {
		t.Errorf("admin deleting a superadmin: %d", w.Code)
	}
}

func TestMintLimitedCredential(t *testing.T) {
	srv, _ := testManageServer(t)
	cookie := login(t, srv)
	w := send(srv, cookie, "POST", "/manage/credentials", url.Values{"client_name": {"kitchen"}, "no_history": {"1"}, "read_only": {"1"}})
	if w.Code != http.StatusOK {
		t.Fatalf("mint: %d", w.Code)
	}
	me, err := srv.db.UserBy("WHERE subject = ?", "admin")
	if err != nil {
		t.Fatal(err)
	}
	creds, err := srv.listCredentials(me.ID)
	if err != nil || len(creds) != 1 || !creds[0].NoHistory || !creds[0].ReadOnly {
		t.Fatalf("credentials: %+v, %v", creds, err)
	}
}
