package api

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"zombiezen.com/go/sqlite/sqlitex"

	"github.com/BenRachmiel/preamp/internal/scanner"
)

// adminGet sends a GET to the admin handler with the given Remote-User header.
func adminGet(t *testing.T, srv *Server, path, user string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest("GET", path, nil)
	if user != "" {
		req.Header.Set("Remote-User", user)
	}
	w := httptest.NewRecorder()
	srv.AdminHandler().ServeHTTP(w, req)
	return w
}

// adminPost sends a POST with JSON body to the admin handler.
func adminPost(t *testing.T, srv *Server, path, user string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		json.NewEncoder(&buf).Encode(body)
	}
	req := httptest.NewRequest("POST", path, &buf)
	req.Header.Set("Content-Type", "application/json")
	if user != "" {
		req.Header.Set("Remote-User", user)
	}
	w := httptest.NewRecorder()
	srv.AdminHandler().ServeHTTP(w, req)
	return w
}

// adminDelete sends a DELETE to the admin handler.
func adminDelete(t *testing.T, srv *Server, path, user string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest("DELETE", path, nil)
	if user != "" {
		req.Header.Set("Remote-User", user)
	}
	w := httptest.NewRecorder()
	srv.AdminHandler().ServeHTTP(w, req)
	return w
}

func decodeJSON[T any](t *testing.T, w *httptest.ResponseRecorder) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
		t.Fatalf("decode JSON: %v\nbody: %s", err, w.Body.String())
	}
	return v
}

func TestAdminWhoami(t *testing.T) {
	srv := testServer(t)
	w := adminGet(t, srv, "/admin/whoami", "alice")

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w.Code)
	}
	resp := decodeJSON[whoami](t, w)
	if resp.Username != "alice" {
		t.Errorf("username = %q, want alice", resp.Username)
	}
}

func TestAdminNoAuthModeDefaultUsername(t *testing.T) {
	srv := testServer(t) // AuthDisabled = true by default
	w := adminGet(t, srv, "/admin/whoami", "")

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w.Code)
	}
	resp := decodeJSON[whoami](t, w)
	if resp.Username != "dev" {
		t.Errorf("username = %q, want dev", resp.Username)
	}
}

func TestAdminRequiresRemoteUser(t *testing.T) {
	srv := testServer(t, testServerOpts{encryptionKey: testEncryptionKey})
	w := adminGet(t, srv, "/admin/whoami", "")

	if w.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", w.Code)
	}
}

func TestAdminCreateCredential(t *testing.T) {
	srv := testServer(t, testServerOpts{encryptionKey: testEncryptionKey})
	body := map[string]any{
		"client_name": "symfonium",
		"legacy_auth": true,
		"ttl":         "24h",
	}
	w := adminPost(t, srv, "/admin/credentials", "alice", body)

	if w.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201\nbody: %s", w.Code, w.Body.String())
	}
	cred := decodeJSON[adminCredential](t, w)
	if cred.Secret == "" {
		t.Error("expected secret in response")
	}
	if cred.ClientName != "symfonium" {
		t.Errorf("client_name = %q, want symfonium", cred.ClientName)
	}
	if !cred.LegacyAuth {
		t.Error("expected legacy_auth = true")
	}
	if cred.Username != "alice" {
		t.Errorf("username = %q, want alice", cred.Username)
	}
	if cred.ExpiresAt == "" {
		t.Error("expected expires_at to be set for ttl=24h")
	}
}

