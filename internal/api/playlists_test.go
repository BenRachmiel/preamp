package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestCreatePlaylist(t *testing.T) {
	srv := testServer(t)
	seedData(t, srv)

	resp := getJSON(t, srv, "/rest/createPlaylist?u=testuser&name=MyPlaylist")
	if resp["status"] != "ok" {
		t.Fatalf("status = %v, want ok", resp["status"])
	}

	// Verify getPlaylists returns it.
	plResp := getJSON(t, srv, "/rest/getPlaylists?u=testuser")
	pls := plResp["playlists"].(map[string]any)
	plList := pls["playlist"].([]any)
	if len(plList) != 1 {
		t.Fatalf("expected 1 playlist, got %d", len(plList))
	}
	pl := plList[0].(map[string]any)
	if pl["name"] != "MyPlaylist" {
		t.Errorf("playlist name = %v, want MyPlaylist", pl["name"])
	}
}

func TestGetPlaylistWithSongs(t *testing.T) {
	srv := testServer(t)
	seedData(t, srv)

	// Create playlist with songs.
	createResp := getJSON(t, srv, "/rest/createPlaylist?u=testuser&name=WithSongs&songId=s1&songId=s3")
	if createResp["status"] != "ok" {
		t.Fatalf("create status = %v", createResp["status"])
	}

	// Get the playlist ID from the response.
	plData := createResp["playlist"].(map[string]any)
	plID := plData["id"].(string)

	// Fetch playlist with songs.
	getResp := getJSON(t, srv, "/rest/getPlaylist?u=testuser&id="+plID)
	pl := getResp["playlist"].(map[string]any)
	if pl["name"] != "WithSongs" {
		t.Errorf("name = %v, want WithSongs", pl["name"])
	}
	songs := pl["entry"].([]any)
	if len(songs) != 2 {
		t.Fatalf("expected 2 songs, got %d", len(songs))
	}
	// Verify order.
	if songs[0].(map[string]any)["title"] != "Dancing Queen" {
		t.Errorf("first song = %v, want Dancing Queen", songs[0].(map[string]any)["title"])
	}
	if songs[1].(map[string]any)["title"] != "Buddy Holly" {
		t.Errorf("second song = %v, want Buddy Holly", songs[1].(map[string]any)["title"])
	}
}

func TestUpdatePlaylistRename(t *testing.T) {
	srv := testServer(t)
	seedData(t, srv)

	createResp := getJSON(t, srv, "/rest/createPlaylist?u=testuser&name=OldName")
	plData := createResp["playlist"].(map[string]any)
	plID := plData["id"].(string)

	resp := getJSON(t, srv, "/rest/updatePlaylist?u=testuser&playlistId="+plID+"&name=NewName")
	if resp["status"] != "ok" {
		t.Fatalf("update status = %v", resp["status"])
	}

	getResp := getJSON(t, srv, "/rest/getPlaylist?u=testuser&id="+plID)
	pl := getResp["playlist"].(map[string]any)
	if pl["name"] != "NewName" {
		t.Errorf("name = %v, want NewName", pl["name"])
	}
}

func TestUpdatePlaylistAddRemoveSongs(t *testing.T) {
	srv := testServer(t)
	seedData(t, srv)

	// Create with s1.
	createResp := getJSON(t, srv, "/rest/createPlaylist?u=testuser&name=EditMe&songId=s1&songId=s2")
	plData := createResp["playlist"].(map[string]any)
	plID := plData["id"].(string)

	// Remove first song (index 0), add s3.
	resp := getJSON(t, srv, "/rest/updatePlaylist?u=testuser&playlistId="+plID+"&songIndexToRemove=0&songIdToAdd=s3")
	if resp["status"] != "ok" {
		t.Fatalf("update status = %v", resp["status"])
	}

	getResp := getJSON(t, srv, "/rest/getPlaylist?u=testuser&id="+plID)
	pl := getResp["playlist"].(map[string]any)
	songs := pl["entry"].([]any)
	if len(songs) != 2 {
		t.Fatalf("expected 2 songs (s2 + s3), got %d", len(songs))
	}
	if songs[0].(map[string]any)["title"] != "Waterloo" {
		t.Errorf("first song = %v, want Waterloo", songs[0].(map[string]any)["title"])
	}
	if songs[1].(map[string]any)["title"] != "Buddy Holly" {
		t.Errorf("second song = %v, want Buddy Holly", songs[1].(map[string]any)["title"])
	}
}

