package api

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"zombiezen.com/go/sqlite/sqlitex"

	"github.com/BenRachmiel/preamp/internal/auth"
)

func TestAuthTokenSuccess(t *testing.T) {
	srv := testServerWithAuth(t, "alice", "secret123")
	salt := "randomsalt"
	token := md5Hex("secret123" + salt)
	url := fmt.Sprintf("/rest/ping?f=json&u=alice&t=%s&s=%s", token, salt)

	resp := getJSON(t, srv, url)
	if resp["status"] != "ok" {
		t.Errorf("status = %v, want ok", resp["status"])
	}
}

func TestAuthTokenWrongPassword(t *testing.T) {
	srv := testServerWithAuth(t, "alice", "secret123")
	salt := "randomsalt"
	token := md5Hex("wrongpassword" + salt)
	url := fmt.Sprintf("/rest/ping?f=json&u=alice&t=%s&s=%s", token, salt)

	resp := getJSON(t, srv, url)
	if resp["status"] != "failed" {
		t.Errorf("expected failed status for wrong token")
	}
	apiErr := resp["error"].(map[string]any)
	if apiErr["code"].(float64) != 40 {
		t.Errorf("error code = %v, want 40", apiErr["code"])
	}
}

func TestAuthTokenWrongUsername(t *testing.T) {
	srv := testServerWithAuth(t, "alice", "secret123")
	salt := "randomsalt"
	token := md5Hex("secret123" + salt)
	url := fmt.Sprintf("/rest/ping?f=json&u=bob&t=%s&s=%s", token, salt)

	resp := getJSON(t, srv, url)
	if resp["status"] != "failed" {
		t.Errorf("expected failed status for unknown user")
	}
	apiErr := resp["error"].(map[string]any)
	if apiErr["code"].(float64) != 40 {
		t.Errorf("error code = %v, want 40", apiErr["code"])
	}
}

func TestAuthLegacyPlaintext(t *testing.T) {
	srv := testServerWithAuth(t, "alice", "secret123")
	url := "/rest/ping?f=json&u=alice&p=secret123"

	resp := getJSON(t, srv, url)
	if resp["status"] != "ok" {
		t.Errorf("status = %v, want ok", resp["status"])
	}
}

func TestAuthLegacyHexEncoded(t *testing.T) {
	srv := testServerWithAuth(t, "alice", "secret123")
	hexPass := hex.EncodeToString([]byte("secret123"))
	url := fmt.Sprintf("/rest/ping?f=json&u=alice&p=enc:%s", hexPass)

	resp := getJSON(t, srv, url)
	if resp["status"] != "ok" {
		t.Errorf("status = %v, want ok", resp["status"])
	}
}

func TestAuthMissingUsername(t *testing.T) {
	srv := testServerWithAuth(t, "alice", "secret123")

	resp := getJSON(t, srv, "/rest/ping?")
	if resp["status"] != "failed" {
		t.Errorf("expected failed status for missing username")
	}
	apiErr := resp["error"].(map[string]any)
	if apiErr["code"].(float64) != 10 {
		t.Errorf("error code = %v, want 10", apiErr["code"])
	}
}

func TestAuthMissingCredentials(t *testing.T) {
	srv := testServerWithAuth(t, "alice", "secret123")
	url := "/rest/ping?f=json&u=alice"

	resp := getJSON(t, srv, url)
	if resp["status"] != "failed" {
		t.Errorf("expected failed status for missing credentials")
	}
}

func TestAuthDisabledFlag(t *testing.T) {
	// testServer sets AuthDisabled: true — requests should pass without credentials.
	srv := testServer(t)
	resp := getJSON(t, srv, "/rest/ping?")
	if resp["status"] != "ok" {
		t.Errorf("status = %v, want ok (auth disabled)", resp["status"])
	}
}

