package listenbrainz

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"zombiezen.com/go/sqlite/sqlitex"

	"github.com/BenRachmiel/preamp/internal/db"
)

const testToken = "lb-test-token"

type submitted struct {
	ListenType string `json:"listen_type"`
	Payload    []struct {
		ListenedAt    int64 `json:"listened_at"`
		TrackMetadata struct {
			ArtistName     string         `json:"artist_name"`
			TrackName      string         `json:"track_name"`
			ReleaseName    string         `json:"release_name"`
			AdditionalInfo map[string]any `json:"additional_info"`
		} `json:"track_metadata"`
	} `json:"payload"`
}

// fakeLB records submissions; handler decides the response per request.
type fakeLB struct {
	mu       sync.Mutex
	requests []submitted
	auth     []string
	respond  func(n int, s submitted) (status int, header http.Header, body string)
	srv      *httptest.Server
}

func newFakeLB(t *testing.T, respond func(n int, s submitted) (int, http.Header, string)) *fakeLB {
	t.Helper()
	f := &fakeLB{respond: respond}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/1/submit-listens" || r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		raw, _ := io.ReadAll(r.Body)
		var s submitted
		if err := json.Unmarshal(raw, &s); err != nil {
			t.Errorf("bad json from forwarder: %v\n%s", err, raw)
		}
		f.mu.Lock()
		f.requests = append(f.requests, s)
		f.auth = append(f.auth, r.Header.Get("Authorization"))
		n := len(f.requests)
		f.mu.Unlock()
		status, hdr, body := 200, http.Header{}, `{"status":"ok"}`
		if f.respond != nil {
			status, hdr, body = f.respond(n, s)
		}
		for k, v := range hdr {
			w.Header()[k] = v
		}
		w.WriteHeader(status)
		io.WriteString(w, body)
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeLB) count() int { f.mu.Lock(); defer f.mu.Unlock(); return len(f.requests) }

func newForwarder(t *testing.T, lb *fakeLB, user string) (*Forwarder, *db.DB) {
	t.Helper()
	database, err := db.Open(t.TempDir() + "/test.db")
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { database.Close() })
	exec(t, database,
		`INSERT INTO artist (id, name) VALUES ('art1', 'ABBA')`,
		`INSERT INTO album (id, artist_id, name) VALUES ('alb1', 'art1', 'Gold')`,
		`INSERT INTO song (id, album_id, artist_id, title, track, duration, suffix, content_type, path)
		 VALUES ('s1', 'alb1', 'art1', 'Dancing Queen', 1, 231, 'mp3', 'audio/mpeg', '/a.mp3'),
		        ('s2', 'alb1', 'art1', 'Waterloo', 2, 249, 'mp3', 'audio/mpeg', '/b.mp3'),
		        ('s3', 'alb1', 'art1', 'Mamma Mia', 3, 215, 'mp3', 'audio/mpeg', '/c.mp3')`)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	return New(database, lb.srv.URL, testToken, user, log), database
}

func exec(t *testing.T, database *db.DB, stmts ...string) {
	t.Helper()
	conn, put, err := database.WriteConn()
	if err != nil {
		t.Fatalf("WriteConn: %v", err)
	}
	defer put()
	for _, s := range stmts {
		if err := sqlitex.ExecuteTransient(conn, s, nil); err != nil {
			t.Fatalf("exec %q: %v", s, err)
		}
	}
}

func addPlay(t *testing.T, database *db.DB, songID, user, at string) {
	t.Helper()
	u, err := database.SignIn(user, user, "", db.Access{})
	if err != nil {
		t.Fatalf("SignIn: %v", err)
	}
	exec(t, database, `INSERT INTO play_history (id, song_id, user_id, played_at) VALUES ('`+songID+user+at+`', '`+songID+`', `+strconv.FormatInt(u.ID, 10)+`, '`+at+`')`)
}

func TestFirstRunSkipsExistingBacklog(t *testing.T) {
	lb := newFakeLB(t, nil)
	f, database := newForwarder(t, lb, "")
	addPlay(t, database, "s1", "me", "2024-01-01T10:00:00")

	if err := f.Flush(context.Background()); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	if lb.count() != 0 {
		t.Fatalf("backlog was submitted (%d requests); first run must start from now", lb.count())
	}

	addPlay(t, database, "s2", "me", "2024-01-01T10:05:00")
	if err := f.Flush(context.Background()); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	if lb.count() != 1 || len(lb.requests[0].Payload) != 1 {
		t.Fatalf("want exactly the new play submitted, got %+v", lb.requests)
	}
}

