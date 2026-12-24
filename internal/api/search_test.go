package api

import (
	"net/url"
	"slices"
	"strings"
	"testing"

	"zombiezen.com/go/sqlite/sqlitex"

	"github.com/BenRachmiel/preamp/internal/db"
)

func TestSearch3FTS(t *testing.T) {
	srv := testServer(t)
	seedData(t, srv)
	resp := getJSON(t, srv, "/rest/search3?query=dancing")

	sr := resp["searchResult3"].(map[string]any)
	songs := sr["song"].([]any)
	if len(songs) != 1 {
		t.Fatalf("expected 1 song for 'dancing', got %d", len(songs))
	}
	s := songs[0].(map[string]any)
	if s["title"] != "Dancing Queen" {
		t.Errorf("title = %v", s["title"])
	}
}

func TestSearch3EmptyResult(t *testing.T) {
	srv := testServer(t)
	seedData(t, srv)
	resp := getJSON(t, srv, "/rest/search3?query=zzzznothing")

	sr := resp["searchResult3"].(map[string]any)
	// All arrays should be [] not null.
	artists := sr["artist"].([]any)
	albums := sr["album"].([]any)
	songs := sr["song"].([]any)
	if len(artists) != 0 {
		t.Errorf("artist should be empty, got %d", len(artists))
	}
	if len(albums) != 0 {
		t.Errorf("album should be empty, got %d", len(albums))
	}
	if len(songs) != 0 {
		t.Errorf("song should be empty, got %d", len(songs))
	}
}

func TestSearch3ByArtist(t *testing.T) {
	srv := testServer(t)
	seedData(t, srv)
	resp := getJSON(t, srv, "/rest/search3?query=ABBA")

	sr := resp["searchResult3"].(map[string]any)
	artists := sr["artist"].([]any)
	if len(artists) != 1 {
		t.Errorf("expected 1 artist for 'ABBA', got %d", len(artists))
	}
}

func TestSearch3EmptyQueryReturnsAll(t *testing.T) {
	srv := testServer(t)
	seedData(t, srv)
	resp := getJSON(t, srv, "/rest/search3?query=")

	if resp["status"] != "ok" {
		t.Fatalf("expected ok status for empty query, got %v", resp["status"])
	}
	sr := resp["searchResult3"].(map[string]any)
	artists := sr["artist"].([]any)
	if len(artists) < 2 {
		t.Errorf("expected at least 2 artists for empty query, got %d", len(artists))
	}
}

func TestSearch3Offset(t *testing.T) {
	srv := testServer(t)
	seedData(t, srv)

	// Get all artists, then verify offset skips some.
	all := getJSON(t, srv, "/rest/search3?query=&artistCount=100")
	allSR := all["searchResult3"].(map[string]any)
	total := len(allSR["artist"].([]any))

	offset := getJSON(t, srv, "/rest/search3?query=&artistCount=100&artistOffset=1")
	offSR := offset["searchResult3"].(map[string]any)
	got := len(offSR["artist"].([]any))

	if got != total-1 {
		t.Errorf("expected %d artists with offset=1, got %d", total-1, got)
	}
}

func TestSearch3ExactAlbumNameFirst(t *testing.T) {
	srv := testServer(t)
	seedData(t, srv)
	// "Blue Album" contains "u" and sorts ahead of "U"
	conn, put, err := srv.db.WriteConn()
	if err != nil {
		t.Fatalf("WriteConn: %v", err)
	}
	err = sqlitex.ExecuteTransient(conn, `INSERT INTO album (id, artist_id, name) VALUES ('alb3', 'art1', 'U')`, nil)
	put()
	if err != nil {
		t.Fatalf("insert album: %v", err)
	}

	resp := getJSON(t, srv, "/rest/search3?query=u&albumCount=1")

	albums := resp["searchResult3"].(map[string]any)["album"].([]any)
	if len(albums) != 1 || albums[0].(map[string]any)["name"] != "U" {
		t.Errorf("albums = %v, want only U", albums)
	}
}

