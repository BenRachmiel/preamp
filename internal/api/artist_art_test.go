package api

import (
	"bytes"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"zombiezen.com/go/sqlite/sqlitex"
)

func TestArtistCoverArt(t *testing.T) {
	srv := testServer(t)
	seedData(t, srv)
	path := filepath.Join(srv.cfg.MusicDir, "artist.jpg")
	writeTestJPEG(t, path)
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	conn, put, err := srv.db.WriteConn()
	if err != nil {
		t.Fatal(err)
	}
	err = sqlitex.ExecuteTransient(conn, "UPDATE artist SET cover_art = ? WHERE id = 'art1'", &sqlitex.ExecOptions{Args: []any{path}})
	put()
	if err != nil {
		t.Fatal(err)
	}
	getJSON(t, srv, "/rest/star?u=alice&artistId=art1")

	for path, keys := range map[string][]string{
		"/rest/getArtists?u=alice":         {"artists", "index", "artist"},
		"/rest/getArtist?u=alice&id=art1":  {"artist"},
		"/rest/search3?u=alice&query=":     {"searchResult3", "artist"},
		"/rest/search3?u=alice&query=abba": {"searchResult3", "artist"},
		"/rest/getStarred2?u=alice":        {"starred2", "artist"},
	} {
		if got := first(t, getJSON(t, srv, path), keys...)["coverArt"]; got != "ar-art1" {
			t.Errorf("%s: coverArt = %v, want ar-art1", path, got)
		}
	}
	if artist := first(t, getJSON(t, srv, "/rest/getArtist?u=alice&id=art2"), "artist"); artist["coverArt"] != nil {
		t.Errorf("artist without art has coverArt = %v", artist["coverArt"])
	}

	if w := get(t, srv, "/rest/getCoverArt?id=ar-art1"); !bytes.Equal(w.Body.Bytes(), want) {
		t.Errorf("getCoverArt: status %d, %d bytes, want the picture", w.Code, w.Body.Len())
	}
	if w := get(t, srv, "/rest/getCoverArt?id=ar-art2"); w.Code != http.StatusNotFound {
		t.Errorf("getCoverArt without art: status %d, want 404", w.Code)
	}
}