// Browsers read a time without a zone as local, and expiry is compared with SQLite's UTC clock.
func TestAdminCredentialTimesAreUTC(t *testing.T) {
	local := time.Local
	time.Local = time.FixedZone("UTC+2", 2*60*60)
	t.Cleanup(func() { time.Local = local })

	srv := testServer(t, testServerOpts{encryptionKey: testEncryptionKey})
	near := func(what, got string, want time.Time) {
		t.Helper()
		at, err := time.Parse(time.RFC3339, got)
		if err != nil {
			t.Errorf("%s: %v", what, err)
		} else if d := at.Sub(want).Abs(); d > time.Minute {
			t.Errorf("%s = %s, off by %s", what, got, d)
		}
	}
	w := adminPost(t, srv, "/admin/credentials", "alice", map[string]any{"client_name": "phone", "ttl": "1h"})
	created := decodeJSON[adminCredential](t, w)
	near("created", created.CreatedAt, time.Now())
	near("expiry", created.ExpiresAt, time.Now().Add(time.Hour))

	listed := decodeJSON[[]adminCredential](t, adminGet(t, srv, "/admin/credentials", "alice"))[0]
	near("listed created", listed.CreatedAt, time.Now())
	near("listed expiry", listed.ExpiresAt, time.Now().Add(time.Hour))

	renewed := decodeJSON[adminCredential](t, adminPost(t, srv, "/admin/credentials/"+created.ID+"/renew", "alice", nil))
	near("renewed expiry", renewed.ExpiresAt, time.Now().Add(srv.cfg.CredentialTTL))
}

func TestAdminCreateCredentialNoTTL(t *testing.T) {
	srv := testServer(t, testServerOpts{encryptionKey: testEncryptionKey})
	body := map[string]any{
		"client_name": "feishin",
		"ttl":         "0",
	}
	w := adminPost(t, srv, "/admin/credentials", "alice", body)

	if w.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201", w.Code)
	}
	cred := decodeJSON[adminCredential](t, w)
	if cred.ExpiresAt != "" {
		t.Errorf("expected empty expires_at for ttl=0, got %q", cred.ExpiresAt)
	}
}

func TestAdminListCredentials(t *testing.T) {
	srv := testServer(t, testServerOpts{encryptionKey: testEncryptionKey})

	// Create 2 credentials.
	for _, name := range []string{"phone", "desktop"} {
		body := map[string]any{"client_name": name, "ttl": "24h"}
		w := adminPost(t, srv, "/admin/credentials", "alice", body)
		if w.Code != http.StatusCreated {
			t.Fatalf("create %s: status = %d", name, w.Code)
		}
	}

	w := adminGet(t, srv, "/admin/credentials", "alice")
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w.Code)
	}
	creds := decodeJSON[[]adminCredential](t, w)
	if len(creds) != 2 {
		t.Errorf("len = %d, want 2", len(creds))
	}
	// Verify secrets are NOT returned in list.
	for _, c := range creds {
		if c.Secret != "" {
			t.Errorf("secret should not be in list response")
		}
	}
}

func TestAdminRenewCredential(t *testing.T) {
	srv := testServer(t, testServerOpts{encryptionKey: testEncryptionKey})

	// Create.
	body := map[string]any{"client_name": "test", "ttl": "1h"}
	w := adminPost(t, srv, "/admin/credentials", "alice", body)
	if w.Code != http.StatusCreated {
		t.Fatalf("create: status = %d", w.Code)
	}
	created := decodeJSON[adminCredential](t, w)

	// Renew.
	w = adminPost(t, srv, "/admin/credentials/"+created.ID+"/renew", "alice", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("renew: status = %d\nbody: %s", w.Code, w.Body.String())
	}
	renewed := decodeJSON[adminCredential](t, w)
	if renewed.ExpiresAt == "" {
		t.Error("expected expires_at after renew")
	}
	if renewed.ExpiresAt == created.ExpiresAt {
		t.Error("expires_at should have changed after renew")
	}
}

func TestAdminDeleteCredential(t *testing.T) {
	srv := testServer(t, testServerOpts{encryptionKey: testEncryptionKey})

	// Create.
	body := map[string]any{"client_name": "ephemeral", "ttl": "1h"}
	w := adminPost(t, srv, "/admin/credentials", "alice", body)
	if w.Code != http.StatusCreated {
		t.Fatalf("create: status = %d", w.Code)
	}
	created := decodeJSON[adminCredential](t, w)

	// Delete.
	w = adminDelete(t, srv, "/admin/credentials/"+created.ID, "alice")
	if w.Code != http.StatusNoContent {
		t.Fatalf("delete: status = %d, want 204", w.Code)
	}

	// Verify gone from list.
	w = adminGet(t, srv, "/admin/credentials", "alice")
	creds := decodeJSON[[]adminCredential](t, w)
	if len(creds) != 0 {
		t.Errorf("expected 0 credentials after delete, got %d", len(creds))
	}
}