func TestDeletePlaylist(t *testing.T) {
	srv := testServer(t)
	seedData(t, srv)

	createResp := getJSON(t, srv, "/rest/createPlaylist?u=testuser&name=ToDelete")
	plData := createResp["playlist"].(map[string]any)
	plID := plData["id"].(string)

	resp := getJSON(t, srv, "/rest/deletePlaylist?u=testuser&id="+plID)
	if resp["status"] != "ok" {
		t.Fatalf("delete status = %v", resp["status"])
	}

	// Verify getPlaylists is empty.
	plResp := getJSON(t, srv, "/rest/getPlaylists?u=testuser")
	pls := plResp["playlists"].(map[string]any)
	plList := pls["playlist"].([]any)
	if len(plList) != 0 {
		t.Errorf("expected 0 playlists after delete, got %d", len(plList))
	}
}

func TestCreatePlaylistMissingName(t *testing.T) {
	srv := testServer(t)

	resp := getJSON(t, srv, "/rest/createPlaylist?u=testuser")
	if resp["status"] != "failed" {
		t.Errorf("expected failed status for missing name")
	}
	apiErr := resp["error"].(map[string]any)
	if apiErr["code"].(float64) != 10 {
		t.Errorf("error code = %v, want 10", apiErr["code"])
	}
}

func TestPlaylistPerUser(t *testing.T) {
	srv := testServer(t)
	seedData(t, srv)

	// User A creates a playlist.
	getJSON(t, srv, "/rest/createPlaylist?u=alice&name=AlicePlaylist")

	// User B should see no playlists.
	plResp := getJSON(t, srv, "/rest/getPlaylists?u=bob")
	pls := plResp["playlists"].(map[string]any)
	plList := pls["playlist"].([]any)
	if len(plList) != 0 {
		t.Errorf("expected 0 playlists for bob, got %d", len(plList))
	}

	// User A should see 1.
	plResp = getJSON(t, srv, "/rest/getPlaylists?u=alice")
	pls = plResp["playlists"].(map[string]any)
	plList = pls["playlist"].([]any)
	if len(plList) != 1 {
		t.Errorf("expected 1 playlist for alice, got %d", len(plList))
	}
}

func TestCreatePlaylistTooManySongs(t *testing.T) {
	srv := testServer(t)

	// Build form with >10k songId values.
	form := url.Values{}
	form.Set("u", "testuser")
	form.Set("name", "Huge")
	form.Set("f", "json")
	for range 10_001 {
		form.Add("songId", "s1")
	}

	req := httptest.NewRequest("GET", "/rest/createPlaylist?"+form.Encode(), nil)
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status %d", w.Code)
	}
	// Should be a Subsonic error response.
	body := w.Body.String()
	if body == "" {
		t.Fatal("empty body")
	}
	// Parse and check for error status.
	var wrapper subsonicJSON
	if err := json.Unmarshal(w.Body.Bytes(), &wrapper); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	var resp map[string]any
	if err := json.Unmarshal(wrapper.Response, &resp); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if resp["status"] != "failed" {
		t.Errorf("expected failed status for >10k songs, got %v", resp["status"])
	}
}

