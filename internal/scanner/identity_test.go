package scanner

import (
	"os"
	"path/filepath"
	"testing"
)

func TestAlbumAndArtistComeBackWithTheirStars(t *testing.T) {
	root := filepath.Join(t.TempDir(), "music")
	writeSong(t, root, "X/LP/1.mp3", "A", "X", "LP", audio("a"))
	writeSong(t, root, "Z/LP/9.mp3", "Z", "Z", "LP", audio("z"))
	sc, database := setupScanner(t, root)
	run(t, sc)
	id := songID(t, database, root, "X/LP/1.mp3")
	annotate(t, database, id)

	if err := os.RemoveAll(filepath.Join(root, "X")); err != nil {
		t.Fatal(err)
	}
	run(t, sc)
	run(t, sc)
	writeSong(t, root, "X/LP/1.mp3", "A", "X", "LP", audio("a"))
	run(t, sc)

	checkAnnotated(t, database, id)
	if got := query(t, database, "SELECT COUNT(*) FROM missing_group"); got != "0" {
		t.Errorf("missing albums and artists = %s, want 0", got)
	}
}

func TestExcludedFoldersAreNotIndexed(t *testing.T) {
	root := filepath.Join(t.TempDir(), "music")
	writeSong(t, root, "X/LP/1.mp3", "A", "X", "LP", audio("a"))
	writeSong(t, root, "_inbox/Y/2.mp3", "B", "Y", "EP", audio("b"))
	writeSong(t, root, "X/_inbox/3.mp3", "C", "X", "LP", audio("c"))
	sc, database := setupScanner(t, root)
	sc.Exclude = []string{"_inbox"}
	run(t, sc)

	// Only the folder named, relative to the music folder.
	if got := query(t, database, "SELECT group_concat(title) FROM (SELECT title FROM song ORDER BY title)"); got != "A,C" {
		t.Errorf("indexed = %s, want A,C", got)
	}
}
