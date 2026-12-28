package api

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"zombiezen.com/go/sqlite/sqlitex"

	"github.com/BenRachmiel/preamp/internal/db"
)

// addPlayAt records a play of songID at the given instant, bypassing the scrobble handler.
func addPlayAt(t *testing.T, srv *Server, songID, user string, at time.Time) {
	t.Helper()
	owner := uid(t, srv, user)
	conn, put, err := srv.db.WriteConn()
	if err != nil {
		t.Fatalf("WriteConn: %v", err)
	}
	defer put()
	if err := sqlitex.ExecuteTransient(conn,
		`INSERT INTO play_history (id, song_id, user_id, played_at) VALUES (?, ?, ?, ?)`,
		&sqlitex.ExecOptions{Args: []any{db.NewID(), songID, owner, at.UTC().Format("2006-01-02T15:04:05")}}); err != nil {
		t.Fatalf("insert play: %v", err)
	}
}

func listening(t *testing.T, srv *Server, query string) listeningResponse {
	t.Helper()
	w := adminGet(t, srv, "/admin/listening?"+query, "alice")
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200\nbody: %s", w.Code, w.Body.String())
	}
	return decodeJSON[listeningResponse](t, w)
}

func TestListeningTotalsAndRankings(t *testing.T) {
	srv := testServer(t)
	seedData(t, srv)
	now := time.Now()
	for i := range 3 {
		addPlayAt(t, srv, "s1", "alice", now.Add(-2*time.Hour-time.Duration(i)*time.Second)) // Dancing Queen, Pop, 231 s
	}
	addPlayAt(t, srv, "s2", "alice", now.Add(-26*time.Hour)) // Waterloo, Pop, 249 s
	addPlayAt(t, srv, "s3", "alice", now.Add(-50*time.Hour)) // Buddy Holly, Rock, 300 s
	addPlayAt(t, srv, "s3", "alice", now.Add(-51*time.Hour))
	addPlayAt(t, srv, "s1", "alice", now.Add(-40*24*time.Hour)) // outside 7d

	r := listening(t, srv, "range=7d&tz=0")

	if r.Totals.Plays != 6 || r.Totals.Seconds != 3*231+249+2*300 || r.Totals.Artists != 2 || r.Totals.Albums != 2 || r.Totals.Songs != 3 {
		t.Errorf("totals = %+v", r.Totals)
	}
	if len(r.TopSongs) != 3 || r.TopSongs[0].Title != "Dancing Queen" || r.TopSongs[0].Plays != 3 || r.TopSongs[0].Artist != "ABBA" {
		t.Errorf("topSongs = %+v", r.TopSongs)
	}
	if len(r.TopArtists) != 2 || r.TopArtists[0].Name != "ABBA" || r.TopArtists[0].Plays != 4 || r.TopArtists[0].Seconds != 3*231+249 {
		t.Errorf("topArtists = %+v", r.TopArtists)
	}
	// Artists carry their most-played album so the UI can show artwork.
	if r.TopArtists[0].AlbumID != "alb1" || r.TopArtists[1].AlbumID != "alb2" {
		t.Errorf("topArtists albumIds = %q, %q; want alb1, alb2", r.TopArtists[0].AlbumID, r.TopArtists[1].AlbumID)
	}
	if len(r.TopAlbums) != 2 || r.TopAlbums[0].Name != "Gold" || r.TopAlbums[0].Artist != "ABBA" || r.TopAlbums[0].Plays != 4 {
		t.Errorf("topAlbums = %+v", r.TopAlbums)
	}
	if len(r.Genres) != 2 || r.Genres[0].Name != "Pop" || r.Genres[0].Plays != 4 || r.Genres[1].Name != "Rock" || r.Genres[1].Plays != 2 {
		t.Errorf("genres = %+v", r.Genres)
	}
}

