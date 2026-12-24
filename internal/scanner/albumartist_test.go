package scanner

import (
	"os"
	"path/filepath"
	"testing"
)

// writeCompTrack writes a track by performer on an album credited to albumArtist.
func writeCompTrack(t *testing.T, root, rel, performer, albumArtist string) {
	t.Helper()
	path := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	tag := buildID3v2Tag(map[string]string{"TIT2": rel, "TPE1": performer, "TPE2": albumArtist, "TALB": "Southern Family"})
	if err := os.WriteFile(path, append(tag, audio(rel)...), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestScanGroupsAlbumByAlbumArtist(t *testing.T) {
	root := t.TempDir()
	writeCompTrack(t, root, "VA/a.mp3", "Jason Isbell", "Various Artists")
	writeCompTrack(t, root, "VA/b.mp3", "Miranda Lambert", "Various Artists")
	sc, database := setupScanner(t, root)
	run(t, sc)
	run(t, sc) // orphan cleanup must keep performers who have no album

	got := query(t, database, `SELECT al.name || '/' || aa.name || '/' || a.name FROM song s
		JOIN album al ON al.id = s.album_id
		JOIN artist aa ON aa.id = al.artist_id
		JOIN artist a ON a.id = s.artist_id ORDER BY a.name`)
	want := "Southern Family/Various Artists/Jason Isbell,Southern Family/Various Artists/Miranda Lambert"
	if got != want {
		t.Errorf("songs = %q, want %q", got, want)
	}
	if n := query(t, database, "SELECT COUNT(*) FROM album"); n != "1" {
		t.Errorf("albums = %s, want 1", n)
	}
}