func TestSearch3AlbumResults(t *testing.T) {
	srv := testServer(t)
	seedData(t, srv)
	resp := getJSON(t, srv, "/rest/search3?query=Gold")

	sr := resp["searchResult3"].(map[string]any)
	albums := sr["album"].([]any)
	if len(albums) != 1 {
		t.Fatalf("expected 1 album for 'Gold', got %d", len(albums))
	}
	a := albums[0].(map[string]any)
	if a["name"] != "Gold" {
		t.Errorf("album name = %v, want Gold", a["name"])
	}
}

func TestSearch3Matching(t *testing.T) {
	srv := testServer(t)
	seedData(t, srv)
	conn, put, err := srv.db.WriteConn()
	if err != nil {
		t.Fatalf("WriteConn: %v", err)
	}
	err = sqlitex.ExecuteScript(conn, `
		INSERT INTO artist (id, name) VALUES ('art3', 'Björk'), ('art4', '100% Silk'), ('art5', 'Simon & Garfunkel'), ('art6', 'Abbath');
		INSERT INTO album (id, artist_id, name) VALUES ('alb3', 'art3', 'Début'), ('alb4', 'art4', 'Tape'), ('alb5', 'art5', 'Bookends'), ('alb6', 'art6', 'ABB');
		INSERT INTO song (id, album_id, artist_id, title, suffix, content_type, path) VALUES
			('s4', 'alb3', 'art3', 'Human Behaviour', 'mp3', 'audio/mpeg', '/fake/hb.mp3'),
			('s5', 'alb5', 'art5', 'America', 'mp3', 'audio/mpeg', '/fake/am.mp3');`, nil)
	if err == nil {
		err = db.RebuildSearch(conn)
	}
	put()
	if err != nil {
		t.Fatalf("seed: %v", err)
	}

	for query, want := range map[string]struct{ artists, albums, songs string }{
		"abba queen":        {"", "", "s1"},         // artist and title
		"queen dancing":     {"", "", "s1"},         // any order
		"danc que":          {"", "", "s1"},         // starts of words
		"bjork":             {"art3", "alb3", "s4"}, // no accents needed
		"BJÖRK":             {"art3", "alb3", "s4"},
		"debut":             {"", "alb3", "s4"},
		"abba gold":         {"", "alb1", "s1 s2"}, // artist and album
		"abba":              {"art1 art6", "alb6 alb1", "s1 s2"},
		"eezer":             {"art2", "", ""}, // inside a name, as before
		"%":                 {"art4", "", ""}, // not a wildcard
		"_":                 {"", "", ""},
		"simon & garfunkel": {"art5", "alb5", "s5"},
		"dancing \"queen\"": {"", "", "s1"},
		"dancing AND NOT (": {"", "", ""}, // no query syntax
		"&":                 {"art5", "", ""},
		"abb":               {"art1 art6", "alb6 alb1", "s1 s2"}, // exact name first
	} {
		sr := getJSON(t, srv, "/rest/search3?query="+url.QueryEscape(query))["searchResult3"].(map[string]any)
		ids := func(kind string) string {
			var ids []string
			for _, item := range sr[kind].([]any) {
				ids = append(ids, item.(map[string]any)["id"].(string))
			}
			if kind == "song" { // ranked by relevance
				slices.Sort(ids)
			}
			return strings.Join(ids, " ")
		}
		if got := ids("artist"); got != want.artists {
			t.Errorf("%q: artists = %q, want %q", query, got, want.artists)
		}
		if got := ids("album"); got != want.albums {
			t.Errorf("%q: albums = %q, want %q", query, got, want.albums)
		}
		if got := ids("song"); got != want.songs {
			t.Errorf("%q: songs = %q, want %q", query, got, want.songs)
		}
	}
}
