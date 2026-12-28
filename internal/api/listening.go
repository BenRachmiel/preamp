package api

import (
	"errors"
	"net/http"
	"strconv"
	"time"
	_ "time/tzdata" // zone names must resolve in the scratch image

	"zombiezen.com/go/sqlite"
	"zombiezen.com/go/sqlite/sqlitex"
)

const (
	playedAtLayout = "2006-01-02T15:04:05" // play_history.played_at, UTC
	topN           = 10
	maxTZMinutes   = 14 * 60
	allTimeSince   = "0000-01-01T00:00:00"
)

type listeningTotals struct {
	Plays   int `json:"plays"`
	Seconds int `json:"seconds"`
	Artists int `json:"artists"`
	Albums  int `json:"albums"`
	Songs   int `json:"songs"`
}

type seriesPoint struct {
	Bucket  string `json:"bucket"` // YYYY-MM-DD or YYYY-MM, in the caller's timezone
	Plays   int    `json:"plays"`
	Seconds int    `json:"seconds"`
}

type topArtist struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	AlbumID string `json:"albumId"` // their most-played album in the range, for artwork
	Plays   int    `json:"plays"`
	Seconds int    `json:"seconds"`
}

type topAlbum struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Artist  string `json:"artist"`
	Plays   int    `json:"plays"`
	Seconds int    `json:"seconds"`
}

type topSong struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Artist  string `json:"artist"`
	AlbumID string `json:"albumId"`
	Plays   int    `json:"plays"`
	Seconds int    `json:"seconds"`
}

type genreCount struct {
	Name  string `json:"name"`
	Plays int    `json:"plays"`
}

type listeningResponse struct {
	Range      string          `json:"range"`
	Bucket     string          `json:"bucket"` // "day" or "month"
	Totals     listeningTotals `json:"totals"`
	Series     []seriesPoint   `json:"series"`
	ByHour     []int           `json:"byHour"` // plays per local hour of day, 24 entries
	TopArtists []topArtist     `json:"topArtists"`
	TopAlbums  []topAlbum      `json:"topAlbums"`
	TopSongs   []topSong       `json:"topSongs"`
	Genres     []genreCount    `json:"genres"`
}

// whosePlays is the id of the user whose plays are asked for, or everyone. It is
// the caller's own unless an admin names another, or "all".
func whosePlays(r *http.Request) (int64, error) {
	p, err := requireUser(r)
	if err != nil {
		return 0, err
	}
	asked := r.URL.Query().Get("user")
	if asked == "" || asked == strconv.FormatInt(p.ID, 10) {
		return p.ID, nil
	}
	if !p.Admin {
		return 0, &apiError{http.StatusForbidden, "only an admin can see other users' plays"}
	}
	if asked == "all" {
		return everyone, nil
	}
	id, err := strconv.ParseInt(asked, 10, 64)
	if err != nil || id <= 0 {
		return 0, &apiError{http.StatusBadRequest, "user must be a user id or all"}
	}
	return id, nil
}

