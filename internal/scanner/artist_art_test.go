package scanner

import (
	"os"
	"path/filepath"
	"testing"
)

func TestArtistArt(t *testing.T) {
	dir := t.TempDir()
	add := func(artist, album, sub string) {
		writeFile(t, filepath.Join(dir, artist, album, sub, "01.mp3"), tagWithPicture(artist, album, nil))
	}
	add("Pictured", "One", "")
	add("Pictured", "Two", "CD1")
	add("Covered", "Bare", "")
	add("Covered", "Dressed", "")
	add("Plain", "Bare Too", "")
	picture := filepath.Join(dir, "Pictured", "artist.jpg")
	albumCover := filepath.Join(dir, "Pictured", "One", "cover.jpg")
	dressed := filepath.Join(dir, "Covered", "Dressed", "cover.jpg")
	for _, path := range []string{picture, albumCover, dressed, filepath.Join(dir, "artist.jpg")} {
		writeFile(t, path, []byte("img"))
	}
	sc, database := setupScanner(t, dir)

	scanNow(t, sc)
	for artist, want := range map[string]string{
		"Pictured": picture,
		"Covered":  dressed,
		"Plain":    "", // a picture in the library root is nobody's
	} {
		if got := coverOf(t, database, "artist", artist); got != want {
			t.Errorf("%s: cover = %q, want %q", artist, got, want)
		}
	}

	if err := os.Remove(picture); err != nil {
		t.Fatal(err)
	}
	scanNow(t, sc)
	if got := coverOf(t, database, "artist", "Pictured"); got != albumCover {
		t.Errorf("picture removed: cover = %q, want the album cover", got)
	}
}