func TestCreatePlaylistOverwrite(t *testing.T) {
	srv := testServer(t)
	seedData(t, srv)

	// Create playlist with s1.
	createResp := getJSON(t, srv, "/rest/createPlaylist?u=testuser&name=Overwrite&songId=s1")
	plData := createResp["playlist"].(map[string]any)
	plID := plData["id"].(string)

	// Overwrite with s3 using playlistId.
	resp := getJSON(t, srv, "/rest/createPlaylist?u=testuser&playlistId="+plID+"&songId=s3")
	if resp["status"] != "ok" {
		t.Fatalf("overwrite status = %v", resp["status"])
	}

	// Verify songs replaced.
	getResp := getJSON(t, srv, "/rest/getPlaylist?u=testuser&id="+plID)
	pl := getResp["playlist"].(map[string]any)
	songs := pl["entry"].([]any)
	if len(songs) != 1 {
		t.Fatalf("expected 1 song after overwrite, got %d", len(songs))
	}
	if songs[0].(map[string]any)["title"] != "Buddy Holly" {
		t.Errorf("song = %v, want Buddy Holly", songs[0].(map[string]any)["title"])
	}
}

func TestPlaylistChangesRequireOwnership(t *testing.T) {
	for name, path := range map[string]string{
		"overwrite": "/rest/createPlaylist?songId=s3&playlistId=",
		"rename":    "/rest/updatePlaylist?name=Mine&playlistId=",
		"remove":    "/rest/updatePlaylist?songIndexToRemove=0&playlistId=",
		"add":       "/rest/updatePlaylist?songIdToAdd=s3&playlistId=",
		"delete":    "/rest/deletePlaylist?id=",
	} {
		t.Run(name, func(t *testing.T) {
			srv := testServer(t)
			seedData(t, srv)
			created := getJSON(t, srv, "/rest/createPlaylist?u=alice&name=AlicePlaylist&songId=s1&songId=s2")
			id := created["playlist"].(map[string]any)["id"].(string)
			before := getJSON(t, srv, "/rest/getPlaylist?u=alice&id="+id)

			for _, target := range []string{id, "nonexistent"} {
				resp := getJSON(t, srv, path+target+"&u=bob")
				if resp["status"] != "failed" {
					t.Fatalf("playlist %s: status = %v, want failed", target, resp["status"])
				}
				if code := resp["error"].(map[string]any)["code"]; code != 70.0 {
					t.Errorf("playlist %s: error code = %v, want 70", target, code)
				}
			}

			if after := getJSON(t, srv, "/rest/getPlaylist?u=alice&id="+id); !reflect.DeepEqual(before, after) {
				t.Errorf("playlist changed:\nbefore %v\nafter  %v", before, after)
			}
		})
	}
}

func TestGetPlaylistOfAnotherUser(t *testing.T) {
	srv := testServer(t)
	seedData(t, srv)

	created := getJSON(t, srv, "/rest/createPlaylist?u=alice&name=Mine&songId=s1")
	id := created["playlist"].(map[string]any)["id"].(string)

	expect := func(user, status string) {
		t.Helper()
		resp := getJSON(t, srv, "/rest/getPlaylist?u="+user+"&id="+id)
		if resp["status"] != status {
			t.Errorf("%s: status %v, want %s", user, resp["status"], status)
		}
		if e, _ := resp["error"].(map[string]any); status == "failed" && e["code"] != float64(70) {
			t.Errorf("%s: error %v, want code 70", user, e)
		}
	}

	expect("alice", "ok")
	expect("bob", "failed")

	getJSON(t, srv, "/rest/updatePlaylist?u=alice&playlistId="+id+"&public=true")
	expect("bob", "ok")

	getJSON(t, srv, "/rest/updatePlaylist?u=alice&playlistId="+id+"&public=false")
	expect("bob", "failed")
}

// newPlaylist creates a playlist of testuser's and returns its ID.
func newPlaylist(t *testing.T, srv *Server, songs ...string) string {
	t.Helper()
	resp := getJSON(t, srv, "/rest/createPlaylist?u=testuser&name=P&"+url.Values{"songId": songs}.Encode())
	return resp["playlist"].(map[string]any)["id"].(string)
}

