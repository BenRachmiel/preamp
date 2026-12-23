package api

import (
	"fmt"
	"net/http"
	"strconv"
	"time"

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

// handleListening aggregates play_history for the stats page. Plays from every
// user are included. tz is the caller's offset in minutes east of UTC, so days
// and hours line up with their wall clock.
func (s *Server) handleListening(w http.ResponseWriter, r *http.Request) {
	bad := func(msg string) { writeJSON(w, http.StatusBadRequest, map[string]string{"error": msg}) }

	rng := r.URL.Query().Get("range")
	switch rng {
	case "7d", "30d", "90d", "1y", "all":
	default:
		bad("range must be one of 7d, 30d, 90d, 1y, all")
		return
	}
	tz := 0
	if v := r.URL.Query().Get("tz"); v != "" {
		var err error
		if tz, err = strconv.Atoi(v); err != nil || tz < -maxTZMinutes || tz > maxTZMinutes {
			bad("tz must be minutes east of UTC between -840 and 840")
			return
		}
	}
	loc := time.FixedZone("", tz*60)
	modifier := fmt.Sprintf("%+d minutes", tz)

	conn, put, err := s.db.ReadConn()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "database error"})
		return
	}
	defer put()

	start, bucket, ok, err := listeningStart(conn, rng, time.Now().In(loc), loc, modifier)
	if err != nil {
		s.log.Error("listening window", "err", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "database error"})
		return
	}
	since := allTimeSince
	if rng != "all" {
		since = start.UTC().Format(playedAtLayout)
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
	const from = `FROM play_history ph JOIN song s ON s.id = ph.song_id WHERE ph.played_at >= ?`

	q(`SELECT COUNT(*), COALESCE(SUM(s.duration), 0), COUNT(DISTINCT s.artist_id), COUNT(DISTINCT s.album_id), COUNT(DISTINCT s.id) `+from,
		[]any{since}, func(st *sqlite.Stmt) {
			resp.Totals = listeningTotals{st.ColumnInt(0), st.ColumnInt(1), st.ColumnInt(2), st.ColumnInt(3), st.ColumnInt(4)}
		})

	counts := map[string]seriesPoint{}
	bucketFmt := "%Y-%m-%d"
	if bucket == "month" {
		bucketFmt = "%Y-%m"
	}
	q(`SELECT strftime(?, ph.played_at, ?) b, COUNT(*), COALESCE(SUM(s.duration), 0) `+from+` GROUP BY b`,
		[]any{bucketFmt, modifier, since}, func(st *sqlite.Stmt) {
			counts[st.ColumnText(0)] = seriesPoint{st.ColumnText(0), st.ColumnInt(1), st.ColumnInt(2)}
		})

	q(`SELECT CAST(strftime('%H', ph.played_at, ?) AS INTEGER), COUNT(*) `+from+` GROUP BY 1`,
		[]any{modifier, since}, func(st *sqlite.Stmt) { resp.ByHour[st.ColumnInt(0)] = st.ColumnInt(1) })

	q(`SELECT a.id, a.name, COUNT(*) plays, COALESCE(SUM(s.duration), 0) secs,
	          (SELECT s2.album_id FROM play_history ph2 JOIN song s2 ON s2.id = ph2.song_id
	           WHERE s2.artist_id = a.id AND ph2.played_at >= ?
	           GROUP BY s2.album_id ORDER BY COUNT(*) DESC, s2.album_id LIMIT 1) top_album
	   FROM play_history ph JOIN song s ON s.id = ph.song_id JOIN artist a ON a.id = s.artist_id
	   WHERE ph.played_at >= ? GROUP BY a.id ORDER BY plays DESC, secs DESC, a.name LIMIT ?`,
		[]any{since, since, topN}, func(st *sqlite.Stmt) {
			resp.TopArtists = append(resp.TopArtists, topArtist{st.ColumnText(0), st.ColumnText(1), st.ColumnText(4), st.ColumnInt(2), st.ColumnInt(3)})
		})

	q(`SELECT al.id, al.name, a.name, COUNT(*) plays, COALESCE(SUM(s.duration), 0) secs
	   FROM play_history ph JOIN song s ON s.id = ph.song_id JOIN album al ON al.id = s.album_id JOIN artist a ON a.id = al.artist_id
	   WHERE ph.played_at >= ? GROUP BY al.id ORDER BY plays DESC, secs DESC, al.name LIMIT ?`,
		[]any{since, topN}, func(st *sqlite.Stmt) {
			resp.TopAlbums = append(resp.TopAlbums, topAlbum{st.ColumnText(0), st.ColumnText(1), st.ColumnText(2), st.ColumnInt(3), st.ColumnInt(4)})
		})

	q(`SELECT s.id, s.title, a.name, s.album_id, COUNT(*) plays, COALESCE(SUM(s.duration), 0) secs
	   FROM play_history ph JOIN song s ON s.id = ph.song_id JOIN artist a ON a.id = s.artist_id
	   WHERE ph.played_at >= ? GROUP BY s.id ORDER BY plays DESC, secs DESC, s.title LIMIT ?`,
		[]any{since, topN}, func(st *sqlite.Stmt) {
			resp.TopSongs = append(resp.TopSongs, topSong{st.ColumnText(0), st.ColumnText(1), st.ColumnText(2), st.ColumnText(3), st.ColumnInt(4), st.ColumnInt(5)})
		})

	q(`SELECT COALESCE(NULLIF(s.genre, ''), 'Unknown') g, COUNT(*) plays `+from+` GROUP BY g ORDER BY plays DESC, g LIMIT ?`,
		[]any{since, topN}, func(st *sqlite.Stmt) {
			resp.Genres = append(resp.Genres, genreCount{st.ColumnText(0), st.ColumnInt(1)})
		})

	if err != nil {
		s.log.Error("listening query", "err", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "database error"})
		return
	}

	if ok { // zero-fill so charts get a continuous axis
		step := func(t time.Time) time.Time { return t.AddDate(0, 0, 1) }
		key := "2006-01-02"
		if bucket == "month" {
			step, key = func(t time.Time) time.Time { return t.AddDate(0, 1, 0) }, "2006-01"
		}
		for cur, end := start, time.Now().In(loc); !cur.After(end); cur = step(cur) {
			k := cur.Format(key)
			p, found := counts[k]
			if !found {
				p = seriesPoint{Bucket: k}
			}
			resp.Series = append(resp.Series, p)
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

// listeningStart returns the first bucket's start (in the caller's timezone) and the bucket size.
// ok is false only for range=all when there are no plays yet.
func listeningStart(conn *sqlite.Conn, rng string, local time.Time, loc *time.Location, modifier string) (start time.Time, bucket string, ok bool, err error) {
	switch rng {
	case "7d", "30d", "90d":
		days, _ := strconv.Atoi(rng[:len(rng)-1])
		return time.Date(local.Year(), local.Month(), local.Day()-(days-1), 0, 0, 0, 0, loc), "day", true, nil
	case "1y":
		return time.Date(local.Year(), local.Month()-11, 1, 0, 0, 0, 0, loc), "month", true, nil
	}
	var first string
	err = sqlitex.ExecuteTransient(conn, `SELECT COALESCE(strftime('%Y-%m', MIN(played_at), ?), '') FROM play_history`,
		&sqlitex.ExecOptions{Args: []any{modifier}, ResultFunc: func(st *sqlite.Stmt) error { first = st.ColumnText(0); return nil }})
	if err != nil || first == "" {
		return time.Time{}, "month", false, err
	}
	t, err := time.ParseInLocation("2006-01", first, loc)
	return t, "month", err == nil, err
}
