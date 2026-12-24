package api

import (
	"strings"
	"testing"
)

// first follows keys into a response, taking the first element of any list.
func first(t *testing.T, v any, keys ...string) map[string]any {
	t.Helper()
	for _, key := range keys {
		m, ok := v.(map[string]any)
		if !ok {
			t.Fatalf("no %q in %v", key, v)
		}
		v = m[key]
		if list, ok := v.([]any); ok {
			if len(list) == 0 {
				t.Fatalf("%q is empty", key)
			}
			v = list[0]
		}
	}
	m, ok := v.(map[string]any)
	if !ok {
		t.Fatalf("%v is not an object", v)
	}
	return m
}

func TestItemsCarryStarsAndRatings(t *testing.T) {
	srv := testServer(t)
	seedData(t, srv)
	for _, path := range []string{
		"/rest/star?u=alice&id=s1&albumId=alb1&artistId=art1",
		"/rest/setRating?u=alice&id=s1&rating=5",
		"/rest/setRating?u=alice&id=alb1&rating=4",
		"/rest/setRating?u=alice&id=art1&rating=3",
	} {
		if resp := getJSON(t, srv, path); resp["status"] != "ok" {
			t.Fatalf("%s: %v", path, resp)
		}
	}

	for _, tc := range []struct {
		path   string
		keys   []string
		rating float64
	}{
		{"/rest/getArtists?", []string{"artists", "index", "artist"}, 3},
		{"/rest/getArtist?id=art1", []string{"artist"}, 3},
		{"/rest/getArtist?id=art1", []string{"artist", "album"}, 4},
		{"/rest/getAlbum?id=alb1", []string{"album"}, 4},
		{"/rest/getAlbum?id=alb1", []string{"album", "song"}, 5},
		{"/rest/getSong?id=s1", []string{"song"}, 5},
		{"/rest/getAlbumList2?type=alphabeticalByArtist", []string{"albumList2", "album"}, 4},
		{"/rest/getSongsByGenre?genre=Pop", []string{"songsByGenre", "song"}, 5},
		{"/rest/search3?query=abba", []string{"searchResult3", "artist"}, 3},
		{"/rest/search3?query=gold", []string{"searchResult3", "album"}, 4},
		{"/rest/search3?query=dancing", []string{"searchResult3", "song"}, 5},
		{"/rest/getStarred2?", []string{"starred2", "artist"}, 3},
		{"/rest/getStarred2?", []string{"starred2", "album"}, 4},
		{"/rest/getStarred2?", []string{"starred2", "song"}, 5},
	} {
		name := tc.path + " " + strings.Join(tc.keys, ".")
		item := first(t, getJSON(t, srv, tc.path+"&u=alice"), tc.keys...)
		if starred, _ := item["starred"].(string); starred == "" {
			t.Errorf("%s: starred missing: %v", name, item)
		}
		if item["userRating"] != tc.rating {
			t.Errorf("%s: userRating = %v, want %v", name, item["userRating"], tc.rating)
		}
		if strings.Contains(tc.path, "getStarred2") {
			continue // bob has none to list
		}
		other := first(t, getJSON(t, srv, tc.path+"&u=bob"), tc.keys...)
		if other["starred"] != nil || other["userRating"] != nil {
			t.Errorf("%s: another user sees alice's annotations: %v", name, other)
		}
	}

	if xml := get(t, srv, "/rest/getSong?id=s1&u=alice").Body.String(); !strings.Contains(xml, ` starred="`) {
		t.Errorf("starred is not an XML attribute: %s", xml)
	}
	if song := first(t, getJSON(t, srv, "/rest/getSong?id=s2&u=alice"), "song"); song["starred"] != nil {
		t.Errorf("unstarred song has starred = %v", song["starred"])
	}
}