// handleListening aggregates plays for the stats page. Days and hours follow the caller's wall clock: zone is an
// IANA name such as Europe/Amsterdam, which follows daylight saving; without it,
// tz is a fixed offset in minutes east of UTC.
func (s *Server) handleListening(w http.ResponseWriter, r *http.Request) error {
	bad := func(msg string) error { return &apiError{http.StatusBadRequest, msg} }

	rng := r.URL.Query().Get("range")
	switch rng {
	case "7d", "30d", "90d", "1y", "all":
	default:
		return bad("range must be one of 7d, 30d, 90d, 1y, all")
	}
	tz := 0
	if v := r.URL.Query().Get("tz"); v != "" {
		var err error
		if tz, err = strconv.Atoi(v); err != nil || tz < -maxTZMinutes || tz > maxTZMinutes {
			return bad("tz must be minutes east of UTC between -840 and 840")
		}
	}
	loc := time.FixedZone("", tz*60)
	if zone := r.URL.Query().Get("zone"); zone != "" {
		var err error
		// "Local" would silently mean the server's zone.
		if loc, err = time.LoadLocation(zone); err != nil || zone == "Local" {
			return bad("zone must be an IANA time zone name")
		}
	}

	conn, put, err := s.db.ReadConn()
	if err != nil {
		return err
	}
	defer put()

	user, err := whosePlays(r)
	if err != nil {
		return err
	}
	today := dateOf(time.Now().In(loc))
	start, bucket, ok, err := listeningStart(conn, user, rng, today, loc)
	if err != nil {
		return err
	}
	since := allTimeSince
	if rng != "all" {
		since = startOfDay(start, loc).UTC().Format(playedAtLayout)
	}

	resp := listeningResponse{
		Range: rng, Bucket: bucket, ByHour: make([]int, 24),
		Series: []seriesPoint{}, TopArtists: []topArtist{}, TopAlbums: []topAlbum{}, TopSongs: []topSong{}, Genres: []genreCount{},
	}

	q := func(sql string, args []any, row func(*sqlite.Stmt)) {
		if err != nil {
			return
		}
		err = sqlitex.ExecuteTransient(conn, sql, &sqlitex.ExecOptions{
			Args:       args,
			ResultFunc: func(stmt *sqlite.Stmt) error { row(stmt); return nil },
		})
	}
	theirs, topTheirs := playedBy("ph", user), playedBy("ph2", user)
	from := `FROM play_history ph JOIN song s ON s.id = ph.song_id WHERE ` + theirs + ` AND ph.played_at >= ?`

	q(`SELECT COUNT(*), COALESCE(SUM(s.duration), 0), COUNT(DISTINCT s.artist_id), COUNT(DISTINCT s.album_id), COUNT(DISTINCT s.id) `+from,
		[]any{user, since}, func(st *sqlite.Stmt) {
			resp.Totals = listeningTotals{st.ColumnInt(0), st.ColumnInt(1), st.ColumnInt(2), st.ColumnInt(3), st.ColumnInt(4)}
		})

	counts := map[string]seriesPoint{}
	key := "2006-01-02"
	if bucket == "month" {
		key = "2006-01"
	}
	// Bucketed here rather than in SQL: each play needs its own UTC offset.
	var parseErr error
	q(`SELECT ph.played_at, s.duration `+from+` AND datetime(ph.played_at) IS NOT NULL`,
		[]any{user, since}, func(st *sqlite.Stmt) {
			at, err := time.Parse(playedAtLayout, st.ColumnText(0))
			if err != nil {
				parseErr = err
				return
			}
			at = at.In(loc)
			p := counts[at.Format(key)]
			counts[at.Format(key)] = seriesPoint{at.Format(key), p.Plays + 1, p.Seconds + st.ColumnInt(1)}
			resp.ByHour[at.Hour()]++
		})

	// The album is looked up for the artists that are kept only: it walks the range again each time
	q(`SELECT a.id, a.name, a.plays, a.secs,
	          (SELECT s2.album_id FROM play_history ph2 JOIN song s2 ON s2.id = ph2.song_id
	           WHERE s2.artist_id = a.id AND `+topTheirs+` AND ph2.played_at >= ?
	           GROUP BY s2.album_id ORDER BY COUNT(*) DESC, s2.album_id LIMIT 1) top_album
	   FROM (SELECT a.id, a.name, COUNT(*) plays, COALESCE(SUM(s.duration), 0) secs
	         FROM play_history ph JOIN song s ON s.id = ph.song_id JOIN artist a ON a.id = s.artist_id
	         WHERE `+theirs+` AND ph.played_at >= ? GROUP BY a.id ORDER BY plays DESC, secs DESC, a.name LIMIT ?) a
	   ORDER BY a.plays DESC, a.secs DESC, a.name`,
		[]any{user, since, user, since, topN}, func(st *sqlite.Stmt) {
			resp.TopArtists = append(resp.TopArtists, topArtist{st.ColumnText(0), st.ColumnText(1), st.ColumnText(4), st.ColumnInt(2), st.ColumnInt(3)})
		})

	q(`SELECT al.id, al.name, a.name, COUNT(*) plays, COALESCE(SUM(s.duration), 0) secs
	   FROM play_history ph JOIN song s ON s.id = ph.song_id JOIN album al ON al.id = s.album_id JOIN artist a ON a.id = al.artist_id
	   WHERE `+theirs+` AND ph.played_at >= ? GROUP BY al.id ORDER BY plays DESC, secs DESC, al.name LIMIT ?`,
		[]any{user, since, topN}, func(st *sqlite.Stmt) {
			resp.TopAlbums = append(resp.TopAlbums, topAlbum{st.ColumnText(0), st.ColumnText(1), st.ColumnText(2), st.ColumnInt(3), st.ColumnInt(4)})
		})

	q(`SELECT s.id, s.title, a.name, s.album_id, COUNT(*) plays, COALESCE(SUM(s.duration), 0) secs
	   FROM play_history ph JOIN song s ON s.id = ph.song_id JOIN artist a ON a.id = s.artist_id
	   WHERE `+theirs+` AND ph.played_at >= ? GROUP BY s.id ORDER BY plays DESC, secs DESC, s.title LIMIT ?`,
		[]any{user, since, topN}, func(st *sqlite.Stmt) {
			resp.TopSongs = append(resp.TopSongs, topSong{st.ColumnText(0), st.ColumnText(1), st.ColumnText(2), st.ColumnText(3), st.ColumnInt(4), st.ColumnInt(5)})
		})

	q(`SELECT COALESCE(NULLIF(s.genre, ''), 'Unknown') g, COUNT(*) plays `+from+` GROUP BY g ORDER BY plays DESC, g LIMIT ?`,
		[]any{user, since, topN}, func(st *sqlite.Stmt) {
			resp.Genres = append(resp.Genres, genreCount{st.ColumnText(0), st.ColumnInt(1)})
		})

	if err = errors.Join(err, parseErr); err != nil {
		return err
	}

	if ok { // zero-fill so charts get a continuous axis
		step := func(t time.Time) time.Time { return t.AddDate(0, 0, 1) }
		if bucket == "month" {
			step = func(t time.Time) time.Time { return t.AddDate(0, 1, 0) }
		}
		for cur := start; !cur.After(today); cur = step(cur) {
			k := cur.Format(key)
			p, found := counts[k]
			if !found {
				p = seriesPoint{Bucket: k}
			}
			resp.Series = append(resp.Series, p)
		}
	}
	writeJSON(w, http.StatusOK, resp)
	return nil
}

