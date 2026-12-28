// Package listenbrainz forwards plays recorded in play_history to ListenBrainz.
//
// Delivery is at-least-once: a single-row cursor in SQLite marks the last
// forwarded play_history rowid and only advances after ListenBrainz accepts
// the batch, so restarts and outages lose nothing. ListenBrainz de-duplicates
// listens by (listened_at, track), which makes a retried batch harmless.
package listenbrainz

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"zombiezen.com/go/sqlite"
	"zombiezen.com/go/sqlite/sqlitex"

	"github.com/BenRachmiel/preamp/internal/db"
)

const (
	flushInterval  = 30 * time.Second
	maxBackoff     = 10 * time.Minute
	requestTimeout = 15 * time.Second
	batchSize      = 100 // ListenBrainz accepts up to 1000 listens per request
	clientName     = "preamp"
	timeLayout     = "2006-01-02T15:04:05" // play_history.played_at, UTC
)

var errUnauthorized = errors.New("listenbrainz: token rejected (401)")

type rateLimitError struct{ wait time.Duration }

func (e *rateLimitError) Error() string {
	return fmt.Sprintf("listenbrainz: rate limited, retry in %s", e.wait)
}

type badRequestError struct{ body string }

func (e *badRequestError) Error() string { return "listenbrainz: listen rejected (400): " + e.body }

type Forwarder struct {
	db     *db.DB
	url    string
	token  string
	user   string // forward only this user's plays; empty = everyone
	client *http.Client
	log    *slog.Logger
	batch  int
}

func New(database *db.DB, baseURL, token, user string, log *slog.Logger) *Forwarder {
	return &Forwarder{
		db: database, url: baseURL, token: token, user: user, log: log,
		client: &http.Client{Timeout: requestTimeout}, batch: batchSize,
	}
}

type play struct {
	rowid                int64
	playedAt             string
	title, album, artist string
	durationSec, trackNo int
}

// Run flushes on an interval until ctx is cancelled, backing off on errors.
func (f *Forwarder) Run(ctx context.Context) {
	wait := time.Duration(0)
	backoff := time.Duration(0)
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		err := f.Flush(ctx)
		switch {
		case err == nil:
			backoff, wait = 0, flushInterval
			continue
		case ctx.Err() != nil:
			return
		}
		var rl *rateLimitError
		if errors.As(err, &rl) {
			wait = min(rl.wait, maxBackoff)
		} else {
			backoff = min(max(backoff*2, flushInterval), maxBackoff)
			wait = backoff
		}
		f.log.Error("listenbrainz forward failed", "err", err, "retry_in", wait)
	}
}

// Flush forwards every play after the cursor. On the very first run the
// cursor is set to the newest existing play, so enabling forwarding never
// replays history.
func (f *Forwarder) Flush(ctx context.Context) error {
	cursor, ok, err := f.cursor()
	if err != nil {
		return err
	}
	if !ok {
		if cursor, err = f.newestRowid(); err != nil {
			return err
		}
		f.log.Info("listenbrainz forwarding enabled", "starting_after_rowid", cursor)
		return f.setCursor(cursor)
	}
	for {
		plays, err := f.pending(cursor)
		if err != nil {
			return err
		}
		if len(plays) == 0 {
			return nil
		}
		if err := f.send(ctx, plays); err != nil {
			return err
		}
		cursor = plays[len(plays)-1].rowid
		if err := f.setCursor(cursor); err != nil {
			return err
		}
	}
}

// send submits a batch. A 400 means ListenBrainz rejected something in it, so
// retry one by one and drop only the rejected listens rather than wedging the queue.
func (f *Forwarder) send(ctx context.Context, plays []play) error {
	err := f.submit(ctx, plays)
	var bad *badRequestError
	if !errors.As(err, &bad) {
		return err
	}
	if len(plays) == 1 {
		f.log.Warn("listenbrainz rejected a listen, skipping", "rowid", plays[0].rowid, "track", plays[0].title, "err", err)
		return nil
	}
	for i := range plays {
		if err := f.send(ctx, plays[i:i+1]); err != nil {
			return err
		}
	}
	return nil
}

type additionalInfo struct {
	MediaPlayer      string `json:"media_player"`
	SubmissionClient string `json:"submission_client"`
	DurationMs       int    `json:"duration_ms,omitempty"`
	TrackNumber      int    `json:"tracknumber,omitempty"`
}

type trackMetadata struct {
	ArtistName     string         `json:"artist_name"`
	TrackName      string         `json:"track_name"`
	ReleaseName    string         `json:"release_name,omitempty"`
	AdditionalInfo additionalInfo `json:"additional_info"`
}

type listen struct {
	ListenedAt    int64         `json:"listened_at"`
	TrackMetadata trackMetadata `json:"track_metadata"`
}