func TestAuthExpiredCredential(t *testing.T) {
	srv := testServerWithAuth(t, "alice", "secret123")

	// Update credential to be expired.
	conn, put, err := srv.db.WriteConn()
	if err != nil {
		t.Fatalf("WriteConn: %v", err)
	}
	err = sqlitex.ExecuteTransient(conn,
		`UPDATE credential SET expires_at = '2020-01-01T00:00:00' WHERE user_id = (SELECT id FROM user WHERE name = 'alice')`, nil)
	put()
	if err != nil {
		t.Fatalf("update credential: %v", err)
	}

	salt := "randomsalt"
	token := md5Hex("secret123" + salt)
	url := fmt.Sprintf("/rest/ping?f=json&u=alice&t=%s&s=%s", token, salt)

	resp := getJSON(t, srv, url)
	if resp["status"] != "failed" {
		t.Errorf("expected failed status for expired credential")
	}
	apiErr := resp["error"].(map[string]any)
	if apiErr["code"].(float64) != 40 {
		t.Errorf("error code = %v, want 40", apiErr["code"])
	}
}

func TestAuthRateLimiting(t *testing.T) {
	srv := testServerWithDevCredential(t, "alice", "secret123")

	// Send 10 failed auth attempts from the same IP.
	for i := range 10 {
		url := fmt.Sprintf("/rest/ping?f=json&u=alice&t=wrong&s=salt%d", i)
		resp := getJSON(t, srv, url)
		if resp["status"] != "failed" {
			t.Fatalf("attempt %d: expected failed", i)
		}
	}

	// 11th attempt should be rate-limited (even with correct creds).
	salt := "ratelimittest"
	token := md5Hex("secret123" + salt)
	url := fmt.Sprintf("/rest/ping?f=json&u=alice&t=%s&s=%s", token, salt)
	resp := getJSON(t, srv, url)
	if resp["status"] != "failed" {
		t.Error("expected rate-limited request to fail")
	}
	apiErr := resp["error"].(map[string]any)
	if msg, ok := apiErr["message"].(string); !ok || msg != "too many failed attempts" {
		t.Errorf("error message = %v, want 'too many failed attempts'", apiErr["message"])
	}
}

// testServerWithDevCredential seeds the one kind of credential whose secret may
// be guessable.
func testServerWithDevCredential(t *testing.T, username, password string) *Server {
	t.Helper()
	srv := testServer(t, testServerOpts{encryptionKey: testEncryptionKey})
	id := seedCredential(t, srv, username, password, true)
	execSQL(t, srv, `UPDATE credential SET id = ? WHERE id = ?`, auth.DevCredentialPrefix+username, id)
	return srv
}

func execSQL(t *testing.T, srv *Server, query string, args ...any) {
	t.Helper()
	conn, put, err := srv.db.WriteConn()
	if err != nil {
		t.Fatalf("WriteConn: %v", err)
	}
	defer put()
	if err := sqlitex.ExecuteTransient(conn, query, &sqlitex.ExecOptions{Args: args}); err != nil {
		t.Fatalf("exec %q: %v", query, err)
	}
}

func authMessage(t *testing.T, srv *Server, query string) string {
	t.Helper()
	resp := getJSON(t, srv, "/rest/ping?f=json&"+query)
	if resp["status"] == "ok" {
		return "ok"
	}
	msg, _ := resp["error"].(map[string]any)["message"].(string)
	return msg
}

func exhaustAuthLimit(t *testing.T, srv *Server, query string) {
	t.Helper()
	for i := range authFailureLimit {
		if got := authMessage(t, srv, query); got != "wrong username or password" {
			t.Fatalf("attempt %d: %q", i, got)
		}
	}
}

func tokenQuery(username, password string) string {
	return fmt.Sprintf("u=%s&s=salt&t=%s", username, md5Hex(password+"salt"))
}