func TestFlushSubmitsNewPlaysOnce(t *testing.T) {
	lb := newFakeLB(t, nil)
	f, database := newForwarder(t, lb, "")
	f.Flush(context.Background()) // establish cursor
	addPlay(t, database, "s1", "me", "2024-01-01T10:00:00")
	addPlay(t, database, "s2", "me", "2024-01-01T10:05:00")

	if err := f.Flush(context.Background()); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	if lb.count() != 1 {
		t.Fatalf("requests = %d, want 1 batch", lb.count())
	}
	if lb.auth[0] != "Token "+testToken {
		t.Errorf("Authorization = %q", lb.auth[0])
	}
	req := lb.requests[0]
	if req.ListenType != "import" || len(req.Payload) != 2 {
		t.Fatalf("listen_type=%q payload=%d, want import/2", req.ListenType, len(req.Payload))
	}
	l := req.Payload[0]
	wantAt := time.Date(2024, 1, 1, 10, 0, 0, 0, time.UTC).Unix()
	if l.ListenedAt != wantAt {
		t.Errorf("listened_at = %d, want %d", l.ListenedAt, wantAt)
	}
	m := l.TrackMetadata
	if m.ArtistName != "ABBA" || m.TrackName != "Dancing Queen" || m.ReleaseName != "Gold" {
		t.Errorf("metadata = %+v", m)
	}
	if m.AdditionalInfo["media_player"] != "preamp" || m.AdditionalInfo["duration_ms"] != float64(231000) || m.AdditionalInfo["tracknumber"] != float64(1) {
		t.Errorf("additional_info = %v", m.AdditionalInfo)
	}

	if err := f.Flush(context.Background()); err != nil || lb.count() != 1 {
		t.Fatalf("second flush resubmitted: err=%v requests=%d", err, lb.count())
	}
}

func TestFlushBatches(t *testing.T) {
	lb := newFakeLB(t, nil)
	f, database := newForwarder(t, lb, "")
	f.batch = 2
	f.Flush(context.Background())
	for _, at := range []string{"10:00:00", "10:01:00", "10:02:00", "10:03:00", "10:04:00"} {
		addPlay(t, database, "s1", "me", "2024-01-01T"+at)
	}
	if err := f.Flush(context.Background()); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	if lb.count() != 3 {
		t.Fatalf("requests = %d, want 3 (2+2+1)", lb.count())
	}
}

func TestServerErrorKeepsCursorForRetry(t *testing.T) {
	lb := newFakeLB(t, func(n int, _ submitted) (int, http.Header, string) {
		if n == 1 {
			return 503, nil, "down"
		}
		return 200, nil, `{"status":"ok"}`
	})
	f, database := newForwarder(t, lb, "")
	f.Flush(context.Background())
	addPlay(t, database, "s1", "me", "2024-01-01T10:00:00")

	if err := f.Flush(context.Background()); err == nil {
		t.Fatal("expected an error on 503")
	}
	if err := f.Flush(context.Background()); err != nil {
		t.Fatalf("retry Flush: %v", err)
	}
	if lb.count() != 2 || len(lb.requests[1].Payload) != 1 {
		t.Fatalf("listen not redelivered: %d requests", lb.count())
	}
	if err := f.Flush(context.Background()); err != nil || lb.count() != 2 {
		t.Fatalf("delivered listen was resent")
	}
}

func TestUnauthorizedKeepsCursor(t *testing.T) {
	lb := newFakeLB(t, func(n int, _ submitted) (int, http.Header, string) {
		return 401, nil, `{"code":401,"error":"Invalid authorization token."}`
	})
	f, database := newForwarder(t, lb, "")
	f.Flush(context.Background())
	addPlay(t, database, "s1", "me", "2024-01-01T10:00:00")

	err := f.Flush(context.Background())
	if !errors.Is(err, errUnauthorized) {
		t.Fatalf("err = %v, want errUnauthorized", err)
	}
	lb.respond = nil
	if err := f.Flush(context.Background()); err != nil || lb.count() != 2 {
		t.Fatalf("listen lost after 401: err=%v requests=%d", err, lb.count())
	}
}