func (f *Forwarder) submit(ctx context.Context, plays []play) error {
	payload := make([]listen, 0, len(plays))
	for _, p := range plays {
		at, err := time.ParseInLocation(timeLayout, p.playedAt, time.UTC)
		if err != nil {
			f.log.Warn("skipping play with unparseable time", "rowid", p.rowid, "played_at", p.playedAt)
			continue
		}
		payload = append(payload, listen{ListenedAt: at.Unix(), TrackMetadata: trackMetadata{
			ArtistName: p.artist, TrackName: p.title, ReleaseName: p.album,
			AdditionalInfo: additionalInfo{MediaPlayer: clientName, SubmissionClient: clientName, DurationMs: p.durationSec * 1000, TrackNumber: p.trackNo},
		}})
	}
	if len(payload) == 0 {
		return nil
	}
	body, err := json.Marshal(map[string]any{"listen_type": "import", "payload": payload})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, f.url+"/1/submit-listens", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Token "+f.token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", clientName)

	resp, err := f.client.Do(req)
	if err != nil {
		return fmt.Errorf("listenbrainz: %w", err)
	}
	defer resp.Body.Close()
	msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))

	switch {
	case resp.StatusCode/100 == 2:
		return nil
	case resp.StatusCode == http.StatusUnauthorized:
		return errUnauthorized
	case resp.StatusCode == http.StatusBadRequest:
		return &badRequestError{body: string(msg)}
	case resp.StatusCode == http.StatusTooManyRequests:
		secs, _ := strconv.Atoi(resp.Header.Get("X-RateLimit-Reset-In"))
		return &rateLimitError{wait: max(time.Duration(secs)*time.Second, time.Second)}
	default:
		return fmt.Errorf("listenbrainz: HTTP %d: %s", resp.StatusCode, msg)
	}
}

func (f *Forwarder) cursor() (rowid int64, ok bool, err error) {
	conn, put, err := f.db.ReadConn()
	if err != nil {
		return 0, false, err
	}
	defer put()
	err = sqlitex.ExecuteTransient(conn, `SELECT last_rowid FROM listenbrainz_cursor WHERE id = 1`, &sqlitex.ExecOptions{
		ResultFunc: func(stmt *sqlite.Stmt) error { rowid, ok = stmt.ColumnInt64(0), true; return nil },
	})
	return rowid, ok, err
}

func (f *Forwarder) newestRowid() (rowid int64, err error) {
	conn, put, err := f.db.ReadConn()
	if err != nil {
		return 0, err
	}
	defer put()
	err = sqlitex.ExecuteTransient(conn, `SELECT COALESCE(MAX(rowid), 0) FROM play_history`, &sqlitex.ExecOptions{
		ResultFunc: func(stmt *sqlite.Stmt) error { rowid = stmt.ColumnInt64(0); return nil },
	})
	return rowid, err
}

func (f *Forwarder) setCursor(rowid int64) error {
	conn, put, err := f.db.WriteConn()
	if err != nil {
		return err
	}
	defer put()
	return sqlitex.ExecuteTransient(conn,
		`INSERT INTO listenbrainz_cursor (id, last_rowid) VALUES (1, ?)
		 ON CONFLICT(id) DO UPDATE SET last_rowid = excluded.last_rowid`,
		&sqlitex.ExecOptions{Args: []any{rowid}})
}

func (f *Forwarder) pending(after int64) ([]play, error) {
	conn, put, err := f.db.ReadConn()
	if err != nil {
		return nil, err
	}
	defer put()
	var plays []play
	err = sqlitex.ExecuteTransient(conn,
		`SELECT ph.rowid, ph.played_at, s.title, al.name, a.name, s.duration, COALESCE(s.track, 0)
		 FROM play_history ph
		 JOIN song s ON s.id = ph.song_id
		 JOIN album al ON al.id = s.album_id
		 JOIN artist a ON a.id = s.artist_id
		 WHERE ph.rowid > ? AND (? = '' OR ph.user_id = (SELECT id FROM user WHERE subject = ?))
		 ORDER BY ph.rowid
		 LIMIT ?`,
		&sqlitex.ExecOptions{
			Args: []any{after, f.user, f.user, f.batch},
			ResultFunc: func(stmt *sqlite.Stmt) error {
				plays = append(plays, play{
					rowid: stmt.ColumnInt64(0), playedAt: stmt.ColumnText(1), title: stmt.ColumnText(2),
					album: stmt.ColumnText(3), artist: stmt.ColumnText(4), durationSec: stmt.ColumnInt(5), trackNo: stmt.ColumnInt(6),
				})
				return nil
			},
		})
	return plays, err
}