func TestAuthGeneratedSecretsNeverLockedOut(t *testing.T) {
	for name, bad := range map[string]string{
		"token":    "u=alice&t=wrong&s=salt",
		"password": "u=alice&p=wrong",
		"bad hex":  "u=alice&p=enc:zz",
		"apiKey":   "apiKey=wrong",
	} {
		t.Run(name, func(t *testing.T) {
			srv := testServerWithAuth(t, "alice", "secret123")
			exhaustAuthLimit(t, srv, bad)

			for _, good := range []string{"apiKey=secret123", "u=alice&p=secret123", tokenQuery("alice", "secret123")} {
				if got := authMessage(t, srv, good); got != "ok" {
					t.Errorf("%s after failures: %q, want ok", good, got)
				}
			}
			if got := authMessage(t, srv, bad); got != "too many failed attempts" {
				t.Errorf("bad request: %q, want limited", got)
			}
		})
	}
}

func TestAuthDevPasswordLimitedOnEveryMethod(t *testing.T) {
	good := []string{"apiKey=secret123", "u=alice&p=secret123", tokenQuery("alice", "secret123")}
	srv := testServerWithDevCredential(t, "alice", "secret123")
	for _, q := range good {
		// Also fills the apiKey cache, which must not bypass the limit.
		if got := authMessage(t, srv, q); got != "ok" {
			t.Fatalf("%s: %q, want ok", q, got)
		}
	}
	exhaustAuthLimit(t, srv, "apiKey=wrong")
	for _, q := range good {
		if got := authMessage(t, srv, q); got != "too many failed attempts" {
			t.Errorf("%s: %q, want limited", q, got)
		}
	}
}

func TestAuthSuccessDoesNotResetFailures(t *testing.T) {
	srv := testServerWithDevCredential(t, "alice", "secret123")
	seedCredential(t, srv, "bob", "bobs-key", false)
	for i := range authFailureLimit {
		if got := authMessage(t, srv, "apiKey=bobs-key"); got != "ok" {
			t.Fatalf("attempt %d: bob: %q", i, got)
		}
		authMessage(t, srv, "u=alice&p=wrong")
	}
	if got := authMessage(t, srv, "u=alice&p=secret123"); got != "too many failed attempts" {
		t.Errorf("dev password: %q, want limited", got)
	}
}

func TestAuthFailureWindowExpires(t *testing.T) {
	srv := testServerWithDevCredential(t, "alice", "secret123")
	exhaustAuthLimit(t, srv, "u=alice&p=wrong")
	srv.authFailures.Range(func(_, v any) bool {
		v.(*failureEntry).resetAt = time.Now().Add(-time.Second)
		return true
	})
	if got := authMessage(t, srv, "u=alice&p=secret123"); got != "ok" {
		t.Errorf("after window: %q, want ok", got)
	}
}

func TestAuthFailuresKeyedOnPeerNotForwardingHeaders(t *testing.T) {
	srv := testServerWithDevCredential(t, "alice", "secret123")
	for i := range authFailureLimit + 1 {
		req := httptest.NewRequest("GET", "/rest/ping?f=json&u=alice&p=wrong", nil)
		spoofed := fmt.Sprintf("203.0.113.%d", i)
		req.Header.Set("X-Forwarded-For", spoofed)
		req.Header.Set("X-Real-IP", spoofed)
		req.Header.Set("Forwarded", "for="+spoofed)
		srv.Handler().ServeHTTP(httptest.NewRecorder(), req)
	}
	if got := authMessage(t, srv, "u=alice&p=secret123"); got != "too many failed attempts" {
		t.Errorf("got %q, want limited", got)
	}
}