func TestListeningCountsOnlyTheCallersPlays(t *testing.T) {
	srv := testServer(t)
	seedData(t, srv)
	now := time.Now()
	addPlayAt(t, srv, "s1", "alice", now.Add(-time.Hour))
	addPlayAt(t, srv, "s3", "bob", now.Add(-time.Hour))
	addPlayAt(t, srv, "s3", "bob", now.Add(-400*24*time.Hour)) // would stretch "all"

	for _, rng := range []string{"7d", "all"} {
		r := listening(t, srv, "range="+rng+"&tz=0")
		if r.Totals.Plays != 1 || len(r.TopSongs) != 1 || len(r.TopArtists) != 1 || len(r.TopAlbums) != 1 || len(r.Genres) != 1 {
			t.Errorf("range %s: %+v", rng, r)
		}
		if r.TopArtists[0].Name != "ABBA" || r.TopArtists[0].AlbumID != "alb1" {
			t.Errorf("range %s: topArtists = %+v", rng, r.TopArtists)
		}
	}
	if r := listening(t, srv, "range=all&tz=0"); len(r.Series) != 1 {
		t.Errorf("series starts before the caller's first play: %+v", r.Series)
	}
}

func TestListeningRangeBoundsPlays(t *testing.T) {
	srv := testServer(t)
	seedData(t, srv)
	now := time.Now()
	addPlayAt(t, srv, "s1", "alice", now.Add(-time.Hour))
	addPlayAt(t, srv, "s1", "alice", now.Add(-20*24*time.Hour))
	addPlayAt(t, srv, "s1", "alice", now.Add(-200*24*time.Hour))
	addPlayAt(t, srv, "s1", "alice", now.Add(-800*24*time.Hour))

	for rng, want := range map[string]int{"7d": 1, "30d": 2, "90d": 2, "1y": 3, "all": 4} {
		if got := listening(t, srv, "range="+rng).Totals.Plays; got != want {
			t.Errorf("range %s: plays = %d, want %d", rng, got, want)
		}
	}
}

func TestListeningDailySeriesIsZeroFilledInLocalTime(t *testing.T) {
	srv := testServer(t)
	seedData(t, srv)
	const tz = 120 // UTC+2
	now := time.Now()
	loc := time.FixedZone("", tz*60)
	// 3 days ago at 23:30 UTC is already the next local day at +2h.
	played := now.Add(-3 * 24 * time.Hour).UTC().Truncate(24 * time.Hour).Add(23*time.Hour + 30*time.Minute)
	if played.After(now) {
		played = played.Add(-24 * time.Hour)
	}
	addPlayAt(t, srv, "s1", "alice", played)

	r := listening(t, srv, fmt.Sprintf("range=7d&tz=%d", tz))

	if r.Bucket != "day" || len(r.Series) != 7 {
		t.Fatalf("bucket=%q series=%d, want day/7", r.Bucket, len(r.Series))
	}
	if last := now.In(loc).Format("2006-01-02"); r.Series[6].Bucket != last {
		t.Errorf("series must end today (local): got %s, want %s", r.Series[6].Bucket, last)
	}
	hit := played.In(loc).Format("2006-01-02")
	for _, p := range r.Series {
		want := 0
		if p.Bucket == hit {
			want = 1
		}
		if p.Plays != want {
			t.Errorf("bucket %s: plays = %d, want %d (play belongs to local day %s)", p.Bucket, p.Plays, want, hit)
		}
	}
}

func TestListeningMonthlySeries(t *testing.T) {
	srv := testServer(t)
	seedData(t, srv)
	now := time.Now().UTC()
	addPlayAt(t, srv, "s1", "alice", now.Add(-time.Hour))

	r := listening(t, srv, "range=1y&tz=0")
	if r.Bucket != "month" || len(r.Series) != 12 {
		t.Fatalf("bucket=%q series=%d, want month/12", r.Bucket, len(r.Series))
	}
	if r.Series[11].Bucket != now.Format("2006-01") || r.Series[11].Plays != 1 {
		t.Errorf("current month = %+v", r.Series[11])
	}

	// "all" starts at the first play's month.
	addPlayAt(t, srv, "s1", "alice", time.Date(now.Year(), now.Month()-3, 15, 12, 0, 0, 0, time.UTC)) // mid-month: immune to month-length overflow
	r = listening(t, srv, "range=all&tz=0")
	if len(r.Series) != 4 {
		t.Errorf("all-time series = %d buckets, want 4 (3 months ago .. now)", len(r.Series))
	}
}