func TestAdminCrossUserProtection(t *testing.T) {
	srv := testServer(t, testServerOpts{encryptionKey: testEncryptionKey})
	// With no admins named everyone is one, so name someone else.
	srv.cfg.Superadmins = []string{"boss"}
	uid(t, srv, "alice")
	uid(t, srv, "bob")

	// Alice creates a credential.
	body := map[string]any{"client_name": "alice-phone", "ttl": "1h"}
	w := adminPost(t, srv, "/admin/credentials", "alice", body)
	if w.Code != http.StatusCreated {
		t.Fatalf("create: status = %d", w.Code)
	}
	created := decodeJSON[adminCredential](t, w)

	// Bob tries to delete it.
	w = adminDelete(t, srv, "/admin/credentials/"+created.ID, "bob")
	if w.Code != http.StatusNotFound {
		t.Fatalf("cross-user delete: status = %d, want 404", w.Code)
	}

	// Bob tries to renew it.
	w = adminPost(t, srv, "/admin/credentials/"+created.ID+"/renew", "bob", nil)
	if w.Code != http.StatusNotFound {
		t.Fatalf("cross-user renew: status = %d, want 404", w.Code)
	}

	// Bob's list should be empty.
	w = adminGet(t, srv, "/admin/credentials", "bob")
	creds := decodeJSON[[]adminCredential](t, w)
	if len(creds) != 0 {
		t.Errorf("bob should see 0 credentials, got %d", len(creds))
	}
}

func TestAdminXForwardedUserHeader(t *testing.T) {
	srv := testServer(t, testServerOpts{encryptionKey: testEncryptionKey})

	req := httptest.NewRequest("GET", "/admin/whoami", nil)
	req.Header.Set("X-Forwarded-User", "charlie")
	w := httptest.NewRecorder()
	srv.AdminHandler().ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w.Code)
	}
	resp := decodeJSON[whoami](t, w)
	if resp.Username != "charlie" {
		t.Errorf("username = %q, want charlie", resp.Username)
	}
}

func TestAdminStats(t *testing.T) {
	srv := testServer(t)
	seedData(t, srv)

	w := adminGet(t, srv, "/admin/stats", "alice")
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w.Code)
	}
	stats := decodeJSON[adminStats](t, w)
	if stats.Artists != 2 {
		t.Errorf("artists = %d, want 2", stats.Artists)
	}
	if stats.Albums != 2 {
		t.Errorf("albums = %d, want 2", stats.Albums)
	}
	if stats.Songs != 3 {
		t.Errorf("songs = %d, want 3", stats.Songs)
	}
}

func TestAdminGetScanStatusNoScanner(t *testing.T) {
	srv := testServer(t)
	w := adminGet(t, srv, "/admin/scan", "alice")

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w.Code)
	}
	resp := decodeJSON[map[string]any](t, w)
	if resp["scanning"] != false {
		t.Errorf("scanning = %v, want false", resp["scanning"])
	}
	if resp["count"] != float64(0) {
		t.Errorf("count = %v, want 0", resp["count"])
	}
}

func TestAdminGetScanStatusWithScanner(t *testing.T) {
	srv := testServer(t)
	sc := scanner.New(srv.db, srv.cfg.MusicDir, slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError})))
	srv.SetScanner(sc)

	w := adminGet(t, srv, "/admin/scan", "alice")
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w.Code)
	}
	resp := decodeJSON[map[string]any](t, w)
	if resp["scanning"] != false {
		t.Errorf("scanning = %v, want false", resp["scanning"])
	}
}

func TestAdminStartScanNoScanner(t *testing.T) {
	srv := testServer(t)
	w := adminPost(t, srv, "/admin/scan", "alice", nil)

	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", w.Code)
	}
}

func TestAdminStartScanWithScanner(t *testing.T) {
	srv := testServer(t)
	sc := scanner.New(srv.db, srv.cfg.MusicDir, slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError})))
	srv.SetScanner(sc)

	w := adminPost(t, srv, "/admin/scan", "alice", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200\nbody: %s", w.Code, w.Body.String())
	}
	resp := decodeJSON[map[string]any](t, w)
	if resp["scanning"] != true {
		t.Errorf("scanning = %v, want true", resp["scanning"])
	}
}