func TestAuthConcurrentGuessesCannotOutrunLimit(t *testing.T) {
	srv := testServerWithDevCredential(t, "alice", "secret123")
	var wg sync.WaitGroup
	var rejected atomic.Int32
	for range 5 * authFailureLimit {
		wg.Go(func() {
			req := httptest.NewRequest("GET", "/rest/ping?f=json&u=alice&p=wrong", nil)
			w := httptest.NewRecorder()
			srv.Handler().ServeHTTP(w, req)
			if strings.Contains(w.Body.String(), "wrong username or password") {
				rejected.Add(1)
			}
		})
	}
	wg.Wait()
	if got := rejected.Load(); got != int32(authFailureLimit) {
		t.Errorf("guesses answered = %d, want %d", got, authFailureLimit)
	}
}

func TestAuthMintedKeyFoundByDigest(t *testing.T) {
	srv := testServer(t, testServerOpts{encryptionKey: testEncryptionKey})
	req := httptest.NewRequest("POST", "/admin/credentials", strings.NewReader(`{"clientName":"app"}`))
	req.Header.Set("Remote-User", "alice")
	w := httptest.NewRecorder()
	srv.AdminHandler().ServeHTTP(w, req)
	var cred adminCredential
	if err := json.Unmarshal(w.Body.Bytes(), &cred); err != nil {
		t.Fatalf("mint: %v: %s", err, w.Body)
	}

	// Without a usable bcrypt hash only the digest can match.
	execSQL(t, srv, `UPDATE credential SET hashed_api_key = x'00'`)
	if got := authMessage(t, srv, "apiKey="+cred.Secret); got != "ok" {
		t.Errorf("minted key: %q, want ok", got)
	}

	execSQL(t, srv, `UPDATE credential SET expires_at = '2020-01-01T00:00:00'`)
	if got := authMessage(t, srv, "apiKey="+cred.Secret); got == "ok" {
		t.Error("expired key accepted")
	}
}

func TestEncryptDecryptPasswordRoundTrip(t *testing.T) {
	password := "test-password-123"
	encrypted, err := auth.EncryptPassword(testEncryptionKey, password)
	if err != nil {
		t.Fatalf("EncryptPassword: %v", err)
	}

	decrypted, err := auth.DecryptPassword(testEncryptionKey, encrypted)
	if err != nil {
		t.Fatalf("DecryptPassword: %v", err)
	}

	if decrypted != password {
		t.Errorf("round-trip failed: got %q, want %q", decrypted, password)
	}
}

func TestAuthLegacyPlaintextWrongPassword(t *testing.T) {
	srv := testServerWithAuth(t, "alice", "secret123")

	resp := getJSON(t, srv, "/rest/ping?u=alice&p=wrongpassword")
	if resp["status"] != "failed" {
		t.Errorf("expected failed status for wrong plaintext password")
	}
	apiErr, ok := resp["error"].(map[string]any)
	if !ok {
		t.Fatalf("missing error in response")
	}
	if apiErr["code"].(float64) != 40 {
		t.Errorf("error code = %v, want 40", apiErr["code"])
	}
}

func TestAuthLegacyHexMalformed(t *testing.T) {
	srv := testServerWithAuth(t, "alice", "secret123")

	resp := getJSON(t, srv, "/rest/ping?u=alice&p=enc:ZZZZ")
	if resp["status"] != "failed" {
		t.Errorf("expected failed status for malformed hex password")
	}
	apiErr, ok := resp["error"].(map[string]any)
	if !ok {
		t.Fatalf("missing error in response")
	}
	if apiErr["code"].(float64) != 40 {
		t.Errorf("error code = %v, want 40", apiErr["code"])
	}
}

// --- apiKey auth tests ---

func TestAuthAPIKeySuccess(t *testing.T) {
	srv := testServer(t, testServerOpts{encryptionKey: testEncryptionKey})
	password := "my-api-key-secret"
	seedCredential(t, srv, "alice", password, false)

	resp := getJSON(t, srv, "/rest/ping?apiKey="+password)
	if resp["status"] != "ok" {
		t.Errorf("status = %v, want ok", resp["status"])
	}
}