// dateOf returns t's calendar date as midnight UTC. Calendar arithmetic is done
// on these, free of the gaps and repeats of a zone with daylight saving.
func dateOf(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}

// startOfDay returns the first instant of date in loc.
func startOfDay(date time.Time, loc *time.Location) time.Time {
	t := time.Date(date.Year(), date.Month(), date.Day(), 0, 0, 0, 0, loc)
	if t.Day() != date.Day() { // midnight was skipped by a clock change
		t = t.Add(time.Hour)
	}
	return t
}

// everyone stands for all users where a user id is expected; ids start at 1.
const everyone int64 = 0

// playedBy is the condition that narrows table to the plays of user. It takes the
// user id as its argument either way, and leaves the user's index usable.
func playedBy(table string, user int64) string {
	if user == everyone {
		return "? = 0"
	}
	return table + ".user_id = ?"
}

// listeningStart returns the first bucket's date and the bucket size.
// ok is false only for range=all when there are no plays yet.
func listeningStart(conn *sqlite.Conn, userID int64, rng string, today time.Time, loc *time.Location) (start time.Time, bucket string, ok bool, err error) {
	switch rng {
	case "7d", "30d", "90d":
		days, _ := strconv.Atoi(rng[:len(rng)-1])
		return today.AddDate(0, 0, 1-days), "day", true, nil
	case "1y":
		return time.Date(today.Year(), today.Month()-11, 1, 0, 0, 0, 0, time.UTC), "month", true, nil
	}
	var first string
	err = sqlitex.ExecuteTransient(conn, `SELECT COALESCE(MIN(ph.played_at), '') FROM play_history ph JOIN song s ON s.id = ph.song_id
		WHERE `+playedBy("ph", userID)+` AND datetime(ph.played_at) IS NOT NULL`,
		&sqlitex.ExecOptions{Args: []any{userID}, ResultFunc: func(st *sqlite.Stmt) error { first = st.ColumnText(0); return nil }})
	if err != nil || first == "" {
		return time.Time{}, "month", false, err
	}
	t, err := time.Parse(playedAtLayout, first)
	t = t.In(loc)
	return time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC), "month", err == nil, err
}