func TestAdminStatsEmpty(t *testing.T) {
	srv := testServer(t)

	w := adminGet(t, srv, "/admin/stats", "alice")
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w.Code)
	}
	stats := decodeJSON[adminStats](t, w)
	if stats.Artists != 0 || stats.Albums != 0 || stats.Songs != 0 {
		t.Errorf("expected all zeros for empty db, got %+v", stats)
	}
}

func TestAdminMissingLyrics(t *testing.T) {
	srv := testServer(t)
	seedData(t, srv)
	set := func(id string, state any) {
		t.Helper()
		conn, put, err := srv.db.WriteConn()
		if err != nil {
			t.Fatal(err)
		}
		defer put()
		if err := sqlitex.ExecuteTransient(conn, `UPDATE song SET lyrics = ? WHERE id = ?`,
			&sqlitex.ExecOptions{Args: []any{state, id}}); err != nil {
			t.Fatal(err)
		}
	}
	type issues struct {
		Total int
		Items []struct{ Name string }
	}
	check := func(what string, want ...string) {
		t.Helper()
		if got := decodeJSON[adminStats](t, adminGet(t, srv, "/admin/stats", "alice")).AlbumsMissingLyrics; got != len(want) {
			t.Errorf("%s: stats count = %d, want %d", what, got, len(want))
		}
		got := decodeJSON[issues](t, adminGet(t, srv, "/admin/issues?type=albums_missing_lyrics", "alice"))
		if got.Total != len(want) || len(got.Items) != len(want) {
			t.Fatalf("%s: got %+v, want %v", what, got, want)
		}
		for i, name := range want {
			if got.Items[i].Name != name {
				t.Errorf("%s: item %d = %q, want %q", what, i, got.Items[i].Name, name)
			}
		}
	}

	check("not scanned yet")
	set("s1", "none")
	set("s2", "none")
	set("s3", "plain")
	check("two songs of one album count once", "Gold", "Blue Album")
	set("s1", "synced")
	set("s3", "instrumental")
	check("one song left", "Gold")
	set("s2", "synced")
	check("all done")
}

func TestAdminCreateCredentialRejectsBadTTL(t *testing.T) {
	srv := testServer(t, testServerOpts{encryptionKey: testEncryptionKey})
	for _, ttl := range []string{"-1h", "7 days"} {
		w := adminPost(t, srv, "/admin/credentials", "alice", map[string]any{"client_name": "phone", "ttl": ttl})
		if w.Code != http.StatusBadRequest {
			t.Errorf("ttl %q: status = %d, want 400\nbody: %s", ttl, w.Code, w.Body.String())
		}
	}
}

func TestAdminRenewCredentialWithoutExpiry(t *testing.T) {
	srv := testServer(t, testServerOpts{encryptionKey: testEncryptionKey})
	srv.cfg.CredentialTTL = 0
	created := decodeJSON[adminCredential](t, adminPost(t, srv, "/admin/credentials", "alice", map[string]any{"ttl": "1h"}))
	renewed := decodeJSON[adminCredential](t, adminPost(t, srv, "/admin/credentials/"+created.ID+"/renew", "alice", nil))
	if renewed.ExpiresAt != "" || renewed.Expired {
		t.Errorf("renewed = %+v, want no expiry", renewed)
	}
}

// Renewing a credential must not shorten its life.
func TestAdminRenewKeepsNoExpiry(t *testing.T) {
	srv := testServer(t, testServerOpts{encryptionKey: testEncryptionKey})
	created := decodeJSON[adminCredential](t, adminPost(t, srv, "/admin/credentials", "alice", map[string]any{"ttl": "0"}))
	renewed := decodeJSON[adminCredential](t, adminPost(t, srv, "/admin/credentials/"+created.ID+"/renew", "alice", nil))
	if renewed.ID != created.ID || renewed.ExpiresAt != "" {
		t.Errorf("renewed = %+v, want no expiry", renewed)
	}
}