func TestAuthAPIKeyWrongKey(t *testing.T) {
	srv := testServer(t, testServerOpts{encryptionKey: testEncryptionKey})
	seedCredential(t, srv, "alice", "correct-key", false)

	resp := getJSON(t, srv, "/rest/ping?apiKey=wrong-key")
	if resp["status"] != "failed" {
		t.Errorf("expected failed for wrong apiKey")
	}
	apiErr := resp["error"].(map[string]any)
	if apiErr["code"].(float64) != 40 {
		t.Errorf("error code = %v, want 40", apiErr["code"])
	}
}

func TestAuthAPIKeyExpired(t *testing.T) {
	srv := testServer(t, testServerOpts{encryptionKey: testEncryptionKey})
	seedCredential(t, srv, "alice", "my-key", false)

	conn, put, err := srv.db.WriteConn()
	if err != nil {
		t.Fatalf("WriteConn: %v", err)
	}
	err = sqlitex.ExecuteTransient(conn,
		`UPDATE credential SET expires_at = '2020-01-01T00:00:00' WHERE user_id = (SELECT id FROM user WHERE name = 'alice')`, nil)
	put()
	if err != nil {
		t.Fatalf("update credential: %v", err)
	}

	resp := getJSON(t, srv, "/rest/ping?apiKey=my-key")
	if resp["status"] != "failed" {
		t.Errorf("expected failed for expired apiKey credential")
	}
}

func TestAuthAPIKeyNoUsernameRequired(t *testing.T) {
	srv := testServer(t, testServerOpts{encryptionKey: testEncryptionKey})
	seedCredential(t, srv, "alice", "my-api-key", false)

	// apiKey auth should work without u= param
	resp := getJSON(t, srv, "/rest/ping?apiKey=my-api-key")
	if resp["status"] != "ok" {
		t.Errorf("status = %v, want ok (apiKey should not require u=)", resp["status"])
	}
}

func TestAuthMultiCredentialSameUser(t *testing.T) {
	srv := testServer(t, testServerOpts{encryptionKey: testEncryptionKey})
	seedCredential(t, srv, "alice", "key-for-phone", true)
	seedCredential(t, srv, "alice", "key-for-desktop", true)

	// Both should work via token auth
	salt := "s1"
	token1 := md5Hex("key-for-phone" + salt)
	resp := getJSON(t, srv, fmt.Sprintf("/rest/ping?u=alice&t=%s&s=%s", token1, salt))
	if resp["status"] != "ok" {
		t.Errorf("first credential: status = %v, want ok", resp["status"])
	}

	token2 := md5Hex("key-for-desktop" + salt)
	resp = getJSON(t, srv, fmt.Sprintf("/rest/ping?u=alice&t=%s&s=%s", token2, salt))
	if resp["status"] != "ok" {
		t.Errorf("second credential: status = %v, want ok", resp["status"])
	}

	// Both should also work via apiKey
	resp = getJSON(t, srv, "/rest/ping?apiKey=key-for-phone")
	if resp["status"] != "ok" {
		t.Errorf("apiKey first: status = %v, want ok", resp["status"])
	}
	resp = getJSON(t, srv, "/rest/ping?apiKey=key-for-desktop")
	if resp["status"] != "ok" {
		t.Errorf("apiKey second: status = %v, want ok", resp["status"])
	}
}

func TestAuthExpiredAmongMultiple(t *testing.T) {
	srv := testServer(t, testServerOpts{encryptionKey: testEncryptionKey})
	seedCredential(t, srv, "alice", "expired-key", true)
	seedCredential(t, srv, "alice", "valid-key", true)

	// Expire the first credential
	conn, put, err := srv.db.WriteConn()
	if err != nil {
		t.Fatalf("WriteConn: %v", err)
	}
	err = sqlitex.ExecuteTransient(conn,
		`UPDATE credential SET expires_at = '2020-01-01T00:00:00'
		 WHERE user_id = (SELECT id FROM user WHERE name = 'alice') AND id = (SELECT id FROM credential WHERE user_id = (SELECT id FROM user WHERE name = 'alice') LIMIT 1)`, nil)
	put()
	if err != nil {
		t.Fatalf("update: %v", err)
	}

	// Valid key should still work
	salt := "s1"
	token := md5Hex("valid-key" + salt)
	resp := getJSON(t, srv, fmt.Sprintf("/rest/ping?u=alice&t=%s&s=%s", token, salt))
	if resp["status"] != "ok" {
		t.Errorf("valid key among mixed: status = %v, want ok", resp["status"])
	}
}