func TestRateLimitReportsWait(t *testing.T) {
	lb := newFakeLB(t, func(int, submitted) (int, http.Header, string) {
		return 429, http.Header{"X-Ratelimit-Reset-In": {"7"}}, "slow down"
	})
	f, database := newForwarder(t, lb, "")
	f.Flush(context.Background())
	addPlay(t, database, "s1", "me", "2024-01-01T10:00:00")

	var rl *rateLimitError
	if err := f.Flush(context.Background()); !errors.As(err, &rl) || rl.wait != 7*time.Second {
		t.Fatalf("err = %v, want rateLimitError(7s)", err)
	}
}

func TestBadRequestIsolatesOffendingListen(t *testing.T) {
	lb := newFakeLB(t, func(_ int, s submitted) (int, http.Header, string) {
		for _, l := range s.Payload {
			if l.TrackMetadata.TrackName == "Waterloo" {
				return 400, nil, `{"code":400,"error":"bad listen"}`
			}
		}
		return 200, nil, `{"status":"ok"}`
	})
	f, database := newForwarder(t, lb, "")
	f.Flush(context.Background())
	addPlay(t, database, "s1", "me", "2024-01-01T10:00:00")
	addPlay(t, database, "s2", "me", "2024-01-01T10:05:00") // rejected by LB
	addPlay(t, database, "s3", "me", "2024-01-01T10:10:00")

	if err := f.Flush(context.Background()); err != nil {
		t.Fatalf("a rejected listen must not wedge the queue: %v", err)
	}
	delivered := map[string]bool{}
	for _, r := range lb.requests {
		if len(r.Payload) == 1 && r.Payload[0].TrackMetadata.TrackName != "Waterloo" {
			delivered[r.Payload[0].TrackMetadata.TrackName] = true
		}
	}
	if !delivered["Dancing Queen"] || !delivered["Mamma Mia"] {
		t.Fatalf("good listens not delivered individually: %v", delivered)
	}
	before := lb.count()
	if err := f.Flush(context.Background()); err != nil || lb.count() != before {
		t.Fatalf("rejected listen was retried forever")
	}
}

func TestUserFilter(t *testing.T) {
	lb := newFakeLB(t, nil)
	f, database := newForwarder(t, lb, "alice")
	f.Flush(context.Background())
	addPlay(t, database, "s1", "alice", "2024-01-01T10:00:00")
	addPlay(t, database, "s2", "bob", "2024-01-01T10:01:00")

	if err := f.Flush(context.Background()); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	if lb.count() != 1 || len(lb.requests[0].Payload) != 1 || lb.requests[0].Payload[0].TrackMetadata.TrackName != "Dancing Queen" {
		t.Fatalf("only alice's play should be forwarded, got %+v", lb.requests)
	}
}

func TestTokenNeverLogged(t *testing.T) {
	lb := newFakeLB(t, func(int, submitted) (int, http.Header, string) { return 500, nil, "boom" })
	database, _ := db.Open(t.TempDir() + "/t.db")
	t.Cleanup(func() { database.Close() })
	var sb strings.Builder
	f := New(database, lb.srv.URL, testToken, "", slog.New(slog.NewTextHandler(&sb, nil)))
	f.Flush(context.Background())
	exec(t, database, `INSERT INTO artist (id, name) VALUES ('a','A')`, `INSERT INTO album (id, artist_id, name) VALUES ('b','a','B')`,
		`INSERT INTO song (id, album_id, artist_id, title, duration, suffix, content_type, path) VALUES ('s','b','a','T',1,'mp3','audio/mpeg','/x')`)
	addPlay(t, database, "s", "me", "2024-01-01T10:00:00")
	err := f.Flush(context.Background())
	if err == nil || strings.Contains(err.Error(), testToken) || strings.Contains(sb.String(), testToken) {
		t.Fatalf("token leaked or no error: err=%v log=%q", err, sb.String())
	}
}

func TestRunStopsOnCancel(t *testing.T) {
	lb := newFakeLB(t, nil)
	f, _ := newForwarder(t, lb, "")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { f.Run(ctx); close(done) }()
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("Run did not return after cancel")
	}
}
