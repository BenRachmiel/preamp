package api

import (
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestPlayCountsInARange(t *testing.T) {
	srv := testServer(t)
	seedData(t, srv)
	day := func(d int) time.Time { return time.Date(2026, 3, d, 10, 0, 0, 0, time.UTC) }
	addPlayAt(t, srv, "s1", "alice", day(1))
	addPlayAt(t, srv, "s1", "alice", day(2))
	addPlayAt(t, srv, "s2", "alice", day(3))
	addPlayAt(t, srv, "s1", "bob", day(2))

	for query, want := range map[string][]playCount{
		"":                          {{"s1", 2}, {"s2", 1}},
		"from=2026-03-02T10:00:00Z": {{"s1", 1}, {"s2", 1}},
		"to=2026-03-02T10:00:00Z":   {{"s1", 1}},
		// Offsets are honoured: this is 09:00 to 11:00 UTC on the 3rd.
		"from=2026-03-03T11:00:00%2B02:00&to=2026-03-03T13:00:00%2B02:00": {{"s2", 1}},
		"from=2027-01-01T00:00:00Z":                                       {},
	} {
		w := adminGet(t, srv, "/admin/playcounts?"+query, "alice")
		if w.Code != http.StatusOK {
			t.Fatalf("%q: status = %d: %s", query, w.Code, w.Body.String())
		}
		got := decodeJSON[struct{ Counts []playCount }](t, w).Counts
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%q: counts = %+v, want %+v", query, got, want)
		}
	}

	if w := adminGet(t, srv, "/admin/playcounts?from=yesterday", "alice"); w.Code != http.StatusBadRequest {
		t.Errorf("bad from: status = %d, want 400", w.Code)
	}
}

func TestOtherUsersPlaysAreForAdmins(t *testing.T) {
	srv := testServer(t)
	srv.cfg.Superadmins = []string{"boss"}
	seedData(t, srv)
	now := time.Now()
	addPlayAt(t, srv, "s1", "boss", now.Add(-time.Hour))
	addPlayAt(t, srv, "s2", "alice", now.Add(-2*time.Hour))
	addPlayAt(t, srv, "s3", "alice", now.Add(-3*time.Hour))
	alice := strconv.FormatInt(uid(t, srv, "alice"), 10)
	boss := strconv.FormatInt(uid(t, srv, "boss"), 10)

	for _, tc := range []struct {
		as, user string
		status   int
		plays    int
	}{
		{"boss", "", http.StatusOK, 1},
		{"boss", "all", http.StatusOK, 3},
		{"boss", alice, http.StatusOK, 2},
		{"boss", "nobody", http.StatusBadRequest, 0},
		{"boss", "0", http.StatusBadRequest, 0},
		{"alice", "", http.StatusOK, 2},
		{"alice", alice, http.StatusOK, 2},
		{"alice", "all", http.StatusForbidden, 0},
		{"alice", boss, http.StatusForbidden, 0},
	} {
		for _, path := range []string{"/admin/listening?range=all&", "/admin/playcounts?"} {
			w := adminGet(t, srv, path+"user="+tc.user, tc.as)
			if w.Code != tc.status {
				t.Errorf("%s asking %s for %q: status = %d, want %d: %s", tc.as, path, tc.user, w.Code, tc.status, w.Body.String())
				continue
			}
			if tc.status != http.StatusOK {
				continue
			}
			var plays int
			if strings.HasPrefix(path, "/admin/listening") {
				r := decodeJSON[listeningResponse](t, w)
				plays = r.Totals.Plays
				inSeries := 0
				for _, p := range r.Series {
					inSeries += p.Plays
				}
				if inSeries != plays {
					t.Errorf("%s asking for %q: series has %d plays, totals %d", tc.as, tc.user, inSeries, plays)
				}
				for _, a := range r.TopArtists {
					if a.AlbumID == "" {
						t.Errorf("%s asking for %q: %s has no album", tc.as, tc.user, a.Name)
					}
				}
			} else {
				for _, c := range decodeJSON[struct{ Counts []playCount }](t, w).Counts {
					plays += c.Plays
				}
			}
			if plays != tc.plays {
				t.Errorf("%s asking %s for %q: plays = %d, want %d", tc.as, path, tc.user, plays, tc.plays)
			}
		}
	}
}

func TestSongsSayWhenTheyWereAdded(t *testing.T) {
	srv := testServer(t)
	seedData(t, srv)
	exec(t, srv, "UPDATE song SET created_at = '2026-03-02T10:00:00' WHERE id = 's1'")

	song := getJSON(t, srv, "/rest/getSong?f=json&id=s1")["song"].(map[string]any)

	if song["created"] != "2026-03-02T10:00:00Z" {
		t.Errorf("created = %v", song["created"])
	}
}