func TestAuthAPIKeyCacheHit(t *testing.T) {
	srv := testServer(t, testServerOpts{encryptionKey: testEncryptionKey})
	seedCredential(t, srv, "alice", "cached-key", false)

	// First request — populates cache via bcrypt scan.
	resp := getJSON(t, srv, "/rest/ping?apiKey=cached-key")
	if resp["status"] != "ok" {
		t.Fatalf("first request: status = %v, want ok", resp["status"])
	}

	// Second request — served from cache (same key, no bcrypt).
	resp = getJSON(t, srv, "/rest/ping?apiKey=cached-key")
	if resp["status"] != "ok" {
		t.Errorf("cached request: status = %v, want ok", resp["status"])
	}
}

func TestAuthAPIKeyCacheInvalidatedOnDelete(t *testing.T) {
	srv := testServer(t, testServerOpts{encryptionKey: testEncryptionKey})
	credID := seedCredential(t, srv, "alice", "delete-me-key", false)

	// Authenticate to populate cache.
	resp := getJSON(t, srv, "/rest/ping?apiKey=delete-me-key")
	if resp["status"] != "ok" {
		t.Fatalf("initial auth: status = %v, want ok", resp["status"])
	}

	// Delete credential via admin handler.
	req := httptest.NewRequest("DELETE", "/admin/credentials/"+credID, nil)
	req.Header.Set("Remote-User", "alice")
	w := httptest.NewRecorder()
	srv.AdminHandler().ServeHTTP(w, req)
	if w.Code != http.StatusNoContent {
		t.Fatalf("delete credential: status %d, want 204", w.Code)
	}

	// Re-authenticate — should fail (cache was flushed, credential gone).
	resp = getJSON(t, srv, "/rest/ping?apiKey=delete-me-key")
	if resp["status"] != "failed" {
		t.Errorf("post-delete auth: status = %v, want failed", resp["status"])
	}
	apiErr := resp["error"].(map[string]any)
	if apiErr["code"].(float64) != 40 {
		t.Errorf("error code = %v, want 40", apiErr["code"])
	}
}

func TestAuthAllCredentialsExpired(t *testing.T) {
	srv := testServer(t, testServerOpts{encryptionKey: testEncryptionKey})
	seedCredential(t, srv, "alice", "key1", true)
	seedCredential(t, srv, "alice", "key2", true)

	conn, put, err := srv.db.WriteConn()
	if err != nil {
		t.Fatalf("WriteConn: %v", err)
	}
	err = sqlitex.ExecuteTransient(conn,
		`UPDATE credential SET expires_at = '2020-01-01T00:00:00' WHERE user_id = (SELECT id FROM user WHERE name = 'alice')`, nil)
	put()
	if err != nil {
		t.Fatalf("update: %v", err)
	}

	// Token auth should fail
	salt := "s1"
	token := md5Hex("key1" + salt)
	resp := getJSON(t, srv, fmt.Sprintf("/rest/ping?u=alice&t=%s&s=%s", token, salt))
	if resp["status"] != "failed" {
		t.Errorf("expected failed when all credentials expired")
	}

	// apiKey auth should also fail
	resp = getJSON(t, srv, "/rest/ping?apiKey=key1")
	if resp["status"] != "failed" {
		t.Errorf("expected failed for expired apiKey")
	}
}