func TestListeningHourOfDay(t *testing.T) {
	srv := testServer(t)
	seedData(t, srv)
	now := time.Now().UTC()
	at := time.Date(now.Year(), now.Month(), now.Day(), 22, 15, 0, 0, time.UTC).Add(-24 * time.Hour)
	addPlayAt(t, srv, "s1", "alice", at)

	utc := listening(t, srv, "range=7d&tz=0")
	if len(utc.ByHour) != 24 || utc.ByHour[22] != 1 {
		t.Errorf("tz=0 byHour = %v, want a play at 22", utc.ByHour)
	}
	local := listening(t, srv, "range=7d&tz=180") // UTC+3: 22:15 -> 01:15
	if local.ByHour[1] != 1 || local.ByHour[22] != 0 {
		t.Errorf("tz=180 byHour = %v, want a play at 1", local.ByHour)
	}
}

// A fixed offset puts plays on the other side of a DST change in the wrong hour and day.
func TestListeningZoneFollowsDaylightSaving(t *testing.T) {
	srv := testServer(t)
	seedData(t, srv)
	year := time.Now().Year() - 1
	// Amsterdam is UTC+1 in January and UTC+2 in July.
	addPlayAt(t, srv, "s1", "alice", time.Date(year, 1, 31, 22, 30, 0, 0, time.UTC)) // 23:30 on 31 January
	addPlayAt(t, srv, "s1", "alice", time.Date(year, 7, 31, 22, 30, 0, 0, time.UTC)) // 00:30 on 1 August

	for _, q := range []string{"range=all&zone=Europe/Amsterdam", "range=all&zone=Europe/Amsterdam&tz=0"} {
		r := listening(t, srv, q)
		if r.ByHour[23] != 1 || r.ByHour[0] != 1 {
			t.Errorf("%s: byHour = %v, want one play at 23 and one at 0", q, r.ByHour)
		}
		got := map[string]int{}
		for _, p := range r.Series {
			got[p.Bucket] = p.Plays
		}
		jan, aug := fmt.Sprintf("%d-01", year), fmt.Sprintf("%d-08", year)
		if r.Series[0].Bucket != jan || got[jan] != 1 || got[aug] != 1 {
			t.Errorf("%s: series = %+v", q, r.Series)
		}
	}
}

func TestListeningEmptyHistory(t *testing.T) {
	srv := testServer(t)
	seedData(t, srv)

	r := listening(t, srv, "range=30d")
	if r.Totals.Plays != 0 || len(r.Series) != 30 || len(r.ByHour) != 24 {
		t.Errorf("empty: totals=%+v series=%d byHour=%d", r.Totals, len(r.Series), len(r.ByHour))
	}
	if r.TopSongs == nil || r.TopArtists == nil || r.TopAlbums == nil || r.Genres == nil {
		t.Error("lists must be empty arrays, not null")
	}
	if all := listening(t, srv, "range=all"); len(all.Series) != 0 {
		t.Errorf("all-time with no plays: series = %d, want 0", len(all.Series))
	}
}

func TestListeningRejectsBadInput(t *testing.T) {
	srv := testServer(t)
	for _, q := range []string{"range=2d", "range=", "", "range=7d&tz=abc", "range=7d&tz=99999", "range=7d&zone=Mars/Olympus", "range=7d&zone=Local"} {
		if w := adminGet(t, srv, "/admin/listening?"+q, "alice"); w.Code != http.StatusBadRequest {
			t.Errorf("query %q: status = %d, want 400", q, w.Code)
		}
	}
}

func TestListeningRequiresAdminAuth(t *testing.T) {
	srv := testServer(t, testServerOpts{encryptionKey: testEncryptionKey})
	if w := adminGet(t, srv, "/admin/listening?range=7d", ""); w.Code != http.StatusUnauthorized {
		t.Errorf("status = %d, want 401", w.Code)
	}
}
