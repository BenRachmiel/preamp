package api

import (
	"image"
	"os"
	"path/filepath"
	"testing"
	"time"

	"zombiezen.com/go/sqlite/sqlitex"
)

// thumbnail returns the one cached thumbnail of the given size.
func thumbnail(t *testing.T, srv *Server, size string) string {
	t.Helper()
	matches, err := filepath.Glob(filepath.Join(srv.cfg.CoverArtDir, "*_"+size+".jpg"))
	if err != nil || len(matches) != 1 {
		t.Fatalf("thumbnails of size %s = %v, err = %v, want one", size, matches, err)
	}
	return matches[0]
}

// The music volume is mounted read-only in production.
func TestGetCoverArtLeavesMusicDirAlone(t *testing.T) {
	srv := testServer(t)
	musicDir := t.TempDir()
	cover := filepath.Join(musicDir, "cover.jpg")
	writeTestJPEG(t, cover)
	conn, put, err := srv.db.WriteConn()
	if err != nil {
		t.Fatalf("WriteConn: %v", err)
	}
	err = sqlitex.ExecuteTransient(conn, `INSERT INTO artist (id, name) VALUES ('art1', 'ABBA')`, nil)
	if err == nil {
		err = sqlitex.ExecuteTransient(conn,
			`INSERT INTO album (id, artist_id, name, cover_art) VALUES ('alb1', 'art1', 'Gold', ?)`,
			&sqlitex.ExecOptions{Args: []any{cover}})
	}
	put()
	if err != nil {
		t.Fatalf("seed: %v", err)
	}
	if err := os.Chmod(musicDir, 0o555); err != nil {
		t.Fatalf("Chmod: %v", err)
	}
	t.Cleanup(func() { os.Chmod(musicDir, 0o755) })

	w := get(t, srv, "/rest/getCoverArt?id=alb1&size=50")
	img, _, err := image.DecodeConfig(w.Body)
	if err != nil {
		t.Fatalf("decoding response: %v", err)
	}
	if img.Width != 50 {
		t.Errorf("width = %d, want 50", img.Width)
	}
	entries, err := os.ReadDir(musicDir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	if len(entries) != 1 {
		t.Errorf("music dir holds %v, want only the cover", entries)
	}
}

func TestGetCoverArtRebuildsResizedAfterReplace(t *testing.T) {
	srv := testServer(t)
	seedDataWithRealCover(t, srv)
	const url = "/rest/getCoverArt?id=alb1&size=50"
	get(t, srv, url)

	// Age the thumbnail, as if the cover had been replaced after it was made.
	resized := thumbnail(t, srv, "50")
	past := time.Now().Add(-time.Hour)
	if err := os.Chtimes(resized, past, past); err != nil {
		t.Fatalf("Chtimes: %v", err)
	}

	w := get(t, srv, url)
	info, err := os.Stat(resized)
	if err != nil {
		t.Fatalf("Stat: %v", err)
	}
	if !info.ModTime().After(past) {
		t.Error("stale thumbnail was served again")
	}
	if got := w.Header().Get("Cache-Control"); got != "public, max-age=3600" {
		t.Errorf("Cache-Control = %q; a replaced cover must reach clients", got)
	}
}