func listedSongIDs(t *testing.T, srv *Server, id string) []string {
	t.Helper()
	pl := getJSON(t, srv, "/rest/getPlaylist?u=testuser&id="+id)["playlist"].(map[string]any)
	ids := []string{}
	for _, song := range pl["entry"].([]any) {
		ids = append(ids, song.(map[string]any)["id"].(string))
	}
	return ids
}

// A song deleted from disk leaves a gap in the positions, but clients count what they are shown.
func TestUpdatePlaylistRemovesByIndexShown(t *testing.T) {
	for query, want := range map[string][]string{
		"songIndexToRemove=0":                               {"s3", "s1"},
		"songIndexToRemove=1":                               {"s2", "s1"},
		"songIndexToRemove=0&songIndexToRemove=2":           {"s3"},
		"songIndexToRemove=1&songIndexToRemove=1":           {"s2", "s1"},
		"songIndexToRemove=9&songIndexToRemove=-1":          {"s2", "s3", "s1"},
		"songIndexToRemove=0&songIdToAdd=s2&songIdToAdd=s3": {"s3", "s1", "s2", "s3"},
	} {
		srv := testServer(t)
		seedData(t, srv)
		id := newPlaylist(t, srv, "s1", "s2", "s3", "s1")
		exec(t, srv, "DELETE FROM playlist_song WHERE position = 0")

		if resp := getJSON(t, srv, "/rest/updatePlaylist?u=testuser&playlistId="+id+"&"+query); resp["status"] != "ok" {
			t.Fatalf("%s: %v", query, resp)
		}
		if got := listedSongIDs(t, srv, id); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: songs = %v, want %v", query, got, want)
		}
	}
}

// Clients compare the time of the last change to decide whether to fetch a playlist again.
func TestPlaylistChangedFollowsItsSongs(t *testing.T) {
	for _, request := range []string{
		"updatePlaylist?songIdToAdd=s2&playlistId=",
		"updatePlaylist?songIndexToRemove=0&playlistId=",
		"createPlaylist?songId=s3&playlistId=",
	} {
		srv := testServer(t)
		seedData(t, srv)
		id := newPlaylist(t, srv, "s1")
		exec(t, srv, "UPDATE playlist SET updated_at = '2020-01-01T00:00:00'")

		getJSON(t, srv, "/rest/"+request+id+"&u=testuser")
		pl := getJSON(t, srv, "/rest/getPlaylist?u=testuser&id="+id)["playlist"].(map[string]any)
		if changed := pl["changed"].(string); strings.HasPrefix(changed, "2020") {
			t.Errorf("%s: changed = %s", request, changed)
		}
	}
}

// Without a zone, clients read a time as their local one.
func TestTimesCarryTheirZone(t *testing.T) {
	srv := testServer(t)
	seedData(t, srv)
	id := newPlaylist(t, srv, "s1")
	getJSON(t, srv, "/rest/star?u=testuser&id=s1")

	pl := getJSON(t, srv, "/rest/getPlaylist?u=testuser&id="+id)["playlist"].(map[string]any)
	listed := getJSON(t, srv, "/rest/getPlaylists?u=testuser")["playlists"].(map[string]any)["playlist"].([]any)[0].(map[string]any)
	album := getJSON(t, srv, "/rest/getAlbum?u=testuser&id=alb1")["album"].(map[string]any)
	song := pl["entry"].([]any)[0].(map[string]any)
	for name, got := range map[string]any{
		"playlist created": pl["created"], "playlist changed": pl["changed"],
		"listed created": listed["created"], "listed changed": listed["changed"],
		"album created": album["created"], "song starred": song["starred"],
	} {
		at, err := time.Parse(time.RFC3339, fmt.Sprint(got))
		if err != nil || time.Since(at).Abs() > time.Minute {
			t.Errorf("%s = %v, want the present time with its zone", name, got)
		}
	}
	if starred, ok := album["starred"]; ok {
		t.Errorf("starred = %v on an album without a star", starred)
	}
}
