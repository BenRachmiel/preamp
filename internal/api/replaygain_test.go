package api

import (
	"strings"
	"testing"

	"zombiezen.com/go/sqlite/sqlitex"
)

func seedReplayGain(t *testing.T, srv *Server) {
	t.Helper()
	conn, put, err := srv.db.WriteConn()
	if err != nil {
		t.Fatal(err)
	}
	defer put()
	if err := sqlitex.ExecuteTransient(conn, `UPDATE song SET rg_track_gain = -6.54, rg_track_peak = 0.987654,
		rg_album_gain = -7.1, rg_album_peak = 1.012 WHERE id = 's1'`, nil); err != nil {
		t.Fatal(err)
	}
}

func TestReplayGainJSON(t *testing.T) {
	srv := testServer(t)
	seedData(t, srv)
	seedReplayGain(t, srv)

	song := getJSON(t, srv, "/rest/getSong?id=s1")["song"].(map[string]any)
	rg, ok := song["replayGain"].(map[string]any)
	if !ok {
		t.Fatalf("replayGain missing: %v", song)
	}
	want := map[string]float64{"trackGain": -6.54, "trackPeak": 0.987654, "albumGain": -7.1, "albumPeak": 1.012}
	if len(rg) != len(want) {
		t.Errorf("replayGain = %v, want %v", rg, want)
	}
	for k, v := range want {
		if rg[k] != v {
			t.Errorf("%s = %v, want %v", k, rg[k], v)
		}
	}
}

func TestReplayGainAbsentIsEmptyObject(t *testing.T) {
	srv := testServer(t)
	seedData(t, srv)

	song := getJSON(t, srv, "/rest/getSong?id=s1")["song"].(map[string]any)
	rg, ok := song["replayGain"].(map[string]any)
	if !ok || len(rg) != 0 {
		t.Errorf("replayGain = %#v, want {}", song["replayGain"])
	}
}

func TestReplayGainInSongLists(t *testing.T) {
	srv := testServer(t)
	seedData(t, srv)
	seedReplayGain(t, srv)

	album := getJSON(t, srv, "/rest/getAlbum?id=alb1")["album"].(map[string]any)
	for _, s := range album["song"].([]any) {
		song := s.(map[string]any)
		rg := song["replayGain"].(map[string]any)
		if song["id"] == "s1" && rg["trackGain"] != -6.54 {
			t.Errorf("getAlbum s1 replayGain = %v", rg)
		}
	}
}

func TestReplayGainXML(t *testing.T) {
	srv := testServer(t)
	seedData(t, srv)
	seedReplayGain(t, srv)

	body := get(t, srv, "/rest/getSong?id=s1").Body.String()
	want := `<replayGain trackGain="-6.54" albumGain="-7.1" trackPeak="0.987654" albumPeak="1.012"></replayGain>`
	if !strings.Contains(body, want) {
		t.Errorf("XML missing %s\nbody: %s", want, body)
	}

	body = get(t, srv, "/rest/getSong?id=s2").Body.String()
	if !strings.Contains(body, `<replayGain></replayGain>`) {
		t.Errorf("XML missing empty replayGain\nbody: %s", body)
	}
}
